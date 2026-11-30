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

package validation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	addoncontrollerv1beta1 "github.com/projectsveltos/addon-controller/api/v1beta1"
	"k8s.io/apimachinery/pkg/api/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	"github.com/K0rdent/kcm/internal/serviceset"
	kubeutil "github.com/K0rdent/kcm/internal/util/kube"
)

var (
	errServicesHaveValidTemplates = errors.New("some services have invalid templates")
	errServicesDependency         = errors.New("some services have invalid dependencies")
	errReloadNotSupported         = errors.New("reload is not supported")
	errDriftDetectionNotSupported = errors.New("SyncModeContinuousWithDriftDetection is not supported")
)

// IsDriftDetectionNotSupported reports whether err is, or wraps, the error returned by
// [serviceSpecDriftDetection] (and its [ClusterDeployDriftDetection] /
// [MultiClusterServiceDriftDetection] wrappers) when a spec requests the unsupported
// ContinuousWithDriftDetection sync mode. It returns false for any other error, including
// one returned by the same validation for an unrelated reason (e.g. malformed provider config).
func IsDriftDetectionNotSupported(err error) bool {
	return errors.Is(err, errDriftDetectionNotSupported)
}

// serviceSpecReload validates that the given [github.com/K0rdent/kcm/api/v1beta1.ServiceSpec]
// does not request the unsupported reload (rolling restart on mounted ConfigMap/Secret change)
// feature, whether set via the deprecated top-level reload field or via the provider-specific raw config.
//
// The raw config is only interpreted as Sveltos's reloader when the spec targets the default
// (Sveltos) state-management provider: a non-default provider's config is opaque to this
// package and may not even be a JSON object, let alone use "reloader" with Sveltos's meaning.
func serviceSpecReload(spec kcmv1.ServiceSpec) error {
	// The deprecated top-level reload field is only honored by
	// [github.com/K0rdent/kcm/internal/serviceset.StateManagementProviderConfigFromServiceSpec]
	// when neither provider name nor config is set; in every other combination it has no
	// effect and must not be rejected.
	if spec.Provider.Name == "" && spec.Provider.Config == nil {
		if spec.Reload { //nolint:staticcheck // SA1019: still need to catch the deprecated field until it's removed
			return errReloadNotSupported
		}
		return nil
	}

	if spec.Provider.Config == nil || len(spec.Provider.Config.Raw) == 0 {
		return nil
	}

	if spec.Provider.Name != "" && spec.Provider.Name != kubeutil.DefaultStateManagementProvider {
		return nil
	}

	var params map[string]any
	if json.Unmarshal(spec.Provider.Config.Raw, &params) != nil {
		// Not a JSON object: nothing for reload's "reloader" key to live in.
		return nil //nolint:nilerr // intentionally lenient: an unparseable config isn't this function's concern
	}

	for key, val := range params {
		if !strings.EqualFold(key, "reloader") {
			continue
		}
		// Match json.Unmarshal's own case-insensitive key matching into a struct field,
		// which this map lookup replaces.
		if reloader, ok := val.(bool); ok && reloader {
			return errReloadNotSupported
		}
		break
	}

	return nil
}

// serviceSpecDriftDetection validates that the given [github.com/K0rdent/kcm/api/v1beta1.ServiceSpec]
// does not request the unsupported ContinuousWithDriftDetection sync mode, whether set via the
// deprecated top-level syncMode field or via the provider-specific raw config.
//
// The raw config is only interpreted as Sveltos's syncMode when the spec targets the default
// (Sveltos) state-management provider: a non-default provider's config is opaque to this
// package and may not even be a JSON object, let alone use "syncMode" with Sveltos's meaning.
func serviceSpecDriftDetection(spec kcmv1.ServiceSpec) error {
	if spec.SyncMode == string(addoncontrollerv1beta1.SyncModeContinuousWithDriftDetection) { //nolint:staticcheck // SA1019: still need to catch the deprecated field until it's removed
		return errDriftDetectionNotSupported
	}

	if spec.Provider.Config == nil {
		return nil
	}

	if spec.Provider.Name != "" && spec.Provider.Name != kubeutil.DefaultStateManagementProvider {
		return nil
	}

	type providerConfig struct {
		SyncMode string `json:"syncMode,omitempty"`
	}

	params := new(providerConfig)
	if err := json.Unmarshal(spec.Provider.Config.Raw, params); err != nil {
		return fmt.Errorf("failed to unmarshal raw config to profile configuration: %w", err)
	}

	if params.SyncMode == string(addoncontrollerv1beta1.SyncModeContinuousWithDriftDetection) {
		return errDriftDetectionNotSupported
	}

	return nil
}

