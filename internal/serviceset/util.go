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

package serviceset

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/Masterminds/semver/v3"
	addoncontrollerv1beta1 "github.com/projectsveltos/addon-controller/api/v1beta1"
	libsveltosv1beta1 "github.com/projectsveltos/libsveltos/api/v1beta1"
	corev1 "k8s.io/api/core/v1"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kubeutil "github.com/K0rdent/kcm/internal/util/kube"
	sveltosconfigutil "github.com/K0rdent/kcm/internal/util/sveltosconfig"
)

// SelfManagementClusterReference returns the ObjectReference identifying the
// management cluster pseudo-target used for self-managed ServiceSets.
func SelfManagementClusterReference() *corev1.ObjectReference {
	return &corev1.ObjectReference{
		Kind:       libsveltosv1beta1.SveltosClusterKind,
		Name:       "mgmt",
		Namespace:  "mgmt",
		APIVersion: libsveltosv1beta1.GroupVersion.WithKind(libsveltosv1beta1.SveltosClusterKind).GroupVersion().String(),
	}
}

// ObjectKey generates a unique key for a ServiceSet given the input and returns it.
func ObjectKey(systemNamespace string, cd *kcmv1.ClusterDeployment, mcs *kcmv1.MultiClusterService) client.ObjectKey {
	// We'll use the following pattern to build ServiceSet name:
	// <ClusterDeploymentName>-<MultiClusterServiceNameHash>
	// this will guarantee that the ServiceSet produced by MultiClusterService
	// has name unique for each ClusterDeployment. If the clusterDeployment is nil,
	// then serviceSet with "management" prefix will be created and system namespace.
	var serviceSetNamespace, serviceSetName string

	mcsNameHash := sha256.Sum256([]byte(mcs.Name))
	if cd == nil {
		serviceSetName = fmt.Sprintf("management-%x", mcsNameHash[:4])
		serviceSetNamespace = systemNamespace
	} else {
		serviceSetName = fmt.Sprintf("%s-%x", cd.Name, mcsNameHash[:4])
		serviceSetNamespace = cd.Namespace
	}

	return client.ObjectKey{
		Namespace: serviceSetNamespace,
		Name:      serviceSetName,
	}
}

// ClusterReference returns the reference identifying the cluster a ServiceSet targets, including
// Kind/APIVersion - not just namespace/name - so that the self-management pseudo-target (always a
// SveltosCluster named mgmt/mgmt) can never be mistaken for a real, unrelated ClusterDeployment
// that happens to also be named mgmt in namespace mgmt. An empty .spec.cluster identifies the
// self-management (mgmt) pseudo-cluster rather than a real ClusterDeployment.
func ClusterReference(serviceSet *kcmv1.ServiceSet) *corev1.ObjectReference {
	if serviceSet == nil {
		return &corev1.ObjectReference{}
	}
	if serviceSet.Spec.Cluster == "" {
		return SelfManagementClusterReference()
	}
	return &corev1.ObjectReference{
		Kind:       kcmv1.ClusterDeploymentKind,
		Name:       serviceSet.Spec.Cluster,
		Namespace:  serviceSet.Namespace,
		APIVersion: kcmv1.GroupVersion.WithKind(kcmv1.ClusterDeploymentKind).GroupVersion().String(),
	}
}

func ResolveServiceVersions(ctx context.Context, c client.Client, namespace string, services any) error {
	switch s := services.(type) {
	case []kcmv1.Service:
		ptrs := make([]*kcmv1.Service, len(s))
		for i := range s {
			ptrs[i] = &s[i]
		}
		return fillServiceVersions(ctx, c, namespace, ptrs)

	case []kcmv1.ServiceWithValues:
		ptrs := make([]*kcmv1.ServiceWithValues, len(s))
		for i := range s {
			ptrs[i] = &s[i]
		}
		return fillServiceWithValueVersions(ctx, c, namespace, ptrs)

	default:
		return fmt.Errorf("unsupported slice type %T", services)
	}
}

func fillServiceVersions(ctx context.Context, c client.Client, namespace string, services []*kcmv1.Service) error {
	for _, svc := range services {
		if svc.Version == "" && svc.Template != "" {
			template := kcmv1.ServiceTemplate{}
			if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: svc.Template}, &template); err != nil {
				return fmt.Errorf("failed to fetch template %s/%s: %w", namespace, svc.Template, err)
			}

			version := template.Spec.Version
			if version == "" && template.Spec.Helm != nil && template.Spec.Helm.ChartSpec != nil {
				version = template.Spec.Helm.ChartSpec.Version
			}

			if version == "" {
				svc.Version = svc.Template
			} else {
				svc.Version = version
			}
		}
	}
	return nil
}

func fillServiceWithValueVersions(ctx context.Context, c client.Client, namespace string, services []*kcmv1.ServiceWithValues) error {
	for _, svc := range services {
		if svc.Version == "" && svc.Template != "" {
			template := kcmv1.ServiceTemplate{}
			if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: svc.Template}, &template); err != nil {
				return fmt.Errorf("failed to fetch Template %s/%s: %w", namespace, svc.Template, err)
			}

			version := template.Spec.Version
			if version == "" && template.Spec.Helm != nil && template.Spec.Helm.ChartSpec != nil {
				version = template.Spec.Helm.ChartSpec.Version
			}

			if version == "" {
				svc.Version = svc.Template
			} else {
				svc.Version = version
			}
		}
	}
	return nil
}

// ServicesWithDesiredChains takes out the templateChain from desiredServices for each service
// and plugs it into matching service in deployedServices and returns the new list of services.
func ServicesWithDesiredChains(
	desiredServices []kcmv1.Service,
	deployedServices []kcmv1.ServiceWithValues,
) []kcmv1.Service {
	res := make([]kcmv1.Service, 0, len(deployedServices))
	chainMap := make(map[client.ObjectKey]string)

	for _, svc := range desiredServices {
		chainMap[client.ObjectKey{
			Namespace: effectiveNamespace(svc.Namespace),
			Name:      svc.Name,
		}] = svc.TemplateChain
	}

	for _, svc := range deployedServices {
		chain := chainMap[client.ObjectKey{
			Namespace: effectiveNamespace(svc.Namespace),
			Name:      svc.Name,
		}]
		res = append(res, kcmv1.Service{
			Name:          svc.Name,
			Namespace:     effectiveNamespace(svc.Namespace),
			Template:      svc.Template,
			TemplateChain: chain,
		})
	}
	return res
}

func ServicesUpgradePaths(
	ctx context.Context,
	c client.Client,
	services []kcmv1.Service,
	namespace string,
) ([]kcmv1.ServiceUpgradePaths, error) {
	l := ctrl.LoggerFrom(ctx)
	l.V(1).Info("Reconciling services upgrade paths")

	var errs error
	servicesUpgradePaths := make([]kcmv1.ServiceUpgradePaths, 0, len(services))
	for _, svc := range services {
		serviceNamespace := effectiveNamespace(svc.Namespace)

		serviceUpgradePaths := kcmv1.ServiceUpgradePaths{
			Name:      svc.Name,
			Namespace: serviceNamespace,
			Template:  svc.Template,
		}

		if svc.TemplateChain == "" {
			// Add service as an available upgrade for itself.
			// E.g., if the service needs to be upgraded with new helm values.
			if svc.Version == "" {
				svc.Version = svc.Template
			}
			serviceUpgradePaths.AvailableUpgrades = append(serviceUpgradePaths.AvailableUpgrades, kcmv1.UpgradePath{
				Versions: []kcmv1.AvailableUpgrade{{Name: svc.Template, Version: svc.Version}},
			})
			servicesUpgradePaths = append(servicesUpgradePaths, serviceUpgradePaths)
			continue
		}

		serviceTemplateChain := new(kcmv1.ServiceTemplateChain)
		key := client.ObjectKey{Name: svc.TemplateChain, Namespace: namespace}
		if err := c.Get(ctx, key, serviceTemplateChain); err != nil {
			errs = errors.Join(errs, fmt.Errorf("failed to get ServiceTemplateChain %s to fetch upgrade paths: %w", key.String(), err))
			continue
		}
		upgradePaths, err := serviceTemplateChain.Spec.UpgradePaths(svc.Template)
		if err != nil {
			errs = errors.Join(errs, fmt.Errorf("failed to get upgrade paths for ServiceTemplate %s: %w", svc.Template, err))
			continue
		}
		serviceUpgradePaths.AvailableUpgrades = upgradePaths
		servicesUpgradePaths = append(servicesUpgradePaths, serviceUpgradePaths)
	}
	return servicesUpgradePaths, errs
}

