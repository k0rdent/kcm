// Copyright 2026
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package v1beta2

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
)

// +kubebuilder:validation:MinProperties=0

// ServiceSpec contains all the spec related to deployment of services.
//
// Compared to v1beta1 it has no provider-specific fields: everything Sveltos-specific
// (syncMode, priority, policyRefs, ...) lives in provider.config.
type ServiceSpec struct {
	// +optional

	// provider is the definition of the provider to use to deploy services.
	Provider kcmv1.StateManagementProviderConfig `json:"provider,omitempty,omitzero"`
	// +optional

	// reconciliation controls whether the services defined in this spec are reconciled.
	// Active, the default when unset, reconciles them as usual.
	// Paused stops every ServiceSet created for this spec from rolling out any change:
	// services already deployed keep running untouched, changes made to the services
	// while paused are held back and applied once reconciliation is set back to Active,
	// and the status of the services stays as it was when the pause took effect.
	// Pausing does not prevent deletion: deleting the object or a ServiceSet still
	// removes the services it deployed.
	Reconciliation kcmv1.ServicesReconciliation `json:"reconciliation,omitempty"`
	// +listType=map
	// +listMapKey=name
	// +listMapKey=namespace
	// +optional
	// +kubebuilder:validation:MinItems=0

	// services is a list of services created via ServiceTemplates
	// that could be installed on the target cluster.
	Services []kcmv1.Service `json:"services,omitempty"`
}

// +kubebuilder:validation:MinProperties=0

// MultiClusterServiceSpec defines the desired state of MultiClusterService
type MultiClusterServiceSpec struct {
	// +optional

	// clusterSelector identifies target clusters to manage services on.
	ClusterSelector metav1.LabelSelector `json:"clusterSelector,omitempty,omitzero"`
	// +listType=atomic
	// +optional
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:MinItems=0

	// dependsOn is a list of other MultiClusterServices this one depends on.
	DependsOn []string `json:"dependsOn,omitempty"`
	// +optional

	// serviceSpec is spec related to deployment of services.
	ServiceSpec ServiceSpec `json:"serviceSpec,omitempty,omitzero"`
	// +optional

	// keepServicesOnSelectorMismatch indicates whether ServiceSets owned by
	// this MultiClusterService should be preserved on clusters whose labels
	// no longer match ClusterSelector, including the case where
	// ClusterSelector is cleared. When true, services already deployed on
	// such clusters keep running, enabling per-cluster opt-in rollouts driven
	// by selector changes.
	KeepServicesOnSelectorMismatch bool `json:"keepServicesOnSelectorMismatch,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=mcs
// +kubebuilder:printcolumn:name="Clusters",type="string",JSONPath=`.status.conditions[?(@.type=="ClusterInReadyState")].message`,description="Number of ready out of total selected clusters",priority=0
// +kubebuilder:printcolumn:name="provider",type=string,JSONPath=`.spec.serviceSpec.provider.name`,description="StateManagementProvider name",priority=0
// +kubebuilder:printcolumn:name="self-management",type=boolean,JSONPath=`.spec.serviceSpec.provider.selfManagement`,description="Is the MultiClusterService for self-management",priority=0
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`,description="Time elapsed since object creation",priority=0

// MultiClusterService is the Schema for the multiclusterservices API
type MultiClusterService struct {
	metav1.TypeMeta `json:",inline"`
	// +optional

	// metadata contains the object metadata
	metav1.ObjectMeta `json:"metadata,omitempty"`
	// +optional

	// spec defines the desired state
	Spec MultiClusterServiceSpec `json:"spec,omitempty"`
	// +optional

	// status describes the observed state
	Status kcmv1.MultiClusterServiceStatus `json:"status,omitempty,omitzero"`
}

// +kubebuilder:object:root=true

// MultiClusterServiceList contains a list of MultiClusterService
type MultiClusterServiceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []MultiClusterService `json:"items"`
}

func init() {
	SchemeBuilder.Register(&MultiClusterService{}, &MultiClusterServiceList{})
}
