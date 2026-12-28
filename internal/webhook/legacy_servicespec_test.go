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

	"github.com/stretchr/testify/require"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
)

//nolint:staticcheck // SA1019: the deprecated fields are under test
func Test_legacyServiceSpecWarnings(t *testing.T) {
	config := func(raw string) kcmv1.StateManagementProviderConfig {
		return kcmv1.StateManagementProviderConfig{Config: &apiextv1.JSON{Raw: []byte(raw)}}
	}
	folded := map[string]string{kcmv2.ProviderConfigFromDeprecatedFieldsAnnotation: "true"}

	for name, tc := range map[string]struct {
		annotations map[string]string
		spec        kcmv1.ServiceSpec
		want        []string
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
		"fields on top of the config conversion made": {
			annotations: folded,
			spec:        kcmv1.ServiceSpec{Provider: config(`{"extra":true}`), Priority: 50},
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
		"fields next to a provider name, whatever the mark": {
			annotations: folded,
			spec:        kcmv1.ServiceSpec{Provider: kcmv1.StateManagementProviderConfig{Name: "custom"}, ContinueOnError: true},
			want:        []string{"the deprecated fields continueOnError are ignored because provider.name or provider.config is set: set them under provider.config"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			require.ElementsMatch(t, tc.want, legacyServiceSpecWarnings(tc.annotations, tc.spec))
		})
	}
}
