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
	"context"
	"errors"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clusterapiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/cluster-api/core/reconcilers/machinedeployment/mdutil"
	capiconditions "sigs.k8s.io/cluster-api/util/conditions"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
	conditionsutil "github.com/K0rdent/kcm/internal/util/conditions"
	pointerutil "github.com/K0rdent/kcm/internal/util/pointer"
)

// capiControlPlaneGroup is the API group of the control planes whose rollout is checked. Those of other
// groups (AKS, GKE) have no Machines and report no rollout.
const capiControlPlaneGroup = "controlplane.cluster.x-k8s.io"

// capiClusterSummary returns the CAPIClusterSummary condition of cd: the summary of the conditions of
// cluster, not True before every Machine runs what the release of cd asks for.
func (r *ClusterDeploymentReconciler) capiClusterSummary(ctx context.Context, scope *clusterScope, cluster *clusterapiv1.Cluster) (*metav1.Condition, error) {
	cd := scope.cd
	condition, err := conditionsutil.GetCAPIClusterSummaryCondition(cd, cluster)
	if err != nil {
		return nil, err // already wrapped
	}
	if condition.Status != metav1.ConditionTrue || !cd.DeletionTimestamp.IsZero() {
		return condition, nil
	}

	// the client of a region has no cache
	reader := client.Reader(scope.rgnClient)
	if scope.region == nil {
		reader = r.APIReader
	}
	pending, err := capiRolloutPending(ctx, reader, scope.rgnClient.RESTMapper(), cd, cluster)
	if err != nil {
		return nil, fmt.Errorf("%w of CAPI Cluster %s: %w", errRolloutCheck, client.ObjectKeyFromObject(cluster), err)
	}
	if len(pending) > 0 {
		condition.Status = metav1.ConditionFalse
		condition.Reason = kcmv1.CAPIClusterRollingOutReason
		condition.Message = rolloutMessage(pending)
	}
	return condition, nil
}

// errRolloutCheck is the error of a rollout check that could not be made. It leaves the CAPIClusterSummary
// condition as it is, unless that one is True: see setRolloutUnchecked.
var errRolloutCheck = errors.New("failed to check the rollout")

// setRolloutUnchecked sets the CAPIClusterSummary condition in conditions to Unknown after a failed rollout
// check if it is True or missing, and leaves it as it is otherwise. A True one is not kept: it may have been
// computed before the HelmRelease applied the current generation, so it could report Ready while the Machines
// roll out. The error itself is returned to the caller and logged, not written to the status.
func setRolloutUnchecked(conditions *[]metav1.Condition, generation int64) {
	if cond := apimeta.FindStatusCondition(*conditions, kcmv1.CAPIClusterSummaryCondition); cond != nil && cond.Status != metav1.ConditionTrue {
		return
	}
	apimeta.SetStatusCondition(conditions, metav1.Condition{
		Type:               kcmv1.CAPIClusterSummaryCondition,
		Status:             metav1.ConditionUnknown,
		Reason:             kcmv1.ProgressingReason,
		ObservedGeneration: generation,
		Message:            "Could not check whether every Machine is rolled out, retrying",
	})
}

// maxRolloutDetails is how many pending items the condition names. Its message has a maximum length, and an
// update of the status with a longer one is refused.
const maxRolloutDetails = 10

func rolloutMessage(pending []string) string {
	if more := len(pending) - maxRolloutDetails; more > 0 {
		return fmt.Sprintf("%s; and %d more", strings.Join(pending[:maxRolloutDetails], "; "), more)
	}
	return strings.Join(pending, "; ")
}

