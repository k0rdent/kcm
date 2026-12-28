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

package controller

import (
	"testing"

	helmcontrollerv2 "github.com/fluxcd/helm-controller/api/v2"
	fluxmeta "github.com/fluxcd/pkg/apis/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
	"github.com/K0rdent/kcm/internal/helm"
	conditionsutil "github.com/K0rdent/kcm/internal/util/conditions"
	testscheme "github.com/K0rdent/kcm/test/scheme"
)

func Test_getHelmReleaseReconcileOpts_disableWait(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		installDisableWait bool
		upgradeDisableWait bool
	}{
		"wait on install and upgrade (the default)": {},
		"no wait on install and upgrade":            {installDisableWait: true, upgradeDisableWait: true},
		"no wait on install only":                   {installDisableWait: true},
		"no wait on upgrade only":                   {upgradeDisableWait: true},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := &ClusterDeploymentReconciler{
				HelmDisableWait: helm.DisableWait{Install: tc.installDisableWait, Upgrade: tc.upgradeDisableWait},
			}
			scope := &clusterScope{cd: &kcmv2.ClusterDeployment{Name: "cd", Namespace: "ns"}}

			opts, err := r.getHelmReleaseReconcileOpts(&kcmv1.ClusterTemplate{}, scope)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			// always set, also when false: nil would leave a value an earlier setting wrote
			want := helm.DisableWait{Install: tc.installDisableWait, Upgrade: tc.upgradeDisableWait}
			if opts.DisableWait == nil || *opts.DisableWait != want {
				t.Errorf("DisableWait = %+v, want %+v", opts.DisableWait, want)
			}
			// the rest of spec.install and spec.upgrade stays Flux's
			if opts.Install != nil || opts.Upgrade != nil {
				t.Errorf("Install = %+v, Upgrade = %+v, want both nil", opts.Install, opts.Upgrade)
			}
		})
	}
}

// the default leaves a HelmRelease's spec as it was, and turning the option off clears it where it was on
func Test_getHelmReleaseReconcileOpts_disableWaitStored(t *testing.T) {
	t.Parallel()

	testCtx := t.Context()
	c := fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
	scope := &clusterScope{cd: &kcmv2.ClusterDeployment{Name: "cd", Namespace: "ns"}}

	steps := []struct {
		name        string
		disableWait bool
		wantNil     bool
	}{
		{name: "default on a new HelmRelease", disableWait: false, wantNil: true},
		{name: "option turned on", disableWait: true},
		{name: "option turned off again", disableWait: false},
	}

	for _, step := range steps {
		r := &ClusterDeploymentReconciler{HelmDisableWait: helm.DisableWait{Install: step.disableWait, Upgrade: step.disableWait}}
		opts, err := r.getHelmReleaseReconcileOpts(&kcmv1.ClusterTemplate{}, scope)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", step.name, err)
		}
		if _, _, err := helm.ReconcileHelmRelease(testCtx, c, "cd", "ns", opts); err != nil {
			t.Fatalf("%s: reconcile HelmRelease: %v", step.name, err)
		}

		hr := &helmcontrollerv2.HelmRelease{}
		if err := c.Get(testCtx, client.ObjectKey{Namespace: "ns", Name: "cd"}, hr); err != nil {
			t.Fatalf("%s: get HelmRelease: %v", step.name, err)
		}
		if step.wantNil {
			if hr.Spec.Install != nil || hr.Spec.Upgrade != nil {
				t.Errorf("%s: stored install = %+v, upgrade = %+v, want both unset", step.name, hr.Spec.Install, hr.Spec.Upgrade)
			}
			continue
		}
		if hr.Spec.Install == nil || hr.Spec.Install.DisableWait != step.disableWait {
			t.Errorf("%s: stored install = %+v, want disableWait %t", step.name, hr.Spec.Install, step.disableWait)
		}
		if hr.Spec.Upgrade == nil || hr.Spec.Upgrade.DisableWait != step.disableWait {
			t.Errorf("%s: stored upgrade = %+v, want disableWait %t", step.name, hr.Spec.Upgrade, step.disableWait)
		}
	}
}

