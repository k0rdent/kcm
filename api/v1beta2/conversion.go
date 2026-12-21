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
	"reflect"
	"strings"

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

// ProviderConfigFromDeprecatedFieldsAnnotation marks an object whose provider.config
// was made by conversion out of the deprecated v1beta1 serviceSpec fields. For such an
// object v1beta1 keeps serving those fields and takes changes to them; a provider.config
// its author wrote is left alone, the deprecated fields next to it ignored as they always were.
const ProviderConfigFromDeprecatedFieldsAnnotation = "k0rdent.mirantis.com/provider-config-from-deprecated-fields"

// ConvertClusterDeploymentFromV1beta1 fills dst from src, folding the deprecated
// Sveltos fields of src into dst's provider config (see [ServiceSpecFromV1beta1]).
func ConvertClusterDeploymentFromV1beta1(src *kcmv1.ClusterDeployment, dst *ClusterDeployment) error {
	serviceSpec, folded, err := ServiceSpecFromV1beta1(src.Spec.ServiceSpec, src.Annotations)
	if err != nil {
		return fmt.Errorf("ClusterDeployment %s/%s: %w", src.Namespace, src.Name, err)
	}

	dst.ObjectMeta = *src.ObjectMeta.DeepCopy()
	delete(dst.Annotations, ProviderConfigFromDeprecatedFieldsAnnotation)
	if folded {
		dst.Annotations = markFolded(dst.Annotations)
	}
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

// ConvertClusterDeploymentToV1beta1 fills dst from src, moving a provider config that
// conversion made back into the deprecated fields (see [ServiceSpecToV1beta1]).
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
		ServiceSpec:          ServiceSpecToV1beta1(src.Spec.ServiceSpec, src.Annotations),
		DryRun:               src.Spec.DryRun,
		CleanupOnDeletion:    src.Spec.CleanupOnDeletion,
	}
	dst.Status = *src.Status.DeepCopy()
}

// ConvertMultiClusterServiceFromV1beta1 fills dst from src, folding the deprecated
// Sveltos fields of src into dst's provider config (see [ServiceSpecFromV1beta1]).
func ConvertMultiClusterServiceFromV1beta1(src *kcmv1.MultiClusterService, dst *MultiClusterService) error {
	serviceSpec, folded, err := ServiceSpecFromV1beta1(src.Spec.ServiceSpec, src.Annotations)
	if err != nil {
		return fmt.Errorf("MultiClusterService %s: %w", src.Name, err)
	}

	dst.ObjectMeta = *src.ObjectMeta.DeepCopy()
	delete(dst.Annotations, ProviderConfigFromDeprecatedFieldsAnnotation)
	if folded {
		dst.Annotations = markFolded(dst.Annotations)
	}
	dst.Spec = MultiClusterServiceSpec{
		ClusterSelector:                *src.Spec.ClusterSelector.DeepCopy(),
		DependsOn:                      append([]string(nil), src.Spec.DependsOn...),
		ServiceSpec:                    serviceSpec,
		KeepServicesOnSelectorMismatch: src.Spec.KeepServicesOnSelectorMismatch,
	}
	dst.Status = *src.Status.DeepCopy()
	return nil
}

// ConvertMultiClusterServiceToV1beta1 fills dst from src, moving a provider config that
// conversion made back into the deprecated fields (see [ServiceSpecToV1beta1]).
func ConvertMultiClusterServiceToV1beta1(src *MultiClusterService, dst *kcmv1.MultiClusterService) {
	dst.ObjectMeta = *src.ObjectMeta.DeepCopy()
	dst.Spec = kcmv1.MultiClusterServiceSpec{
		ClusterSelector:                *src.Spec.ClusterSelector.DeepCopy(),
		DependsOn:                      append([]string(nil), src.Spec.DependsOn...),
		ServiceSpec:                    ServiceSpecToV1beta1(src.Spec.ServiceSpec, src.Annotations),
		KeepServicesOnSelectorMismatch: src.Spec.KeepServicesOnSelectorMismatch,
	}
	dst.Status = *src.Status.DeepCopy()
}

