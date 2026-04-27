/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0
*/

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// DeletePolicy controls what happens to the underlying Radibase resource when
// the YAML manifest is removed from the GitOps repo.
// +kubebuilder:validation:Enum=Delete;Orphan
type DeletePolicy string

const (
	DeletePolicyDelete DeletePolicy = "Delete"
	DeletePolicyOrphan DeletePolicy = "Orphan"
)

type RadibaseInstanceSyncPolicy struct {
	// +optional
	// +kubebuilder:default=Delete
	DeletePolicy DeletePolicy `json:"deletePolicy,omitempty"`

	// DriftDetection enables periodic comparison between the spec and the
	// real resource state in Radibase. Disabled in phase 1.
	// +optional
	// +kubebuilder:default=false
	DriftDetection bool `json:"driftDetection,omitempty"`
}

type RadibaseInstanceSpec struct {
	// Type is the Radibase resource kind. Phase 1 only accepts "client_vm".
	// +required
	// +kubebuilder:validation:Enum=client_vm
	Type string `json:"type"`

	// Fields is a pass-through field map forwarded to rdb-cli when the
	// resource is created. Schema is intentionally untyped because rdb-cli
	// already validates against its embedded form definitions.
	// +required
	// +kubebuilder:pruning:PreserveUnknownFields
	Fields *runtime.RawExtension `json:"fields"`

	// +optional
	SyncPolicy RadibaseInstanceSyncPolicy `json:"syncPolicy,omitempty"`

	// RepoRef is the name of the RadibaseGitRepo that owns this instance.
	// +required
	RepoRef string `json:"repoRef"`
}

// Phase enum.
// +kubebuilder:validation:Enum=Pending;Creating;Created;UpdateDeferred;Failed;Deleting;ManualOverride
type RadibaseInstancePhase string

const (
	PhasePending        RadibaseInstancePhase = "Pending"
	PhaseCreating       RadibaseInstancePhase = "Creating"
	PhaseCreated        RadibaseInstancePhase = "Created"
	PhaseUpdateDeferred RadibaseInstancePhase = "UpdateDeferred"
	PhaseFailed         RadibaseInstancePhase = "Failed"
	PhaseDeleting       RadibaseInstancePhase = "Deleting"
	PhaseManualOverride RadibaseInstancePhase = "ManualOverride"
)

type RadibaseInstanceStatus struct {
	// RadibaseID is the cloud-API identifier returned after a successful
	// create. Write-once: the operator never overwrites a non-empty value.
	// +optional
	RadibaseID string `json:"radibaseId,omitempty"`

	// +optional
	Phase RadibaseInstancePhase `json:"phase,omitempty"`

	// +optional
	LastError string `json:"lastError,omitempty"`

	// ObservedHash is sha256 of the canonicalized spec; used to detect
	// modifications that require re-reconciliation.
	// +optional
	ObservedHash string `json:"observedHash,omitempty"`

	// GitCommit is the commit SHA at which the writeback of RadibaseID was
	// pushed back to the GitOps repo.
	// +optional
	GitCommit string `json:"gitCommit,omitempty"`

	// +optional
	LastReconcile *metav1.Time `json:"lastReconcile,omitempty"`

	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=rvm
// +kubebuilder:printcolumn:name="Type",type=string,JSONPath=`.spec.type`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="RadibaseID",type=string,JSONPath=`.status.radibaseId`
// +kubebuilder:printcolumn:name="Repo",type=string,JSONPath=`.spec.repoRef`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

type RadibaseInstance struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec RadibaseInstanceSpec `json:"spec"`

	// +optional
	Status RadibaseInstanceStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

type RadibaseInstanceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []RadibaseInstance `json:"items"`
}

// FinalizerName is added to RadibaseInstance CRs so the operator gets a
// chance to delete the external Radibase resource before K8s deletes the CR.
const FinalizerName = "rdbops.radibase.com/finalizer"

// Annotation keys used by the controllers.
const (
	AnnotationGitPath   = "rdbops.radibase.com/git-path"
	AnnotationGitCommit = "rdbops.radibase.com/git-commit"
	AnnotationLockedBy  = "rdbops.radibase.com/locked-by"
	LabelRepo           = "rdbops.radibase.com/repo"
)

func init() {
	SchemeBuilder.Register(&RadibaseInstance{}, &RadibaseInstanceList{})
}
