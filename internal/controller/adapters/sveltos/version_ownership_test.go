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

package sveltos

import (
	"testing"
	"time"

	addoncontrollerv1beta1 "github.com/projectsveltos/addon-controller/api/v1beta1"
	"github.com/projectsveltos/addon-controller/lib/clusterops"
	libsveltosv1beta1 "github.com/projectsveltos/libsveltos/api/v1beta1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
)

const versionOwnershipSystemNamespace = "kcm-system"

func serviceSetWithLaggingVersion() *kcmv1.ServiceSet {
	return &kcmv1.ServiceSet{
		Name:      "management-abcdef",
		Namespace: versionOwnershipSystemNamespace,
		Spec: kcmv1.ServiceSetSpec{
			MultiClusterService: "kacs-mothership-auth-api",
			Provider: kcmv1.StateManagementProviderConfig{
				Name:           "ksm-projectsveltos",
				SelfManagement: true,
			},
			Services: []kcmv1.ServiceWithValues{{
				Name:      "kacs-auth-api",
				Namespace: "k0rdent-apis",
				Template:  "kacs-k0r-ai-catalog-1.1.0-rc.1",
				Version:   "1.1.0-rc.1",
			}},
		},
		Status: kcmv1.ServiceSetStatus{
			Services: []kcmv1.ServiceState{{
				Name:      "kacs-auth-api",
				Namespace: "k0rdent-apis",
				Template:  "kacs-k0r-ai-catalog-1.1.0-rc.1",
				// Last version the verifier confirmed, before the template bump.
				Version: "1.0.0",
				Type:    kcmv1.ServiceTypeHelm,
				State:   kcmv1.ServiceStateDeployed,
			}},
		},
	}
}

// laggingSveltosArtifacts returns the ClusterProfile, ClusterSummary and
// ClusterConfiguration for serviceSetWithLaggingVersion, with the Profile asking
// for wantChart and the release deployed at deployedChart.
func laggingSveltosArtifacts(serviceSet *kcmv1.ServiceSet, uid types.UID, wantChart, deployedChart string) []client.Object {
	const clusterNS = "mgmt"
	svc := serviceSet.Spec.Services[0]
	chart := addoncontrollerv1beta1.HelmChart{
		RepositoryURL:    "oci://example.com/charts",
		RepositoryName:   "auth-api",
		ChartName:        "auth-api",
		ChartVersion:     wantChart,
		ReleaseName:      svc.Name,
		ReleaseNamespace: svc.Namespace,
	}

	profile := &addoncontrollerv1beta1.ClusterProfile{
		Name: serviceSet.Name, UID: uid,
		Spec: addoncontrollerv1beta1.Spec{HelmCharts: []addoncontrollerv1beta1.HelmChart{chart}},
		Status: addoncontrollerv1beta1.Status{MatchingClusterRefs: []corev1.ObjectReference{{
			APIVersion: libsveltosv1beta1.GroupVersion.String(),
			Kind:       libsveltosv1beta1.SveltosClusterKind,
			Name:       "mgmt",
			Namespace:  clusterNS,
		}}},
	}
	summary := &addoncontrollerv1beta1.ClusterSummary{
		Name:      clusterops.GetClusterSummaryName(addoncontrollerv1beta1.ClusterProfileKind, serviceSet.Name, "mgmt", true),
		Namespace: clusterNS,
		Spec: addoncontrollerv1beta1.ClusterSummarySpec{
			ClusterProfileSpec: addoncontrollerv1beta1.Spec{HelmCharts: []addoncontrollerv1beta1.HelmChart{chart}},
		},
		Status: addoncontrollerv1beta1.ClusterSummaryStatus{HelmReleaseSummaries: []addoncontrollerv1beta1.HelmChartSummary{{
			ReleaseName: svc.Name, ReleaseNamespace: svc.Namespace, ChartName: chart.ChartName,
		}}},
	}
	cc := &addoncontrollerv1beta1.ClusterConfiguration{
		Name:            "cc",
		Namespace:       clusterNS,
		OwnerReferences: []metav1.OwnerReference{{UID: uid, Kind: addoncontrollerv1beta1.ClusterProfileKind, Name: serviceSet.Name}},
		Status: addoncontrollerv1beta1.ClusterConfigurationStatus{
			ClusterProfileResources: []addoncontrollerv1beta1.ClusterProfileResource{{
				ClusterProfileName: serviceSet.Name,
				Features: []addoncontrollerv1beta1.Feature{{
					FeatureID: libsveltosv1beta1.FeatureHelm,
					Charts: []addoncontrollerv1beta1.Chart{{
						RepoURL:      chart.RepositoryURL,
						ReleaseName:  svc.Name,
						Namespace:    svc.Namespace,
						ChartVersion: deployedChart,
					}},
				}},
			}},
		},
	}
	return []client.Object{profile, summary, cc}
}

