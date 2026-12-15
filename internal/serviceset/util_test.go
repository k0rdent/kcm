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
	"testing"

	helmcontrollerv2 "github.com/fluxcd/helm-controller/api/v2"
	sourcev1 "github.com/fluxcd/source-controller/api/v1"
	addoncontrollerv1beta1 "github.com/projectsveltos/addon-controller/api/v1beta1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kubeutil "github.com/K0rdent/kcm/internal/util/kube"
)

const testSystemNamespace = "test-system-ns"

func TestNextUpgradeStep(t *testing.T) {
	t.Parallel()

	// Shared upgrade paths: ingress-nginx with a two-hop route 4.11.5 -> 4.12.3
	// and a single-hop route directly to each version.
	ingressUpgradePaths := []kcmv1.ServiceUpgradePaths{
		{
			Name: "ingress-nginx",
			AvailableUpgrades: []kcmv1.UpgradePath{
				{
					Versions: []kcmv1.AvailableUpgrade{
						{Name: "ingress-nginx-4-11-5", Version: "4.11.5"},
					},
				},
				{
					Versions: []kcmv1.AvailableUpgrade{
						{Name: "ingress-nginx-4-12-3", Version: "4.12.3"},
					},
				},
				{
					Versions: []kcmv1.AvailableUpgrade{
						{Name: "ingress-nginx-4-11-5", Version: "4.11.5"},
						{Name: "ingress-nginx-4-12-3", Version: "4.12.3"},
					},
				},
			},
		},
	}

	// #3042: availableUpgrades without .version, so nothing in the route is a semver.
	stepwiseChain := kcmv1.TemplateChainSpec{SupportedTemplates: []kcmv1.SupportedTemplate{
		{
			Name:              "cert-manager-1-20-2",
			AvailableUpgrades: []kcmv1.AvailableUpgrade{{Name: "cert-manager-1-20-3"}},
		},
		{
			Name:              "cert-manager-1-20-3",
			AvailableUpgrades: []kcmv1.AvailableUpgrade{{Name: "cert-manager-1-21-1"}},
		},
		{Name: "cert-manager-1-21-1"},
	}}
	stepwisePathsFrom := func(template string) []kcmv1.ServiceUpgradePaths {
		routes, err := stepwiseChain.UpgradePaths(template)
		require.NoError(t, err)
		return []kcmv1.ServiceUpgradePaths{{
			Name:              "cert-manager",
			Namespace:         "cert-manager",
			Template:          template,
			AvailableUpgrades: routes,
		}}
	}

	tests := map[string]struct {
		upgradePaths    []kcmv1.ServiceUpgradePaths
		name            string
		namespace       string
		currentTemplate string
		desiredTemplate string
		expectedVersion string
		expectedName    string
	}{
		"sequential upgrade enforced (dead branch fix)": {
			upgradePaths:    ingressUpgradePaths,
			name:            "ingress-nginx",
			currentTemplate: "ingress-nginx-4-11-3",
			desiredTemplate: "ingress-nginx-4-12-3",
			expectedVersion: "4.11.5",
			expectedName:    "ingress-nginx-4-11-5",
		},
		"direct upgrade when no intermediate exists": {
			upgradePaths:    ingressUpgradePaths,
			name:            "ingress-nginx",
			currentTemplate: "ingress-nginx-4-11-5",
			desiredTemplate: "ingress-nginx-4-12-3",
			expectedVersion: "4.12.3",
			expectedName:    "ingress-nginx-4-12-3",
		},
		"no valid upgrade": {
			upgradePaths:    ingressUpgradePaths,
			name:            "ingress-nginx",
			currentTemplate: "ingress-nginx-4-12-3",
			desiredTemplate: "ingress-nginx-4-11-3",
		},
		// #2613: smallest candidate (2.0.0) is on a dead-end branch with no path
		// to the desired version (3.0.0); the function must skip it and pick 3.0.0.
		"dead-end branch avoided when no cross-branch path exists": {
			upgradePaths: []kcmv1.ServiceUpgradePaths{
				{
					Name: "my-app",
					AvailableUpgrades: []kcmv1.UpgradePath{
						{
							Versions: []kcmv1.AvailableUpgrade{
								{Name: "my-app-2-0-0", Version: "2.0.0"},
							},
						},
						{
							Versions: []kcmv1.AvailableUpgrade{
								{Name: "my-app-3-0-0", Version: "3.0.0"},
							},
						},
					},
				},
			},
			name:            "my-app",
			currentTemplate: "my-app-1-0-0",
			desiredTemplate: "my-app-3-0-0",
			expectedVersion: "3.0.0",
			expectedName:    "my-app-3-0-0",
		},
		"namespace mismatch returns no upgrade": {
			upgradePaths: []kcmv1.ServiceUpgradePaths{
				{
					Name:      "my-app",
					Namespace: "team-a",
					AvailableUpgrades: []kcmv1.UpgradePath{
						{
							Versions: []kcmv1.AvailableUpgrade{
								{Name: "my-app-2-0-0", Version: "2.0.0"},
							},
						},
					},
				},
			},
			name:            "my-app",
			namespace:       "team-b",
			currentTemplate: "my-app-1-0-0",
			desiredTemplate: "my-app-2-0-0",
		},
		"versionless chain steps through the intermediate template": {
			upgradePaths:    stepwisePathsFrom("cert-manager-1-20-2"),
			name:            "cert-manager",
			namespace:       "cert-manager",
			currentTemplate: "cert-manager-1-20-2",
			desiredTemplate: "cert-manager-1-21-1",
			expectedVersion: "cert-manager-1-20-3",
			expectedName:    "cert-manager-1-20-3",
		},
		"versionless chain reaches the target from the intermediate template": {
			upgradePaths:    stepwisePathsFrom("cert-manager-1-20-3"),
			name:            "cert-manager",
			namespace:       "cert-manager",
			currentTemplate: "cert-manager-1-20-3",
			desiredTemplate: "cert-manager-1-21-1",
			expectedVersion: "cert-manager-1-21-1",
			expectedName:    "cert-manager-1-21-1",
		},
		// 1.10.0 precedes 1.9.0 lexicographically but comes after it in the chain.
		"route order wins over lexicographic order": {
			upgradePaths: []kcmv1.ServiceUpgradePaths{
				{
					Name:     "my-app",
					Template: "my-app-1-8-0",
					AvailableUpgrades: []kcmv1.UpgradePath{
						{
							Versions: []kcmv1.AvailableUpgrade{
								{Name: "my-app-1-9-0", Version: "1.9.0"},
								{Name: "my-app-1-10-0", Version: "1.10.0"},
							},
						},
					},
				},
			},
			name:            "my-app",
			currentTemplate: "my-app-1-8-0",
			desiredTemplate: "my-app-1-10-0",
			expectedVersion: "1.9.0",
			expectedName:    "my-app-1-9-0",
		},
	}

	for testName, tt := range tests {
		t.Run(testName, func(t *testing.T) {
			t.Parallel()
			result := nextUpgradeStep(tt.upgradePaths, tt.name, tt.namespace, tt.currentTemplate, tt.desiredTemplate)
			require.Equal(t, tt.expectedVersion, result.Version)
			require.Equal(t, tt.expectedName, result.Name)
		})
	}
}

func Test_isDowngrade(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		desired  string
		current  string
		expected bool
	}{
		"downgrade":                      {desired: "1.9.0", current: "1.10.0", expected: true},
		"upgrade":                        {desired: "1.10.0", current: "1.9.0", expected: false},
		"same version":                   {desired: "1.9.0", current: "1.9.0", expected: false},
		"downgrade within a minor":       {desired: "1.20.2", current: "1.20.3", expected: true},
		"prerelease is older than final": {desired: "2.0.0-rc.1", current: "2.0.0", expected: true},
		// ResolveServiceVersions falls back to the template name for a ServiceTemplate
		// with no version, so an unparseable version is expected rather than exceptional.
		"desired is a template name": {desired: "cert-manager-1-20-2", current: "1.21.1", expected: false},
		"current is a template name": {desired: "1.20.2", current: "cert-manager-1-21-1", expected: false},
		"both are template names":    {desired: "cert-manager-1-20-2", current: "cert-manager-1-21-1", expected: false},
		"empty versions":             {desired: "", current: "", expected: false},
	}

	for testName, tt := range tests {
		t.Run(testName, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.expected, isDowngrade(tt.desired, tt.current))
		})
	}
}

