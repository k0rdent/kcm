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

package sveltos

import (
	"context"
	"fmt"
	"time"

	addoncontrollerv1beta1 "github.com/projectsveltos/addon-controller/api/v1beta1"
	"github.com/projectsveltos/addon-controller/lib/clusterops"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clusterapiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	"github.com/K0rdent/kcm/internal/record"
)

// Pausing the services of a ServiceSet takes two steps on the sveltos side:
//
//  1. the Profile (or ClusterProfile) gets the sveltos paused annotation, so
//     that changes made to it are no longer propagated to its ClusterSummaries;
//  2. its ClusterSummaries get the CAPI paused annotation, because a paused
//     Profile does not pause the ClusterSummaries it already created: they
//     keep correcting drift and redeploying whenever a resource they reference
//     changes. The ClusterSummary reconciler honours the CAPI annotation only.
//
// TODO(https://github.com/projectsveltos/addon-controller/issues/2152): once
// sveltos makes the ClusterSummaries of a paused Profile pause as well, step 2
// is no longer needed. Remove then everything that handles the ClusterSummaries
// in this file - pauseClusterSummaries, resumeClusterSummaries,
// resumeTerminatingClusterSummaries, resumeTerminatingClusterSummary,
// listClusterSummaries, pauseClusterSummary, resumeClusterSummary and
// sveltosRetriggerAnnotation - and their calls in pauseProfile, resumeServices and
// reconcileDelete, keeping only the Profile pause. ensureProfile then no longer
// needs to report whether it unpaused the Profile.

// sveltosRetriggerAnnotation forces sveltos to reconcile a ClusterSummary
// whenever its value changes. Sveltos does not export it.
//
// TODO(https://github.com/projectsveltos/addon-controller/issues/2152): remove
// along with the handling of the ClusterSummaries.
const sveltosRetriggerAnnotation = "projectsveltos.io/retrigger"

// pauseServices pauses the Profile or ClusterProfile of the given ServiceSet, and then
// its ClusterSummaries, setting the Paused condition of the ServiceSet once done. Nothing
// is paused if the Profile does not exist yet: it is only created once the ServiceSet is
// no longer paused, so nothing gets deployed meanwhile.
func (r *ServiceSetReconciler) pauseServices(ctx context.Context, rgnClient client.Client, serviceSet *kcmv1.ServiceSet) error {
	if err := pauseProfile(ctx, rgnClient, serviceSet); err != nil {
		return err
	}
	r.setPausedCondition(serviceSet, metav1.ConditionTrue)
	return nil
}

// resumeServices resumes the ClusterSummaries of the Profile or ClusterProfile of the given
// ServiceSet if the ServiceSet has just been resumed, setting the Paused condition of the
// ServiceSet to False once done. It must be called once the Profile has been unpaused;
// profileUnpaused tells whether that was done by the current reconcile.
//
// The ServiceSet has just been resumed if either the current reconcile removed the pause
// of the Profile, or the Paused condition is still True. The Profile pause is the record
// that survives a pause interrupted before the condition was persisted: it is always set
// first. The condition covers a resume interrupted after the Profile was unpaused: it is
// only set to False once the ClusterSummaries have been resumed, so a failed attempt is
// retried on the next reconcile.
func (r *ServiceSetReconciler) resumeServices(ctx context.Context, rgnClient client.Client, serviceSet *kcmv1.ServiceSet, profileUnpaused bool) error { //nolint:revive // flag-parameter: an input of the resume decision, not a caller-driven switch
	if profileUnpaused || apimeta.IsStatusConditionTrue(serviceSet.Status.Conditions, kcmv1.PausedCondition) {
		if err := resumeClusterSummaries(ctx, rgnClient, serviceSet); err != nil {
			return err
		}
	}
	r.setPausedCondition(serviceSet, metav1.ConditionFalse)
	return nil
}

