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
	"encoding/json"
	"fmt"

	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
)

// CRD defaults of the deprecated v1beta1 fields. A legacy object carrying only
// these behaves exactly like one with an empty provider config, so they are not
// folded into it: that keeps objects which never set a deprecated field free of
// a provider.config they did not ask for.
const (
	legacyDefaultSyncMode = "Continuous"
	legacyDefaultPriority = 100
)

// ConvertClusterDeploymentFromV1beta1 fills dst from src, folding the deprecated
// Sveltos fields of src into dst's provider config (see [ServiceSpecFromV1beta1]).
func ConvertClusterDeploymentFromV1beta1(src *kcmv1.ClusterDeployment, dst *ClusterDeployment) error {
	serviceSpec, err := ServiceSpecFromV1beta1(src.Spec.ServiceSpec)
	if err != nil {
		return fmt.Errorf("ClusterDeployment %s/%s: %w", src.Namespace, src.Name, err)
	}

	dst.ObjectMeta = *src.ObjectMeta.DeepCopy()
	dst.Spec = ClusterDeploymentSpec{
		Config:               src.Spec.Config.DeepCopy(),
		PropagateCredentials: src.Spec.PropagateCredentials,
		IPAMClaim:            *src.Spec.IPAMClaim.DeepCopy(),
		Template:             src.Spec.Template,
		Credential:           src.Spec.Credential,
		ClusterAuth:          src.Spec.ClusterAuth,
		DataSource:           src.Spec.DataSource,
		AuditPolicy:          src.Spec.AuditPolicy,
		RBACPolicy:           src.Spec.RBACPolicy,
		ServiceSpec:          serviceSpec,
		DryRun:               src.Spec.DryRun,
		CleanupOnDeletion:    src.Spec.CleanupOnDeletion,
	}
	dst.Status = *src.Status.DeepCopy()
	return nil
}

// ConvertClusterDeploymentToV1beta1 fills dst from src. The deprecated fields of
// dst stay empty: whatever src carries in provider.config is left there.
func ConvertClusterDeploymentToV1beta1(src *ClusterDeployment, dst *kcmv1.ClusterDeployment) {
	dst.ObjectMeta = *src.ObjectMeta.DeepCopy()
	dst.Spec = kcmv1.ClusterDeploymentSpec{
		Config:               src.Spec.Config.DeepCopy(),
		PropagateCredentials: src.Spec.PropagateCredentials,
		IPAMClaim:            *src.Spec.IPAMClaim.DeepCopy(),
		Template:             src.Spec.Template,
		Credential:           src.Spec.Credential,
		ClusterAuth:          src.Spec.ClusterAuth,
		DataSource:           src.Spec.DataSource,
		AuditPolicy:          src.Spec.AuditPolicy,
		RBACPolicy:           src.Spec.RBACPolicy,
		ServiceSpec:          ServiceSpecToV1beta1(src.Spec.ServiceSpec),
		DryRun:               src.Spec.DryRun,
		CleanupOnDeletion:    src.Spec.CleanupOnDeletion,
	}
	dst.Status = *src.Status.DeepCopy()
}

// ConvertMultiClusterServiceFromV1beta1 fills dst from src, folding the deprecated
// Sveltos fields of src into dst's provider config (see [ServiceSpecFromV1beta1]).
func ConvertMultiClusterServiceFromV1beta1(src *kcmv1.MultiClusterService, dst *MultiClusterService) error {
	serviceSpec, err := ServiceSpecFromV1beta1(src.Spec.ServiceSpec)
	if err != nil {
		return fmt.Errorf("MultiClusterService %s: %w", src.Name, err)
	}

	dst.ObjectMeta = *src.ObjectMeta.DeepCopy()
	dst.Spec = MultiClusterServiceSpec{
		ClusterSelector:                *src.Spec.ClusterSelector.DeepCopy(),
		DependsOn:                      append([]string(nil), src.Spec.DependsOn...),
		ServiceSpec:                    serviceSpec,
		KeepServicesOnSelectorMismatch: src.Spec.KeepServicesOnSelectorMismatch,
	}
	dst.Status = *src.Status.DeepCopy()
	return nil
}