func Test_ServicesToDeploy(t *testing.T) {
	t.Parallel()

	type testCase struct {
		description      string
		upgradePaths     []kcmv1.ServiceUpgradePaths
		desiredServices  []kcmv1.Service
		deployedServices *kcmv1.ServiceSet
		expectedServices []kcmv1.ServiceWithValues
	}

	f := func(t *testing.T, tc testCase) {
		t.Helper()
		actualServices := ServicesToDeploy(tc.upgradePaths, tc.desiredServices, tc.deployedServices)
		assert.ElementsMatch(t, tc.expectedServices, actualServices)
	}

	cases := []testCase{
		{
			description: "all-service-to-deploy",
			upgradePaths: []kcmv1.ServiceUpgradePaths{
				{
					Name:      "service1",
					Namespace: metav1.NamespaceDefault,
					Template:  "template1-1-0-0",
					AvailableUpgrades: []kcmv1.UpgradePath{
						{
							Versions: []kcmv1.AvailableUpgrade{{Name: "template1-1-0-0", Version: "1.1.0.0"}},
						},
					},
				},
				{
					Name:      "service2",
					Namespace: metav1.NamespaceDefault,
					Template:  "template2-1-0-0",
					AvailableUpgrades: []kcmv1.UpgradePath{
						{
							Versions: []kcmv1.AvailableUpgrade{{Name: "template2-1-0-0", Version: "2.1.0.0"}},
						},
					},
				},
			},
			desiredServices: []kcmv1.Service{
				{
					Name:      "service1",
					Namespace: metav1.NamespaceDefault,
					Template:  "template1-1-0-0",
					Version:   "1.1.0.0",
				},
				{
					Name:      "service2",
					Namespace: metav1.NamespaceDefault,
					Template:  "template2-1-0-0",
					Version:   "2.1.0.0",
				},
			},
			deployedServices: &kcmv1.ServiceSet{},
			expectedServices: []kcmv1.ServiceWithValues{
				{
					Name:      "service1",
					Namespace: metav1.NamespaceDefault,
					Template:  "template1-1-0-0",
					Version:   "1.1.0.0",
				},
				{
					Name:      "service2",
					Namespace: metav1.NamespaceDefault,
					Template:  "template2-1-0-0",
					Version:   "2.1.0.0",
				},
			},
		},
		{
			description: "service-to-be-upgraded",
			upgradePaths: []kcmv1.ServiceUpgradePaths{
				{
					Name:      "service1",
					Namespace: metav1.NamespaceDefault,
					Template:  "template1-1-0-0",
					AvailableUpgrades: []kcmv1.UpgradePath{
						{
							Versions: []kcmv1.AvailableUpgrade{{Name: "template1-1-5-0", Version: "1.1.5.0"}},
						},
					},
				},
				{
					Name:      "service2",
					Namespace: metav1.NamespaceDefault,
					Template:  "template2-1-0-0",
					AvailableUpgrades: []kcmv1.UpgradePath{
						{
							Versions: []kcmv1.AvailableUpgrade{{Name: "template2-1-0-0", Version: "2.1.0.0"}},
						},
					},
				},
			},
			desiredServices: []kcmv1.Service{
				{
					Name:      "service1",
					Namespace: metav1.NamespaceDefault,
					Template:  "template1-1-5-0",
					Version:   "1.1.5.0",
				},
				{
					Name:      "service2",
					Namespace: metav1.NamespaceDefault,
					Template:  "template2-1-0-0",
					Version:   "2.1.0.0",
				},
			},
			deployedServices: &kcmv1.ServiceSet{
				Status: kcmv1.ServiceSetStatus{
					Services: []kcmv1.ServiceState{
						{
							State:     kcmv1.ServiceStateDeployed,
							Name:      "service1",
							Namespace: metav1.NamespaceDefault,
							Version:   "1.1.0.0",
						},
						{
							State:     kcmv1.ServiceStateDeployed,
							Name:      "service2",
							Namespace: metav1.NamespaceDefault,
							Version:   "2.1.0.0",
						},
					},
				},
				Spec: kcmv1.ServiceSetSpec{
					Services: []kcmv1.ServiceWithValues{
						{
							Name:      "service1",
							Namespace: metav1.NamespaceDefault,
							Template:  "template1-1-0-0",
							Version:   "1.1.0.0",
						},
						{
							Name:      "service2",
							Namespace: metav1.NamespaceDefault,
							Template:  "template2-1-0-0",
							Version:   "2.1.0.0",
						},
					},
				},
			},
			expectedServices: []kcmv1.ServiceWithValues{
				{
					Name:      "service1",
					Namespace: metav1.NamespaceDefault,
					Template:  "template1-1-5-0",
					Version:   "1.1.5.0",
				},
				{
					Name:      "service2",
					Namespace: metav1.NamespaceDefault,
					Template:  "template2-1-0-0",
					Version:   "2.1.0.0",
				},
			},
		},
		{
			// Regression test: when a service's initial deployment fails, the version
			// in the ServiceSet spec is set but no "Deployed" entry appears in status.
			// A subsequent spec update (e.g., corrected helm values) must be reflected
			// in the resulting services instead of being silently discarded.
			description: "values-updated-after-failed-deploy",
			upgradePaths: []kcmv1.ServiceUpgradePaths{
				{
					Name:      "service1",
					Namespace: metav1.NamespaceDefault,
					Template:  "template1-1-0-0",
					AvailableUpgrades: []kcmv1.UpgradePath{
						{
							Versions: []kcmv1.AvailableUpgrade{{Name: "template1-1-0-0", Version: "1.1.0.0"}},
						},
					},
				},
			},
			desiredServices: []kcmv1.Service{
				{
					Name:      "service1",
					Namespace: metav1.NamespaceDefault,
					Template:  "template1-1-0-0",
					Version:   "1.1.0.0",
					// Corrected values after the failed deploy.
					Values: "replicaCount: 1\n",
				},
			},
			deployedServices: &kcmv1.ServiceSet{
				// Status has no Deployed entry — the deploy failed.
				Status: kcmv1.ServiceSetStatus{
					Services: []kcmv1.ServiceState{
						{
							State:     kcmv1.ServiceStateFailed,
							Name:      "service1",
							Namespace: metav1.NamespaceDefault,
						},
					},
				},
				Spec: kcmv1.ServiceSetSpec{
					Services: []kcmv1.ServiceWithValues{
						{
							Name:      "service1",
							Namespace: metav1.NamespaceDefault,
							Template:  "template1-1-0-0",
							Version:   "1.1.0.0",
							// Wrong values that caused the failure.
							Values: "replicaCount: two\n",
						},
					},
				},
			},
			expectedServices: []kcmv1.ServiceWithValues{
				{
					Name:      "service1",
					Namespace: metav1.NamespaceDefault,
					Template:  "template1-1-0-0",
					// Version is preserved from the ServiceSet spec (in-flight tracking).
					Version: "1.1.0.0",
					// Values must reflect the updated desired spec.
					Values: "replicaCount: 1\n",
				},
			},
		},
		{
			// Regression test: all mutable fields (ValuesFrom, HelmOptions, HelmAction) must
			// also be propagated from the desired spec when the in-flight path is taken.
			description: "mutable-fields-updated-after-failed-deploy",
			upgradePaths: []kcmv1.ServiceUpgradePaths{
				{
					Name:      "service1",
					Namespace: metav1.NamespaceDefault,
					Template:  "template1-1-0-0",
					AvailableUpgrades: []kcmv1.UpgradePath{
						{
							Versions: []kcmv1.AvailableUpgrade{{Name: "template1-1-0-0", Version: "1.1.0.0"}},
						},
					},
				},
			},
			desiredServices: []kcmv1.Service{
				{
					Name:      "service1",
					Namespace: metav1.NamespaceDefault,
					Template:  "template1-1-0-0",
					Version:   "1.1.0.0",
					ValuesFrom: []kcmv1.ValuesFrom{
						{Kind: "ConfigMap", Name: "my-config"},
					},
				},
			},
			deployedServices: &kcmv1.ServiceSet{
				Status: kcmv1.ServiceSetStatus{
					Services: []kcmv1.ServiceState{
						{
							State:     kcmv1.ServiceStateFailed,
							Name:      "service1",
							Namespace: metav1.NamespaceDefault,
						},
					},
				},
				Spec: kcmv1.ServiceSetSpec{
					Services: []kcmv1.ServiceWithValues{
						{
							Name:      "service1",
							Namespace: metav1.NamespaceDefault,
							Template:  "template1-1-0-0",
							Version:   "1.1.0.0",
							Values:    "replicaCount: two\n",
						},
					},
				},
			},
			expectedServices: []kcmv1.ServiceWithValues{
				{
					Name:      "service1",
					Namespace: metav1.NamespaceDefault,
					Template:  "template1-1-0-0",
					Version:   "1.1.0.0",
					ValuesFrom: []kcmv1.ValuesFrom{
						{Kind: "ConfigMap", Name: "my-config"},
					},
				},
			},
		},
		{
			description: "service-should-not-be-upgraded",
			upgradePaths: []kcmv1.ServiceUpgradePaths{
				{
					Name:      "service1",
					Namespace: metav1.NamespaceDefault,
					Template:  "template1-1-0-0",
					AvailableUpgrades: []kcmv1.UpgradePath{
						{
							Versions: []kcmv1.AvailableUpgrade{{Name: "template1-1-5-0", Version: "1.1.5.0"}},
						},
					},
				},
				{
					Name:      "service2",
					Namespace: metav1.NamespaceDefault,
					Template:  "template2-1-0-0",
					AvailableUpgrades: []kcmv1.UpgradePath{
						{
							Versions: []kcmv1.AvailableUpgrade{{Name: "template2-1-0-0", Version: "2.1.0.0"}},
						},
					},
				},
			},
			desiredServices: []kcmv1.Service{
				{
					Name:      "service1",
					Namespace: metav1.NamespaceDefault,
					Template:  "template1-1-5-0",
					Version:   "1.1.5.0",
				},
				{
					Name:      "service2",
					Namespace: metav1.NamespaceDefault,
					Template:  "template2-2-0-0",
					Version:   "2.2.0.0",
				},
			},
			deployedServices: &kcmv1.ServiceSet{
				Spec: kcmv1.ServiceSetSpec{
					Services: []kcmv1.ServiceWithValues{
						{
							Name:      "service1",
							Namespace: metav1.NamespaceDefault,
							Template:  "template1-1-0-0",
							Version:   "1.1.0.0",
						},
						{
							Name:      "service2",
							Namespace: metav1.NamespaceDefault,
							Template:  "template2-1-0-0",
							Version:   "2.1.0.0",
						},
					},
				},
			},
			expectedServices: []kcmv1.ServiceWithValues{
				{
					Name:      "service1",
					Namespace: metav1.NamespaceDefault,
					Template:  "template1-1-0-0",
					Version:   "1.1.0.0",
				},
				{
					Name:      "service2",
					Namespace: metav1.NamespaceDefault,
					Template:  "template2-1-0-0",
					Version:   "2.1.0.0",
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.description, func(t *testing.T) {
			t.Parallel()
			f(t, tc)
		})
	}
}

// Test_ServicesToDeploy_StepwiseChain walks a 1.20.2 -> 1.20.3 -> 1.21.1 chain one
// reconcile at a time. Regression test for #3042, where asking for 1.21.1 produced
// a single upgrade straight from 1.20.2.
func Test_ServicesToDeploy_StepwiseChain(t *testing.T) {
	t.Parallel()

	const (
		serviceName      = "cert-manager"
		serviceNamespace = "cert-manager"
	)

	chain := kcmv1.TemplateChainSpec{SupportedTemplates: []kcmv1.SupportedTemplate{
		{
			Name:              "cert-manager-1-20-2",
			AvailableUpgrades: []kcmv1.AvailableUpgrade{{Name: "cert-manager-1-20-3"}},
		},
		{
			Name:              "cert-manager-1-20-3",
			AvailableUpgrades: []kcmv1.AvailableUpgrade{{Name: "cert-manager-1-21-1"}},
		},
		{Name: "cert-manager-1-21-1"},
	}}

	// The user asks for the last version in the chain and never changes the request.
	desiredServices := []kcmv1.Service{{
		Name:          serviceName,
		Namespace:     serviceNamespace,
		Template:      "cert-manager-1-21-1",
		Version:       "1.21.1",
		TemplateChain: "chain-stepwise",
	}}

	// Mirrors ServicesUpgradePaths: routes are computed for the stored template.
	upgradePathsFor := func(t *testing.T, storedTemplate string) []kcmv1.ServiceUpgradePaths {
		t.Helper()
		routes, err := chain.UpgradePaths(storedTemplate)
		require.NoError(t, err)
		return []kcmv1.ServiceUpgradePaths{{
			Name:              serviceName,
			Namespace:         serviceNamespace,
			Template:          storedTemplate,
			AvailableUpgrades: routes,
		}}
	}

	serviceSetAt := func(storedTemplate, storedVersion, deployedVersion string) *kcmv1.ServiceSet {
		return &kcmv1.ServiceSet{
			Spec: kcmv1.ServiceSetSpec{Services: []kcmv1.ServiceWithValues{{
				Name:      serviceName,
				Namespace: serviceNamespace,
				Template:  storedTemplate,
				Version:   storedVersion,
			}}},
			Status: kcmv1.ServiceSetStatus{Services: []kcmv1.ServiceState{{
				Name:      serviceName,
				Namespace: serviceNamespace,
				Version:   deployedVersion,
				State:     kcmv1.ServiceStateDeployed,
			}}},
		}
	}

	tests := []struct {
		description      string
		storedTemplate   string
		storedVersion    string
		deployedVersion  string
		expectedTemplate string
		expectedVersion  string
	}{
		{
			// Version is left for ResolveServicesToApply to resolve — see
			// Test_ResolveServicesToApply_StepwiseChain.
			description:      "first hop is the intermediate template, not the target",
			storedTemplate:   "cert-manager-1-20-2",
			storedVersion:    "1.20.2",
			deployedVersion:  "1.20.2",
			expectedTemplate: "cert-manager-1-20-3",
			expectedVersion:  "",
		},
		{
			description:      "the hop is held while it is still in flight",
			storedTemplate:   "cert-manager-1-20-3",
			storedVersion:    "1.20.3",
			deployedVersion:  "1.20.2",
			expectedTemplate: "cert-manager-1-20-3",
			expectedVersion:  "1.20.3",
		},
		{
			description:      "the target is taken once the intermediate hop is deployed",
			storedTemplate:   "cert-manager-1-20-3",
			storedVersion:    "1.20.3",
			deployedVersion:  "1.20.3",
			expectedTemplate: "cert-manager-1-21-1",
			expectedVersion:  "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.description, func(t *testing.T) {
			t.Parallel()
			actual := ServicesToDeploy(
				upgradePathsFor(t, tc.storedTemplate),
				desiredServices,
				serviceSetAt(tc.storedTemplate, tc.storedVersion, tc.deployedVersion),
			)
			require.Len(t, actual, 1)
			require.Equal(t, tc.expectedTemplate, actual[0].Template)
			require.Equal(t, tc.expectedVersion, actual[0].Version)
		})
	}
}

// Test_ResolveServicesToApply_StepwiseChain drives the full pipeline against a real
// chain and its ServiceTemplates, so it covers the version the hop is recorded with
// too. Regression test for #3042.
func Test_ResolveServicesToApply_StepwiseChain(t *testing.T) {
	t.Parallel()

	const (
		namespace    = "kcm-system"
		cdName       = "test-cd"
		chainName    = "chain-stepwise"
		serviceName  = "cert-manager"
		serviceNs    = "cert-manager"
		templateFrom = "cert-manager-1-20-2"
		templateVia  = "cert-manager-1-20-3"
		templateTo   = "cert-manager-1-21-1"
	)

	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(kcmv1.AddToScheme(scheme))

	serviceTemplate := func(name, version string) *kcmv1.ServiceTemplate {
		return &kcmv1.ServiceTemplate{
			Name: name, Namespace: namespace,
			Spec: kcmv1.ServiceTemplateSpec{
				Helm: &kcmv1.HelmSpec{
					ChartSpec: &sourcev1.HelmChartSpec{Chart: serviceName, Version: version},
				},
			},
			Status: kcmv1.ServiceTemplateStatus{
				TemplateStatusCommon: kcmv1.TemplateStatusCommon{
					TemplateValidationStatus: kcmv1.TemplateValidationStatus{Valid: true},
				},
			},
		}
	}

	// No .version on the available upgrades: the shape the bug was reported with.
	chain := &kcmv1.ServiceTemplateChain{
		Name: chainName, Namespace: namespace,
		Spec: kcmv1.TemplateChainSpec{SupportedTemplates: []kcmv1.SupportedTemplate{
			{Name: templateFrom, AvailableUpgrades: []kcmv1.AvailableUpgrade{{Name: templateVia}}},
			{Name: templateVia, AvailableUpgrades: []kcmv1.AvailableUpgrade{{Name: templateTo}}},
			{Name: templateTo},
		}},
	}

	cd := &kcmv1.ClusterDeployment{
		Name: cdName, Namespace: namespace,
	}

	// The user asks for the last version in the chain and never changes the request.
	desiredServices := []kcmv1.Service{{
		Name:          serviceName,
		Namespace:     serviceNs,
		Template:      templateTo,
		TemplateChain: chainName,
	}}

	serviceSetAt := func(storedTemplate, storedVersion, deployedVersion string) *kcmv1.ServiceSet {
		return &kcmv1.ServiceSet{
			Name: cdName, Namespace: namespace,
			Spec: kcmv1.ServiceSetSpec{
				Cluster: cdName,
				Services: []kcmv1.ServiceWithValues{{
					Name:      serviceName,
					Namespace: serviceNs,
					Template:  storedTemplate,
					Version:   storedVersion,
				}},
			},
			Status: kcmv1.ServiceSetStatus{Services: []kcmv1.ServiceState{{
				Name:      serviceName,
				Namespace: serviceNs,
				Template:  storedTemplate,
				Version:   deployedVersion,
				State:     kcmv1.ServiceStateDeployed,
			}}},
		}
	}

	tests := []struct {
		description      string
		storedTemplate   string
		storedVersion    string
		deployedVersion  string
		expectedTemplate string
		expectedVersion  string
	}{
		{
			description:      "first hop is the intermediate template, not the target",
			storedTemplate:   templateFrom,
			storedVersion:    "1.20.2",
			deployedVersion:  "1.20.2",
			expectedTemplate: templateVia,
			expectedVersion:  "1.20.3",
		},
		{
			description:      "the hop is held while it is still in flight",
			storedTemplate:   templateVia,
			storedVersion:    "1.20.3",
			deployedVersion:  "1.20.2",
			expectedTemplate: templateVia,
			expectedVersion:  "1.20.3",
		},
		{
			description:      "the target is taken once the intermediate hop is deployed",
			storedTemplate:   templateVia,
			storedVersion:    "1.20.3",
			deployedVersion:  "1.20.3",
			expectedTemplate: templateTo,
			expectedVersion:  "1.21.1",
		},
	}

	for _, tc := range tests {
		t.Run(tc.description, func(t *testing.T) {
			t.Parallel()
			serviceSet := serviceSetAt(tc.storedTemplate, tc.storedVersion, tc.deployedVersion)
			cl := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(
					chain, cd, serviceSet,
					serviceTemplate(templateFrom, "1.20.2"),
					serviceTemplate(templateVia, "1.20.3"),
					serviceTemplate(templateTo, "1.21.1"),
				).
				WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
				WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetMultiClusterServiceIndexKey, kcmv1.ExtractServiceSetMultiClusterService).
				Build()

			actual, err := ResolveServicesToApply(
				t.Context(), cl, namespace, nil, cd, desiredServices, serviceSet,
			)
			require.NoError(t, err)
			require.Len(t, actual, 1)
			require.Equal(t, tc.expectedTemplate, actual[0].Template)
			require.Equal(t, tc.expectedVersion, actual[0].Version)
		})
	}
}

