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

package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	addoncontrollerv1beta1 "github.com/projectsveltos/addon-controller/api/v1beta1"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
)

// The deprecated serviceSpec fields of a v1beta1 object are folded into provider.config
// by conversion, or dropped when the object names a provider or carries a config already.
// Seen from the v1beta2 webhooks they are gone either way, so the cases where that loses
// what the user wrote are caught here, on the request as it was sent.

type legacyClusterDeploymentValidator struct{}

var _ admission.Validator[*kcmv1.ClusterDeployment] = legacyClusterDeploymentValidator{}

func (legacyClusterDeploymentValidator) ValidateCreate(_ context.Context, cd *kcmv1.ClusterDeployment) (admission.Warnings, error) {
	return legacyServiceSpecCreateWarnings(cd.Spec.ServiceSpec), nil
}

func (legacyClusterDeploymentValidator) ValidateUpdate(_ context.Context, oldCD, newCD *kcmv1.ClusterDeployment) (admission.Warnings, error) {
	if !newCD.DeletionTimestamp.IsZero() {
		return nil, nil
	}
	if err := validateLegacyServiceSpecUpdate(oldCD.Spec.ServiceSpec, newCD.Spec.ServiceSpec); err != nil {
		return nil, fmt.Errorf("%s: %w", invalidClusterDeploymentMsg, err)
	}
	return nil, nil
}

func (legacyClusterDeploymentValidator) ValidateDelete(context.Context, *kcmv1.ClusterDeployment) (admission.Warnings, error) {
	return nil, nil
}

type legacyMultiClusterServiceValidator struct{}

var _ admission.Validator[*kcmv1.MultiClusterService] = legacyMultiClusterServiceValidator{}

func (legacyMultiClusterServiceValidator) SetupWebhookWithManager(mgr ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(mgr, &kcmv1.MultiClusterService{}).
		WithValidator(legacyMultiClusterServiceValidator{}).
		Complete()
}

func (legacyMultiClusterServiceValidator) ValidateCreate(_ context.Context, mcs *kcmv1.MultiClusterService) (admission.Warnings, error) {
	return legacyServiceSpecCreateWarnings(mcs.Spec.ServiceSpec), nil
}

func (legacyMultiClusterServiceValidator) ValidateUpdate(_ context.Context, oldMCS, newMCS *kcmv1.MultiClusterService) (admission.Warnings, error) {
	if !newMCS.DeletionTimestamp.IsZero() {
		return nil, nil
	}
	if err := validateLegacyServiceSpecUpdate(oldMCS.Spec.ServiceSpec, newMCS.Spec.ServiceSpec); err != nil {
		return nil, fmt.Errorf("%s: %w", invalidMultiClusterServiceMsg, err)
	}
	return nil, nil
}

func (legacyMultiClusterServiceValidator) ValidateDelete(context.Context, *kcmv1.MultiClusterService) (admission.Warnings, error) {
	return nil, nil
}

// legacyServiceSpecCreateWarnings never rejects: a restore, a GitOps re-sync and a migration
// are creates of objects that were valid when written.
func legacyServiceSpecCreateWarnings(spec kcmv1.ServiceSpec) admission.Warnings {
	var warnings admission.Warnings
	if spec.Reload { //nolint:staticcheck // SA1019: the deprecated field is what is checked
		warnings = append(warnings, "the deprecated field reload is not supported and is ignored")
	}
	if spec.Provider.Name == "" && spec.Provider.Config == nil {
		return warnings
	}
	if fields := slices.Sorted(maps.Keys(kcmv2.LegacyProviderConfig(spec))); len(fields) > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"the deprecated fields %s are ignored because provider.name or provider.config is set: set them under provider.config",
			strings.Join(fields, ", "),
		))
	}
	return warnings
}

// validateLegacyServiceSpecUpdate rejects a deprecated field whose value would be lost
// without a trace. A value the object had before, or the one provider.config already
// holds, is let through: unrelated edits and repeated applies of one manifest keep working.
func validateLegacyServiceSpecUpdate(oldSpec, newSpec kcmv1.ServiceSpec) error {
	var errs error
	if newSpec.Reload && !oldSpec.Reload { //nolint:staticcheck // SA1019: the deprecated field is what is checked
		errs = errors.Join(errs, errors.New("the deprecated field reload is not supported"))
	}
	// conversion folds the fields of such an object into provider.config
	if newSpec.Provider.Name == "" && newSpec.Provider.Config == nil {
		return errs
	}

	oldFields, newFields := kcmv2.LegacyProviderConfig(oldSpec), kcmv2.LegacyProviderConfig(newSpec)
	config := legacyFieldsOfConfig(newSpec.Provider.Config)
	for _, field := range slices.Sorted(maps.Keys(newFields)) {
		value := jsonValue(newFields[field])
		if old, ok := oldFields[field]; ok && reflect.DeepEqual(value, jsonValue(old)) {
			continue
		}
		if held, ok := config[field]; ok && reflect.DeepEqual(value, jsonValue(held)) {
			continue
		}
		errs = errors.Join(errs, fmt.Errorf(
			"the deprecated field %s is ignored and differs from provider.config: set it under provider.config (it is not part of v1beta2)", field,
		))
	}
	return errs
}

// legacyFieldsOfConfig reads config the way the deprecated fields are read, schema defaults
// included: the same refs written in both places must compare equal.
//
//nolint:staticcheck // SA1019: the config shares its keys with the deprecated fields
func legacyFieldsOfConfig(config *apiextv1.JSON) map[string]any {
	var spec kcmv1.ServiceSpec
	if config == nil || json.Unmarshal(config.Raw, &spec) != nil {
		return nil
	}
	for i := range spec.PolicyRefs {
		if spec.PolicyRefs[i].DeploymentType == "" {
			spec.PolicyRefs[i].DeploymentType = addoncontrollerv1beta1.DeploymentTypeRemote
		}
		if spec.PolicyRefs[i].Tier == 0 {
			spec.PolicyRefs[i].Tier = 100
		}
	}
	return kcmv2.LegacyProviderConfig(spec)
}

// jsonValue is v the way it reads back from JSON, so that two values compare by what they serialize to.
func jsonValue(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out any
	_ = json.Unmarshal(raw, &out)
	return out
}
