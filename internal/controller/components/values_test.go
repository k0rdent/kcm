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
	"encoding/json"
	"maps"
	"os"
	"testing"

	helmcontrollerv2 "github.com/fluxcd/helm-controller/api/v2"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chartutil"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kubeutil "github.com/K0rdent/kcm/internal/util/kube"
)

func Test_processRegionalComponentValues(t *testing.T) {
	const (
		certManagerComponentName  = "cert-manager"
		capiOperatorComponentName = "cluster-api-operator"
		veleroComponentName       = "velero"
		telemetryComponentName    = "telemetry"

		registryCertSecretName = "registry-cert-secret"
	)

	tests := []struct {
		name           string
		currentValues  chartutil.Values
		opts           ReconcileComponentsOpts
		expectedResult map[string]any
	}{
		{
			name:          "no values provided, cert manager is not yet installed",
			currentValues: chartutil.Values{},
			opts:          ReconcileComponentsOpts{CertManagerInstalled: false},
			expectedResult: map[string]any{
				certManagerComponentName:  map[string]any{},
				capiOperatorComponentName: map[string]any{},
				veleroComponentName:       map[string]any{},
				telemetryComponentName:    map[string]any{},
			},
		},
		{
			name:          "no values provided, cert manager is installed: should enable subcomponents",
			currentValues: chartutil.Values{},
			opts:          ReconcileComponentsOpts{CertManagerInstalled: true},
			expectedResult: map[string]any{
				certManagerComponentName: map[string]any{},
				telemetryComponentName:   map[string]any{},
				capiOperatorComponentName: map[string]any{
					"enabled": true,
				},
				veleroComponentName: map[string]any{
					"enabled": true,
				},
			},
		},
		{
			name: "velero is explicitly disabled, cert manager is installed: should enable subcomponents except velero",
			currentValues: chartutil.Values{
				veleroComponentName: map[string]any{
					"enabled": false,
				},
			},
			opts: ReconcileComponentsOpts{CertManagerInstalled: true},
			expectedResult: map[string]any{
				certManagerComponentName: map[string]any{},
				telemetryComponentName:   map[string]any{},
				capiOperatorComponentName: map[string]any{
					"enabled": true,
				},
				veleroComponentName: map[string]any{
					"enabled": false,
				},
			},
		},
		{
			name: "ensure telemetry is set as it was provided",
			currentValues: chartutil.Values{
				telemetryComponentName: map[string]any{
					"mode":     "disabled",
					"interval": "1h",
				},
			},
			opts: ReconcileComponentsOpts{CertManagerInstalled: true},
			expectedResult: map[string]any{
				certManagerComponentName: map[string]any{},
				telemetryComponentName: map[string]any{
					"mode":     "disabled",
					"interval": "1h",
				},
				capiOperatorComponentName: map[string]any{
					"enabled": true,
				},
				veleroComponentName: map[string]any{
					"enabled": true,
				},
			},
		},
		{
			name: "capi operator is explicitly disabled, cert manager is installed: should enable subcomponents except capi operator",
			currentValues: chartutil.Values{
				capiOperatorComponentName: map[string]any{
					"enabled": false,
				},
				veleroComponentName: map[string]any{
					"labels": map[string]any{
						"testKey": "testValue",
					},
				},
			},
			opts: ReconcileComponentsOpts{CertManagerInstalled: true},
			expectedResult: map[string]any{
				certManagerComponentName: map[string]any{},
				telemetryComponentName:   map[string]any{},
				capiOperatorComponentName: map[string]any{
					"enabled": false,
				},
				veleroComponentName: map[string]any{
					"enabled": true,
					"labels": map[string]any{
						"testKey": "testValue",
					},
				},
			},
		},
		{
			name:          "registry cert secret is configured: should add registry cert volume mount",
			currentValues: chartutil.Values{},
			opts:          ReconcileComponentsOpts{CertManagerInstalled: true, RegistryCertSecretName: registryCertSecretName},
			expectedResult: map[string]any{
				certManagerComponentName: map[string]any{},
				telemetryComponentName:   map[string]any{},
				capiOperatorComponentName: map[string]any{
					"enabled": true,
					"volumeMounts": map[string]any{
						"manager": []any{
							map[string]any{
								"mountPath": "/tmp/k8s-webhook-server/serving-certs",
								"name":      "cert",
							},
							map[string]any{
								"mountPath": "/etc/ssl/certs/registry-ca.pem",
								"name":      "registry-cert",
								"subPath":   "registry-ca.pem",
							},
						},
					},
					"volumes": []any{
						map[string]any{
							"name": "cert",
							"secret": map[string]any{
								"defaultMode": 420,
								"secretName":  "capi-operator-webhook-service-cert",
							},
						},
						map[string]any{
							"name": "registry-cert",
							"secret": map[string]any{
								"defaultMode": 420,
								"secretName":  registryCertSecretName,
								"items": []any{
									map[string]any{
										"key":  "ca.crt",
										"path": "registry-ca.pem",
									},
								},
							},
						},
					},
				},
				veleroComponentName: map[string]any{
					"enabled": true,
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := processRegionalComponentValues(t.Context(), tt.currentValues, tt.opts)
			require.NoError(t, err)
			require.Equal(t, tt.expectedResult, result)
		})
	}
}

func Test_getComponentValues_CoreKCMProcessesOnlyNestedRegionalValues(t *testing.T) {
	tests := []struct {
		name         string
		legacyValues map[string]any
		regional     map[string]any
		wantRegional map[string]any
	}{
		{
			name: "ignores legacy top-level component values",
			legacyValues: map[string]any{
				"cert-manager":         map[string]any{"source": "legacy"},
				"cluster-api-operator": map[string]any{"enabled": false, "source": "legacy"},
				"telemetry":            map[string]any{"mode": "disabled"},
				"velero":               map[string]any{"enabled": false, "source": "legacy"},
			},
			wantRegional: map[string]any{
				"cert-manager":         map[string]any{},
				"cluster-api-operator": map[string]any{"enabled": true},
				"telemetry":            map[string]any{},
				"velero":               map[string]any{"enabled": true},
			},
		},
		{
			name: "processes nested regional values",
			legacyValues: map[string]any{
				"cert-manager":         map[string]any{"source": "legacy"},
				"cluster-api-operator": map[string]any{"enabled": true, "source": "legacy"},
				"telemetry":            map[string]any{"mode": "disabled"},
				"velero":               map[string]any{"enabled": false, "source": "legacy"},
			},
			regional: map[string]any{
				"cluster-api-operator": map[string]any{"enabled": false, "source": "regional"},
				"telemetry":            map[string]any{"mode": "online"},
			},
			wantRegional: map[string]any{
				"cert-manager":         map[string]any{},
				"cluster-api-operator": map[string]any{"enabled": false, "source": "regional"},
				"telemetry":            map[string]any{"mode": "online"},
				"velero":               map[string]any{"enabled": true},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configValues := maps.Clone(tt.legacyValues)
			if tt.regional != nil {
				configValues["regional"] = tt.regional
			}
			raw, err := json.Marshal(configValues)
			require.NoError(t, err)

			componentValues, err := getComponentValues(
				t.Context(),
				kcmv1.CoreKCMName,
				&apiextv1.JSON{Raw: raw},
				ReconcileComponentsOpts{CertManagerInstalled: true},
			)
			require.NoError(t, err)

			values := make(map[string]any)
			require.NoError(t, json.Unmarshal(componentValues.Raw, &values))
			for component, want := range tt.legacyValues {
				require.Equal(t, want, values[component])
			}
			require.Equal(t, tt.wantRegional, values["regional"])
		})
	}
}

// The conversion webhook follows cert-manager, not the admission webhook the user can turn off.
func Test_getComponentValues_CoreKCMWebhooks(t *testing.T) {
	enabled, disabled := map[string]any{"enabled": true}, map[string]any{"enabled": false}

	for name, tc := range map[string]struct {
		config                        string
		certManagerInstalled          bool
		conversion                    *bool
		wantAdmission, wantConversion any
	}{
		"cert-manager is not ready, nothing to keep: neither": {config: `{}`},
		"cert-manager is not ready on an installation: the conversion is off": {
			config: `{}`, conversion: new(false), wantConversion: disabled,
		},
		"cert-manager check fails later: the conversion stays": {
			config: `{}`, conversion: new(true), wantConversion: enabled,
		},
		"cert-manager is ready: both": {
			config: `{}`, certManagerInstalled: true,
			wantAdmission: enabled, wantConversion: enabled,
		},
		"admission turned off: the conversion stays": {
			config: `{"admissionWebhook":{"enabled":false}}`, certManagerInstalled: true,
			wantAdmission: disabled, wantConversion: enabled,
		},
	} {
		t.Run(name, func(t *testing.T) {
			componentValues, err := getComponentValues(
				t.Context(),
				kcmv1.CoreKCMName,
				&apiextv1.JSON{Raw: []byte(tc.config)},
				ReconcileComponentsOpts{CertManagerInstalled: tc.certManagerInstalled, conversionWebhook: tc.conversion},
			)
			require.NoError(t, err)

			values := make(map[string]any)
			require.NoError(t, json.Unmarshal(componentValues.Raw, &values))
			require.Equal(t, tc.wantAdmission, values["admissionWebhook"])
			require.Equal(t, tc.wantConversion, values["conversionWebhook"])
		})
	}
}

func Test_getComponentValues_EnableProvidersReload(t *testing.T) {
	tests := []struct {
		name                           string
		setEnv                         bool
		enableProvidersReloadEnvValue  string
		expectGlobal                   bool
		expectEnableProvidersReload    bool
		expectEnableProvidersReloadKey bool
	}{
		{
			name:                           "enableProvidersReload is true when env var is true",
			setEnv:                         true,
			enableProvidersReloadEnvValue:  "true",
			expectGlobal:                   true,
			expectEnableProvidersReload:    true,
			expectEnableProvidersReloadKey: true,
		},
		{
			name:                           "enableProvidersReload is false when env var is false",
			setEnv:                         true,
			enableProvidersReloadEnvValue:  "false",
			expectGlobal:                   true,
			expectEnableProvidersReload:    false,
			expectEnableProvidersReloadKey: true,
		},
		{
			name:         "enableProvidersReload is omitted when env var is not set",
			setEnv:       false,
			expectGlobal: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.setEnv {
				t.Setenv(kubeutil.EnableProvidersReloadEnvName, tt.enableProvidersReloadEnvValue)
				t.Cleanup(func() { _ = os.Unsetenv(kubeutil.EnableProvidersReloadEnvName) })
			}

			componentValues, err := getComponentValues(
				t.Context(),
				kcmv1.CoreCAPIName,
				nil,
				ReconcileComponentsOpts{},
			)
			require.NoError(t, err)

			values := make(map[string]any)
			require.NoError(t, json.Unmarshal(componentValues.Raw, &values))

			globalRaw, globalExists := values["global"]
			require.Equal(t, tt.expectGlobal, globalExists)
			if !tt.expectGlobal {
				return
			}

			global, ok := globalRaw.(map[string]any)
			require.True(t, ok)

			if !tt.expectEnableProvidersReloadKey {
				_, exists := global["enableProvidersReload"]
				require.False(t, exists)
				return
			}

			enableProvidersReload, ok := global["enableProvidersReload"].(bool)
			require.True(t, ok)
			require.Equal(t, tt.expectEnableProvidersReload, enableProvidersReload)
		})
	}
}

