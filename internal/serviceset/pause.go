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
	"slices"
	"strings"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
)

// IsPaused reports whether the reconciliation of the services of the given ServiceSet
// is requested to be paused, either through .spec.reconciliation, which is set from the
// owning ClusterDeployment or MultiClusterService, or through the
// [github.com/K0rdent/kcm/api/v1beta1.ServiceSetPausedAnnotation] set on the ServiceSet itself.
func IsPaused(serviceSet *kcmv1.ServiceSet) bool {
	if serviceSet.Spec.Reconciliation == kcmv1.ServicesReconciliationPaused {
		return true
	}
	_, ok := serviceSet.GetAnnotations()[kcmv1.ServiceSetPausedAnnotation]
	return ok
}

// SetServicesPausedCondition sets the
// [github.com/K0rdent/kcm/api/v1beta1.ServicesPausedCondition] condition to True when the
// state management provider reports any of the given ServiceSets as paused, listing them
// in the message, and removes the condition when none of them is. ServiceSets being
// deleted are not taken into account. It returns true if the conditions changed.
func SetServicesPausedCondition(conditions *[]metav1.Condition, serviceSets []kcmv1.ServiceSet, generation int64) bool {
	var paused []string
	for _, serviceSet := range serviceSets {
		if !serviceSet.DeletionTimestamp.IsZero() {
			continue
		}
		// the condition reflects what the adapter actually did rather than what
		// is requested, so that a pause not yet in effect is not reported
		if apimeta.IsStatusConditionTrue(serviceSet.Status.Conditions, kcmv1.PausedCondition) {
			paused = append(paused, client.ObjectKeyFromObject(&serviceSet).String())
		}
	}

	if len(paused) == 0 {
		return apimeta.RemoveStatusCondition(conditions, kcmv1.ServicesPausedCondition)
	}

	slices.Sort(paused)
	return apimeta.SetStatusCondition(conditions, metav1.Condition{
		Type:               kcmv1.ServicesPausedCondition,
		Status:             metav1.ConditionTrue,
		Reason:             kcmv1.PausedReason,
		Message:            "Reconciliation of services is paused for ServiceSets: " + strings.Join(paused, ", "),
		ObservedGeneration: generation,
	})
}