// FilterServiceDependencies filters out & returns the services
// from desired services that are NOT dependent on any other service.
// It does so by fetching all ServiceSets associated with provided
// cd & mcs from cd's namespace or from system namespace if cd is nil.
//
// A service is eligible (its count reaches zero) only when every service it
// directly or transitively depends on is fully synced — all of:
//   - status is Deployed,
//   - Status.Version == Spec.Version (no in-flight upgrade),
//   - Spec.Version == user's desired version (no advancement queued).
//
// Services in a non-Deployed state (Failed, Provisioning, etc.) are NOT treated
// as deployed, even if their dependents are already in the ServiceSet spec.
// This guarantees that a failing dependency keeps its dependents locked at
// their stored version (via BuildServicesList) rather than allowing them to be
// upgraded or mutated. The version checks extend the same protection to upgrade
// scenarios: while a dependency is mid-upgrade or about to be advanced, its
// dependents stay locked at their stored versions, ensuring upgrades propagate
// down the dependency chain in the declared order rather than all at once.
//
// CONDITIONS:
// This function depends on the following conditions to work correctly.
//
// 1. Every service referenced in a DependsOn field must also appear in
// the desired services list; referencing an absent service is an error.
//
// 2. desiredServices is expected to have its Versions already resolved by
// the caller (e.g. via ResolveServiceVersions) so the version-aware gate can
// compare against the resolved form that previous reconciles persisted in
// ServiceSet.Spec. Passing unresolved services is tolerated — comparison
// falls back to Template — but mixing resolved Spec versions with unresolved
// desired versions will lock dependents.
//
// 3. There will always be just 1 ServiceSet for every unique combination of CD & MCS.
//
// 4. This function depends solely on the ServiceSet to fetch the latest
// state of the services. Therefore, it works under the assumption that some
// other mechanism like the poller for the Sveltos adapter will update the
// ServiceSet by fetching the latest state from the specific state manager's objects.
//
// 5. Adapters MUST converge Status.Services[].Version to Spec.Services[].Version
// once a service is deployed at it: the gate has no timeout, so a Version that
// never catches up holds every dependent forever (KSM-207).
func FilterServiceDependencies(
	ctx context.Context,
	c client.Client,
	systemNamespace string,
	mcs *kcmv1.MultiClusterService,
	cd *kcmv1.ClusterDeployment,
	desiredServices []kcmv1.Service,
) ([]kcmv1.Service, error) {
	// Map of services with their indexes.
	serviceIdx := make(map[client.ObjectKey]int)
	// Map of services with the count of other services they depend on.
	dependsOnCount := make(map[client.ObjectKey]int)
	// Map of services with their dependents.
	dependents := make(map[client.ObjectKey][]client.ObjectKey)
	// Map of successfully deployed services across all servicesets of this clusterdeployment.
	deployedServices := make(map[client.ObjectKey]struct{})

	// Populate the maps.
	for i, svc := range desiredServices {
		svcKey := ServiceKey(svc.Namespace, svc.Name)
		serviceIdx[svcKey] = i
		dependsOnCount[svcKey] = len(svc.DependsOn)

		for _, d := range svc.DependsOn {
			dKey := ServiceKey(d.Namespace, d.Name)
			dependents[dKey] = append(dependents[dKey], svcKey)
		}
	}

	// Validate that every DependsOn reference resolves to a service present in
	// the desired list. Referring to an absent service is an error: the caller
	// must either add the missing service or remove the dependency.
	for _, svc := range desiredServices {
		for _, dep := range svc.DependsOn {
			depKey := ServiceKey(dep.Namespace, dep.Name)
			if _, ok := serviceIdx[depKey]; !ok {
				return nil, fmt.Errorf("service %s/%s depends on %s/%s which is not present in the desired services list",
					effectiveNamespace(svc.Namespace), svc.Name, depKey.Namespace, depKey.Name)
			}
		}
	}

	sset, err := fetchServiceSet(ctx, c, systemNamespace, mcs, cd)
	if err != nil {
		return nil, err
	}

	specVersion := make(map[client.ObjectKey]string)
	statusVersion := make(map[client.ObjectKey]string)
	statusState := make(map[client.ObjectKey]string)
	for _, svc := range sset.Spec.Services {
		specVersion[ServiceKey(svc.Namespace, svc.Name)] = ServiceVersion(svc.Version, svc.Template)
	}
	for _, svc := range sset.Status.Services {
		v := ServiceVersion(svc.Version, svc.Template)
		k := ServiceKey(svc.Namespace, svc.Name)
		statusVersion[k] = v
		statusState[k] = svc.State
	}

	// desiredServices is expected to have Versions resolved by the caller
	// (see ResolveServicesToApply). For each service, prefer Version; fall back
	// to Template — same normalisation used above for spec/status — so the
	// gate comparisons are like-for-like.
	desiredVersion := make(map[client.ObjectKey]string, len(desiredServices))
	for _, svc := range desiredServices {
		desiredVersion[ServiceKey(svc.Namespace, svc.Name)] = ServiceVersion(svc.Version, svc.Template)
	}

	// What counts as deployed for the purpose of unlocking dependents is
	// [AtDesiredVersion]: Deployed alone would unlock them mid-upgrade.
	for k := range serviceIdx {
		if AtDesiredVersion(statusState[k], statusVersion[k], specVersion[k], desiredVersion[k]) {
			deployedServices[k] = struct{}{}
		}
	}

	// Each condition above tests a service on its own account, which is not
	// enough to order a chain: a service whose version does not change in this
	// release passes all three while the service it depends on is still being
	// upgraded, and would unlock everything behind it - a transparent node. So
	// the lock travels down the chain: satisfying your dependents means your own
	// dependencies are satisfied too. Iterated to a fixpoint because dropping one
	// service can drop its dependents in turn, however long the chain is.
	for dropped := true; dropped; {
		dropped = false
		for k := range deployedServices {
			for _, dep := range desiredServices[serviceIdx[k]].DependsOn {
				if _, ok := deployedServices[ServiceKey(dep.Namespace, dep.Name)]; !ok {
					delete(deployedServices, k)
					dropped = true
					break
				}
			}
		}
	}

	// For each of the successfully deployed services,
	// decrement the depends on count of its dependents.
	for svc := range deployedServices {
		for _, d := range dependents[ServiceKey(svc.Namespace, svc.Name)] {
			dependsOnCount[ServiceKey(d.Namespace, d.Name)]--
		}
	}

	// Create a new list of services whose dependencies are fully satisfied
	// and which are therefore eligible to be applied or upgraded right away.
	// Services that are already deployed but have unsatisfied dependencies
	// (locked) are intentionally excluded here; BuildServicesList preserves
	// them at their current version by carrying them over from the stored spec.
	//
	// Ranging over desiredServices rather than the maps keeps the result in the
	// order the owner listed the services. That order is all this function
	// promises: BuildServicesList orders the final spec by dependency.
	var filtered []kcmv1.Service
	for _, svc := range desiredServices {
		if dependsOnCount[ServiceKey(svc.Namespace, svc.Name)] <= 0 {
			filtered = append(filtered, svc)
		}
	}

	return filtered, nil
}

