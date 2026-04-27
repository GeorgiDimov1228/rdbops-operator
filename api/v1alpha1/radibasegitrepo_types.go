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
)

type SecretRef struct {
	// +required
	Name string `json:"name"`

	// +optional
	Namespace string `json:"namespace,omitempty"`

	// +optional
	// +kubebuilder:default=token
	Key string `json:"key,omitempty"`
}

type RadibaseAccountRef struct {
	// +required
	BearerTokenSecret SecretRef `json:"bearerTokenSecret"`

	// +optional
	// +kubebuilder:default="https://box.radibase.com/api"
	BaseURL string `json:"baseURL,omitempty"`
}

type GitAuthor struct {
	// +optional
	// +kubebuilder:default=rdbops-bot
	Name string `json:"name,omitempty"`

	// +optional
	// +kubebuilder:default=rdbops-bot@radibase.com
	Email string `json:"email,omitempty"`
}

type RadibaseGitRepoSpec struct {
	// +required
	URL string `json:"url"`

	// +optional
	// +kubebuilder:default=main
	Branch string `json:"branch,omitempty"`

	// +optional
	// +kubebuilder:default=instances/
	InstancesPath string `json:"instancesPath,omitempty"`

	// +optional
	// +kubebuilder:default=60
	// +kubebuilder:validation:Minimum=10
	SyncIntervalSec int32 `json:"syncIntervalSec,omitempty"`

	// +required
	GitCredentials SecretRef `json:"gitCredentials"`

	// +required
	RadibaseAccount RadibaseAccountRef `json:"radibaseAccount"`

	// +optional
	Author GitAuthor `json:"author,omitempty"`

	// +optional
	// +kubebuilder:default=false
	DryRun bool `json:"dryRun,omitempty"`

	// TargetNamespace is the namespace where RadibaseInstance CRs are
	// materialized. Defaults to the operator's own namespace.
	// +optional
	TargetNamespace string `json:"targetNamespace,omitempty"`
}

type RadibaseGitRepoStatus struct {
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`

	// +optional
	LastSyncCommit string `json:"lastSyncCommit,omitempty"`

	// Phase: Initializing | Active | Failed
	// +optional
	Phase string `json:"phase,omitempty"`

	// +optional
	KnownInstances int32 `json:"knownInstances,omitempty"`

	// +optional
	LastError string `json:"lastError,omitempty"`

	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:printcolumn:name="URL",type=string,JSONPath=`.spec.url`
// +kubebuilder:printcolumn:name="Branch",type=string,JSONPath=`.spec.branch`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Instances",type=integer,JSONPath=`.status.knownInstances`
// +kubebuilder:printcolumn:name="LastSync",type=date,JSONPath=`.status.lastSyncTime`

type RadibaseGitRepo struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec RadibaseGitRepoSpec `json:"spec"`

	// +optional
	Status RadibaseGitRepoStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

type RadibaseGitRepoList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []RadibaseGitRepo `json:"items"`
}

func init() {
	SchemeBuilder.Register(&RadibaseGitRepo{}, &RadibaseGitRepoList{})
}
