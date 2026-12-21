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
	"fmt"
	"maps"
	"slices"
	"strings"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
)

// Conversion folds the deprecated serviceSpec fields of a v1beta1 object into
// provider.config, and ignores them where v1beta1 always did: next to a named provider
// or a config the author wrote. Seen from the v1beta2 webhooks they are gone either way,
// so the user is told here, on the request as it was sent. Nothing is rejected: a restore,
// a GitOps re-sync and a migration send objects that were valid when written.

type legacyClusterDeploymentValidator struct{}

var _ admission.Validator[*kcmv1.ClusterDeployment] = legacyClusterDeploymentValidator{}

func (legacyClusterDeploymentValidator) ValidateCreate(_ context.Context, cd *kcmv1.ClusterDeployment) (admission.Warnings, error) {
	return legacyServiceSpecWarnings(cd.Annotations, cd.Spec.ServiceSpec), nil
}

func (legacyClusterDeploymentValidator) ValidateUpdate(_ context.Context, _, cd *kcmv1.ClusterDeployment) (admission.Warnings, error) {
	return legacyServiceSpecWarnings(cd.Annotations, cd.Spec.ServiceSpec), nil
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
	return legacyServiceSpecWarnings(mcs.Annotations, mcs.Spec.ServiceSpec), nil
}

func (legacyMultiClusterServiceValidator) ValidateUpdate(_ context.Context, _, mcs *kcmv1.MultiClusterService) (admission.Warnings, error) {
	return legacyServiceSpecWarnings(mcs.Annotations, mcs.Spec.ServiceSpec), nil
}

func (legacyMultiClusterServiceValidator) ValidateDelete(context.Context, *kcmv1.MultiClusterService) (admission.Warnings, error) {
	return nil, nil
}

func legacyServiceSpecWarnings(annotations map[string]string, spec kcmv1.ServiceSpec) admission.Warnings {
	var warnings admission.Warnings
	if spec.Reload { //nolint:staticcheck // SA1019: the deprecated field is what is checked
		warnings = append(warnings, "the deprecated field reload is not supported and is ignored")
	}

	// the config conversion made takes the fields, as an object without one does
	folded := annotations[kcmv2.ProviderConfigFromDeprecatedFieldsAnnotation] == "true"
	if spec.Provider.Name == "" && (spec.Provider.Config == nil || folded) {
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
