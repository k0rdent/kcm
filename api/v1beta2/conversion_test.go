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
	"testing"

	addoncontrollerv1beta1 "github.com/projectsveltos/addon-controller/api/v1beta1"
	libsveltosv1beta1 "github.com/projectsveltos/libsveltos/api/v1beta1"
	"github.com/stretchr/testify/require"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
)

func decodeConfig(t *testing.T, cfg *apiextv1.JSON) map[string]any {
	t.Helper()
	require.NotNil(t, cfg)
	out := map[string]any{}
	require.NoError(t, json.Unmarshal(cfg.Raw, &out))
	return out
}

//nolint:staticcheck // SA1019: the deprecated fields are what is under test.
func TestServiceSpecFromV1beta1(t *testing.T) {
	t.Parallel()

	services := []kcmv1.Service{{Name: "svc", Namespace: "ns", Template: "tpl"}}

	t.Run("legacy fields become provider config", func(t *testing.T) {
		t.Parallel()
		got, folded, err := ServiceSpecFromV1beta1(kcmv1.ServiceSpec{
			Services:        services,
			SyncMode:        "OneTime",
			Priority:        50,
			StopOnConflict:  true,
			ContinueOnError: true,
			Reload:          true,
			PolicyRefs:      []addoncontrollerv1beta1.PolicyRef{{Name: "cm", Namespace: "ns", Kind: "ConfigMap"}},
			DriftIgnore:     []libsveltosv1beta1.PatchSelector{{Kind: "Deployment"}},
			Provider:        kcmv1.StateManagementProviderConfig{SelfManagement: true},
		}, nil)
		require.NoError(t, err)
		require.True(t, folded)
		require.Equal(t, services, got.Services)
		require.True(t, got.Provider.SelfManagement)
		require.Empty(t, got.Provider.Name)

		cfg := decodeConfig(t, got.Provider.Config)
		require.Equal(t, "OneTime", cfg["syncMode"])
		require.InDelta(t, 50, cfg["priority"], 0)
		require.Equal(t, true, cfg["stopOnConflict"])
		require.Equal(t, true, cfg["continueOnError"])
		require.Len(t, cfg["policyRefs"], 1)
		require.Len(t, cfg["driftIgnore"], 1)
		require.NotContains(t, cfg, "reload")
		require.NotContains(t, cfg, "templateResourceRefs")
	})

	t.Run("CRD defaults alone leave the config unset", func(t *testing.T) {
		t.Parallel()
		got, folded, err := ServiceSpecFromV1beta1(kcmv1.ServiceSpec{
			Services: services,
			SyncMode: "Continuous",
			Priority: 100,
		}, nil)
		require.NoError(t, err)
		require.False(t, folded)
		require.Nil(t, got.Provider.Config)
	})

	t.Run("an explicit config wins over the legacy fields", func(t *testing.T) {
		t.Parallel()
		raw := &apiextv1.JSON{Raw: []byte(`{"priority":7}`)}
		got, folded, err := ServiceSpecFromV1beta1(kcmv1.ServiceSpec{
			Provider: kcmv1.StateManagementProviderConfig{Config: raw},
			Priority: 50,
		}, nil)
		require.NoError(t, err)
		require.False(t, folded)
		require.JSONEq(t, `{"priority":7}`, string(got.Provider.Config.Raw))
	})

	t.Run("a named provider keeps a nil config", func(t *testing.T) {
		t.Parallel()
		got, folded, err := ServiceSpecFromV1beta1(kcmv1.ServiceSpec{
			Provider: kcmv1.StateManagementProviderConfig{Name: "other"},
			Priority: 50,
		}, nil)
		require.NoError(t, err)
		require.False(t, folded)
		require.Equal(t, "other", got.Provider.Name)
		require.Nil(t, got.Provider.Config)
	})
}

func TestClusterDeploymentRoundTrip(t *testing.T) {
	t.Parallel()

	propagate := false
	src := &kcmv1.ClusterDeployment{
		Name: "cd", Namespace: "ns", Labels: map[string]string{"a": "b"},
		Spec: kcmv1.ClusterDeploymentSpec{
			Config:               &apiextv1.JSON{Raw: []byte(`{"k":"v"}`)},
			PropagateCredentials: &propagate,
			Template:             "tpl",
			Credential:           "cred",
			ClusterAuth:          "auth",
			DataSource:           "ds",
			AuditPolicy:          "audit",
			RBACPolicy:           "rbac",
			ServiceSpec:          kcmv1.ServiceSpec{Priority: 50, Reconciliation: kcmv1.ServicesReconciliationPaused}, //nolint:staticcheck // SA1019: under test
			DryRun:               true,
			CleanupOnDeletion:    true,
		},
		Status: kcmv1.ClusterDeploymentStatus{Region: "r", ObservedGeneration: 3},
	}

	hub := &ClusterDeployment{}
	require.NoError(t, ConvertClusterDeploymentFromV1beta1(src, hub))
	require.Equal(t, map[string]string{ProviderConfigFromDeprecatedFieldsAnnotation: "true"}, hub.Annotations)
	require.Equal(t, src.Labels, hub.Labels)
	require.Equal(t, src.Status, hub.Status)
	require.Equal(t, "tpl", hub.Spec.Template)
	require.True(t, hub.Spec.CleanupOnDeletion)
	require.JSONEq(t, `{"priority":50}`, string(hub.Spec.ServiceSpec.Provider.Config.Raw))

	back := &kcmv1.ClusterDeployment{}
	ConvertClusterDeploymentToV1beta1(hub, back)
	require.Equal(t, hub.ObjectMeta, back.ObjectMeta)
	require.Equal(t, src.Status, back.Status)
	// v1beta1 reads back what it wrote
	require.Equal(t, src.Spec, back.Spec)
}