// ServicesHaveValidTemplates validates the given array of [github.com/K0rdent/kcm/api/v1beta1.Service] checking
// if referenced [github.com/K0rdent/kcm/api/v1beta1.ServiceTemplate] is valid and is ready to be consumed.
func ServicesHaveValidTemplates(ctx context.Context, cl client.Client, services []kcmv1.Service, ns string) error {
	var errs error
	for _, svc := range services {
		if svc.Namespace != "" {
			for _, msg := range validation.ValidateNamespaceName(svc.Namespace, false) {
				errs = errors.Join(errs, field.Invalid(field.NewPath("namespace"), svc.Namespace, msg))
			}
		}

		if svc.Name != "" {
			for _, msg := range validation.ValidateNamespaceName(svc.Name, false) {
				errs = errors.Join(errs, field.Invalid(field.NewPath("name"), svc.Name, msg))
			}
		}

		errs = errors.Join(errs, validateServiceTemplate(ctx, cl, svc, ns))
		if svc.TemplateChain == "" {
			continue
		}
		errs = errors.Join(errs, validateServiceTemplateChain(ctx, cl, svc, ns))
	}

	if errs != nil {
		return errors.Join(errServicesHaveValidTemplates, errs)
	}
	return nil
}

// validateServiceTemplate validates the given [github.com/K0rdent/kcm/api/v1beta1.ServiceTemplate] checking if it is valid
func validateServiceTemplate(ctx context.Context, cl client.Client, svc kcmv1.Service, ns string) error {
	svcTemplate := new(kcmv1.ServiceTemplate)
	key := client.ObjectKey{Namespace: ns, Name: svc.Template}
	if err := cl.Get(ctx, key, svcTemplate); err != nil {
		return fmt.Errorf("failed to get ServiceTemplate %s: %w", key, err)
	}

	if !svcTemplate.Status.Valid {
		return fmt.Errorf("the ServiceTemplate %s is invalid with the error: %s", key, svcTemplate.Status.ValidationError)
	}

	return nil
}

// validateServiceTemplateChain validates the given [github.com/K0rdent/kcm/api/v1beta1.ServiceTemplateChain] checking if
// it contains valid [github.com/K0rdent/kcm/api/v1beta1.ServiceTemplate] with matching version.
func validateServiceTemplateChain(ctx context.Context, cl client.Client, svc kcmv1.Service, ns string) error {
	templateChain := new(kcmv1.ServiceTemplateChain)
	key := client.ObjectKey{Namespace: ns, Name: svc.TemplateChain}
	if err := cl.Get(ctx, key, templateChain); err != nil {
		return fmt.Errorf("failed to get ServiceTemplateChain %s: %w", key, err)
	}

	if !templateChain.Status.Valid {
		return fmt.Errorf("the ServiceTemplateChain %s is invalid with the error: %s", key, templateChain.Status.ValidationError)
	}

	var errs error
	matchingTemplateFound := false
	for _, t := range templateChain.Spec.SupportedTemplates {
		if t.Name != svc.Template {
			continue
		}
		template := new(kcmv1.ServiceTemplate)
		key = client.ObjectKey{Namespace: ns, Name: t.Name}
		if err := cl.Get(ctx, key, template); err != nil {
			errs = errors.Join(errs, fmt.Errorf("failed to get ServiceTemplate %s: %w", key, err))
			continue
		}
		// this error should never happen, but we check it anyway
		if !template.Status.Valid {
			errs = errors.Join(errs, fmt.Errorf("the ServiceTemplate %s is invalid with the error: %s", key, template.Status.ValidationError))
			continue
		}
		matchingTemplateFound = true
		break
	}
	if !matchingTemplateFound {
		errs = errors.Join(errs, fmt.Errorf("the ServiceTemplateChain %s does not support ServiceTemplate %s", key, svc.Template))
	}

	return errs
}