func Test_helmReleaseReadyCondition(t *testing.T) {
	t.Parallel()

	const cdGeneration = 7

	hrWith := func(generation, statusObserved int64, ready *metav1.Condition) *helmcontrollerv2.HelmRelease {
		hr := &helmcontrollerv2.HelmRelease{
			Name: "cd", Namespace: "ns", Generation: generation,
		}
		hr.Status.ObservedGeneration = statusObserved
		if ready != nil {
			hr.Status.Conditions = []metav1.Condition{*ready}
		}
		return hr
	}
	ready := func(status metav1.ConditionStatus, reason, msg string, observed int64) *metav1.Condition {
		return &metav1.Condition{
			Type:               fluxmeta.ReadyCondition,
			Status:             status,
			Reason:             reason,
			Message:            msg,
			ObservedGeneration: observed,
		}
	}

	tests := map[string]struct {
		hr           *helmcontrollerv2.HelmRelease
		wantNil      bool
		wantObserved bool
		wantStatus   metav1.ConditionStatus
		wantReason   string
		wantMessage  string
		wantCDReady  metav1.ConditionStatus
	}{
		"status not observed yet, stale Ready=True -> Unknown": {
			hr:          hrWith(3, 2, ready(metav1.ConditionTrue, "UpgradeSucceeded", "ok", 2)),
			wantStatus:  metav1.ConditionUnknown,
			wantReason:  kcmv1.ProgressingReason,
			wantCDReady: metav1.ConditionUnknown,
		},
		"status observed, Ready condition lags -> Unknown": {
			hr:          hrWith(3, 3, ready(metav1.ConditionTrue, "UpgradeSucceeded", "ok", 2)),
			wantStatus:  metav1.ConditionUnknown,
			wantReason:  kcmv1.ProgressingReason,
			wantCDReady: metav1.ConditionUnknown,
		},
		"stale Ready=False -> Unknown, not Failed": {
			hr:          hrWith(3, 2, ready(metav1.ConditionFalse, "UpgradeFailed", "boom", 2)),
			wantStatus:  metav1.ConditionUnknown,
			wantReason:  kcmv1.ProgressingReason,
			wantCDReady: metav1.ConditionUnknown,
		},
		"just created, no status -> Unknown": {
			hr:          hrWith(1, 0, nil),
			wantStatus:  metav1.ConditionUnknown,
			wantReason:  kcmv1.ProgressingReason,
			wantCDReady: metav1.ConditionUnknown,
		},
		"caught up, Ready=True -> copied": {
			hr:           hrWith(3, 3, ready(metav1.ConditionTrue, "UpgradeSucceeded", "ok", 3)),
			wantObserved: true,
			wantStatus:   metav1.ConditionTrue,
			wantReason:   "UpgradeSucceeded",
			wantMessage:  "ok",
			wantCDReady:  metav1.ConditionTrue,
		},
		"caught up, UpgradeFailed -> copied": {
			hr:           hrWith(3, 3, ready(metav1.ConditionFalse, "UpgradeFailed", "boom", 3)),
			wantObserved: true,
			wantStatus:   metav1.ConditionFalse,
			wantReason:   "UpgradeFailed",
			wantMessage:  "boom",
			wantCDReady:  metav1.ConditionFalse,
		},
		"caught up, InstallFailed -> copied": {
			hr:           hrWith(1, 1, ready(metav1.ConditionFalse, "InstallFailed", "boom", 1)),
			wantObserved: true,
			wantStatus:   metav1.ConditionFalse,
			wantReason:   "InstallFailed",
			wantMessage:  "boom",
			wantCDReady:  metav1.ConditionFalse,
		},
		"caught up, no Ready condition -> nil": {
			hr:           hrWith(2, 2, nil),
			wantNil:      true,
			wantObserved: true,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, observed := helmReleaseReadyCondition(tc.hr, cdGeneration)
			if observed != tc.wantObserved {
				t.Errorf("observed = %v, want %v", observed, tc.wantObserved)
			}
			if tc.wantNil {
				if got != nil {
					t.Fatalf("condition = %+v, want nil", got)
				}
				return
			}
			if got == nil {
				t.Fatal("condition = nil, want non-nil")
			}
			if got.Type != kcmv1.HelmReleaseReadyCondition {
				t.Errorf("type = %q, want %q", got.Type, kcmv1.HelmReleaseReadyCondition)
			}
			if got.Status != tc.wantStatus || got.Reason != tc.wantReason {
				t.Errorf("status/reason = %s/%s, want %s/%s", got.Status, got.Reason, tc.wantStatus, tc.wantReason)
			}
			if tc.wantMessage != "" && got.Message != tc.wantMessage {
				t.Errorf("message = %q, want %q", got.Message, tc.wantMessage)
			}
			if got.ObservedGeneration != cdGeneration {
				t.Errorf("observedGeneration = %d, want %d", got.ObservedGeneration, cdGeneration)
			}

			// The ClusterDeployment Ready condition must follow: Unknown while the HelmRelease lags,
			// never True or Failed.
			conds := conditionsutil.UpdateReadyCondition([]metav1.Condition{*got}, cdGeneration, handleClusterDeploymentFailedConditions)
			var cdReady *metav1.Condition
			for i := range conds {
				if conds[i].Type == kcmv1.ReadyCondition {
					cdReady = &conds[i]
				}
			}
			if cdReady == nil {
				t.Fatal("ClusterDeployment Ready condition not set")
			}
			if cdReady.Status != tc.wantCDReady {
				t.Errorf("ClusterDeployment Ready = %s (%s), want %s", cdReady.Status, cdReady.Reason, tc.wantCDReady)
			}
		})
	}
}