// sortByDependency puts a dependency ahead of its dependents. Services are
// applied in the order the ServiceSet spec lists them, so name order would
// upgrade a dependent first whenever it happens to sort earlier.
//
// Depth-first post-order over the input: a service is placed once everything it
// depends on has been. That refines the input order rather than replacing it, so
// services with no dependency between them keep the order they arrived in - which
// is why the caller sorts first, and why the result is stable across reconciles.
//
// A cycle is not rejected here: the recursion stops at an already-visited service,
// so its members come out in some order instead of hanging. Cycles are reported by
// the webhook.
func sortByDependency(services []kcmv1.Service) []kcmv1.Service {
	if len(services) < 2 {
		return services
	}

	index := make(map[client.ObjectKey]int, len(services))
	for i, svc := range services {
		index[ServiceKey(svc.Namespace, svc.Name)] = i
	}

	ordered := make([]kcmv1.Service, 0, len(services))
	seen := make([]bool, len(services))

	// Depth first: a service is appended once everything it depends on within
	// the batch has been. Already seen covers both the service placed earlier and
	// the one this call is inside of, which is what keeps a cycle from recursing
	// forever - its members come out in an arbitrary but stable order instead.
	var place func(int)
	place = func(i int) {
		if seen[i] {
			return
		}
		seen[i] = true
		for _, dep := range services[i].DependsOn {
			if j, ok := index[ServiceKey(dep.Namespace, dep.Name)]; ok {
				place(j)
			}
		}
		ordered = append(ordered, services[i])
	}
	for i := range services {
		place(i)
	}

	return ordered
}

// fetchServiceSet fetches the ServiceSet associated with the provided mcs and cd.
func fetchServiceSet(ctx context.Context, c client.Client, systemNamespace string, mcs *kcmv1.MultiClusterService, cd *kcmv1.ClusterDeployment) (kcmv1.ServiceSet, error) {
	mcsName := ""
	if mcs != nil {
		mcsName = mcs.GetName()
	}

	cdName := ""
	namespace := systemNamespace
	if cd != nil {
		cdName = cd.GetName()
		namespace = cd.GetNamespace()
	}

	// Fetch serviceSet.
	// We can rely on the state of the services reported in the ServiceSet because:
	//
	// 1. We have configured a poller in the Sveltos ServiceSet controller which
	// polls the Sveltos ClusterSummary and triggers the ServiceSet Controller if
	// there is a change in the state of the services.
	//
	// 2. The ServiceSet Controller then captures the latest state of the services
	// from the ClusterSummary and updates the status of the relevant ServiceSet.
	//
	// 3. The change in the ServiceSet then triggers the ClusterDeployment or MultiClusterService
	// controller to reconcile in which this function is called and we can then can fetch the
	// latest state of the services directly from the relevant ServiceSet.
	//
	// 4. Without the poller triggering the ServiceSet controller, we would have to fetch
	// the state of the services directly from the Sveltos ClusterSummary objects here.
	//
	// 5. Therefore, it is important for any state management adapter to implement a
	// mechanism similar to the poller for the Sveltos ServiceSet controller for this
	// function to work as intended.
	serviceSetList := new(kcmv1.ServiceSetList)
	sel := fields.Everything()
	if cdName != "" {
		sel = fields.AndSelectors(sel, fields.OneTermEqualSelector(kcmv1.ServiceSetClusterIndexKey, cdName))
	}
	if mcsName != "" {
		sel = fields.AndSelectors(sel, fields.OneTermEqualSelector(kcmv1.ServiceSetMultiClusterServiceIndexKey, mcsName))
	}
	if err := c.List(ctx, serviceSetList, client.InNamespace(namespace), client.MatchingFieldsSelector{Selector: sel}); err != nil {
		return kcmv1.ServiceSet{}, fmt.Errorf("failed to list ServiceSets: %w", err)
	}

	serviceSets := []kcmv1.ServiceSet{}
	for _, sset := range serviceSetList.Items {
		/*
			We can have the following cases:

			case 1) cd == "" && mcs == "":
					This is impossible as there cannot be a ServiceSet with neither cd nor mcs set.
			case 2) cd != "" && mcs == "":
					This is a unique ServiceSet created by the ClusterDeployment Controller for the cd.
					However, when querying the kube api service for this case, ALL ServiceSets that have
					cd set are returned, which means the ServiceSets for all mcs matching the cd are also returned.
			case 3) cd == "" && mcs != "":
					This is a unique self-management ServiceSet created by the MultiClusterController for the mcs.
					Here again ALL ServiceSets that have mcs set are returned even those belonging to any cd existing
					in the system namespace.
			case 4) cd != "" && mcs != "":
					This is a unique Serviceset created by the MultiClusterController for mcs matching cd.

			So in all cases except cases 2 and 3, a max of 1 ServiceSet is returned.
		*/
		if cdName != "" && mcsName == "" && sset.Spec.MultiClusterService != "" {
			// Handle case 2. We need the ServiceSet which is created only for the cd.
			// So if cd is set and mcs is not (case 2) then we will ignore all ServiceSets
			// in the returned list which have its `.spec.multiClusterService` set, so the
			// only ServiceSet which will remain is the one created specifically for the cd.
			continue
		}
		if cdName == "" && mcsName != "" && sset.Spec.Cluster != "" {
			// Handle case 3. We need the self-management ServiceSet (empty .spec.cluster).
			// When mcs is set but cd is nil, ALL ServiceSets that have mcs set are returned,
			// including per-cluster ServiceSets for CDs living in the system namespace.
			// Ignore any ServiceSet with .spec.cluster set so only the self-management
			// one (empty .spec.cluster) remains.
			continue
		}

		serviceSets = append(serviceSets, sset)
	}

	if len(serviceSets) > 1 {
		return kcmv1.ServiceSet{}, fmt.Errorf("expected 1 ServiceSet for cd=%s/%s && mcs=%s, got %d", namespace, cdName, mcsName, len(serviceSets))
	}
	if len(serviceSets) == 0 {
		// We want 0 ServiceSets to be a no-op.
		return kcmv1.ServiceSet{}, nil
	}
	return serviceSets[0], nil
}

func makeService(s kcmv1.Service, version, template string) kcmv1.ServiceWithValues {
	return kcmv1.ServiceWithValues{
		Name: s.Name,
		// We should always use effective namespace, because service namespace in
		// serviceSet's service definition is never empty while service namespace
		// in clusterDeployment's/multiClusterService's service definition can be empty.
		// This will lead to persistent discrepancy between service definitions and
		// lead to continuous serviceSet updates.
		Namespace:   effectiveNamespace(s.Namespace),
		Version:     version,
		Template:    template,
		Values:      s.Values,
		ValuesFrom:  s.ValuesFrom,
		HelmOptions: s.HelmOptions,
		HelmAction:  s.HelmAction,
	}
}

func appendIfNotPresent(
	services []kcmv1.ServiceWithValues,
	s kcmv1.Service,
	minimumUpgrade kcmv1.AvailableUpgrade,
) []kcmv1.ServiceWithValues {
	serviceNamespace := effectiveNamespace(s.Namespace)
	exists := slices.ContainsFunc(services, func(c kcmv1.ServiceWithValues) bool {
		return c.Name == s.Name &&
			c.Namespace == serviceNamespace &&
			c.Version == minimumUpgrade.Version
	})

	if !exists {
		return append(services, makeService(s, minimumUpgrade.Version, minimumUpgrade.Name))
	}
	return services
}

