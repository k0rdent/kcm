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
	addoncontrollerv1beta1 "github.com/projectsveltos/addon-controller/api/v1beta1"
	libsveltosv1beta1 "github.com/projectsveltos/libsveltos/api/v1beta1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// MultiClusterServiceFinalizer is finalizer applied to MultiClusterService objects.
	MultiClusterServiceFinalizer = "k0rdent.mirantis.com/multicluster-service"
	// MultiClusterServiceKind is the string representation of a MultiClusterServiceKind.
	MultiClusterServiceKind = "MultiClusterService"
)

const (
	// SveltosProfileReadyCondition indicates if the Sveltos Profile is ready.
	SveltosProfileReadyCondition = "SveltosProfileReady"
	// SveltosClusterProfileReadyCondition indicates if the Sveltos ClusterProfile is ready.
	SveltosClusterProfileReadyCondition = "SveltosClusterProfileReady"
	// SveltosHelmReleaseReadyCondition indicates if the HelmRelease
	// managed by a Sveltos Profile/ClusterProfile is ready.
	SveltosHelmReleaseReadyCondition = "SveltosHelmReleaseReady"

	// FetchServicesStatusSuccessCondition indicates if status
	// for the deployed services have been fetched successfully.
	FetchServicesStatusSuccessCondition = "FetchServicesStatusSuccess"

	// ServicesInReadyStateCondition shows the number of multiclusterservices or clusterdeployments
	// services that are ready. A service is marked as ready if all its conditions are ready.
	// The format is "<ready-num>/<total-num>", e.g. "2/3" where 2 services of total 3 are ready.
	ServicesInReadyStateCondition = "ServicesInReadyState"

	// ServicesPausedCondition is set to True while the reconciliation of services is paused
	// for any of the ServiceSets of a ClusterDeployment or MultiClusterService, and is
	// removed once none of them is paused.
	ServicesPausedCondition = "ServicesPaused"

	// ClusterInReadyStateCondition shows the number of clusters that are ready.
	// A Cluster is ready if corresponding ClusterDeployment is ready.
	// The format is "<ready-num>/<total-num>", e.g. "2/3" where 2 clusters of total 3 are ready.
	ClusterInReadyStateCondition = "ClusterInReadyState"

	// ServicesReferencesValidationCondition defines the condition of services' references validation.
	ServicesReferencesValidationCondition = "ServicesReferencesValidation"

	// ServicesDependencyValidationCondition defines the condition of services' dependencies.
	ServicesDependencyValidationCondition = "ServicesDependencyValidation"

	// MultiClusterServiceDependencyValidationCondition defines the condition of MultiClusterService dependencies.
	MultiClusterServiceDependencyValidationCondition = "MultiClusterServiceDependencyValidation"

	// MultiClusterServiceDependencyReadyCondition defines the condition of whether every
	// MultiClusterService this one depends on has finished deploying its services to
	// every cluster this MultiClusterService matches.
	MultiClusterServiceDependencyReadyCondition = "MultiClusterServiceDependencyReady"

	// ServiceDependencyReadyCondition is False while a declared service is held at its previous
	// spec in an owned ServiceSet until its dependsOn is deployed at the desired version.
	// Set on both MultiClusterService and ClusterDeployment.
	ServiceDependencyReadyCondition = "ServiceDependencyReady"
)

