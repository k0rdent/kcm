// Copyright 2025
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

package components

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	helmcontrollerv2 "github.com/fluxcd/helm-controller/api/v2"
	fluxmeta "github.com/fluxcd/pkg/apis/meta"
	fluxconditions "github.com/fluxcd/pkg/runtime/conditions"
	helmreleasepkg "helm.sh/helm/v3/pkg/release"
	corev1 "k8s.io/api/core/v1"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	capioperatorv1 "sigs.k8s.io/cluster-api-operator/api/v1alpha2"
	clusterapiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	"github.com/K0rdent/kcm/internal/config"
	"github.com/K0rdent/kcm/internal/helm"
	"github.com/K0rdent/kcm/internal/record"
	kubeutil "github.com/K0rdent/kcm/internal/util/kube"
	pullsecretutil "github.com/K0rdent/kcm/internal/util/pullsecret"
)

type ReconcileComponentsOpts struct {
	// KubeConfigRef is a reference to the Secret containing the kubeconfig
	// of the target cluster where components will be installed. If unset,
	// the component will be installed on the current cluster.
	KubeConfigRef *fluxmeta.SecretKeyReference
	// ImagePullSecretName is the name of a Secret containing
	// dockerconfigjson used to pull images from the registry.
	// nil means never configured, empty string means explicitly cleared.
	ImagePullSecretName *string
	// GlobalValues are the Helm values merged into the global section of every component's
	// values, below the component's own config and the controller-derived values.
	// Taken from the Management or Region spec.
	GlobalValues *apiextv1.JSON
	// conversionWebhook is the value to keep for the KCM conversion webhook while cert-manager
	// is not verified; nil leaves it unset, for the chart to decide.
	conversionWebhook *bool
	// Labels defines additional labels to apply to the created HelmReleases.
	Labels map[string]string

	// Namespace is the namespace to install components in.
	Namespace string
	// GlobalRegistry is the URL of the global registry to be passed to components values.
	GlobalRegistry string
	// RegistryCertSecretName is the name of the secret with CA certificate of the global registry
	// to be passed to components values.
	RegistryCertSecretName string

	// DefaultHelmTimeout is the timeout duration for Helm install or upgrade operations.
	DefaultHelmTimeout time.Duration
	// DisableWait turns off Helm's wait for resources to be ready on install and upgrade of every component.
	DisableWait helm.DisableWait

	// CreateNamespace tells the Helm install action to create the namespace if it does not exist yet.
	CreateNamespace bool
	// SkipCertManagerInstalledCheck indicates whether the cert-manager installation check should be skipped.
	SkipCertManagerInstalledCheck bool
	// CertManagerInstalled indicates whether the cert-manager is installed in the cluster.
	CertManagerInstalled bool
	// EnableInPlaceUpdates indicates whether the Cluster API in-place updates should be enabled in the components values.
	EnableInPlaceUpdates bool
	// EnableInPlaceVersionWithDeleteFirst indicates whether the k0smotron in-place version updates combined with
	// the delete-first strategy should be enabled in the components values.
	EnableInPlaceVersionWithDeleteFirst bool
}

type clusterInterface interface {
	client.Object

	Components() kcmv1.ComponentsCommonSpec
	GetComponentsStatus() *kcmv1.ComponentsCommonStatus
	// KCMComponentInfo returns KCM component metadata (chart name, default template,
	// and Helm release name used for initial installation).
	// The kcmReleaseName parameter is the resolved release name from controller configuration.
	KCMComponentInfo(release *kcmv1.Release, kcmReleaseName string) kcmv1.KCMComponentInfo
	// HelmReleasePrefix returns a prefix for HelmRelease names.
	HelmReleasePrefix() string
}

type component struct {
	kcmv1.Component

	// name is the name of the component (core component of provider).
	name string
	// releaseName is the name of the Helm release to be passed to spec.releaseName of HelmRelease object
	// created for this component. Defaults to `name` if not set.
	releaseName     string
	targetNamespace string
	installSettings *helmcontrollerv2.Install
	upgradeSettings *helmcontrollerv2.Upgrade
	// helm release dependencies
	dependsOn      []fluxmeta.NamespacedObjectReference
	isCAPIProvider bool
}

