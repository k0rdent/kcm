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

// Package sveltosconfig holds the Sveltos provider-config decoder shared by the Sveltos
// adapter (internal/controller/adapters/sveltos) and the serviceset package's provider-switch
// preflight (internal/serviceset), so the preflight can decode a candidate config exactly as
// the adapter will, without importing the adapter package: the adapter already imports
// internal/serviceset, and Go does not allow the reverse. This package depends on neither, so
// both can depend on it instead of the preflight duplicating the adapter's own decoding and
// risking drift.
package sveltosconfig

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	addoncontrollerv1beta1 "github.com/projectsveltos/addon-controller/api/v1beta1"
	libsveltosv1beta1 "github.com/projectsveltos/libsveltos/api/v1beta1"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/util/json"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
)

// ProfileConfig is the provider-specific configuration the Sveltos adapter accepts in
// [github.com/K0rdent/kcm/api/v1beta1.ServiceSetProviderConfig.Config]. It mirrors
// [github.com/projectsveltos/addon-controller/api/v1beta1.Spec] fields, plus a few additional
// ones, and is the adapter's only source of truth for what that raw JSON means - this package
// does not duplicate it, the adapter's buildProfileSpec uses this same type via [DecodeConfig].
type ProfileConfig struct {
	// Priority is the priority of the Profile.
	Priority *int32 `json:"priority,omitempty"`

	// MaxConsecutiveFailures defines how many install/upgrade attempts
	// sveltos will take before giving up. After this many consecutive failures,
	// the deployment will be considered failed, and Sveltos will stop retrying.
	MaxConsecutiveFailures *uint `json:"maxConsecutiveFailures,omitempty"`

	// DriftIgnore is a list of [github.com/projectsveltos/libsveltos/api/v1beta1.PatchSelector] to ignore
	// when checking for drift.
	DriftIgnore []libsveltosv1beta1.PatchSelector `json:"driftIgnore,omitempty"`

	StopMatchingBehavior string                                       `json:"stopMatchingBehavior,omitempty"`
	SyncMode             string                                       `json:"syncMode,omitempty"`
	TemplateResourceRefs []addoncontrollerv1beta1.TemplateResourceRef `json:"templateResourceRefs,omitempty"`
	PolicyRefs           []addoncontrollerv1beta1.PolicyRef           `json:"policyRefs,omitempty"`
	DriftExclusions      []libsveltosv1beta1.DriftExclusion           `json:"driftExclusions,omitempty"`
	Patches              []libsveltosv1beta1.Patch                    `json:"patches,omitempty"`
	PatchesFrom          []addoncontrollerv1beta1.ValueFrom           `json:"patchesFrom,omitempty"`
	ContinueOnError      bool                                         `json:"continueOnError,omitempty"`
	StopOnConflict       bool                                         `json:"stopOnConflict,omitempty"`
}

// DecodeConfig parses config the same way the Sveltos adapter's buildProfileSpec does - same
// type, same JSON decoder - so a decode failure (e.g. a string where MaxConsecutiveFailures
// expects a number) is caught identically wherever this is called from. Unlike
// buildProfileSpec, which treats a missing config as the distinct errEmptyConfig case, a nil
// config here decodes to the zero [ProfileConfig] with no error: callers such as the
// provider-switch preflight, for which an absent config is simply "use every default", can
// use the result directly instead of special-casing nil themselves.
func DecodeConfig(config *apiextv1.JSON) (*ProfileConfig, error) {
	params := new(ProfileConfig)
	if config == nil {
		return params, nil
	}
	if err := json.Unmarshal(config.Raw, params); err != nil {
		return nil, fmt.Errorf("failed to unmarshal raw config to profile configuration: %w", err)
	}
	return params, nil
}