func Test_getComponentValues_ProviderSveltosReloadAndImagePatch(t *testing.T) {
	tests := []struct {
		name                string
		envValue            *string
		imagePullSecretName *string
		wantImagePatch      bool
		wantReloader        *string
	}{
		{
			name:                "sets only image patch when image pull secret is configured",
			imagePullSecretName: new("registry-secret"),
			wantImagePatch:      true,
		},
		{
			name:         "sets reloader patch to true when enable providers reload is true",
			envValue:     new("true"),
			wantReloader: new("true"),
		},
		{
			name:         "sets reloader patch to false when enable providers reload is false",
			envValue:     new("false"),
			wantReloader: new("false"),
		},
		{
			name:                "sets both image patch and reloader patch when both options are configured",
			envValue:            new("true"),
			imagePullSecretName: new("registry-secret"),
			wantImagePatch:      true,
			wantReloader:        new("true"),
		},
		{
			name:                "sets image patch and explicit false reloader patch",
			envValue:            new("false"),
			imagePullSecretName: new("registry-secret"),
			wantImagePatch:      true,
			wantReloader:        new("false"),
		},
	}

	//nolint:govet // shadow does not make sense here
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envValue != nil {
				t.Setenv(kubeutil.EnableProvidersReloadEnvName, *tt.envValue)
				t.Cleanup(func() { _ = os.Unsetenv(kubeutil.EnableProvidersReloadEnvName) })
			}

			componentValues, err := getComponentValues(
				t.Context(),
				kcmv1.ProviderSveltosName,
				nil,
				ReconcileComponentsOpts{ImagePullSecretName: tt.imagePullSecretName},
			)
			require.NoError(t, err)

			values := make(map[string]any)
			require.NoError(t, json.Unmarshal(componentValues.Raw, &values))

			projectsveltosRaw, ok := values["projectsveltos"]
			require.True(t, ok)
			projectsveltos, ok := projectsveltosRaw.(map[string]any)
			require.True(t, ok)

			getNestedValue := func(root map[string]any, keys ...string) (any, bool) {
				current := any(root)
				for _, key := range keys {
					currentMap, ok := current.(map[string]any)
					if !ok {
						return nil, false
					}

					var exists bool
					current, exists = currentMap[key]
					if !exists {
						return nil, false
					}
				}

				return current, true
			}

			patchesConfigured := tt.wantImagePatch || tt.wantReloader != nil

			addonControllerRaw, hasAddonController := projectsveltos["addonController"]
			if patchesConfigured {
				require.True(t, hasAddonController)
			} else {
				require.False(t, hasAddonController)
			}

			var addonController map[string]any
			if hasAddonController {
				addonController, ok = addonControllerRaw.(map[string]any)
				require.True(t, ok)
			}

			assertPatchData := func(data map[string]any) {
				imagePatchRaw, hasImagePatch := data["image-patch"]
				if tt.wantImagePatch {
					require.True(t, hasImagePatch)
					imagePatch, ok := imagePatchRaw.(string)
					require.True(t, ok)
					require.Contains(t, imagePatch, "patch: |-")
					require.NotContains(t, imagePatch, "target:")
					require.Contains(t, imagePatch, "path: /spec/template/spec/imagePullSecrets")
					require.Contains(t, imagePatch, *tt.imagePullSecretName)
				} else {
					require.False(t, hasImagePatch)
				}

				reloaderPatchRaw, hasReloaderPatch := data["reloader-annotation-patch"]
				if tt.wantReloader == nil {
					require.False(t, hasReloaderPatch)
					return
				}

				require.True(t, hasReloaderPatch)
				reloaderPatch, ok := reloaderPatchRaw.(string)
				require.True(t, ok)
				require.Contains(t, reloaderPatch, "patch: |-")
				require.NotContains(t, reloaderPatch, "target:")
				require.Contains(t, reloaderPatch, "kind: Deployment")
				require.Contains(t, reloaderPatch, "reloader.stakater.com/auto")
				require.Contains(t, reloaderPatch, "\""+*tt.wantReloader+"\"")
			}

			if tt.wantReloader != nil {
				expectedAnnotationValue := *tt.wantReloader
				annotationPaths := [][]string{
					{"addonController", "annotations"},
					{"accessManager", "manager", "annotations"},
					{"accessManager", "annotations"},
					{"scManager", "annotations"},
					{"hcManager", "annotations"},
					{"eventManager", "annotations"},
					{"shardController", "annotations"},
					{"techsupportController", "annotations"},
					{"mcpServer", "annotations"},
				}

				for _, path := range annotationPaths {
					annotationMapRaw, found := getNestedValue(projectsveltos, path...)
					require.True(t, found, "missing annotations at path: %v", path)

					annotationMap, ok := annotationMapRaw.(map[string]any)
					require.True(t, ok)

					autoAnnotationRaw, ok := annotationMap["reloader.stakater.com/auto"]
					require.True(t, ok)

					autoAnnotationValue, ok := autoAnnotationRaw.(string)
					require.True(t, ok)
					require.Equal(t, expectedAnnotationValue, autoAnnotationValue)
				}
			} else if hasAddonController {
				_, hasAddonControllerAnnotations := addonController["annotations"]
				require.False(t, hasAddonControllerAnnotations)
			}

			classifierManagerRaw, hasClassifierManager := projectsveltos["classifierManager"]
			if !patchesConfigured {
				require.False(t, hasClassifierManager)
				return
			}

			require.True(t, hasClassifierManager)
			classifierManager, ok := classifierManagerRaw.(map[string]any)
			require.True(t, ok)

			if tt.wantReloader != nil {
				classifierAnnotationsRaw, ok := classifierManager["annotations"]
				require.True(t, ok)
				classifierAnnotations, ok := classifierAnnotationsRaw.(map[string]any)
				require.True(t, ok)
				autoAnnotationRaw, ok := classifierAnnotations["reloader.stakater.com/auto"]
				require.True(t, ok)
				autoAnnotationValue, ok := autoAnnotationRaw.(string)
				require.True(t, ok)
				require.Equal(t, *tt.wantReloader, autoAnnotationValue)
			} else {
				_, hasClassifierAnnotations := classifierManager["annotations"]
				require.False(t, hasClassifierAnnotations)
			}

			agentPatchConfigMapRaw, ok := classifierManager["agentPatchConfigMap"]
			require.True(t, ok)
			agentPatchConfigMap, ok := agentPatchConfigMapRaw.(map[string]any)
			require.True(t, ok)

			agentPatchDataRaw, ok := agentPatchConfigMap["data"]
			require.True(t, ok)
			agentPatchData, ok := agentPatchDataRaw.(map[string]any)
			require.True(t, ok)
			assertPatchData(agentPatchData)

			driftDetectionManagerPatchConfigMapRaw, ok := addonController["driftDetectionManagerPatchConfigMap"]
			require.True(t, ok)
			driftDetectionManagerPatchConfigMap, ok := driftDetectionManagerPatchConfigMapRaw.(map[string]any)
			require.True(t, ok)

			driftDetectionManagerPatchDataRaw, ok := driftDetectionManagerPatchConfigMap["data"]
			require.True(t, ok)
			driftDetectionManagerPatchData, ok := driftDetectionManagerPatchDataRaw.(map[string]any)
			require.True(t, ok)
			assertPatchData(driftDetectionManagerPatchData)
		})
	}
}