type StatusAccumulator struct {
	Components             map[string]kcmv1.ComponentStatus
	CompatibilityContracts map[string]kcmv1.CompatibilityContracts
	Providers              kcmv1.Providers
}

func Reconcile(
	ctx context.Context,
	mgmtClient client.Client,
	rgnlClient client.Client,
	cluster clusterInterface,
	restConfig *rest.Config,
	release *kcmv1.Release,
	opts ReconcileComponentsOpts,
) (bool, error) {
	l := ctrl.LoggerFrom(ctx).WithName("components-reconciler")
	ctx = ctrl.LoggerInto(ctx, l)

	var (
		errs error

		statusAccumulator = &StatusAccumulator{
			Providers:              kcmv1.Providers{"infrastructure-internal"},
			Components:             make(map[string]kcmv1.ComponentStatus),
			CompatibilityContracts: make(map[string]kcmv1.CompatibilityContracts),
		}
		requeue bool

		pullSecret       = new(corev1.Secret)
		registryUsername string
		registryPassword string
	)

	if opts.SkipCertManagerInstalledCheck {
		opts.CertManagerInstalled = true
	} else {
		opts.CertManagerInstalled = certManagerInstalled(ctx, restConfig, opts.Namespace) == nil
	}
	if !opts.CertManagerInstalled {
		kcmChart := cluster.KCMComponentInfo(release, config.KCMHelmReleaseName()).ChartName
		opts.conversionWebhook = currentConversionWebhook(ctx, mgmtClient, client.ObjectKey{
			Namespace: opts.Namespace, Name: helm.ReleaseName(cluster.HelmReleasePrefix(), kcmChart),
		})
	}
	opts.GlobalValues = cluster.Components().GlobalValues

	components, err := getWrappedComponents(ctx, cluster, release, opts)
	if err != nil {
		l.Error(err, "failed to wrap KCM components")
		return requeue, err
	}

	if opts.ImagePullSecretName != nil && *opts.ImagePullSecretName != "" {
		if err := mgmtClient.Get(ctx, client.ObjectKey{Name: *opts.ImagePullSecretName, Namespace: opts.Namespace}, pullSecret); err != nil {
			l.Error(err, "failed to get ImagePullSecret", "imagePullSecret", *opts.ImagePullSecretName)
			return requeue, err
		}

		if opts.GlobalRegistry != "" {
			registryUsername, registryPassword, err = pullsecretutil.GetRegistryCredsFromPullSecret(pullSecret, opts.GlobalRegistry)
			if err != nil {
				l.Error(err, "failed to get registry credentials from ImagePullSecret", "imagePullSecret", *opts.ImagePullSecretName)
				return requeue, err
			}
		}
	}

	if err := copyRegionalProxySecret(ctx, mgmtClient, rgnlClient, cluster.GetName()); err != nil {
		l.Error(err, "copy regional proxy secret")
		return false, fmt.Errorf("copy regional proxy secret: %w", err)
	}

	hrPrefix := cluster.HelmReleasePrefix()

	for _, component := range components {
		l.V(1).Info("reconciling components", "component", component)
		var notReadyDeps []string
		for _, dep := range component.dependsOn {
			if !statusAccumulator.Components[dep.Name].Success {
				notReadyDeps = append(notReadyDeps, dep.Name)
			}
		}
		if len(notReadyDeps) > 0 {
			errMsg := "Some dependencies are not ready yet. Waiting for " + strings.Join(notReadyDeps, ", ")
			l.Info(errMsg, "template", component.Template)
			updateComponentsStatus(statusAccumulator, component, nil, errMsg)
			requeue = true
			continue
		}
		template := new(kcmv1.ProviderTemplate)
		if err := mgmtClient.Get(ctx, client.ObjectKey{Name: component.Template}, template); err != nil {
			errMsg := fmt.Sprintf("Failed to get ProviderTemplate %s: %s", component.Template, err)
			updateComponentsStatus(statusAccumulator, component, nil, errMsg)
			errs = errors.Join(errs, errors.New(errMsg))

			continue
		}

		if !template.Status.Valid {
			errMsg := fmt.Sprintf("Template %s is not marked as valid", component.Template)
			updateComponentsStatus(statusAccumulator, component, template, errMsg)
			errs = errors.Join(errs, errors.New(errMsg))

			continue
		}

		if opts.ImagePullSecretName != nil && *opts.ImagePullSecretName != "" && opts.GlobalRegistry != "" {
			if err := reconcileProviderConfigSecret(ctx, rgnlClient, registryUsername, registryPassword, opts.Namespace, &component, template); err != nil {
				errMsg := fmt.Sprintf("failed to reconcile provider secret for provider %s: %s", component.name, err)
				updateComponentsStatus(statusAccumulator, component, template, errMsg)
				errs = errors.Join(errs, errors.New(errMsg))
				continue
			}
		}

		if opts.ImagePullSecretName != nil && *opts.ImagePullSecretName != "" && component.targetNamespace != "" {
			// set extraLabels only for regional components reconciliation
			// (if mgmtClient and rgnlClient are different refs in memory)
			extraLabels := make(map[string]string)
			if mgmtClient != rgnlClient {
				extraLabels = map[string]string{kcmv1.KCMRegionLabelKey: cluster.GetName()}
			}
			if err := kubeutil.CopySecret(
				ctx,
				mgmtClient,
				rgnlClient,
				client.ObjectKey{Namespace: pullSecret.Namespace, Name: pullSecret.Name},
				component.targetNamespace,
				"",
				nil,
				extraLabels,
			); err != nil {
				errMsg := fmt.Sprintf("failed to copy imagePullSecret %q to component target namespace %q: %s", pullSecret.Name, component.targetNamespace, err)
				updateComponentsStatus(statusAccumulator, component, template, errMsg)
				errs = errors.Join(errs, errors.New(errMsg))
				continue
			}
		}

		hrReconcileOpts := getHelmReleaseReconcileOpts(cluster, component, template, opts)
		hrName := helm.ReleaseName(hrPrefix, component.name)
		_, operation, err := helm.ReconcileHelmRelease(ctx, mgmtClient, hrName, opts.Namespace, hrReconcileOpts)
		if err != nil {
			errMsg := fmt.Sprintf("Failed to reconcile HelmRelease %s/%s: %v", opts.Namespace, hrName, err)
			updateComponentsStatus(statusAccumulator, component, template, errMsg)
			errs = errors.Join(errs, errors.New(errMsg))
			continue
		}
		if operation == controllerutil.OperationResultCreated {
			record.Eventf(cluster, nil, "HelmReleaseCreated", "CreateHelmRelease", "Successfully created %s/%s HelmRelease", opts.Namespace, hrName)
		}
		if operation == controllerutil.OperationResultUpdated {
			record.Eventf(cluster, nil, "HelmReleaseUpdated", "UpdateHelmRelease", "Successfully updated %s/%s HelmRelease", opts.Namespace, hrName)
		}

		if err := checkProviderStatus(ctx, mgmtClient, rgnlClient, component, opts.Namespace, hrName); err != nil {
			l.Info("Provider is not yet ready", "template", component.Template, "err", err)
			requeue = true
			updateComponentsStatus(statusAccumulator, component, template, err.Error())
			continue
		}

		updateComponentsStatus(statusAccumulator, component, template, "")
	}

	componentsStatus := cluster.GetComponentsStatus()
	componentsStatus.AvailableProviders = statusAccumulator.Providers
	componentsStatus.CAPIContracts = statusAccumulator.CompatibilityContracts
	componentsStatus.Components = statusAccumulator.Components

	return requeue, errs
}

