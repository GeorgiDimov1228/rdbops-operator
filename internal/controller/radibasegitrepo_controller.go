/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0
*/

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing/transport"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/yaml"

	rdbopsv1alpha1 "radibase.com/rdbops/api/v1alpha1"
	rdbgit "radibase.com/rdbops/internal/git"
)

// RepoCacheRoot is where each watched repo gets a working directory.
const RepoCacheRoot = "/var/cache/rdbops"

// OperatorNamespace is the namespace where RadibaseInstance CRs are created.
// Resolved at startup from POD_NAMESPACE env (downward API).
var OperatorNamespace = func() string {
	if ns := os.Getenv("POD_NAMESPACE"); ns != "" {
		return ns
	}
	return "rdbops-operator-system"
}()

type RadibaseGitRepoReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=rdbops.radibase.com,resources=radibasegitrepoes,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=rdbops.radibase.com,resources=radibasegitrepoes/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=rdbops.radibase.com,resources=radibasegitrepoes/finalizers,verbs=update
// +kubebuilder:rbac:groups=rdbops.radibase.com,resources=radibaseinstances,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch

func (r *RadibaseGitRepoReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var repo rdbopsv1alpha1.RadibaseGitRepo
	if err := r.Get(ctx, req.NamespacedName, &repo); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	requeueAfter := time.Duration(repo.Spec.SyncIntervalSec) * time.Second
	if requeueAfter == 0 {
		requeueAfter = 60 * time.Second
	}

	if err := r.syncRepo(ctx, &repo); err != nil {
		log.Error(err, "git repo sync failed")
		repo.Status.Phase = "Failed"
		repo.Status.LastError = err.Error()
		_ = r.Status().Update(ctx, &repo)
		// Backoff then retry; don't crash on transient errors.
		return ctrl.Result{RequeueAfter: requeueAfter}, nil
	}

	repo.Status.Phase = "Active"
	repo.Status.LastError = ""
	repo.Status.LastSyncTime = &metav1.Time{Time: time.Now()}
	repo.Status.ObservedGeneration = repo.Generation
	if err := r.Status().Update(ctx, &repo); err != nil {
		log.Error(err, "status update failed")
	}

	return ctrl.Result{RequeueAfter: requeueAfter}, nil
}

// syncRepo: clone or fetch, then walk YAML files and reconcile RadibaseInstance CRs.
func (r *RadibaseGitRepoReconciler) syncRepo(ctx context.Context, repo *rdbopsv1alpha1.RadibaseGitRepo) error {
	auth, err := r.resolveGitAuth(ctx, repo)
	if err != nil {
		return fmt.Errorf("git auth: %w", err)
	}

	localPath := filepath.Join(RepoCacheRoot, string(repo.UID))
	gr := &rdbgit.Repo{
		URL:       repo.Spec.URL,
		Branch:    branchOrDefault(repo.Spec.Branch),
		LocalPath: localPath,
		Auth:      auth,
	}
	if err := gr.Sync(ctx); err != nil {
		return fmt.Errorf("git sync: %w", err)
	}
	commit, err := gr.HeadCommit()
	if err != nil {
		return fmt.Errorf("git head: %w", err)
	}
	repo.Status.LastSyncCommit = commit

	desired, err := r.discoverInstances(repo, localPath)
	if err != nil {
		return fmt.Errorf("walk instances: %w", err)
	}

	existing, err := r.listExistingInstances(ctx, repo)
	if err != nil {
		return fmt.Errorf("list existing CRs: %w", err)
	}

	if err := r.reconcileInstanceSet(ctx, repo, commit, desired, existing); err != nil {
		return err
	}

	repo.Status.KnownInstances = int32(len(desired))
	return nil
}

func (r *RadibaseGitRepoReconciler) resolveGitAuth(ctx context.Context, repo *rdbopsv1alpha1.RadibaseGitRepo) (transport.AuthMethod, error) {
	ns := repo.Spec.GitCredentials.Namespace
	if ns == "" {
		ns = OperatorNamespace
	}
	var sec corev1.Secret
	err := r.Get(ctx, types.NamespacedName{Namespace: ns, Name: repo.Spec.GitCredentials.Name}, &sec)
	if err != nil {
		return nil, err
	}
	return rdbgit.AuthFromSecret(sec.Data)
}

// discoverInstances walks repo.Spec.InstancesPath and parses each *.yaml as a
// RadibaseInstance partial. The caller maps these against existing CRs.
func (r *RadibaseGitRepoReconciler) discoverInstances(repo *rdbopsv1alpha1.RadibaseGitRepo, root string) (map[string]*rdbopsv1alpha1.RadibaseInstance, error) {
	dir := filepath.Join(root, instancesPathOrDefault(repo.Spec.InstancesPath))
	out := map[string]*rdbopsv1alpha1.RadibaseInstance{}

	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var inst rdbopsv1alpha1.RadibaseInstance
		if err := yaml.Unmarshal(data, &inst); err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		if inst.Name == "" {
			return fmt.Errorf("manifest %s is missing metadata.name", path)
		}
		inst.Spec.RepoRef = repo.Name
		rel, _ := filepath.Rel(root, path)
		setAnnotation(&inst, rdbopsv1alpha1.AnnotationGitPath, rel)
		setLabel(&inst, rdbopsv1alpha1.LabelRepo, repo.Name)
		out[inst.Name] = &inst
		return nil
	})
	return out, err
}

