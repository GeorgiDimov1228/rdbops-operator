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
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	rdbopsv1alpha1 "radibase.com/rdbops/api/v1alpha1"
	rdbgit "radibase.com/rdbops/internal/git"
	"radibase.com/rdbops/internal/rdbcli"
)

// AllowedTypes is the phase-1 whitelist of resource types the operator will provision.
var AllowedTypes = map[string]struct{}{
	"client_vm": {},
}

type RadibaseInstanceReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=rdbops.radibase.com,resources=radibaseinstances,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=rdbops.radibase.com,resources=radibaseinstances/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=rdbops.radibase.com,resources=radibaseinstances/finalizers,verbs=update
// +kubebuilder:rbac:groups=rdbops.radibase.com,resources=radibasegitrepoes,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

const requeueAfterSteady = 5 * time.Minute

func (r *RadibaseInstanceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var inst rdbopsv1alpha1.RadibaseInstance
	if err := r.Get(ctx, req.NamespacedName, &inst); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	repo, err := r.fetchRepo(ctx, inst.Spec.RepoRef)
	if err != nil {
		return r.fail(ctx, &inst, fmt.Errorf("repo lookup: %w", err))
	}

	rdb, err := r.buildRDBClient(ctx, repo)
	if err != nil {
		return r.fail(ctx, &inst, fmt.Errorf("build rdbcli: %w", err))
	}

	// DELETE phase
	if !inst.DeletionTimestamp.IsZero() {
		return r.handleDelete(ctx, &inst, rdb)
	}

	// CREATE / STEADY phase
	if _, ok := AllowedTypes[inst.Spec.Type]; !ok {
		return r.fail(ctx, &inst,
			fmt.Errorf("type %q is not in phase-1 whitelist (allowed: %v)", inst.Spec.Type, allowedSlice()))
	}

	if inst.Status.RadibaseID != "" {
		// STEADY: phase-1 noop, just refresh status timestamp.
		if inst.Status.GitCommit == "" {
			// Pod likely died between status update and writeback.
			// Re-trigger writeback.
			if err := r.writebackRadibaseID(ctx, repo, &inst); err != nil {
				log.Error(err, "deferred writeback failed")
				return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
			}
		}
		return r.markCreated(ctx, &inst)
	}

	return r.handleCreate(ctx, &inst, repo, rdb)
}

func (r *RadibaseInstanceReconciler) handleCreate(
	ctx context.Context,
	inst *rdbopsv1alpha1.RadibaseInstance,
	repo *rdbopsv1alpha1.RadibaseGitRepo,
	rdb *rdbcli.Client,
) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	if inst.Status.Phase != rdbopsv1alpha1.PhaseCreating {
		inst.Status.Phase = rdbopsv1alpha1.PhaseCreating
		if err := r.Status().Update(ctx, inst); err != nil {
			return ctrl.Result{}, err
		}
	}

	fields, err := unmarshalFields(inst.Spec.Fields)
	if err != nil {
		return r.fail(ctx, inst, fmt.Errorf("invalid spec.fields: %w", err))
	}

	// Pre-create idempotency: if a resource with the same hostname already
	// exists in Radibase, adopt it instead of creating a duplicate.
	if hostname, _ := fields["hostname"].(string); hostname != "" {
		if existingID, err := rdb.FindByField(ctx, inst.Spec.Type, "hostname", hostname); err == nil && existingID != "" {
			log.Info("adopting existing Radibase resource", "type", inst.Spec.Type, "hostname", hostname, "id", existingID)
			return r.recordRadibaseID(ctx, repo, inst, existingID, "adopt")
		}
	}

	if repo.Spec.DryRun {
		log.Info("DryRun=true; skipping rdb create", "type", inst.Spec.Type)
		return r.recordRadibaseID(ctx, repo, inst, "dry-run-fake-id", "dry-run")
	}

	id, err := rdb.CreateResource(ctx, inst.Spec.Type, fields)
	if err != nil {
		return r.fail(ctx, inst, fmt.Errorf("rdb create: %w", err))
	}
	return r.recordRadibaseID(ctx, repo, inst, id, "create")
}

