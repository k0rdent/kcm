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
	"testing"
	"time"

	. "github.com/onsi/gomega"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clusterapiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
	conditionsutil "github.com/K0rdent/kcm/internal/util/conditions"
	testscheme "github.com/K0rdent/kcm/test/scheme"
)

const (
	rolloutOldVersion = "v1.36.3+k0s.1"
	rolloutNewVersion = "v1.36.4+k0s.0"
)

// rolloutObjects is the CAPI side of a ClusterDeployment "a" whose release asks for rolloutNewVersion:
// one controller and a MachineDeployment of two workers, every Machine done.
type rolloutObjects struct {
	cluster      *clusterapiv1.Cluster
	controlPlane *unstructured.Unstructured
	md           *clusterapiv1.MachineDeployment
	oldMS, newMS *clusterapiv1.MachineSet
	controller   *clusterapiv1.Machine
	workers      []*clusterapiv1.Machine
}

func newRolloutObjects(t *testing.T) *rolloutObjects {
	t.Helper()

	controlledBy := func(kind, name string) []metav1.OwnerReference {
		return []metav1.OwnerReference{{
			APIVersion: clusterapiv1.GroupVersion.String(), Kind: kind, Name: name, UID: types.UID(name), Controller: new(true),
		}}
	}
	template := func(version string) clusterapiv1.MachineTemplateSpec {
		return clusterapiv1.MachineTemplateSpec{Spec: clusterapiv1.MachineSpec{
			ClusterName: "a",
			Version:     version,
			Bootstrap: clusterapiv1.Bootstrap{ConfigRef: clusterapiv1.ContractVersionedObjectReference{
				APIGroup: "bootstrap.cluster.x-k8s.io", Kind: "K0sWorkerConfigTemplate", Name: "a-config",
			}},
			InfrastructureRef: clusterapiv1.ContractVersionedObjectReference{
				APIGroup: "infrastructure.cluster.x-k8s.io", Kind: "DockerMachineTemplate", Name: "a-infra",
			},
		}}
	}
	ofCluster := func() map[string]string { return map[string]string{clusterapiv1.ClusterNameLabel: "a"} }
	machineSet := func(name, version string) *clusterapiv1.MachineSet {
		return &clusterapiv1.MachineSet{
			Name: name, Namespace: pollerTestNamespace, UID: types.UID(name), Labels: ofCluster(),
			OwnerReferences: controlledBy("MachineDeployment", "a-md"),
			Spec:            clusterapiv1.MachineSetSpec{ClusterName: "a", Template: template(version)},
		}
	}
	machine := func(name, version string) *clusterapiv1.Machine {
		return &clusterapiv1.Machine{
			Name: name, Namespace: pollerTestNamespace, Labels: ofCluster(),
			Spec:   clusterapiv1.MachineSpec{ClusterName: "a", Version: version},
			Status: clusterapiv1.MachineStatus{Phase: string(clusterapiv1.MachinePhaseRunning)},
		}
	}

	o := &rolloutObjects{
		cluster: newCAPICluster(t, "a", getCAPIClusterReadyConditions()),
		controlPlane: &unstructured.Unstructured{Object: map[string]any{
			"metadata": map[string]any{"name": "a-cp", "namespace": pollerTestNamespace, "generation": int64(2)},
			"status": map[string]any{
				"observedGeneration": int64(2),
				"conditions": []any{map[string]any{
					"type": clusterapiv1.RollingOutCondition, "status": "False", "reason": clusterapiv1.NotRollingOutReason,
					"lastTransitionTime": "2026-12-17T10:00:00Z",
				}},
			},
		}},
		md: &clusterapiv1.MachineDeployment{
			Name: "a-md", Namespace: pollerTestNamespace, UID: "a-md",
			// no cluster name label: a new MachineDeployment has it only once Cluster API saw it
			Labels: map[string]string{kcmv1.FluxHelmChartNameKey: "a"},
			Spec:   clusterapiv1.MachineDeploymentSpec{ClusterName: "a", Replicas: new(int32(2)), Template: template(rolloutNewVersion)},
		},
		oldMS:      machineSet("a-md-old", rolloutOldVersion),
		newMS:      machineSet("a-md-new", rolloutNewVersion),
		controller: machine("a-cp-0", rolloutNewVersion),
		workers:    []*clusterapiv1.Machine{machine("a-md-0", rolloutNewVersion), machine("a-md-1", rolloutNewVersion)},
	}
	o.cluster.Spec.ControlPlaneRef = clusterapiv1.ContractVersionedObjectReference{
		APIGroup: capiControlPlaneGroup, Kind: "K0sControlPlane", Name: "a-cp",
	}
	o.controlPlane.SetGroupVersionKind(schema.GroupVersionKind{Group: capiControlPlaneGroup, Version: "v1beta2", Kind: "K0sControlPlane"})
	o.controller.Labels[clusterapiv1.MachineControlPlaneLabel] = ""
	for _, w := range o.workers {
		w.OwnerReferences = controlledBy("MachineSet", "a-md-new")
	}
	return o
}