func Test_getComponentValues_ImagePullSecretGlobal(t *testing.T) {
	tests := []struct {
		name                 string
		imagePullSecretName  *string
		expectGlobal         bool
		expectImagePullKey   bool
		expectImagePullEmpty bool
	}{
		{
			name:         "no global imagePullSecrets when image pull secret is nil (never configured)",
			expectGlobal: false,
		},
		{
			name:                 "empty global imagePullSecrets when image pull secret is empty string (cleared)",
			imagePullSecretName:  new(""), // empty
			expectGlobal:         true,
			expectImagePullKey:   true,
			expectImagePullEmpty: true,
		},
		{
			name:                "global imagePullSecrets populated when image pull secret is set to a name",
			imagePullSecretName: new("my-secret"),
			expectGlobal:        true,
			expectImagePullKey:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			componentValues, err := getComponentValues(
				t.Context(),
				kcmv1.CoreCAPIName,
				nil,
				ReconcileComponentsOpts{ImagePullSecretName: tt.imagePullSecretName},
			)
			require.NoError(t, err)

			values := make(map[string]any)
			require.NoError(t, json.Unmarshal(componentValues.Raw, &values))

			globalRaw, globalExists := values["global"]
			require.Equal(t, tt.expectGlobal, globalExists)
			if !tt.expectGlobal {
				return
			}

			global, ok := globalRaw.(map[string]any)
			require.True(t, ok)

			imagePullSecretsRaw, hasKey := global["imagePullSecrets"]
			require.Equal(t, tt.expectImagePullKey, hasKey)
			if !tt.expectImagePullKey {
				return
			}

			imagePullSecrets, ok := imagePullSecretsRaw.([]any)
			require.True(t, ok)
			if tt.expectImagePullEmpty {
				require.Empty(t, imagePullSecrets)
			} else {
				require.Len(t, imagePullSecrets, 1)
				entry, ok := imagePullSecrets[0].(map[string]any)
				require.True(t, ok)
				require.Equal(t, *tt.imagePullSecretName, entry["name"])
			}
		})
	}
}