// nextUpgradeStep returns the next hop towards desiredTemplate, or a zero value if
// no route reaches it.
//
// Routes are walked positionally and matched on template names rather than compared
// by version: a chain may omit .version on its available upgrades, leaving the
// version a copy of the template name, and comparing versions then found no step at
// all and jumped straight to the desired template (#3042). Only routes that reach
// desiredTemplate count, and the longest one wins, so dead-end branches are skipped
// and no hop is shortcut past (#2693).
func nextUpgradeStep(
	upgradePaths []kcmv1.ServiceUpgradePaths,
	name, namespace, currentTemplate, desiredTemplate string,
) kcmv1.AvailableUpgrade {
	var (
		best    kcmv1.AvailableUpgrade
		bestLen int
	)

	for _, path := range upgradePaths {
		if path.Name != name || effectiveNamespace(path.Namespace) != effectiveNamespace(namespace) {
			continue
		}
		// A route computed for another template cannot be positioned against this one.
		if path.Template != "" && currentTemplate != "" && path.Template != currentTemplate {
			continue
		}
		for _, route := range path.AvailableUpgrades {
			target := slices.IndexFunc(route.Versions, func(u kcmv1.AvailableUpgrade) bool {
				return u.Name == desiredTemplate
			})
			if target < 0 {
				continue // this route cannot reach the desired template
			}

			// Hops up to and including the one the service already sits at are behind us.
			next := 0
			if at := slices.IndexFunc(route.Versions[:target], func(u kcmv1.AvailableUpgrade) bool {
				return u.Name == currentTemplate
			}); at >= 0 {
				next = at + 1
			}

			if target+1 > bestLen {
				best, bestLen = route.Versions[next], target+1
			}
		}
	}

	return best
}

// isDowngrade reports whether desiredVersion is strictly older than currentVersion.
// A ServiceTemplateChain only describes upgrades, so a downgrade is not gated by it.
//
// The comparison is semantic: lexicographically "1.10.0" sorts before "1.9.0", which
// would read a real upgrade as a downgrade and let it past the chain gate. Either
// version may legitimately not be a semver — ResolveServiceVersions falls back to the
// ServiceTemplate name when the template carries no version — and then there is no
// ordering to establish, so the chain decides.
func isDowngrade(desiredVersion, currentVersion string) bool {
	desired, err := semver.NewVersion(desiredVersion)
	if err != nil {
		return false
	}
	current, err := semver.NewVersion(currentVersion)
	if err != nil {
		return false
	}
	return desired.LessThan(current)
}

// ServicesToDeploy computes the target ServiceWithValues for each service in
// filteredServices (i.e. services whose dependencies are already satisfied),
// taking into account in-flight upgrades and upgrade-path constraints.
// Services not in filteredServices are handled separately by BuildServicesList.
func ServicesToDeploy(
	upgradePaths []kcmv1.ServiceUpgradePaths,
	filteredServices []kcmv1.Service,
	serviceSet *kcmv1.ServiceSet,
) []kcmv1.ServiceWithValues {
	desiredVersions := make(map[client.ObjectKey]string)
	desiredTemplates := make(map[client.ObjectKey]string)
	deployedVersions := DeployedVersions(serviceSet)
	storedTemplates := make(map[client.ObjectKey]string)
	upgradeAvailable := make(map[client.ObjectKey]bool)

	for _, s := range filteredServices {
		key := ServiceKey(s.Namespace, s.Name)
		ver := s.Version
		if ver == "" {
			ver = s.Template
		}
		desiredVersions[key] = ver
		desiredTemplates[key] = s.Template
		upgradeAvailable[key] = true // upgradeable by default; overridden below for stored services
	}

	// For stored services that are also in filteredServices: determine upgrade
	// availability and track the deployed version. A stored version differing from
	// the deployed one means the service is in flight, and it is carried over as
	// stored with mutable fields merged from the desired spec.
	//
	// Recorded here, appended below, so the whole batch is emitted in one pass
	// over filteredServices. The order is not what reaches the provider:
	// BuildServicesList orders the final spec by dependency.
	inFlightServices := make(map[client.ObjectKey]kcmv1.ServiceWithValues)
	var services []kcmv1.ServiceWithValues

	for _, svc := range serviceSet.Spec.Services {
		key := ServiceKey(svc.Namespace, svc.Name)
		if _, ok := desiredVersions[key]; !ok {
			continue // not in filteredServices; BuildServicesList handles it
		}

		desiredVersion := desiredVersions[key]
		storedTemplates[key] = svc.Template
		upgradeAvailable[key] = svc.Version != "" && isDowngrade(desiredVersion, svc.Version) ||
			desiredTemplateInUpgradePaths(upgradePaths, svc, desiredTemplates[key], desiredVersion)

		if svc.Version == "" || svc.Version == deployedVersions[key] {
			continue // not in-flight
		}

		// In-flight: merge mutable fields from the desired spec while preserving
		// the in-flight version so upgrade-path tracking is not disrupted.
		for _, ds := range filteredServices {
			if ds.Name == svc.Name && effectiveNamespace(ds.Namespace) == effectiveNamespace(svc.Namespace) {
				svc.Values = ds.Values
				svc.ValuesFrom = ds.ValuesFrom
				svc.HelmOptions = ds.HelmOptions
				svc.HelmAction = ds.HelmAction
				break
			}
		}
		inFlightServices[key] = svc
	}

	// Process remaining filteredServices (not in-flight).
	for _, s := range filteredServices {
		key := ServiceKey(s.Namespace, s.Name)

		if svc, ok := inFlightServices[key]; ok {
			services = append(services, svc)
			continue
		}

		// skip disabled services (not deleted from target cluster)
		if s.Disable {
			continue
		}

		desiredVersion := desiredVersions[key]
		desiredTemplate := desiredTemplates[key]

		// if upgrade is not available, keep the current stored version
		if !upgradeAvailable[key] {
			idx := slices.IndexFunc(serviceSet.Spec.Services, func(svc kcmv1.ServiceWithValues) bool {
				return svc.Name == s.Name && effectiveNamespace(svc.Namespace) == key.Namespace
			})
			if idx >= 0 {
				services = append(services, makeService(s, s.Version, s.Template))
			}
			continue
		}

		// if no upgrade paths defined, deploy the desired version directly
		if len(upgradePaths) == 0 {
			services = append(services, makeService(s, desiredVersion, desiredTemplate))
			continue
		}

		// take the next hop the chain prescribes towards the desired template
		nextUpgrade := nextUpgradeStep(upgradePaths, s.Name, s.Namespace, storedTemplates[key], desiredTemplate)
		if nextUpgrade.Name == "" {
			nextUpgrade = kcmv1.AvailableUpgrade{
				Name:    desiredTemplate,
				Version: desiredVersion,
			}
		} else if nextUpgrade.Version == nextUpgrade.Name {
			// Only the template name, not a version: let ResolveServicesToApply read
			// the real one off the hop's ServiceTemplate.
			nextUpgrade.Version = ""
		}

		services = appendIfNotPresent(services, s, nextUpgrade)
	}

	return services
}