func getWrappedComponents(ctx context.Context, cluster clusterInterface, release *kcmv1.Release, opts ReconcileComponentsOpts) ([]component, error) {
	components := make([]component, 0, len(cluster.Components().Providers)+2)

	kcmComponent := kcmv1.Component{}
	capiComponent := kcmv1.Component{}
	if cluster.Components().Core != nil {
		kcmComponent = cluster.Components().Core.KCM
		capiComponent = cluster.Components().Core.CAPI
	}

	remediationSettings := &helmcontrollerv2.InstallRemediation{
		Retries: -1, // it is up to an operator how to remediate an install failure
	}

	kcmInfo := cluster.KCMComponentInfo(release, config.KCMHelmReleaseName())
	kcmComp := component{
		Component:       kcmComponent,
		targetNamespace: opts.Namespace,
		installSettings: &helmcontrollerv2.Install{
			Remediation: remediationSettings,
		},
		name:        kcmInfo.ChartName,
		releaseName: kcmInfo.ReleaseName,
	}
	if kcmComp.Template == "" {
		kcmComp.Template = kcmInfo.DefaultTemplate
	}

	kcmConfig, err := getComponentValues(ctx, kcmInfo.ChartName, kcmComp.Config, opts)
	if err != nil {
		return nil, err
	}
	kcmComp.Config = kcmConfig
	components = append(components, kcmComp)

	capiComp := component{
		Component: capiComponent,
		installSettings: &helmcontrollerv2.Install{
			Remediation: remediationSettings,
		},
		name:           kcmv1.CoreCAPIName,
		dependsOn:      []fluxmeta.NamespacedObjectReference{{Name: kcmInfo.ChartName}},
		isCAPIProvider: true,
	}
	if capiComp.Template == "" {
		capiComp.Template = release.Spec.CAPI.Template
	}

	capiConfig, err := getComponentValues(ctx, kcmv1.CoreCAPIName, capiComp.Config, opts)
	if err != nil {
		return nil, err
	}
	capiComp.Config = capiConfig

	components = append(components, capiComp)

	const sveltosTargetNamespace = "projectsveltos"

	for _, p := range cluster.Components().Providers {
		c := component{
			Component: p.Component,
			name:      p.Name,
			installSettings: &helmcontrollerv2.Install{
				Remediation: remediationSettings,
				CRDs:        helmcontrollerv2.CreateReplace,
			},
			upgradeSettings: &helmcontrollerv2.Upgrade{
				CRDs: helmcontrollerv2.CreateReplace,
			},
			dependsOn:      []fluxmeta.NamespacedObjectReference{{Name: kcmv1.CoreCAPIName}},
			isCAPIProvider: true,
		}
		// Try to find corresponding provider in the Release object
		if c.Template == "" {
			c.Template = release.ProviderTemplate(p.Name)
		}

		if p.Name == kcmv1.ProviderSveltosName {
			c.isCAPIProvider = false
			c.targetNamespace = sveltosTargetNamespace
			c.installSettings = &helmcontrollerv2.Install{
				CreateNamespace: true,
				Remediation:     remediationSettings,
			}
		}

		conf, err := getComponentValues(ctx, p.Name, c.Config, opts)
		if err != nil {
			return nil, err
		}
		c.Config = conf

		components = append(components, c)
	}

	return components, nil
}