func TestMultiClusterServiceRoundTrip(t *testing.T) {
	t.Parallel()

	src := &kcmv1.MultiClusterService{
		Name: "mcs",
		Spec: kcmv1.MultiClusterServiceSpec{
			ClusterSelector: metav1.LabelSelector{MatchLabels: map[string]string{"k": "v"}},
			DependsOn:       []string{"other"},
			ServiceSpec: kcmv1.ServiceSpec{
				Provider:       kcmv1.StateManagementProviderConfig{SelfManagement: true},
				Reconciliation: kcmv1.ServicesReconciliationPaused,
			},
			KeepServicesOnSelectorMismatch: true,
		},
		Status: kcmv1.MultiClusterServiceStatus{ObservedGeneration: 2},
	}

	hub := &MultiClusterService{}
	require.NoError(t, ConvertMultiClusterServiceFromV1beta1(src, hub))
	require.Nil(t, hub.Spec.ServiceSpec.Provider.Config)
	require.True(t, hub.Spec.ServiceSpec.Provider.SelfManagement)

	back := &kcmv1.MultiClusterService{}
	ConvertMultiClusterServiceToV1beta1(hub, back)
	require.Equal(t, src.ObjectMeta, back.ObjectMeta)
	require.Equal(t, src.Spec, back.Spec)
	require.Equal(t, src.Status, back.Status)
}