// KSM-207: with no health rules the verifier renders no verdict, so the
// fallback must keep Status.Version moving, but only once the desired
// release is deployed.
func Test_verifyServiceStates_NoRules(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		deployedChart string
		wantVersion   string
	}{
		"desired release deployed: version tracks spec": {
			deployedChart: "1.1.0", wantVersion: "1.1.0-rc.1",
		},
		"previous release still deployed: version is kept": {
			deployedChart: "1.0.0", wantVersion: "1.0.0",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			scheme := runtime.NewScheme()
			utilruntime.Must(clientgoscheme.AddToScheme(scheme))
			utilruntime.Must(kcmv1.AddToScheme(scheme))
			utilruntime.Must(addoncontrollerv1beta1.AddToScheme(scheme))

			serviceSet := serviceSetWithLaggingVersion()
			artifacts := laggingSveltosArtifacts(serviceSet, types.UID("uid-"+tc.deployedChart), "1.1.0", tc.deployedChart)
			objs := append([]client.Object{serviceSet}, artifacts...)
			mgmtClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
			r := &ServiceSetReconciler{
				Client:          mgmtClient,
				SystemNamespace: versionOwnershipSystemNamespace,
				timeFunc:        time.Now,
				requeueInterval: time.Minute,
			}

			profile, ok := artifacts[0].(*addoncontrollerv1beta1.ClusterProfile)
			require.True(t, ok)
			desired := profile.Spec.HelmCharts
			pendingStamp, err := r.verifyServiceStates(t.Context(), mgmtClient, serviceSet, desired)
			require.NoError(t, err)
			assert.False(t, pendingStamp)

			require.Len(t, serviceSet.Status.Services, 1)
			got := serviceSet.Status.Services[0]
			assert.Equal(t, tc.wantVersion, got.Version)
			assert.Equal(t, kcmv1.ServiceStateDeployed, got.State, "the fallback must not change the sveltos-reported state")
			if tc.wantVersion != "1.0.0" {
				assert.NotEmpty(t, got.LastDeployedHash, "the hash must be stamped with the version")
			}
		})
	}
}