func Test_getComponentValues_EnableInPlaceUpdates(t *testing.T) {
	tests := []struct {
		name                 string
		componentName        string
		enableInPlaceUpdates bool
		expectEnabled        bool
	}{
		{
			name:          "enableInPlaceUpdates is omitted when in-place updates are disabled",
			componentName: kcmv1.CoreCAPIName,
		},
		{
			name:                 "enableInPlaceUpdates is set for the core provider when in-place updates are enabled",
			componentName:        kcmv1.CoreCAPIName,
			enableInPlaceUpdates: true,
			expectEnabled:        true,
		},
		{
			name:                 "enableInPlaceUpdates is set for other providers when in-place updates are enabled",
			componentName:        "cluster-api-provider-k0sproject-k0smotron",
			enableInPlaceUpdates: true,
			expectEnabled:        true,
		},
		{
			name:                 "enableInPlaceUpdates is omitted for sveltos",
			componentName:        kcmv1.ProviderSveltosName,
			enableInPlaceUpdates: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			componentValues, err := getComponentValues(
				t.Context(),
				tt.componentName,
				nil,
				ReconcileComponentsOpts{EnableInPlaceUpdates: tt.enableInPlaceUpdates},
			)
			require.NoError(t, err)

			values := make(map[string]any)
			if componentValues != nil {
				require.NoError(t, json.Unmarshal(componentValues.Raw, &values))
			}

			var global map[string]any
			if globalRaw, ok := values["global"]; ok {
				global, ok = globalRaw.(map[string]any)
				require.True(t, ok)
			}

			enabled, exists := global["enableInPlaceUpdates"]
			require.Equal(t, tt.expectEnabled, exists)
			if tt.expectEnabled {
				require.Equal(t, true, enabled)
			}
		})
	}
}

