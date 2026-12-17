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

package serviceset

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
)

func TestIsPaused(t *testing.T) {
	for name, tc := range map[string]struct {
		reconciliation kcmv1.ServicesReconciliation
		annotations    map[string]string
		want           bool
	}{
		"unset":                  {want: false},
		"active":                 {reconciliation: kcmv1.ServicesReconciliationActive, want: false},
		"paused field":           {reconciliation: kcmv1.ServicesReconciliationPaused, want: true},
		"paused annotation":      {annotations: map[string]string{kcmv1.ServiceSetPausedAnnotation: ""}, want: true},
		"annotation over active": {reconciliation: kcmv1.ServicesReconciliationActive, annotations: map[string]string{kcmv1.ServiceSetPausedAnnotation: "false"}, want: true},
		"unrelated annotation":   {annotations: map[string]string{"foo": "bar"}, want: false},
	} {
		t.Run(name, func(t *testing.T) {
			serviceSet := &kcmv1.ServiceSet{
				Annotations: tc.annotations,
				Spec:        kcmv1.ServiceSetSpec{Reconciliation: tc.reconciliation},
			}
			assert.Equal(t, tc.want, IsPaused(serviceSet))
		})
	}
}

func TestSetServicesPausedCondition(t *testing.T) {
	serviceSet := func(name string, paused, deleting bool) kcmv1.ServiceSet {
		ss := kcmv1.ServiceSet{Name: name, Namespace: "ns"}
		if deleting {
			ss.DeletionTimestamp = new(metav1.Now())
		}
		status := metav1.ConditionFalse
		if paused {
			status = metav1.ConditionTrue
		}
		ss.Status.Conditions = []metav1.Condition{{Type: kcmv1.PausedCondition, Status: status}}
		return ss
	}

	t.Run("sets the condition listing the paused ServiceSets", func(t *testing.T) {
		var conditions []metav1.Condition
		changed := SetServicesPausedCondition(&conditions, []kcmv1.ServiceSet{
			serviceSet("b", true, false),
			serviceSet("a", true, false),
			serviceSet("c", false, false),
			serviceSet("d", true, true),
		}, 3)
		require.True(t, changed)

		cond := apimeta.FindStatusCondition(conditions, kcmv1.ServicesPausedCondition)
		require.NotNil(t, cond)
		assert.Equal(t, metav1.ConditionTrue, cond.Status)
		assert.Equal(t, kcmv1.PausedReason, cond.Reason)
		assert.Equal(t, int64(3), cond.ObservedGeneration)
		assert.Equal(t, "Reconciliation of services is paused for ServiceSets: ns/a, ns/b", cond.Message)
	})

	t.Run("bounds the number of ServiceSets listed", func(t *testing.T) {
		serviceSets := make([]kcmv1.ServiceSet, 0, 25)
		for i := range 25 {
			serviceSets = append(serviceSets, serviceSet(fmt.Sprintf("ss-%02d", i), true, false))
		}
		var conditions []metav1.Condition
		require.True(t, SetServicesPausedCondition(&conditions, serviceSets, 1))

		cond := apimeta.FindStatusCondition(conditions, kcmv1.ServicesPausedCondition)
		require.NotNil(t, cond)
		assert.Equal(t, "Reconciliation of services is paused for 25 ServiceSets: "+
			"ns/ss-00, ns/ss-01, ns/ss-02, ns/ss-03, ns/ss-04, ns/ss-05, ns/ss-06, ns/ss-07, ns/ss-08, ns/ss-09 and 15 more", cond.Message)
	})

	t.Run("removes the condition once none is paused", func(t *testing.T) {
		conditions := []metav1.Condition{{Type: kcmv1.ServicesPausedCondition, Status: metav1.ConditionTrue}}
		changed := SetServicesPausedCondition(&conditions, []kcmv1.ServiceSet{serviceSet("a", false, false)}, 1)
		require.True(t, changed)
		assert.Nil(t, apimeta.FindStatusCondition(conditions, kcmv1.ServicesPausedCondition))
	})

	t.Run("does not count a requested pause not yet in effect", func(t *testing.T) {
		var conditions []metav1.Condition
		ss := kcmv1.ServiceSet{Name: "a", Namespace: "ns", Spec: kcmv1.ServiceSetSpec{Reconciliation: kcmv1.ServicesReconciliationPaused}}
		assert.False(t, SetServicesPausedCondition(&conditions, []kcmv1.ServiceSet{ss}, 1))
		assert.Empty(t, conditions)
	})
}