// BuildServicesList produces the final list of services for the ServiceSet spec by:
//  1. Including all services from filtered (with their computed target versions).
//  2. Preserving services from stored that are still present in desired but were
//     not included in filtered (locked — dependencies not yet satisfied).
//  3. Dropping services from stored that are no longer present in desired
//     (explicitly removed by the user).
//
// The result is ordered by the dependency graph of desired, not by where each
// service came from: locked services would otherwise trail the eligible ones in
// whatever order the stored spec had them, which can put one ahead of a locked
// service it depends on. Ranking against desired also keeps a service in place
// as it moves between locked and eligible, so the spec is not rewritten for it.
func BuildServicesList(
	stored []kcmv1.ServiceWithValues,
	filtered []kcmv1.ServiceWithValues,
	desired []kcmv1.Service,
) []kcmv1.ServiceWithValues {
	desiredSet := make(map[client.ObjectKey]struct{}, len(desired))
	for _, svc := range desired {
		desiredSet[ServiceKey(svc.Namespace, svc.Name)] = struct{}{}
	}

	filteredSet := make(map[client.ObjectKey]struct{}, len(filtered))
	for _, svc := range filtered {
		filteredSet[ServiceKey(svc.Namespace, svc.Name)] = struct{}{}
	}

	result := make([]kcmv1.ServiceWithValues, 0, len(filtered)+len(stored))
	result = append(result, filtered...)

	for _, svc := range stored {
		key := ServiceKey(svc.Namespace, svc.Name)
		if _, ok := desiredSet[key]; !ok {
			continue // no longer desired — drop it
		}
		if _, ok := filteredSet[key]; ok {
			continue // already covered by filtered — skip
		}
		result = append(result, svc) // locked — preserve at current version
	}

	// Every service in result is in desired: filtered is drawn from it and stored
	// services that are not were dropped above, so each one has a rank.
	//
	// desired is sorted by key first because sortByDependency only refines the
	// order it is given: ranking against the owner's listing would rewrite the
	// spec whenever the services were merely listed differently. Sorted on a copy
	// so the owner's CR is left untouched.
	byKey := slices.Clone(desired)
	slices.SortFunc(byKey, func(a, b kcmv1.Service) int {
		aKey := ServiceKey(a.Namespace, a.Name)
		bKey := ServiceKey(b.Namespace, b.Name)

		if n := cmp.Compare(aKey.Namespace, bKey.Namespace); n != 0 {
			return n
		}
		return cmp.Compare(aKey.Name, bKey.Name)
	})
	rank := make(map[client.ObjectKey]int, len(desired))
	for i, svc := range sortByDependency(byKey) {
		rank[ServiceKey(svc.Namespace, svc.Name)] = i
	}
	slices.SortStableFunc(result, func(a, b kcmv1.ServiceWithValues) int {
		return cmp.Compare(rank[ServiceKey(a.Namespace, a.Name)], rank[ServiceKey(b.Namespace, b.Name)])
	})

	return result
}

// ResolveServicesToApply resolves which services from desiredServices are eligible
// to be applied now (all dependencies satisfied) and computes the correct target
// version for each, taking into account upgrade paths and any in-flight upgrades
// already present in the ServiceSet spec.
func ResolveServicesToApply(
	ctx context.Context,
	c client.Client,
	systemNamespace string,
	mcs *kcmv1.MultiClusterService,
	cd *kcmv1.ClusterDeployment,
	desiredServices []kcmv1.Service,
	serviceSet *kcmv1.ServiceSet,
) ([]kcmv1.ServiceWithValues, error) {
	templateNamespace := serviceSet.Namespace

	// Resolve desiredServices' Versions once up front, on a copy to avoid
	// mutating the caller's MCS/CD CR. FilterServiceDependencies and the
	// downstream version-aware logic both consume the resolved slice, so the
	// previous double-resolve (once inside FilterServiceDependencies, once on
	// the returned filteredServices) is avoided.
	resolvedDesired := make([]kcmv1.Service, len(desiredServices))
	copy(resolvedDesired, desiredServices)
	if err := ResolveServiceVersions(ctx, c, templateNamespace, resolvedDesired); err != nil {
		return nil, fmt.Errorf("failed to resolve versions for desired services: %w", err)
	}

	filteredServices, err := FilterServiceDependencies(ctx, c, systemNamespace, mcs, cd, resolvedDesired)
	if err != nil {
		return nil, fmt.Errorf("failed to filter service dependencies: %w", err)
	}

	storedServices := serviceSet.Spec.Services
	if err := ResolveServiceVersions(ctx, c, templateNamespace, storedServices); err != nil {
		return nil, fmt.Errorf("failed to resolve versions for stored services: %w", err)
	}

	upgradePaths, err := ServicesUpgradePaths(
		ctx, c, ServicesWithDesiredChains(resolvedDesired, storedServices), templateNamespace,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to determine upgrade paths: %w", err)
	}

	servicesToDeploy := ServicesToDeploy(upgradePaths, filteredServices, serviceSet)

	// A chain hop identifies its ServiceTemplate but carries no version of its own
	// unless the chain sets one.
	if err := ResolveServiceVersions(ctx, c, templateNamespace, servicesToDeploy); err != nil {
		return nil, fmt.Errorf("failed to resolve versions for services to deploy: %w", err)
	}

	return servicesToDeploy, nil
}

// desiredTemplateInUpgradePaths reports whether the routes allow the service to
// reach the desired template at all. Matching on the template name as well as the
// version matters because a route's version may be a copy of the template name,
// which never equals the version resolved from the ServiceTemplate (#3042).
func desiredTemplateInUpgradePaths(
	upgradePaths []kcmv1.ServiceUpgradePaths,
	svc kcmv1.ServiceWithValues,
	desiredTemplate string,
	desiredVersion string,
) bool {
	var res bool
	for _, upgradePath := range upgradePaths {
		if upgradePath.Name != svc.Name || upgradePath.Namespace != effectiveNamespace(svc.Namespace) {
			continue
		}
		// we'll consider existing version can't be upgraded to the desired version
		// in case existing version does not match version upgrade paths were computed for.
		if upgradePath.Template != svc.Template {
			return false
		}
		for _, upgradeList := range upgradePath.AvailableUpgrades {
			if slices.ContainsFunc(upgradeList.Versions, func(c kcmv1.AvailableUpgrade) bool {
				return c.Name == desiredTemplate || c.Version == desiredVersion
			}) {
				return true
			}
		}
		return false
	}
	return res
}

type OperationRequisites struct {
	ObjectKey       client.ObjectKey
	MCS             *kcmv1.MultiClusterService
	CD              *kcmv1.ClusterDeployment
	SystemNamespace string
}

// ErrProviderSwitchPending is returned by [GetServiceSetWithOperation] when a
// provider switch was requested but cannot proceed yet. The caller's reconcile
// should fail with this error (rather than treat it as a no-op) so it is retried.
var ErrProviderSwitchPending = errors.New("provider switch pending")

// firstBlockedStoredService returns the first service in stored that is,
// directly or transitively through DependsOn, blocked by a disabled service
// in desired - that disabled service is the second return value - if any.
//
// A disabled service is kept in Spec.Services without being reconciled
// further (it stays deployed at its last version, see the "skip disabled
// services" case in ResolveServicesToApply); a service that depends on it
// is therefore "locked" by FilterServiceDependencies and ordinarily kept at
// its current version by BuildServicesList carrying it over from the stored
// spec. Recreating the ServiceSet from scratch under the new provider has no
// such carryover to fall back on - the fresh replacement starts with no
// stored services at all - so a locked service would be dropped outright
// rather than merely held back, even when it is not itself disabled.
func firstBlockedStoredService(stored []kcmv1.ServiceWithValues, desired []kcmv1.Service) (kcmv1.ServiceWithValues, kcmv1.Service, bool) {
	disabled := make(map[client.ObjectKey]struct{}, len(desired))
	dependsOn := make(map[client.ObjectKey][]client.ObjectKey, len(desired))
	desiredByKey := make(map[client.ObjectKey]kcmv1.Service, len(desired))
	for _, d := range desired {
		key := ServiceKey(d.Namespace, d.Name)
		desiredByKey[key] = d
		if d.Disable {
			disabled[key] = struct{}{}
		}
		for _, dep := range d.DependsOn {
			dependsOn[key] = append(dependsOn[key], ServiceKey(dep.Namespace, dep.Name))
		}
	}

	// blockedBy reports the disabled service that start depends on, directly
	// or transitively. visited guards against a dependency cycle; DependsOn
	// is not expected to contain one, but this must never hang if it does.
	var blockedBy func(start client.ObjectKey, visited map[client.ObjectKey]struct{}) (client.ObjectKey, bool)
	blockedBy = func(start client.ObjectKey, visited map[client.ObjectKey]struct{}) (client.ObjectKey, bool) {
		if _, ok := disabled[start]; ok {
			return start, true
		}
		if _, ok := visited[start]; ok {
			return client.ObjectKey{}, false
		}
		visited[start] = struct{}{}
		for _, dep := range dependsOn[start] {
			if k, ok := blockedBy(dep, visited); ok {
				return k, true
			}
		}
		return client.ObjectKey{}, false
	}

	for _, s := range stored {
		key := ServiceKey(s.Namespace, s.Name)
		if _, ok := desiredByKey[key]; !ok {
			continue // no longer desired - dropping it is the intended outcome
		}
		if blocker, ok := blockedBy(key, make(map[client.ObjectKey]struct{})); ok {
			return s, desiredByKey[blocker], true
		}
	}
	return kcmv1.ServiceWithValues{}, kcmv1.Service{}, false
}

