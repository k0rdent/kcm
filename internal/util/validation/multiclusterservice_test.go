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

package validation

import (
	"testing"

	"github.com/stretchr/testify/require"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
)

func TestMultiClusterServiceReload(t *testing.T) {
	newMCS := func(spec kcmv2.ServiceSpec) *kcmv2.MultiClusterService {
		return &kcmv2.MultiClusterService{
			Spec: kcmv2.MultiClusterServiceSpec{ServiceSpec: spec},
		}
	}

	// serviceSpecReload is covered exhaustively by TestServiceSpecReload; this only
	// checks that MultiClusterServiceReload wires the MultiClusterService's ServiceSpec through.
	require.NoError(t, MultiClusterServiceReload(newMCS(kcmv2.ServiceSpec{})))

	err := MultiClusterServiceReload(newMCS(kcmv2.ServiceSpec{Provider: kcmv1.StateManagementProviderConfig{Config: &apiextv1.JSON{Raw: []byte(`{"reloader":true}`)}}}))
	require.ErrorContains(t, err, "reload is not supported")
}

// TestMultiClusterServiceDriftDetection only checks that the wrapper forwards
// mcs.Spec.ServiceSpec to serviceSpecDriftDetection; see TestServiceSpecDriftDetection
// in services_test.go for the full matrix of cases.
func TestMultiClusterServiceDriftDetection(t *testing.T) {
	ok := &kcmv2.MultiClusterService{
		Name: "mcs1",
		Spec: kcmv2.MultiClusterServiceSpec{
			ServiceSpec: kcmv2.ServiceSpec{Provider: kcmv1.StateManagementProviderConfig{Config: &apiextv1.JSON{Raw: []byte(`{"syncMode":"Continuous"}`)}}},
		},
	}
	require.NoError(t, MultiClusterServiceDriftDetection(ok))

	bad := &kcmv2.MultiClusterService{
		Name: "mcs1",
		Spec: kcmv2.MultiClusterServiceSpec{
			ServiceSpec: kcmv2.ServiceSpec{Provider: kcmv1.StateManagementProviderConfig{Config: &apiextv1.JSON{Raw: []byte(`{"syncMode":"ContinuousWithDriftDetection"}`)}}},
		},
	}
	require.ErrorContains(t, MultiClusterServiceDriftDetection(bad), "SyncModeContinuousWithDriftDetection is not supported")
}