func Test_FilterServiceDependencies(t *testing.T) {
	cd := &kcmv1.ClusterDeployment{
		Name:      "test-cd",
		Namespace: "test-cd-ns",
	}

	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(kcmv1.AddToScheme(scheme))

	a := testService{kcmv1.Service{Namespace: "A", Name: "a"}}
	b := testService{kcmv1.Service{Namespace: "B", Name: "b"}}
	c := testService{kcmv1.Service{Namespace: "C", Name: "c"}}
	d := testService{kcmv1.Service{Namespace: "D", Name: "d"}}

	for _, tc := range []struct {
		testName        string
		desiredServices []testService
		objects         []client.Object
		expected        []testService
		wantErr         bool
	}{
		{
			testName: "empty",
		},
		{
			testName:        "service A provisioning",
			desiredServices: []testService{a},
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cd.GetNamespace(), Name: cd.GetName(),
					Spec: kcmv1.ServiceSetSpec{Cluster: cd.GetName()},
					Status: kcmv1.ServiceSetStatus{
						Services: []kcmv1.ServiceState{
							{Namespace: a.Namespace, Name: a.Name, State: kcmv1.ServiceStateProvisioning},
						},
					},
				},
			},
			expected: []testService{a},
		},
		{
			testName: "service A deployed",
			desiredServices: []testService{
				a,
			},
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cd.GetNamespace(), Name: cd.GetName(),
					Spec: kcmv1.ServiceSetSpec{Cluster: cd.GetName()},
					Status: kcmv1.ServiceSetStatus{
						Services: []kcmv1.ServiceState{
							{Namespace: a.Namespace, Name: a.Name, State: kcmv1.ServiceStateDeployed},
						},
					},
				},
			},
			expected: []testService{a},
		},
		{
			testName:        "service A provisioning when B->A",
			desiredServices: []testService{a, b.dependsOn(a)},
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cd.GetNamespace(), Name: cd.GetName(),
					Spec: kcmv1.ServiceSetSpec{Cluster: cd.GetName()},
					Status: kcmv1.ServiceSetStatus{
						Services: []kcmv1.ServiceState{
							{Namespace: a.Namespace, Name: a.Name, State: kcmv1.ServiceStateProvisioning},
						},
					},
				},
			},
			expected: []testService{a},
		},
		{
			testName:        "service A deployed when B->A",
			desiredServices: []testService{a, b.dependsOn(a)},
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cd.GetNamespace(), Name: cd.GetName(),
					Spec: kcmv1.ServiceSetSpec{Cluster: cd.GetName()},
					Status: kcmv1.ServiceSetStatus{
						Services: []kcmv1.ServiceState{
							{Namespace: a.Namespace, Name: a.Name, State: kcmv1.ServiceStateDeployed},
						},
					},
				},
			},
			expected: []testService{a, b},
		},
		{
			testName: "service A deployed & B provisioning when B->A",
			desiredServices: []testService{
				a,
				b.dependsOn(a),
			},
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cd.GetNamespace(), Name: cd.GetName(),
					Spec: kcmv1.ServiceSetSpec{Cluster: cd.GetName()},
					Status: kcmv1.ServiceSetStatus{
						Services: []kcmv1.ServiceState{
							{Namespace: a.Namespace, Name: a.Name, State: kcmv1.ServiceStateDeployed},
							{Namespace: b.Namespace, Name: b.Name, State: kcmv1.ServiceStateProvisioning},
						},
					},
				},
			},
			expected: []testService{a, b},
		},
		{
			testName:        "service A & B deployed when B->A",
			desiredServices: []testService{a, b.dependsOn(a)},
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cd.GetNamespace(), Name: cd.GetName(),
					Spec: kcmv1.ServiceSetSpec{Cluster: cd.GetName()},
					Status: kcmv1.ServiceSetStatus{
						Services: []kcmv1.ServiceState{
							{Namespace: a.Namespace, Name: a.Name, State: kcmv1.ServiceStateDeployed},
							{Namespace: b.Namespace, Name: b.Name, State: kcmv1.ServiceStateDeployed},
						},
					},
				},
			},
			expected: []testService{a, b},
		},
		{
			// A is failing. B (depends on A) is deployed at its current version.
			// C (depends on A) was never deployed.
			// Because A is not Deployed, B and C both have unsatisfied dependencies and
			// are excluded from the filtered list. B is locked at its stored version by
			// BuildServicesList — it stays in the spec unchanged and won't be upgraded
			// until A recovers. C (not in stored) is absent until A is deployed.
			testName:        "service A currently !Deployed with B,C->A and B is currently Deployed",
			desiredServices: []testService{a, b.dependsOn(a), c.dependsOn(a)},
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cd.GetNamespace(), Name: cd.GetName(),
					Spec: kcmv1.ServiceSetSpec{
						Cluster: cd.GetName(),
						Services: []kcmv1.ServiceWithValues{
							{Namespace: a.Namespace, Name: a.Name},
							{Namespace: b.Namespace, Name: b.Name},
						},
					},
					Status: kcmv1.ServiceSetStatus{
						Services: []kcmv1.ServiceState{
							{Namespace: a.Namespace, Name: a.Name, State: kcmv1.ServiceStateFailed},
							{Namespace: b.Namespace, Name: b.Name, State: kcmv1.ServiceStateDeployed},
						},
					},
				},
			},
			expected: []testService{a},
		},
		{
			// A is failing, C (depends on A) is provisioning. Neither is Deployed.
			// B (depends on A) also has an unsatisfied dependency.
			// Only A (no deps) is returned. B and C are locked by BuildServicesList.
			testName:        "service A currently !Deployed with B,C->A and C is currently !Deployed",
			desiredServices: []testService{a, b.dependsOn(a), c.dependsOn(a)},
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cd.GetNamespace(), Name: cd.GetName(),
					Spec: kcmv1.ServiceSetSpec{
						Cluster: cd.GetName(),
						Services: []kcmv1.ServiceWithValues{
							{Namespace: a.Namespace, Name: a.Name},
							{Namespace: c.Namespace, Name: c.Name},
						},
					},
					Status: kcmv1.ServiceSetStatus{
						Services: []kcmv1.ServiceState{
							{Namespace: a.Namespace, Name: a.Name, State: kcmv1.ServiceStateFailed},
							{Namespace: c.Namespace, Name: c.Name, State: kcmv1.ServiceStateProvisioning},
						},
					},
				},
			},
			expected: []testService{a},
		},
		{
			// A is failing. B (depends on A) is deployed. C depends on B.
			// A is not Deployed → B has an unsatisfied dependency and is excluded from filtered.
			// C is excluded with it: B is on the cluster, but what B depends on is
			// not, so B cannot stand for the chain behind it.
			// B and C are locked at their stored versions by BuildServicesList.
			testName:        "service A currently !Deployed with C->B->A and B is Deployed",
			desiredServices: []testService{a, b.dependsOn(a), c.dependsOn(b)},
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cd.GetNamespace(), Name: cd.GetName(),
					Spec: kcmv1.ServiceSetSpec{
						Cluster: cd.GetName(),
						Services: []kcmv1.ServiceWithValues{
							{Namespace: a.Namespace, Name: a.Name},
							{Namespace: b.Namespace, Name: b.Name},
						},
					},
					Status: kcmv1.ServiceSetStatus{
						Services: []kcmv1.ServiceState{
							{Namespace: a.Namespace, Name: a.Name, State: kcmv1.ServiceStateFailed},
							{Namespace: b.Namespace, Name: b.Name, State: kcmv1.ServiceStateDeployed},
						},
					},
				},
			},
			expected: []testService{a},
		},
		{
			// A is failing. B (depends on A) is provisioning. C (depends on B) was never added to spec.
			// Neither A nor B is Deployed, so both B and C have unsatisfied deps.
			// Only A (no deps) is returned. B is locked by BuildServicesList. C stays absent.
			testName:        "service A currently !Deployed with C->B->A and B is currently !Deployed",
			desiredServices: []testService{a, b.dependsOn(a), c.dependsOn(b)},
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cd.GetNamespace(), Name: cd.GetName(),
					Spec: kcmv1.ServiceSetSpec{
						Cluster: cd.GetName(),
						Services: []kcmv1.ServiceWithValues{
							{Namespace: a.Namespace, Name: a.Name},
							{Namespace: b.Namespace, Name: b.Name},
						},
					},
					Status: kcmv1.ServiceSetStatus{
						Services: []kcmv1.ServiceState{
							{Namespace: a.Namespace, Name: a.Name, State: kcmv1.ServiceStateFailed},
							{Namespace: b.Namespace, Name: b.Name, State: kcmv1.ServiceStateProvisioning},
						},
					},
				},
			},
			expected: []testService{a},
		},
		{
			// A and B are both failing. C (depends on B) is in spec (was deployed previously).
			// Neither A nor B is Deployed, so B and C both have unsatisfied deps.
			// Only A (no deps) is returned. B and C are locked by BuildServicesList.
			testName:        "service A currently !Deployed with C->B->A and B is currently !Deployed (C in spec)",
			desiredServices: []testService{a, b.dependsOn(a), c.dependsOn(b)},
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cd.GetNamespace(), Name: cd.GetName(),
					Spec: kcmv1.ServiceSetSpec{
						Cluster: cd.GetName(),
						Services: []kcmv1.ServiceWithValues{
							{Namespace: a.Namespace, Name: a.Name},
							{Namespace: b.Namespace, Name: b.Name},
							{Namespace: c.Namespace, Name: c.Name},
						},
					},
					Status: kcmv1.ServiceSetStatus{
						Services: []kcmv1.ServiceState{
							{Namespace: a.Namespace, Name: a.Name, State: kcmv1.ServiceStateFailed},
							{Namespace: b.Namespace, Name: b.Name, State: kcmv1.ServiceStateFailed},
						},
					},
				},
			},
			expected: []testService{a},
		},
		{
			// Timeline: a, b, c(->b) all deployed. Spec changes to d, b(->d), c(->b).
			// After the first reconcile d is added to the ServiceSet; b and c were preserved.
			// d then fails. d is not Deployed → b (depends on d) has an unsatisfied dep and
			// is excluded from filtered. b is locked at its stored version by BuildServicesList,
			// and so is c: b being Deployed says nothing while b itself is waiting on d.
			testName:        "deployed services preserved when newly added dependency fails",
			desiredServices: []testService{d, b.dependsOn(d), c.dependsOn(b)},
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cd.GetNamespace(), Name: cd.GetName(),
					Spec: kcmv1.ServiceSetSpec{
						Cluster: cd.GetName(),
						Services: []kcmv1.ServiceWithValues{
							// d was added in the previous reconcile; b and c were preserved.
							{Namespace: d.Namespace, Name: d.Name},
							{Namespace: b.Namespace, Name: b.Name},
							{Namespace: c.Namespace, Name: c.Name},
						},
					},
					Status: kcmv1.ServiceSetStatus{
						Services: []kcmv1.ServiceState{
							{Namespace: d.Namespace, Name: d.Name, State: kcmv1.ServiceStateFailed},
							{Namespace: b.Namespace, Name: b.Name, State: kcmv1.ServiceStateDeployed},
							{Namespace: c.Namespace, Name: c.Name, State: kcmv1.ServiceStateDeployed},
						},
					},
				},
			},
			// d: no deps → included. b and c: locked behind the failed d.
			expected: []testService{d},
		},
		{
			// Spec update introduces a as a new dependency for the previously-deployed b (now failed).
			// a is new (not in stored). b is failed → not Deployed → b and c both have unsatisfied deps.
			// Only a (no deps) is returned. b and c are locked by BuildServicesList at their stored versions.
			testName:        "previously deployed but currently failed service excluded from filtered list when new dependency is unsatisfied",
			desiredServices: []testService{a, b.dependsOn(a), c.dependsOn(b)},
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cd.GetNamespace(), Name: cd.GetName(),
					Spec: kcmv1.ServiceSetSpec{
						Cluster: cd.GetName(),
						Services: []kcmv1.ServiceWithValues{
							{Namespace: b.Namespace, Name: b.Name},
							{Namespace: c.Namespace, Name: c.Name},
						},
					},
					Status: kcmv1.ServiceSetStatus{
						Services: []kcmv1.ServiceState{
							{Namespace: b.Namespace, Name: b.Name, State: kcmv1.ServiceStateFailed},
							{Namespace: c.Namespace, Name: c.Name, State: kcmv1.ServiceStateDeployed},
						},
					},
				},
			},
			// a: no deps → included. b: depends on a (a not Deployed) → excluded, locked by BuildServicesList.
			// c: depends on b (b not Deployed) → excluded, locked by BuildServicesList.
			expected: []testService{a},
		},
		{
			// When a spec update adds a new dependency to an already-deployed service,
			// FilterServiceDependencies returns only services with all dependencies satisfied.
			// b has a new unsatisfied dependency (a) so it is excluded here; BuildServicesList
			// preserves it at its current version.
			testName:        "already deployed service excluded from filtered list when spec update adds new unsatisfied dependency",
			desiredServices: []testService{a, b.dependsOn(a), c.dependsOn(b)},
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cd.GetNamespace(), Name: cd.GetName(),
					Spec: kcmv1.ServiceSetSpec{
						Cluster: cd.GetName(),
						Services: []kcmv1.ServiceWithValues{
							// b and c were deployed before the spec change; a is brand new.
							{Namespace: b.Namespace, Name: b.Name},
							{Namespace: c.Namespace, Name: c.Name},
						},
					},
					Status: kcmv1.ServiceSetStatus{
						Services: []kcmv1.ServiceState{
							{Namespace: b.Namespace, Name: b.Name, State: kcmv1.ServiceStateDeployed},
							{Namespace: c.Namespace, Name: c.Name, State: kcmv1.ServiceStateDeployed},
						},
					},
				},
			},
			// a has no deps → included. b depends on a (unsatisfied) → excluded (locked, handled by BuildServicesList).
			// c depends on b, which is deployed but locked itself, so c is locked
			// too: b being on the cluster says nothing while what b now needs is
			// not there yet.
			expected: []testService{a},
		},
		{
			testName:        "error when dependency is absent from desired services list",
			desiredServices: []testService{b.dependsOn(a)},
			expected:        nil,
			wantErr:         true,
		},
	} {
		t.Run(tc.testName, func(t *testing.T) {
			client := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(tc.objects...).
				WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
				WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetMultiClusterServiceIndexKey, kcmv1.ExtractServiceSetMultiClusterService).
				Build()

			filtered, err := FilterServiceDependencies(t.Context(), client, testSystemNamespace, nil, cd, testServices2Services(t, tc.desiredServices))
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Len(t, tc.expected, len(filtered))
			require.ElementsMatch(t, relevantFields(t, testServices2Services(t, tc.expected)), relevantFields(t, filtered))
		})
	}
}

func Test_FilterServiceDependencies_Operation(t *testing.T) {
	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(kcmv1.AddToScheme(scheme))

	cd := &kcmv1.ClusterDeployment{
		Name:      "test-cd",
		Namespace: "test-cd-ns",
	}

	a := testService{kcmv1.Service{Namespace: "A", Name: "a"}}
	b := testService{kcmv1.Service{Namespace: "B", Name: "b"}}
	c := testService{kcmv1.Service{Namespace: "C", Name: "c"}}
	d := testService{kcmv1.Service{Namespace: "D", Name: "d"}}
	e := testService{kcmv1.Service{Namespace: "E", Name: "e"}}
	f := testService{kcmv1.Service{Namespace: "F", Name: "f"}}
	g := testService{kcmv1.Service{Namespace: "G", Name: "g"}}

	for _, tc := range []struct {
		testName        string
		desiredServices []testService
		// expectedServices is a list of services (from desiredServices) expected
		// to be returned at every iteration of the FilterServiceDependencies call.
		expectedServices [][]testService
	}{
		{
			testName: "empty",
		},
		{
			testName:        "single service",
			desiredServices: []testService{a},
			expectedServices: [][]testService{
				0: {a},
			},
		},
		{
			testName: "services B->A",
			desiredServices: []testService{
				a,
				b.dependsOn(a),
			},
			expectedServices: [][]testService{
				0: {a},
				1: {a, b},
			},
		},
		{
			testName: "services A->D, B->D, C->EF, D->E, E, F->E, G",
			desiredServices: []testService{
				a.dependsOn(d),
				b.dependsOn(d),
				c.dependsOn(e, f),
				d.dependsOn(e),
				e,
				f.dependsOn(e),
				g,
			},
			expectedServices: [][]testService{
				0: {e, g},
				1: {e, g, d, f},
				2: {e, g, d, f, c, a, b},
			},
		},
	} {
		t.Run(tc.testName, func(t *testing.T) {
			var err error
			var filtered []kcmv1.Service

			ssetCD := &kcmv1.ServiceSet{
				Namespace: cd.GetNamespace(), Name: cd.GetName(),
				Spec: kcmv1.ServiceSetSpec{Cluster: cd.GetName()},
			}

			for itr := range tc.expectedServices {
				for _, svc := range filtered {
					sstate := kcmv1.ServiceState{
						Namespace: svc.Namespace, Name: svc.Name, State: kcmv1.ServiceStateDeployed,
					}
					ssetCD.Status.Services = append(ssetCD.Status.Services, sstate)
				}

				client := fake.NewClientBuilder().
					WithScheme(scheme).
					WithObjects(ssetCD).
					WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
					Build()

				filtered, err = FilterServiceDependencies(t.Context(), client, testSystemNamespace, nil, cd, testServices2Services(t, tc.desiredServices))
				require.NoError(t, err)
				// For each iteration of desiredServices being filtered wrt dependencies,
				// we expect the returned filtered services to match the expected services.
				require.ElementsMatch(
					t,
					relevantFields(t, testServices2Services(t, tc.expectedServices[itr])),
					relevantFields(t, filtered),
				)
			}
		})
	}
}