func (r *RadibaseInstanceReconciler) handleDelete(
	ctx context.Context,
	inst *rdbopsv1alpha1.RadibaseInstance,
	rdb *rdbcli.Client,
) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	if !containsFinalizer(inst.Finalizers, rdbopsv1alpha1.FinalizerName) {
		return ctrl.Result{}, nil
	}

	if inst.Status.RadibaseID != "" {
		log.Info("deleting Radibase resource", "type", inst.Spec.Type, "id", inst.Status.RadibaseID)
		if err := rdb.DeleteResource(ctx, inst.Spec.Type, inst.Status.RadibaseID, ""); err != nil {
			inst.Status.Phase = rdbopsv1alpha1.PhaseDeleting
			inst.Status.LastError = err.Error()
			_ = r.Status().Update(ctx, inst)
			return ctrl.Result{RequeueAfter: 1 * time.Minute}, err
		}
	}

	inst.Finalizers = removeString(inst.Finalizers, rdbopsv1alpha1.FinalizerName)
	if err := r.Update(ctx, inst); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// recordRadibaseID does the two-step writeback: K8s status first, then git commit.
func (r *RadibaseInstanceReconciler) recordRadibaseID(
	ctx context.Context,
	repo *rdbopsv1alpha1.RadibaseGitRepo,
	inst *rdbopsv1alpha1.RadibaseInstance,
	id, source string,
) (ctrl.Result, error) {
	// Step A: persist to etcd FIRST so we never lose the ID.
	inst.Status.RadibaseID = id
	inst.Status.Phase = rdbopsv1alpha1.PhaseCreated
	inst.Status.LastError = ""
	now := metav1.Now()
	inst.Status.LastReconcile = &now
	inst.Status.ObservedGeneration = inst.Generation
	if err := r.Status().Update(ctx, inst); err != nil {
		return ctrl.Result{}, err
	}

	// Step B: writeback to git. Failure here is recoverable on next reconcile.
	if err := r.writebackRadibaseID(ctx, repo, inst); err != nil {
		// don't fail the reconcile — etcd already has the ID; we'll retry git push.
		logf.FromContext(ctx).Error(err, "git writeback failed; will retry")
		return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}
	_ = source // currently only used by callers as commit-message context
	return ctrl.Result{RequeueAfter: requeueAfterSteady}, nil
}

func (r *RadibaseInstanceReconciler) writebackRadibaseID(
	ctx context.Context,
	repo *rdbopsv1alpha1.RadibaseGitRepo,
	inst *rdbopsv1alpha1.RadibaseInstance,
) error {
	if inst.Status.RadibaseID == "" {
		return nil
	}
	gitPath, ok := inst.Annotations[rdbopsv1alpha1.AnnotationGitPath]
	if !ok || gitPath == "" {
		return fmt.Errorf("missing %s annotation; cannot map back to file", rdbopsv1alpha1.AnnotationGitPath)
	}

	auth, err := r.resolveGitAuthForRepo(ctx, repo)
	if err != nil {
		return err
	}
	localPath := filepath.Join(RepoCacheRoot, string(repo.UID))
	gr := &rdbgit.Repo{
		URL:       repo.Spec.URL,
		Branch:    branchOrDefault(repo.Spec.Branch),
		LocalPath: localPath,
		Auth:      auth,
	}
	if err := gr.Sync(ctx); err != nil {
		return fmt.Errorf("git sync before writeback: %w", err)
	}
	abs := filepath.Join(localPath, gitPath)
	if err := rdbgit.InjectRadibaseID(abs, inst.Status.RadibaseID); err != nil {
		return err
	}
	msg := fmt.Sprintf(
		"rdbops: record radibaseId for %s\n\nVM: %s\nRadibaseID: %s\n",
		inst.Name, inst.Name, inst.Status.RadibaseID,
	)
	commit, err := gr.CommitAndPush(ctx, msg, rdbgit.Author{
		Name:  authorOrDefault(repo.Spec.Author.Name, "rdbops-bot"),
		Email: authorOrDefault(repo.Spec.Author.Email, "rdbops-bot@radibase.com"),
	}, []string{gitPath})
	if err != nil {
		return err
	}
	inst.Status.GitCommit = commit
	return r.Status().Update(ctx, inst)
}

