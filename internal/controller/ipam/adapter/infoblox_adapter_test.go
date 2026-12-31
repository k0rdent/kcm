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

package adapter

import (
	"testing"

	infobloxv1alpha1 "github.com/telekom/cluster-api-ipam-provider-infoblox/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
)

func TestInfobloxAdapterBindAddress(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := kcmv1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add kcmv1 to scheme: %v", err)
	}
	if err := infobloxv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add infobloxv1alpha1 to scheme: %v", err)
	}

	tests := []struct {
		name       string
		conditions []metav1.Condition
		wantReady  bool
	}{
		{
			name:       "no conditions",
			conditions: nil,
			wantReady:  true,
		},
		{
			name: "all conditions true",
			conditions: []metav1.Condition{
				{
					Type:   "Ready",
					Status: metav1.ConditionTrue,
				},
			},
			wantReady: true,
		},
		{
			name: "condition false",
			conditions: []metav1.Condition{
				{
					Type:   "Ready",
					Status: metav1.ConditionFalse,
				},
			},
			wantReady: false,
		},
		{
			name: "condition unknown",
			conditions: []metav1.Condition{
				{
					Type:   "Ready",
					Status: metav1.ConditionUnknown,
				},
			},
			wantReady: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claim := &kcmv1.ClusterIPAMClaim{
				Name:      "test-claim",
				Namespace: "default",
				UID:       "claim-uid",
				Spec: kcmv1.ClusterIPAMClaimSpec{
					Provider: kcmv1.InfobloxProviderName,
					NodeNetwork: kcmv1.AddressSpaceSpec{
						CIDR: "10.0.0.0/24",
					},
				},
			}

			existingPool := &infobloxv1alpha1.InfobloxIPPool{
				Name:      claim.Name,
				Namespace: claim.Namespace,
				Status: infobloxv1alpha1.InfobloxIPPoolStatus{
					Conditions: tt.conditions,
				},
			}

			cl := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(claim, existingPool).
				Build()

			data, err := NewInfobloxAdapter().BindAddress(t.Context(), IPAMConfig{
				ClusterIPAMClaim: claim,
			}, cl)
			if err != nil {
				t.Fatalf("BindAddress() unexpected error: %v", err)
			}
			if data.Ready != tt.wantReady {
				t.Errorf("BindAddress() Ready = %v, want %v", data.Ready, tt.wantReady)
			}
		})
	}
}