func TestUtil_StateManagementProviderConfigFromServiceSpec(t *testing.T) {
	t.Parallel()

	type testCase struct {
		description string
		spec        kcmv1.ServiceSpec
		want        kcmv1.StateManagementProviderConfig
	}

	f := func(t *testing.T, tc testCase) {
		t.Helper()
		actual, err := StateManagementProviderConfigFromServiceSpec(tc.spec)
		require.NoError(t, err)
		require.Equal(t, tc.want, actual)
	}

	testCases := []testCase{
		{
			description: "neither provider name nor config is set",
			spec: kcmv1.ServiceSpec{
				PolicyRefs: []addoncontrollerv1beta1.PolicyRef{ //nolint:staticcheck // SA1019: legacy field conversion under test
					{
						Name:           "policy-name",
						Namespace:      "policy-namespace",
						Kind:           "ConfigMap",
						DeploymentType: addoncontrollerv1beta1.DeploymentTypeRemote,
					},
				},
			},
			want: kcmv1.StateManagementProviderConfig{
				Name: kubeutil.DefaultStateManagementProvider,
				Config: &apiextv1.JSON{
					Raw: []byte(`{"policyRefs":[{"namespace":"policy-namespace","name":"policy-name","kind":"ConfigMap","deploymentType":"Remote"}]}`),
				},
			},
		},
		{
			description: "provider name is not set, config is set",
			spec: kcmv1.ServiceSpec{
				Provider: kcmv1.StateManagementProviderConfig{
					Config: &apiextv1.JSON{
						Raw: []byte(`{"policyRefs":[{"namespace":"policy-namespace","name":"policy-name","kind":"ConfigMap","deploymentType":"Remote"}]}`),
					},
					SelfManagement: false,
				},
			},
			want: kcmv1.StateManagementProviderConfig{
				Name: kubeutil.DefaultStateManagementProvider,
				Config: &apiextv1.JSON{
					Raw: []byte(`{"policyRefs":[{"namespace":"policy-namespace","name":"policy-name","kind":"ConfigMap","deploymentType":"Remote"}]}`),
				},
				SelfManagement: false,
			},
		},
		{
			description: "provider name is not set, config is set, deprecated fields are discarded",
			spec: kcmv1.ServiceSpec{
				Provider: kcmv1.StateManagementProviderConfig{
					Config: &apiextv1.JSON{
						Raw: []byte(`{"policyRefs":[{"namespace":"policy-namespace","name":"policy-name","kind":"ConfigMap","deploymentType":"Remote"}]}`),
					},
					SelfManagement: true,
				},
				PolicyRefs: []addoncontrollerv1beta1.PolicyRef{ //nolint:staticcheck // SA1019: legacy field conversion under test
					{
						Name:           "discarded-policy-name",
						Namespace:      "discarded-policy-namespace",
						Kind:           "ConfigMap",
						DeploymentType: addoncontrollerv1beta1.DeploymentTypeRemote,
					},
				},
			},
			want: kcmv1.StateManagementProviderConfig{
				Name: kubeutil.DefaultStateManagementProvider,
				Config: &apiextv1.JSON{
					Raw: []byte(`{"policyRefs":[{"namespace":"policy-namespace","name":"policy-name","kind":"ConfigMap","deploymentType":"Remote"}]}`),
				},
				SelfManagement: true,
			},
		},
		{
			description: "provider name is set, config is not set",
			spec: kcmv1.ServiceSpec{
				Provider: kcmv1.StateManagementProviderConfig{
					Name:           "custom-provider",
					SelfManagement: false,
				},
			},
			want: kcmv1.StateManagementProviderConfig{
				Name:           "custom-provider",
				SelfManagement: false,
			},
		},
		{
			description: "provider name is set, config is not set, self management is set to true",
			spec: kcmv1.ServiceSpec{
				Provider: kcmv1.StateManagementProviderConfig{
					Name:           "custom-provider",
					SelfManagement: true,
				},
			},
			want: kcmv1.StateManagementProviderConfig{
				Name:           "custom-provider",
				SelfManagement: true,
			},
		},
		{
			description: "provider name is set, config is set",
			spec: kcmv1.ServiceSpec{
				Provider: kcmv1.StateManagementProviderConfig{
					Name: "custom-provider",
					Config: &apiextv1.JSON{
						Raw: []byte(`
{
  "policyRefs":
  [
    {
      "namespace":"policy-namespace",
      "name":"policy-name",
      "kind":"ConfigMap",
      "deploymentType":"Remote"
    }
  ],
  "syncMode":"OneTime",
  "continueOnError":true
}`),
					},
					SelfManagement: false,
				},
			},
			want: kcmv1.StateManagementProviderConfig{
				Name: "custom-provider",
				Config: &apiextv1.JSON{
					Raw: []byte(`
{
  "policyRefs":
  [
    {
      "namespace":"policy-namespace",
      "name":"policy-name",
      "kind":"ConfigMap",
      "deploymentType":"Remote"
    }
  ],
  "syncMode":"OneTime",
  "continueOnError":true
}`),
				},
				SelfManagement: false,
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.description, func(t *testing.T) {
			t.Parallel()
			f(t, tc)
		})
	}
}

// testService is only used for testing purposes.
// TODO: Maybe can be used in a non-test file if we find it
// useful in making test related to services more readable.
type testService struct {
	kcmv1.Service
}

func (s testService) dependsOn(services ...testService) testService {
	for _, d := range services {
		s.DependsOn = append(s.DependsOn, kcmv1.ServiceDependsOn{
			Namespace: d.Namespace, Name: d.Name,
		})
	}
	return s
}

func testServices2Services(t *testing.T, services []testService) []kcmv1.Service {
	t.Helper()
	ret := []kcmv1.Service{}
	for _, svc := range services {
		ret = append(ret, kcmv1.Service{
			Namespace: svc.Namespace, Name: svc.Name, DependsOn: svc.DependsOn,
		})
	}
	return ret
}

func relevantFields(t *testing.T, services []kcmv1.Service) []map[client.ObjectKey]struct{} {
	t.Helper()
	result := make([]map[client.ObjectKey]struct{}, len(services))
	for i, svc := range services {
		result[i] = map[client.ObjectKey]struct{}{
			ServiceKey(svc.Namespace, svc.Name): {},
		}
	}
	return result
}

func Test_BuildServicesList(t *testing.T) {
	t.Parallel()

	svcA := kcmv1.ServiceWithValues{Namespace: "A", Name: "a", Version: "1.0"}
	svcB := kcmv1.ServiceWithValues{Namespace: "B", Name: "b", Version: "1.0"}
	svcC := kcmv1.ServiceWithValues{Namespace: "C", Name: "c", Version: "1.0"}
	svcD := kcmv1.ServiceWithValues{Namespace: "D", Name: "d", Version: "1.0"}

	desiredAll := []kcmv1.Service{
		{Namespace: "A", Name: "a"},
		{Namespace: "B", Name: "b"},
		{Namespace: "C", Name: "c"},
	}

	for _, tc := range []struct {
		testName string
		stored   []kcmv1.ServiceWithValues
		filtered []kcmv1.ServiceWithValues
		desired  []kcmv1.Service
		expected []kcmv1.ServiceWithValues
	}{
		{
			testName: "empty",
		},
		{
			testName: "all services in filtered are included",
			stored:   nil,
			filtered: []kcmv1.ServiceWithValues{svcA, svcB},
			desired:  desiredAll,
			expected: []kcmv1.ServiceWithValues{svcA, svcB},
		},
		{
			testName: "locked service preserved from stored when not in filtered",
			stored:   []kcmv1.ServiceWithValues{svcA, svcB},
			filtered: []kcmv1.ServiceWithValues{svcA},
			desired:  desiredAll,
			// b is still desired but not in filtered (locked) → kept as-is from stored
			expected: []kcmv1.ServiceWithValues{svcA, svcB},
		},
		{
			testName: "service removed from desired is dropped from stored",
			stored:   []kcmv1.ServiceWithValues{svcA, svcB, svcC},
			filtered: []kcmv1.ServiceWithValues{svcA},
			// b is no longer desired
			desired: []kcmv1.Service{{Namespace: "A", Name: "a"}, {Namespace: "C", Name: "c"}},
			// b dropped; c is desired but not in filtered → kept as-is
			expected: []kcmv1.ServiceWithValues{svcA, svcC},
		},
		{
			testName: "new service in filtered is added even if not in stored",
			stored:   []kcmv1.ServiceWithValues{svcA},
			filtered: []kcmv1.ServiceWithValues{svcA, svcD},
			desired:  []kcmv1.Service{{Namespace: "A", Name: "a"}, {Namespace: "D", Name: "d"}},
			expected: []kcmv1.ServiceWithValues{svcA, svcD},
		},
		{
			testName: "filtered version takes precedence over stored version",
			stored:   []kcmv1.ServiceWithValues{{Namespace: "A", Name: "a", Version: "1.0"}},
			filtered: []kcmv1.ServiceWithValues{{Namespace: "A", Name: "a", Version: "2.0"}},
			desired:  []kcmv1.Service{{Namespace: "A", Name: "a"}},
			expected: []kcmv1.ServiceWithValues{{Namespace: "A", Name: "a", Version: "2.0"}},
		},
	} {
		t.Run(tc.testName, func(t *testing.T) {
			t.Parallel()
			got := BuildServicesList(tc.stored, tc.filtered, tc.desired)
			assert.ElementsMatch(t, tc.expected, got)
		})
	}
}

// Test_BuildServicesList_DependencyOrder verifies that the resulting list is
// ordered by the dependency graph of desired, whichever of filtered and stored
// each service comes from.
func Test_BuildServicesList_DependencyOrder(t *testing.T) {
	t.Parallel()

	svc := func(name string) kcmv1.ServiceWithValues {
		return kcmv1.ServiceWithValues{Namespace: metav1.NamespaceDefault, Name: name, Version: "1.0"}
	}
	dependsOn := func(names ...string) []kcmv1.ServiceDependsOn {
		deps := make([]kcmv1.ServiceDependsOn, 0, len(names))
		for _, n := range names {
			deps = append(deps, kcmv1.ServiceDependsOn{Namespace: metav1.NamespaceDefault, Name: n})
		}
		return deps
	}

	// z <- y <- x, and a with no dependencies: name order would put x ahead of
	// the services it depends on.
	desired := []kcmv1.Service{
		{Namespace: metav1.NamespaceDefault, Name: "x", DependsOn: dependsOn("y")},
		{Namespace: metav1.NamespaceDefault, Name: "y", DependsOn: dependsOn("z")},
		{Namespace: metav1.NamespaceDefault, Name: "z"},
		{Namespace: metav1.NamespaceDefault, Name: "a"},
	}
	expected := []kcmv1.ServiceWithValues{svc("a"), svc("z"), svc("y"), svc("x")}

	for _, tc := range []struct {
		testName string
		stored   []kcmv1.ServiceWithValues
		filtered []kcmv1.ServiceWithValues
	}{
		{
			testName: "all eligible",
			filtered: []kcmv1.ServiceWithValues{svc("x"), svc("a"), svc("y"), svc("z")},
		},
		{
			testName: "locked services stored out of dependency order",
			stored:   []kcmv1.ServiceWithValues{svc("x"), svc("y"), svc("z"), svc("a")},
			filtered: []kcmv1.ServiceWithValues{svc("z"), svc("a")},
		},
		{
			testName: "locked dependency stored behind its locked dependent",
			stored:   []kcmv1.ServiceWithValues{svc("a"), svc("x"), svc("z"), svc("y")},
			filtered: []kcmv1.ServiceWithValues{svc("a"), svc("z")},
		},
		{
			testName: "position is independent of which services are locked",
			stored:   []kcmv1.ServiceWithValues{svc("a"), svc("z"), svc("y"), svc("x")},
			filtered: []kcmv1.ServiceWithValues{svc("z"), svc("y")},
		},
	} {
		t.Run(tc.testName, func(t *testing.T) {
			t.Parallel()
			got := BuildServicesList(tc.stored, tc.filtered, desired)
			assert.Equal(t, expected, got)
		})
	}
}

// Test_GetServiceSetWithOperation_NoSpuriousUpdates verifies that calling
// GetServiceSetWithOperation multiple times without any changes in the
// desired services produces OperationNone after the initial Create.
// This is a regression test for a bug where fillServiceWithValueVersions
// checked `svc.Values == ""` instead of the version field, causing
// version resolution to overwrite stored versions on every reconcile
// and resulting in an infinite update loop (continuously increasing
// .metadata.generation).
func Test_GetServiceSetWithOperation_NoSpuriousUpdates(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(kcmv1.AddToScheme(scheme))

	const (
		cdNamespace  = "test-ns"
		cdName       = "test-cd"
		providerName = "custom-provider"
		svcName      = "propagation-svc"
		svcNamespace = "default"
		templateName = "propagation-template"
	)

	selectorLabel := map[string]string{"test-selector": "true"}

	// ServiceTemplate with Resources (not Helm) and NO Version.
	// This is exactly the scenario that triggers the bug:
	// fillServiceWithValueVersions would fall back to Template name
	// as version, but the guard condition checked Values instead of
	// Version, causing the fallback to fire on every reconcile.
	serviceTemplate := &kcmv1.ServiceTemplate{
		Name:      templateName,
		Namespace: cdNamespace,
		Spec: kcmv1.ServiceTemplateSpec{
			// No Helm, no Version — resource-type template
			Resources: &kcmv1.SourceSpec{
				LocalSourceRef: &kcmv1.LocalSourceRef{
					Kind: "ConfigMap",
					Name: "test-configmap",
				},
				DeploymentType: "Remote",
			},
		},
		Status: kcmv1.ServiceTemplateStatus{
			TemplateStatusCommon: kcmv1.TemplateStatusCommon{
				TemplateValidationStatus: kcmv1.TemplateValidationStatus{
					Valid: true,
				},
			},
			SourceStatus: &kcmv1.SourceStatus{
				Kind:      "ConfigMap",
				Name:      "test-configmap",
				Namespace: cdNamespace,
			},
		},
	}

	cd := &kcmv1.ClusterDeployment{
		Name:      cdName,
		Namespace: cdNamespace,
		Spec: kcmv1.ClusterDeploymentSpec{
			Template:   "sample-template",
			Credential: "sample-credential",
			ServiceSpec: kcmv1.ServiceSpec{
				Provider: kcmv1.StateManagementProviderConfig{
					Name: providerName,
				},
				Services: []kcmv1.Service{
					{
						Name:      svcName,
						Namespace: svcNamespace,
						Template:  templateName,
						// No Version set — version resolution must fill it
					},
				},
			},
		},
	}

	provider := &kcmv1.StateManagementProvider{
		Name: providerName,
		Spec: kcmv1.StateManagementProviderSpec{
			Selector: &metav1.LabelSelector{
				MatchLabels: selectorLabel,
			},
			Adapter: kcmv1.ResourceReference{
				APIVersion: "v1",
				Kind:       "Deployment",
				Name:       "adapter",
				Namespace:  "adapter-ns",
			},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(serviceTemplate, cd, provider).
		WithStatusSubresource(&kcmv1.ServiceSet{}).
		WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
		WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetMultiClusterServiceIndexKey, kcmv1.ExtractServiceSetMultiClusterService).
		Build()

	opReq := OperationRequisites{
		ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
		CD:              cd,
		SystemNamespace: testSystemNamespace,
	}

	// First call: ServiceSet does not exist → must return Create.
	serviceSet, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
	require.NoError(t, err)
	require.Equal(t, kcmv1.ServiceSetOperationCreate, op, "first call should return Create")

	// Persist the ServiceSet (simulates what the controller does).
	proc := NewProcessor(cl)
	require.NoError(t, proc.CreateOrUpdateServiceSet(t.Context(), op, serviceSet))

	// Subsequent calls: ServiceSet exists and nothing changed → must return None.
	for i := range 5 {
		_, op, err = GetServiceSetWithOperation(t.Context(), cl, opReq)
		require.NoError(t, err)
		require.Equal(t, kcmv1.ServiceSetOperationNone, op,
			"iteration %d: expected OperationNone (no spurious update), got %s", i, op)
	}
}

func Test_GetServiceSetWithOperation_ProviderSwitch(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(kcmv1.AddToScheme(scheme))
	utilruntime.Must(sourcev1.AddToScheme(scheme))

	const (
		cdNamespace = "test-ns"
		cdName      = "test-cd"
		oldProvider = "old-provider"
		newProvider = "new-provider"
	)

	selectorLabel := map[string]string{"test-selector": "true"}
	// withSelector returns a ready, non-suspended provider: the usable state assumed
	// by the switch/recreation/equivalence subtests below.
	withSelector := func(name string) *kcmv1.StateManagementProvider {
		return &kcmv1.StateManagementProvider{
			Name: name,
			Spec: kcmv1.StateManagementProviderSpec{
				Selector: &metav1.LabelSelector{MatchLabels: selectorLabel},
			},
			Status: kcmv1.StateManagementProviderStatus{Ready: true},
		}
	}
	// sveltosBacked returns a ready, non-suspended provider identified as Sveltos-backed by
	// its ProvisionerCRDs - see [sveltosconfig.IsSveltosBacked] - so the config and
	// Helm-source preflight checks gated on that identity actually run for it.
	sveltosBacked := func(name string) *kcmv1.StateManagementProvider {
		p := withSelector(name)
		p.Spec.ProvisionerCRDs = []kcmv1.ProvisionerCRD{
			{
				Group:     addoncontrollerv1beta1.GroupVersion.Group,
				Version:   addoncontrollerv1beta1.GroupVersion.Version,
				Resources: []string{"clusterprofiles"},
			},
		}
		return p
	}

	newClient := func(objs ...client.Object) client.Client {
		return fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(objs...).
			WithStatusSubresource(&kcmv1.ServiceSet{}).
			WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
			WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetMultiClusterServiceIndexKey, kcmv1.ExtractServiceSetMultiClusterService).
			Build()
	}

	t.Run("switching the provider returns Delete with the built replacement, not the stored ServiceSet", func(t *testing.T) {
		t.Parallel()

		cd := &kcmv1.ClusterDeployment{
			Name:      cdName,
			Namespace: cdNamespace,
			Spec: kcmv1.ClusterDeploymentSpec{
				Template:   "sample-template",
				Credential: "sample-credential",
				ServiceSpec: kcmv1.ServiceSpec{
					Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
				},
			},
		}
		newProviderObj := withSelector(newProvider)
		existingServiceSet := &kcmv1.ServiceSet{
			Name: cdName, Namespace: cdNamespace,
			Spec: kcmv1.ServiceSetSpec{
				Cluster:  cdName,
				Provider: kcmv1.ServiceSetProviderConfig{Name: oldProvider},
			},
		}

		cl := newClient(cd, newProviderObj, existingServiceSet)
		opReq := OperationRequisites{
			ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
			CD:              cd,
			SystemNamespace: testSystemNamespace,
		}

		serviceSet, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
		require.NoError(t, err)
		require.Equal(t, kcmv1.ServiceSetOperationDelete, op)
		require.Equal(t, cdName, serviceSet.Name, "identity must still match the stored ServiceSet, so deleting by it targets the right object")
		require.Equal(t, cdNamespace, serviceSet.Namespace)
		require.Equal(t, newProvider, serviceSet.Spec.Provider.Name, "the returned ServiceSet must be the built replacement, so the caller can validate what recreation will actually deploy")
	})

	t.Run("recreation under the new provider settles back to None", func(t *testing.T) {
		t.Parallel()

		cd := &kcmv1.ClusterDeployment{
			Name:      cdName,
			Namespace: cdNamespace,
			Spec: kcmv1.ClusterDeploymentSpec{
				Template:   "sample-template",
				Credential: "sample-credential",
				ServiceSpec: kcmv1.ServiceSpec{
					Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
				},
			},
		}
		newProviderObj := withSelector(newProvider)
		existingServiceSet := &kcmv1.ServiceSet{
			Name: cdName, Namespace: cdNamespace,
			Spec: kcmv1.ServiceSetSpec{
				Cluster:  cdName,
				Provider: kcmv1.ServiceSetProviderConfig{Name: oldProvider},
			},
		}

		cl := newClient(cd, newProviderObj, existingServiceSet)
		opReq := OperationRequisites{
			ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
			CD:              cd,
			SystemNamespace: testSystemNamespace,
		}

		// Mirrors what the controllers do: delete the old ServiceSet on a Delete result.
		serviceSet, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
		require.NoError(t, err)
		require.Equal(t, kcmv1.ServiceSetOperationDelete, op)
		require.NoError(t, cl.Delete(t.Context(), serviceSet))

		// Next reconcile sees no ServiceSet and recreates it under the new provider.
		serviceSet, op, err = GetServiceSetWithOperation(t.Context(), cl, opReq)
		require.NoError(t, err)
		require.Equal(t, kcmv1.ServiceSetOperationCreate, op)
		require.NoError(t, NewProcessor(cl).CreateOrUpdateServiceSet(t.Context(), op, serviceSet))

		// Settles: no further switch is detected once recreated under the new provider.
		_, op, err = GetServiceSetWithOperation(t.Context(), cl, opReq)
		require.NoError(t, err)
		require.Equal(t, kcmv1.ServiceSetOperationNone, op)
	})

	t.Run("blank provider name on the spec is equivalent to the explicit default name on the ServiceSet", func(t *testing.T) {
		t.Parallel()

		cd := &kcmv1.ClusterDeployment{
			Name:      cdName,
			Namespace: cdNamespace,
			Spec: kcmv1.ClusterDeploymentSpec{
				Template:   "sample-template",
				Credential: "sample-credential",
				// Provider.Name left blank: resolves to kubeutil.DefaultStateManagementProvider.
			},
		}
		defaultProviderObj := withSelector(kubeutil.DefaultStateManagementProvider)
		existingServiceSet := &kcmv1.ServiceSet{
			Name: cdName, Namespace: cdNamespace,
			Spec: kcmv1.ServiceSetSpec{
				Cluster:  cdName,
				Provider: kcmv1.ServiceSetProviderConfig{Name: kubeutil.DefaultStateManagementProvider},
			},
		}

		cl := newClient(cd, defaultProviderObj, existingServiceSet)
		opReq := OperationRequisites{
			ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
			CD:              cd,
			SystemNamespace: testSystemNamespace,
		}

		_, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
		require.NoError(t, err)
		require.NotEqual(t, kcmv1.ServiceSetOperationDelete, op, "a blank provider name must not be treated as a switch away from the default provider")
	})

	t.Run("switching to a not-ready or suspended provider keeps the old ServiceSet", func(t *testing.T) {
		t.Parallel()

		cd := &kcmv1.ClusterDeployment{
			Name:      cdName,
			Namespace: cdNamespace,
			Spec: kcmv1.ClusterDeploymentSpec{
				Template:   "sample-template",
				Credential: "sample-credential",
				ServiceSpec: kcmv1.ServiceSpec{
					Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
				},
			},
		}
		existingServiceSet := &kcmv1.ServiceSet{
			Name: cdName, Namespace: cdNamespace,
			Spec: kcmv1.ServiceSetSpec{
				Cluster:  cdName,
				Provider: kcmv1.ServiceSetProviderConfig{Name: oldProvider},
			},
		}

		terminatingNow := metav1.Now()
		for _, tc := range []struct {
			name     string
			provider *kcmv1.StateManagementProvider
		}{
			{
				name: "not ready",
				provider: &kcmv1.StateManagementProvider{
					Name: newProvider,
					Spec: kcmv1.StateManagementProviderSpec{
						Selector: &metav1.LabelSelector{MatchLabels: selectorLabel},
					},
					Status: kcmv1.StateManagementProviderStatus{Ready: false},
				},
			},
			{
				name: "suspended",
				provider: &kcmv1.StateManagementProvider{
					Name: newProvider,
					Spec: kcmv1.StateManagementProviderSpec{
						Selector: &metav1.LabelSelector{MatchLabels: selectorLabel},
						Suspend:  true,
					},
					Status: kcmv1.StateManagementProviderStatus{Ready: true},
				},
			},
			{
				// The provider controller does not clear Status.Ready for a terminating
				// object, so a provider mid-deletion can still look ready here.
				name: "terminating",
				provider: &kcmv1.StateManagementProvider{
					Name:              newProvider,
					Finalizers:        []string{"kcm.k0rdent.mirantis.com/test"},
					DeletionTimestamp: &terminatingNow,
					Spec: kcmv1.StateManagementProviderSpec{
						Selector: &metav1.LabelSelector{MatchLabels: selectorLabel},
					},
					Status: kcmv1.StateManagementProviderStatus{Ready: true},
				},
			},
			{
				// A concurrent spec change (e.g. to Spec.Adapter or Spec.Provisioner) bumps
				// Generation, but Status.Ready and the conditions it was derived from still
				// describe the previous one until the provider controller's next reconcile.
				name: "ready, but its conditions describe a previous generation",
				provider: &kcmv1.StateManagementProvider{
					Name:       newProvider,
					Generation: 2,
					Spec: kcmv1.StateManagementProviderSpec{
						Selector: &metav1.LabelSelector{MatchLabels: selectorLabel},
					},
					Status: kcmv1.StateManagementProviderStatus{
						Ready: true,
						Conditions: []metav1.Condition{
							{Type: kcmv1.StateManagementProviderAdapterCondition, Status: metav1.ConditionTrue, Reason: kcmv1.StateManagementProviderAdapterReadyReason, ObservedGeneration: 1},
						},
					},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				cl := newClient(cd, tc.provider, existingServiceSet.DeepCopy())
				opReq := OperationRequisites{
					ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
					CD:              cd,
					SystemNamespace: testSystemNamespace,
				}

				serviceSet, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
				require.ErrorIs(t, err, ErrProviderSwitchPending, "must fail so the switch is retried once the provider becomes usable")
				require.Equal(t, kcmv1.ServiceSetOperationNone, op, "must not delete the old ServiceSet while the target provider is unusable")
				require.Equal(t, oldProvider, serviceSet.Spec.Provider.Name, "the old ServiceSet must be left in place")
			})
		}
	})

	t.Run("switching proceeds when the provider's conditions confirm readiness for its current generation", func(t *testing.T) {
		t.Parallel()

		cd := &kcmv1.ClusterDeployment{
			Name:      cdName,
			Namespace: cdNamespace,
			Spec: kcmv1.ClusterDeploymentSpec{
				Template:   "sample-template",
				Credential: "sample-credential",
				ServiceSpec: kcmv1.ServiceSpec{
					Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
				},
			},
		}
		newProviderObj := &kcmv1.StateManagementProvider{
			Name:       newProvider,
			Generation: 2,
			Spec: kcmv1.StateManagementProviderSpec{
				Selector: &metav1.LabelSelector{MatchLabels: selectorLabel},
			},
			Status: kcmv1.StateManagementProviderStatus{
				Ready: true,
				Conditions: []metav1.Condition{
					{Type: kcmv1.StateManagementProviderAdapterCondition, Status: metav1.ConditionTrue, Reason: kcmv1.StateManagementProviderAdapterReadyReason, ObservedGeneration: 2},
				},
			},
		}
		existingServiceSet := &kcmv1.ServiceSet{
			Name: cdName, Namespace: cdNamespace,
			Spec: kcmv1.ServiceSetSpec{
				Cluster:  cdName,
				Provider: kcmv1.ServiceSetProviderConfig{Name: oldProvider},
			},
		}

		cl := newClient(cd, newProviderObj, existingServiceSet)
		opReq := OperationRequisites{
			ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
			CD:              cd,
			SystemNamespace: testSystemNamespace,
		}

		_, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
		require.NoError(t, err)
		require.Equal(t, kcmv1.ServiceSetOperationDelete, op)
	})

	t.Run("switching providers while a disabled service is tracked is blocked", func(t *testing.T) {
		t.Parallel()

		const (
			disabledSvcName = "disabled-svc"
			disabledSvcNs   = "default"
		)

		cd := &kcmv1.ClusterDeployment{
			Name:      cdName,
			Namespace: cdNamespace,
			Spec: kcmv1.ClusterDeploymentSpec{
				Template:   "sample-template",
				Credential: "sample-credential",
				ServiceSpec: kcmv1.ServiceSpec{
					Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
					Services: []kcmv1.Service{
						{Name: disabledSvcName, Namespace: disabledSvcNs, Template: "some-template", Disable: true},
					},
				},
			},
		}
		newProviderObj := withSelector(newProvider)
		existingServiceSet := &kcmv1.ServiceSet{
			Name: cdName, Namespace: cdNamespace,
			Spec: kcmv1.ServiceSetSpec{
				Cluster:  cdName,
				Provider: kcmv1.ServiceSetProviderConfig{Name: oldProvider},
				Services: []kcmv1.ServiceWithValues{
					{Name: disabledSvcName, Namespace: disabledSvcNs, Template: "some-template", Version: "1.0.0"},
				},
			},
		}

		cl := newClient(cd, newProviderObj, existingServiceSet)
		opReq := OperationRequisites{
			ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
			CD:              cd,
			SystemNamespace: testSystemNamespace,
		}

		serviceSet, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
		require.ErrorIs(t, err, ErrProviderSwitchPending, "must fail rather than silently drop the disabled service")
		require.Equal(t, kcmv1.ServiceSetOperationNone, op, "must not delete the old ServiceSet while a disabled service is tracked")
		require.Equal(t, oldProvider, serviceSet.Spec.Provider.Name, "the old ServiceSet must be left in place")
	})

	t.Run("switching providers is blocked when a stored service transitively depends on a disabled one", func(t *testing.T) {
		t.Parallel()

		const (
			dependentSvcName = "dependent-svc"
			disabledSvcName  = "newly-disabled-svc"
			svcNs            = "default"
		)

		// dependentSvcName is already deployed and not itself disabled, but it
		// depends on disabledSvcName, which is new (never stored) and disabled.
		// The direct-disabled check alone would miss this: disabledSvcName is
		// not in stored, so it never matches a stored key.
		cd := &kcmv1.ClusterDeployment{
			Name:      cdName,
			Namespace: cdNamespace,
			Spec: kcmv1.ClusterDeploymentSpec{
				Template:   "sample-template",
				Credential: "sample-credential",
				ServiceSpec: kcmv1.ServiceSpec{
					Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
					Services: []kcmv1.Service{
						{Name: disabledSvcName, Namespace: svcNs, Template: "some-template", Disable: true},
						{
							Name: dependentSvcName, Namespace: svcNs, Template: "some-other-template",
							DependsOn: []kcmv1.ServiceDependsOn{{Name: disabledSvcName, Namespace: svcNs}},
						},
					},
				},
			},
		}
		newProviderObj := withSelector(newProvider)
		existingServiceSet := &kcmv1.ServiceSet{
			Name: cdName, Namespace: cdNamespace,
			Spec: kcmv1.ServiceSetSpec{
				Cluster:  cdName,
				Provider: kcmv1.ServiceSetProviderConfig{Name: oldProvider},
				Services: []kcmv1.ServiceWithValues{
					{Name: dependentSvcName, Namespace: svcNs, Template: "some-other-template", Version: "1.0.0"},
				},
			},
		}

		cl := newClient(cd, newProviderObj, existingServiceSet)
		opReq := OperationRequisites{
			ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
			CD:              cd,
			SystemNamespace: testSystemNamespace,
		}

		serviceSet, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
		require.ErrorIs(t, err, ErrProviderSwitchPending, "must fail rather than drop the dependent service, which the fresh replacement has no stored spec to carry over")
		require.Equal(t, kcmv1.ServiceSetOperationNone, op, "must not delete the old ServiceSet while a dependent service is blocked")
		require.Equal(t, oldProvider, serviceSet.Spec.Provider.Name, "the old ServiceSet must be left in place")
	})

	t.Run("switching to a provider with an invalid selector is blocked before anything is deleted", func(t *testing.T) {
		t.Parallel()

		cd := &kcmv1.ClusterDeployment{
			Name:      cdName,
			Namespace: cdNamespace,
			Spec: kcmv1.ClusterDeploymentSpec{
				Template:   "sample-template",
				Credential: "sample-credential",
				ServiceSpec: kcmv1.ServiceSpec{
					Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
				},
			},
		}
		// The CRD's enum validation does not reject every bad operator, so a
		// provider can reach the cluster with a selector Builder.Build cannot use.
		invalidProviderObj := &kcmv1.StateManagementProvider{
			Name: newProvider,
			Spec: kcmv1.StateManagementProviderSpec{
				Selector: &metav1.LabelSelector{
					MatchExpressions: []metav1.LabelSelectorRequirement{
						{Key: "test-selector", Operator: "NotAnOperator", Values: []string{"true"}},
					},
				},
			},
			Status: kcmv1.StateManagementProviderStatus{Ready: true},
		}
		existingServiceSet := &kcmv1.ServiceSet{
			Name: cdName, Namespace: cdNamespace,
			Spec: kcmv1.ServiceSetSpec{
				Cluster:  cdName,
				Provider: kcmv1.ServiceSetProviderConfig{Name: oldProvider},
			},
		}

		cl := newClient(cd, invalidProviderObj, existingServiceSet)
		opReq := OperationRequisites{
			ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
			CD:              cd,
			SystemNamespace: testSystemNamespace,
		}

		serviceSet, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
		require.ErrorIs(t, err, ErrProviderSwitchPending, "must fail rather than delete the old ServiceSet ahead of a recreation that cannot succeed")
		require.Equal(t, kcmv1.ServiceSetOperationNone, op)
		require.Equal(t, oldProvider, serviceSet.Spec.Provider.Name, "the old ServiceSet must be left in place")
	})

	t.Run("switching providers is blocked when the replacement cannot be resolved", func(t *testing.T) {
		t.Parallel()

		// No ServiceTemplate "missing-template" is seeded: ResolveServicesToApply must
		// fail trying to resolve its version, the same way it would on the next
		// reconcile when actually building the replacement ServiceSet.
		cd := &kcmv1.ClusterDeployment{
			Name:      cdName,
			Namespace: cdNamespace,
			Spec: kcmv1.ClusterDeploymentSpec{
				Template:   "sample-template",
				Credential: "sample-credential",
				ServiceSpec: kcmv1.ServiceSpec{
					Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
					Services: []kcmv1.Service{
						{Name: "some-svc", Namespace: "default", Template: "missing-template"},
					},
				},
			},
		}
		newProviderObj := withSelector(newProvider)
		existingServiceSet := &kcmv1.ServiceSet{
			Name: cdName, Namespace: cdNamespace,
			Spec: kcmv1.ServiceSetSpec{
				Cluster:  cdName,
				Provider: kcmv1.ServiceSetProviderConfig{Name: oldProvider},
			},
		}

		cl := newClient(cd, newProviderObj, existingServiceSet)
		opReq := OperationRequisites{
			ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
			CD:              cd,
			SystemNamespace: testSystemNamespace,
		}

		serviceSet, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
		require.ErrorIs(t, err, ErrProviderSwitchPending, "must fail rather than delete the old ServiceSet ahead of a recreation that cannot succeed")
		require.Equal(t, kcmv1.ServiceSetOperationNone, op)
		require.Equal(t, oldProvider, serviceSet.Spec.Provider.Name, "the old ServiceSet must be left in place")
	})

	t.Run("switching providers is blocked for a missing template even when the service already carries a Version", func(t *testing.T) {
		t.Parallel()

		// ResolveServiceVersions skips the ServiceTemplate lookup once Version is
		// already set, so a missing template here would otherwise go undetected by
		// the resolve-and-build preflight alone.
		cd := &kcmv1.ClusterDeployment{
			Name:      cdName,
			Namespace: cdNamespace,
			Spec: kcmv1.ClusterDeploymentSpec{
				Template:   "sample-template",
				Credential: "sample-credential",
				ServiceSpec: kcmv1.ServiceSpec{
					Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
					Services: []kcmv1.Service{
						{Name: "some-svc", Namespace: "default", Template: "missing-template", Version: "1.0.0"},
					},
				},
			},
		}
		newProviderObj := withSelector(newProvider)
		existingServiceSet := &kcmv1.ServiceSet{
			Name: cdName, Namespace: cdNamespace,
			Spec: kcmv1.ServiceSetSpec{
				Cluster:  cdName,
				Provider: kcmv1.ServiceSetProviderConfig{Name: oldProvider},
			},
		}

		cl := newClient(cd, newProviderObj, existingServiceSet)
		opReq := OperationRequisites{
			ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
			CD:              cd,
			SystemNamespace: testSystemNamespace,
		}

		serviceSet, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
		require.ErrorIs(t, err, ErrProviderSwitchPending, "must fail rather than delete the old ServiceSet ahead of a recreation that cannot succeed")
		require.Equal(t, kcmv1.ServiceSetOperationNone, op)
		require.Equal(t, oldProvider, serviceSet.Spec.Provider.Name, "the old ServiceSet must be left in place")
	})

	t.Run("an invalid Sveltos config blocks a switch to a Sveltos-backed provider, identified by ProvisionerCRDs rather than its name, but is opaque for one that is not Sveltos-backed", func(t *testing.T) {
		t.Parallel()

		// priority 0 is out of Sveltos's own range (see internal/util/sveltosconfig), but a
		// provider not backed by Sveltos has its config treated as opaque.
		invalidConfig := &apiextv1.JSON{Raw: []byte(`{"priority":0}`)}

		newCD := func(providerName string) *kcmv1.ClusterDeployment {
			return &kcmv1.ClusterDeployment{
				Name:      cdName,
				Namespace: cdNamespace,
				Spec: kcmv1.ClusterDeploymentSpec{
					Template:   "sample-template",
					Credential: "sample-credential",
					ServiceSpec: kcmv1.ServiceSpec{
						Provider: kcmv1.StateManagementProviderConfig{Name: providerName, Config: invalidConfig},
					},
				},
			}
		}
		existingServiceSet := func() *kcmv1.ServiceSet {
			return &kcmv1.ServiceSet{
				Name: cdName, Namespace: cdNamespace,
				Spec: kcmv1.ServiceSetSpec{
					Cluster:  cdName,
					Provider: kcmv1.ServiceSetProviderConfig{Name: oldProvider},
				},
			}
		}
		t.Run("Sveltos-backed provider with a non-default name is still validated", func(t *testing.T) {
			t.Parallel()

			cd := newCD(newProvider)
			cl := newClient(cd, sveltosBacked(newProvider), existingServiceSet())
			opReq := OperationRequisites{
				ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
				CD:              cd,
				SystemNamespace: testSystemNamespace,
			}

			serviceSet, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
			require.ErrorIs(t, err, ErrProviderSwitchPending, "must fail rather than delete the old ServiceSet for a config the Sveltos adapter would reject")
			require.Equal(t, kcmv1.ServiceSetOperationNone, op)
			require.Equal(t, oldProvider, serviceSet.Spec.Provider.Name, "the old ServiceSet must be left in place")
		})

		t.Run("provider with the conventional default name but no Sveltos ProvisionerCRDs is not validated", func(t *testing.T) {
			t.Parallel()

			cd := newCD(kubeutil.DefaultStateManagementProvider)
			cl := newClient(cd, withSelector(kubeutil.DefaultStateManagementProvider), existingServiceSet())
			opReq := OperationRequisites{
				ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
				CD:              cd,
				SystemNamespace: testSystemNamespace,
			}

			_, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
			require.NoError(t, err, "identity is decided by ProvisionerCRDs, not the provider's name")
			require.Equal(t, kcmv1.ServiceSetOperationDelete, op)
		})
	})

	t.Run("a Sveltos-backed provider's switch is blocked when a service's Helm chart source has disappeared", func(t *testing.T) {
		t.Parallel()

		const (
			templateName = "helm-template"
			chartName    = "helm-chart"
			repoName     = "helm-repo"
		)

		helmTemplate := func(chartRef *helmcontrollerv2.CrossNamespaceSourceReference) *kcmv1.ServiceTemplate {
			return &kcmv1.ServiceTemplate{
				Name: templateName, Namespace: cdNamespace,
				// Spec.Helm.ChartRef is what the check is gated on: it is what populates
				// Status.ChartRef in the first place, matching the adapter's own
				// getHelmCharts dispatch (ChartRef or ChartSpec -> helmChartFromSpecOrRef).
				Spec: kcmv1.ServiceTemplateSpec{
					Helm: &kcmv1.HelmSpec{ChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{Kind: "HelmChart", Name: "placeholder"}},
				},
				Status: kcmv1.ServiceTemplateStatus{
					TemplateStatusCommon: kcmv1.TemplateStatusCommon{
						TemplateValidationStatus: kcmv1.TemplateValidationStatus{Valid: true},
						ChartRef:                 chartRef,
					},
				},
			}
		}
		newCD := func() *kcmv1.ClusterDeployment {
			return &kcmv1.ClusterDeployment{
				Name: cdName, Namespace: cdNamespace,
				Spec: kcmv1.ClusterDeploymentSpec{
					Template:   "sample-template",
					Credential: "sample-credential",
					ServiceSpec: kcmv1.ServiceSpec{
						Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
						Services: []kcmv1.Service{{Name: "svc", Namespace: "default", Template: templateName}},
					},
				},
			}
		}
		newExistingServiceSet := func() *kcmv1.ServiceSet {
			return &kcmv1.ServiceSet{
				Name: cdName, Namespace: cdNamespace,
				Spec: kcmv1.ServiceSetSpec{
					Cluster:  cdName,
					Provider: kcmv1.ServiceSetProviderConfig{Name: oldProvider},
				},
			}
		}

		t.Run("Status.Valid but the HelmChart it names no longer exists", func(t *testing.T) {
			t.Parallel()

			cd := newCD()
			tmpl := helmTemplate(&helmcontrollerv2.CrossNamespaceSourceReference{Kind: "HelmChart", Namespace: cdNamespace, Name: chartName})
			cl := newClient(cd, sveltosBacked(newProvider), newExistingServiceSet(), tmpl)
			opReq := OperationRequisites{
				ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
				CD:              cd,
				SystemNamespace: testSystemNamespace,
			}

			serviceSet, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
			require.ErrorIs(t, err, ErrProviderSwitchPending, "must fail rather than delete the old ServiceSet when the replacement's HelmChart cannot be found")
			require.Equal(t, kcmv1.ServiceSetOperationNone, op)
			require.Equal(t, oldProvider, serviceSet.Spec.Provider.Name, "the old ServiceSet must be left in place")
		})

		t.Run("the HelmChart's own HelmRepository source no longer exists", func(t *testing.T) {
			t.Parallel()

			cd := newCD()
			tmpl := helmTemplate(&helmcontrollerv2.CrossNamespaceSourceReference{Kind: "HelmChart", Namespace: cdNamespace, Name: chartName})
			chart := &sourcev1.HelmChart{
				Name: chartName, Namespace: cdNamespace,
				Spec: sourcev1.HelmChartSpec{
					Chart:     "ingress-nginx",
					Version:   "1.0.0",
					SourceRef: sourcev1.LocalHelmChartSourceReference{Kind: sourcev1.HelmRepositoryKind, Name: repoName},
				},
			}
			cl := newClient(cd, sveltosBacked(newProvider), newExistingServiceSet(), tmpl, chart)
			opReq := OperationRequisites{
				ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
				CD:              cd,
				SystemNamespace: testSystemNamespace,
			}

			serviceSet, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
			require.ErrorIs(t, err, ErrProviderSwitchPending, "must fail rather than delete the old ServiceSet when the replacement's HelmRepository cannot be found")
			require.Equal(t, kcmv1.ServiceSetOperationNone, op)
			require.Equal(t, oldProvider, serviceSet.Spec.Provider.Name, "the old ServiceSet must be left in place")
		})

		t.Run("the HelmChart and its HelmRepository both still exist", func(t *testing.T) {
			t.Parallel()

			cd := newCD()
			tmpl := helmTemplate(&helmcontrollerv2.CrossNamespaceSourceReference{Kind: "HelmChart", Namespace: cdNamespace, Name: chartName})
			chart := &sourcev1.HelmChart{
				Name: chartName, Namespace: cdNamespace,
				Spec: sourcev1.HelmChartSpec{
					Chart:     "ingress-nginx",
					Version:   "1.0.0",
					SourceRef: sourcev1.LocalHelmChartSourceReference{Kind: sourcev1.HelmRepositoryKind, Name: repoName},
				},
			}
			repo := &sourcev1.HelmRepository{Name: repoName, Namespace: cdNamespace}
			cl := newClient(cd, sveltosBacked(newProvider), newExistingServiceSet(), tmpl, chart, repo)
			opReq := OperationRequisites{
				ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
				CD:              cd,
				SystemNamespace: testSystemNamespace,
			}

			_, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
			require.NoError(t, err, "with both references resolvable, the switch must proceed")
			require.Equal(t, kcmv1.ServiceSetOperationDelete, op)
		})

		t.Run("a provider that is not Sveltos-backed leaves Helm source references unchecked", func(t *testing.T) {
			t.Parallel()

			cd := newCD()
			tmpl := helmTemplate(&helmcontrollerv2.CrossNamespaceSourceReference{Kind: "HelmChart", Namespace: cdNamespace, Name: chartName})
			cl := newClient(cd, withSelector(newProvider), newExistingServiceSet(), tmpl)
			opReq := OperationRequisites{
				ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
				CD:              cd,
				SystemNamespace: testSystemNamespace,
			}

			_, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
			require.NoError(t, err, "a non-Sveltos-backed provider's services are not expected to resolve to a HelmChart at all")
			require.Equal(t, kcmv1.ServiceSetOperationDelete, op)
		})

		t.Run("a template with no Spec.Helm is not checked for a Helm source, even with a Sveltos-backed provider", func(t *testing.T) {
			t.Parallel()

			cd := newCD()
			// A Resources-based template: getHelmCharts' own dispatch skips it entirely
			// (tmpl.Spec.Helm == nil), so CheckHelmSourceReady must not run for it either -
			// it has no Status.ChartRef to check and would otherwise always reject it.
			tmpl := &kcmv1.ServiceTemplate{
				Name: templateName, Namespace: cdNamespace,
				Status: kcmv1.ServiceTemplateStatus{
					TemplateStatusCommon: kcmv1.TemplateStatusCommon{TemplateValidationStatus: kcmv1.TemplateValidationStatus{Valid: true}},
				},
			}
			cl := newClient(cd, sveltosBacked(newProvider), newExistingServiceSet(), tmpl)
			opReq := OperationRequisites{
				ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
				CD:              cd,
				SystemNamespace: testSystemNamespace,
			}

			_, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
			require.NoError(t, err, "a Resources/Kustomize template never has Status.ChartRef and must not be treated as if it should")
			require.Equal(t, kcmv1.ServiceSetOperationDelete, op)
		})

		t.Run("a ChartSource template is not checked for a Helm source either, even with a Sveltos-backed provider", func(t *testing.T) {
			t.Parallel()

			cd := newCD()
			// getHelmCharts dispatches a ChartSource template to helmChartFromFluxSource,
			// which resolves through Status.SourceStatus, not Status.ChartRef.
			tmpl := &kcmv1.ServiceTemplate{
				Name: templateName, Namespace: cdNamespace,
				Spec: kcmv1.ServiceTemplateSpec{
					Helm: &kcmv1.HelmSpec{ChartSource: &kcmv1.SourceSpec{}},
				},
				Status: kcmv1.ServiceTemplateStatus{
					TemplateStatusCommon: kcmv1.TemplateStatusCommon{TemplateValidationStatus: kcmv1.TemplateValidationStatus{Valid: true}},
				},
			}
			cl := newClient(cd, sveltosBacked(newProvider), newExistingServiceSet(), tmpl)
			opReq := OperationRequisites{
				ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
				CD:              cd,
				SystemNamespace: testSystemNamespace,
			}

			_, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
			require.NoError(t, err, "a ChartSource template resolves through Status.SourceStatus, not Status.ChartRef")
			require.Equal(t, kcmv1.ServiceSetOperationDelete, op)
		})
	})

	t.Run("a switch is blocked when a service's Resources template names a local source that has since disappeared", func(t *testing.T) {
		t.Parallel()

		// The ServiceTemplate controller's SetupWithManager Owns() only watches a
		// GitRepository/Bucket/OCIRepository it creates itself for a RemoteSourceSpec -
		// never one merely named by a LocalSourceRef, which is always a pre-existing
		// object the controller neither creates nor owns. So reconcileLocalSource only
		// reconciles on the template's own generation changing, and Status.Valid stays
		// true for any local reference kind - ConfigMap, Secret, GitRepository, Bucket
		// or OCIRepository - even after the object it names is deleted. This applies to
		// any provider, not just Sveltos - every adapter needs that object to actually
		// build the replacement's resources.
		const templateName = "resources-template"

		resourcesTemplate := func(kind, name string) *kcmv1.ServiceTemplate {
			return &kcmv1.ServiceTemplate{
				Name: templateName, Namespace: cdNamespace,
				Spec: kcmv1.ServiceTemplateSpec{
					Resources: &kcmv1.SourceSpec{LocalSourceRef: &kcmv1.LocalSourceRef{Kind: kind, Name: name}},
				},
				Status: kcmv1.ServiceTemplateStatus{
					TemplateStatusCommon: kcmv1.TemplateStatusCommon{TemplateValidationStatus: kcmv1.TemplateValidationStatus{Valid: true}},
				},
			}
		}
		newCD := func() *kcmv1.ClusterDeployment {
			return &kcmv1.ClusterDeployment{
				Name: cdName, Namespace: cdNamespace,
				Spec: kcmv1.ClusterDeploymentSpec{
					Template:   "sample-template",
					Credential: "sample-credential",
					ServiceSpec: kcmv1.ServiceSpec{
						Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
						Services: []kcmv1.Service{{Name: "svc", Namespace: "default", Template: templateName}},
					},
				},
			}
		}
		newExistingServiceSet := func() *kcmv1.ServiceSet {
			return &kcmv1.ServiceSet{
				Name: cdName, Namespace: cdNamespace,
				Spec: kcmv1.ServiceSetSpec{
					Cluster:  cdName,
					Provider: kcmv1.ServiceSetProviderConfig{Name: oldProvider},
				},
			}
		}

		t.Run("Status.Valid but the referenced ConfigMap no longer exists", func(t *testing.T) {
			t.Parallel()

			cd := newCD()
			tmpl := resourcesTemplate(kcmv1.ConfigMapKind, "missing-cm")
			cl := newClient(cd, withSelector(newProvider), newExistingServiceSet(), tmpl)
			opReq := OperationRequisites{
				ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
				CD:              cd,
				SystemNamespace: testSystemNamespace,
			}

			serviceSet, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
			require.ErrorIs(t, err, ErrProviderSwitchPending, "must fail rather than delete the old ServiceSet when the replacement's local ConfigMap cannot be found")
			require.Equal(t, kcmv1.ServiceSetOperationNone, op)
			require.Equal(t, oldProvider, serviceSet.Spec.Provider.Name, "the old ServiceSet must be left in place")
		})

		t.Run("Status.Valid but the referenced Secret no longer exists", func(t *testing.T) {
			t.Parallel()

			cd := newCD()
			tmpl := resourcesTemplate(kcmv1.SecretKind, "missing-secret")
			cl := newClient(cd, withSelector(newProvider), newExistingServiceSet(), tmpl)
			opReq := OperationRequisites{
				ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
				CD:              cd,
				SystemNamespace: testSystemNamespace,
			}

			_, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
			require.ErrorIs(t, err, ErrProviderSwitchPending, "must fail rather than delete the old ServiceSet when the replacement's local Secret cannot be found")
			require.Equal(t, kcmv1.ServiceSetOperationNone, op)
		})

		t.Run("the referenced ConfigMap still exists", func(t *testing.T) {
			t.Parallel()

			cd := newCD()
			tmpl := resourcesTemplate(kcmv1.ConfigMapKind, "present-cm")
			cm := &corev1.ConfigMap{Name: "present-cm", Namespace: cdNamespace}
			cl := newClient(cd, withSelector(newProvider), newExistingServiceSet(), tmpl, cm)
			opReq := OperationRequisites{
				ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
				CD:              cd,
				SystemNamespace: testSystemNamespace,
			}

			_, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
			require.NoError(t, err)
			require.Equal(t, kcmv1.ServiceSetOperationDelete, op)
		})

		t.Run("Status.Valid but the referenced local GitRepository no longer exists", func(t *testing.T) {
			t.Parallel()

			cd := newCD()
			tmpl := resourcesTemplate(sourcev1.GitRepositoryKind, "missing-gitrepo")
			cl := newClient(cd, withSelector(newProvider), newExistingServiceSet(), tmpl)
			opReq := OperationRequisites{
				ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
				CD:              cd,
				SystemNamespace: testSystemNamespace,
			}

			_, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
			require.ErrorIs(t, err, ErrProviderSwitchPending, "must fail rather than delete the old ServiceSet when the replacement's local GitRepository cannot be found")
			require.Equal(t, kcmv1.ServiceSetOperationNone, op)
		})

		t.Run("the referenced local GitRepository still exists", func(t *testing.T) {
			t.Parallel()

			cd := newCD()
			tmpl := resourcesTemplate(sourcev1.GitRepositoryKind, "present-gitrepo")
			repo := &sourcev1.GitRepository{Name: "present-gitrepo", Namespace: cdNamespace}
			cl := newClient(cd, withSelector(newProvider), newExistingServiceSet(), tmpl, repo)
			opReq := OperationRequisites{
				ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
				CD:              cd,
				SystemNamespace: testSystemNamespace,
			}

			_, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
			require.NoError(t, err)
			require.Equal(t, kcmv1.ServiceSetOperationDelete, op)
		})
	})

	t.Run("switching providers preserves a non-empty service list, for both a ClusterDeployment and a MultiClusterService", func(t *testing.T) {
		t.Parallel()

		const (
			svcName      = "my-svc"
			svcNamespace = "default"
			templateName = "my-template"
		)
		serviceTemplate := &kcmv1.ServiceTemplate{
			Name: templateName, Namespace: cdNamespace,
			Spec: kcmv1.ServiceTemplateSpec{
				Resources: &kcmv1.SourceSpec{
					LocalSourceRef: &kcmv1.LocalSourceRef{Kind: "ConfigMap", Name: "test-configmap"},
					DeploymentType: "Remote",
				},
			},
			Status: kcmv1.ServiceTemplateStatus{
				TemplateStatusCommon: kcmv1.TemplateStatusCommon{TemplateValidationStatus: kcmv1.TemplateValidationStatus{Valid: true}},
				SourceStatus:         &kcmv1.SourceStatus{Kind: "ConfigMap", Name: "test-configmap", Namespace: cdNamespace},
			},
		}
		desiredServices := []kcmv1.Service{
			{Name: svcName, Namespace: svcNamespace, Template: templateName, Values: "replicas: 2"},
		}
		newProviderObj := withSelector(newProvider)

		t.Run("ClusterDeployment", func(t *testing.T) {
			t.Parallel()

			cd := &kcmv1.ClusterDeployment{
				Name:      cdName,
				Namespace: cdNamespace,
				Spec: kcmv1.ClusterDeploymentSpec{
					Template:   "sample-template",
					Credential: "sample-credential",
					ServiceSpec: kcmv1.ServiceSpec{
						Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
						Services: desiredServices,
					},
				},
			}
			existingServiceSet := &kcmv1.ServiceSet{
				Name: cdName, Namespace: cdNamespace,
				Spec: kcmv1.ServiceSetSpec{
					Cluster:  cdName,
					Provider: kcmv1.ServiceSetProviderConfig{Name: oldProvider},
					Services: []kcmv1.ServiceWithValues{
						{Name: svcName, Namespace: svcNamespace, Template: templateName, Values: "replicas: 2", Version: templateName},
					},
				},
			}

			cm := &corev1.ConfigMap{Name: "test-configmap", Namespace: cdNamespace}
			cl := newClient(cd, serviceTemplate.DeepCopy(), newProviderObj.DeepCopy(), existingServiceSet, cm)
			opReq := OperationRequisites{
				ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
				CD:              cd,
				SystemNamespace: testSystemNamespace,
			}

			candidate, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
			require.NoError(t, err)
			require.Equal(t, kcmv1.ServiceSetOperationDelete, op)
			require.Equal(t, newProvider, candidate.Spec.Provider.Name)
			require.Len(t, candidate.Spec.Services, 1)
			require.Equal(t, svcName, candidate.Spec.Services[0].Name)
			require.Equal(t, "replicas: 2", candidate.Spec.Services[0].Values)
			require.Equal(t, selectorLabel, candidate.Labels, "the replacement must carry the new provider's selector labels")
		})

		t.Run("MultiClusterService, self-managed", func(t *testing.T) {
			t.Parallel()

			mcs := &kcmv1.MultiClusterService{
				Name: "my-mcs",
				Spec: kcmv1.MultiClusterServiceSpec{
					ServiceSpec: kcmv1.ServiceSpec{
						Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
						Services: desiredServices,
					},
				},
			}
			existingServiceSet := &kcmv1.ServiceSet{
				Name: "mcs-serviceset", Namespace: testSystemNamespace,
				Spec: kcmv1.ServiceSetSpec{
					MultiClusterService: mcs.Name,
					Provider:            kcmv1.ServiceSetProviderConfig{Name: oldProvider, SelfManagement: true},
					Services: []kcmv1.ServiceWithValues{
						{Name: svcName, Namespace: svcNamespace, Template: templateName, Values: "replicas: 2", Version: templateName},
					},
				},
			}

			mcsTemplate := serviceTemplate.DeepCopy()
			mcsTemplate.Namespace = testSystemNamespace
			mcsTemplate.Status.SourceStatus.Namespace = testSystemNamespace

			cm := &corev1.ConfigMap{Name: "test-configmap", Namespace: testSystemNamespace}
			cl := newClient(mcs, mcsTemplate, newProviderObj.DeepCopy(), existingServiceSet, cm)
			opReq := OperationRequisites{
				ObjectKey:       client.ObjectKey{Namespace: testSystemNamespace, Name: "mcs-serviceset"},
				MCS:             mcs,
				SystemNamespace: testSystemNamespace,
			}

			candidate, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
			require.NoError(t, err)
			require.Equal(t, kcmv1.ServiceSetOperationDelete, op)
			require.Equal(t, newProvider, candidate.Spec.Provider.Name)
			require.True(t, candidate.Spec.Provider.SelfManagement)
			require.Len(t, candidate.Spec.Services, 1)
			require.Equal(t, svcName, candidate.Spec.Services[0].Name)
			require.Equal(t, "replicas: 2", candidate.Spec.Services[0].Values)
		})
	})

	t.Run("switching providers is blocked when extractRequiredLabels picks a label the selector actually excludes", func(t *testing.T) {
		t.Parallel()

		cd := &kcmv1.ClusterDeployment{
			Name:      cdName,
			Namespace: cdNamespace,
			Spec: kcmv1.ClusterDeploymentSpec{
				Template:   "sample-template",
				Credential: "sample-credential",
				ServiceSpec: kcmv1.ServiceSpec{
					Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
				},
			},
		}
		// "tier In [blue, green]" is satisfiable together with "tier NotIn [blue]" (tier
		// == green), but extractRequiredLabels picks the first listed In value ("blue")
		// and ignores the NotIn exclusion, so the chosen label violates the selector.
		contradictoryProviderObj := &kcmv1.StateManagementProvider{
			Name: newProvider,
			Spec: kcmv1.StateManagementProviderSpec{
				Selector: &metav1.LabelSelector{
					MatchExpressions: []metav1.LabelSelectorRequirement{
						{Key: "tier", Operator: metav1.LabelSelectorOpIn, Values: []string{"blue", "green"}},
						{Key: "tier", Operator: metav1.LabelSelectorOpNotIn, Values: []string{"blue"}},
					},
				},
			},
			Status: kcmv1.StateManagementProviderStatus{Ready: true},
		}
		existingServiceSet := &kcmv1.ServiceSet{
			Name: cdName, Namespace: cdNamespace,
			Spec: kcmv1.ServiceSetSpec{
				Cluster:  cdName,
				Provider: kcmv1.ServiceSetProviderConfig{Name: oldProvider},
			},
		}

		cl := newClient(cd, contradictoryProviderObj, existingServiceSet)
		opReq := OperationRequisites{
			ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
			CD:              cd,
			SystemNamespace: testSystemNamespace,
		}

		serviceSet, op, err := GetServiceSetWithOperation(t.Context(), cl, opReq)
		require.ErrorIs(t, err, ErrProviderSwitchPending, "must fail rather than delete the old ServiceSet for a replacement the adapter's watch would never pick up")
		require.Equal(t, kcmv1.ServiceSetOperationNone, op)
		require.Equal(t, oldProvider, serviceSet.Spec.Provider.Name, "the old ServiceSet must be left in place")
	})
}

func Test_FilterServiceDependencies_Order(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(kcmv1.AddToScheme(scheme))

	cd := &kcmv1.ClusterDeployment{
		Name: "test-cd", Namespace: "test-ns",
	}

	// Services in deliberately non-alphabetical order: they come out as listed.
	services := []kcmv1.Service{
		{Namespace: "ns-z", Name: "svc-z"},
		{Namespace: "ns-a", Name: "svc-b"},
		{Namespace: "ns-a", Name: "svc-a"},
		{Namespace: "ns-m", Name: "svc-m"},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
		WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetMultiClusterServiceIndexKey, kcmv1.ExtractServiceSetMultiClusterService).
		Build()

	// Call multiple times to confirm the result is stable (not random).
	var prev []kcmv1.Service
	for range 5 {
		got, err := FilterServiceDependencies(t.Context(), cl, "system-ns", nil, cd, services)
		require.NoError(t, err)
		require.Equal(t, services, got)
		if prev != nil {
			require.Equal(t, prev, got, "output order must be stable across calls")
		}
		prev = got
	}
}

// Test_FilterServiceDependencies_VersionGate covers the version-aware dependency
// gate: a dependency satisfies its dependents only when (state == Deployed) AND
// (Status.Version == Spec.Version) AND (Spec.Version == user's desired version).
// Each case isolates one of those conditions.
//
// expected is the set of eligible services. Their order in the ServiceSet is
// decided by BuildServicesList; see Test_GetServiceSetWithOperation_DependencyOrder.
func Test_FilterServiceDependencies_VersionGate(t *testing.T) {
	t.Parallel()

	cd := &kcmv1.ClusterDeployment{
		Name: "test-cd", Namespace: "test-cd-ns",
	}

	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(kcmv1.AddToScheme(scheme))

	makeServiceSet := func(spec []kcmv1.ServiceWithValues, status []kcmv1.ServiceState) *kcmv1.ServiceSet {
		return &kcmv1.ServiceSet{
			Namespace: cd.Namespace, Name: cd.Name,
			Spec:   kcmv1.ServiceSetSpec{Cluster: cd.Name, Services: spec},
			Status: kcmv1.ServiceSetStatus{Services: status},
		}
	}

	a := func(version string) kcmv1.Service {
		return kcmv1.Service{Namespace: "ns", Name: "a", Template: "tpl-a", Version: version}
	}
	b := func(version string) kcmv1.Service {
		return kcmv1.Service{
			Namespace: "ns", Name: "b", Template: "tpl-b", Version: version,
			DependsOn: []kcmv1.ServiceDependsOn{{Namespace: "ns", Name: "a"}},
		}
	}
	// c depends on b, which depends on a: the third link is what tells a gate
	// that propagates the lock from one that only looks at the dependency itself.
	c := func(version string) kcmv1.Service {
		return kcmv1.Service{
			Namespace: "ns", Name: "c", Template: "tpl-c", Version: version,
			DependsOn: []kcmv1.ServiceDependsOn{{Namespace: "ns", Name: "b"}},
		}
	}
	// Alphabetically a-leaf precedes z-root, by dependency it is the other way
	// round - the pair that tells an ordered result from a merely correct set.
	root := func(version, values string) kcmv1.Service {
		return kcmv1.Service{Namespace: "ns", Name: "z-root", Template: "tpl-z-root", Version: version, Values: values}
	}
	leaf := func(version string) kcmv1.Service {
		return kcmv1.Service{
			Namespace: "ns", Name: "a-leaf", Template: "tpl-a-leaf", Version: version,
			DependsOn: []kcmv1.ServiceDependsOn{{Namespace: "ns", Name: "z-root"}},
		}
	}
	specOf := func(name, version string) kcmv1.ServiceWithValues {
		return kcmv1.ServiceWithValues{Namespace: "ns", Name: name, Template: "tpl-" + name, Version: version}
	}
	statusOf := func(name, state, version string) kcmv1.ServiceState {
		return kcmv1.ServiceState{Namespace: "ns", Name: name, State: state, Version: version}
	}

	for _, tc := range []struct {
		name            string
		desiredServices []kcmv1.Service
		objects         []client.Object
		expected        []string
	}{
		{
			name:            "fully synced dep unlocks dependent",
			desiredServices: []kcmv1.Service{a("v1"), b("v1")},
			objects: []client.Object{makeServiceSet(
				[]kcmv1.ServiceWithValues{specOf("a", "v1")},
				[]kcmv1.ServiceState{statusOf("a", kcmv1.ServiceStateDeployed, "v1")},
			)},
			expected: []string{"a", "b"},
		},
		{
			name:            "in-flight dep (status != spec) locks dependent",
			desiredServices: []kcmv1.Service{a("v2"), b("v1")},
			objects: []client.Object{makeServiceSet(
				[]kcmv1.ServiceWithValues{specOf("a", "v2")},
				[]kcmv1.ServiceState{statusOf("a", kcmv1.ServiceStateProvisioning, "v1")},
			)},
			expected: []string{"a"},
		},
		{
			name:            "spec lags desired locks dependent (KOF upgrade bug)",
			desiredServices: []kcmv1.Service{a("v2"), b("v2")},
			objects: []client.Object{makeServiceSet(
				[]kcmv1.ServiceWithValues{specOf("a", "v1"), specOf("b", "v1")},
				[]kcmv1.ServiceState{
					statusOf("a", kcmv1.ServiceStateDeployed, "v1"),
					statusOf("b", kcmv1.ServiceStateDeployed, "v1"),
				},
			)},
			expected: []string{"a"},
		},
		{
			name:            "dep at user-desired version unlocks dependent on upgrade",
			desiredServices: []kcmv1.Service{a("v2"), b("v2")},
			objects: []client.Object{makeServiceSet(
				[]kcmv1.ServiceWithValues{specOf("a", "v2"), specOf("b", "v1")},
				[]kcmv1.ServiceState{
					statusOf("a", kcmv1.ServiceStateDeployed, "v2"),
					statusOf("b", kcmv1.ServiceStateDeployed, "v1"),
				},
			)},
			expected: []string{"a", "b"},
		},
		{
			name:            "failed dep locks dependent (regression with versions present)",
			desiredServices: []kcmv1.Service{a("v1"), b("v1")},
			objects: []client.Object{makeServiceSet(
				[]kcmv1.ServiceWithValues{specOf("a", "v1")},
				[]kcmv1.ServiceState{statusOf("a", kcmv1.ServiceStateFailed, "v1")},
			)},
			expected: []string{"a"},
		},
		{
			name:            "first install — no ServiceSet exists, only no-dep services pass",
			desiredServices: []kcmv1.Service{a("v1"), b("v1")},
			objects:         nil,
			expected:        []string{"a"},
		},
		{
			// An intermediate whose version does not change in this release
			// satisfies every condition of the gate on its own account, so it
			// would unlock c while a, which c transitively depends on, has not
			// been upgraded yet. Transitively locked is what it has to be.
			name:            "an unchanged intermediate does not unlock what is behind it",
			desiredServices: []kcmv1.Service{a("v2"), b("u1"), c("v2")},
			objects: []client.Object{makeServiceSet(
				[]kcmv1.ServiceWithValues{specOf("a", "v1"), specOf("b", "u1"), specOf("c", "v1")},
				[]kcmv1.ServiceState{
					statusOf("a", kcmv1.ServiceStateDeployed, "v1"),
					statusOf("b", kcmv1.ServiceStateDeployed, "u1"),
					statusOf("c", kcmv1.ServiceStateDeployed, "v1"),
				},
			)},
			expected: []string{"a"},
		},
		{
			// The same chain once a has landed: b was never going to move, so c
			// is free as soon as its whole ancestry is at the desired version.
			name:            "and unlocks it once the root of the chain has landed",
			desiredServices: []kcmv1.Service{a("v2"), b("u1"), c("v2")},
			objects: []client.Object{makeServiceSet(
				[]kcmv1.ServiceWithValues{specOf("a", "v2"), specOf("b", "u1"), specOf("c", "v1")},
				[]kcmv1.ServiceState{
					statusOf("a", kcmv1.ServiceStateDeployed, "v2"),
					statusOf("b", kcmv1.ServiceStateDeployed, "u1"),
					statusOf("c", kcmv1.ServiceStateDeployed, "v1"),
				},
			)},
			expected: []string{"a", "b", "c"},
		},
		{
			name:            "a dependent that sorts ahead of its dependency is eligible with it",
			desiredServices: []kcmv1.Service{leaf("v1"), root("v1", "")},
			objects: []client.Object{makeServiceSet(
				[]kcmv1.ServiceWithValues{specOf("z-root", "v1"), specOf("a-leaf", "v1")},
				[]kcmv1.ServiceState{
					statusOf("z-root", kcmv1.ServiceStateDeployed, "v1"),
					statusOf("a-leaf", kcmv1.ServiceStateDeployed, "v1"),
				},
			)},
			expected: []string{"z-root", "a-leaf"},
		},
		{
			// The gate compares versions, but a service carries its values, its
			// helm options and its action into the ServiceSet too, and none of
			// those are gated. A dependency whose values change while its version
			// stays put is fully synced as far as the gate can see, so it unlocks
			// its dependents in the very reconcile that carries its own new
			// values: both are eligible together, and only their order in the
			// spec keeps the dependent behind.
			name:            "a dependency carrying new values is eligible with the dependent",
			desiredServices: []kcmv1.Service{leaf("v2"), root("v1", "replicas: 3")},
			objects: []client.Object{makeServiceSet(
				[]kcmv1.ServiceWithValues{specOf("z-root", "v1"), specOf("a-leaf", "v1")},
				[]kcmv1.ServiceState{
					statusOf("z-root", kcmv1.ServiceStateDeployed, "v1"),
					statusOf("a-leaf", kcmv1.ServiceStateDeployed, "v1"),
				},
			)},
			expected: []string{"z-root", "a-leaf"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cl := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(tc.objects...).
				WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
				WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetMultiClusterServiceIndexKey, kcmv1.ExtractServiceSetMultiClusterService).
				Build()

			filtered, err := FilterServiceDependencies(t.Context(), cl, testSystemNamespace, nil, cd, tc.desiredServices)
			require.NoError(t, err)

			names := make([]string, len(filtered))
			for i, svc := range filtered {
				names[i] = svc.Name
			}
			require.ElementsMatch(t, tc.expected, names)
		})
	}
}