func (r *RadibaseGitRepoReconciler) listExistingInstances(ctx context.Context, repo *rdbopsv1alpha1.RadibaseGitRepo) (map[string]*rdbopsv1alpha1.RadibaseInstance, error) {
	ns := repo.Spec.TargetNamespace
	if ns == "" {
		ns = OperatorNamespace
	}
	var list rdbopsv1alpha1.RadibaseInstanceList
	if err := r.List(ctx, &list,
		client.InNamespace(ns),
		client.MatchingLabels{rdbopsv1alpha1.LabelRepo: repo.Name},
	); err != nil {
		return nil, err
	}
	out := map[string]*rdbopsv1alpha1.RadibaseInstance{}
	for i := range list.Items {
		out[list.Items[i].Name] = &list.Items[i]
	}
	return out, nil
}

// reconcileInstanceSet creates/updates/deletes CRs to match the desired set.
func (r *RadibaseGitRepoReconciler) reconcileInstanceSet(
	ctx context.Context,
	repo *rdbopsv1alpha1.RadibaseGitRepo,
	commit string,
	desired, existing map[string]*rdbopsv1alpha1.RadibaseInstance,
) error {
	ns := repo.Spec.TargetNamespace
	if ns == "" {
		ns = OperatorNamespace
	}

	// CREATE / UPDATE
	for name, want := range desired {
		want.Namespace = ns
		setAnnotation(want, rdbopsv1alpha1.AnnotationGitCommit, commit)
		want.Finalizers = append(want.Finalizers, rdbopsv1alpha1.FinalizerName)

		if cur, ok := existing[name]; ok {
			if specHash(want.Spec) == specHash(cur.Spec) {
				continue
			}
			cur.Spec = want.Spec
			ensureFinalizer(cur)
			mergeAnnotations(cur, want.Annotations)
			mergeLabels(cur, want.Labels)
			if err := r.Update(ctx, cur); err != nil {
				return fmt.Errorf("update %s: %w", name, err)
			}
			continue
		}
		if err := r.Create(ctx, want); err != nil {
			return fmt.Errorf("create %s: %w", name, err)
		}
	}

	// DELETE (anything in existing but not in desired)
	for name, cur := range existing {
		if _, kept := desired[name]; kept {
			continue
		}
		policy := cur.Spec.SyncPolicy.DeletePolicy
		if policy == rdbopsv1alpha1.DeletePolicyOrphan {
			// drop the repo label so the operator stops claiming this CR.
			delete(cur.Labels, rdbopsv1alpha1.LabelRepo)
			if err := r.Update(ctx, cur); err != nil {
				return fmt.Errorf("orphan %s: %w", name, err)
			}
			continue
		}
		if err := r.Delete(ctx, cur); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete %s: %w", name, err)
		}
	}
	return nil
}

func (r *RadibaseGitRepoReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&rdbopsv1alpha1.RadibaseGitRepo{}).
		Named("radibasegitrepo").
		Complete(r)
}

// --- helpers ---

func branchOrDefault(b string) string {
	if b == "" {
		return "main"
	}
	return b
}

func instancesPathOrDefault(p string) string {
	if p == "" {
		return "instances/"
	}
	return p
}

func setAnnotation(o client.Object, k, v string) {
	a := o.GetAnnotations()
	if a == nil {
		a = map[string]string{}
	}
	a[k] = v
	o.SetAnnotations(a)
}

func setLabel(o client.Object, k, v string) {
	l := o.GetLabels()
	if l == nil {
		l = map[string]string{}
	}
	l[k] = v
	o.SetLabels(l)
}

func mergeAnnotations(o client.Object, src map[string]string) {
	for k, v := range src {
		setAnnotation(o, k, v)
	}
}

func mergeLabels(o client.Object, src map[string]string) {
	for k, v := range src {
		setLabel(o, k, v)
	}
}

func ensureFinalizer(inst *rdbopsv1alpha1.RadibaseInstance) {
	for _, f := range inst.Finalizers {
		if f == rdbopsv1alpha1.FinalizerName {
			return
		}
	}
	inst.Finalizers = append(inst.Finalizers, rdbopsv1alpha1.FinalizerName)
}

// specHash is a stable digest of the spec used to detect config drift.
func specHash(spec rdbopsv1alpha1.RadibaseInstanceSpec) string {
	out, _ := yaml.Marshal(spec)
	sum := sha256.Sum256(out)
	return hex.EncodeToString(sum[:])
}