func Test_getComponentValues_EnableInPlaceVersionWithDeleteFirst(t *testing.T) {
	tests := []struct {
		name          string
		componentName string
		enable        bool
		expectEnabled bool
	}{
		{
			name:          "enableInPlaceVersionWithDeleteFirst is omitted when disabled",
			componentName: "cluster-api-provider-k0sproject-k0smotron",
		},
		{
			name:          "enableInPlaceVersionWithDeleteFirst is set for providers when enabled",
			componentName: "cluster-api-provider-k0sproject-k0smotron",
			enable:        true,
			expectEnabled: true,
		},
		{
			name:          "enableInPlaceVersionWithDeleteFirst is omitted for sveltos",
			componentName: kcmv1.ProviderSveltosName,
			enable:        true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			componentValues, err := getComponentValues(
				t.Context(),
				tt.componentName,
				nil,
				ReconcileComponentsOpts{EnableInPlaceVersionWithDeleteFirst: tt.enable},
			)
			require.NoError(t, err)

			values := make(map[string]any)
			if componentValues != nil {
				require.NoError(t, json.Unmarshal(componentValues.Raw, &values))
			}

			var global map[string]any
			if globalRaw, ok := values["global"]; ok {
				global, ok = globalRaw.(map[string]any)
				require.True(t, ok)
			}

			enabled, exists := global["enableInPlaceVersionWithDeleteFirst"]
			require.Equal(t, tt.expectEnabled, exists)
			if tt.expectEnabled {
				require.Equal(t, true, enabled)
			}
		})
	}
}