// Test_FilterServiceDependencies_UpgradeOrdering walks the KOF-shaped dependency
// chain (cm → ops → storage → collectors) through a full v1→v2 bump and verifies
// that exactly one new service unlocks per "upstream finished" step. This is a
// direct regression test for the issue where an upgrade let all four services
// land in the ServiceSet spec simultaneously.
func Test_FilterServiceDependencies_UpgradeOrdering(t *testing.T) {
	t.Parallel()

	cd := &kcmv1.ClusterDeployment{
		Name: "test-cd", Namespace: "test-cd-ns",
	}

	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(kcmv1.AddToScheme(scheme))

	desired := []kcmv1.Service{
		{Namespace: "kof", Name: "cm", Template: "cm", Version: "v2"},
		{
			Namespace: "kof", Name: "ops", Template: "ops", Version: "v2",
			DependsOn: []kcmv1.ServiceDependsOn{{Namespace: "kof", Name: "cm"}},
		},
		{
			Namespace: "kof", Name: "storage", Template: "storage", Version: "v2",
			DependsOn: []kcmv1.ServiceDependsOn{{Namespace: "kof", Name: "ops"}},
		},
		{
			Namespace: "kof", Name: "collectors", Template: "collectors", Version: "v2",
			DependsOn: []kcmv1.ServiceDependsOn{{Namespace: "kof", Name: "storage"}},
		},
	}
	services := []string{"cm", "ops", "storage", "collectors"}

	allDeployed := func() map[string]string {
		m := make(map[string]string, len(services))
		for _, s := range services {
			m[s] = kcmv1.ServiceStateDeployed
		}
		return m
	}
	versionsAt := func(advanced map[string]struct{}, advancedVersion, fallback string) map[string]string {
		m := make(map[string]string, len(services))
		for _, s := range services {
			if _, ok := advanced[s]; ok {
				m[s] = advancedVersion
			} else {
				m[s] = fallback
			}
		}
		return m
	}
	advancedSet := func(names ...string) map[string]struct{} {
		m := make(map[string]struct{}, len(names))
		for _, n := range names {
			m[n] = struct{}{}
		}
		return m
	}

	for _, tc := range []struct {
		name           string
		specVersions   map[string]string
		statusVersions map[string]string
		statusStates   map[string]string
		expected       []string
	}{
		{
			name:           "all v1, user just bumped to v2 — only chain head eligible",
			specVersions:   versionsAt(advancedSet(), "v2", "v1"),
			statusVersions: versionsAt(advancedSet(), "v2", "v1"),
			statusStates:   allDeployed(),
			expected:       []string{"cm"},
		},
		{
			name:           "cm spec advanced, status lagging — dependents still locked",
			specVersions:   versionsAt(advancedSet("cm"), "v2", "v1"),
			statusVersions: versionsAt(advancedSet(), "v2", "v1"),
			statusStates: func() map[string]string {
				m := allDeployed()
				m["cm"] = kcmv1.ServiceStateProvisioning
				return m
			}(),
			expected: []string{"cm"},
		},
		{
			name:           "cm finished v2 — ops unlocked, storage and collectors still locked",
			specVersions:   versionsAt(advancedSet("cm"), "v2", "v1"),
			statusVersions: versionsAt(advancedSet("cm"), "v2", "v1"),
			statusStates:   allDeployed(),
			expected:       []string{"cm", "ops"},
		},
		{
			name:           "ops finished v2 — storage unlocked, collectors still locked",
			specVersions:   versionsAt(advancedSet("cm", "ops"), "v2", "v1"),
			statusVersions: versionsAt(advancedSet("cm", "ops"), "v2", "v1"),
			statusStates:   allDeployed(),
			expected:       []string{"cm", "ops", "storage"},
		},
		{
			name:           "storage finished v2 — collectors unlocked, all eligible",
			specVersions:   versionsAt(advancedSet("cm", "ops", "storage"), "v2", "v1"),
			statusVersions: versionsAt(advancedSet("cm", "ops", "storage"), "v2", "v1"),
			statusStates:   allDeployed(),
			expected:       []string{"cm", "ops", "storage", "collectors"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sset := &kcmv1.ServiceSet{
				Namespace: cd.Namespace, Name: cd.Name,
				Spec: kcmv1.ServiceSetSpec{Cluster: cd.Name},
			}
			for _, name := range services {
				specVer := tc.specVersions[name]
				statusVer := tc.statusVersions[name]
				sset.Spec.Services = append(sset.Spec.Services, kcmv1.ServiceWithValues{
					Namespace: "kof", Name: name, Template: name, Version: specVer,
				})
				sset.Status.Services = append(sset.Status.Services, kcmv1.ServiceState{
					Namespace: "kof", Name: name, State: tc.statusStates[name], Version: statusVer,
				})
			}

			cl := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(sset).
				WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
				WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetMultiClusterServiceIndexKey, kcmv1.ExtractServiceSetMultiClusterService).
				Build()

			filtered, err := FilterServiceDependencies(t.Context(), cl, testSystemNamespace, nil, cd, desired)
			require.NoError(t, err)

			names := make([]string, len(filtered))
			for i, svc := range filtered {
				names[i] = svc.Name
			}
			require.ElementsMatch(t, tc.expected, names)
		})
	}
}

