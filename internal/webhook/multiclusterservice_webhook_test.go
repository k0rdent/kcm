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

	. "github.com/onsi/gomega"
	admissionv1 "k8s.io/api/admission/v1"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
	"github.com/K0rdent/kcm/test/objects/multiclusterservice"
)

func TestMultiClusterServiceValidateCreate(t *testing.T) {
	ctx := admission.NewContextWithRequest(t.Context(), admission.Request{
		Operation: admissionv1.Create,
	})

	tests := []struct {
		name     string
		mcs      *kcmv2.MultiClusterService
		err      string
		warnings admission.Warnings
	}{
		{
			name: "should succeed if reload and syncMode are not set",
			mcs:  multiclusterservice.NewMultiClusterService(),
		},
		{
			// A create must not be rejected for requesting reload: a Velero/ManagementBackup
			// restore, a GitOps re-sync, or a migration to a new management cluster are all
			// creates of an object that may predate this validation. Only a warning is given.
			name: "should succeed with a warning if serviceSpec.reload is true",
			mcs: multiclusterservice.NewMultiClusterService(
				multiclusterservice.WithServiceSpec(kcmv2.ServiceSpec{Provider: kcmv1.StateManagementProviderConfig{Config: &apiextv1.JSON{Raw: []byte(`{"reloader":true}`)}}}),
			),
			warnings: admission.Warnings{"reload is not supported and will be ignored for the created MultiClusterService"},
		},
		{
			name: "should fail if serviceSpec.syncMode is ContinuousWithDriftDetection",
			mcs: multiclusterservice.NewMultiClusterService(
				multiclusterservice.WithServiceSpec(kcmv2.ServiceSpec{Provider: kcmv1.StateManagementProviderConfig{Config: &apiextv1.JSON{Raw: []byte(`{"syncMode":"ContinuousWithDriftDetection"}`)}}}),
			),
			warnings: admission.Warnings{"Failed to validate syncMode for provided MultiClusterService"},
			err:      "SyncModeContinuousWithDriftDetection is not supported",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)

			validator := &MultiClusterServiceValidator{}
			warn, err := validator.ValidateCreate(ctx, tt.mcs)
			if tt.err != "" {
				g.Expect(err).To(HaveOccurred())
				g.Expect(err.Error()).To(ContainSubstring(tt.err))
			} else {
				g.Expect(err).To(Succeed())
			}
			g.Expect(warn).To(Equal(tt.warnings))
		})
	}
}