// ValidateServiceDependencyOverall calls all of the functions
// related to service dependency validation one by one.
func ValidateServiceDependencyOverall(services []kcmv1.Service) error {
	if err := validateServiceDependency(services); err != nil {
		return errors.Join(errServicesDependency, fmt.Errorf("failed service dependency validation: %w", err))
	}

	if err := validateServiceDependencyCycle(services); err != nil {
		return errors.Join(errServicesDependency, fmt.Errorf("failed service dependency cycle validation: %w", err))
	}

	return nil
}

// validateServiceDependency validates if all dependencies of services have been defined as well.
func validateServiceDependency(services []kcmv1.Service) error {
	if len(services) == 0 {
		return nil
	}

	dependsOnMap := make(map[client.ObjectKey][]client.ObjectKey)
	for _, svc := range services {
		k := serviceset.ServiceKey(svc.Namespace, svc.Name)
		dependsOnMap[k] = make([]client.ObjectKey, len(svc.DependsOn))

		for i := range svc.DependsOn {
			dependsOnMap[k][i] = serviceset.ServiceKey(svc.DependsOn[i].Namespace, svc.DependsOn[i].Name)
		}
	}

	var err error
	for svc, dependencies := range dependsOnMap {
		for _, d := range dependencies {
			if _, ok := dependsOnMap[d]; !ok {
				err = errors.Join(err, fmt.Errorf("dependency %s of service %s is not defined as a service", d, svc))
			}
		}
	}

	return err
}

// validateServiceDependencyCycle validates if there is a cycle in the services dependency graph.
func validateServiceDependencyCycle(services []kcmv1.Service) error {
	if len(services) == 0 {
		return nil
	}

	dependsOnMap := make(map[client.ObjectKey][]client.ObjectKey)
	for _, svc := range services {
		k := serviceset.ServiceKey(svc.Namespace, svc.Name)
		for _, d := range svc.DependsOn {
			dependsOnMap[k] = append(dependsOnMap[k], serviceset.ServiceKey(d.Namespace, d.Name))
		}
	}

	// We want to block the create/update/reconciliation of the
	// CD or MCS if even one of the defined services has a cycle,
	// therefore we use hasCycle instead hasCycleFrom func to traverse
	// the entire services dependency graph to look for a cycle.
	return hasCycle(dependsOnMap)
}

// hasCycle uses DFS to check for cycles in the entire
// dependency graph and returns on the first occurrence of a cycle.
func hasCycle(graph map[client.ObjectKey][]client.ObjectKey) error {
	visited := make(map[client.ObjectKey]bool)
	inStack := make(map[client.ObjectKey]bool)

	for key := range graph {
		if !visited[key] {
			if err := dfs(key, visited, inStack, graph); err != nil {
				return err
			}
		}
	}

	return nil
}

// dfs performs a depth-first-search of the graph from provided node
// and returns on first occurrence of a cycle within the sub-graph.
func dfs(node client.ObjectKey, visited, inStack map[client.ObjectKey]bool, graph map[client.ObjectKey][]client.ObjectKey) error {
	if inStack[node] {
		// We have encountered a node that is already in the current DFS path.
		return fmt.Errorf("dependency cycle detected at %s", node.String())
	}
	if visited[node] {
		// Already fully explored this node without finding a cycle on this path.
		return nil
	}
	visited[node] = true
	inStack[node] = true

	for _, d := range graph[node] {
		if err := dfs(d, visited, inStack, graph); err != nil {
			return err
		}
	}

	// Remove current key from current path before backtracking.
	inStack[node] = false
	return nil
}