// onOldVersion puts worker i back to where it is before its turn in the rollout.
func (o *rolloutObjects) onOldVersion(i int) {
	o.workers[i].Spec.Version = rolloutOldVersion
	o.workers[i].OwnerReferences[0].Name, o.workers[i].OwnerReferences[0].UID = o.oldMS.Name, o.oldMS.UID
}

func (o *rolloutObjects) setControlPlaneCondition(typ, status string) {
	utilruntime.Must(unstructured.SetNestedSlice(o.controlPlane.Object, []any{map[string]any{
		"type": typ, "status": status, "reason": typ, "lastTransitionTime": "2026-12-17T10:00:00Z",
	}}, "status", "conditions"))
}

func (o *rolloutObjects) client(funcs interceptor.Funcs) client.Client {
	controlPlaneGV := schema.GroupVersion{Group: capiControlPlaneGroup, Version: "v1beta2"}
	mapper := apimeta.NewDefaultRESTMapper([]schema.GroupVersion{controlPlaneGV})
	mapper.Add(controlPlaneGV.WithKind("K0sControlPlane"), apimeta.RESTScopeNamespace)
	for _, kind := range []string{"Cluster", "Machine", "MachineSet", "MachineDeployment"} {
		mapper.Add(clusterapiv1.GroupVersion.WithKind(kind), apimeta.RESTScopeNamespace)
	}

	// its own scheme: the fake client adds the kind of an unstructured object to it
	scheme := runtime.NewScheme()
	utilruntime.Must(clusterapiv1.AddToScheme(scheme))

	objs := []client.Object{o.cluster, o.oldMS, o.newMS}
	if o.controlPlane != nil {
		objs = append(objs, o.controlPlane)
	}
	if o.md != nil {
		objs = append(objs, o.md)
	}
	if o.controller != nil {
		objs = append(objs, o.controller)
	}
	for _, w := range o.workers {
		objs = append(objs, w)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(mapper).WithObjects(objs...).WithInterceptorFuncs(funcs).Build()
}

func Test_aggregateCapiConditions_rollout(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		change func(*rolloutObjects)
		// what the message of the condition has to name; empty if the rollout is done
		wantPending string
	}{
		"every Machine is up to date": {},
		"the MachineDeployment changed, Cluster API has not reacted yet": {
			change: func(o *rolloutObjects) {
				o.onOldVersion(0)
				o.onOldVersion(1)
				// what its controller may still say about the state before the change
				o.md.Generation, o.md.Status.ObservedGeneration = 2, 2
				o.md.Status.UpToDateReplicas = new(int32(2))
			},
			wantPending: "MachineDeployment a-md has 2 Machines, 0 of them up to date and running, 2 desired",
		},
		"one worker is still on the old version": {
			change:      func(o *rolloutObjects) { o.onOldVersion(1) },
			wantPending: "2 Machines, 1 of them up to date",
		},
		"only the infrastructure template changed": {
			change:      func(o *rolloutObjects) { o.md.Spec.Template.Spec.InfrastructureRef.Name = "a-infra-2" },
			wantPending: "2 Machines, 0 of them up to date",
		},
		"only the bootstrap template changed": {
			change:      func(o *rolloutObjects) { o.md.Spec.Template.Spec.Bootstrap.ConfigRef.Name = "a-config-2" },
			wantPending: "2 Machines, 0 of them up to date",
		},
		"a template field that replaces no Machine changed": {
			change: func(o *rolloutObjects) {
				o.md.Spec.Template.Labels = map[string]string{"new": "label"}
				o.md.Spec.Template.Spec.Deletion.NodeDrainTimeoutSeconds = new(int32(60))
			},
		},
		"a worker is being updated in place": {
			change: func(o *rolloutObjects) {
				// its phase still says Running at the start
				o.workers[1].Annotations = map[string]string{clusterapiv1.UpdateInProgressAnnotation: ""}
			},
			wantPending: "2 Machines, 1 of them up to date and running",
		},
		"a worker of the new MachineSet does not have its version yet": {
			change:      func(o *rolloutObjects) { o.workers[1].Spec.Version = rolloutOldVersion },
			wantPending: "2 Machines, 1 of them up to date and running",
		},
		"a replaced worker is still being deleted": {
			change: func(o *rolloutObjects) {
				old := o.workers[1].DeepCopy()
				old.Name, old.Finalizers, old.DeletionTimestamp = "a-md-2", []string{"test/keep"}, new(metav1.Now())
				o.workers = append(o.workers, old)
			},
			wantPending: "3 Machines, 2 of them up to date and running, 2 desired",
		},
		"a new worker is not running yet": {
			change:      func(o *rolloutObjects) { o.workers[0].Status.Phase = string(clusterapiv1.MachinePhaseProvisioned) },
			wantPending: "2 Machines, 1 of them up to date and running",
		},
		"scaled up, the new worker does not exist yet": {
			change:      func(o *rolloutObjects) { o.md.Spec.Replicas = new(int32(3)) },
			wantPending: "2 Machines, 2 of them up to date and running, 3 desired",
		},
		"scaled to zero": {
			change: func(o *rolloutObjects) { o.md.Spec.Replicas, o.workers = new(int32(0)), nil },
		},
		"OnDelete: Machines on the old version are not waited for": {
			change: func(o *rolloutObjects) {
				o.md.Spec.Rollout.Strategy.Type = clusterapiv1.OnDeleteMachineDeploymentStrategyType
				o.onOldVersion(0)
			},
		},
		"OnDelete: nor are those from before an elapsed rollout.after": {
			change: func(o *rolloutObjects) {
				o.md.Spec.Rollout.Strategy.Type = clusterapiv1.OnDeleteMachineDeploymentStrategyType
				o.md.Spec.Rollout.After = metav1.NewTime(time.Now().Add(-time.Minute))
			},
		},
		"rollout.after has elapsed, the Machines with the same template are still to be replaced": {
			change: func(o *rolloutObjects) {
				o.newMS.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Hour))
				o.md.Spec.Rollout.After = metav1.NewTime(time.Now().Add(-time.Minute))
			},
			wantPending: "2 Machines, 0 of them up to date",
		},
		"rollout.after has elapsed, one Machine is replaced": {
			change: func(o *rolloutObjects) {
				// the same template twice: before and after
				o.oldMS.Spec.Template = *o.newMS.Spec.Template.DeepCopy()
				o.oldMS.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Hour))
				o.newMS.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Minute))
				o.md.Spec.Rollout.After = metav1.NewTime(time.Now().Add(-2 * time.Minute))
				o.onOldVersion(0)
				o.workers[0].Spec.Version = rolloutNewVersion
			},
			wantPending: "2 Machines, 1 of them up to date",
		},
		"rollout.after has not elapsed": {
			change: func(o *rolloutObjects) {
				o.newMS.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Hour))
				o.md.Spec.Rollout.After = metav1.NewTime(time.Now().Add(time.Hour))
			},
		},
		"the release has no workers anymore, Cluster API has not deleted a Machine yet": {
			change: func(o *rolloutObjects) {
				o.md.Finalizers, o.md.DeletionTimestamp = []string{"test/keep"}, new(metav1.Now())
			},
			wantPending: "MachineDeployment a-md is being deleted, 2 of its Machines are left",
		},
		"a Machine outlives its MachineDeployment": {
			change: func(o *rolloutObjects) {
				o.md, o.workers = nil, o.workers[:1]
				o.workers[0].Finalizers, o.workers[0].DeletionTimestamp = []string{"test/keep"}, new(metav1.Now())
			},
			wantPending: "Machine a-md-0 is Deleting",
		},
		"more is pending than the condition names": {
			change: func(o *rolloutObjects) {
				worker := o.workers[0]
				o.md, o.workers = nil, nil
				for i := range maxRolloutDetails + 5 {
					w := worker.DeepCopy()
					w.Name = fmt.Sprintf("w-%02d", i)
					w.Finalizers, w.DeletionTimestamp = []string{"test/keep"}, new(metav1.Now())
					o.workers = append(o.workers, w)
				}
			},
			wantPending: "Machine w-09 is Deleting; and 5 more",
		},
		"Machines without a MachineDeployment": {
			change: func(o *rolloutObjects) {
				o.md = nil
				for _, w := range o.workers {
					w.OwnerReferences = nil
				}
			},
		},
		"no MachineDeployment": {
			change: func(o *rolloutObjects) { o.md, o.workers = nil, nil },
		},
		"the control plane has not observed its change": {
			change:      func(o *rolloutObjects) { o.controlPlane.SetGeneration(3) },
			wantPending: "K0sControlPlane a-cp has not applied its latest changes yet",
		},
		"the control plane rolls out": {
			change:      func(o *rolloutObjects) { o.setControlPlaneCondition(clusterapiv1.RollingOutCondition, "True") },
			wantPending: "K0sControlPlane a-cp: RollingOut",
		},
		"the control plane scales up": {
			change:      func(o *rolloutObjects) { o.setControlPlaneCondition(clusterapiv1.ScalingUpCondition, "True") },
			wantPending: "K0sControlPlane a-cp: ScalingUp",
		},
		"the last controller is being updated in place, the control plane reports no rollout": {
			change: func(o *rolloutObjects) {
				o.controller.Annotations = map[string]string{clusterapiv1.UpdateInProgressAnnotation: ""}
			},
			wantPending: "control plane Machine a-cp-0 is Updating",
		},
		"a control plane without observedGeneration and conditions": {
			change: func(o *rolloutObjects) { o.controlPlane.Object["status"] = map[string]any{"ready": true} },
		},
		"the control plane does not exist": {
			change:      func(o *rolloutObjects) { o.controlPlane = nil },
			wantPending: "K0sControlPlane a-cp does not exist",
		},
		"a control plane of another API group is not read": {
			change: func(o *rolloutObjects) {
				o.cluster.Spec.ControlPlaneRef.APIGroup, o.cluster.Spec.ControlPlaneRef.Kind = "infrastructure.cluster.x-k8s.io", "GCPManagedControlPlane"
				o.controlPlane, o.controller = nil, nil
			},
		},
	}

	for name, tc := range tests {
		for _, regional := range []bool{false, true} {
			t.Run(name+map[bool]string{true: ", regional"}[regional], func(t *testing.T) {
				t.Parallel()
				g := NewWithT(t)

				objs := newRolloutObjects(t)
				if tc.change != nil {
					tc.change(objs)
				}
				current := objs.client(interceptor.Funcs{})
				// the cache has the same Cluster, but none of the changes to the other objects yet
				cached := newRolloutObjects(t)
				cached.cluster = objs.cluster.DeepCopy()
				stale := cached.client(interceptor.Funcs{})

				cd := newClusterDeployment(t, "a", func(cd *kcmv2.ClusterDeployment) { cd.Generation = 5 })
				r := &ClusterDeploymentReconciler{MgmtClient: stale, APIReader: current}
				scope := &clusterScope{cd: cd, rgnClient: stale}
				if regional {
					r.APIReader = nil
					scope.region, scope.rgnClient = &kcmv1.Region{Name: "r"}, current
				}

				requeue, err := r.aggregateCapiConditions(t.Context(), scope)
				g.Expect(err).NotTo(HaveOccurred())

				cond := apimeta.FindStatusCondition(cd.Status.Conditions, kcmv1.CAPIClusterSummaryCondition)
				g.Expect(cond).NotTo(BeNil())
				g.Expect(cond.ObservedGeneration).To(Equal(int64(5)))
				if tc.wantPending == "" {
					g.Expect(cond.Status).To(Equal(metav1.ConditionTrue), cond.Message)
					g.Expect(requeue).To(BeFalse())
					return
				}
				g.Expect(cond.Status).To(Equal(metav1.ConditionFalse))
				g.Expect(cond.Reason).To(Equal(kcmv1.CAPIClusterRollingOutReason))
				g.Expect(cond.Message).To(ContainSubstring(tc.wantPending))
				g.Expect(requeue).To(BeTrue(), "nothing else brings the reconciler back when the rollout ends")
			})
		}
	}
}

