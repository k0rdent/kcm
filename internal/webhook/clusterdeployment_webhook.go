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

package webhook

import (
	"context"
	"errors"
	"fmt"
	"slices"

	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
	validationutil "github.com/K0rdent/kcm/internal/util/validation"
)

type ClusterDeploymentValidator struct {
	client.Client

	SystemNamespace            string
	ValidateClusterUpgradePath bool
}

const invalidClusterDeploymentMsg = "the ClusterDeployment is invalid"

var errClusterUpgradeForbidden = errors.New("cluster upgrade is forbidden")

func (v *ClusterDeploymentValidator) SetupWebhookWithManager(mgr ctrl.Manager) error {
	v.Client = mgr.GetClient()
	if err := ctrl.NewWebhookManagedBy(mgr, &kcmv1.ClusterDeployment{}).
		WithDefaulter(legacyClusterDeploymentDefaulter{v}).
		WithValidator(legacyClusterDeploymentValidator{}).
		Complete(); err != nil {
		return err
	}
	return ctrl.NewWebhookManagedBy(mgr, &kcmv2.ClusterDeployment{}).
		WithValidator(v).
		WithDefaulter(v).
		WithConverter(newClusterDeploymentConverter).
		Complete()
}

var (
	_ admission.Validator[*kcmv2.ClusterDeployment] = &ClusterDeploymentValidator{}
	_ admission.Defaulter[*kcmv2.ClusterDeployment] = &ClusterDeploymentValidator{}
)

// ValidateCreate implements webhook.Validator so a webhook will be registered for the type.
func (v *ClusterDeploymentValidator) ValidateCreate(ctx context.Context, clusterDeployment *kcmv2.ClusterDeployment) (admission.Warnings, error) {
	var warnings admission.Warnings

	template, err := v.getClusterDeploymentTemplate(ctx, clusterDeployment.Namespace, clusterDeployment.Spec.Template)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", invalidClusterDeploymentMsg, err)
	}

	if err := isClusterTemplateValid(template); err != nil {
		return nil, fmt.Errorf("%s: %w", invalidClusterDeploymentMsg, err)
	}

	// No API calls: run before the checks below so an invalid syncMode fails fast.
	if err := validationutil.ClusterDeployDriftDetection(clusterDeployment); err != nil {
		return admission.Warnings{"Failed to validate syncMode for provided ClusterDeployment"}, fmt.Errorf("%s: %w", invalidClusterDeploymentMsg, err)
	}

	if err := validationutil.ClusterTemplateProviders(ctx, v.Client, template, clusterDeployment); err != nil {
		return admission.Warnings{"Failed to validate required providers"}, fmt.Errorf("failed to validate required providers: %w", err)
	}

	// A create is never rejected for requesting reload, unlike an update: a
	// Velero/ManagementBackup restore, a GitOps re-sync, or a migration to a new
	// management cluster are all creates of an object that may predate this
	// validation, and none of them must be blocked. The adapter ignores the reloader
	// setting either way, so this only warns the user that it has no effect.
	if err := validationutil.ClusterDeployReload(clusterDeployment); err != nil {
		warnings = append(warnings, "reload is not supported and will be ignored for the created ClusterDeployment")
	}

	if err := validationutil.ClusterTemplateK8sCompatibility(ctx, v.Client, template, clusterDeployment); err != nil {
		return admission.Warnings{"Failed to validate k8s version compatibility with ServiceTemplates"}, fmt.Errorf("failed to validate k8s compatibility: %w", err)
	}

	if err := validationutil.ClusterDeployCredential(ctx, v.Client, v.SystemNamespace, clusterDeployment, template); err != nil {
		return nil, fmt.Errorf("%s: %w", invalidClusterDeploymentMsg, err)
	}

	if err := validationutil.ServicesHaveValidTemplates(ctx, v.Client, clusterDeployment.Spec.ServiceSpec.Services, clusterDeployment.Namespace); err != nil {
		return nil, fmt.Errorf("%s: %w", invalidClusterDeploymentMsg, err)
	}

	if err := validationutil.ValidateServiceDependencyOverall(clusterDeployment.Spec.ServiceSpec.Services); err != nil {
		return nil, fmt.Errorf("%s: %w", invalidClusterDeploymentMsg, err)
	}

	return warnings, nil
}