// Reasons are provided as utility, and not part of the declarative API.
const (
	// ServicesReferencesValidationFailedReason signals that the validation for references related to services (KSM) failed.
	ServicesReferencesValidationFailedReason = "ServicesReferencesValidationFailed"
	// ServicesReferencesValidationSucceededReason signals that the validation for references related to services (KSM) succeeded.
	ServicesReferencesValidationSucceededReason = "ServicesReferencesValidationSucceeded"
	// SveltosProfileNotReadyReason signals that the Sveltos Profile object is not yet ready.
	SveltosProfileNotReadyReason = "SveltosProfileNotReady"
	// SveltosClusterProfileNotReadyReason signals that the Sveltos ClusterProfile object is not yet ready.
	SveltosClusterProfileNotReadyReason = "SveltosClusterProfileNotReady"
	// FetchServicesStatusFailedReason signals that fetching the status of services from Sveltos objects failed.
	FetchServicesStatusFailedReason = "FetchServicesStatusFailed"
	// SveltosHelmReleaseNotReadyReason signals that the helm release managed by Sveltos on target cluster is not yet ready.
	SveltosHelmReleaseNotReadyReason = "SveltosHelmReleaseNotReady"
	// SveltosFeatureReadyReason signals that the feature managed by Sveltos on target cluster is ready.
	SveltosFeatureReadyReason = "SveltosFeatureReady"
	// SveltosFeatureNotReadyReason signals that the feature managed by Sveltos on target cluster is not yet ready.
	SveltosFeatureNotReadyReason = "SveltosFeatureNotReady"
	// MultiClusterServiceDependencyNotReadyReason signals that this MultiClusterService is waiting for
	// a MultiClusterService it depends on to deploy its services to one or more matching clusters.
	MultiClusterServiceDependencyNotReadyReason = "MultiClusterServiceDependencyNotReady"
	// MultiClusterServiceDependencyCheckFailedReason signals that an unexpected error prevented this
	// MultiClusterService from determining whether its MultiClusterService dependencies are ready
	// on one or more matching clusters.
	MultiClusterServiceDependencyCheckFailedReason = "MultiClusterServiceDependencyCheckFailed"
	// ServiceDependencyNotReadyReason signals that a declared service is held back by its dependsOn.
	ServiceDependencyNotReadyReason = "ServiceDependencyNotReady"
)