func getHelmReleaseReconcileOpts(
	cluster clusterInterface,
	comp component,
	template *kcmv1.ProviderTemplate,
	opts ReconcileComponentsOpts,
) helm.ReconcileHelmReleaseOpts {
	dependsOn := make([]helmcontrollerv2.DependencyReference, 0, len(comp.dependsOn))
	hrPrefix := cluster.HelmReleasePrefix()
	for _, dep := range comp.dependsOn {
		dependsOn = append(dependsOn, helmcontrollerv2.DependencyReference{
			Namespace: dep.Namespace,
			Name:      helm.ReleaseName(hrPrefix, dep.Name),
		})
	}

	releaseName := comp.name
	if comp.releaseName != "" {
		releaseName = comp.releaseName
	}
	hrReconcileOpts := helm.ReconcileHelmReleaseOpts{
		ReleaseName:     releaseName,
		Values:          comp.Config,
		ChartRef:        template.Status.ChartRef,
		DependsOn:       dependsOn,
		TargetNamespace: comp.targetNamespace,
		Install:         comp.installSettings,
		Upgrade:         comp.upgradeSettings,
		DisableWait:     &opts.DisableWait,
		Timeout:         opts.DefaultHelmTimeout,
	}

	if opts.CreateNamespace {
		hrReconcileOpts.Install.CreateNamespace = true
	}
	if opts.KubeConfigRef != nil {
		hrReconcileOpts.KubeConfigRef = opts.KubeConfigRef
	}
	if len(opts.Labels) > 0 {
		hrReconcileOpts.Labels = opts.Labels
	}

	if template.Spec.Helm.ChartSpec != nil {
		hrReconcileOpts.ReconcileInterval = &template.Spec.Helm.ChartSpec.Interval.Duration
	}
	return hrReconcileOpts
}