// capiRolloutPending returns what is left to do before every Machine of cluster runs what the release of
// cd asks for, nothing if they all do.
//
// The conditions of cluster do not tell: during a rollout the Machines that wait for their turn are still
// available, on the old version. Neither do the observedGeneration, the replica counts and the RollingOut
// condition of a MachineDeployment, which its controller may write before the Machines' own state is in
// them. So the Machines are compared with what their MachineDeployment asks for.
//
// The reader must not be a cache, which could still hold the objects from before the release. The control
// plane is read before the Machines: one that reports no rollout has marked every Machine it updates.
func capiRolloutPending(ctx context.Context, reader client.Reader, mapper apimeta.RESTMapper, cd *kcmv2.ClusterDeployment, cluster *clusterapiv1.Cluster) ([]string, error) {
	pending, err := capiControlPlanePending(ctx, reader, mapper, cluster)
	if err != nil {
		return nil, err
	}

	// by the label of the release, the one of the Cluster is missing on a new MachineDeployment
	mds := new(clusterapiv1.MachineDeploymentList)
	if err := reader.List(ctx, mds, client.InNamespace(cd.Namespace), client.MatchingLabels{kcmv1.FluxHelmChartNameKey: cd.Name}); err != nil {
		return nil, fmt.Errorf("failed to list MachineDeployments: %w", err)
	}

	ofCluster := []client.ListOption{client.InNamespace(cluster.Namespace), client.MatchingLabels{clusterapiv1.ClusterNameLabel: cluster.Name}}
	machineSets := make(map[types.UID]*clusterapiv1.MachineSet)
	if len(mds.Items) > 0 {
		list := new(clusterapiv1.MachineSetList)
		if err := reader.List(ctx, list, ofCluster...); err != nil {
			return nil, fmt.Errorf("failed to list MachineSets: %w", err)
		}
		for i := range list.Items {
			machineSets[list.Items[i].UID] = &list.Items[i]
		}
	}

	machines := new(clusterapiv1.MachineList)
	if err := reader.List(ctx, machines, ofCluster...); err != nil {
		return nil, fmt.Errorf("failed to list Machines: %w", err)
	}

	// UID of the MachineDeployment -> its Machines
	workers := make(map[types.UID][]*clusterapiv1.Machine, len(mds.Items))
	for i := range mds.Items {
		workers[mds.Items[i].UID] = nil
	}
	for i := range machines.Items {
		m := &machines.Items[i]
		if _, ok := m.Labels[clusterapiv1.MachineControlPlaneLabel]; ok {
			if !isMachineSettled(m) {
				pending = append(pending, fmt.Sprintf("control plane Machine %s is %s", m.Name, machineState(m)))
			}
			continue
		}
		mdUID := machineDeploymentUIDOf(m, machineSets)
		if _, ok := workers[mdUID]; ok {
			workers[mdUID] = append(workers[mdUID], m)
		} else if !m.DeletionTimestamp.IsZero() {
			// the release does not have to bring its Machines in a MachineDeployment
			pending = append(pending, fmt.Sprintf("Machine %s is %s", m.Name, machineState(m)))
		}
	}

	for i := range mds.Items {
		md := &mds.Items[i]
		if !md.DeletionTimestamp.IsZero() {
			// e.g. a release without workers anymore; it stays until its last Machine is gone
			pending = append(pending, fmt.Sprintf("MachineDeployment %s is being deleted, %d of its Machines are left", md.Name, len(workers[md.UID])))
			continue
		}

		current := currentMachineSetOf(md, machineSets)
		done := 0
		for _, m := range workers[md.UID] {
			if isMachineSettled(m) && isWorkerUpToDate(md, current, m) {
				done++
			}
		}
		desired, actual := int(pointerutil.Deref(md.Spec.Replicas, 1)), len(workers[md.UID])
		if done != desired || actual != desired {
			pending = append(pending, fmt.Sprintf("MachineDeployment %s has %d Machines, %d of them up to date and running, %d desired", md.Name, actual, done, desired))
		}
	}

	return pending, nil
}