func TestMultiClusterServiceValidateUpdate(t *testing.T) {
	reloadSpec := kcmv2.ServiceSpec{Provider: kcmv1.StateManagementProviderConfig{Config: &apiextv1.JSON{Raw: []byte(`{"reloader":true}`)}}}
	driftSpec := kcmv2.ServiceSpec{Provider: kcmv1.StateManagementProviderConfig{Config: &apiextv1.JSON{Raw: []byte(`{"syncMode":"ContinuousWithDriftDetection"}`)}}}

	tests := []struct {
		name     string
		oldMCS   *kcmv2.MultiClusterService
		newMCS   *kcmv2.MultiClusterService
		err      string
		warnings admission.Warnings
	}{
		{
			name:   "should succeed if reload and syncMode stay unset",
			oldMCS: multiclusterservice.NewMultiClusterService(),
			newMCS: multiclusterservice.NewMultiClusterService(multiclusterservice.WithServiceTemplate("tmpl")),
		},
		{
			name:     "should fail if reload is newly introduced",
			oldMCS:   multiclusterservice.NewMultiClusterService(),
			newMCS:   multiclusterservice.NewMultiClusterService(multiclusterservice.WithServiceSpec(reloadSpec)),
			warnings: admission.Warnings{"Failed to validate reload for provided MultiClusterService"},
			err:      "reload is not supported",
		},
		{
			// A MultiClusterService created before this validation shipped must stay
			// editable: an update unrelated to reload must not be rejected just
			// because the (pre-existing) reload is unsupported.
			name: "should not fail when reload was already true and the update only adds a label",
			oldMCS: multiclusterservice.NewMultiClusterService(
				multiclusterservice.WithServiceSpec(reloadSpec),
			),
			newMCS: func() *kcmv2.MultiClusterService {
				mcs := multiclusterservice.NewMultiClusterService(
					multiclusterservice.WithServiceSpec(reloadSpec),
				)
				mcs.Labels = map[string]string{"foo": "bar"}
				return mcs
			}(),
			warnings: admission.Warnings{"reload is not supported and will be ignored for the updated MultiClusterService"},
		},
		{
			name:     "should fail if syncMode is newly introduced",
			oldMCS:   multiclusterservice.NewMultiClusterService(),
			newMCS:   multiclusterservice.NewMultiClusterService(multiclusterservice.WithServiceSpec(driftSpec)),
			warnings: admission.Warnings{"Failed to validate syncMode for provided MultiClusterService"},
			err:      "SyncModeContinuousWithDriftDetection is not supported",
		},
		{
			// A MultiClusterService created before this validation shipped must stay
			// editable: an update unrelated to syncMode must not be rejected just
			// because the (pre-existing) syncMode is unsupported.
			name: "should not fail when syncMode was already ContinuousWithDriftDetection and the update only adds a label",
			oldMCS: multiclusterservice.NewMultiClusterService(
				multiclusterservice.WithServiceSpec(driftSpec),
			),
			newMCS: func() *kcmv2.MultiClusterService {
				mcs := multiclusterservice.NewMultiClusterService(
					multiclusterservice.WithServiceSpec(driftSpec),
				)
				mcs.Labels = map[string]string{"foo": "bar"}
				return mcs
			}(),
			warnings: admission.Warnings{"syncMode ContinuousWithDriftDetection is unsupported; switch to Continuous"},
		},
		{
			// The old spec fails validation, but for an unrelated reason (malformed
			// provider config, not a request for drift detection): the newly-introduced
			// drift-detection syncMode must still be rejected.
			name: "should fail if syncMode is updated to ContinuousWithDriftDetection even though the old provider config was already invalid",
			oldMCS: multiclusterservice.NewMultiClusterService(
				multiclusterservice.WithServiceSpec(kcmv2.ServiceSpec{
					Provider: kcmv1.StateManagementProviderConfig{Config: &apiextv1.JSON{Raw: []byte(`[]`)}},
				}),
			),
			newMCS:   multiclusterservice.NewMultiClusterService(multiclusterservice.WithServiceSpec(driftSpec)),
			warnings: admission.Warnings{"Failed to validate syncMode for provided MultiClusterService"},
			err:      "SyncModeContinuousWithDriftDetection is not supported",
		},
		{
			// The controller itself updates the object as part of tearing it down
			// (e.g. to remove its finalizer); that update must not be rejected
			// because of reload set before this validation shipped.
			name: "should not fail when reload is true and the object is being deleted",
			oldMCS: func() *kcmv2.MultiClusterService {
				mcs := multiclusterservice.NewMultiClusterService(
					multiclusterservice.WithServiceSpec(reloadSpec),
				)
				now := metav1.Now()
				mcs.DeletionTimestamp = &now
				mcs.Finalizers = []string{"some.finalizer/kcm"}
				return mcs
			}(),
			newMCS: func() *kcmv2.MultiClusterService {
				mcs := multiclusterservice.NewMultiClusterService(
					multiclusterservice.WithServiceSpec(reloadSpec),
				)
				now := metav1.Now()
				mcs.DeletionTimestamp = &now
				return mcs
			}(),
		},
		{
			// The controller itself updates the object as part of tearing it down
			// (e.g. to remove its finalizer); that update must not be rejected
			// because of a syncMode set before this validation shipped.
			name: "should not fail when syncMode is ContinuousWithDriftDetection and the object is being deleted",
			oldMCS: func() *kcmv2.MultiClusterService {
				mcs := multiclusterservice.NewMultiClusterService(
					multiclusterservice.WithServiceSpec(driftSpec),
				)
				now := metav1.Now()
				mcs.DeletionTimestamp = &now
				mcs.Finalizers = []string{"some.finalizer/kcm"}
				return mcs
			}(),
			newMCS: func() *kcmv2.MultiClusterService {
				mcs := multiclusterservice.NewMultiClusterService(
					multiclusterservice.WithServiceSpec(driftSpec),
				)
				now := metav1.Now()
				mcs.DeletionTimestamp = &now
				return mcs
			}(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := NewWithT(t)

			validator := &MultiClusterServiceValidator{}
			warn, err := validator.ValidateUpdate(t.Context(), tt.oldMCS, tt.newMCS)
			if tt.err != "" {
				g.Expect(err).To(HaveOccurred())
				g.Expect(err.Error()).To(ContainSubstring(tt.err))
			} else {
				g.Expect(err).To(Succeed())
			}
			g.Expect(warn).To(Equal(tt.warnings))
		})
	}
}