func Test_getComponentValues_GlobalValues(t *testing.T) {
	tests := []struct {
		name                 string
		componentName        string
		config               string
		globalValues         string
		globalRegistry       string
		imagePullSecretName  *string
		enableInPlaceUpdates bool
		wantGlobal           map[string]any
		wantErr              bool
	}{
		{
			name:          "no global section when the global values are unset",
			componentName: kcmv1.CoreCAPIName,
		},
		{
			name:          "global values are merged into the core component values",
			componentName: kcmv1.CoreCAPIName,
			globalValues:  `{"fips":true}`,
			wantGlobal:    map[string]any{"fips": true},
		},
		{
			name:          "global values are merged into the provider values",
			componentName: "cluster-api-provider-k0sproject-k0smotron",
			globalValues:  `{"fips":true}`,
			wantGlobal:    map[string]any{"fips": true},
		},
		{
			name:          "global values are merged into the sveltos values",
			componentName: kcmv1.ProviderSveltosName,
			globalValues:  `{"fips":true}`,
			wantGlobal:    map[string]any{"fips": true},
		},
		{
			name:          "the component config takes precedence over the global values",
			componentName: "cluster-api-provider-k0sproject-k0smotron",
			config:        `{"global":{"fips":false}}`,
			globalValues:  `{"fips":true}`,
			wantGlobal:    map[string]any{"fips": false},
		},
		{
			name:          "nested global values are merged deeply with the component config",
			componentName: kcmv1.CoreCAPIName,
			config:        `{"global":{"proxy":{"secretName":"from-config"}}}`,
			globalValues:  `{"proxy":{"secretName":"from-global-values","noProxy":"localhost"},"fips":true}`,
			wantGlobal: map[string]any{
				"proxy": map[string]any{"secretName": "from-config", "noProxy": "localhost"},
				"fips":  true,
			},
		},
		{
			name:           "the controller flags take precedence over the global values",
			componentName:  kcmv1.CoreCAPIName,
			globalValues:   `{"registry":"from-global-values"}`,
			globalRegistry: "from-flag",
			wantGlobal:     map[string]any{"registry": "from-flag"},
		},
		{
			name:                "the controller image pull secret takes precedence over the global values",
			componentName:       "cluster-api-provider-k0sproject-k0smotron",
			globalValues:        `{"imagePullSecrets":[{"name":"from-global-values"}]}`,
			imagePullSecretName: new("from-flag"),
			wantGlobal:          map[string]any{"imagePullSecrets": []any{map[string]any{"name": "from-flag"}}},
		},
		{
			name:                 "the controller feature gates take precedence over the global values",
			componentName:        "cluster-api-provider-k0sproject-k0smotron",
			globalValues:         `{"enableInPlaceUpdates":false}`,
			enableInPlaceUpdates: true,
			wantGlobal:           map[string]any{"enableInPlaceUpdates": true},
		},
		{
			name:           "the component config takes precedence over the controller flags and the global values",
			componentName:  kcmv1.CoreCAPIName,
			config:         `{"global":{"registry":"from-config"}}`,
			globalValues:   `{"registry":"from-global-values"}`,
			globalRegistry: "from-flag",
			wantGlobal:     map[string]any{"registry": "from-config"},
		},
		{
			name:           "the global values and the controller flags are merged",
			componentName:  kcmv1.CoreCAPIName,
			globalValues:   `{"fips":true}`,
			globalRegistry: "from-flag",
			wantGlobal:     map[string]any{"registry": "from-flag", "fips": true},
		},
		{
			name:           "the controller flags take precedence over the global values for sveltos, other global values are kept",
			componentName:  kcmv1.ProviderSveltosName,
			globalValues:   `{"registry":"from-global-values","fips":true}`,
			globalRegistry: "from-flag",
			wantGlobal:     map[string]any{"registry": "from-flag", "fips": true},
		},
		{
			name:          "the sveltos config takes precedence over the global values",
			componentName: kcmv1.ProviderSveltosName,
			config:        `{"global":{"fips":false}}`,
			globalValues:  `{"fips":true}`,
			wantGlobal:    map[string]any{"fips": false},
		},
		{
			name:          "a null global value is kept when nothing else sets the key",
			componentName: kcmv1.CoreCAPIName,
			globalValues:  `{"fips":null}`,
			wantGlobal:    map[string]any{"fips": nil},
		},
		{
			name:           "a null global value does not remove a value set by the controller flags",
			componentName:  kcmv1.CoreCAPIName,
			globalValues:   `{"registry":null}`,
			globalRegistry: "from-flag",
			wantGlobal:     map[string]any{"registry": "from-flag"},
		},
		{
			name:          "a null in the component config removes the global value",
			componentName: "cluster-api-provider-k0sproject-k0smotron",
			config:        `{"global":{"fips":null}}`,
			globalValues:  `{"fips":true,"logLevel":"debug"}`,
			wantGlobal:    map[string]any{"logLevel": "debug"},
		},
		{
			name:           "a null in the component config removes the value of both the controller flags and the global values",
			componentName:  kcmv1.CoreCAPIName,
			config:         `{"global":{"registry":null}}`,
			globalValues:   `{"registry":"from-global-values"}`,
			globalRegistry: "from-flag",
			wantGlobal:     map[string]any{},
		},
		{
			name:          "global values that are not an object are rejected",
			componentName: kcmv1.CoreCAPIName,
			globalValues:  `["fips"]`,
			wantErr:       true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var config *apiextv1.JSON
			if tt.config != "" {
				config = &apiextv1.JSON{Raw: []byte(tt.config)}
			}

			opts := ReconcileComponentsOpts{
				GlobalRegistry:       tt.globalRegistry,
				ImagePullSecretName:  tt.imagePullSecretName,
				EnableInPlaceUpdates: tt.enableInPlaceUpdates,
			}
			if tt.globalValues != "" {
				opts.GlobalValues = &apiextv1.JSON{Raw: []byte(tt.globalValues)}
			}

			componentValues, err := getComponentValues(t.Context(), tt.componentName, config, opts)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)

			values := make(map[string]any)
			require.NoError(t, json.Unmarshal(componentValues.Raw, &values))

			global, exists := values["global"]
			if tt.wantGlobal == nil {
				require.False(t, exists)
				return
			}
			require.Equal(t, tt.wantGlobal, global)
		})
	}
}