func updateComponentsStatus(
	stAcc *StatusAccumulator,
	comp component,
	template *kcmv1.ProviderTemplate,
	err string,
) {
	if stAcc == nil {
		return
	}

	componentStatus := kcmv1.ComponentStatus{
		Error:    err,
		Success:  err == "",
		Template: comp.Template,
	}

	if template != nil {
		componentStatus.ExposedProviders = template.Status.Providers
		if err == "" {
			stAcc.Providers = append(stAcc.Providers, template.Status.Providers...)
			slices.Sort(stAcc.Providers)
			stAcc.Providers = slices.Compact(stAcc.Providers)
			for _, v := range template.Status.Providers {
				stAcc.CompatibilityContracts[v] = template.Status.CAPIContracts
			}
		}
	}
	stAcc.Components[comp.name] = componentStatus
}

// checkProviderStatus checks the status of a provider associated with a given
// ProviderTemplate name. Since there's no way to determine resource Kind from
// the given template iterate over all possible provider types.
func checkProviderStatus(ctx context.Context, mgmtClient, rgnlClient client.Client, component component, systemNamespace, hrName string) error {
	hr := &helmcontrollerv2.HelmRelease{}
	if err := mgmtClient.Get(ctx, client.ObjectKey{Namespace: systemNamespace, Name: hrName}, hr); err != nil {
		return fmt.Errorf("failed to check provider status: %w", err)
	}

	hrReadyCondition := fluxconditions.Get(hr, fluxmeta.ReadyCondition)
	if hrReadyCondition == nil || hrReadyCondition.ObservedGeneration != hr.Generation {
		return fmt.Errorf("HelmRelease %s/%s Ready condition is not updated yet", systemNamespace, hrName)
	}
	if hr.Status.ObservedGeneration != hr.Generation {
		return fmt.Errorf("HelmRelease %s/%s has not observed new values yet", systemNamespace, hrName)
	}
	if !fluxconditions.IsReady(hr) {
		return fmt.Errorf("HelmRelease %s/%s is not yet ready: %s", systemNamespace, hrName, hrReadyCondition.Message)
	}

	// mostly for sanity check
	latestSnapshot := hr.Status.History.Latest()
	if latestSnapshot == nil {
		return fmt.Errorf("HelmRelease %s/%s has empty deployment history in the status", systemNamespace, hrName)
	}
	if latestSnapshot.Status != helmreleasepkg.StatusDeployed.String() {
		return fmt.Errorf("HelmRelease %s/%s is not yet deployed, actual status is %s", systemNamespace, hrName, latestSnapshot.Status)
	}
	if latestSnapshot.ConfigDigest != hr.Status.LastAttemptedConfigDigest {
		return fmt.Errorf("HelmRelease %s/%s is not yet reconciled the latest values", systemNamespace, hrName)
	}

	if !component.isCAPIProvider {
		return nil
	}

	type genericProviderList interface {
		client.ObjectList
		capioperatorv1.GenericProviderList
	}

	var (
		errs error

		ldebug = ctrl.LoggerFrom(ctx).V(1)
	)
	for _, gpl := range []genericProviderList{
		&capioperatorv1.CoreProviderList{},
		&capioperatorv1.InfrastructureProviderList{},
		&capioperatorv1.BootstrapProviderList{},
		&capioperatorv1.ControlPlaneProviderList{},
		&capioperatorv1.IPAMProviderList{},
	} {
		if err := rgnlClient.List(ctx, gpl, client.MatchingLabels{kcmv1.FluxHelmChartNameKey: hr.Status.History.Latest().Name}); meta.IsNoMatchError(err) || apierrors.IsNotFound(err) {
			ldebug.Info("capi operator providers are not found", "list_type", fmt.Sprintf("%T", gpl))
			continue
		} else if err != nil {
			return fmt.Errorf("failed to list providers: %w", err)
		}

		items := gpl.GetItems()
		if len(items) == 0 { // sanity
			continue
		}

		if err := checkProviderReadiness(items); err != nil {
			errs = errors.Join(errs, err)
		}
	}

	return errs
}

