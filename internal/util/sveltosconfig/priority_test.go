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

package sveltosconfig

import (
	"testing"

	addoncontrollerv1beta1 "github.com/projectsveltos/addon-controller/api/v1beta1"
	"github.com/stretchr/testify/require"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
)

func Test_ValidateConfig(t *testing.T) {
	t.Parallel()

	t.Run("nil config is valid", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, ValidateConfig(nil))
	})

	t.Run("absent priority is valid, left to the adapter's own default", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"syncMode":"Continuous"}`)}))
	})

	t.Run("in-range priority is valid", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"priority":100}`)}))
	})

	t.Run("out-of-range priority is rejected", func(t *testing.T) {
		t.Parallel()
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"priority":0}`)})
		require.Error(t, err)
	})

	t.Run("a field of the wrong type is rejected, not just priority", func(t *testing.T) {
		t.Parallel()
		// maxConsecutiveFailures is *uint: a string cannot decode into it.
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"priority":100,"maxConsecutiveFailures":"invalid"}`)})
		require.Error(t, err)
	})

	t.Run("not a JSON object is rejected", func(t *testing.T) {
		t.Parallel()
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`"not an object"`)})
		require.Error(t, err)
	})

	t.Run("absent syncMode and stopMatchingBehavior are valid, left to Sveltos's own defaults", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"priority":100}`)}))
	})

	for _, mode := range []string{"OneTime", "Continuous", "ContinuousWithDriftDetection", "DryRun"} {
		t.Run("syncMode "+mode+" is valid", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"syncMode":"` + mode + `"}`)}))
		})
	}

	t.Run("a syncMode outside Sveltos's enum is rejected", func(t *testing.T) {
		t.Parallel()
		// Sveltos's Profile/ClusterProfile CRD schema accepts only OneTime, Continuous,
		// ContinuousWithDriftDetection and DryRun (see bin/crd/sveltos-v1.18.0.yaml);
		// buildProfileSpec would pass this value straight through to that field.
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"syncMode":"invalid"}`)})
		require.Error(t, err)
	})

	t.Run("any stopMatchingBehavior is valid, since buildProfileSpec normalizes it rather than copying it through", func(t *testing.T) {
		t.Parallel()
		// Unlike syncMode, buildProfileSpec maps anything other than LeavePolicies to
		// WithdrawPolicies instead of casting the raw string into the Profile, so an
		// out-of-enum value here can never reach the replacement unvalidated.
		require.NoError(t, ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"stopMatchingBehavior":"invalid"}`)}))
	})

	t.Run("a valid policyRefs entry is valid", func(t *testing.T) {
		t.Parallel()
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"policyRefs":[{"kind":"ConfigMap","name":"policy","deploymentType":"Local"}]}`)})
		require.NoError(t, err)
	})

	t.Run("a policyRefs deploymentType outside Sveltos's enum is rejected, even deep in the list", func(t *testing.T) {
		t.Parallel()
		// buildProfileSpec copies PolicyRefs unchanged into the Profile it creates, where
		// Sveltos's CRD schema rejects an invalid deploymentType.
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(
			`{"policyRefs":[{"kind":"ConfigMap","name":"ok","deploymentType":"Remote"},{"kind":"ConfigMap","name":"policy","deploymentType":"invalid"}]}`,
		)})
		require.Error(t, err)
	})

	t.Run("an absent policyRefs tier is valid, left to Sveltos's own default of 100", func(t *testing.T) {
		t.Parallel()
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"policyRefs":[{"kind":"ConfigMap","name":"policy"}]}`)})
		require.NoError(t, err)
	})

	t.Run("a positive policyRefs tier is valid", func(t *testing.T) {
		t.Parallel()
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"policyRefs":[{"kind":"ConfigMap","name":"policy","tier":50}]}`)})
		require.NoError(t, err)
	})

	t.Run("a negative policyRefs tier is rejected", func(t *testing.T) {
		t.Parallel()
		// Sveltos's CRD schema constrains policyRefs[].tier to a minimum of 1;
		// buildProfileSpec copies PolicyRefs unchanged into the Profile it creates.
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"policyRefs":[{"kind":"ConfigMap","name":"policy","tier":-1}]}`)})
		require.Error(t, err)
	})

	t.Run("a policyRefs kind outside Sveltos's enum is rejected", func(t *testing.T) {
		t.Parallel()
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"policyRefs":[{"kind":"invalid","name":"policy"}]}`)})
		require.Error(t, err)
	})

	t.Run("a policyRefs entry with both kind and remoteURL set is rejected", func(t *testing.T) {
		t.Parallel()
		// Sveltos's CRD schema requires exactly one of kind or remoteURL (an XValidation
		// rule on PolicyRef); buildProfileSpec copies both through unchanged.
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(
			`{"policyRefs":[{"kind":"ConfigMap","name":"policy","remoteURL":{"url":"https://example.com/policy.yaml"}}]}`,
		)})
		require.Error(t, err)
	})

	t.Run("a policyRefs entry with neither kind nor remoteURL set is rejected", func(t *testing.T) {
		t.Parallel()
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"policyRefs":[{"name":"policy"}]}`)})
		require.Error(t, err)
	})

	for _, scheme := range []string{"http://example.com/p.yaml", "https://example.com/p.yaml", "oci://registry.example/p:latest"} {
		t.Run("a policyRefs entry with only remoteURL set to "+scheme+" is valid", func(t *testing.T) {
			t.Parallel()
			err := ValidateConfig(&apiextv1.JSON{Raw: []byte(
				`{"policyRefs":[{"remoteURL":{"url":"` + scheme + `"}}]}`,
			)})
			require.NoError(t, err)
		})
	}

	t.Run("a policyRefs remoteURL with an empty url is rejected", func(t *testing.T) {
		t.Parallel()
		// Sveltos's CRD schema requires remoteURL.url (it has no default, unlike kind's
		// sibling fields), so buildProfileSpec would pass an empty one straight through to
		// a required field.
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"policyRefs":[{"remoteURL":{}}]}`)})
		require.Error(t, err)
	})

	t.Run("a policyRefs remoteURL with an unsupported scheme is rejected", func(t *testing.T) {
		t.Parallel()
		// Sveltos's CRD schema pattern-constrains remoteURL.url to http(s):// or oci://.
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"policyRefs":[{"remoteURL":{"url":"ftp://example.com/p.yaml"}}]}`)})
		require.Error(t, err)
	})

	t.Run("a valid patchesFrom entry is valid", func(t *testing.T) {
		t.Parallel()
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"patchesFrom":[{"kind":"Secret","name":"creds"}]}`)})
		require.NoError(t, err)
	})

	t.Run("a patchesFrom kind outside Sveltos's enum is rejected", func(t *testing.T) {
		t.Parallel()
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"patchesFrom":[{"kind":"invalid","name":"creds"}]}`)})
		require.Error(t, err)
	})

	t.Run("a patchesFrom entry missing name is rejected", func(t *testing.T) {
		t.Parallel()
		// Sveltos's CRD schema requires patchesFrom[].name (minLength 1); buildProfileSpec
		// copies PatchesFrom unchanged into the Profile it creates.
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"patchesFrom":[{"kind":"Secret"}]}`)})
		require.Error(t, err)
	})

	t.Run("a valid patches entry is valid", func(t *testing.T) {
		t.Parallel()
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"patches":[{"patch":"- op: add\n  path: /x\n  value: y"}]}`)})
		require.NoError(t, err)
	})

	t.Run("a patches entry missing patch is rejected", func(t *testing.T) {
		t.Parallel()
		// Sveltos's CRD schema requires patches[].patch; buildProfileSpec copies Patches
		// unchanged into the Profile it creates.
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"patches":[{"target":{"kind":"Deployment"}}]}`)})
		require.Error(t, err)
	})

	t.Run("a valid driftExclusions entry is valid", func(t *testing.T) {
		t.Parallel()
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"driftExclusions":[{"paths":["/spec/replicas"]}]}`)})
		require.NoError(t, err)
	})

	t.Run("a driftExclusions entry missing paths is rejected", func(t *testing.T) {
		t.Parallel()
		// Sveltos's CRD schema requires driftExclusions[].paths; buildProfileSpec copies
		// DriftExclusions unchanged into the Profile it creates. An absent "paths" key
		// unmarshals to a nil slice, distinct from an explicit empty array.
		err := ValidateConfig(&apiextv1.JSON{Raw: []byte(`{"driftExclusions":[{}]}`)})
		require.Error(t, err)
	})
}