func Test_fetchServiceSet(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(kcmv1.AddToScheme(scheme))

	const (
		sysNS   = "kcm-system"
		cdName  = "my-cd"
		cdNS    = "my-cd-ns"
		mcsName = "my-mcs"
	)

	newClient := func(objects ...client.Object) client.Client {
		return fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(objects...).
			WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
			WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetMultiClusterServiceIndexKey, kcmv1.ExtractServiceSetMultiClusterService).
			Build()
	}

	cd := &kcmv1.ClusterDeployment{
		Name: cdName, Namespace: cdNS,
	}
	mcs := &kcmv1.MultiClusterService{
		Name: mcsName,
	}

	tests := []struct {
		name    string
		mcs     *kcmv1.MultiClusterService
		cd      *kcmv1.ClusterDeployment
		objects []client.Object
		// wantEmpty means we expect the zero-value ServiceSet — no ServiceSet found.
		wantEmpty   bool
		wantErr     bool
		wantCluster string
		wantMCS     string
	}{
		// Case 2: cd set, mcs nil — returns the cd-specific ServiceSet (no .spec.multiClusterService).
		{
			name:      "case2: no ServiceSets → nil",
			cd:        cd,
			wantEmpty: true,
		},
		{
			name: "case2: one cd-only ServiceSet → returned",
			cd:   cd,
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cdNS, Name: "ss-cd",
					Spec: kcmv1.ServiceSetSpec{Cluster: cdName},
				},
			},
			wantCluster: cdName,
		},
		{
			name: "case2: cd-only ServiceSet plus mcs ServiceSet for same cluster → cd-only ServiceSet returned",
			cd:   cd,
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cdNS, Name: "ss-cd",
					Spec: kcmv1.ServiceSetSpec{Cluster: cdName},
				},
				// The mcs ServiceSet is returned by the cluster-index query but must be filtered out
				// because .spec.multiClusterService is set (case 2 comment in fetchServiceSet).
				&kcmv1.ServiceSet{
					Namespace: cdNS, Name: "ss-mcs",
					Spec: kcmv1.ServiceSetSpec{Cluster: cdName, MultiClusterService: "other-mcs"},
				},
			},
			wantCluster: cdName,
		},
		{
			name: "case2: two cd-only ServiceSets → error",
			cd:   cd,
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cdNS, Name: "ss-1",
					Spec: kcmv1.ServiceSetSpec{Cluster: cdName},
				},
				&kcmv1.ServiceSet{
					Namespace: cdNS, Name: "ss-2",
					Spec: kcmv1.ServiceSetSpec{Cluster: cdName},
				},
			},
			wantErr: true,
		},

		// Case 3: mcs set, cd nil — returns the unique self-management ServiceSet for the mcs.
		{
			name:      "case3: no ServiceSets → nil",
			mcs:       mcs,
			wantEmpty: true,
		},
		{
			name: "case3: one mcs ServiceSet → returned",
			mcs:  mcs,
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: sysNS, Name: "ss-mcs",
					Spec: kcmv1.ServiceSetSpec{MultiClusterService: mcsName},
				},
			},
			wantMCS: mcsName,
		},
		{
			// Real-world self-management scenario: a per-cluster ServiceSet for the same MCS
			// exists in the system namespace (a CD also lives in sysNS). The self-management
			// ServiceSet (empty .spec.cluster) must be returned, not the per-cluster one.
			name: "case3: self-management ServiceSet plus per-cluster ServiceSet in sysNS → self-management returned",
			mcs:  mcs,
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: sysNS, Name: "ss-self-mgmt",
					Spec: kcmv1.ServiceSetSpec{MultiClusterService: mcsName},
				},
				// Per-cluster ServiceSet for a CD that happens to live in the system namespace.
				&kcmv1.ServiceSet{
					Namespace: sysNS, Name: "ss-per-cluster",
					Spec: kcmv1.ServiceSetSpec{Cluster: "some-cd-in-sysns", MultiClusterService: mcsName},
				},
			},
			wantMCS: mcsName,
		},
		{
			name: "case3: two mcs ServiceSets → error",
			mcs:  mcs,
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: sysNS, Name: "ss-mcs-1",
					Spec: kcmv1.ServiceSetSpec{MultiClusterService: mcsName},
				},
				&kcmv1.ServiceSet{
					Namespace: sysNS, Name: "ss-mcs-2",
					Spec: kcmv1.ServiceSetSpec{MultiClusterService: mcsName},
				},
			},
			wantErr: true,
		},

		// Case 4: both cd and mcs set — returns the unique ServiceSet created by the
		// MultiClusterController for the mcs matching the cd.
		{
			name:      "case4: no ServiceSets → nil",
			cd:        cd,
			mcs:       mcs,
			wantEmpty: true,
		},
		{
			name: "case4: one ServiceSet with both cd and mcs → returned",
			cd:   cd,
			mcs:  mcs,
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cdNS, Name: "ss-cd-mcs",
					Spec: kcmv1.ServiceSetSpec{Cluster: cdName, MultiClusterService: mcsName},
				},
			},
			wantCluster: cdName,
			wantMCS:     mcsName,
		},
		{
			name: "case4: two ServiceSets with same cd and mcs → error",
			cd:   cd,
			mcs:  mcs,
			objects: []client.Object{
				&kcmv1.ServiceSet{
					Namespace: cdNS, Name: "ss-cd-mcs-1",
					Spec: kcmv1.ServiceSetSpec{Cluster: cdName, MultiClusterService: mcsName},
				},
				&kcmv1.ServiceSet{
					Namespace: cdNS, Name: "ss-cd-mcs-2",
					Spec: kcmv1.ServiceSetSpec{Cluster: cdName, MultiClusterService: mcsName},
				},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cl := newClient(tt.objects...)
			got, err := fetchServiceSet(t.Context(), cl, sysNS, tt.mcs, tt.cd)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			if tt.wantEmpty {
				require.Empty(t, got.Name, "expected zero-value ServiceSet (not found)")
				return
			}
			require.NotEmpty(t, got.Name, "expected a ServiceSet to be returned")
			require.Equal(t, tt.wantCluster, got.Spec.Cluster, "unexpected .spec.cluster")
			require.Equal(t, tt.wantMCS, got.Spec.MultiClusterService, "unexpected .spec.multiClusterService")
		})
	}
}