// ServiceSpecFromV1beta1 converts a v1beta1 ServiceSpec. The deprecated Sveltos
// fields are moved into provider.config, but only for a spec that names no provider
// and has no config of its own: that is the only case in which v1beta1 ever honoured
// them, everywhere else they were ignored, and so they are dropped here.
//
// The annotations of the object tell whether the config of src was made here before
// (see [ProviderConfigFromDeprecatedFieldsAnnotation]): the fields then go next to it.
// A key the config holds is the author's own and wins over the field, as it always did.
// The result tells whether the config of the converted spec is of that kind.
func ServiceSpecFromV1beta1(src kcmv1.ServiceSpec, annotations map[string]string) (ServiceSpec, bool, error) {
	folded := isFolded(annotations)
	dst := ServiceSpec{
		Provider:       *src.Provider.DeepCopy(),
		Services:       copyServices(src.Services),
		Reconciliation: src.Reconciliation,
	}

	if src.Provider.Name != "" {
		return dst, folded, nil
	}
	cfg := make(map[string]json.RawMessage)
	if src.Provider.Config != nil {
		var ok bool
		// a config that is not an object has no place for the fields
		if cfg, ok = decodeObject(src.Provider.Config.Raw); !folded || !ok {
			return dst, false, nil
		}
	}

	for key, value := range LegacyProviderConfig(src) {
		raw, err := json.Marshal(value)
		if err != nil {
			return ServiceSpec{}, false, fmt.Errorf("failed to marshal the deprecated serviceSpec field %s into provider config: %w", key, err)
		}
		// v1beta1 serves a marked config without the keys of the fields
		if !hasKeyFold(cfg, key) {
			cfg[key] = raw
		}
	}
	if len(cfg) == 0 {
		dst.Provider.Config = nil
		return dst, false, nil
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return ServiceSpec{}, false, fmt.Errorf("failed to marshal the deprecated serviceSpec fields into provider config: %w", err)
	}
	dst.Provider.Config = &apiextv1.JSON{Raw: raw}
	return dst, true, nil
}

// ServiceSpecToV1beta1 converts a v1beta2 ServiceSpec. For an object annotated with
// [ProviderConfigFromDeprecatedFieldsAnnotation] the keys of provider.config go back
// into the deprecated fields they came from, so that v1beta1 reads what it wrote.
// A key stays in the config when the field cannot hold its value. A CRD default goes
// back as well, although it is never folded: it means the same as no value.
//
//nolint:staticcheck // SA1019: the deprecated fields are exactly what is being converted.
func ServiceSpecToV1beta1(src ServiceSpec, annotations map[string]string) kcmv1.ServiceSpec {
	dst := kcmv1.ServiceSpec{
		Provider:       *src.Provider.DeepCopy(),
		Services:       copyServices(src.Services),
		Reconciliation: src.Reconciliation,
	}

	// a named provider never had the fields honoured
	if !isFolded(annotations) || src.Provider.Name != "" || src.Provider.Config == nil {
		return dst
	}
	cfg, ok := decodeObject(src.Provider.Config.Raw)
	if !ok {
		return dst
	}

	for key, raw := range cfg {
		// the config shares its keys with the fields
		single, err := json.Marshal(map[string]json.RawMessage{key: raw})
		if err != nil {
			continue
		}
		var field kcmv1.ServiceSpec
		if json.Unmarshal(single, &field) != nil {
			continue
		}
		back, ok := LegacyProviderConfig(field)[key]
		switch {
		case ok:
		case key == "priority" && field.Priority == legacyDefaultPriority:
			back, ok = field.Priority, true
		case key == "syncMode" && field.SyncMode == legacyDefaultSyncMode:
			back, ok = field.SyncMode, true
		}
		if !ok || !sameJSON(back, raw) {
			continue
		}
		delete(cfg, key)

		switch key {
		case "syncMode":
			dst.SyncMode = field.SyncMode
		case "templateResourceRefs":
			dst.TemplateResourceRefs = field.TemplateResourceRefs
		case "policyRefs":
			dst.PolicyRefs = field.PolicyRefs
		case "driftIgnore":
			dst.DriftIgnore = field.DriftIgnore
		case "driftExclusions":
			dst.DriftExclusions = field.DriftExclusions
		case "priority":
			dst.Priority = field.Priority
		case "stopOnConflict":
			dst.StopOnConflict = field.StopOnConflict
		case "continueOnError":
			dst.ContinueOnError = field.ContinueOnError
		}
	}

	dst.Provider.Config = nil
	if len(cfg) > 0 {
		raw, err := json.Marshal(cfg)
		if err != nil {
			// the values were just decoded; should that ever fail, serve the config as stored
			return ServiceSpecToV1beta1(src, nil)
		}
		dst.Provider.Config = &apiextv1.JSON{Raw: raw}
	}
	return dst
}

// hasKeyFold tells whether the object has the key in any case: that is how the
// provider decodes its config, and of two such keys it would take either.
func hasKeyFold(object map[string]json.RawMessage, key string) bool {
	for k := range object {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}

// decodeObject tells whether raw is a JSON object, and returns its keys.
func decodeObject(raw []byte) (map[string]json.RawMessage, bool) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return nil, false
	}
	return object, true
}

// sameJSON tells whether value serializes to what raw holds.
func sameJSON(value any, raw json.RawMessage) bool {
	encoded, err := json.Marshal(value)
	if err != nil {
		return false
	}
	var a, b any
	if json.Unmarshal(encoded, &a) != nil || json.Unmarshal(raw, &b) != nil {
		return false
	}
	return reflect.DeepEqual(a, b)
}

func isFolded(annotations map[string]string) bool {
	return annotations[ProviderConfigFromDeprecatedFieldsAnnotation] == "true"
}

func markFolded(annotations map[string]string) map[string]string {
	if annotations == nil {
		annotations = make(map[string]string, 1)
	}
	annotations[ProviderConfigFromDeprecatedFieldsAnnotation] = "true"
	return annotations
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