func checkProviderReadiness(items []capioperatorv1.GenericProvider) error {
	var errMessages []string
	for _, gp := range items {
		if gp.GetGeneration() != gp.GetStatus().ObservedGeneration {
			errMessages = append(errMessages, "status is not updated yet")
			continue
		}
		if gp.GetSpec().Version != "" && (gp.GetStatus().InstalledVersion != nil && gp.GetSpec().Version != *gp.GetStatus().InstalledVersion) {
			errMessages = append(errMessages, fmt.Sprintf("expected version %s, actual %s", gp.GetSpec().Version, *gp.GetStatus().InstalledVersion))
			continue
		}
		if !isProviderReady(gp) {
			errMessages = append(errMessages, getFalseConditions(gp)...)
		}
	}
	if len(errMessages) == 0 {
		return nil
	}
	return fmt.Errorf("%s is not yet ready: %s", items[0].GetObjectKind().GroupVersionKind().Kind, strings.Join(errMessages, ", "))
}

func isProviderReady(gp capioperatorv1.GenericProvider) bool {
	return slices.ContainsFunc(gp.GetStatus().Conditions, func(c metav1.Condition) bool {
		return c.Type == clusterapiv1.ReadyCondition && c.Status == metav1.ConditionTrue
	})
}

func getFalseConditions(gp capioperatorv1.GenericProvider) []string {
	conditions := gp.GetStatus().Conditions
	messages := make([]string, 0, len(conditions))
	for _, cond := range conditions {
		if cond.Status == metav1.ConditionTrue {
			continue
		}
		msg := fmt.Sprintf("condition %s is in status %s", cond.Type, cond.Status)
		if cond.Message != "" {
			msg += ": " + cond.Message
		}
		messages = append(messages, msg)
	}
	return messages
}

func makeProviderSecretData(username, password string, cmp *component, template *kcmv1.ProviderTemplate) (map[string][]byte, bool, error) {
	commonStatus := template.GetCommonStatus()

	if commonStatus.Config == nil {
		return nil, true, nil
	}

	var defaultValues map[string]any
	if err := json.Unmarshal(commonStatus.Config.Raw, &defaultValues); err != nil {
		return nil, false,
			fmt.Errorf("failed to unmarshal template.status.config: %w", err)
	}

	if _, ok := defaultValues["configSecret"]; !ok {
		return nil, true, nil
	}

	userConfig := make(map[string][]byte)

	if cmp.Config != nil {
		var userProvidedValues map[string]any
		var err error

		if err := json.Unmarshal(cmp.Config.Raw, &userProvidedValues); err != nil {
			return nil, false,
				fmt.Errorf("failed to unmarshal user provided component values: %w", err)
		}

		userConfig, err = getProviderConfig(userProvidedValues)
		if err != nil {
			return nil, false, err
		}
	}

	defaultConfig, err := getProviderConfig(defaultValues)
	if err != nil {
		return nil, false, err
	}

	ociCreds := map[string][]byte{
		"OCI_USERNAME": []byte(username),
		"OCI_PASSWORD": []byte(password),
	}

	maps.Copy(defaultConfig, userConfig)
	maps.Copy(defaultConfig, ociCreds)

	return defaultConfig, false, nil
}