// resolveAndBuildServiceSet resolves the services target should carry and builds the
// resulting ServiceSet. target is mutated in place by [Builder.Build].
func resolveAndBuildServiceSet(
	ctx context.Context,
	c client.Client,
	operationReq OperationRequisites,
	desiredServices []kcmv1.Service,
	selector *metav1.LabelSelector,
	target *kcmv1.ServiceSet,
) (*kcmv1.ServiceSet, error) {
	l := ctrl.LoggerFrom(ctx)

	filteredServices, err := ResolveServicesToApply(
		ctx, c, operationReq.SystemNamespace, operationReq.MCS, operationReq.CD, desiredServices, target,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve services to apply: %w", err)
	}
	l.V(1).Info("Resolved services to apply", "services", filteredServices)

	resultingServices := BuildServicesList(target.Spec.Services, filteredServices, desiredServices)
	l.V(1).Info("Services to deploy", "services", resultingServices)

	candidate, err := NewBuilder(operationReq.CD, target, selector).
		WithMultiClusterService(operationReq.MCS).
		WithServicesToDeploy(resultingServices).Build()
	if err != nil {
		return nil, fmt.Errorf("failed to build ServiceSet: %w", err)
	}
	return candidate, nil
}

// stateManagementProviderReadyForSwitch reports whether provider's own conditions confirm it
// is ready for its current Generation, rather than trusting the derived Status.Ready alone.
// The provider controller stamps each condition's ObservedGeneration when it sets it, but
// Status.Ready itself is not reset until the next reconcile overwrites the condition list; a
// concurrent spec change (e.g. to Spec.Adapter or Spec.Provisioner references) therefore
// leaves Status.Ready describing the previous Generation until that reconcile catches up. A
// provider with no conditions yet has never been reconciled, so it is never considered ready
// here either, matching Status.Ready's own zero value.
func stateManagementProviderReadyForSwitch(provider *kcmv1.StateManagementProvider) bool {
	if !provider.Status.Ready {
		return false
	}
	for _, cond := range provider.Status.Conditions {
		if cond.ObservedGeneration != provider.Generation {
			return false
		}
	}
	return true
}