// A config conversion made goes back into the deprecated fields, and a write through
// v1beta1 goes on top of it; a config of the author's own is never touched.
//
//nolint:staticcheck // SA1019: the deprecated fields are what is under test.
func TestServiceSpecRoundTrip(t *testing.T) {
	t.Parallel()

	config := func(raw string) kcmv1.StateManagementProviderConfig {
		return kcmv1.StateManagementProviderConfig{Config: &apiextv1.JSON{Raw: []byte(raw)}}
	}
	refs := []addoncontrollerv1beta1.PolicyRef{{
		Kind: "ConfigMap", Namespace: "ns", Name: "cm",
		DeploymentType: addoncontrollerv1beta1.DeploymentTypeRemote, Tier: 100,
	}}

	folded := map[string]string{ProviderConfigFromDeprecatedFieldsAnnotation: "true"}

	for name, tc := range map[string]struct {
		hub         ServiceSpec
		annotations map[string]string
		want        kcmv1.ServiceSpec
	}{
		"every field comes back": {
			hub: func() ServiceSpec {
				hub, _, err := ServiceSpecFromV1beta1(kcmv1.ServiceSpec{
					SyncMode: "OneTime", Priority: 50, StopOnConflict: true, ContinueOnError: true,
					PolicyRefs:           refs,
					TemplateResourceRefs: []addoncontrollerv1beta1.TemplateResourceRef{{Identifier: "id"}},
					DriftIgnore:          []libsveltosv1beta1.PatchSelector{{Kind: "Deployment"}},
					DriftExclusions:      []libsveltosv1beta1.DriftExclusion{{Paths: []string{"/spec/replicas"}}},
				}, nil)
				require.NoError(t, err)
				return hub
			}(),
			annotations: folded,
			want: kcmv1.ServiceSpec{
				SyncMode: "OneTime", Priority: 50, StopOnConflict: true, ContinueOnError: true,
				PolicyRefs:           refs,
				TemplateResourceRefs: []addoncontrollerv1beta1.TemplateResourceRef{{Identifier: "id"}},
				DriftIgnore:          []libsveltosv1beta1.PatchSelector{{Kind: "Deployment"}},
				DriftExclusions:      []libsveltosv1beta1.DriftExclusion{{Paths: []string{"/spec/replicas"}}},
			},
		},
		"a config of the author's own stays": {
			hub:  ServiceSpec{Provider: config(`{"priority":50}`)},
			want: kcmv1.ServiceSpec{Provider: config(`{"priority":50}`)},
		},
		"a named provider keeps its config": {
			hub: ServiceSpec{Provider: kcmv1.StateManagementProviderConfig{
				Name: "other", Config: &apiextv1.JSON{Raw: []byte(`{"priority":50}`)},
			}},
			annotations: folded,
			want: kcmv1.ServiceSpec{Provider: kcmv1.StateManagementProviderConfig{
				Name: "other", Config: &apiextv1.JSON{Raw: []byte(`{"priority":50}`)},
			}},
		},
		"keys added through v1beta2 stay in the config": {
			hub:         ServiceSpec{Provider: config(`{"priority":50,"extra":{"a":1}}`)},
			annotations: folded,
			want:        kcmv1.ServiceSpec{Provider: config(`{"extra":{"a":1}}`), Priority: 50},
		},
		"a value the field cannot hold stays in the config": {
			hub:         ServiceSpec{Provider: config(`{"priority":"high","stopOnConflict":true}`)},
			annotations: folded,
			want:        kcmv1.ServiceSpec{Provider: config(`{"priority":"high"}`), StopOnConflict: true},
		},
		"refs with keys the field does not know stay in the config": {
			hub:         ServiceSpec{Provider: config(`{"policyRefs":[{"kind":"ConfigMap","namespace":"ns","name":"cm","future":true}]}`)},
			annotations: folded,
			want:        kcmv1.ServiceSpec{Provider: config(`{"policyRefs":[{"kind":"ConfigMap","namespace":"ns","name":"cm","future":true}]}`)},
		},
		"a config that is not an object stays": {
			hub:         ServiceSpec{Provider: config(`[1]`)},
			annotations: folded,
			want:        kcmv1.ServiceSpec{Provider: config(`[1]`)},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := ServiceSpecToV1beta1(tc.hub, tc.annotations)
			requireSameServiceSpec(t, tc.want, got)

			// and nothing is lost on the way back
			again, _, err := ServiceSpecFromV1beta1(got, tc.annotations)
			require.NoError(t, err)
			require.Equal(t, tc.hub.Provider.Name, again.Provider.Name)
			require.JSONEq(t, string(tc.hub.Provider.Config.Raw), string(again.Provider.Config.Raw))
		})
	}

	t.Run("a change through v1beta1 goes on top of the folded config", func(t *testing.T) {
		t.Parallel()
		got, folded, err := ServiceSpecFromV1beta1(kcmv1.ServiceSpec{
			Provider: config(`{"extra":true}`), Priority: 60, StopOnConflict: true,
		}, folded)
		require.NoError(t, err)
		require.True(t, folded)
		require.JSONEq(t, `{"extra":true,"priority":60,"stopOnConflict":true}`, string(got.Provider.Config.Raw))
	})

	t.Run("a key set in the config through v1beta1 wins over the field", func(t *testing.T) {
		got, marked, err := ServiceSpecFromV1beta1(kcmv1.ServiceSpec{
			Provider: config(`{"priority":60}`), Priority: 50, StopOnConflict: true,
		}, folded)
		require.NoError(t, err)
		require.True(t, marked)
		require.JSONEq(t, `{"priority":60,"stopOnConflict":true}`, string(got.Provider.Config.Raw))

		// the provider reads the keys of its config in any case
		got, _, err = ServiceSpecFromV1beta1(kcmv1.ServiceSpec{Provider: config(`{"Priority":60}`), Priority: 50}, folded)
		require.NoError(t, err)
		require.JSONEq(t, `{"Priority":60}`, string(got.Provider.Config.Raw))
	})

	t.Run("a CRD default in the config goes back into the field", func(t *testing.T) {
		got := ServiceSpecToV1beta1(ServiceSpec{Provider: config(`{"priority":100,"syncMode":"Continuous","extra":1}`)}, folded)
		require.EqualValues(t, 100, got.Priority)
		require.Equal(t, "Continuous", got.SyncMode)
		require.JSONEq(t, `{"extra":1}`, string(got.Provider.Config.Raw))

		// so that a change of the field is not taken for a key of the author's own
		got.Priority = 60
		hub, _, err := ServiceSpecFromV1beta1(got, folded)
		require.NoError(t, err)
		require.JSONEq(t, `{"priority":60,"extra":1}`, string(hub.Provider.Config.Raw))
	})

	t.Run("the fields taken back leave no config and no mark", func(t *testing.T) {
		t.Parallel()
		got, folded, err := ServiceSpecFromV1beta1(kcmv1.ServiceSpec{Priority: 100}, folded)
		require.NoError(t, err)
		require.False(t, folded)
		require.Nil(t, got.Provider.Config)
	})

	t.Run("a named provider keeps the mark and ignores the fields", func(t *testing.T) {
		t.Parallel()
		got, folded, err := ServiceSpecFromV1beta1(kcmv1.ServiceSpec{
			Provider: kcmv1.StateManagementProviderConfig{Name: "other"}, Priority: 60,
		}, folded)
		require.NoError(t, err)
		require.True(t, folded)
		require.Nil(t, got.Provider.Config)
	})
}

// requireSameServiceSpec compares the config as JSON: its key order is not part of it.
func requireSameServiceSpec(t *testing.T, want, got kcmv1.ServiceSpec) {
	t.Helper()
	if want.Provider.Config == nil {
		require.Nil(t, got.Provider.Config)
	} else {
		require.NotNil(t, got.Provider.Config)
		require.JSONEq(t, string(want.Provider.Config.Raw), string(got.Provider.Config.Raw))
	}
	want.Provider.Config, got.Provider.Config = nil, nil
	require.Equal(t, want, got)
}