func pauseProfile(ctx context.Context, rgnClient client.Client, serviceSet *kcmv1.ServiceSet) error {
	l := ctrl.LoggerFrom(ctx)

	profile := newProfileObject(serviceSet)
	if err := rgnClient.Get(ctx, client.ObjectKeyFromObject(serviceSet), profile); err != nil {
		if apierrors.IsNotFound(err) {
			l.V(1).Info("ServiceSet is paused and has no Profile yet, nothing to pause")
			return nil
		}
		return fmt.Errorf("failed to get Profile: %w", err)
	}

	// The Profile has to be paused first: while it is active, sveltos overwrites
	// the annotations of its ClusterSummaries with its own whenever it reconciles
	// it, which would drop the pause set on them below.
	if _, ok := profile.GetAnnotations()[addoncontrollerv1beta1.ProfilePausedAnnotation]; !ok {
		l.Info("Pausing Profile", "profile", client.ObjectKeyFromObject(profile))
		original, ok := profile.DeepCopyObject().(client.Object)
		if !ok {
			return fmt.Errorf("unexpected type %T of a deep copy of Profile", original)
		}
		patch := client.MergeFrom(original)
		setAnnotation(profile, addoncontrollerv1beta1.ProfilePausedAnnotation, "true")
		if err := rgnClient.Patch(ctx, profile, patch); err != nil {
			return fmt.Errorf("failed to pause Profile: %w", err)
		}
	}

	// TODO(https://github.com/projectsveltos/addon-controller/issues/2152): remove
	// the rest of this function once sveltos pauses the ClusterSummaries itself.
	return pauseClusterSummaries(ctx, rgnClient, profile)
}

// pauseClusterSummaries pauses the ClusterSummaries of the given Profile or ClusterProfile,
// which must have been paused first.
//
// TODO(https://github.com/projectsveltos/addon-controller/issues/2152): remove
// once sveltos pauses the ClusterSummaries of a paused Profile itself.
func pauseClusterSummaries(ctx context.Context, rgnClient client.Client, profile client.Object) error {
	summaries, err := listClusterSummaries(ctx, rgnClient, profile)
	if err != nil {
		return err
	}
	for i := range summaries {
		summary := &summaries[i]
		// Pausing never blocks deletion: a ClusterSummary being deleted is not
		// paused, and loses the pause it got earlier, since sveltos does not
		// finalize a paused ClusterSummary. Sveltos deletes the ClusterSummaries
		// of a paused Profile only when the Profile is deleted, so this covers
		// one deleted by anything else while the ServiceSet stays paused.
		if !summary.DeletionTimestamp.IsZero() {
			if err := resumeTerminatingClusterSummary(ctx, rgnClient, summary); err != nil {
				return err
			}
			continue
		}
		// This is reapplied on every reconcile, which also restores the pause
		// should sveltos have dropped it while reconciling the Profile right
		// before the Profile pause took effect.
		if err := pauseClusterSummary(ctx, rgnClient, summary); err != nil {
			return err
		}
	}
	return nil
}

// resumeClusterSummaries resumes the ClusterSummaries of the Profile or ClusterProfile
// of the given ServiceSet. It must be called once the Profile has been unpaused. The
// ClusterSummaries are retriggered even if sveltos has already dropped their pause, which
// it does when it syncs them with the unpaused Profile, so that whatever was held back
// while paused gets applied.
//
// TODO(https://github.com/projectsveltos/addon-controller/issues/2152): remove
// once sveltos pauses the ClusterSummaries of a paused Profile itself.
func resumeClusterSummaries(ctx context.Context, rgnClient client.Client, serviceSet *kcmv1.ServiceSet) error {
	profile := newProfileObject(serviceSet)
	if err := rgnClient.Get(ctx, client.ObjectKeyFromObject(serviceSet), profile); err != nil {
		// a Profile just created, not yet in the cache, has no ClusterSummaries
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("failed to get Profile: %w", err)
	}

	summaries, err := listClusterSummaries(ctx, rgnClient, profile)
	if err != nil {
		return err
	}
	for i := range summaries {
		summary := &summaries[i]
		if err := resumeClusterSummary(ctx, rgnClient, summary); err != nil {
			return err
		}
	}
	return nil
}

