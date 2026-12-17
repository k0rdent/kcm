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
		got, err := ServiceSpecFromV1beta1(kcmv1.ServiceSpec{
			Services:        services,
			SyncMode:        "OneTime",
			Priority:        50,
			StopOnConflict:  true,
			ContinueOnError: true,
			Reload:          true,
			PolicyRefs:      []addoncontrollerv1beta1.PolicyRef{{Name: "cm", Namespace: "ns", Kind: "ConfigMap"}},
			DriftIgnore:     []libsveltosv1beta1.PatchSelector{{Kind: "Deployment"}},
			Provider:        kcmv1.StateManagementProviderConfig{SelfManagement: true},
		})
		require.NoError(t, err)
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
		got, err := ServiceSpecFromV1beta1(kcmv1.ServiceSpec{
			Services: services,
			SyncMode: "Continuous",
			Priority: 100,
		})
		require.NoError(t, err)
		require.Nil(t, got.Provider.Config)
	})

	t.Run("an explicit config wins over the legacy fields", func(t *testing.T) {
		t.Parallel()
		raw := &apiextv1.JSON{Raw: []byte(`{"priority":7}`)}
		got, err := ServiceSpecFromV1beta1(kcmv1.ServiceSpec{
			Provider: kcmv1.StateManagementProviderConfig{Config: raw},
			Priority: 50,
		})
		require.NoError(t, err)
		require.JSONEq(t, `{"priority":7}`, string(got.Provider.Config.Raw))
	})

	t.Run("a named provider keeps a nil config", func(t *testing.T) {
		t.Parallel()
		got, err := ServiceSpecFromV1beta1(kcmv1.ServiceSpec{
			Provider: kcmv1.StateManagementProviderConfig{Name: "other"},
			Priority: 50,
		})
		require.NoError(t, err)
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
	require.Equal(t, src.ObjectMeta, hub.ObjectMeta)
	require.Equal(t, src.Status, hub.Status)
	require.Equal(t, "tpl", hub.Spec.Template)
	require.True(t, hub.Spec.CleanupOnDeletion)
	require.JSONEq(t, `{"priority":50}`, string(hub.Spec.ServiceSpec.Provider.Config.Raw))

	back := &kcmv1.ClusterDeployment{}
	ConvertClusterDeploymentToV1beta1(hub, back)
	require.Equal(t, src.ObjectMeta, back.ObjectMeta)
	require.Equal(t, src.Status, back.Status)
	require.Zero(t, back.Spec.ServiceSpec.Priority) //nolint:staticcheck // SA1019: must not come back
	require.JSONEq(t, `{"priority":50}`, string(back.Spec.ServiceSpec.Provider.Config.Raw))
	require.Equal(t, kcmv1.ServicesReconciliationPaused, back.Spec.ServiceSpec.Reconciliation)

	back.Spec.ServiceSpec = src.Spec.ServiceSpec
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