// ValidateUpdate implements webhook.Validator so a webhook will be registered for the type.
func (v *ClusterDeploymentValidator) ValidateUpdate(ctx context.Context, oldClusterDeployment, newClusterDeployment *kcmv2.ClusterDeployment) (admission.Warnings, error) {
	var warnings admission.Warnings

	oldTemplate := oldClusterDeployment.Spec.Template
	newTemplate := newClusterDeployment.Spec.Template

	template, err := v.getClusterDeploymentTemplate(ctx, newClusterDeployment.Namespace, newTemplate)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", invalidClusterDeploymentMsg, err)
	}

	// Reject only a reload request newly introduced by this update, and skip the check
	// entirely once the object is being deleted. Otherwise a ClusterDeployment that
	// already requested the unsupported reload feature before this check shipped would
	// become stuck - every future update to it, including the controller's own
	// finalizer removal, would be rejected. Such an object is instead allowed through
	// with a warning on every update, since the adapter ignores reload either way.
	if newClusterDeployment.DeletionTimestamp.IsZero() {
		if newErr := validationutil.ClusterDeployReload(newClusterDeployment); newErr != nil {
			if oldErr := validationutil.ClusterDeployReload(oldClusterDeployment); oldErr == nil {
				return admission.Warnings{"Failed to validate reload for provided ClusterDeployment"}, fmt.Errorf("%s: %w", invalidClusterDeploymentMsg, newErr)
			}
			warnings = append(warnings, "reload is not supported and will be ignored for the updated ClusterDeployment")
		}
	}

	// Reject only a syncMode that is newly introduced by this update, and skip the check
	// entirely once the object is being deleted:
	//   - An object that already had the unsupported syncMode before this webhook existed
	//     must stay editable, otherwise every future update to it - including the
	//     controller's own writes - would be rejected. Instead, warn on every such update.
	//   - Deletion must not be blocked either, since the controller updates the object
	//     (e.g. to remove its finalizer) as part of tearing it down.
	//
	// "Already had" is checked specifically for the drift-detection error, not merely any
	// error: the old spec may fail validation for an unrelated reason (e.g. malformed
	// provider config) without having requested drift detection, in which case the new,
	// newly-introduced drift-detection request must still be rejected.
	if newClusterDeployment.DeletionTimestamp.IsZero() {
		if newErr := validationutil.ClusterDeployDriftDetection(newClusterDeployment); newErr != nil {
			oldErr := validationutil.ClusterDeployDriftDetection(oldClusterDeployment)
			if !validationutil.IsDriftDetectionNotSupported(oldErr) {
				return admission.Warnings{"Failed to validate syncMode for provided ClusterDeployment"}, fmt.Errorf("%s: %w", invalidClusterDeploymentMsg, newErr)
			}
			warnings = append(warnings, "syncMode ContinuousWithDriftDetection is unsupported; switch to Continuous")
		}
	}

	if oldTemplate != newTemplate {
		if v.ValidateClusterUpgradePath && !slices.Contains(oldClusterDeployment.Status.AvailableUpgrades, newTemplate) {
			msg := fmt.Sprintf("Cluster can't be upgraded from %s to %s. This upgrade sequence is not allowed", oldTemplate, newTemplate)
			return admission.Warnings{msg}, errClusterUpgradeForbidden
		}

		if err := isClusterTemplateValid(template); err != nil {
			return nil, fmt.Errorf("%s: %w", invalidClusterDeploymentMsg, err)
		}

		if err := validationutil.ClusterTemplateProviders(ctx, v.Client, template, newClusterDeployment); err != nil {
			return admission.Warnings{"Failed to validate required providers"}, fmt.Errorf("failed to validate required providers: %w", err)
		}

		if err := validationutil.ClusterTemplateK8sCompatibility(ctx, v.Client, template, newClusterDeployment); err != nil {
			return admission.Warnings{"Failed to validate k8s version compatibility with ServiceTemplates"}, fmt.Errorf("failed to validate k8s compatibility: %w", err)
		}

		if newClusterDeployment.Spec.DryRun {
			if w := v.detectHelmChartNameChange(ctx, oldClusterDeployment.Namespace, oldTemplate, template); len(w) > 0 {
				warnings = append(warnings, w...)
			}
		}
	}

	if oldClusterDeployment.Spec.Credential != newClusterDeployment.Spec.Credential {
		if err := validationutil.ClusterDeployCredential(ctx, v.Client, v.SystemNamespace, newClusterDeployment, template); err != nil {
			return nil, fmt.Errorf("%s: %w", invalidClusterDeploymentMsg, err)
		}
	}

	oldHasDataSource := oldClusterDeployment.Spec.DataSource != ""
	newHasDataSource := newClusterDeployment.Spec.DataSource != ""
	if oldHasDataSource != newHasDataSource {
		return nil, fmt.Errorf("%s: spec.dataSource cannot be added or removed after creation", invalidClusterDeploymentMsg)
	}

	oldServices := oldClusterDeployment.Spec.ServiceSpec.Services
	newServices := newClusterDeployment.Spec.ServiceSpec.Services
	if !equality.Semantic.DeepEqual(oldServices, newServices) {
		if err := validationutil.ServicesHaveValidTemplates(ctx, v.Client, newServices, newClusterDeployment.Namespace); err != nil {
			return nil, fmt.Errorf("%s: %w", invalidClusterDeploymentMsg, err)
		}

		if err := validationutil.ValidateServiceDependencyOverall(newServices); err != nil {
			return nil, fmt.Errorf("%s: %w", invalidClusterDeploymentMsg, err)
		}
	}

	return warnings, nil
}