// GetServiceSetWithOperation fetches or initialises the ServiceSet identified by
// operationReq.ObjectKey, runs the full services resolution pipeline, and returns
// the resulting ServiceSet together with the operation that should be performed on it.
//
// # Pipeline overview
//
// The function resolves which services to include in the ServiceSet spec through
// three stages:
//
//  1. Dependency filtering ([FilterServiceDependencies]): services whose dependencies
//     are not yet fully deployed are excluded from the "eligible" set. Only services
//     with all dependencies in [kcmv1.ServiceStateDeployed] state are eligible to be
//     applied or upgraded in this reconcile cycle.
//
//  2. Version resolution ([ServicesToDeploy]): for each eligible service the correct
//     target version is computed, respecting any in-flight upgrades already present in
//     the stored spec and honouring step-wise upgrade paths defined in
//     [kcmv1.ServiceTemplateChain].
//
//  3. List merging ([BuildServicesList]): the final spec is assembled from the eligible
//     services (with their computed versions) plus any stored services that are still
//     desired but were excluded from the eligible set (locked at their current version).
//     Services no longer present in the desired list are dropped.
//
// # Corner cases
//
// Unsatisfied dependency — if service B depends on A and A has not reached
// [kcmv1.ServiceStateDeployed] yet (e.g. it is still Provisioning), B is excluded
// from the eligible set. B is preserved in the ServiceSet spec at its current stored
// version (locked) and will become eligible once A is deployed.
//
// Failing dependency — if A is in a Failed state, B remains locked for as long as A
// stays non-Deployed. Critically, B is never upgraded or mutated while its dependency
// is failing; it is carried over from the stored spec verbatim. This prevents
// accidental mutation of a running service because one of its upstream dependencies
// entered a degraded state.
//
// Removed service with dependents — if a service is removed from the desired list
// while other desired services still reference it via DependsOn, the function returns
// an error. The controller will not reconcile until the spec is consistent (either
// the removed service is added back or all DependsOn references to it are cleaned up).
// This prevents accidental cascade-deletion of a dependent service stack.
//
// New service added as dependency of an existing deployed service — the existing
// service gains an unsatisfied dependency and is locked until the newly-added
// dependency reaches Deployed. The existing service continues to run at its current
// version on the managed cluster.
//
// In-flight upgrade — if the stored spec version for a service differs from its
// deployed version, the upgrade is already in progress. The service is emitted with
// its current in-flight version (mutable fields such as values are merged from the
// desired spec) and is not advanced to the next upgrade step until the in-flight
// version is fully deployed.
//
// No-op — if the resolved spec is identical to the existing ServiceSet spec,
// [kcmv1.ServiceSetOperationNone] is returned and no write is performed.
//
// New ServiceSet — if no ServiceSet exists at operationReq.ObjectKey, a new one is
// initialised and [kcmv1.ServiceSetOperationCreate] is returned.
func GetServiceSetWithOperation(
	ctx context.Context,
	c client.Client,
	operationReq OperationRequisites,
) (*kcmv1.ServiceSet, kcmv1.ServiceSetOperation, error) {
	l := ctrl.LoggerFrom(ctx)

	// Determine desired services and service spec from MCS or CD.
	var desiredServices []kcmv1.Service
	var serviceSpec kcmv1.ServiceSpec
	if operationReq.MCS != nil {
		desiredServices = operationReq.MCS.Spec.ServiceSpec.Services
		serviceSpec = operationReq.MCS.Spec.ServiceSpec
	} else {
		desiredServices = operationReq.CD.Spec.ServiceSpec.Services
		serviceSpec = operationReq.CD.Spec.ServiceSpec
	}

	// Resolve the provider that backs this ServiceSet.
	providerSpec, err := StateManagementProviderConfigFromServiceSpec(serviceSpec)
	if err != nil {
		return nil, kcmv1.ServiceSetOperationNone, fmt.Errorf("failed to convert ServiceSpec to provider config: %w", err)
	}
	provider := new(kcmv1.StateManagementProvider)
	if err := c.Get(ctx, client.ObjectKey{Name: providerSpec.Name}, provider); err != nil {
		return nil, kcmv1.ServiceSetOperationNone, fmt.Errorf("failed to get StateManagementProvider %s: %w", providerSpec.Name, err)
	}

	// Get ServiceSet and define the initial operation state.
	// Update by default, create if ServiceSet does not exist.
	serviceSet := new(kcmv1.ServiceSet)
	op := kcmv1.ServiceSetOperationUpdate
	err = c.Get(ctx, operationReq.ObjectKey, serviceSet)
	if apierrors.IsNotFound(err) {
		l.V(1).Info("ServiceSet does not exist", "operation", kcmv1.ServiceSetOperationCreate)
		serviceSet.SetName(operationReq.ObjectKey.Name)
		serviceSet.SetNamespace(operationReq.ObjectKey.Namespace)
		op = kcmv1.ServiceSetOperationCreate
	} else if err != nil {
		return nil, kcmv1.ServiceSetOperationNone, fmt.Errorf("failed to get ServiceSet %s: %w", operationReq.ObjectKey, err)
	}

	if op == kcmv1.ServiceSetOperationUpdate {
		if providerSpec.Name != serviceSet.Spec.Provider.Name {
			// Deleting now would leave the cluster with no functioning ServiceSet: the
			// adapter skips reconciliation while the target provider is not ready or is
			// suspended, so the old one must be kept until the switch can actually proceed.
			// Returning an error here (rather than None with a nil error) is what makes
			// the caller's reconcile requeue so the switch is retried once the provider
			// becomes usable. A terminating provider is checked separately: the provider
			// controller does not clear Status.Ready while awaiting finalization, so a
			// previously-ready provider can still be mid-deletion here. Readiness itself is
			// checked against the provider's current Generation (see
			// [stateManagementProviderReadyForSwitch]), not the possibly-stale Status.Ready
			// alone, since a concurrent spec change can otherwise race this switch.
			ready := stateManagementProviderReadyForSwitch(provider)
			if !ready || provider.Spec.Suspend || !provider.DeletionTimestamp.IsZero() {
				return serviceSet, kcmv1.ServiceSetOperationNone, fmt.Errorf("%w: StateManagementProvider %s is not usable yet (ready=%t, suspended=%t, terminating=%t)",
					ErrProviderSwitchPending, providerSpec.Name, ready, provider.Spec.Suspend, !provider.DeletionTimestamp.IsZero())
			}

			// buildProfileSpec (internal/controller/adapters/sveltos) rejects a config it
			// cannot decode, or a value it copies unvalidated into a field Sveltos's own CRD
			// schema constrains (priority, syncMode, stopMatchingBehavior), but that only
			// surfaces once the adapter tries to reconcile the replacement. Validate the same
			// configuration here, via the decoder shared with the adapter (see
			// internal/util/sveltosconfig), so a misconfigured switch is blocked before
			// anything is deleted. This is only meaningful for a Sveltos-backed provider:
			// config is opaque for any other, same as the guards in
			// internal/util/validation/services.go. Identity is checked by
			// [sveltosconfigutil.IsSveltosBacked], not providerSpec.Name - a user-assigned
			// name proves nothing about which adapter a provider actually uses.
			if sveltosconfigutil.IsSveltosBacked(provider) {
				if err := sveltosconfigutil.ValidateConfig(providerSpec.Config); err != nil {
					return serviceSet, kcmv1.ServiceSetOperationNone, fmt.Errorf("%w: StateManagementProvider %s has an invalid configuration: %w",
						ErrProviderSwitchPending, providerSpec.Name, err)
				}
			}

			// Block the switch until the user removes the blocked service from the
			// desired list (dropping it from Spec.Services under the current
			// provider first) or re-enables the disabled service blocking it, so it
			// keeps being deployed - see [firstBlockedStoredService].
			if svc, blocker, ok := firstBlockedStoredService(serviceSet.Spec.Services, desiredServices); ok {
				return serviceSet, kcmv1.ServiceSetOperationNone, fmt.Errorf("%w: ServiceSet %s has service %s/%s that would be lost switching from provider %s to %s, blocked by disabled service %s/%s; remove or re-enable it first",
					ErrProviderSwitchPending, operationReq.ObjectKey, svc.Namespace, svc.Name, serviceSet.Spec.Provider.Name, providerSpec.Name, blocker.Namespace, blocker.Name)
			}

			// ResolveServiceVersions below skips the ServiceTemplate lookup once a
			// service already carries a Version, so a stale version string would hide
			// a template that no longer exists in the target namespace. Check every
			// non-disabled desired template explicitly rather than relying on that
			// version-populated skip: this also covers MCS deployments, whose earlier
			// validation only checks SystemNamespace, not each target ServiceSet's own
			// namespace.
			for _, svc := range desiredServices {
				if svc.Disable {
					continue
				}
				if err := checkReplacementServiceTemplateReady(ctx, c, provider, operationReq.ObjectKey.Namespace, svc.Template); err != nil {
					return serviceSet, kcmv1.ServiceSetOperationNone, fmt.Errorf("%w: replacement under provider %s references ServiceTemplate %s/%s: %w",
						ErrProviderSwitchPending, providerSpec.Name, operationReq.ObjectKey.Namespace, svc.Template, err)
				}
			}

			// Resolve and build the replacement against a fresh ServiceSet (the state
			// recreation would actually start from) before authorizing deletion of the
			// one that still works: an invalid selector, a service template missing
			// from the target namespace, or any other replacement-building failure
			// would otherwise only surface after the old ServiceSet is already gone.
			fresh := new(kcmv1.ServiceSet)
			fresh.SetName(operationReq.ObjectKey.Name)
			fresh.SetNamespace(operationReq.ObjectKey.Namespace)
			candidate, err := resolveAndBuildServiceSet(ctx, c, operationReq, desiredServices, provider.Spec.Selector, fresh)
			if err != nil {
				return serviceSet, kcmv1.ServiceSetOperationNone, fmt.Errorf("%w: replacement under provider %s cannot be built yet: %w",
					ErrProviderSwitchPending, providerSpec.Name, err)
			}

			// extractRequiredLabels (used by Build to label the replacement) picks one
			// concrete value per key and can ignore a negative requirement on that same
			// key (e.g. "tier In [blue, green]" together with "tier NotIn [blue]"), so a
			// successful build does not guarantee the chosen labels actually satisfy the
			// selector. Match them against the whole selector too: a mismatch means the
			// adapter's watch would never pick the replacement up.
			sel, err := metav1.LabelSelectorAsSelector(provider.Spec.Selector)
			if err != nil {
				return serviceSet, kcmv1.ServiceSetOperationNone, fmt.Errorf("%w: StateManagementProvider %s has an invalid selector: %w",
					ErrProviderSwitchPending, providerSpec.Name, err)
			}
			if !sel.Matches(labels.Set(candidate.Labels)) {
				return serviceSet, kcmv1.ServiceSetOperationNone, fmt.Errorf("%w: replacement under provider %s would be labeled %v, which does not satisfy its selector %s",
					ErrProviderSwitchPending, providerSpec.Name, candidate.Labels, sel)
			}

			// Return the built replacement (rather than the old ServiceSet) so the
			// caller can validate it - e.g. for Kubernetes-version compatibility -
			// against what recreation will actually deploy, not the templates the
			// deleted ServiceSet happened to carry. Its identity (name/namespace)
			// still matches the old object, so deleting by it is unaffected.
			return candidate, kcmv1.ServiceSetOperationDelete, nil
		}
	}

	// Save current spec before resolveAndBuildServiceSet's Build() overwrites it in
	// place, to compare spec and decide whether action is required.
	existingSpec := serviceSet.Spec

	candidate, err := resolveAndBuildServiceSet(ctx, c, operationReq, desiredServices, provider.Spec.Selector, serviceSet)
	if err != nil {
		return nil, kcmv1.ServiceSetOperationNone, err
	}

	if op == kcmv1.ServiceSetOperationUpdate && equality.Semantic.DeepEqual(existingSpec, candidate.Spec) {
		l.V(1).Info("No actions required, ServiceSet is up to date", "operation", kcmv1.ServiceSetOperationNone)
		return serviceSet, kcmv1.ServiceSetOperationNone, nil
	}

	l.V(1).Info("ServiceSet requires action", "operation", op)
	return candidate, op, nil
}