// Service represents a Service to be deployed.
type Service struct {
	// +optional

	// helmOptions are the options to be passed to the provider for helm installation or updates
	HelmOptions *ServiceHelmOptions `json:"helmOptions,omitempty,omitzero"`
	// +kubebuilder:validation:Enum:=Install;Uninstall
	// +optional

	// helmAction specifies the action to take on a Helm chart
	HelmAction string `json:"helmAction,omitempty"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +required

	// name is the chart release.
	Name string `json:"name,omitempty"`
	// +default="default"
	// +optional
	// +kubebuilder:validation:MinLength=1

	// namespace is the namespace the release will be installed in.
	// It will default to "default" if not provided.
	Namespace string `json:"namespace,omitempty"`
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +required

	// template is a reference to a Template object located in the same namespace.
	Template string `json:"template,omitempty"`
	// +optional
	// +kubebuilder:validation:MinLength=1

	// templateChain defines the ServiceTemplateChain object that will be used to deploy the service
	// along with desired ServiceTemplate version.
	TemplateChain string `json:"templateChain,omitempty"`
	// +optional
	// +kubebuilder:validation:MinLength=1

	// version is the version of the service template.
	Version string `json:"version,omitempty"`
	// +optional
	// +kubebuilder:validation:MinLength=1

	// values is the helm values to be passed to the chart used by the template.
	// The string type is used in order to allow for templating.
	Values string `json:"values,omitempty"`
	// +listType=atomic
	// +optional
	// +kubebuilder:validation:MinItems=0

	// valuesFrom can reference a ConfigMap or Secret containing helm values.
	ValuesFrom []ValuesFrom `json:"valuesFrom,omitempty"`
	// +listType=atomic
	// +optional
	// +kubebuilder:validation:MinItems=0

	// dependsOn specifies a list of other services that this service depends on.
	DependsOn []ServiceDependsOn `json:"dependsOn,omitempty"`
	// +optional

	// disable can be set to disable handling of this service.
	Disable bool `json:"disable,omitempty"`
}

// ServiceDependsOn identifies a service by its release name and namespace.
type ServiceDependsOn struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	// +required

	// name is the release name on target cluster.
	Name string `json:"name,omitempty"`
	// +optional
	// +kubebuilder:validation:MinLength=1

	// namespace is the release namespace on target cluster.
	Namespace string `json:"namespace,omitempty"`
}

// +kubebuilder:validation:MinProperties=1

// serviceHelmOptions provide helm options.
type ServiceHelmOptions struct {
	// +optional

	// enableClientCache is a flag to enable Helm client cache. If it is not specified, it will be set to false.
	EnableClientCache *bool `json:"enableClientCache,omitempty"`
	// +optional

	// dependencyUpdate updates dependencies if they are missing before installing the chart
	DependencyUpdate *bool `json:"dependencyUpdate,omitempty"`
	// +optional

	// wait blocks until all Pods, PVCs, Services, and the minimum number of Pods of a Deployment, StatefulSet, or ReplicaSet
	// are in a ready state before marking the release as successful. It will wait for as long as --timeout
	Wait *bool `json:"wait,omitempty"`
	// +optional

	// waitForJobs blocks until all Jobs complete before marking the release as successful when --wait is enabled.
	// It will wait for as long as --timeout
	WaitForJobs *bool `json:"waitForJobs,omitempty"`
	// +optional

	// createNamespace controls whether to create the release namespace
	//
	// Deprecated: use .installOptions.createNamespace instead.
	CreateNamespace *bool `json:"createNamespace,omitempty"`
	// +optional

	// skipCRDs controls whether CRDs should be installed during install/upgrade operation.
	// By default, CRDs are installed if not already present.
	SkipCRDs *bool `json:"skipCRDs,omitempty"`
	// +optional

	// atomic deletes the installation or upgrade on failure when set.
	// The --wait flag will be set automatically if --atomic is used
	Atomic *bool `json:"atomic,omitempty"`
	// +optional

	// disableHooks prevents hooks from running during install, upgrade, or uninstall
	DisableHooks *bool `json:"disableHooks,omitempty"`
	// +optional

	// disableOpenAPIValidation skips validation of rendered templates against the Kubernetes OpenAPI schema
	DisableOpenAPIValidation *bool `json:"disableOpenAPIValidation,omitempty"`
	// +optional

	// timeout is the time to wait for an individual Kubernetes operation such as a hook Job
	Timeout *metav1.Duration `json:"timeout,omitempty"`
	// +optional

	// skipSchemaValidation determines if JSON schema validation is disabled.
	SkipSchemaValidation *bool `json:"skipSchemaValidation,omitempty"`
	// +optional

	// replace controls whether an existing release name can be reused
	//
	// Deprecated: use .installOptions.replace instead.
	Replace *bool `json:"replace,omitempty"`
	// +optional
	// +kubebuilder:validation:MinProperties=0

	// labels that would be added to release metadata.
	Labels *map[string]string `json:"labels,omitempty"`
	// +optional

	// uninstallOptions are options specific to helm uninstall
	UninstallOptions *addoncontrollerv1beta1.HelmUninstallOptions `json:"uninstallOptions,omitempty"`
	// +optional

	// upgradeOptions are options specific to helm upgrade
	UpgradeOptions *addoncontrollerv1beta1.HelmUpgradeOptions `json:"upgradeOptions,omitempty"`
	// +optional

	// installOptions are options specific to helm install
	InstallOptions *addoncontrollerv1beta1.HelmInstallOptions `json:"installOptions,omitempty"`
	// +optional
	// +kubebuilder:validation:MinLength=1

	// description is the description of a Helm operation
	Description string `json:"description,omitempty"`
}

// +kubebuilder:validation:MinProperties=0

// ServiceSpec contains all the spec related to deployment of services.
//
// v1beta2 drops the Sveltos-specific fields; a v1beta1 write that still sets one of them
// (beyond the CRD defaults) is rejected by the schema, existing objects are converted.
// The rules sit on the fields and not on the struct, so that a stored object keeps
// accepting writes that leave its deprecated fields as they are.
type ServiceSpec struct {
	// +optional

	// provider is the definition of the provider to use to deploy services.
	Provider StateManagementProviderConfig `json:"provider,omitempty,omitzero"`
	// +default="Continuous"
	// +kubebuilder:validation:Enum:=OneTime;Continuous;ContinuousWithDriftDetection;DryRun
	// +kubebuilder:validation:XValidation:rule="self == 'Continuous'",message="the deprecated field syncMode is no longer accepted: set it under provider.config (it is not part of v1beta2)"
	// +optional

	// syncMode specifies how services are synced in the target cluster.
	//
	// Deprecated: use .provider.config field to define provider-specific configuration.
	SyncMode string `json:"syncMode,omitempty"`
	// +optional

	// reconciliation controls whether the services defined in this spec are reconciled.
	// Active, the default when unset, reconciles them as usual.
	// Paused stops every ServiceSet created for this spec from rolling out any change:
	// services already deployed keep running untouched, changes made to the services
	// while paused are held back and applied once reconciliation is set back to Active,
	// and the status of the services stays as it was when the pause took effect.
	// Pausing does not prevent deletion: deleting the object or a ServiceSet still
	// removes the services it deployed.
	Reconciliation ServicesReconciliation `json:"reconciliation,omitempty"`

	// +listType=map
	// +listMapKey=name
	// +listMapKey=namespace
	// +optional
	// +kubebuilder:validation:MinItems=0

	// services is a list of services created via ServiceTemplates
	// that could be installed on the target cluster.
	Services []Service `json:"services,omitempty"`
	// +listType=atomic
	// +kubebuilder:validation:XValidation:rule="size(self) == 0",message="the deprecated field templateResourceRefs is no longer accepted: set it under provider.config (it is not part of v1beta2)"
	// +optional
	// +kubebuilder:validation:MinItems=0

	// templateResourceRefs is a list of resources to collect from the management cluster,
	// the values from which can be used in templates.
	//
	// Deprecated: use .provider.config field to define provider-specific configuration.
	TemplateResourceRefs []addoncontrollerv1beta1.TemplateResourceRef `json:"templateResourceRefs,omitempty"`
	// +listType=atomic
	// +kubebuilder:validation:XValidation:rule="size(self) == 0",message="the deprecated field policyRefs is no longer accepted: set it under provider.config (it is not part of v1beta2)"
	// +optional
	// +kubebuilder:validation:MinItems=0

	// policyRefs references all the ConfigMaps/Secrets/Flux Sources containing kubernetes resources
	// that need to be deployed in the target clusters.
	// The values contained in those resources can be static or leverage Go templates for dynamic customization.
	// When expressed as templates, the values are filled in using information from
	// resources within the management cluster before deployment (Cluster and TemplateResourceRefs)
	//
	// Deprecated: use .provider.config field to define provider-specific configuration.
	PolicyRefs []addoncontrollerv1beta1.PolicyRef `json:"policyRefs,omitempty"`
	// +listType=atomic
	// +kubebuilder:validation:XValidation:rule="size(self) == 0",message="the deprecated field driftIgnore is no longer accepted: set it under provider.config (it is not part of v1beta2)"
	// +optional
	// +kubebuilder:validation:MinItems=0

	// driftIgnore specifies resources to ignore for drift detection.
	//
	// Deprecated: use .provider.config field to define provider-specific configuration.
	DriftIgnore []libsveltosv1beta1.PatchSelector `json:"driftIgnore,omitempty"`
	// +listType=atomic
	// +kubebuilder:validation:XValidation:rule="size(self) == 0",message="the deprecated field driftExclusions is no longer accepted: set it under provider.config (it is not part of v1beta2)"
	// +optional
	// +kubebuilder:validation:MinItems=0

	// driftExclusions specifies specific configurations of resources to ignore for drift detection.
	//
	// Deprecated: use .provider.config field to define provider-specific configuration.
	DriftExclusions []libsveltosv1beta1.DriftExclusion `json:"driftExclusions,omitempty"`
	// +default=100
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=2147483646
	// +kubebuilder:validation:XValidation:rule="self == 100",message="the deprecated field priority is no longer accepted: set it under provider.config (it is not part of v1beta2)"
	// +optional

	// priority sets the priority for the services defined in this spec.
	// Higher value means higher priority and lower means lower.
	// In case of conflict with another object managing the service,
	// the one with higher priority will get to deploy its services.
	//
	// Deprecated: use .provider.config field to define provider-specific configuration.
	Priority int32 `json:"priority,omitempty"`
	// +kubebuilder:validation:XValidation:rule="!self",message="the deprecated field stopOnConflict is no longer accepted: set it under provider.config (it is not part of v1beta2)"
	// +optional

	// stopOnConflict specifies what to do in case of a conflict.
	// E.g. If another object is already managing a service.
	// By default the remaining services will be deployed even if conflict is detected.
	// If set to true, the deployment will stop after encountering the first conflict.
	//
	// Deprecated: use .provider.config field to define provider-specific configuration.
	StopOnConflict bool `json:"stopOnConflict,omitempty"`
	// +kubebuilder:validation:XValidation:rule="!self",message="the deprecated field reload is no longer accepted: set it under provider.config (it is not part of v1beta2)"
	// +optional

	// reload is unsupported and will be rejected by the admission webhook if set to true.
	//
	// Deprecated: use .provider.config field to define provider-specific configuration.
	Reload bool `json:"reload,omitempty"`
	// +kubebuilder:validation:XValidation:rule="!self",message="the deprecated field continueOnError is no longer accepted: set it under provider.config (it is not part of v1beta2)"
	// +optional

	// continueOnError specifies if the services deployment should continue if an error occurs.
	//
	// Deprecated: use .provider.config field to define provider-specific configuration.
	ContinueOnError bool `json:"continueOnError,omitempty"`
}

// +kubebuilder:validation:Enum=Active;Paused

// ServicesReconciliation defines whether services are reconciled.
type ServicesReconciliation string

const (
	// ServicesReconciliationActive reconciles services as usual.
	ServicesReconciliationActive ServicesReconciliation = "Active"
	// ServicesReconciliationPaused pauses the reconciliation of services.
	ServicesReconciliationPaused ServicesReconciliation = "Paused"
)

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

// ServiceStatus contains details for the state of services.
type ServiceStatus struct {
	// +required
	// +kubebuilder:validation:MinLength=1

	// clusterName is the name of the associated cluster.
	ClusterName string `json:"clusterName,omitempty"`
	// +optional
	// +kubebuilder:validation:MinLength=1

	// clusterNamespace is the namespace of the associated cluster.
	ClusterNamespace string `json:"clusterNamespace,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	// +kubebuilder:validation:MinItems=0

	// conditions contains details for the current state of managed services.
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:validation:MinProperties=1

// MultiClusterServiceStatus defines the observed state of MultiClusterService.
type MultiClusterServiceStatus struct {
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MinItems=0

	// services contains details for the state of services.
	Services []ServiceState `json:"services,omitempty"`
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MinItems=0

	// servicesUpgradePaths contains details for the state of services upgrade paths.
	ServicesUpgradePaths []ServiceUpgradePaths `json:"servicesUpgradePaths,omitempty"`
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MinItems=0

	// matchingClusters contains a list of clusters matching MultiClusterService selector
	MatchingClusters []MatchingCluster `json:"matchingClusters,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	// +kubebuilder:validation:MinItems=0

	// conditions contains details for the current state of the MultiClusterService.
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	// +kubebuilder:validation:Minimum=1

	// observedGeneration is the last observed generation.
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:validation:MinProperties=1

// MatchingCluster is a cluster matching the given selector.
type MatchingCluster struct {
	*corev1.ObjectReference `json:",inline"`
	// +optional

	// lastTransitionTime reflects when Deployed state was changed last time.
	LastTransitionTime *metav1.Time `json:"lastTransitionTime,omitempty"`
	// +optional
	// +kubebuilder:validation:MinLength=1

	// reason is a brief machine-readable explanation for why services are not yet
	// Deployed on this cluster, e.g. MultiClusterServiceDependencyNotReady when this
	// MultiClusterService is waiting for a MultiClusterService it depends on to finish
	// deploying its services here.
	Reason string `json:"reason,omitempty"`
	// +optional
	// +kubebuilder:validation:MinLength=1

	// message is a human-readable explanation of Reason.
	Message string `json:"message,omitempty"`
	// +optional

	// regional indicates whether given cluster is regional.
	Regional bool `json:"regional,omitempty"`
	// +optional

	// deployed indicates whether all services were successfully deployed.
	Deployed bool `json:"deployed,omitempty"`
}

// ServiceUpgradePaths contains details for the state of service upgrade paths.
type ServiceUpgradePaths struct {
	// +required
	// +kubebuilder:validation:MinLength=1

	// name is the name of the service.
	Name string `json:"name,omitempty"`
	// +required
	// +kubebuilder:validation:MinLength=1

	// namespace is the namespace of the service.
	Namespace string `json:"namespace,omitempty"`
	// +required
	// +kubebuilder:validation:MinLength=1

	// template is the name of the current service template.
	Template string `json:"template,omitempty"`
	// +listType=atomic
	// +optional
	// +kubebuilder:validation:MinItems=0

	// availableUpgrades contains details for the state of available upgrades.
	AvailableUpgrades []UpgradePath `json:"availableUpgrades,omitempty"`
}

// +kubebuilder:validation:MinProperties=0

// UpgradePath contains details for the state of service upgrade paths.
type UpgradePath struct {
	// +listType=atomic
	// +optional
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:MinItems=0

	// upgradePaths contains versions that the service can be upgraded to
	//
	// Deprecated: use Versions to define versions that service can be upgraded to.
	UpgradePaths []string `json:"upgradePaths,omitempty"`
	// +listType=atomic
	// +optional
	// +kubebuilder:validation:MinItems=0

	// versions contains the list of versions that service can be upgraded to.
	Versions []AvailableUpgrade `json:"versions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:deprecatedversion:warning="k0rdent.mirantis.com/v1beta1 MultiClusterService is deprecated, use k0rdent.mirantis.com/v1beta2"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=mcs
// +kubebuilder:printcolumn:name="Clusters",type="string",JSONPath=`.status.conditions[?(@.type=="ClusterInReadyState")].message`,description="Number of ready out of total selected clusters",priority=0
// +kubebuilder:printcolumn:name="provider",type=string,JSONPath=`.spec.serviceSpec.provider.name`,description="StateManagementProvider name",priority=0
// +kubebuilder:printcolumn:name="self-management",type=boolean,JSONPath=`.spec.serviceSpec.provider.selfManagement`,description="Is the MultiClusterService for self-management",priority=0
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`,description="Time elapsed since object creation",priority=0

// MultiClusterService is the Schema for the multiclusterservices API
type MultiClusterService struct { //nolint:govet // false-positive
	metav1.TypeMeta `json:",inline"`
	// +optional

	// metadata contains the object metadata
	metav1.ObjectMeta `json:"metadata,omitempty"`
	// +optional

	// spec defines the desired state
	Spec MultiClusterServiceSpec `json:"spec,omitempty"`
	// +optional

	// status describes the observed state
	Status MultiClusterServiceStatus `json:"status,omitempty,omitzero"`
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