// ValidateDelete implements webhook.Validator so a webhook will be registered for the type.
func (v *ClusterDeploymentValidator) ValidateDelete(ctx context.Context, clusterDeployment *kcmv2.ClusterDeployment) (admission.Warnings, error) {
	return nil, validationutil.ClusterDeploymentDeletionAllowed(ctx, v.Client, clusterDeployment)
}

// Default implements webhook.Defaulter so a webhook will be registered for the type.
func (v *ClusterDeploymentValidator) Default(ctx context.Context, clusterDeployment *kcmv2.ClusterDeployment) error {
	// Only apply defaults when there's no configuration provided;
	// if template ref is empty, then nothing to default
	if clusterDeployment.Spec.Config != nil || clusterDeployment.Spec.Template == "" {
		return nil
	}

	template, err := v.getClusterDeploymentTemplate(ctx, clusterDeployment.Namespace, clusterDeployment.Spec.Template)
	if err != nil {
		return fmt.Errorf("failed to get ClusterTemplate for the ClusterDeployment %s: %w", client.ObjectKeyFromObject(clusterDeployment), err)
	}

	if err := isClusterTemplateValid(template); err != nil {
		return err
	}

	if template.Status.Config == nil {
		return nil
	}

	clusterDeployment.Spec.DryRun = true
	clusterDeployment.Spec.Config = &apiextv1.JSON{Raw: template.Status.Config.Raw}

	return nil
}

// legacyClusterDeploymentDefaulter defaults a v1beta1 ClusterDeployment in its own version.
// Sent to the v1beta2 webhook, a mutated object comes back converted: its deprecated
// serviceSpec fields are folded away before the v1beta1 validator gets to see them.
type legacyClusterDeploymentDefaulter struct {
	v *ClusterDeploymentValidator
}

var _ admission.Defaulter[*kcmv1.ClusterDeployment] = legacyClusterDeploymentDefaulter{}

func (d legacyClusterDeploymentDefaulter) Default(ctx context.Context, legacy *kcmv1.ClusterDeployment) error {
	cd := &kcmv2.ClusterDeployment{
		ObjectMeta: legacy.ObjectMeta,
		Spec: kcmv2.ClusterDeploymentSpec{
			Config:   legacy.Spec.Config,
			Template: legacy.Spec.Template,
			DryRun:   legacy.Spec.DryRun,
		},
	}
	if err := d.v.Default(ctx, cd); err != nil {
		return err
	}
	legacy.Spec.Config, legacy.Spec.DryRun = cd.Spec.Config, cd.Spec.DryRun
	return nil
}

func (v *ClusterDeploymentValidator) getClusterDeploymentTemplate(ctx context.Context, templateNamespace, templateName string) (tpl *kcmv1.ClusterTemplate, err error) {
	tpl = new(kcmv1.ClusterTemplate)
	return tpl, v.Get(ctx, client.ObjectKey{Namespace: templateNamespace, Name: templateName}, tpl)
}

// detectHelmChartNameChange compares the chart references of the old and new ClusterTemplates
// and returns a warning if the Helm chart name has changed
func (v *ClusterDeploymentValidator) detectHelmChartNameChange(ctx context.Context, namespace, oldTemplateName string, newTemplate *kcmv1.ClusterTemplate) admission.Warnings {
	oldTemplate, err := v.getClusterDeploymentTemplate(ctx, namespace, oldTemplateName)
	if err != nil {
		return nil
	}

	if oldTemplate.Status.ChartRef == nil || newTemplate.Status.ChartRef == nil {
		return nil
	}

	if oldTemplate.Status.ChartRef.Name != newTemplate.Status.ChartRef.Name {
		return admission.Warnings{
			fmt.Sprintf(
				"Helm chart name changed from %q to %q: Flux will uninstall the existing release and reinstall it as a new release, which may cause service disruption or resource recreation",
				oldTemplate.Status.ChartRef.Name, newTemplate.Status.ChartRef.Name,
			),
		}
	}

	return nil
}

func isClusterTemplateValid(ct *kcmv1.ClusterTemplate) error {
	if !ct.Status.Valid {
		return fmt.Errorf("the ClusterTemplate %s is invalid with the error: %s", client.ObjectKeyFromObject(ct), ct.Status.ValidationError)
	}

	return nil
}