func TestBuilderReconciliation(t *testing.T) {
	selector := &metav1.LabelSelector{}
	cd := &kcmv2.ClusterDeployment{Name: "cd", Namespace: "ns"}
	mcs := &kcmv2.MultiClusterService{Name: "mcs"}

	t.Run("ClusterDeployment", func(t *testing.T) {
		pausedCD := cd.DeepCopy()
		pausedCD.Spec.ServiceSpec.Reconciliation = kcmv1.ServicesReconciliationPaused
		ss, err := NewBuilder(pausedCD, &kcmv1.ServiceSet{}, selector).Build()
		require.NoError(t, err)
		assert.Equal(t, kcmv1.ServicesReconciliationPaused, ss.Spec.Reconciliation)
	})

	t.Run("MultiClusterService decides for its own ServiceSet", func(t *testing.T) {
		pausedCD := cd.DeepCopy()
		pausedCD.Spec.ServiceSpec.Reconciliation = kcmv1.ServicesReconciliationPaused
		ss, err := NewBuilder(pausedCD, &kcmv1.ServiceSet{}, selector).WithMultiClusterService(mcs).Build()
		require.NoError(t, err)
		assert.Empty(t, ss.Spec.Reconciliation, "the ClusterDeployment pause must not leak into the MultiClusterService ServiceSet")

		pausedMCS := mcs.DeepCopy()
		pausedMCS.Spec.ServiceSpec.Reconciliation = kcmv1.ServicesReconciliationPaused
		ss, err = NewBuilder(nil, &kcmv1.ServiceSet{}, selector).WithMultiClusterService(pausedMCS).Build()
		require.NoError(t, err)
		assert.Equal(t, kcmv1.ServicesReconciliationPaused, ss.Spec.Reconciliation)
	})

	t.Run("keeps the annotations of an existing ServiceSet", func(t *testing.T) {
		existing := &kcmv1.ServiceSet{Annotations: map[string]string{kcmv1.ServiceSetPausedAnnotation: "true"}}
		ss, err := NewBuilder(cd, existing, selector).Build()
		require.NoError(t, err)
		assert.Contains(t, ss.Annotations, kcmv1.ServiceSetPausedAnnotation)
	})
}

func TestSyncReconciliation(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, kcmv1.AddToScheme(scheme))

	newServiceSet := func(name string, reconciliation kcmv1.ServicesReconciliation, finalizers ...string) *kcmv1.ServiceSet {
		return &kcmv1.ServiceSet{
			Name:       name,
			Namespace:  "ns",
			Finalizers: finalizers,
			Spec: kcmv1.ServiceSetSpec{
				Cluster:        "cd",
				Reconciliation: reconciliation,
				Services:       []kcmv1.ServiceWithValues{{Name: "svc", Namespace: "ns", Template: "tpl"}},
			},
		}
	}
	get := func(t *testing.T, c client.Client, name string) *kcmv1.ServiceSet {
		t.Helper()
		ss := &kcmv1.ServiceSet{}
		require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: "ns", Name: name}, ss))
		return ss
	}

	t.Run("sets only the reconciliation", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(newServiceSet("a", "")).Build()
		require.NoError(t, SyncReconciliation(t.Context(), c, get(t, c, "a"), kcmv1.ServicesReconciliationPaused))

		got := get(t, c, "a")
		assert.Equal(t, kcmv1.ServicesReconciliationPaused, got.Spec.Reconciliation)
		assert.Equal(t, newServiceSet("a", "").Spec.Services, got.Spec.Services)

		require.NoError(t, SyncReconciliation(t.Context(), c, got, kcmv1.ServicesReconciliationActive))
		assert.Equal(t, kcmv1.ServicesReconciliationActive, get(t, c, "a").Spec.Reconciliation)
	})

	t.Run("does not write when already in sync", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(newServiceSet("a", kcmv1.ServicesReconciliationPaused)).Build()
		ss := get(t, c, "a")
		require.NoError(t, SyncReconciliation(t.Context(), c, ss, kcmv1.ServicesReconciliationPaused))
		assert.Equal(t, ss.ResourceVersion, get(t, c, "a").ResourceVersion)
	})

	t.Run("leaves a ServiceSet being deleted alone", func(t *testing.T) {
		c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(newServiceSet("a", "", "test/hold")).Build()
		require.NoError(t, c.Delete(t.Context(), get(t, c, "a")))
		require.NoError(t, SyncReconciliation(t.Context(), c, get(t, c, "a"), kcmv1.ServicesReconciliationPaused))
		assert.Empty(t, get(t, c, "a").Spec.Reconciliation)
	})
}