func Test_mirrorSpecVersionsForDeployedHelm(t *testing.T) {
	t.Parallel()

	specVersion := "2.0.0"

	tests := map[string]struct {
		state       kcmv1.ServiceState
		notDesired  bool
		wantVersion string
		wantChanged bool
	}{
		"helm service Deployed at a previous release keeps its version": {
			state: kcmv1.ServiceState{
				Name: "svc", Namespace: "ns",
				Type: kcmv1.ServiceTypeHelm, State: kcmv1.ServiceStateDeployed,
				Version: "1.0.0",
			},
			notDesired:  true,
			wantVersion: "1.0.0",
			wantChanged: false,
		},
		"helm service reported Deployed is advanced to the spec version": {
			state: kcmv1.ServiceState{
				Name: "svc", Namespace: "ns",
				Type: kcmv1.ServiceTypeHelm, State: kcmv1.ServiceStateDeployed,
				Version: "1.0.0",
			},
			wantVersion: "2.0.0",
			wantChanged: true,
		},
		"helm service still rolling out keeps its old version and holds its dependents": {
			state: kcmv1.ServiceState{
				Name: "svc", Namespace: "ns",
				Type: kcmv1.ServiceTypeHelm, State: kcmv1.ServiceStateProvisioning,
				Version: "1.0.0",
			},
			wantVersion: "1.0.0",
			wantChanged: false,
		},
		"failed helm service keeps its old version": {
			state: kcmv1.ServiceState{
				Name: "svc", Namespace: "ns",
				Type: kcmv1.ServiceTypeHelm, State: kcmv1.ServiceStateFailed,
				Version: "1.0.0",
			},
			wantVersion: "1.0.0",
			wantChanged: false,
		},
		"non-helm services are owned by state.go and left alone": {
			state: kcmv1.ServiceState{
				Name: "svc", Namespace: "ns",
				Type: kcmv1.ServiceTypeResource, State: kcmv1.ServiceStateDeployed,
				Version: "1.0.0",
			},
			wantVersion: "1.0.0",
			wantChanged: false,
		},
		"helm service with no version yet is stamped": {
			state: kcmv1.ServiceState{
				Name: "svc", Namespace: "ns",
				Type: kcmv1.ServiceTypeHelm, State: kcmv1.ServiceStateDeployed,
			},
			wantVersion: "2.0.0",
			wantChanged: true,
		},
		"already at the spec version is not reported as a change": {
			state: kcmv1.ServiceState{
				Name: "svc", Namespace: "ns",
				Type: kcmv1.ServiceTypeHelm, State: kcmv1.ServiceStateDeployed,
				Version: "2.0.0",
			},
			wantVersion: "2.0.0",
			wantChanged: false,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			serviceSet := &kcmv1.ServiceSet{
				Status: kcmv1.ServiceSetStatus{Services: []kcmv1.ServiceState{tc.state}},
			}
			specVersions := map[client.ObjectKey]string{
				{Namespace: "ns", Name: "svc"}: specVersion,
			}

			atDesired := map[client.ObjectKey]bool{{Namespace: "ns", Name: "svc"}: !tc.notDesired}

			hashes := map[client.ObjectKey]string{{Namespace: "ns", Name: "svc"}: "h2"}

			changed := mirrorSpecVersionsForDeployedHelm(serviceSet, specVersions, atDesired, hashes)
			assert.Equal(t, tc.wantChanged, changed)

			got := serviceSet.Status.Services[0]
			assert.Equal(t, tc.wantVersion, got.Version)
			if tc.wantChanged {
				assert.Equal(t, "h2", got.LastDeployedHash, "the hash must describe the stamped release")
			}
		})
	}
}

// A service present in spec but absent from status must not be given a version
// belonging to some other service, and must not panic on the missing entry.
func Test_mirrorSpecVersionsForDeployedHelm_UnknownService(t *testing.T) {
	t.Parallel()

	serviceSet := &kcmv1.ServiceSet{
		Status: kcmv1.ServiceSetStatus{Services: []kcmv1.ServiceState{{
			Name: "not-in-spec", Namespace: "ns",
			Type: kcmv1.ServiceTypeHelm, State: kcmv1.ServiceStateDeployed,
			Version: "1.0.0",
		}}},
	}

	changed := mirrorSpecVersionsForDeployedHelm(serviceSet, map[client.ObjectKey]string{
		{Namespace: "ns", Name: "some-other-svc"}: "2.0.0",
	}, map[client.ObjectKey]bool{{Namespace: "ns", Name: "some-other-svc"}: true}, nil)

	assert.False(t, changed)
	assert.Equal(t, "1.0.0", serviceSet.Status.Services[0].Version)
}