func Test_aggregateCapiConditions_rolloutReadOrder(t *testing.T) {
	t.Parallel()
	g := NewWithT(t)

	// the update of the last controller starts right after the control plane was read
	objs := newRolloutObjects(t)
	cl := objs.client(interceptor.Funcs{
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if err := cl.Get(ctx, key, obj, opts...); err != nil || key.Name != "a-cp" {
				return err
			}
			m := new(clusterapiv1.Machine)
			if err := cl.Get(ctx, client.ObjectKeyFromObject(objs.controller), m); err != nil {
				return err
			}
			m.Annotations = map[string]string{clusterapiv1.UpdateInProgressAnnotation: ""}
			return cl.Update(ctx, m)
		},
	})

	cd := newClusterDeployment(t, "a")
	requeue, err := (&ClusterDeploymentReconciler{APIReader: cl}).aggregateCapiConditions(t.Context(), &clusterScope{cd: cd, rgnClient: cl})
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(requeue).To(BeTrue())
}

func Test_aggregateCapiConditions_rolloutUnknown(t *testing.T) {
	t.Parallel()

	rollingOut := metav1.Condition{
		Type: kcmv1.CAPIClusterSummaryCondition, Status: metav1.ConditionFalse, Reason: kcmv1.CAPIClusterRollingOutReason,
		Message: "control plane Machine a-cp-0 is Updating", ObservedGeneration: 2,
	}
	for name, tc := range map[string]struct {
		stored *metav1.Condition
		want   metav1.Condition // Type, Status, Reason and Message compared
	}{
		// a True one may come from before the HelmRelease applied the generation: Ready must not survive on it
		"True for an older generation": {
			stored: &metav1.Condition{Type: kcmv1.CAPIClusterSummaryCondition, Status: metav1.ConditionTrue, Reason: "InfoReported", ObservedGeneration: 1},
			want:   metav1.Condition{Status: metav1.ConditionUnknown, Reason: kcmv1.ProgressingReason},
		},
		"True for the current generation": {
			stored: &metav1.Condition{Type: kcmv1.CAPIClusterSummaryCondition, Status: metav1.ConditionTrue, Reason: "InfoReported", ObservedGeneration: 2},
			want:   metav1.Condition{Status: metav1.ConditionUnknown, Reason: kcmv1.ProgressingReason},
		},
		"none": {
			want: metav1.Condition{Status: metav1.ConditionUnknown, Reason: kcmv1.ProgressingReason},
		},
		"RollingOut, kept as it is": {
			stored: &rollingOut,
			want:   rollingOut,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := NewWithT(t)

			cl := newRolloutObjects(t).client(interceptor.Funcs{
				List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
					if _, ok := list.(*clusterapiv1.MachineList); ok {
						return errors.New("boom")
					}
					return cl.List(ctx, list, opts...)
				},
			})

			cd := newClusterDeployment(t, "a")
			cd.Generation = 2
			if tc.stored != nil {
				apimeta.SetStatusCondition(&cd.Status.Conditions, *tc.stored)
			}
			_, err := (&ClusterDeploymentReconciler{APIReader: cl}).aggregateCapiConditions(t.Context(), &clusterScope{cd: cd, rgnClient: cl})
			g.Expect(err).To(MatchError(ContainSubstring("failed to check the rollout of CAPI Cluster default/a: failed to list Machines: boom")))

			got := apimeta.FindStatusCondition(cd.Status.Conditions, kcmv1.CAPIClusterSummaryCondition)
			g.Expect(got).NotTo(BeNil())
			g.Expect(got.Status).To(Equal(tc.want.Status))
			g.Expect(got.Reason).To(Equal(tc.want.Reason))
			if tc.want.Message != "" {
				g.Expect(got.Message).To(Equal(tc.want.Message))
			}
			// the error is logged by the caller, not written to the status
			g.Expect(got.Message).NotTo(ContainSubstring("boom"))
			g.Expect(conditionsutil.UpdateReadyCondition(cd.Status.Conditions, cd.Generation, handleClusterDeploymentFailedConditions)).
				NotTo(ContainElement(HaveField("Status", metav1.ConditionTrue)), "no condition, Ready included, may read True")
		})
	}
}