func TestValidateMCSDependency(t *testing.T) {
	for _, tc := range []struct {
		testName    string
		mcs         *kcmv2.MultiClusterService
		mcsList     *kcmv2.MultiClusterServiceList
		expectedErr string
	}{
		{
			testName: "empty",
		},
		{
			testName: "single mcs",
			mcs: &kcmv2.MultiClusterService{
				Name: "a",
			},
		},
		{
			testName: "mcs A->B but B doesn't exist",
			mcs: &kcmv2.MultiClusterService{
				Name: "a",
				Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b"}},
			},
			expectedErr: "dependency /b of /a is not defined",
		},
		{
			testName: "mcs A->B and B exists",
			mcs: &kcmv2.MultiClusterService{
				Name: "a",
				Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b"}},
			},
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "b"},
				},
			},
		},
		{
			testName: "A->BC and B exists and C does not exist",
			mcs: &kcmv2.MultiClusterService{
				Name: "a",
				Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b", "c"}},
			},
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "b"},
				},
			},
			expectedErr: "dependency /c of /a is not defined",
		},
		{
			testName: "A->BC and B exists and C exists",
			mcs: &kcmv2.MultiClusterService{
				Name: "a",
				Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b", "c"}},
			},
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "b"},
					{Name: "c"},
				},
			},
		},
	} {
		t.Run(tc.testName, func(t *testing.T) {
			if err := validateMCSDependency(tc.mcs, tc.mcsList); err != nil {
				require.EqualError(t, err, tc.expectedErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestValidateMCSDependencyCycle(t *testing.T) {
	for _, tc := range []struct {
		testName string
		mcs      *kcmv2.MultiClusterService
		mcsList  *kcmv2.MultiClusterServiceList
		isErr    bool
	}{
		{
			testName: "empty",
		},
		{
			testName: "single mcs",
			mcs: &kcmv2.MultiClusterService{
				Name: "a",
			},
		},
		{
			testName: "mcs A->B",
			mcs: &kcmv2.MultiClusterService{
				Name: "a",
				Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b"}},
			},
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{
						Name: "b",
					},
				},
			},
		},
		{
			testName: "mcs B->A",
			mcs: &kcmv2.MultiClusterService{
				Name: "a",
			},
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{
						Name: "b",
						Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"a"}},
					},
				},
			},
		},
		{
			testName: "mcs A->A",
			mcs: &kcmv2.MultiClusterService{
				Name: "a",
				Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"a"}},
			},
			isErr: true,
		},
		{
			testName: "mcs A<->B",
			mcs: &kcmv2.MultiClusterService{
				Name: "a",
				Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b"}},
			},
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{
						Name: "b",
						Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"a"}},
					},
				},
			},
			isErr: true,
		},
		{
			// Make A the starting node. Even though it has a cycle C<->B,
			// the validation should pass because A is the starting node
			// so only the subgraph A->D will be validated for a cycle.
			testName: "mcs C<->B->A->D starting at A",
			mcs: &kcmv2.MultiClusterService{
				Name: "a",
				Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"d"}},
			},
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{
						Name: "d",
					},
					{
						Name: "b",
						Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"a", "c"}},
					},
					{
						Name: "c",
						Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b"}},
					},
				},
			},
		},
		{
			// Since starting node is B the validation will detect the cycle.
			testName: "mcs C<->B->A->D starting at B",
			mcs: &kcmv2.MultiClusterService{
				Name: "b",
				Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"a", "c"}},
			},
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{
						Name: "a",
						Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"d"}},
					},
					{
						Name: "d",
					},
					{
						Name: "c",
						Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b"}},
					},
				},
			},
			isErr: true,
		},
		{
			testName: "mcs BC->A, D->BC",
			mcs: &kcmv2.MultiClusterService{
				Name: "d",
				Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b", "c"}},
			},
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{
						Name: "a",
					},
					{
						Name: "b",
						Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"a"}},
					},
					{
						Name: "c",
						Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"a"}},
					},
				},
			},
			isErr: false,
		},
		{
			testName: "mcs A->BC, B->DE, C, D, E",
			mcs: &kcmv2.MultiClusterService{
				Name: "a",
				Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b", "c"}},
			},
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "b", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"d", "e"}}},
					{Name: "c"},
					{Name: "d"},
					{Name: "e"},
				},
			},
		},
		{
			testName: "mcs A->BC, B->DE, C, D, E->A",
			mcs: &kcmv2.MultiClusterService{
				Name: "a",
				Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b", "c"}},
			},
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "b", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"d", "e"}}},
					{Name: "c"},
					{Name: "d"},
					{Name: "e", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"a"}}},
				},
			},
			isErr: true,
		},
		{
			// Even though this has a cycle, the function won't return an error
			// because the starting point C does not depend on any other MCS.
			testName: "mcs C, A->BC, D, B->DE, E->A",
			mcs: &kcmv2.MultiClusterService{
				Name: "c",
			},
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b", "c"}}},
					{Name: "d"},
					{Name: "b", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"d", "e"}}},
					{Name: "e", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"a"}}},
				},
			},
		},
		{
			testName: "mcs C->B, A->BC, D, B->DE, E->A",
			mcs: &kcmv2.MultiClusterService{
				Name: "c", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b"}},
			},
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b", "c"}}},
					{Name: "d"},
					{Name: "b", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"d", "e"}}},
					{Name: "e", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"a"}}},
				},
			},
			isErr: true,
		},
	} {
		t.Run(tc.testName, func(t *testing.T) {
			err := validateMCSDependencyCycle(tc.mcs, tc.mcsList)
			if tc.isErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestGenerateMCSDependencyGraph(t *testing.T) {
	for _, tc := range []struct {
		testName      string
		mcsList       *kcmv2.MultiClusterServiceList
		expectedGraph map[client.ObjectKey][]client.ObjectKey
	}{
		{
			testName: "empty",
		},
		{
			testName: "with no items",
			mcsList:  &kcmv2.MultiClusterServiceList{},
		},
		{
			testName: "returned graph should contain MCS as key even if it has 0 dependents",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a"},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: nil,
			},
		},
		{
			testName: "illegal A->A should still return correct graph",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"a"}}},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: {{Name: "a"}},
			},
		},
		{
			testName: "illegal A<->B should still return correct graph",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b"}}},
					{Name: "b", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"a"}}},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: {{Name: "b"}},
				{Name: "b"}: {{Name: "a"}},
			},
		},
		{
			testName: "A->BC with B and C not defined",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b", "c"}}},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: {{Name: "b"}, {Name: "c"}},
			},
		},
		{
			testName: "A->BC",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b", "c"}}},
					{Name: "b"},
					{Name: "c"},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: {{Name: "b"}, {Name: "c"}},
				{Name: "b"}: nil,
				{Name: "c"}: nil,
			},
		},
		{
			testName: "A->B->C",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b"}}},
					{Name: "b", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"c"}}},
					{Name: "c"},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: {{Name: "b"}},
				{Name: "b"}: {{Name: "c"}},
				{Name: "c"}: nil,
			},
		},
		{
			testName: "A->BC, B->DE, C, D, E",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b", "c"}}},
					{Name: "b", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"d", "e"}}},
					{Name: "c"},
					{Name: "d"},
					{Name: "e"},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: {{Name: "b"}, {Name: "c"}},
				{Name: "b"}: {{Name: "d"}, {Name: "e"}},
				{Name: "c"}: nil,
				{Name: "d"}: nil,
				{Name: "e"}: nil,
			},
		},
		{
			testName: "A->BC, B->DE, C, D, E->A",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b", "c"}}},
					{Name: "b", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"d", "e"}}},
					{Name: "c"},
					{Name: "d"},
					{Name: "e", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"a"}}},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: {{Name: "b"}, {Name: "c"}},
				{Name: "b"}: {{Name: "d"}, {Name: "e"}},
				{Name: "c"}: nil,
				{Name: "d"}: nil,
				{Name: "e"}: {{Name: "a"}},
			},
		},
	} {
		t.Run(tc.testName, func(t *testing.T) {
			graph := generateMCSDependencyGraph(tc.mcsList)
			if !equality.Semantic.DeepEqual(graph, tc.expectedGraph) {
				t.Errorf("generateMCSDependencyGraph(%s): \n\texpected:\n\t%v\n\n\tactual:\n\t%v", tc.testName, tc.expectedGraph, graph)
			}
		})
	}
}