// fillNotDeployedServices must carry Version over from spec. A nil Version
// normalises to the template name in FilterServiceDependencies, which can never
// equal the spec's semver version, so it would hold back every dependent of this
// service the moment it reaches Deployed.
func Test_fillNotDeployedServices_CarriesVersionFromSpec(t *testing.T) {
	t.Parallel()

	serviceSet := &kcmv1.ServiceSet{
		Spec: kcmv1.ServiceSetSpec{Services: []kcmv1.ServiceWithValues{{
			Name:      "svc",
			Namespace: "ns",
			Template:  "tmpl-1.2.3",
			Version:   "1.2.3",
		}}},
	}

	fillNotDeployedServices(serviceSet, time.Now)

	require.Len(t, serviceSet.Status.Services, 1)
	got := serviceSet.Status.Services[0]
	assert.Equal(t, kcmv1.ServiceStateNotDeployed, got.State)
	require.NotNil(t, got.Version, "Version must be carried over from spec, not left nil")
	assert.Equal(t, "1.2.3", got.Version)
}

func Test_releasesAtDesired(t *testing.T) {
	t.Parallel()

	const (
		profileName = "p"
		repo        = "oci://example.com/charts"
		fluxRepo    = "ocirepository://kcm-system/svc-1-0-0/charts/svc"
	)
	key := client.ObjectKey{Namespace: "ns", Name: "svc"}

	desired := func(url, version string) addoncontrollerv1beta1.HelmChart {
		return addoncontrollerv1beta1.HelmChart{
			RepositoryURL: url, ChartName: "svc", ChartVersion: version,
			ReleaseName: key.Name, ReleaseNamespace: key.Namespace,
		}
	}
	clusterConfig := func(url, version string) *addoncontrollerv1beta1.ClusterConfiguration {
		return &addoncontrollerv1beta1.ClusterConfiguration{
			Status: addoncontrollerv1beta1.ClusterConfigurationStatus{
				ProfileResources: []addoncontrollerv1beta1.ProfileResource{{
					ProfileName: profileName,
					Features: []addoncontrollerv1beta1.Feature{{
						FeatureID: libsveltosv1beta1.FeatureHelm,
						Charts: []addoncontrollerv1beta1.Chart{{
							RepoURL: url, ReleaseName: key.Name, Namespace: key.Namespace, ChartVersion: version,
						}},
					}},
				}},
			},
		}
	}

	tests := map[string]struct {
		want        addoncontrollerv1beta1.HelmChart
		deployed    *addoncontrollerv1beta1.ClusterConfiguration
		appliedName *string
		// wantOptions are the options on the Profile chart; storedOptions those
		// on the ClusterSummary chart.
		wantOptions, storedOptions *addoncontrollerv1beta1.HelmOptions
		expected                   bool
	}{
		"same options on both charts": {
			want: desired(repo, "1.0.0"), deployed: clusterConfig(repo, "1.0.0"),
			wantOptions:   &addoncontrollerv1beta1.HelmOptions{Atomic: true, Labels: map[string]string{"a": "b"}},
			storedOptions: &addoncontrollerv1beta1.HelmOptions{Atomic: true, Labels: map[string]string{"a": "b"}},
			expected:      true,
		},
		"stored chart still carries the previous options": {
			want: desired(repo, "1.0.0"), deployed: clusterConfig(repo, "1.0.0"),
			wantOptions:   &addoncontrollerv1beta1.HelmOptions{Atomic: true},
			storedOptions: &addoncontrollerv1beta1.HelmOptions{},
		},
		"stored chart still atomic after the spec turned it off": {
			want: desired(repo, "1.0.0"), deployed: clusterConfig(repo, "1.0.0"),
			wantOptions:   &addoncontrollerv1beta1.HelmOptions{},
			storedOptions: &addoncontrollerv1beta1.HelmOptions{Atomic: true},
		},
		"stored chart still carries a label the spec dropped": {
			want: desired(repo, "1.0.0"), deployed: clusterConfig(repo, "1.0.0"),
			wantOptions:   &addoncontrollerv1beta1.HelmOptions{Labels: map[string]string{"a": "b"}},
			storedOptions: &addoncontrollerv1beta1.HelmOptions{Labels: map[string]string{"a": "b", "c": "d"}},
		},
		"stored chart still carries options the spec dropped": {
			want: desired(repo, "1.0.0"), deployed: clusterConfig(repo, "1.0.0"),
			storedOptions: &addoncontrollerv1beta1.HelmOptions{},
		},
		"other chart at the same repository and version still applied": {
			want: desired(repo, "1.0.0"), deployed: clusterConfig(repo, "1.0.0"), appliedName: new("repo/other"),
		},
		"new chart not applied yet": {
			want: desired(repo, "1.0.0"), deployed: clusterConfig(repo, "1.0.0"), appliedName: new(""),
		},
		"deployed as desired": {
			want: desired(repo, "1.0.0"), deployed: clusterConfig(repo, "1.0.0"), expected: true,
		},
		"older version still deployed": {
			want: desired(repo, "2.0.0"), deployed: clusterConfig(repo, "1.0.0"),
		},
		"same version from the previous repository": {
			want: desired(repo, "1.0.0"), deployed: clusterConfig("oci://old.example.com/charts", "1.0.0"),
		},
		"build metadata differs": {
			want: desired(repo, "1.0.0+new"), deployed: clusterConfig(repo, "1.0.0+old"),
		},
		// Sveltos records no chart name for Flux sources.
		"flux chart deployed from the desired source": {
			want: desired(fluxRepo, ""), deployed: clusterConfig(fluxRepo, "1.0.0"), appliedName: new(""), expected: true,
		},
		// Flux appends the source revision to the HelmChart artifact; sveltos deploys the Chart.yaml version.
		"flux chart at the desired version carrying the source revision": {
			want:     desired("gitrepository://kcm-system/svc/charts/svc", "1.2.3+abcdef123456"),
			deployed: clusterConfig("gitrepository://kcm-system/svc/charts/svc", "1.2.3"), appliedName: new(""), expected: true,
		},
		"flux chart at an older version": {
			want:     desired("gitrepository://kcm-system/svc/charts/svc", "1.2.3+abcdef123456"),
			deployed: clusterConfig("gitrepository://kcm-system/svc/charts/svc", "1.2.2"), appliedName: new(""),
		},
		"flux chart still deployed from the previous source": {
			want: desired(fluxRepo, ""), deployed: clusterConfig("ocirepository://kcm-system/svc-0-9-0/charts/svc", "0.9.0"),
		},
		"nothing recorded as deployed": {
			want: desired(fluxRepo, ""),
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			applied := tc.want.ChartName
			if tc.appliedName != nil {
				applied = *tc.appliedName
			}
			tc.want.Options = tc.wantOptions
			stored := tc.want
			stored.Options = tc.storedOptions
			summary := &addoncontrollerv1beta1.ClusterSummary{
				Spec: addoncontrollerv1beta1.ClusterSummarySpec{
					ClusterProfileSpec: addoncontrollerv1beta1.Spec{HelmCharts: []addoncontrollerv1beta1.HelmChart{stored}},
				},
				Status: addoncontrollerv1beta1.ClusterSummaryStatus{HelmReleaseSummaries: []addoncontrollerv1beta1.HelmChartSummary{{
					ReleaseName: key.Name, ReleaseNamespace: key.Namespace, ChartName: applied,
				}}},
			}
			got := releasesAtDesired([]addoncontrollerv1beta1.HelmChart{tc.want}, summary, tc.deployed,
				addoncontrollerv1beta1.ProfileKind, profileName)
			assert.Equal(t, tc.expected, got[key])
		})
	}
}