// PriorityToTier converts a priority value to the Sveltos tier value a Profile or
// ClusterProfile accepts, failing for a priority Sveltos's own minimum tier of 1 cannot
// represent.
func PriorityToTier(priority int32) (int32, error) {
	const mini int32 = 1
	const maxi = math.MaxInt32 - mini

	if priority >= mini && priority <= maxi {
		return math.MaxInt32 - priority, nil
	}

	return 0, fmt.Errorf("invalid value %d, priority has to be between %d and %d", priority, mini, maxi)
}

// IsSveltosBacked reports whether provider is backed by the Sveltos adapter. The
// StateManagementProvider API carries no direct adapter-type marker to test instead:
// Spec.Adapter is a readiness reference to KCM's own deployment, not anything
// Sveltos-specific (see ensureStateManagementProvider in
// internal/controller/management_controller.go), and the provider's Name is just a
// user-assigned label - nothing stops a second, differently-named provider from also using
// the Sveltos adapter. Spec.ProvisionerCRDs is the one field that does identify it: only a
// Sveltos-backed provider declares an entry for the Sveltos addon-controller API group.
func IsSveltosBacked(provider *kcmv1.StateManagementProvider) bool {
	for _, crd := range provider.Spec.ProvisionerCRDs {
		if crd.Group == addoncontrollerv1beta1.GroupVersion.Group {
			return true
		}
	}
	return false
}

// validSyncModes and validStopMatchingBehaviors mirror the enum Sveltos's own CRD schema
// enforces on Profile/ClusterProfile's spec.syncMode and spec.stopMatchingBehavior (see
// bin/crd/sveltos-v1.18.0.yaml); buildProfileSpec copies ProfileConfig's corresponding string
// fields into those in-cluster objects unvalidated; mismatching this list means a bad value
// passes here but is only rejected once the replacement is actually created.
var (
	validSyncModes = []string{
		string(addoncontrollerv1beta1.SyncModeOneTime),
		string(addoncontrollerv1beta1.SyncModeContinuous),
		string(addoncontrollerv1beta1.SyncModeContinuousWithDriftDetection),
		string(addoncontrollerv1beta1.SyncModeDryRun),
	}
	// validPolicyRefKinds mirrors PolicyRef.Kind's own enum (see its +kubebuilder:validation:Enum
	// marker in addon-controller's api/v1beta1.Spec); unlike DeploymentType, this has no shared
	// package constants to reference.
	validPolicyRefKinds  = []string{"GitRepository", "OCIRepository", "Bucket", "ConfigMap", "Secret"}
	validDeploymentTypes = []string{
		string(addoncontrollerv1beta1.DeploymentTypeLocal),
		string(addoncontrollerv1beta1.DeploymentTypeRemote),
	}
	// validValueFromKinds mirrors ValueFrom.Kind's own enum, used by PatchesFrom.
	validValueFromKinds = []string{"ConfigMap", "Secret"}
)

// validateEnum fails if value is set but not among valid; an empty value is left to the
// in-cluster object's own kubebuilder default, so it is not an error here.
func validateEnum(value string, valid []string) error {
	if value == "" || slices.Contains(valid, value) {
		return nil
	}
	return fmt.Errorf("invalid value %q, must be one of %v", value, valid)
}

// remoteURLSchemes are the schemes Sveltos's own CRD schema accepts for a PolicyRef's
// RemoteURL.URL (pattern ^(https?|oci)://; see bin/crd/sveltos-v1.18.0.yaml).
var remoteURLSchemes = []string{"http://", "https://", "oci://"}

// validateRemoteURL fails if remoteURL is set but its URL is empty - required by Sveltos's own
// CRD schema - or does not start with a scheme that schema's pattern accepts.
func validateRemoteURL(remoteURL *addoncontrollerv1beta1.RemoteURL) error {
	if remoteURL == nil {
		return nil
	}
	if remoteURL.URL == "" {
		return errors.New("url is required when remoteURL is set")
	}
	for _, scheme := range remoteURLSchemes {
		if strings.HasPrefix(remoteURL.URL, scheme) {
			return nil
		}
	}
	return fmt.Errorf("invalid url %q, must start with one of %v", remoteURL.URL, remoteURLSchemes)
}