// Test_sortByDependency covers the ordering directly: FilterServiceDependencies
// only exercises it through whatever graphs its own fixtures happen to build.
func Test_sortByDependency(t *testing.T) {
	t.Parallel()

	svc := func(name string, dependsOn ...string) kcmv1.Service {
		s := kcmv1.Service{Name: name, Namespace: "ns"}
		for _, d := range dependsOn {
			s.DependsOn = append(s.DependsOn, kcmv1.ServiceDependsOn{Name: d, Namespace: "ns"})
		}
		return s
	}
	names := func(services []kcmv1.Service) []string {
		out := make([]string, 0, len(services))
		for _, s := range services {
			out = append(out, s.Name)
		}
		return out
	}

	for _, tc := range []struct {
		name     string
		services []kcmv1.Service
		want     []string
	}{
		{
			name:     "a chain is walked root first, against name order",
			services: []kcmv1.Service{svc("a-leaf", "m-mid"), svc("m-mid", "z-root"), svc("z-root")},
			want:     []string{"z-root", "m-mid", "a-leaf"},
		},
		{
			name:     "a diamond places the root before both sides and the join last",
			services: []kcmv1.Service{svc("join", "left", "right"), svc("left", "root"), svc("right", "root"), svc("root")},
			want:     []string{"root", "left", "right", "join"},
		},
		{
			name:     "services with no dependency between them keep the order they arrived in",
			services: []kcmv1.Service{svc("c"), svc("a"), svc("b")},
			want:     []string{"c", "a", "b"},
		},
		{
			name:     "an edge pointing outside the batch is not a constraint",
			services: []kcmv1.Service{svc("only", "absent")},
			want:     []string{"only"},
		},
		{
			name:     "a cycle comes out in some order rather than hanging",
			services: []kcmv1.Service{svc("x", "y"), svc("y", "x")},
			want:     []string{"y", "x"},
		},
		{
			name:     "a single service is returned as is",
			services: []kcmv1.Service{svc("only")},
			want:     []string{"only"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, names(sortByDependency(tc.services)))
		})
	}
}