func Test_IsSveltosBacked(t *testing.T) {
	t.Parallel()

	t.Run("no ProvisionerCRDs is not Sveltos-backed", func(t *testing.T) {
		t.Parallel()
		require.False(t, IsSveltosBacked(&kcmv1.StateManagementProvider{}))
	})

	t.Run("a ProvisionerCRDs entry for an unrelated API group is not Sveltos-backed", func(t *testing.T) {
		t.Parallel()
		provider := &kcmv1.StateManagementProvider{
			Spec: kcmv1.StateManagementProviderSpec{
				ProvisionerCRDs: []kcmv1.ProvisionerCRD{{Group: "example.com", Version: "v1", Resources: []string{"widgets"}}},
			},
		}
		require.False(t, IsSveltosBacked(provider))
	})

	t.Run("a ProvisionerCRDs entry for the Sveltos addon-controller API group is Sveltos-backed, regardless of provider name", func(t *testing.T) {
		t.Parallel()
		provider := &kcmv1.StateManagementProvider{
			Name: "not-the-default-name",
			Spec: kcmv1.StateManagementProviderSpec{
				ProvisionerCRDs: []kcmv1.ProvisionerCRD{
					{Group: addoncontrollerv1beta1.GroupVersion.Group, Version: addoncontrollerv1beta1.GroupVersion.Version, Resources: []string{"clusterprofiles"}},
				},
			},
		}
		require.True(t, IsSveltosBacked(provider))
	})
}

func Test_PriorityToTier(t *testing.T) {
	t.Parallel()

	_, err := PriorityToTier(0)
	require.Error(t, err, "Sveltos asserts a minimum tier of 1, so priority 0 must be rejected")

	tier, err := PriorityToTier(1)
	require.NoError(t, err)
	require.Positive(t, tier)
}