func getProviderConfig(vals map[string]any) (map[string][]byte, error) {
	providerConfig := make(map[string][]byte)
	providerConfigValueR, ok := vals["config"]
	if ok {
		providerConfigValue, castOk := providerConfigValueR.(map[string]any)
		if !castOk {
			return nil, errors.New("provider config value type assertion failed")
		}

		for k := range providerConfigValue {
			if val, ok := providerConfigValue[k].(string); ok {
				providerConfig[k] = []byte(val)
			}
		}
	}

	return providerConfig, nil
}

func modifyConfigSecretValues(cmp *component) error {
	if cmp.Config == nil {
		return errors.New("unexpected nil component config value")
	}

	var vals map[string]any
	if err := json.Unmarshal(cmp.Config.Raw, &vals); err != nil {
		return fmt.Errorf("failed to unmarshal component configuration: %w", err)
	}

	vals["configSecret"] = map[string]any{
		"create": false,
		"name":   getProviderConfigSecretName(cmp.name), //nolint:goconst // no need
	}

	raw, err := json.Marshal(vals)
	if err != nil {
		return fmt.Errorf("failed to marshal component configuration: %w", err)
	}

	cmp.Config.Raw = raw

	return nil
}

func reconcileProviderConfigSecret(
	ctx context.Context,
	rgnlClient client.Client,
	username, password, namespace string,
	cmp *component,
	template *kcmv1.ProviderTemplate,
) error {
	l := ctrl.LoggerFrom(ctx)
	providerSecretData, skipCreation, err := makeProviderSecretData(username, password, cmp, template)
	if err != nil {
		return fmt.Errorf("failed to generate provider secret data: %w", err)
	}

	if !skipCreation {
		if err := modifyConfigSecretValues(cmp); err != nil {
			return fmt.Errorf("failed to modify configSecret value: %w", err)
		}

		l.Info("Ensuring provider variable secret for " + cmp.name)

		secretName := getProviderConfigSecretName(cmp.name)
		providerSecret := &corev1.Secret{
			Name:      secretName,
			Namespace: namespace,
		}

		op, err := ctrl.CreateOrUpdate(ctx, rgnlClient, providerSecret, func() error {
			if providerSecret.Labels == nil {
				providerSecret.Labels = make(map[string]string)
			}
			providerSecret.Labels[kcmv1.KCMManagedLabelKey] = kcmv1.KCMManagedLabelValue
			providerSecret.Data = providerSecretData
			return nil
		})
		if err != nil {
			return fmt.Errorf("failed to create or update provider config secret %s: %w", secretName, err)
		}
		if op == controllerutil.OperationResultCreated || op == controllerutil.OperationResultUpdated {
			l.Info("Successfully mutated provider config secret", "name", secretName, "operation_result", op)
		}
	}

	return nil
}

func copyRegionalProxySecret(ctx context.Context, mgmtCl, regionalCl client.Client, regionName string) error {
	if mgmtCl == regionalCl { // the same ref in mem; skip if in mgmt cluster
		return nil
	}

	secretName, ok := os.LookupEnv(kubeutil.ProxySecretEnvName)
	if !ok || len(secretName) == 0 {
		return nil
	}

	key := client.ObjectKey{Namespace: kubeutil.CurrentNamespace(), Name: secretName}

	if err := kubeutil.CopySecret(
		ctx,
		mgmtCl,
		regionalCl,
		key,
		key.Namespace,
		"",
		nil,
		map[string]string{kcmv1.KCMRegionLabelKey: regionName},
	); err != nil {
		return fmt.Errorf("copy Secret %s from management to the regional cluster: %w", key, err)
	}

	return nil
}
