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
	"testing"

	addoncontrollerv1beta1 "github.com/projectsveltos/addon-controller/api/v1beta1"
	"github.com/stretchr/testify/require"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
)

//nolint:staticcheck // SA1019: the deprecated fields are under test
func Test_legacyServiceSpecCreateWarnings(t *testing.T) {
	config := func(raw string) kcmv1.StateManagementProviderConfig {
		return kcmv1.StateManagementProviderConfig{Config: &apiextv1.JSON{Raw: []byte(raw)}}
	}
	for name, tc := range map[string]struct {
		spec kcmv1.ServiceSpec
		want []string
	}{
		"no deprecated fields": {
			spec: kcmv1.ServiceSpec{Provider: config(`{"priority":10}`)},
		},
		"defaults are not deprecated fields": {
			spec: kcmv1.ServiceSpec{Provider: config(`{}`), SyncMode: "Continuous", Priority: 100},
		},
		"folded fields": {
			spec: kcmv1.ServiceSpec{Priority: 50, StopOnConflict: true},
		},
		"reload": {
			spec: kcmv1.ServiceSpec{Reload: true},
			want: []string{"the deprecated field reload is not supported and is ignored"},
		},
		"fields next to a config": {
			spec: kcmv1.ServiceSpec{Provider: config(`{"priority":10}`), Priority: 50, SyncMode: "OneTime"},
			want: []string{"the deprecated fields priority, syncMode are ignored because provider.name or provider.config is set: set them under provider.config"},
		},
		"fields next to an empty config": {
			spec: kcmv1.ServiceSpec{Provider: config(`{}`), Priority: 50},
			want: []string{"the deprecated fields priority are ignored because provider.name or provider.config is set: set them under provider.config"},
		},
		"fields next to a provider name": {
			spec: kcmv1.ServiceSpec{Provider: kcmv1.StateManagementProviderConfig{Name: "custom"}, ContinueOnError: true},
			want: []string{"the deprecated fields continueOnError are ignored because provider.name or provider.config is set: set them under provider.config"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			require.ElementsMatch(t, tc.want, legacyServiceSpecCreateWarnings(tc.spec))
		})
	}
}

//nolint:staticcheck // SA1019: the deprecated fields are under test
func Test_validateLegacyServiceSpecUpdate(t *testing.T) {
	config := func(raw string) kcmv1.StateManagementProviderConfig {
		return kcmv1.StateManagementProviderConfig{Config: &apiextv1.JSON{Raw: []byte(raw)}}
	}
	refs := []addoncontrollerv1beta1.TemplateResourceRef{{Identifier: "cm"}}

	for name, tc := range map[string]struct {
		oldSpec, newSpec kcmv1.ServiceSpec
		wantErr          string
	}{
		"no config: the change is folded": {
			oldSpec: kcmv1.ServiceSpec{Priority: 50},
			newSpec: kcmv1.ServiceSpec{Priority: 60},
		},
		"unrelated edit of an object that had both": {
			oldSpec: kcmv1.ServiceSpec{Provider: config(`{"priority":10}`), Priority: 50},
			newSpec: kcmv1.ServiceSpec{Provider: config(`{"priority":10}`), Priority: 50},
		},
		"the value provider.config holds": {
			oldSpec: kcmv1.ServiceSpec{Provider: config(`{"priority":50,"templateResourceRefs":[{"identifier":"cm","resource":{}}]}`)},
			newSpec: kcmv1.ServiceSpec{
				Provider:             config(`{"priority":50,"templateResourceRefs":[{"identifier":"cm","resource":{}}]}`),
				Priority:             50,
				TemplateResourceRefs: refs,
			},
		},
		"refs provider.config holds without the schema defaults": {
			oldSpec: kcmv1.ServiceSpec{Provider: config(`{"policyRefs":[{"kind":"ConfigMap","namespace":"ns","name":"cm"}]}`)},
			newSpec: kcmv1.ServiceSpec{
				Provider: config(`{"policyRefs":[{"kind":"ConfigMap","namespace":"ns","name":"cm"}]}`),
				PolicyRefs: []addoncontrollerv1beta1.PolicyRef{{
					Kind: "ConfigMap", Namespace: "ns", Name: "cm",
					DeploymentType: addoncontrollerv1beta1.DeploymentTypeRemote, Tier: 100,
				}},
			},
		},
		"refs provider.config holds differently": {
			oldSpec: kcmv1.ServiceSpec{Provider: config(`{"policyRefs":[{"kind":"ConfigMap","namespace":"ns","name":"cm"}]}`)},
			newSpec: kcmv1.ServiceSpec{
				Provider: config(`{"policyRefs":[{"kind":"ConfigMap","namespace":"ns","name":"cm"}]}`),
				PolicyRefs: []addoncontrollerv1beta1.PolicyRef{{
					Kind: "ConfigMap", Namespace: "ns", Name: "cm",
					DeploymentType: addoncontrollerv1beta1.DeploymentTypeLocal, Tier: 100,
				}},
			},
			wantErr: "the deprecated field policyRefs is ignored and differs from provider.config",
		},
		"a config of another shape holds none of the fields": {
			oldSpec: kcmv1.ServiceSpec{Provider: config(`{"priority":"high"}`)},
			newSpec: kcmv1.ServiceSpec{Provider: config(`{"priority":"high"}`), Priority: 50},
			wantErr: "the deprecated field priority is ignored and differs from provider.config",
		},
		"a value provider.config holds differently": {
			oldSpec: kcmv1.ServiceSpec{Provider: config(`{"priority":50}`)},
			newSpec: kcmv1.ServiceSpec{Provider: config(`{"priority":50}`), Priority: 60},
			wantErr: "the deprecated field priority is ignored and differs from provider.config",
		},
		"a value provider.config does not hold": {
			oldSpec: kcmv1.ServiceSpec{Provider: config(`{"priority":50}`)},
			newSpec: kcmv1.ServiceSpec{Provider: config(`{"priority":50}`), StopOnConflict: true},
			wantErr: "the deprecated field stopOnConflict is ignored and differs from provider.config",
		},
		"an empty config holds none of the fields": {
			oldSpec: kcmv1.ServiceSpec{Provider: config(`{}`)},
			newSpec: kcmv1.ServiceSpec{Provider: config(`{}`), Priority: 50},
			wantErr: "the deprecated field priority is ignored and differs from provider.config",
		},
		"a named provider without a config": {
			oldSpec: kcmv1.ServiceSpec{Provider: kcmv1.StateManagementProviderConfig{Name: "custom"}},
			newSpec: kcmv1.ServiceSpec{Provider: kcmv1.StateManagementProviderConfig{Name: "custom"}, SyncMode: "OneTime"},
			wantErr: "the deprecated field syncMode is ignored and differs from provider.config",
		},
		"back to the default is not a deprecated field": {
			oldSpec: kcmv1.ServiceSpec{Provider: config(`{"priority":50}`)},
			newSpec: kcmv1.ServiceSpec{Provider: config(`{"priority":50}`), Priority: 100},
		},
		"reload kept": {
			oldSpec: kcmv1.ServiceSpec{Reload: true},
			newSpec: kcmv1.ServiceSpec{Reload: true},
		},
		"reload introduced": {
			newSpec: kcmv1.ServiceSpec{Reload: true},
			wantErr: "the deprecated field reload is not supported",
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := validateLegacyServiceSpecUpdate(tc.oldSpec, tc.newSpec)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}