func Test_currentConversionWebhook(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, helmcontrollerv2.AddToScheme(scheme))
	key := client.ObjectKey{Namespace: "kcm-system", Name: "kcm"}

	for name, tc := range map[string]struct {
		values *string
		want   *bool
	}{
		"no HelmRelease: off":                 {want: new(false)},
		"enabled before: stays on":            {values: new(`{"enableProvidersReload":true,"conversionWebhook":{"enabled":true}}`), want: new(true)},
		"turned off before: stays off":        {values: new(`{"conversionWebhook":{"enabled":false}}`), want: new(false)},
		"a release without the value: unset":  {values: new(`{"admissionWebhook":{"enabled":false}}`)},
		"a release without any values: unset": {values: new(``)},
	} {
		t.Run(name, func(t *testing.T) {
			builder := fake.NewClientBuilder().WithScheme(scheme)
			if tc.values != nil {
				hr := &helmcontrollerv2.HelmRelease{Namespace: key.Namespace, Name: key.Name}
				if *tc.values != "" {
					hr.Spec.Values = &apiextv1.JSON{Raw: []byte(*tc.values)}
				}
				builder = builder.WithObjects(hr)
			}
			require.Equal(t, tc.want, currentConversionWebhook(t.Context(), builder.Build(), key))
		})
	}
}