func TestGenerateReverseMCSDependencyGraph(t *testing.T) {
	for _, tc := range []struct {
		testName      string
		mcsList       *kcmv2.MultiClusterServiceList
		expectedGraph map[client.ObjectKey][]client.ObjectKey
	}{
		{
			testName: "empty",
		},
		{
			testName: "with no items",
			mcsList:  &kcmv2.MultiClusterServiceList{},
		},
		{
			testName: "returned graph should contain MCS as key even if it has 0 dependents",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a"},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: nil,
			},
		},
		{
			testName: "illegal A->A should still return correct graph",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"a"}}},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: {{Name: "a"}},
			},
		},
		{
			testName: "illegal A<->B should still return correct graph",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b"}}},
					{Name: "b", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"a"}}},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: {{Name: "b"}},
				{Name: "b"}: {{Name: "a"}},
			},
		},
		{
			testName: "A->BC with B and C not defined",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b", "c"}}},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: nil,
				{Name: "b"}: {{Name: "a"}},
				{Name: "c"}: {{Name: "a"}},
			},
		},
		{
			testName: "A->BC",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b", "c"}}},
					{Name: "b"},
					{Name: "c"},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: nil,
				{Name: "b"}: {{Name: "a"}},
				{Name: "c"}: {{Name: "a"}},
			},
		},
		{
			testName: "A->B->C",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b"}}},
					{Name: "b", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"c"}}},
					{Name: "c"},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: nil,
				{Name: "b"}: {{Name: "a"}},
				{Name: "c"}: {{Name: "b"}},
			},
		},
		{
			testName: "A->B, C->B",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b"}}},
					{Name: "c", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b"}}},
					{Name: "b"},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: nil,
				{Name: "b"}: {{Name: "a"}, {Name: "c"}},
				{Name: "c"}: nil,
			},
		},
		{
			testName: "A->BC, B->DE, C, D, E",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b", "c"}}},
					{Name: "b", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"d", "e"}}},
					{Name: "c"},
					{Name: "d"},
					{Name: "e"},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: nil,
				{Name: "b"}: {{Name: "a"}},
				{Name: "c"}: {{Name: "a"}},
				{Name: "d"}: {{Name: "b"}},
				{Name: "e"}: {{Name: "b"}},
			},
		},
		{
			testName: "A->BC, B->DE, C, D, E->A",
			mcsList: &kcmv2.MultiClusterServiceList{
				Items: []kcmv2.MultiClusterService{
					{Name: "a", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"b", "c"}}},
					{Name: "b", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"d", "e"}}},
					{Name: "c"},
					{Name: "d"},
					{Name: "e", Spec: kcmv2.MultiClusterServiceSpec{DependsOn: []string{"a"}}},
				},
			},
			expectedGraph: map[client.ObjectKey][]client.ObjectKey{
				{Name: "a"}: {{Name: "e"}},
				{Name: "b"}: {{Name: "a"}},
				{Name: "c"}: {{Name: "a"}},
				{Name: "d"}: {{Name: "b"}},
				{Name: "e"}: {{Name: "b"}},
			},
		},
	} {
		t.Run(tc.testName, func(t *testing.T) {
			graph := generateReverseMCSDependencyGraph(tc.mcsList)
			if !equality.Semantic.DeepEqual(graph, tc.expectedGraph) {
				t.Errorf("generateMCSDependencyGraph(%s): \n\texpected:\n\t%v\n\n\tactual:\n\t%v", tc.testName, tc.expectedGraph, graph)
			}
		})
	}
}