// resumeTerminatingClusterSummaries resumes the ClusterSummaries of the given Profile or
// ClusterProfile that are being deleted: sveltos does not finalize a paused ClusterSummary,
// which would leave the Profile, and therefore the ServiceSet, never deleted. ClusterSummaries
// not being deleted are left paused, so that nothing gets deployed during the teardown.
//
// Sveltos drops the pause itself when it deletes the ClusterSummaries of a deleted Profile,
// since it syncs their annotations with the Profile's first; this covers any ClusterSummary
// deleted otherwise.
//
// TODO(https://github.com/projectsveltos/addon-controller/issues/2152): remove
// once sveltos pauses the ClusterSummaries of a paused Profile itself.
func resumeTerminatingClusterSummaries(ctx context.Context, rgnClient client.Client, profile client.Object) error {
	summaries, err := listClusterSummaries(ctx, rgnClient, profile)
	if err != nil {
		return err
	}
	for i := range summaries {
		summary := &summaries[i]
		if summary.DeletionTimestamp.IsZero() {
			continue
		}
		if err := resumeTerminatingClusterSummary(ctx, rgnClient, summary); err != nil {
			return err
		}
	}
	return nil
}

// resumeTerminatingClusterSummary resumes the given ClusterSummary, which is being deleted,
// if it is paused, so that sveltos can finalize it.
//
// TODO(https://github.com/projectsveltos/addon-controller/issues/2152): remove
// once sveltos pauses the ClusterSummaries of a paused Profile itself.
func resumeTerminatingClusterSummary(ctx context.Context, rgnClient client.Client, summary *addoncontrollerv1beta1.ClusterSummary) error {
	if _, paused := summary.GetAnnotations()[clusterapiv1.PausedAnnotation]; !paused {
		return nil
	}
	ctrl.LoggerFrom(ctx).Info("Resuming the terminating ClusterSummary so that sveltos can finalize it", "clusterSummary", client.ObjectKeyFromObject(summary))
	return resumeClusterSummary(ctx, rgnClient, summary)
}

// listClusterSummaries lists the ClusterSummaries sveltos created for the given Profile or
// ClusterProfile, selecting them by the labels sveltos sets on them. Unlike the Profile's
// matching cluster references, which sveltos clears when the Profile is deleted, the labels
// remain for as long as the ClusterSummaries do.
//
// TODO(https://github.com/projectsveltos/addon-controller/issues/2152): remove
// once sveltos pauses the ClusterSummaries of a paused Profile itself.
func listClusterSummaries(ctx context.Context, rgnClient client.Client, profile client.Object) ([]addoncontrollerv1beta1.ClusterSummary, error) {
	var opts []client.ListOption
	switch profile.(type) {
	case *addoncontrollerv1beta1.ClusterProfile:
		opts = append(opts, client.MatchingLabels{clusterops.ClusterProfileLabelName: profile.GetName()})
	case *addoncontrollerv1beta1.Profile:
		opts = append(opts,
			client.MatchingLabels{clusterops.ProfileLabelName: profile.GetName()},
			client.InNamespace(profile.GetNamespace()))
	default:
		return nil, fmt.Errorf("unsupported profile type: %T", profile)
	}

	summaries := new(addoncontrollerv1beta1.ClusterSummaryList)
	if err := rgnClient.List(ctx, summaries, opts...); err != nil {
		return nil, fmt.Errorf("failed to list ClusterSummaries of %s: %w", client.ObjectKeyFromObject(profile), err)
	}
	return summaries.Items, nil
}

// pauseClusterSummary sets the CAPI paused annotation on the given ClusterSummary,
// the only pause the sveltos ClusterSummary reconciler honours.
//
// TODO(https://github.com/projectsveltos/addon-controller/issues/2152): remove
// once sveltos pauses the ClusterSummaries of a paused Profile itself.
func pauseClusterSummary(ctx context.Context, rgnClient client.Client, summary *addoncontrollerv1beta1.ClusterSummary) error {
	if _, ok := summary.GetAnnotations()[clusterapiv1.PausedAnnotation]; ok {
		return nil
	}

	ctrl.LoggerFrom(ctx).Info("Pausing ClusterSummary", "clusterSummary", client.ObjectKeyFromObject(summary))
	// A merge patch touches only this annotation, so it neither conflicts with
	// nor reverts what sveltos writes to the ClusterSummary concurrently.
	patch := client.MergeFrom(summary.DeepCopy())
	setAnnotation(summary, clusterapiv1.PausedAnnotation, "true")
	if err := rgnClient.Patch(ctx, summary, patch); err != nil {
		return fmt.Errorf("failed to pause ClusterSummary %s: %w", client.ObjectKeyFromObject(summary), err)
	}
	return nil
}