func (r *RadibaseInstanceReconciler) fetchRepo(ctx context.Context, name string) (*rdbopsv1alpha1.RadibaseGitRepo, error) {
	if name == "" {
		return nil, fmt.Errorf("spec.repoRef is empty")
	}
	var repo rdbopsv1alpha1.RadibaseGitRepo
	if err := r.Get(ctx, types.NamespacedName{Name: name}, &repo); err != nil {
		return nil, err
	}
	return &repo, nil
}

func (r *RadibaseInstanceReconciler) buildRDBClient(ctx context.Context, repo *rdbopsv1alpha1.RadibaseGitRepo) (*rdbcli.Client, error) {
	ns := repo.Spec.RadibaseAccount.BearerTokenSecret.Namespace
	if ns == "" {
		ns = OperatorNamespace
	}
	var sec corev1.Secret
	err := r.Get(ctx, types.NamespacedName{Namespace: ns, Name: repo.Spec.RadibaseAccount.BearerTokenSecret.Name}, &sec)
	if err != nil {
		return nil, err
	}
	keyName := repo.Spec.RadibaseAccount.BearerTokenSecret.Key
	if keyName == "" {
		keyName = "token"
	}
	tokenBytes, ok := sec.Data[keyName]
	if !ok || len(tokenBytes) == 0 {
		return nil, fmt.Errorf("secret %s has no key %q", sec.Name, keyName)
	}
	return rdbcli.New("", string(tokenBytes), repo.Spec.RadibaseAccount.BaseURL, 0), nil
}

func (r *RadibaseInstanceReconciler) resolveGitAuthForRepo(ctx context.Context, repo *rdbopsv1alpha1.RadibaseGitRepo) (interface {
	Name() string
	String() string
}, error) {
	// Re-uses RadibaseGitRepoReconciler.resolveGitAuth shape, replicated here
	// to keep packages decoupled. (Both pull a Secret + AuthFromSecret.)
	ns := repo.Spec.GitCredentials.Namespace
	if ns == "" {
		ns = OperatorNamespace
	}
	var sec corev1.Secret
	if err := r.Get(ctx, types.NamespacedName{Namespace: ns, Name: repo.Spec.GitCredentials.Name}, &sec); err != nil {
		return nil, err
	}
	auth, err := rdbgit.AuthFromSecret(sec.Data)
	if err != nil {
		return nil, err
	}
	return auth, nil
}

// markCreated is the steady-state status refresh.
func (r *RadibaseInstanceReconciler) markCreated(ctx context.Context, inst *rdbopsv1alpha1.RadibaseInstance) (ctrl.Result, error) {
	if inst.Status.Phase == rdbopsv1alpha1.PhaseCreated {
		return ctrl.Result{RequeueAfter: requeueAfterSteady}, nil
	}
	inst.Status.Phase = rdbopsv1alpha1.PhaseCreated
	now := metav1.Now()
	inst.Status.LastReconcile = &now
	if err := r.Status().Update(ctx, inst); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: requeueAfterSteady}, nil
}

func (r *RadibaseInstanceReconciler) fail(ctx context.Context, inst *rdbopsv1alpha1.RadibaseInstance, err error) (ctrl.Result, error) {
	inst.Status.Phase = rdbopsv1alpha1.PhaseFailed
	inst.Status.LastError = err.Error()
	now := metav1.Now()
	inst.Status.LastReconcile = &now
	if uerr := r.Status().Update(ctx, inst); uerr != nil && !apierrors.IsConflict(uerr) {
		return ctrl.Result{}, uerr
	}
	return ctrl.Result{RequeueAfter: 2 * time.Minute}, nil
}

func (r *RadibaseInstanceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&rdbopsv1alpha1.RadibaseInstance{}).
		Named("radibaseinstance").
		Complete(r)
}

// --- helpers ---

func unmarshalFields(raw *runtime.RawExtension) (map[string]any, error) {
	if raw == nil || len(raw.Raw) == 0 {
		return nil, fmt.Errorf("spec.fields is empty")
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw.Raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func containsFinalizer(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func removeString(list []string, target string) []string {
	out := list[:0]
	for _, s := range list {
		if s != target {
			out = append(out, s)
		}
	}
	return out
}

func allowedSlice() []string {
	out := make([]string, 0, len(AllowedTypes))
	for k := range AllowedTypes {
		out = append(out, k)
	}
	return out
}

func authorOrDefault(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
