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

	addoncontrollerv1beta1 "github.com/projectsveltos/addon-controller/api/v1beta1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Orphaning the services of a ServiceSet relies on sveltos leaving what a ClusterSummary
// deployed in place when the ClusterSummary is deleted with its StopMatchingBehavior set to
// LeavePolicies: Helm releases are not uninstalled, and other resources are kept, with the
// labels and annotations through which sveltos tracks their owner removed, so that any
// Profile deploying them later adopts them instead of reporting a conflict.
//
// Sveltos reads StopMatchingBehavior from the copy of the Profile spec held by each
// ClusterSummary, not from the Profile, and does not copy the Profile spec to its
// ClusterSummaries when the Profile is deleted, nor while the Profile is paused. Setting
// LeavePolicies on the Profile alone is therefore not enough: it is set on its
// ClusterSummaries as well, and the Profile is deleted only once all of them hold it.

// leaveServicesOnDelete sets StopMatchingBehavior to LeavePolicies on the given Profile or
// ClusterProfile and on its ClusterSummaries, so that deleting them leaves the services in
// place. It reports whether all of them already held it, that is whether nothing had to be
// changed: the caller deletes the Profile only then, on a later reconcile than the one that
// made the changes, so that a ClusterSummary that sveltos rewrote from a stale copy of the
// Profile in the meantime is caught and set again.
//
// The ClusterSummaries are patched directly rather than left for sveltos to update from the
// Profile: sveltos does not propagate the change of a paused Profile, and a paused
// ClusterSummary deploys nothing when its spec changes. Of a Profile that is not paused,
// sveltos copies the same value to its ClusterSummaries anyway.
func leaveServicesOnDelete(ctx context.Context, rgnClient client.Client, profile client.Object) (settled bool, _ error) {
	settled = true

	spec, err := specOfProfile(profile)
	if err != nil {
		return false, err
	}
	if spec.StopMatchingBehavior != addoncontrollerv1beta1.LeavePolicies {
		settled = false
		ctrl.LoggerFrom(ctx).Info("Setting the Profile to leave the services in place on deletion", "profile", client.ObjectKeyFromObject(profile))
		original, ok := profile.DeepCopyObject().(client.Object)
		if !ok {
			return false, fmt.Errorf("unexpected type %T of a deep copy of Profile", original)
		}
		// A merge patch touches only this field, so it neither conflicts with nor
		// reverts what sveltos writes to the Profile concurrently.
		patch := client.MergeFrom(original)
		spec.StopMatchingBehavior = addoncontrollerv1beta1.LeavePolicies
		if err := rgnClient.Patch(ctx, profile, patch); err != nil {
			return false, fmt.Errorf("failed to set the Profile %s to leave the services in place: %w", client.ObjectKeyFromObject(profile), err)
		}
	}

	summaries, err := listClusterSummaries(ctx, rgnClient, profile)
	if err != nil {
		return false, err
	}
	for i := range summaries {
		summary := &summaries[i]
		if summary.Spec.ClusterProfileSpec.StopMatchingBehavior == addoncontrollerv1beta1.LeavePolicies {
			continue
		}
		settled = false
		ctrl.LoggerFrom(ctx).Info("Setting the ClusterSummary to leave the services in place on deletion", "clusterSummary", client.ObjectKeyFromObject(summary))
		patch := client.MergeFrom(summary.DeepCopy())
		summary.Spec.ClusterProfileSpec.StopMatchingBehavior = addoncontrollerv1beta1.LeavePolicies
		if err := rgnClient.Patch(ctx, summary, patch); err != nil {
			return false, fmt.Errorf("failed to set the ClusterSummary %s to leave the services in place: %w", client.ObjectKeyFromObject(summary), err)
		}
	}

	return settled, nil
}

// specOfProfile returns the spec of the given Profile or ClusterProfile.
func specOfProfile(profile client.Object) (*addoncontrollerv1beta1.Spec, error) {
	switch p := profile.(type) {
	case *addoncontrollerv1beta1.Profile:
		return &p.Spec, nil
	case *addoncontrollerv1beta1.ClusterProfile:
		return &p.Spec, nil
	default:
		return nil, fmt.Errorf("unsupported profile type: %T", profile)
	}
}