// checkReplacementServiceTemplateReady fetches the ServiceTemplate named by templateName in
// namespace and verifies it is ready to back a provider switch's replacement ServiceSet. A
// template can be valid where it was originally validated (e.g. a per-cluster MCS's
// SystemNamespace) yet invalid in this target namespace; the adapter rejects an invalid
// template's replacement, so authorizing deletion on its account would leave the cluster with
// neither the old ServiceSet nor a working new one.
func checkReplacementServiceTemplateReady(ctx context.Context, c client.Client, provider *kcmv1.StateManagementProvider, namespace, templateName string) error {
	tmpl := new(kcmv1.ServiceTemplate)
	if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: templateName}, tmpl); err != nil {
		return fmt.Errorf("which cannot be fetched: %w", err)
	}
	if !tmpl.Status.Valid {
		return errors.New("which is not valid")
	}

	// Status.Valid can be stale for any local source reference (a Resources, Kustomize or
	// Helm ChartSource template may have one): a LocalSourceRef always names a
	// pre-existing object the ServiceTemplate controller does not create or own - even for
	// GitRepository, Bucket and OCIRepository kinds, whose SetupWithManager Owns() only
	// watches the objects reconcileRemoteSource itself creates, never one merely referenced
	// by LocalSourceRef. So the controller only reconciles on the template's own generation
	// changing, and never notices any local reference disappearing afterward, of any kind.
	// Applies regardless of provider, since any provider's adapter needs that object to
	// actually build the replacement.
	if localRef := tmpl.LocalSourceRef(); localRef != nil {
		obj, _ := tmpl.LocalSourceObject()
		if err := c.Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
			return fmt.Errorf("whose local %s source %s no longer exists: %w", localRef.Kind, client.ObjectKeyFromObject(obj), err)
		}
	}

	// Status.Valid does not guarantee the HelmChart and HelmRepository/GitRepository behind
	// it still exist: the Sveltos adapter fetches both while building the replacement's
	// Profile entry, and either disappearing after Status.Valid was last set would otherwise
	// only surface once the old ServiceSet is already gone. This only applies to a template
	// whose Helm chart is built from ChartRef or ChartSpec (what populates Status.ChartRef):
	// the adapter's own getHelmCharts dispatches a ChartSource template, or one with no
	// Spec.Helm at all (Resources, Kustomize), to a different path that CheckHelmSourceReady
	// does not model and would reject.
	if sveltosconfigutil.IsSveltosBacked(provider) && tmpl.Spec.Helm != nil && (tmpl.Spec.Helm.ChartRef != nil || tmpl.Spec.Helm.ChartSpec != nil) {
		if err := sveltosconfigutil.CheckHelmSourceReady(ctx, c, tmpl); err != nil {
			return fmt.Errorf("whose Helm source is not ready: %w", err)
		}
	}
	return nil
}

// effectiveNamespace falls back to "default" namespace in case provided service namespace is empty.
func effectiveNamespace(serviceNamespace string) string {
	if serviceNamespace == "" {
		return metav1.NamespaceDefault
	}
	return serviceNamespace
}

// ServiceVersion is the version a service states: the version itself, the
// template name otherwise - the fallback every comparison between a spec, a
// status and a desired service makes, so they compare like for like.
func ServiceVersion(version, template string) string {
	if version != "" {
		return version
	}
	return template
}

// AtDesiredVersion reports whether a service is done for the purpose of
// unlocking what depends on it: Deployed, no upgrade in flight (status == spec)
// and no advancement queued (spec == desired). Deployed on its own says nothing
// about which version is deployed, which would unlock dependents mid-upgrade.
func AtDesiredVersion(state, status, spec, desired string) bool {
	return state == kcmv1.ServiceStateDeployed && status == spec && spec == desired
}

// DeployedVersions indexes, per service, the version last confirmed on the
// cluster. Only services the provider reports as Deployed are recorded: one
// still provisioning has confirmed nothing, and a missing entry is what tells
// callers so.
func DeployedVersions(serviceSet *kcmv1.ServiceSet) map[client.ObjectKey]string {
	versions := make(map[client.ObjectKey]string, len(serviceSet.Status.Services))
	for _, state := range serviceSet.Status.Services {
		if state.State != kcmv1.ServiceStateDeployed || state.Version == "" {
			continue
		}
		versions[ServiceKey(state.Namespace, state.Name)] = state.Version
	}
	return versions
}

// FullyDeployed reports whether every service has reached the version its spec
// asks for.
//
// Stricter than Status.Deployed, which only says the provider is done with what
// it was last handed. The verifier can mark a service Deployed on the
// fingerprint of the version it is upgrading away from, leaving Status.Version
// behind Spec.Version and the stamp that advances it still owed - a state that
// looks finished but is not.
func FullyDeployed(serviceSet *kcmv1.ServiceSet) bool {
	if !serviceSet.Status.Deployed {
		return false
	}

	deployed := DeployedVersions(serviceSet)
	for _, svc := range serviceSet.Spec.Services {
		if svc.Version == "" {
			continue
		}
		if deployed[ServiceKey(svc.Namespace, svc.Name)] != svc.Version {
			return false
		}
	}
	return true
}

// ServiceKey returns a unique identifier for a service
// within [github.com/K0rdent/kcm/api/v1beta1.ServiceSpec].
func ServiceKey(namespace, name string) client.ObjectKey {
	return client.ObjectKey{
		Namespace: effectiveNamespace(namespace),
		Name:      name,
	}
}

// StateManagementProviderConfigFromServiceSpec converts ServiceSpec to StateManagementProviderConfig.
func StateManagementProviderConfigFromServiceSpec(serviceSpec kcmv1.ServiceSpec) (kcmv1.StateManagementProviderConfig, error) {
	type config struct {
		SyncMode             string                                       `json:"syncMode,omitempty"`
		TemplateResourceRefs []addoncontrollerv1beta1.TemplateResourceRef `json:"templateResourceRefs,omitempty"`
		PolicyRefs           []addoncontrollerv1beta1.PolicyRef           `json:"policyRefs,omitempty"`
		DriftIgnore          []libsveltosv1beta1.PatchSelector            `json:"driftIgnore,omitempty"`
		DriftExclusions      []libsveltosv1beta1.DriftExclusion           `json:"driftExclusions,omitempty"`
		Priority             int32                                        `json:"priority,omitempty"`
		StopOnConflict       bool                                         `json:"stopOnConflict,omitempty"`
		ContinueOnError      bool                                         `json:"continueOnError,omitempty"`
	}

	providerConfig := kcmv1.StateManagementProviderConfig{
		SelfManagement: serviceSpec.Provider.SelfManagement,
	}

	//nolint:staticcheck // SA1019: Deprecated but used for legacy support.
	cfg := config{
		SyncMode:             serviceSpec.SyncMode,
		TemplateResourceRefs: serviceSpec.TemplateResourceRefs,
		PolicyRefs:           serviceSpec.PolicyRefs,
		DriftIgnore:          serviceSpec.DriftIgnore,
		DriftExclusions:      serviceSpec.DriftExclusions,
		Priority:             serviceSpec.Priority,
		StopOnConflict:       serviceSpec.StopOnConflict,
		ContinueOnError:      serviceSpec.ContinueOnError,
	}

	switch {
	// if neither provider name nor config is set, we'll use the
	// default provider and config defined in deprecated fields
	case serviceSpec.Provider.Name == "" && serviceSpec.Provider.Config == nil:
		providerConfig.Name = kubeutil.DefaultStateManagementProvider
		raw, err := json.Marshal(cfg)
		if err != nil {
			return kcmv1.StateManagementProviderConfig{}, fmt.Errorf("failed to marshal config: %w", err)
		}
		providerConfig.Config = &apiextv1.JSON{Raw: raw}

	// if provider name is not set, but config is defined, we'll
	// use the default provider name and defined configuration
	case serviceSpec.Provider.Name == "" && serviceSpec.Provider.Config != nil:
		providerConfig.Name = kubeutil.DefaultStateManagementProvider
		providerConfig.Config = serviceSpec.Provider.Config.DeepCopy()

	// if provider name is set, but config is not defined, we'll
	// use the defined provider name and config falling back to default provider values
	// no-op
	case serviceSpec.Provider.Name != "" && serviceSpec.Provider.Config == nil:
		providerConfig.Name = serviceSpec.Provider.Name

	// if both provider name and config are set, we'll use the defined provider name and config
	// no-op
	case serviceSpec.Provider.Name != "" && serviceSpec.Provider.Config != nil:
		providerConfig = serviceSpec.Provider
		providerConfig.Config = serviceSpec.Provider.Config.DeepCopy()
	}
	return providerConfig, nil
}