// capiControlPlanePending returns what the control plane of cluster itself reports as not done. One that
// reports neither its observedGeneration nor these conditions has nothing pending here.
func capiControlPlanePending(ctx context.Context, reader client.Reader, mapper apimeta.RESTMapper, cluster *clusterapiv1.Cluster) ([]string, error) {
	ref := cluster.Spec.ControlPlaneRef
	if !ref.IsDefined() || ref.APIGroup != capiControlPlaneGroup {
		return nil, nil
	}

	mapping, err := mapper.RESTMapping(schema.GroupKind{Group: ref.APIGroup, Kind: ref.Kind})
	if err != nil {
		return nil, fmt.Errorf("failed to get the API version of %s: %w", ref.Kind, err)
	}

	cp := new(unstructured.Unstructured)
	cp.SetGroupVersionKind(mapping.GroupVersionKind)
	if err := reader.Get(ctx, client.ObjectKey{Namespace: cluster.Namespace, Name: ref.Name}, cp); err != nil {
		if apierrors.IsNotFound(err) {
			return []string{fmt.Sprintf("%s %s does not exist", ref.Kind, ref.Name)}, nil
		}
		return nil, fmt.Errorf("failed to get %s %s: %w", ref.Kind, ref.Name, err)
	}

	observed, found, err := unstructured.NestedInt64(cp.Object, "status", "observedGeneration")
	if err != nil {
		return nil, fmt.Errorf("failed to read the observedGeneration of %s %s: %w", ref.Kind, ref.Name, err)
	}
	if found && observed < cp.GetGeneration() {
		return []string{fmt.Sprintf("%s %s has not applied its latest changes yet", ref.Kind, ref.Name)}, nil
	}

	var pending []string
	for _, typ := range []string{clusterapiv1.RollingOutCondition, clusterapiv1.ScalingUpCondition, clusterapiv1.ScalingDownCondition} {
		cond, err := capiconditions.UnstructuredGet(cp, typ)
		if err != nil {
			return nil, fmt.Errorf("failed to read the %s condition of %s %s: %w", typ, ref.Kind, ref.Name, err)
		}
		if cond != nil && cond.Status == metav1.ConditionTrue {
			pending = append(pending, fmt.Sprintf("%s %s: %s", ref.Kind, ref.Name, typ))
		}
	}
	return pending, nil
}

// machineDeploymentUIDOf returns the UID of the MachineDeployment m belongs to, empty if there is none or its
// MachineSet is not in machineSets.
func machineDeploymentUIDOf(m *clusterapiv1.Machine, machineSets map[types.UID]*clusterapiv1.MachineSet) types.UID {
	if owner := metav1.GetControllerOfNoCopy(m); owner != nil {
		if ms := machineSets[owner.UID]; ms != nil {
			if owner := metav1.GetControllerOfNoCopy(ms); owner != nil {
				return owner.UID
			}
		}
	}
	return ""
}

// currentMachineSetOf returns the MachineSet that Cluster API rolls the Machines of md out to, nil if it has
// yet to create it. It is Cluster API's own decision: the template counts, and an elapsed spec.rollout.after.
func currentMachineSetOf(md *clusterapiv1.MachineDeployment, machineSets map[types.UID]*clusterapiv1.MachineSet) *clusterapiv1.MachineSet {
	owned := make([]*clusterapiv1.MachineSet, 0, len(machineSets))
	for _, ms := range machineSets {
		if metav1.IsControlledBy(ms, md) {
			owned = append(owned, ms)
		}
	}
	current, _, _, _ := mdutil.FindNewAndOldMachineSets(md, owned, metav1.Now()) //nolint:dogsled // the rest explains the decision
	return current
}

// isWorkerUpToDate reports whether m belongs to current, the MachineSet md rolls out to, and has the version
// md asks for. With the OnDelete strategy Cluster API replaces no Machine by itself, so an older one is not
// waited for.
func isWorkerUpToDate(md *clusterapiv1.MachineDeployment, current *clusterapiv1.MachineSet, m *clusterapiv1.Machine) bool {
	if md.Spec.Rollout.Strategy.Type == clusterapiv1.OnDeleteMachineDeploymentStrategyType {
		return true
	}
	return current != nil && metav1.IsControlledBy(m, current) && m.Spec.Version == md.Spec.Template.Spec.Version
}

// isMachineSettled reports whether m runs and is neither being updated in place nor deleted.
func isMachineSettled(m *clusterapiv1.Machine) bool {
	return machineState(m) == string(clusterapiv1.MachinePhaseRunning)
}

// machineState returns the phase of m. The start of an in-place update and of a deletion are visible on m
// before its controller writes the phase.
func machineState(m *clusterapiv1.Machine) string {
	if !m.DeletionTimestamp.IsZero() {
		return string(clusterapiv1.MachinePhaseDeleting)
	}
	if _, ok := m.Annotations[clusterapiv1.UpdateInProgressAnnotation]; ok {
		return string(clusterapiv1.MachinePhaseUpdating)
	}
	return string(m.Status.GetTypedPhase())
}
