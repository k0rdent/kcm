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
	"context"
	"fmt"
	"slices"
	"strings"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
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

// SyncReconciliation sets .spec.reconciliation of the given existing ServiceSet to the given
// value, patching that field only. It does nothing if the ServiceSet already holds the value
// or is being deleted.
//
// The ClusterDeployment and MultiClusterService controllers call it for every ServiceSet they
// own ahead of, and regardless of, the checks that can hold back the rollout of services: a
// failed compatibility or dependency check, a dependency on another MultiClusterService that
// is not deployed yet, a cluster no longer matching a MultiClusterService that keeps its
// services. Pausing is what one reaches for when a rollout is stuck, so it must not wait for
// the full ServiceSet update those checks guard.
func SyncReconciliation(ctx context.Context, c client.Client, serviceSet *kcmv1.ServiceSet, reconciliation kcmv1.ServicesReconciliation) error {
	if serviceSet.Spec.Reconciliation == reconciliation || !serviceSet.DeletionTimestamp.IsZero() {
		return nil
	}

	ctrl.LoggerFrom(ctx).Info("Setting the reconciliation of services of ServiceSet",
		"serviceSet", client.ObjectKeyFromObject(serviceSet), "reconciliation", reconciliation)
	// a merge patch of this one field neither conflicts with nor reverts
	// the full updates of the ServiceSet made by the same controllers
	patch := client.MergeFrom(serviceSet.DeepCopy())
	serviceSet.Spec.Reconciliation = reconciliation
	if err := c.Patch(ctx, serviceSet, patch); err != nil {
		return fmt.Errorf("failed to set the reconciliation of services of ServiceSet %s: %w", client.ObjectKeyFromObject(serviceSet), err)
	}
	return nil
}

// SetServicesPausedCondition sets the
// [github.com/K0rdent/kcm/api/v1beta1.ServicesPausedCondition] condition to True when the
// state management provider reports any of the given ServiceSets as paused, listing them
// in the message, and removes the condition when none of them is. ServiceSets being
// deleted are not taken into account. The message lists up to maxListedPausedServiceSets
// of them. It returns true if the conditions changed.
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

	return apimeta.SetStatusCondition(conditions, metav1.Condition{
		Type:               kcmv1.ServicesPausedCondition,
		Status:             metav1.ConditionTrue,
		Reason:             kcmv1.PausedReason,
		Message:            pausedServiceSetsMessage(paused),
		ObservedGeneration: generation,
	})
}

// maxListedPausedServiceSets bounds the number of ServiceSets listed in the message of the
// ServicesPaused condition: a MultiClusterService may have a ServiceSet for each of many
// clusters, and condition messages are limited to 32768 characters.
const maxListedPausedServiceSets = 10

func pausedServiceSetsMessage(paused []string) string {
	slices.Sort(paused)
	msg := "Reconciliation of services is paused for "
	if len(paused) <= maxListedPausedServiceSets {
		return msg + "ServiceSets: " + strings.Join(paused, ", ")
	}
	return fmt.Sprintf("%s%d ServiceSets: %s and %d more", msg, len(paused),
		strings.Join(paused[:maxListedPausedServiceSets], ", "), len(paused)-maxListedPausedServiceSets)
}
