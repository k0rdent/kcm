// Copyright 2024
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

package v1beta1

import (
	corev1 "k8s.io/api/core/v1"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type ServiceType string

const (
	// ServiceSetKind is the string representation of the ServiceSet.
	ServiceSetKind = "ServiceSet"
	// ServiceSetFinalizer is the finalizer for ServiceSet
	ServiceSetFinalizer = "k0rdent.mirantis.com/service-set"

	// ServiceStateDeployed is the state when the Service is deployed
	ServiceStateDeployed = "Deployed"
	// ServiceStateFailed is the state when the Service is failed
	ServiceStateFailed = "Failed"
	// ServiceStateNotDeployed is the state when the Service is not deployed
	ServiceStateNotDeployed = "Pending"
	// ServiceStateProvisioning is the state when the Service is being provisioned
	ServiceStateProvisioning = "Provisioning"
	// ServiceStateDeleting is the state when the Service is being deleted
	ServiceStateDeleting = "Deleting"
	// ServiceStateDeleted is the state when the Service has been deleted
	ServiceStateDeleted = "Deleted"
	// ServiceStateOrphaning is the state of a Service of a ServiceSet being deleted with the
	// [ServiceSetOrphanServicesOnDeleteAnnotation]: the ServiceSet stops managing the Service,
	// which is left deployed on the cluster.
	ServiceStateOrphaning = "Orphaning"

	// ServiceTypeHelm is the type for Helm Service
	ServiceTypeHelm ServiceType = "Helm"
	// ServiceTypeKustomize is the type for Kustomize Service
	ServiceTypeKustomize ServiceType = "Kustomize"
	// ServiceTypeResource is the type for Resource Service
	ServiceTypeResource ServiceType = "Resource"

	// ServiceSetProfileCondition is the condition type for ServiceSet profile
	ServiceSetProfileCondition = "ServiceSetProfile"
	// ServiceSetProfileNotReadyReason is the reason for the profile is not ready
	ServiceSetProfileNotReadyReason = "ServiceSetProfileNotReady"
	// ServiceSetProfileNotReadyMessage is the message for the profile is not ready
	ServiceSetProfileNotReadyMessage = "Profile is not ready"
	// ServiceSetProfileReadyReason is the reason for the profile is ready
	ServiceSetProfileReadyReason = "ServiceSetProfileReady"
	// ServiceSetProfileReadyMessage is the message for the profile is ready
	ServiceSetProfileReadyMessage = "Profile is ready"

	// ServiceSetStatusesCollectedCondition is the condition type for ServiceSet statuses collection
	ServiceSetStatusesCollectedCondition = "ServiceSetStatusesCollected"
	// ServiceSetStatusesCollectedReason is the reason for the statuses collection is ready
	ServiceSetStatusesCollectedReason = "ServiceSetStatusesCollected"
	// ServiceSetStatusesCollectedMessage is the message for the statuses collection is ready
	ServiceSetStatusesCollectedMessage = "Statuses collected"
	// ServiceSetStatusesNotCollectedReason is the reason for the statuses collection is not ready
	ServiceSetStatusesNotCollectedReason = "ServiceSetStatusesNotCollected"
	// ServiceSetStatusesNotCollectedMessage is the message for the statuses collection is not ready
	ServiceSetStatusesNotCollectedMessage = "Statuses not collected"

	// ServiceSetProfileBuildFailedReason is the reason for the profile build failed
	ServiceSetProfileBuildFailedReason = "ServiceSetProfileBuildFailed"
	// ServiceSetHelmChartsBuildFailedReason is the reason for the Helm charts build failed
	ServiceSetHelmChartsBuildFailedReason = "ServiceSetHelmChartsBuildFailed"
	// ServiceSetKustomizationRefsBuildFailedReason is the reason for the Kustomization build failed
	ServiceSetKustomizationRefsBuildFailedReason = "ServiceSetKustomizationRefsBuildFailed"
	// ServiceSetPolicyRefsBuildFailedReason is the reason for the PolicyRefs build failed
	ServiceSetPolicyRefsBuildFailedReason = "ServiceSetPolicyRefsBuildFailed"

	// ServiceSetHelmChartsBuildFailedEvent indicates the event for Helm charts build failed
	ServiceSetHelmChartsBuildFailedEvent = "ServiceSetHelmChartsBuildFailed"
	// ServiceSetKustomizationRefsBuildFailedEvent indicates the event for Kustomization build failed
	ServiceSetKustomizationRefsBuildFailedEvent = "ServiceSetKustomizationBuildFailed"
	// ServiceSetPolicyRefsBuildFailedEvent indicates the event for PolicyRefs build failed
	ServiceSetPolicyRefsBuildFailedEvent = "ServiceSetPolicyRefsBuildFailed"
	// ServiceSetProfileBuildFailedEvent indicates the event for Profile build failed
	ServiceSetProfileBuildFailedEvent = "ServiceSetProfileBuildFailed"
	// ServiceSetEnsureProfileFailedEvent indicates the event for Profile create or update failed
	ServiceSetEnsureProfileFailedEvent = "ServiceSetEnsureProfileFailed"
	// ServiceSetEnsureProfileSuccessEvent indicates the event for Profile create or update succeeded
	ServiceSetEnsureProfileSuccessEvent = "ServiceSetEnsureProfileSuccess"
	// ServiceSetCollectServiceStatusesSuccessEvent indicates the event for services status collection succeeded
	ServiceSetCollectServiceStatusesSuccessEvent = "ServiceSetCollectServiceStatusesSuccess"
	// ServiceSetCollectServiceStatusesFailedEvent indicates the event for services status collection failed
	ServiceSetCollectServiceStatusesFailedEvent = "ServiceSetCollectServiceStatusesFailed"
	// ServiceSetPausedEvent indicates the event for the reconciliation of services being paused
	ServiceSetPausedEvent = "ServiceSetPaused"
	// ServiceSetResumedEvent indicates the event for the reconciliation of services being resumed
	ServiceSetResumedEvent = "ServiceSetResumed"

	// ServiceSetPausedMessage is the message of the Paused condition of a paused ServiceSet
	ServiceSetPausedMessage = "Reconciliation of services is paused"
	// ServiceSetNotPausedMessage is the message of the Paused condition of a ServiceSet that is not paused
	ServiceSetNotPausedMessage = "Reconciliation of services is active"

	ServiceSetReconcileEventAction              = "Reconcile"
	ServiceSetEnsureProfileEventAction          = "EnsureProfile"
	ServiceSetBuildProfileEventAction           = "BuildProfile"
	ServiceSetBuildHelmChartsEventAction        = "BuildHelmCharts"
	ServiceSetBuildKustomizationRefsEventAction = "BuildKustomizationRefs"
	ServiceSetBuildPolicyRefsEventAction        = "BuildPolicyRefs"
	ServiceSetCollectServiceStatusesEventAction = "CollectServiceStatuses"

	// ServiceSetIsBeingDeletedEvent indicates the event for services set being deleted.
	ServiceSetIsBeingDeletedEvent = "ServiceSetIsBeingDeleted"
	// ServiceSetOrphaningServicesEvent indicates the event for a ServiceSet being deleted while
	// leaving its services deployed, see [ServiceSetOrphanServicesOnDeleteAnnotation].
	ServiceSetOrphaningServicesEvent = "ServiceSetOrphaningServices"

	// ServiceSetPausedAnnotation pauses the reconciliation of the services of a single ServiceSet
	// when present, whatever its value, the same way .spec.reconciliation set to Paused does.
	// Unlike the field, which is set from the owning ClusterDeployment or MultiClusterService,
	// the annotation is never overwritten by KCM, but it is lost if the ServiceSet is recreated.
	ServiceSetPausedAnnotation = "k0rdent.mirantis.com/service-set-paused"

	// ServiceSetOrphanServicesOnDeleteAnnotation, when set to "true" on a ServiceSet, makes the
	// deletion of the ServiceSet leave the services it deployed running on the cluster, instead
	// of removing them. Such orphaned services are adopted by any ServiceSet that later deploys
	// the same services to the same cluster. Any other value, or no annotation, removes the
	// services along with the ServiceSet.
	//
	// It is taken into account only if it is set before the deletion of the ServiceSet starts
	// removing the services; setting it later saves only what has not been removed yet. It works
	// whether the reconciliation of the services of the ServiceSet is paused or not.
	ServiceSetOrphanServicesOnDeleteAnnotation = "k0rdent.mirantis.com/orphan-services-on-delete"
)

type ServiceSetOperation string

const (
	ServiceSetOperationCreate ServiceSetOperation = "create"
	ServiceSetOperationUpdate ServiceSetOperation = "update"
	ServiceSetOperationNone   ServiceSetOperation = "none"
)

// ServiceSetSpec defines the desired state of ServiceSet
type ServiceSetSpec struct {
	// +required
	// +kubebuilder:validation:MinLength=0

	// cluster is the name of the ClusterDeployment. Empty value means self-managed cluster.
	Cluster string `json:"cluster"`
	// +optional
	// +kubebuilder:validation:MinLength=1

	// multiClusterService is the name of the MultiClusterService
	MultiClusterService string `json:"multiClusterService,omitempty"`
	// +required

	// provider is the definition of the provider to use to deploy services defined in the ServiceSet.
	Provider StateManagementProviderConfig `json:"provider,omitempty,omitzero"`
	// +optional

	// reconciliation controls whether the services of the ServiceSet are reconciled.
	// It is set from the ClusterDeployment or MultiClusterService the ServiceSet belongs to.
	// To pause a single ServiceSet, set the k0rdent.mirantis.com/service-set-paused
	// annotation on it instead: the field is overwritten from the owning object.
	Reconciliation ServicesReconciliation `json:"reconciliation,omitempty"`
	// +listType=atomic
	// +optional
	// +kubebuilder:validation:MinItems=0

	// services is the list of services to deploy.
	Services []ServiceWithValues `json:"services,omitempty"`
}

// +kubebuilder:validation:MinProperties=1

// StateManagementProviderConfig contains all the spec related to the state management provider.
type StateManagementProviderConfig struct {
	// +optional

	// config is the provider-specific configuration applied to the produced objects.
	Config *apiextv1.JSON `json:"config,omitempty"`
	// +kubebuilder:validation:XValidation:rule="oldSelf == '' || self == oldSelf",message="Provider name is immutable once set"
	// +optional
	// +kubebuilder:validation:MinLength=1

	// name is the name of the [StateManagementProvider] object.
	Name string `json:"name,omitempty"`
	// +optional

	// selfManagement flag defines whether resources must be deployed to the management cluster itself.
	// This field is ignored if set for ClusterDeployment.
	SelfManagement bool `json:"selfManagement,omitempty"`
}

type ServiceWithValues struct {
	// +optional

	// helmOptions are the options to be passed to the provider for helm installation or updates
	HelmOptions *ServiceHelmOptions `json:"helmOptions,omitempty,omitzero"`
	// +optional
	// +kubebuilder:validation:MinLength=1

	// version is the version of the service.
	Version string `json:"version,omitempty"`
	// +kubebuilder:validation:Enum:=Install;Uninstall
	// +optional

	// helmAction specifies the action on a Helm chart
	HelmAction string `json:"helmAction,omitempty"`
	// +required
	// +kubebuilder:validation:MinLength=1

	// name is the name of the service. If the ServiceTemplate is backed by Helm chart,
	// then the name is the name of the Helm release.
	Name string `json:"name,omitempty"`
	// +required
	// +kubebuilder:validation:MinLength=0

	// namespace is the namespace where the service is deployed. If the ServiceTemplate
	// is backed by Helm chart, then the namespace is the namespace where the Helm release is deployed.
	// Empty value means default namespace.
	Namespace string `json:"namespace"`
	// +required
	// +kubebuilder:validation:MinLength=1

	// template is the name of the ServiceTemplate to use to deploy the service.
	Template string `json:"template,omitempty"`
	// +optional
	// +kubebuilder:validation:MinLength=1

	// values is the values to pass to the ServiceTemplate.
	Values string `json:"values,omitempty"`
	// +listType=atomic
	// +optional
	// +kubebuilder:validation:MinItems=0

	// valuesFrom is the list of sources of the values to pass to the ServiceTemplate.
	ValuesFrom []ValuesFrom `json:"valuesFrom,omitempty"`
}

// ValuesFrom is the source of the values to pass to the ServiceTemplate. The source
// can be a ConfigMap or a Secret located in the same namespace as the ServiceSet.
type ValuesFrom struct {
	// +kubebuilder:validation:Enum=ConfigMap;Secret
	// +required

	// kind is the kind of the source.
	Kind string `json:"kind,omitempty"`
	// +required
	// +kubebuilder:validation:MinLength=1

	// name is the name of the source.
	Name string `json:"name,omitempty"`
}

// +kubebuilder:validation:MinProperties=1

// ServiceSetStatus defines the observed state of ServiceSet
type ServiceSetStatus struct {
	// +optional

	// cluster contains [k8s.io/api/core/v1.ObjectReference] to the cluster object.
	Cluster *corev1.ObjectReference `json:"cluster,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	// +kubebuilder:validation:MinItems=0

	// conditions is a list of conditions for the ServiceSet
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MinItems=0

	// services is a list of Service states in the ServiceSet
	Services []ServiceState `json:"services,omitempty"`
	// +optional

	// provider is the state of the provider
	Provider ProviderState `json:"provider,omitempty,omitzero"`

	// +optional

	// deployed indicates whether all services were successfully deployed
	Deployed bool `json:"deployed,omitempty"`
}

// +kubebuilder:validation:MinProperties=1

// ProviderState is the state of the provider
type ProviderState struct {
	// +optional

	// ready is true if the provider is ready
	Ready bool `json:"ready,omitempty"`
	// +optional

	// suspended is true if the provider is suspended
	Suspended bool `json:"suspended,omitempty"`
}

// ServiceState is the state of a Service
type ServiceState struct {
	// +required

	// lastStateTransitionTime is the time the State was last transitioned
	LastStateTransitionTime *metav1.Time `json:"lastStateTransitionTime,omitempty"`
	// +optional
	// +kubebuilder:validation:MinLength=1

	// version is the version of the Service
	Version string `json:"version,omitempty"`
	// +kubebuilder:validation:Enum=Helm;Kustomize;Resource
	// +required

	// type is the type of the deployment method for the Service
	Type ServiceType `json:"type,omitempty"`
	// +required
	// +kubebuilder:validation:MinLength=1

	// name is the name of the Service
	Name string `json:"name,omitempty"`
	// +required
	// +kubebuilder:validation:MinLength=0

	// namespace is the namespace of the Service. Empty value means default namespace.
	Namespace string `json:"namespace"`
	// +required
	// +kubebuilder:validation:MinLength=1

	// template is the name of the ServiceTemplate used to deploy the Service
	Template string `json:"template,omitempty"`
	// +kubebuilder:validation:Enum=Deployed;Provisioning;Failed;Pending;Deleting;Deleted;Orphaning
	// +required

	// state is the state of the Service
	State string `json:"state,omitempty"`
	// +optional
	// +kubebuilder:validation:MinLength=1

	// failureMessage is the reason why the Service failed to deploy
	FailureMessage string `json:"failureMessage,omitempty"`
	// +optional
	// +kubebuilder:validation:MinLength=1

	// lastDeployedHash is the verifier's fingerprint of the provider-side
	// configuration this service was most recently confirmed Deployed at.
	// Used to recognise that a progressing state reported by the provider is
	// transient noise from an unrelated apply (rather than a real change to
	// this service) and to promote back to Deployed safely.
	LastDeployedHash string `json:"lastDeployedHash,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	// +kubebuilder:validation:MinItems=0

	// conditions is a list of conditions for the Service
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="cluster",type=string,JSONPath=`.spec.cluster`,description="Corresponding ClusterDeployment name",priority=0
// +kubebuilder:printcolumn:name="multiClusterServer",type=string,JSONPath=`.spec.multiClusterService`,description="Corresponding MultiClusterService name",priority=0
// +kubebuilder:printcolumn:name="Services",type="string",JSONPath=`.status.conditions[?(@.type=="ServicesInReadyState")].message`,description="Number of ready out of total services",priority=0
// +kubebuilder:printcolumn:name="provider",type=string,JSONPath=`.spec.provider.name`,description="StateManagementProvider name",priority=0
// +kubebuilder:printcolumn:name="self-management",type=boolean,JSONPath=`.spec.provider.selfManagement`,description="Is the ServiceSet for self-management",priority=0
// +kubebuilder:printcolumn:name="age",type=date,JSONPath=`.metadata.creationTimestamp`,description="Time elapsed since object creation",priority=0

// ServiceSet is the Schema for the servicesets API
type ServiceSet struct {
	metav1.TypeMeta `json:",inline"`
	// +optional

	// metadata contains the object metadata
	metav1.ObjectMeta `json:"metadata,omitempty"`
	// +required

	// spec defines the desired state
	Spec ServiceSetSpec `json:"spec,omitempty,omitzero"`
	// +optional

	// status describes the observed state
	Status ServiceSetStatus `json:"status,omitempty,omitzero"`
}

// +kubebuilder:object:root=true

// ServiceSetList contains a list of ServiceSet
type ServiceSetList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ServiceSet `json:"items"`
}

func init() {
	SchemeBuilder.Register(&ServiceSet{}, &ServiceSetList{})
}