func Test_Reconcile_notReadyForGenerationNotReconciled(t *testing.T) {
	t.Parallel()

	ready := func(typ string) metav1.Condition {
		return metav1.Condition{Type: typ, Status: metav1.ConditionTrue, Reason: kcmv1.SucceededReason, ObservedGeneration: 1}
	}

	tests := map[string]struct {
		mutate     func(*kcmv2.ClusterDeployment)
		wantStatus metav1.ConditionStatus
	}{
		"changed since the HelmRelease was reconciled": {
			mutate:     func(cd *kcmv2.ClusterDeployment) { cd.Generation = 2 },
			wantStatus: metav1.ConditionUnknown,
		},
		"not changed": {
			mutate:     func(cd *kcmv2.ClusterDeployment) { cd.Generation = 1 },
			wantStatus: metav1.ConditionTrue,
		},
		"dry run, which reconciles no HelmRelease": {
			mutate:     func(cd *kcmv2.ClusterDeployment) { cd.Generation, cd.Spec.DryRun = 2, true },
			wantStatus: metav1.ConditionTrue,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := NewWithT(t)

			cd := newClusterDeployment(t, "a", tc.mutate)
			cd.Status.Conditions = []metav1.Condition{ready(kcmv1.HelmReleaseReadyCondition), ready(kcmv1.CAPIClusterSummaryCondition), ready(kcmv1.ReadyCondition)}
			// the missing Region ends the reconcile before it gets to the HelmRelease
			cl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).
				WithObjects(&kcmv1.Management{Name: kcmv1.ManagementName}, newCredential(t, "a", "gone"), cd).
				WithStatusSubresource(&kcmv2.ClusterDeployment{}).
				WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
				Build()

			_, err := (&ClusterDeploymentReconciler{MgmtClient: cl}).Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cd)})
			g.Expect(err).To(MatchError(ContainSubstring("failed to get gone region")))

			got := new(kcmv2.ClusterDeployment)
			g.Expect(cl.Get(t.Context(), client.ObjectKeyFromObject(cd), got)).To(Succeed())
			g.Expect(got.Status.ObservedGeneration).To(Equal(cd.Generation))
			cond := apimeta.FindStatusCondition(got.Status.Conditions, kcmv1.ReadyCondition)
			g.Expect(cond).NotTo(BeNil())
			g.Expect(cond.Status).To(Equal(tc.wantStatus), cond.Message)
		})
	}
}