// Test_GetServiceSetWithOperation_DependencyOrder asserts on the order of the
// services in the resulting ServiceSet spec, which is the order the provider
// applies them in: a dependency must come ahead of its dependents whether they
// are eligible this reconcile, in flight, or locked at their stored version.
func Test_GetServiceSetWithOperation_DependencyOrder(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(kcmv1.AddToScheme(scheme))

	const (
		cdNamespace  = "test-ns"
		cdName       = "test-cd"
		providerName = "custom-provider"
		svcNamespace = "ns"
	)

	service := func(name, template, version, values string, dependsOn ...string) kcmv1.Service {
		svc := kcmv1.Service{Name: name, Namespace: svcNamespace, Template: template, Version: version, Values: values}
		for _, d := range dependsOn {
			svc.DependsOn = append(svc.DependsOn, kcmv1.ServiceDependsOn{Name: d, Namespace: svcNamespace})
		}
		return svc
	}
	specOf := func(name, template, version string) kcmv1.ServiceWithValues {
		return kcmv1.ServiceWithValues{Name: name, Namespace: svcNamespace, Template: template, Version: version}
	}
	statusOf := func(name, state, version string) kcmv1.ServiceState {
		return kcmv1.ServiceState{Name: name, Namespace: svcNamespace, State: state, Version: version}
	}

	for _, tc := range []struct {
		name     string
		desired  []kcmv1.Service
		spec     []kcmv1.ServiceWithValues
		status   []kcmv1.ServiceState
		expected []string
	}{
		{
			// a-leaf depends on z-root. z-root's values changed while its version
			// stayed put, so it does not lock a-leaf, and a-leaf is still in flight
			// from an earlier upgrade. Both the owner's listing and name order put
			// a-leaf first.
			name: "an in-flight dependent stays behind a dependency carrying new values",
			desired: []kcmv1.Service{
				service("a-leaf", "leaf-2", "2.0.0", "", "z-root"),
				service("z-root", "root-1", "1.0.0", "replicas: 3\n"),
			},
			spec: []kcmv1.ServiceWithValues{
				specOf("z-root", "root-1", "1.0.0"),
				specOf("a-leaf", "leaf-2", "2.0.0"),
			},
			status: []kcmv1.ServiceState{
				statusOf("z-root", kcmv1.ServiceStateDeployed, "1.0.0"),
				statusOf("a-leaf", kcmv1.ServiceStateProvisioning, "1.0.0"),
			},
			expected: []string{"z-root", "a-leaf"},
		},
		{
			// x depends on y, y on z, and z is mid-upgrade: x and y are locked and
			// carried over from a spec that listed them dependent first.
			name: "locked services are ordered by dependency, not by the stored spec",
			desired: []kcmv1.Service{
				service("x", "x-1", "1.0.0", "", "y"),
				service("y", "y-1", "1.0.0", "", "z"),
				service("z", "z-2", "2.0.0", ""),
			},
			spec: []kcmv1.ServiceWithValues{
				specOf("x", "x-1", "1.0.0"),
				specOf("y", "y-1", "1.0.0"),
				specOf("z", "z-2", "2.0.0"),
			},
			status: []kcmv1.ServiceState{
				statusOf("x", kcmv1.ServiceStateDeployed, "1.0.0"),
				statusOf("y", kcmv1.ServiceStateDeployed, "1.0.0"),
				statusOf("z", kcmv1.ServiceStateProvisioning, "1.0.0"),
			},
			expected: []string{"z", "y", "x"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cd := &kcmv1.ClusterDeployment{
				Name:      cdName,
				Namespace: cdNamespace,
				Spec: kcmv1.ClusterDeploymentSpec{
					ServiceSpec: kcmv1.ServiceSpec{
						Provider: kcmv1.StateManagementProviderConfig{Name: providerName},
						Services: tc.desired,
					},
				},
			}
			provider := &kcmv1.StateManagementProvider{
				Name: providerName,
				Spec: kcmv1.StateManagementProviderSpec{
					Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"test-selector": "true"}},
				},
			}
			serviceSet := &kcmv1.ServiceSet{
				Name:      cdName,
				Namespace: cdNamespace,
				Spec: kcmv1.ServiceSetSpec{
					Cluster:  cdName,
					Provider: kcmv1.ServiceSetProviderConfig{Name: providerName},
					Services: tc.spec,
				},
				Status: kcmv1.ServiceSetStatus{Services: tc.status},
			}

			objects := []client.Object{cd, provider, serviceSet}
			for _, svc := range tc.desired {
				objects = append(objects, &kcmv1.ServiceTemplate{
					Name:      svc.Template,
					Namespace: cdNamespace,
					Spec:      kcmv1.ServiceTemplateSpec{Version: svc.Version},
				})
			}

			cl := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(objects...).
				WithStatusSubresource(&kcmv1.ServiceSet{}).
				WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
				WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetMultiClusterServiceIndexKey, kcmv1.ExtractServiceSetMultiClusterService).
				Build()

			got, _, err := GetServiceSetWithOperation(t.Context(), cl, OperationRequisites{
				ObjectKey:       client.ObjectKey{Namespace: cdNamespace, Name: cdName},
				CD:              cd,
				SystemNamespace: testSystemNamespace,
			})
			require.NoError(t, err)

			names := make([]string, 0, len(got.Spec.Services))
			for _, s := range got.Spec.Services {
				names = append(names, s.Name)
			}
			require.Equal(t, tc.expected, names)
		})
	}
}

// Test_AtDesiredVersion asserts what unlocks dependents: Deployed is not enough,
// the reported version has to be the one the spec asks for, and that one has to
// be what the owner asks for.
func Test_AtDesiredVersion(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name                string
		state, status, spec string
		desired             string
		want                bool
	}{
		{name: "deployed at the desired version", state: kcmv1.ServiceStateDeployed, status: "1.1.0", spec: "1.1.0", desired: "1.1.0", want: true},
		{name: "upgrade in flight", state: kcmv1.ServiceStateDeployed, status: "1.0.0", spec: "1.1.0", desired: "1.1.0"},
		{name: "advancement queued", state: kcmv1.ServiceStateDeployed, status: "1.0.0", spec: "1.0.0", desired: "1.1.0"},
		{name: "right version, not deployed", state: kcmv1.ServiceStateNotDeployed, status: "1.1.0", spec: "1.1.0", desired: "1.1.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := AtDesiredVersion(tc.state, tc.status, tc.spec, tc.desired); got != tc.want {
				t.Fatalf("expected %v, got %v", tc.want, got)
			}
		})
	}
}

// Test_FullyDeployed asserts the predicate is stricter than Status.Deployed: a
// service the provider finished with, but at a version the spec has already
// moved past, is not settled.
func Test_FullyDeployed(t *testing.T) {
	t.Parallel()

	serviceSet := func(deployed bool, specVer, state, statusVer string) *kcmv1.ServiceSet {
		return &kcmv1.ServiceSet{
			Spec: kcmv1.ServiceSetSpec{Services: []kcmv1.ServiceWithValues{
				{Name: "cert-manager", Namespace: "cert-manager", Version: specVer},
			}},
			Status: kcmv1.ServiceSetStatus{
				Deployed: deployed,
				Services: []kcmv1.ServiceState{
					{Name: "cert-manager", Namespace: "cert-manager", State: state, Version: statusVer},
				},
			},
		}
	}

	for _, tc := range []struct {
		name string
		ss   *kcmv1.ServiceSet
		want bool
	}{
		{
			name: "not deployed",
			ss:   serviceSet(false, "1.20.3", kcmv1.ServiceStateProvisioning, "1.20.2"),
			want: false,
		},
		{
			name: "deployed and at the version the spec asks for",
			ss:   serviceSet(true, "1.20.3", kcmv1.ServiceStateDeployed, "1.20.3"),
			want: true,
		},
		{
			name: "deployed but the version still trails the spec",
			ss:   serviceSet(true, "1.20.3", kcmv1.ServiceStateDeployed, "1.20.2"),
			want: false,
		},
		{
			name: "deployed with nothing confirmed yet",
			ss:   serviceSet(true, "1.20.3", kcmv1.ServiceStateDeployed, ""),
			want: false,
		},
		{
			name: "a service not reported as Deployed confirms nothing",
			ss:   serviceSet(true, "1.20.3", kcmv1.ServiceStateProvisioning, "1.20.3"),
			want: false,
		},
		{
			name: "spec carries no version to compare against",
			ss:   serviceSet(true, "", kcmv1.ServiceStateDeployed, "1.20.2"),
			want: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, FullyDeployed(tc.ss))
		})
	}
}