// ConvertMultiClusterServiceToV1beta1 fills dst from src. The deprecated fields of
// dst stay empty: whatever src carries in provider.config is left there.
func ConvertMultiClusterServiceToV1beta1(src *MultiClusterService, dst *kcmv1.MultiClusterService) {
	dst.ObjectMeta = *src.ObjectMeta.DeepCopy()
	dst.Spec = kcmv1.MultiClusterServiceSpec{
		ClusterSelector:                *src.Spec.ClusterSelector.DeepCopy(),
		DependsOn:                      append([]string(nil), src.Spec.DependsOn...),
		ServiceSpec:                    ServiceSpecToV1beta1(src.Spec.ServiceSpec),
		KeepServicesOnSelectorMismatch: src.Spec.KeepServicesOnSelectorMismatch,
	}
	dst.Status = *src.Status.DeepCopy()
}

// ServiceSpecFromV1beta1 converts a v1beta1 ServiceSpec. The deprecated Sveltos
// fields are moved into provider.config, but only for a spec that names no provider
// and has no config: that is the only case in which v1beta1 ever honoured them,
// everywhere else they were ignored, and so they are dropped here.
func ServiceSpecFromV1beta1(src kcmv1.ServiceSpec) (ServiceSpec, error) {
	dst := ServiceSpec{
		Provider:       *src.Provider.DeepCopy(),
		Services:       copyServices(src.Services),
		Reconciliation: src.Reconciliation,
	}

	if src.Provider.Name != "" || src.Provider.Config != nil {
		return dst, nil
	}

	cfg := LegacyProviderConfig(src)
	if len(cfg) == 0 {
		return dst, nil
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return ServiceSpec{}, fmt.Errorf("failed to marshal the deprecated serviceSpec fields into provider config: %w", err)
	}
	dst.Provider.Config = &apiextv1.JSON{Raw: raw}
	return dst, nil
}

// ServiceSpecToV1beta1 converts a v1beta2 ServiceSpec; the deprecated fields stay empty.
func ServiceSpecToV1beta1(src ServiceSpec) kcmv1.ServiceSpec {
	return kcmv1.ServiceSpec{
		Provider:       *src.Provider.DeepCopy(),
		Services:       copyServices(src.Services),
		Reconciliation: src.Reconciliation,
	}
}

// LegacyProviderConfig renders the deprecated fields of src as the provider.config
// the Sveltos adapter reads, the way the pre-v1beta2 ServiceSet builder did. Values
// equal to the v1beta1 CRD defaults are skipped; empty when nothing is left. The
// deprecated reload field is dropped: it was never honoured (admission rejects it).
//
//nolint:staticcheck // SA1019: the deprecated fields are exactly what is being converted.
func LegacyProviderConfig(src kcmv1.ServiceSpec) map[string]any {
	cfg := make(map[string]any)
	if src.SyncMode != "" && src.SyncMode != legacyDefaultSyncMode {
		cfg["syncMode"] = src.SyncMode
	}
	if len(src.TemplateResourceRefs) > 0 {
		cfg["templateResourceRefs"] = src.TemplateResourceRefs
	}
	if len(src.PolicyRefs) > 0 {
		cfg["policyRefs"] = src.PolicyRefs
	}
	if len(src.DriftIgnore) > 0 {
		cfg["driftIgnore"] = src.DriftIgnore
	}
	if len(src.DriftExclusions) > 0 {
		cfg["driftExclusions"] = src.DriftExclusions
	}
	if src.Priority != 0 && src.Priority != legacyDefaultPriority {
		cfg["priority"] = src.Priority
	}
	if src.StopOnConflict {
		cfg["stopOnConflict"] = true
	}
	if src.ContinueOnError {
		cfg["continueOnError"] = true
	}

	return cfg
}

func copyServices(in []kcmv1.Service) []kcmv1.Service {
	if in == nil {
		return nil
	}
	out := make([]kcmv1.Service, len(in))
	for i := range in {
		in[i].DeepCopyInto(&out[i])
	}
	return out
}