// ValidateConfig fails if config cannot be decoded the way the Sveltos adapter decodes it (see
// [DecodeConfig]), or carries a value [buildProfileSpec] would pass straight through to a
// field Sveltos's own CRD schema constrains - an explicit priority [PriorityToTier] would
// reject; a syncMode outside Sveltos's enum; a PolicyRefs entry with an invalid Kind,
// DeploymentType, Tier, Kind/RemoteURL combination, or a RemoteURL missing or malformed URL; a
// PatchesFrom entry with an invalid Kind or a missing Name; a Patches entry with a missing
// Patch; or a DriftExclusions entry with a nil Paths - since the adapter itself does not
// re-validate any of those before creating the replacement. An absent value in any of these is
// left to the adapter's own default, which is always valid, so that case is not an error here
// (except where the CRD schema itself requires the field, such as PatchesFrom's Name, Patches'
// Patch, or DriftExclusions' Paths - those are required regardless of whether anything else in
// the same entry is set). stopMatchingBehavior is deliberately not
// checked the same way: buildProfileSpec normalizes anything other than LeavePolicies to
// WithdrawPolicies rather than copying it through, so no value of that field can ever reach the
// replacement unvalidated.
func ValidateConfig(config *apiextv1.JSON) error {
	params, err := DecodeConfig(config)
	if err != nil {
		return err
	}

	if err := validateEnum(params.SyncMode, validSyncModes); err != nil {
		return fmt.Errorf("syncMode: %w", err)
	}
	for i, ref := range params.PolicyRefs {
		if err := validateEnum(ref.Kind, validPolicyRefKinds); err != nil {
			return fmt.Errorf("policyRefs[%d].kind: %w", i, err)
		}
		if err := validateEnum(string(ref.DeploymentType), validDeploymentTypes); err != nil {
			return fmt.Errorf("policyRefs[%d].deploymentType: %w", i, err)
		}
		// Sveltos's own CRD schema (an XValidation rule on PolicyRef) requires exactly one
		// of kind or remoteURL - never both, never neither.
		if (ref.RemoteURL != nil) == (ref.Kind != "") {
			return fmt.Errorf("policyRefs[%d]: exactly one of kind or remoteURL must be set", i)
		}
		if err := validateRemoteURL(ref.RemoteURL); err != nil {
			return fmt.Errorf("policyRefs[%d].remoteURL: %w", i, err)
		}
		// Sveltos's own CRD schema constrains policyRefs[].tier to a minimum of 1 (same
		// minimum PriorityToTier enforces for the Profile's own top-level tier); 0 is left
		// to the field's own kubebuilder default (100), since Tier's omitempty tag means a
		// literal 0 here is indistinguishable from absent.
		if ref.Tier != 0 && ref.Tier < 1 {
			return fmt.Errorf("policyRefs[%d].tier: invalid value %d, must be at least 1", i, ref.Tier)
		}
	}
	for i, ref := range params.PatchesFrom {
		if err := validateEnum(ref.Kind, validValueFromKinds); err != nil {
			return fmt.Errorf("patchesFrom[%d].kind: %w", i, err)
		}
		// Required by Sveltos's own CRD schema (patchesFrom[].name, minLength 1), unlike
		// PolicyRefs' Name, which RemoteURL can stand in for.
		if ref.Name == "" {
			return fmt.Errorf("patchesFrom[%d].name is required", i)
		}
	}
	for i, patch := range params.Patches {
		// Required by Sveltos's own CRD schema (patches[].patch).
		if patch.Patch == "" {
			return fmt.Errorf("patches[%d].patch is required", i)
		}
	}

	for i, exclusion := range params.DriftExclusions {
		if exclusion.Paths == nil {
			return fmt.Errorf("driftExclusions[%d].paths is required", i)
		}
	}

	if params.Priority == nil {
		return nil
	}
	_, err = PriorityToTier(*params.Priority)
	return err
}