// resumeClusterSummary removes the CAPI paused annotation from the given ClusterSummary.
//
// Removing it alone does not get the ClusterSummary reconciled: sveltos filters out
// ClusterSummary updates that change neither its spec nor its retrigger or redeploy
// annotations, and a paused ClusterSummary is not requeued. The retrigger annotation
// is therefore bumped along with it. The redeploy annotation is not used since it
// redeploys everything.
//
// TODO(https://github.com/projectsveltos/addon-controller/issues/2152): remove
// once sveltos pauses the ClusterSummaries of a paused Profile itself.
func resumeClusterSummary(ctx context.Context, rgnClient client.Client, summary *addoncontrollerv1beta1.ClusterSummary) error {
	ctrl.LoggerFrom(ctx).Info("Resuming ClusterSummary", "clusterSummary", client.ObjectKeyFromObject(summary))
	// A merge patch touches only these annotations, so it neither conflicts with
	// nor reverts what sveltos writes to the ClusterSummary concurrently.
	patch := client.MergeFrom(summary.DeepCopy())
	annotations := summary.GetAnnotations()
	delete(annotations, clusterapiv1.PausedAnnotation)
	summary.SetAnnotations(annotations)
	setAnnotation(summary, sveltosRetriggerAnnotation, time.Now().UTC().Format(time.RFC3339Nano))
	if err := rgnClient.Patch(ctx, summary, patch); err != nil {
		return fmt.Errorf("failed to resume ClusterSummary %s: %w", client.ObjectKeyFromObject(summary), err)
	}
	return nil
}

// setPausedCondition sets the Paused condition of the ServiceSet, emitting an event when the
// ServiceSet becomes paused or is resumed.
func (r *ServiceSetReconciler) setPausedCondition(serviceSet *kcmv1.ServiceSet, status metav1.ConditionStatus) {
	condition := findCondition(serviceSet, kcmv1.PausedCondition)
	wasPaused := condition.Status == metav1.ConditionTrue
	paused := status == metav1.ConditionTrue

	reason, message := kcmv1.NotPausedReason, kcmv1.ServiceSetNotPausedMessage
	if paused {
		reason, message = kcmv1.PausedReason, kcmv1.ServiceSetPausedMessage
	}
	updateCondition(serviceSet, condition, status, reason, message, r.timeFunc())

	switch {
	case paused && !wasPaused:
		record.Eventf(serviceSet, nil, kcmv1.ServiceSetPausedEvent, kcmv1.ServiceSetReconcileEventAction,
			"Reconciliation of services of ServiceSet %s is paused", serviceSet.Name)
	case !paused && wasPaused:
		record.Eventf(serviceSet, nil, kcmv1.ServiceSetResumedEvent, kcmv1.ServiceSetReconcileEventAction,
			"Reconciliation of services of ServiceSet %s is resumed", serviceSet.Name)
	}
}

// newProfileObject returns an empty ClusterProfile for a self-management ServiceSet,
// and an empty Profile otherwise.
func newProfileObject(serviceSet *kcmv1.ServiceSet) client.Object {
	if serviceSet.Spec.Provider.SelfManagement {
		return new(addoncontrollerv1beta1.ClusterProfile)
	}
	return new(addoncontrollerv1beta1.Profile)
}

func setAnnotation(obj metav1.Object, key, value string) {
	annotations := obj.GetAnnotations()
	if annotations == nil {
		annotations = make(map[string]string)
	}
	annotations[key] = value
	obj.SetAnnotations(annotations)
}
