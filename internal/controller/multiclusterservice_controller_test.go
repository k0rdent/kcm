// Copyright 2024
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
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	helmcontrollerv2 "github.com/fluxcd/helm-controller/api/v2"
	fluxmeta "github.com/fluxcd/pkg/apis/meta"
	sourcev1 "github.com/fluxcd/source-controller/api/v1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	libsveltosv1beta1 "github.com/projectsveltos/libsveltos/api/v1beta1"
	"helm.sh/helm/v3/pkg/chart"
	corev1 "k8s.io/api/core/v1"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	"github.com/K0rdent/kcm/internal/serviceset"
	kubeutil "github.com/K0rdent/kcm/internal/util/kube"
	testscheme "github.com/K0rdent/kcm/test/scheme"
)

// createFailingSelfManagingDependency creates and reconciles a MultiClusterService named name
// that self-manages, matches a CD via ClusterSelector "test": "true", and references a
// nonexistent ServiceTemplate so it never produces any ServiceSet. Used as a dependency MCS in
// tests exercising okToReconcileServiceSet's blocking behavior.
func createFailingSelfManagingDependency(name string, reconciler *MultiClusterServiceReconciler) *kcmv1.MultiClusterService {
	failingMCS := &kcmv1.MultiClusterService{
		Name:   name,
		Labels: map[string]string{kcmv1.GenericComponentNameLabel: kcmv1.GenericComponentLabelValueKCM},
		Spec: kcmv1.MultiClusterServiceSpec{
			ClusterSelector: metav1.LabelSelector{
				MatchLabels: map[string]string{"test": "true"},
			},
			ServiceSpec: kcmv1.ServiceSpec{
				Provider: kcmv1.StateManagementProviderConfig{
					Name:           kubeutil.DefaultStateManagementProvider,
					SelfManagement: true,
				},
				Services: []kcmv1.Service{
					{Template: "nonexistent-service-template", Name: "bad-rel", Namespace: "ns-bad"},
				},
			},
		},
	}
	Expect(k8sClient.Create(ctx, failingMCS)).To(Succeed())
	DeferCleanup(func() {
		got := &kcmv1.MultiClusterService{}
		if err := k8sClient.Get(ctx, client.ObjectKey{Name: name}, got); err == nil {
			Expect(k8sClient.Delete(ctx, got)).To(Succeed())
		}
	})

	Eventually(func(g Gomega) {
		g.Expect(mgrClient.Get(ctx, client.ObjectKey{Name: name}, &kcmv1.MultiClusterService{})).To(Succeed())
	}).Should(Succeed())

	Eventually(func(g Gomega) {
		_, err := reconciler.Reconcile(ctx, reconcile.Request{Name: name})
		g.Expect(err).NotTo(HaveOccurred())

		g.Expect(k8sClient.Get(ctx, client.ObjectKey{Name: name}, failingMCS)).To(Succeed())
		g.Expect(failingMCS.Status.Conditions).To(ContainElement(SatisfyAll(
			HaveField("Type", kcmv1.ServicesReferencesValidationCondition),
			HaveField("Status", metav1.ConditionFalse),
		)))
	}).Should(Succeed())

	return failingMCS
}

var _ = Describe("MultiClusterService Controller", func() {
	Context("When reconciling a resource", func() {
		const (
			serviceTemplate1Name    = "test-service-1-v0-1-0"
			serviceTemplate2Name    = "test-service-2-v0-1-0"
			serviceTemplate3Name    = "test-service-3-v0-1-0"
			helmRepoName            = "test-helmrepo"
			helmChartName           = "test-helmchart"
			helmChartReleaseName    = "test-helmchart-release"
			helmChartVersion        = "0.1.0"
			helmChartURL            = "http://source-controller.kcm-system.svc.cluster.local./helmchart/kcm-system/test-chart/0.1.0.tar.gz"
			multiClusterServiceName = "test-multiclusterservice"
			clusterDeploymentName   = "test-clusterdeployment"
		)

		fakeDownloadHelmChartFunc := func(_ context.Context, _, _ string) (*chart.Chart, error) {
			return &chart.Chart{
				Metadata: &chart.Metadata{
					APIVersion: "v2",
					Version:    helmChartVersion,
					Name:       helmChartName,
				},
			}, nil
		}

		namespace := &corev1.Namespace{}
		helmChart := &sourcev1.HelmChart{}
		helmRepo := &sourcev1.HelmRepository{}
		serviceTemplate := &kcmv1.ServiceTemplate{}
		serviceTemplate2 := &kcmv1.ServiceTemplate{}
		serviceTemplate3 := &kcmv1.ServiceTemplate{}
		multiClusterService := &kcmv1.MultiClusterService{}
		clusterDeployment := kcmv1.ClusterDeployment{}
		serviceSet := kcmv1.ServiceSet{}
		mgmtServiceSet := kcmv1.ServiceSet{}

		helmRepositoryRef := types.NamespacedName{Namespace: testSystemNamespace, Name: helmRepoName}
		helmChartRef := types.NamespacedName{Namespace: testSystemNamespace, Name: helmChartName}
		serviceTemplate1Ref := types.NamespacedName{Namespace: testSystemNamespace, Name: serviceTemplate1Name}
		serviceTemplate2Ref := types.NamespacedName{Namespace: testSystemNamespace, Name: serviceTemplate2Name}
		serviceTemplate3Ref := types.NamespacedName{Namespace: testSystemNamespace, Name: serviceTemplate3Name}
		multiClusterServiceRef := types.NamespacedName{Name: multiClusterServiceName}
		serviceSetKey := types.NamespacedName{}
		mgmtServiceSetKey := types.NamespacedName{}

		BeforeEach(func() {
			By("creating Namespace")
			err := k8sClient.Get(ctx, types.NamespacedName{Name: testSystemNamespace}, namespace)
			if err != nil && apierrors.IsNotFound(err) {
				namespace = &corev1.Namespace{
					Name: testSystemNamespace,
				}
				Expect(k8sClient.Create(ctx, namespace)).To(Succeed())
			}

			By("creating HelmRepository")
			err = k8sClient.Get(ctx, types.NamespacedName{Name: helmRepoName, Namespace: testSystemNamespace}, helmRepo)
			if err != nil && apierrors.IsNotFound(err) {
				helmRepo = &sourcev1.HelmRepository{
					Name:      helmRepoName,
					Namespace: testSystemNamespace,
					Spec: sourcev1.HelmRepositorySpec{
						URL: "oci://test/helmrepo",
					},
				}
				Expect(k8sClient.Create(ctx, helmRepo)).To(Succeed())
			}

			By("creating HelmChart")
			err = k8sClient.Get(ctx, types.NamespacedName{Name: helmChartName, Namespace: testSystemNamespace}, helmChart)
			if err != nil && apierrors.IsNotFound(err) {
				helmChart = &sourcev1.HelmChart{
					Name:      helmChartName,
					Namespace: testSystemNamespace,
					Spec: sourcev1.HelmChartSpec{
						Chart:   helmChartName,
						Version: helmChartVersion,
						SourceRef: sourcev1.LocalHelmChartSourceReference{
							Kind: sourcev1.HelmRepositoryKind,
							Name: helmRepoName,
						},
					},
				}
				Expect(k8sClient.Create(ctx, helmChart)).To(Succeed())
			}

			By("updating HelmChart status with artifact URL")
			helmChart.Status.URL = helmChartURL
			helmChart.Status.Artifact = &fluxmeta.Artifact{
				URL:            helmChartURL,
				LastUpdateTime: metav1.Now(),
				Digest:         "some:digest", // just to pass validation
			}
			Expect(k8sClient.Status().Update(ctx, helmChart)).Should(Succeed())

			By("creating ServiceTemplate1 with chartRef set in .spec")
			err = k8sClient.Get(ctx, serviceTemplate1Ref, serviceTemplate)
			if err != nil && apierrors.IsNotFound(err) {
				serviceTemplate = &kcmv1.ServiceTemplate{
					Name:      serviceTemplate1Name,
					Namespace: testSystemNamespace,
					Labels: map[string]string{
						kcmv1.KCMManagedLabelKey:        "true",
						kcmv1.GenericComponentNameLabel: kcmv1.GenericComponentLabelValueKCM,
					},
					Spec: kcmv1.ServiceTemplateSpec{
						Helm: &kcmv1.HelmSpec{
							ChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
								Kind:      "HelmChart",
								Name:      helmChartName,
								Namespace: testSystemNamespace,
							},
						},
					},
				}
			}
			Expect(k8sClient.Create(ctx, serviceTemplate)).To(Succeed())

			By("creating ServiceTemplate2 with chartRef set in .status")
			err = k8sClient.Get(ctx, serviceTemplate2Ref, serviceTemplate2)
			if err != nil && apierrors.IsNotFound(err) {
				serviceTemplate2 = &kcmv1.ServiceTemplate{
					Name:      serviceTemplate2Name,
					Namespace: testSystemNamespace,
					Labels:    map[string]string{kcmv1.GenericComponentNameLabel: kcmv1.GenericComponentLabelValueKCM},
					Spec: kcmv1.ServiceTemplateSpec{
						Helm: &kcmv1.HelmSpec{
							ChartSpec: &sourcev1.HelmChartSpec{
								Chart:   helmChartName,
								Version: helmChartVersion,
							},
						},
					},
				}
				Expect(k8sClient.Create(ctx, serviceTemplate2)).To(Succeed())
				serviceTemplate2.Status = kcmv1.ServiceTemplateStatus{
					ChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
						Kind:      "HelmChart",
						Name:      helmChartName,
						Namespace: testSystemNamespace,
					},
					Valid: true,
				}
				Expect(k8sClient.Status().Update(ctx, serviceTemplate2)).To(Succeed())
			}

			By("creating ServiceTemplate3 with Resources+LocalSourceRef (ConfigMap) and no version")
			err = k8sClient.Get(ctx, serviceTemplate3Ref, serviceTemplate3)
			if err != nil && apierrors.IsNotFound(err) {
				serviceTemplate3 = &kcmv1.ServiceTemplate{
					Name:      serviceTemplate3Name,
					Namespace: testSystemNamespace,
					Labels:    map[string]string{kcmv1.GenericComponentNameLabel: kcmv1.GenericComponentLabelValueKCM},
					Spec: kcmv1.ServiceTemplateSpec{
						// Resources-only template with a ConfigMap-backed local source
						// and NO Spec.Version — exercises the "no values, no versions"
						// path where fillService*Versions falls back to the
						// template name as the effective version.
						Resources: &kcmv1.SourceSpec{
							DeploymentType: "Local",
							LocalSourceRef: &kcmv1.LocalSourceRef{
								Kind: "ConfigMap",
								Name: "manifests",
							},
						},
					},
				}
				Expect(k8sClient.Create(ctx, serviceTemplate3)).To(Succeed())
				serviceTemplate3.Status = kcmv1.ServiceTemplateStatus{
					Valid: true,
				}
				Expect(k8sClient.Status().Update(ctx, serviceTemplate3)).To(Succeed())
			}

			By("creating ClusterDeployment resource", func() {
				clusterDeployment = kcmv1.ClusterDeployment{
					GenerateName: clusterDeploymentName + "-",
					Namespace:    namespace.Name,
					Labels: map[string]string{
						"test": "true",
					},
					Spec: kcmv1.ClusterDeploymentSpec{
						Template:   "sample-template",
						Credential: "sample-credential",
						Config: &apiextv1.JSON{
							Raw: []byte(`{"foo":"bar"}`),
						},
					},
				}
				Expect(k8sClient.Create(ctx, &clusterDeployment)).To(Succeed())
				DeferCleanup(k8sClient.Delete, &clusterDeployment)

				mcsNameHash := sha256.Sum256([]byte(multiClusterServiceName))
				serviceSetKey = types.NamespacedName{
					Namespace: clusterDeployment.Namespace,
					Name:      fmt.Sprintf("%s-%x", clusterDeployment.Name, mcsNameHash[:4]),
				}
				mgmtServiceSetKey = types.NamespacedName{
					Namespace: testSystemNamespace,
					Name:      fmt.Sprintf("management-%x", mcsNameHash[:4]),
				}
			})

			// NOTE: ServiceTemplate2 doesn't need to be reconciled
			// because we are setting its status manually.
			By("reconciling ServiceTemplate1 used by MultiClusterService")
			templateReconciler := TemplateReconciler{
				Client:                k8sClient,
				downloadHelmChartFunc: fakeDownloadHelmChartFunc,
			}
			serviceTemplateReconciler := &ServiceTemplateReconciler{TemplateReconciler: templateReconciler}
			_, err = serviceTemplateReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: serviceTemplate1Ref})
			Expect(err).NotTo(HaveOccurred())

			By("having the valid status for ServiceTemplate2")
			Expect(k8sClient.Get(ctx, serviceTemplate1Ref, serviceTemplate)).To(Succeed())
			Expect(serviceTemplate.Status.Valid).To(BeTrue())
			Expect(serviceTemplate.Status.ValidationError).To(BeEmpty())

			By("creating MultiClusterService")
			err = k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)
			if err != nil && apierrors.IsNotFound(err) {
				multiClusterService = &kcmv1.MultiClusterService{
					Name:   multiClusterServiceName,
					Labels: map[string]string{kcmv1.GenericComponentNameLabel: kcmv1.GenericComponentLabelValueKCM},
					Finalizers: []string{
						// Reconcile attempts to add this finalizer and returns immediately
						// if successful. So adding this finalizer here manually in order
						// to avoid having to call reconcile multiple times for this test.
						kcmv1.MultiClusterServiceFinalizer,
					},
					Spec: kcmv1.MultiClusterServiceSpec{
						ClusterSelector: metav1.LabelSelector{
							MatchLabels: map[string]string{
								"test": "true",
							},
						},
						ServiceSpec: kcmv1.ServiceSpec{
							Provider: kcmv1.StateManagementProviderConfig{
								Name: kubeutil.DefaultStateManagementProvider,
							},
							Services: []kcmv1.Service{
								{
									Template:  serviceTemplate1Name,
									Name:      helmChartReleaseName,
									Namespace: "ns1",
								},
								{
									Template:  serviceTemplate2Name,
									Name:      helmChartReleaseName,
									Namespace: "ns2",
								},
							},
						},
					},
				}
				Expect(k8sClient.Create(ctx, multiClusterService)).To(Succeed())
			}
		})

		AfterEach(func() {
			deleteIfNotFound := func(ctx context.Context, key client.ObjectKey, obj client.Object) {
				if err := k8sClient.Get(ctx, key, obj); err == nil {
					Expect(k8sClient.Delete(ctx, obj)).To(Succeed())
				} else if !apierrors.IsNotFound(err) { // ignore not found error
					Expect(err).ToNot(HaveOccurred())
				}
			}

			By("cleaning up")

			// The MCS is created with kcmv1.MultiClusterServiceFinalizer preset so the
			// reconciler can act in a single pass. At teardown the finalizer keeps the
			// object stuck Terminating, which would cause subsequent tests to reuse a
			// stale MCS (BeforeEach's NotFound guard skips re-creation). Clear the
			// finalizer and wait for real deletion so each test starts fresh.
			mcsToDelete := &kcmv1.MultiClusterService{}
			if err := k8sClient.Get(ctx, multiClusterServiceRef, mcsToDelete); err == nil {
				if len(mcsToDelete.Finalizers) > 0 {
					mcsToDelete.Finalizers = nil
					Expect(k8sClient.Update(ctx, mcsToDelete)).To(Succeed())
				}
				Expect(k8sClient.Delete(ctx, mcsToDelete)).To(Succeed())
				Eventually(func() bool {
					return apierrors.IsNotFound(k8sClient.Get(ctx, multiClusterServiceRef, &kcmv1.MultiClusterService{}))
				}).Should(BeTrue())
			} else if !apierrors.IsNotFound(err) {
				Expect(err).ToNot(HaveOccurred())
			}

			serviceTemplateResource := &kcmv1.ServiceTemplate{}
			deleteIfNotFound(ctx, serviceTemplate1Ref, serviceTemplateResource)
			deleteIfNotFound(ctx, serviceTemplate2Ref, serviceTemplateResource)
			deleteIfNotFound(ctx, serviceTemplate3Ref, serviceTemplateResource)

			helmChartResource := &sourcev1.HelmChart{}
			deleteIfNotFound(ctx, helmChartRef, helmChartResource)

			helmRepositoryResource := &sourcev1.HelmRepository{}
			deleteIfNotFound(ctx, helmRepositoryRef, helmRepositoryResource)

			serviceSet := &kcmv1.ServiceSet{}
			deleteIfNotFound(ctx, serviceSetKey, serviceSet)
			deleteIfNotFound(ctx, mgmtServiceSetKey, serviceSet)
		})

		It("should successfully reconcile the resource", func() {
			By("reconciling MultiClusterService")
			multiClusterServiceReconciler := &MultiClusterServiceReconciler{
				Client:          mgrClient,
				timeFunc:        func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
				SystemNamespace: testSystemNamespace,
			}

			Eventually(func(g Gomega) {
				_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(k8sClient.Get(ctx, serviceSetKey, &serviceSet)).NotTo(HaveOccurred())
			}).Should(Succeed())

			By("updating MultiClusterService to remove cluster selector")
			Eventually(func(g Gomega) {
				// Update the MCS
				g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).NotTo(HaveOccurred())
				multiClusterService.Spec.ClusterSelector = metav1.LabelSelector{}
				g.Expect(k8sClient.Update(ctx, multiClusterService)).To(Succeed())

				// Reconcile the MCS
				_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
				g.Expect(err).ToNot(HaveOccurred())

				// Verify that the ServiceSet for CD (via MCS) no longer exists
				err = k8sClient.Get(ctx, serviceSetKey, &serviceSet)
				g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
			}).Should(Succeed())

			By("updating MultiClusterService to set selfManagement")
			Eventually(func(g Gomega) {
				// Update the MCS
				g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).NotTo(HaveOccurred())
				multiClusterService.Spec.ServiceSpec.Provider.SelfManagement = true
				g.Expect(k8sClient.Update(ctx, multiClusterService)).To(Succeed())

				// Reconcile the MCS
				_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
				g.Expect(err).ToNot(HaveOccurred())

				// Verify the ServiceSet for Management is created
				g.Expect(k8sClient.Get(ctx, mgmtServiceSetKey, &mgmtServiceSet)).ToNot(HaveOccurred())

				// Verify the ServiceSet for CD (via MCS) still doesn't exist
				err = k8sClient.Get(ctx, serviceSetKey, &serviceSet)
				g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
			}).Should(Succeed())

			By("updating MultiClusterService to re-add cluster selector")
			Eventually(func(g Gomega) {
				// Update the MCS
				g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).NotTo(HaveOccurred())
				multiClusterService.Spec.ClusterSelector = metav1.LabelSelector{
					MatchLabels: map[string]string{
						"test": "true",
					},
				}
				g.Expect(k8sClient.Update(ctx, multiClusterService)).To(Succeed())

				// Reconcile the MCS
				_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
				g.Expect(err).ToNot(HaveOccurred())

				// Verify that the ServiceSet for CD (via MCS) and Management exist
				g.Expect(k8sClient.Get(ctx, serviceSetKey, &serviceSet)).ToNot(HaveOccurred())
				g.Expect(k8sClient.Get(ctx, mgmtServiceSetKey, &mgmtServiceSet)).ToNot(HaveOccurred())
			}).Should(Succeed())

			// Regression test for https://github.com/k0rdent/kcm/issues/2919:
			// disabling selfManagement while the cluster selector still matches
			// the CD must delete the management ServiceSet, since it no longer
			// matches, while leaving the CD's ServiceSet untouched.
			By("updating MultiClusterService to unset selfManagement")
			Eventually(func(g Gomega) {
				// Update the MCS
				g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).NotTo(HaveOccurred())
				multiClusterService.Spec.ServiceSpec.Provider.SelfManagement = false
				g.Expect(k8sClient.Update(ctx, multiClusterService)).To(Succeed())

				// Reconcile the MCS
				_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
				g.Expect(err).ToNot(HaveOccurred())

				// Verify the ServiceSet for Management no longer exists
				err = k8sClient.Get(ctx, mgmtServiceSetKey, &mgmtServiceSet)
				g.Expect(apierrors.IsNotFound(err)).To(BeTrue())

				// Verify the ServiceSet for CD (via MCS) still exists
				g.Expect(k8sClient.Get(ctx, serviceSetKey, &serviceSet)).ToNot(HaveOccurred())
			}).Should(Succeed())
		})

		// Regression test: the ClusterInReadyState denominator must be sourced from
		// the matching ClusterDeployments (plus selfManagement), not from the list of
		// existing ServiceSets. Previously, when ServiceSet creation was blocked for a
		// matching cluster (e.g. an unmet DependsOn dependency or a transient error),
		// that cluster silently vanished from the total and the status reported "0/0"
		// while a matching cluster existed.
		//
		// We block ServiceSet creation by adding a DependsOn referencing a sibling MCS
		// that has no ServiceSet for the matching CD. okToReconcileServiceSet errors,
		// createOrUpdateServiceSet skips, and the matching CD must still show up in
		// the denominator.
		It("should reflect matching ClusterDeployments in ClusterInReadyState even when ServiceSet creation is blocked", func() {
			const siblingMCSName = "test-multiclusterservice-dependency"

			By("creating a sibling MCS that the test MCS will DependsOn", func() {
				sibling := &kcmv1.MultiClusterService{
					Name:   siblingMCSName,
					Labels: map[string]string{kcmv1.GenericComponentNameLabel: kcmv1.GenericComponentLabelValueKCM},
					Spec: kcmv1.MultiClusterServiceSpec{
						ClusterSelector: metav1.LabelSelector{
							MatchLabels: map[string]string{"test": "true"},
						},
						ServiceSpec: kcmv1.ServiceSpec{
							Provider: kcmv1.StateManagementProviderConfig{
								Name: kubeutil.DefaultStateManagementProvider,
							},
							Services: []kcmv1.Service{
								{Template: serviceTemplate1Name, Name: "sibling-rel", Namespace: "ns-sibling"},
							},
						},
					},
				}
				Expect(k8sClient.Create(ctx, sibling)).To(Succeed())
				DeferCleanup(func() {
					got := &kcmv1.MultiClusterService{}
					if err := k8sClient.Get(ctx, client.ObjectKey{Name: siblingMCSName}, got); err == nil {
						Expect(k8sClient.Delete(ctx, got)).To(Succeed())
					}
				})

				// The reconciler reads via mgrClient (cached), so wait for the
				// cache to observe the sibling before exercising the dependency
				// path. okToReconcileServiceSet must be able to Get the sibling
				// MCS object for the dependency check to engage.
				Eventually(func(g Gomega) {
					g.Expect(mgrClient.Get(ctx, client.ObjectKey{Name: siblingMCSName}, &kcmv1.MultiClusterService{})).To(Succeed())
				}).Should(Succeed())
			})

			By("adding DependsOn to the test MCS so okToReconcileServiceSet blocks creation", func() {
				Eventually(func(g Gomega) {
					g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
					multiClusterService.Spec.DependsOn = []string{siblingMCSName}
					g.Expect(k8sClient.Update(ctx, multiClusterService)).To(Succeed())
				}).Should(Succeed())

				// Wait for mgrClient cache to observe the DependsOn update;
				// otherwise the first Reconcile would see the old spec, find
				// no dependencies to check, and create the ServiceSet.
				Eventually(func(g Gomega) {
					fresh := &kcmv1.MultiClusterService{}
					g.Expect(mgrClient.Get(ctx, multiClusterServiceRef, fresh)).To(Succeed())
					g.Expect(fresh.Spec.DependsOn).To(ContainElement(siblingMCSName))
				}).Should(Succeed())
			})

			reconciler := &MultiClusterServiceReconciler{
				Client:          mgrClient,
				timeFunc:        func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
				SystemNamespace: testSystemNamespace,
			}

			By("reconciling and asserting the denominator counts the matching CD even with no ServiceSet", func() {
				Eventually(func(g Gomega) {
					_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
					// Waiting on an MCS dependency is an expected, self-resolving state,
					// not a reconcile failure, so it must not be returned as an error
					// (which would otherwise put the object into backoff-rate-limited
					// requeues instead of the steady default requeue interval).
					g.Expect(err).NotTo(HaveOccurred())

					// ServiceSet for the matching CD must not exist - creation was
					// blocked because the sibling's ServiceSet for this CD is missing.
					ssErr := k8sClient.Get(ctx, serviceSetKey, &kcmv1.ServiceSet{})
					g.Expect(apierrors.IsNotFound(ssErr)).To(BeTrue(),
						"ServiceSet should not be created when DependsOn is unsatisfied")

					// The matching CD must still appear in the denominator: "0/1",
					// not "0/0" as the previous (buggy) implementation would report.
					g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
					g.Expect(multiClusterService.Status.Conditions).To(ContainElement(SatisfyAll(
						HaveField("Type", kcmv1.ClusterInReadyStateCondition),
						HaveField("Status", metav1.ConditionFalse),
						HaveField("Reason", kcmv1.FailedReason),
						HaveField("Message", "0/1"),
					)))

					// The MultiClusterServiceDependencyReady condition must explicitly call
					// out that this MCS is waiting on its dependency, instead of leaving the
					// user to infer that from the bare ClusterInReadyState ratio.
					g.Expect(multiClusterService.Status.Conditions).To(ContainElement(SatisfyAll(
						HaveField("Type", kcmv1.MultiClusterServiceDependencyReadyCondition),
						HaveField("Status", metav1.ConditionFalse),
						HaveField("Reason", kcmv1.MultiClusterServiceDependencyNotReadyReason),
						HaveField("Message", "waiting for MultiClusterService dependencies to be ready on 1 matching cluster(s)"),
					)))

					// The blocked cluster must be surfaced per-cluster in matchingClusters,
					// even though it has no ServiceSet yet, with a message identifying the
					// sibling MultiClusterService it's waiting on.
					g.Expect(multiClusterService.Status.MatchingClusters).To(ContainElement(SatisfyAll(
						HaveField("Name", clusterDeployment.Name),
						HaveField("Namespace", clusterDeployment.Namespace),
						HaveField("Deployed", false),
						HaveField("Reason", kcmv1.MultiClusterServiceDependencyNotReadyReason),
						HaveField("Message", ContainSubstring(siblingMCSName)),
					)))
				}).Should(Succeed())
			})
		})

		// Regression test: okToReconcileServiceSet used to decide whether it was checking the
		// self-management (mgmt) target or a real matching ClusterDeployment based on the
		// reconciled MCS's own SelfManagement flag, instead of on whether a cd was actually
		// passed in. That breaks down for an MCS that both self-manages AND matches a
		// ClusterSelector, since okToReconcileServiceSet is then called twice for it: once with
		// cd == nil (mgmt) and once with the real cd. With the bug, the CD-based call still used
		// the mgmt cluster's (empty) labels instead of the real cd's labels to decide whether a
		// dependency applied, so once the dependency MCS stopped self-managing, its still-matching
		// ClusterSelector was wrongly ignored and the CD ServiceSet was created despite the
		// dependency's services never having been deployed there.
		It("should keep the CD blocked on a dependency that still matches it via ClusterSelector, even after that dependency stops self-managing", func() {
			const failingMCSName = "test-multiclusterservice-failing-dependency"

			reconciler := &MultiClusterServiceReconciler{
				Client:          mgrClient,
				timeFunc:        func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
				SystemNamespace: testSystemNamespace,
			}

			failingMCS := createFailingSelfManagingDependency(failingMCSName, reconciler)

			By("configuring mcs2 to self-manage, match the CD, and depend on mcs1", func() {
				Eventually(func(g Gomega) {
					g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
					multiClusterService.Spec.DependsOn = []string{failingMCSName}
					multiClusterService.Spec.ServiceSpec.Provider.SelfManagement = true
					g.Expect(k8sClient.Update(ctx, multiClusterService)).To(Succeed())
				}).Should(Succeed())

				Eventually(func(g Gomega) {
					fresh := &kcmv1.MultiClusterService{}
					g.Expect(mgrClient.Get(ctx, multiClusterServiceRef, fresh)).To(Succeed())
					g.Expect(fresh.Spec.DependsOn).To(ContainElement(failingMCSName))
					g.Expect(fresh.Spec.ServiceSpec.Provider.SelfManagement).To(BeTrue())
				}).Should(Succeed())
			})

			By("reconciling mcs2 and asserting it is blocked on both the CD and the mgmt cluster", func() {
				Eventually(func(g Gomega) {
					_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
					g.Expect(err).NotTo(HaveOccurred())

					g.Expect(apierrors.IsNotFound(k8sClient.Get(ctx, serviceSetKey, &kcmv1.ServiceSet{}))).To(BeTrue(),
						"CD ServiceSet should not be created while mcs1 is blocking it")
					g.Expect(apierrors.IsNotFound(k8sClient.Get(ctx, mgmtServiceSetKey, &kcmv1.ServiceSet{}))).To(BeTrue(),
						"mgmt ServiceSet should not be created while mcs1 is blocking it")

					g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
					g.Expect(multiClusterService.Status.Conditions).To(ContainElement(SatisfyAll(
						HaveField("Type", kcmv1.ClusterInReadyStateCondition),
						HaveField("Message", "0/2"),
					)))
				}).Should(Succeed())
			})

			By("mcs1 stops self-managing but still matches the CD via ClusterSelector", func() {
				Eventually(func(g Gomega) {
					g.Expect(k8sClient.Get(ctx, client.ObjectKey{Name: failingMCSName}, failingMCS)).To(Succeed())
					failingMCS.Spec.ServiceSpec.Provider.SelfManagement = false
					g.Expect(k8sClient.Update(ctx, failingMCS)).To(Succeed())
				}).Should(Succeed())

				Eventually(func(g Gomega) {
					fresh := &kcmv1.MultiClusterService{}
					g.Expect(mgrClient.Get(ctx, client.ObjectKey{Name: failingMCSName}, fresh)).To(Succeed())
					g.Expect(fresh.Spec.ServiceSpec.Provider.SelfManagement).To(BeFalse())
				}).Should(Succeed())
			})

			By("reconciling mcs2 again and asserting the mgmt ServiceSet is created while the CD one remains blocked", func() {
				Eventually(func(g Gomega) {
					_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
					g.Expect(err).NotTo(HaveOccurred())

					// mcs1 no longer targets the mgmt cluster, so mcs2's mgmt ServiceSet must
					// now be created.
					g.Expect(k8sClient.Get(ctx, mgmtServiceSetKey, &kcmv1.ServiceSet{})).To(Succeed())

					// mcs1 still matches the CD via ClusterSelector and has never produced a
					// ServiceSet there (its ServiceTemplate is still invalid), so mcs2's CD
					// ServiceSet must remain blocked.
					g.Expect(apierrors.IsNotFound(k8sClient.Get(ctx, serviceSetKey, &kcmv1.ServiceSet{}))).To(BeTrue(),
						"CD ServiceSet must remain blocked since mcs1 still matches the CD and has not deployed there")

					g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
					g.Expect(multiClusterService.Status.MatchingClusters).To(ContainElement(SatisfyAll(
						HaveField("Name", clusterDeployment.Name),
						HaveField("Namespace", clusterDeployment.Namespace),
						HaveField("Deployed", false),
						HaveField("Reason", kcmv1.MultiClusterServiceDependencyNotReadyReason),
					)))
				}).Should(Succeed())
			})
		})

		// Regression test: okToReconcileServiceSet's selfMgmtDependency shortcut (both mcs and
		// depMCS self-manage) used to bypass the ClusterSelector match check for BOTH the mgmt
		// pseudo-target AND any real matching ClusterDeployment. But self-management only pertains
		// to the mothership - it says nothing about whether depMCS targets some other, unrelated CD.
		// So once depMCS's ClusterSelector no longer matched the CD, it should have unblocked that
		// CD's ServiceSet regardless of both MCS's self-management status; instead the shortcut kept
		// it blocked because both objects still self-managed the mothership.
		It("should unblock the CD once a dependency's ClusterSelector stops matching it, even while both still self-manage", func() {
			const failingMCSName = "test-multiclusterservice-failing-dependency-2"

			reconciler := &MultiClusterServiceReconciler{
				Client:          mgrClient,
				timeFunc:        func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
				SystemNamespace: testSystemNamespace,
			}

			failingMCS := createFailingSelfManagingDependency(failingMCSName, reconciler)

			By("configuring mcs2 to self-manage, match the CD, and depend on mcs1", func() {
				Eventually(func(g Gomega) {
					g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
					multiClusterService.Spec.DependsOn = []string{failingMCSName}
					multiClusterService.Spec.ServiceSpec.Provider.SelfManagement = true
					g.Expect(k8sClient.Update(ctx, multiClusterService)).To(Succeed())
				}).Should(Succeed())

				Eventually(func(g Gomega) {
					fresh := &kcmv1.MultiClusterService{}
					g.Expect(mgrClient.Get(ctx, multiClusterServiceRef, fresh)).To(Succeed())
					g.Expect(fresh.Spec.DependsOn).To(ContainElement(failingMCSName))
					g.Expect(fresh.Spec.ServiceSpec.Provider.SelfManagement).To(BeTrue())
				}).Should(Succeed())
			})

			By("reconciling mcs2 and asserting it is blocked on both the CD and the mgmt cluster", func() {
				Eventually(func(g Gomega) {
					_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
					g.Expect(err).NotTo(HaveOccurred())

					g.Expect(apierrors.IsNotFound(k8sClient.Get(ctx, serviceSetKey, &kcmv1.ServiceSet{}))).To(BeTrue(),
						"CD ServiceSet should not be created while mcs1 is blocking it")
					g.Expect(apierrors.IsNotFound(k8sClient.Get(ctx, mgmtServiceSetKey, &kcmv1.ServiceSet{}))).To(BeTrue(),
						"mgmt ServiceSet should not be created while mcs1 is blocking it")

					g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
					g.Expect(multiClusterService.Status.Conditions).To(ContainElement(SatisfyAll(
						HaveField("Type", kcmv1.ClusterInReadyStateCondition),
						HaveField("Message", "0/2"),
					)))
				}).Should(Succeed())
			})

			By("mcs1 stops matching the CD (ClusterSelector cleared) but keeps self-managing", func() {
				Eventually(func(g Gomega) {
					g.Expect(k8sClient.Get(ctx, client.ObjectKey{Name: failingMCSName}, failingMCS)).To(Succeed())
					failingMCS.Spec.ClusterSelector = metav1.LabelSelector{}
					g.Expect(k8sClient.Update(ctx, failingMCS)).To(Succeed())
				}).Should(Succeed())

				Eventually(func(g Gomega) {
					fresh := &kcmv1.MultiClusterService{}
					g.Expect(mgrClient.Get(ctx, client.ObjectKey{Name: failingMCSName}, fresh)).To(Succeed())
					g.Expect(fresh.Spec.ClusterSelector.MatchLabels).To(BeEmpty())
					g.Expect(fresh.Spec.ServiceSpec.Provider.SelfManagement).To(BeTrue())
				}).Should(Succeed())
			})

			By("reconciling mcs2 again and asserting the CD ServiceSet is created while the mgmt one remains blocked", func() {
				Eventually(func(g Gomega) {
					_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
					g.Expect(err).NotTo(HaveOccurred())

					// mcs1 no longer matches the CD via ClusterSelector, so mcs2's CD
					// ServiceSet must now be created.
					g.Expect(k8sClient.Get(ctx, serviceSetKey, &kcmv1.ServiceSet{})).To(Succeed())

					// mcs1 still self-manages the mothership and has never produced a
					// ServiceSet there (its ServiceTemplate is still invalid), so mcs2's
					// mgmt ServiceSet must remain blocked.
					g.Expect(apierrors.IsNotFound(k8sClient.Get(ctx, mgmtServiceSetKey, &kcmv1.ServiceSet{}))).To(BeTrue(),
						"mgmt ServiceSet must remain blocked since mcs1 still self-manages and has not deployed there")

					g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
					g.Expect(multiClusterService.Status.MatchingClusters).To(ContainElement(SatisfyAll(
						HaveField("Kind", "SveltosCluster"),
						HaveField("Name", "mgmt"),
						HaveField("Namespace", "mgmt"),
						HaveField("Deployed", false),
						HaveField("Reason", kcmv1.MultiClusterServiceDependencyNotReadyReason),
					)))
				}).Should(Succeed())
			})
		})

		// Regression test: setMatchingClusters used to build the ServiceSet-derived entries and the
		// blocked entries as two separate slices and simply concatenate them. If a cluster's
		// ServiceSet was created during an earlier, unblocked reconcile (and is deliberately never
		// deleted, since already-deployed services should keep running) and the dependency later
		// becomes unsatisfied again, that same cluster ends up in both slices - once from the
		// still-existing ServiceSet and once from the newly-computed blocked list - producing two
		// entries for the same cluster in .status.matchingClusters instead of one.
		It("should keep exactly one matchingClusters entry per cluster after a ServiceSet is created, blocked again, but not deleted", func() {
			const failingMCSName = "test-multiclusterservice-failing-dependency-3"

			reconciler := &MultiClusterServiceReconciler{
				Client:          mgrClient,
				timeFunc:        func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
				SystemNamespace: testSystemNamespace,
			}

			failingMCS := createFailingSelfManagingDependency(failingMCSName, reconciler)

			By("creating the Credential referenced by the CD, so setMatchingClusters can resolve it once a real matchingClusters entry exists", func() {
				cred := &kcmv1.Credential{
					Name:      clusterDeployment.Spec.Credential,
					Namespace: clusterDeployment.Namespace,
					Spec: kcmv1.CredentialSpec{
						IdentityRef: &corev1.ObjectReference{
							Kind:       "Secret",
							Name:       "sample-identity",
							Namespace:  clusterDeployment.Namespace,
							APIVersion: "v1",
						},
					},
				}
				Expect(k8sClient.Create(ctx, cred)).To(Succeed())
				DeferCleanup(func() {
					got := &kcmv1.Credential{}
					if err := k8sClient.Get(ctx, client.ObjectKey{Name: cred.Name, Namespace: cred.Namespace}, got); err == nil {
						Expect(k8sClient.Delete(ctx, got)).To(Succeed())
					}
				})
			})

			By("configuring mcs2 to self-manage, match the CD, and depend on mcs1", func() {
				Eventually(func(g Gomega) {
					g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
					multiClusterService.Spec.DependsOn = []string{failingMCSName}
					multiClusterService.Spec.ServiceSpec.Provider.SelfManagement = true
					g.Expect(k8sClient.Update(ctx, multiClusterService)).To(Succeed())
				}).Should(Succeed())

				Eventually(func(g Gomega) {
					fresh := &kcmv1.MultiClusterService{}
					g.Expect(mgrClient.Get(ctx, multiClusterServiceRef, fresh)).To(Succeed())
					g.Expect(fresh.Spec.DependsOn).To(ContainElement(failingMCSName))
					g.Expect(fresh.Spec.ServiceSpec.Provider.SelfManagement).To(BeTrue())
				}).Should(Succeed())
			})

			By("reconciling mcs2 and asserting it is blocked on both the CD and the mgmt cluster", func() {
				Eventually(func(g Gomega) {
					_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
					g.Expect(err).NotTo(HaveOccurred())

					g.Expect(apierrors.IsNotFound(k8sClient.Get(ctx, serviceSetKey, &kcmv1.ServiceSet{}))).To(BeTrue(),
						"CD ServiceSet should not be created while mcs1 is blocking it")
				}).Should(Succeed())
			})

			By("mcs1 stops matching the CD (ClusterSelector cleared), unblocking the CD ServiceSet", func() {
				Eventually(func(g Gomega) {
					g.Expect(k8sClient.Get(ctx, client.ObjectKey{Name: failingMCSName}, failingMCS)).To(Succeed())
					failingMCS.Spec.ClusterSelector = metav1.LabelSelector{}
					g.Expect(k8sClient.Update(ctx, failingMCS)).To(Succeed())
				}).Should(Succeed())

				Eventually(func(g Gomega) {
					fresh := &kcmv1.MultiClusterService{}
					g.Expect(mgrClient.Get(ctx, client.ObjectKey{Name: failingMCSName}, fresh)).To(Succeed())
					g.Expect(fresh.Spec.ClusterSelector.MatchLabels).To(BeEmpty())
				}).Should(Succeed())

				Eventually(func(g Gomega) {
					_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
					g.Expect(err).NotTo(HaveOccurred())

					g.Expect(k8sClient.Get(ctx, serviceSetKey, &kcmv1.ServiceSet{})).To(Succeed())
				}).Should(Succeed())

				// The MCS reconciler only creates the ServiceSet; a separate ServiceSet
				// controller (not running in this suite) is what normally populates
				// .status.cluster once the underlying Sveltos objects exist. Set it
				// manually here to simulate that and let setMatchingClusters pick up
				// this cluster as a real (non-blocked) matchingClusters entry.
				Eventually(func(g Gomega) {
					ss := &kcmv1.ServiceSet{}
					g.Expect(k8sClient.Get(ctx, serviceSetKey, ss)).To(Succeed())
					ss.Status.Cluster = &corev1.ObjectReference{
						Kind:       kcmv1.ClusterDeploymentKind,
						Name:       clusterDeployment.Name,
						Namespace:  clusterDeployment.Namespace,
						APIVersion: kcmv1.GroupVersion.WithKind(kcmv1.ClusterDeploymentKind).GroupVersion().String(),
					}
					ss.Status.Deployed = true
					g.Expect(k8sClient.Status().Update(ctx, ss)).To(Succeed())
				}).Should(Succeed())

				Eventually(func(g Gomega) {
					_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
					g.Expect(err).NotTo(HaveOccurred())

					g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
					matching := make([]kcmv1.MatchingCluster, 0)
					for _, c := range multiClusterService.Status.MatchingClusters {
						if c.Kind == kcmv1.ClusterDeploymentKind {
							matching = append(matching, c)
						}
					}
					g.Expect(matching).To(HaveLen(1))
					g.Expect(matching[0].Deployed).To(BeTrue())
				}).Should(Succeed())
			})

			By("mcs1 matches the CD again, blocking its ServiceSet, without deleting the already-created ServiceSet", func() {
				Eventually(func(g Gomega) {
					g.Expect(k8sClient.Get(ctx, client.ObjectKey{Name: failingMCSName}, failingMCS)).To(Succeed())
					failingMCS.Spec.ClusterSelector = metav1.LabelSelector{
						MatchLabels: map[string]string{"test": "true"},
					}
					g.Expect(k8sClient.Update(ctx, failingMCS)).To(Succeed())
				}).Should(Succeed())

				Eventually(func(g Gomega) {
					fresh := &kcmv1.MultiClusterService{}
					g.Expect(mgrClient.Get(ctx, client.ObjectKey{Name: failingMCSName}, fresh)).To(Succeed())
					g.Expect(fresh.Spec.ClusterSelector.MatchLabels).To(HaveKeyWithValue("test", "true"))
				}).Should(Succeed())
			})

			By("reconciling mcs2 again and asserting exactly one matchingClusters entry remains for the CD, reflecting the blocked state", func() {
				Eventually(func(g Gomega) {
					_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
					g.Expect(err).NotTo(HaveOccurred())

					// The ServiceSet created earlier must still exist - already-deployed
					// services are never torn down just because a dependency becomes
					// unsatisfied again.
					g.Expect(k8sClient.Get(ctx, serviceSetKey, &kcmv1.ServiceSet{})).To(Succeed())

					g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
					matching := make([]kcmv1.MatchingCluster, 0)
					for _, c := range multiClusterService.Status.MatchingClusters {
						if c.Kind == kcmv1.ClusterDeploymentKind {
							matching = append(matching, c)
						}
					}
					g.Expect(matching).To(HaveLen(1), "expected exactly one matchingClusters entry for the CD, got %d", len(matching))
					g.Expect(matching[0]).To(SatisfyAll(
						HaveField("Name", clusterDeployment.Name),
						HaveField("Namespace", clusterDeployment.Namespace),
						HaveField("Deployed", false),
						HaveField("Reason", kcmv1.MultiClusterServiceDependencyNotReadyReason),
					))

					// ClusterInReadyState must agree with the matchingClusters entry above: the
					// preserved ServiceSet still reports Deployed, but it is no longer kept in
					// sync while the CD is blocked, so neither the CD nor the (never created)
					// mgmt ServiceSet counts as ready.
					g.Expect(multiClusterService.Status.Conditions).To(ContainElement(SatisfyAll(
						HaveField("Type", kcmv1.ClusterInReadyStateCondition),
						HaveField("Status", metav1.ConditionFalse),
						HaveField("Message", "0/2"),
					)))
				}).Should(Succeed())
			})
		})

		It("should preserve ServiceSet when ClusterDeployment labels diverge from selector and KeepServicesOnSelectorMismatch is set", func() {
			multiClusterServiceReconciler := &MultiClusterServiceReconciler{
				Client:          mgrClient,
				timeFunc:        func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
				SystemNamespace: testSystemNamespace,
			}

			By("reconciling MultiClusterService to create the initial ServiceSet")
			Eventually(func(g Gomega) {
				_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(k8sClient.Get(ctx, serviceSetKey, &serviceSet)).NotTo(HaveOccurred())
			}).Should(Succeed())

			By("setting KeepServicesOnSelectorMismatch=true on the MultiClusterService")
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
				multiClusterService.Spec.KeepServicesOnSelectorMismatch = true
				g.Expect(k8sClient.Update(ctx, multiClusterService)).To(Succeed())
			}).Should(Succeed())

			By("removing the matching label from the ClusterDeployment so it diverges from the selector")
			Eventually(func(g Gomega) {
				fresh := &kcmv1.ClusterDeployment{}
				g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(&clusterDeployment), fresh)).To(Succeed())
				delete(fresh.Labels, "test")
				g.Expect(k8sClient.Update(ctx, fresh)).To(Succeed())
			}).Should(Succeed())

			// Block the assertion until the reconciler's cached client actually
			// observes both changes. Without this gate, a spuriously passing
			// test could result from the reconciler operating on a stale spec
			// (flag still false, label still matches) and trivially leaving
			// the ServiceSet alone.
			By("waiting for the mgrClient cache to observe both spec changes")
			Eventually(func(g Gomega) {
				observedMCS := &kcmv1.MultiClusterService{}
				g.Expect(mgrClient.Get(ctx, multiClusterServiceRef, observedMCS)).To(Succeed())
				g.Expect(observedMCS.Spec.KeepServicesOnSelectorMismatch).To(BeTrue())

				observedCD := &kcmv1.ClusterDeployment{}
				g.Expect(mgrClient.Get(ctx, client.ObjectKeyFromObject(&clusterDeployment), observedCD)).To(Succeed())
				g.Expect(observedCD.Labels).NotTo(HaveKey("test"))
			}).Should(Succeed())

			By("asserting the ServiceSet is preserved across repeated reconciles despite the label mismatch")
			Consistently(func(g Gomega) {
				_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
				g.Expect(err).NotTo(HaveOccurred())

				fresh := &kcmv1.ServiceSet{}
				g.Expect(k8sClient.Get(ctx, serviceSetKey, fresh)).To(Succeed(),
					"ServiceSet was deleted despite KeepServicesOnSelectorMismatch=true")
				g.Expect(fresh.DeletionTimestamp.IsZero()).To(BeTrue(),
					"ServiceSet was marked for deletion despite KeepServicesOnSelectorMismatch=true")
			}, 2*time.Second, 100*time.Millisecond).Should(Succeed())
		})

		It("should preserve ServiceSet when ClusterSelector is cleared and KeepServicesOnSelectorMismatch is set", func() {
			multiClusterServiceReconciler := &MultiClusterServiceReconciler{
				Client:          mgrClient,
				timeFunc:        func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
				SystemNamespace: testSystemNamespace,
			}

			By("reconciling MultiClusterService to create the initial ServiceSet")
			Eventually(func(g Gomega) {
				_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(k8sClient.Get(ctx, serviceSetKey, &serviceSet)).NotTo(HaveOccurred())
			}).Should(Succeed())

			By("setting KeepServicesOnSelectorMismatch=true and clearing ClusterSelector in a single update")
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
				multiClusterService.Spec.KeepServicesOnSelectorMismatch = true
				multiClusterService.Spec.ClusterSelector = metav1.LabelSelector{}
				g.Expect(k8sClient.Update(ctx, multiClusterService)).To(Succeed())
			}).Should(Succeed())

			By("waiting for the mgrClient cache to observe the cleared selector and the flag")
			Eventually(func(g Gomega) {
				observedMCS := &kcmv1.MultiClusterService{}
				g.Expect(mgrClient.Get(ctx, multiClusterServiceRef, observedMCS)).To(Succeed())
				g.Expect(observedMCS.Spec.KeepServicesOnSelectorMismatch).To(BeTrue())
				g.Expect(observedMCS.Spec.ClusterSelector.MatchLabels).To(BeEmpty())
				g.Expect(observedMCS.Spec.ClusterSelector.MatchExpressions).To(BeEmpty())
			}).Should(Succeed())

			By("asserting the ServiceSet is preserved across repeated reconciles despite the empty selector")
			Consistently(func(g Gomega) {
				_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
				g.Expect(err).NotTo(HaveOccurred())

				fresh := &kcmv1.ServiceSet{}
				g.Expect(k8sClient.Get(ctx, serviceSetKey, fresh)).To(Succeed(),
					"ServiceSet was deleted despite KeepServicesOnSelectorMismatch=true")
				g.Expect(fresh.DeletionTimestamp.IsZero()).To(BeTrue(),
					"ServiceSet was marked for deletion despite KeepServicesOnSelectorMismatch=true")
			}, 2*time.Second, 100*time.Millisecond).Should(Succeed())
		})

		// Regression test for https://github.com/k0rdent/kcm/issues/2919: the
		// self-management ServiceSet must be treated the same as a ClusterDeployment-scoped
		// ServiceSet with respect to KeepServicesOnSelectorMismatch — disabling
		// selfManagement is a "no longer matches" event for that ServiceSet, and
		// cleanupServiceSets must not delete it while the flag is set.
		It("should preserve self-management ServiceSet when selfManagement is disabled and KeepServicesOnSelectorMismatch is set", func() {
			multiClusterServiceReconciler := &MultiClusterServiceReconciler{
				Client:          mgrClient,
				timeFunc:        func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
				SystemNamespace: testSystemNamespace,
			}

			By("enabling selfManagement and reconciling to create the management ServiceSet")
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
				multiClusterService.Spec.ServiceSpec.Provider.SelfManagement = true
				g.Expect(k8sClient.Update(ctx, multiClusterService)).To(Succeed())

				_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(k8sClient.Get(ctx, mgmtServiceSetKey, &mgmtServiceSet)).NotTo(HaveOccurred())
			}).Should(Succeed())

			By("setting KeepServicesOnSelectorMismatch=true and disabling selfManagement in a single update")
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
				multiClusterService.Spec.KeepServicesOnSelectorMismatch = true
				multiClusterService.Spec.ServiceSpec.Provider.SelfManagement = false
				g.Expect(k8sClient.Update(ctx, multiClusterService)).To(Succeed())
			}).Should(Succeed())

			// Block the assertion until the reconciler's cached client actually
			// observes both changes. Without this gate, a spuriously passing
			// test could result from the reconciler operating on a stale spec
			// (flag still false, selfManagement still true) and trivially
			// leaving the ServiceSet alone.
			By("waiting for the mgrClient cache to observe both spec changes")
			Eventually(func(g Gomega) {
				observedMCS := &kcmv1.MultiClusterService{}
				g.Expect(mgrClient.Get(ctx, multiClusterServiceRef, observedMCS)).To(Succeed())
				g.Expect(observedMCS.Spec.KeepServicesOnSelectorMismatch).To(BeTrue())
				g.Expect(observedMCS.Spec.ServiceSpec.Provider.SelfManagement).To(BeFalse())
			}).Should(Succeed())

			By("asserting the management ServiceSet is preserved across repeated reconciles despite selfManagement being disabled")
			Consistently(func(g Gomega) {
				_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
				g.Expect(err).NotTo(HaveOccurred())

				fresh := &kcmv1.ServiceSet{}
				g.Expect(k8sClient.Get(ctx, mgmtServiceSetKey, fresh)).To(Succeed(),
					"management ServiceSet was deleted despite KeepServicesOnSelectorMismatch=true")
				g.Expect(fresh.DeletionTimestamp.IsZero()).To(BeTrue(),
					"management ServiceSet was marked for deletion despite KeepServicesOnSelectorMismatch=true")
			}, 2*time.Second, 100*time.Millisecond).Should(Succeed())
		})

		It("should update preserved ServiceSet in place when ClusterDeployment labels match again", func() {
			multiClusterServiceReconciler := &MultiClusterServiceReconciler{
				Client:          mgrClient,
				timeFunc:        func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
				SystemNamespace: testSystemNamespace,
			}

			By("reconciling MultiClusterService to create the initial ServiceSet")
			Eventually(func(g Gomega) {
				_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
				g.Expect(err).NotTo(HaveOccurred())
				g.Expect(k8sClient.Get(ctx, serviceSetKey, &serviceSet)).NotTo(HaveOccurred())
			}).Should(Succeed())

			// Capture the UID so we can later prove the ServiceSet was updated
			// in place rather than recreated. A changed UID would indicate that
			// the controller deleted the kept ServiceSet on rematch and stamped
			// out a fresh one — which would defeat the rollout flow this flag
			// is designed to support.
			initialUID := serviceSet.UID
			Expect(initialUID).NotTo(BeEmpty())
			initialServicesCount := len(multiClusterService.Spec.ServiceSpec.Services)

			By("setting KeepServicesOnSelectorMismatch=true on the MultiClusterService")
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
				multiClusterService.Spec.KeepServicesOnSelectorMismatch = true
				g.Expect(k8sClient.Update(ctx, multiClusterService)).To(Succeed())
			}).Should(Succeed())

			// Before the label goes: the reconciler reads the MultiClusterService
			// through the cached mgrClient, and cleanupServiceSets deletes the
			// ServiceSet of any cluster that no longer matches unless it sees the
			// flag. A cache that has the label removal but not yet the flag deletes
			// the ServiceSet for good -- the cluster does not match, so nothing
			// recreates it, and every later assertion in this spec fails.
			By("waiting for the mgrClient cache to observe KeepServicesOnSelectorMismatch")
			Eventually(func(g Gomega) {
				observedMCS := &kcmv1.MultiClusterService{}
				g.Expect(mgrClient.Get(ctx, multiClusterServiceRef, observedMCS)).To(Succeed())
				g.Expect(observedMCS.Spec.KeepServicesOnSelectorMismatch).To(BeTrue())
			}).Should(Succeed())

			By("removing the matching label from the ClusterDeployment so the ServiceSet is preserved")
			Eventually(func(g Gomega) {
				fresh := &kcmv1.ClusterDeployment{}
				g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(&clusterDeployment), fresh)).To(Succeed())
				delete(fresh.Labels, "test")
				g.Expect(k8sClient.Update(ctx, fresh)).To(Succeed())
			}).Should(Succeed())

			By("waiting for the mgrClient cache to observe the label removal")
			Eventually(func(g Gomega) {
				observedCD := &kcmv1.ClusterDeployment{}
				g.Expect(mgrClient.Get(ctx, client.ObjectKeyFromObject(&clusterDeployment), observedCD)).To(Succeed())
				g.Expect(observedCD.Labels).NotTo(HaveKey("test"))
			}).Should(Succeed())

			By("reconciling to confirm the ServiceSet is preserved while the cluster is mismatched")
			Eventually(func(g Gomega) {
				_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
				g.Expect(err).NotTo(HaveOccurred())
				fresh := &kcmv1.ServiceSet{}
				g.Expect(k8sClient.Get(ctx, serviceSetKey, fresh)).To(Succeed())
				g.Expect(fresh.UID).To(Equal(initialUID))
			}).Should(Succeed())

			By("updating the MultiClusterService Services list while the cluster is mismatched")
			Eventually(func(g Gomega) {
				g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
				multiClusterService.Spec.ServiceSpec.Services = append(
					multiClusterService.Spec.ServiceSpec.Services,
					kcmv1.Service{
						Template:  serviceTemplate3Name,
						Name:      helmChartReleaseName,
						Namespace: "ns3",
					},
				)
				g.Expect(k8sClient.Update(ctx, multiClusterService)).To(Succeed())
			}).Should(Succeed())

			By("re-adding the matching label to the ClusterDeployment so it matches the selector again")
			Eventually(func(g Gomega) {
				fresh := &kcmv1.ClusterDeployment{}
				g.Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(&clusterDeployment), fresh)).To(Succeed())
				if fresh.Labels == nil {
					fresh.Labels = map[string]string{}
				}
				fresh.Labels["test"] = "true"
				g.Expect(k8sClient.Update(ctx, fresh)).To(Succeed())
			}).Should(Succeed())

			By("waiting for the mgrClient cache to observe the rematch and the new Services entry")
			Eventually(func(g Gomega) {
				observedCD := &kcmv1.ClusterDeployment{}
				g.Expect(mgrClient.Get(ctx, client.ObjectKeyFromObject(&clusterDeployment), observedCD)).To(Succeed())
				g.Expect(observedCD.Labels).To(HaveKeyWithValue("test", "true"))

				observedMCS := &kcmv1.MultiClusterService{}
				g.Expect(mgrClient.Get(ctx, multiClusterServiceRef, observedMCS)).To(Succeed())
				g.Expect(observedMCS.Spec.ServiceSpec.Services).To(HaveLen(initialServicesCount + 1))
			}).Should(Succeed())

			By("reconciling and asserting the preserved ServiceSet is updated in place to reflect the new MCS spec")
			Eventually(func(g Gomega) {
				_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
				g.Expect(err).NotTo(HaveOccurred())

				fresh := &kcmv1.ServiceSet{}
				g.Expect(k8sClient.Get(ctx, serviceSetKey, fresh)).To(Succeed())
				g.Expect(fresh.UID).To(Equal(initialUID),
					"ServiceSet UID changed — the controller recreated it on rematch instead of updating in place")
				g.Expect(fresh.DeletionTimestamp.IsZero()).To(BeTrue(),
					"ServiceSet was marked for deletion on rematch")
				g.Expect(fresh.Spec.Services).To(HaveLen(initialServicesCount+1),
					"ServiceSet spec did not converge to the updated MCS Services list after rematch")
			}).Should(Succeed())
		})

		// Regression test for continuous ServiceSet generation bumps caused by
		// in-place mutation of stored spec during every reconcile.
		// Each entry updates the MCS services, drains transient reconciles caused
		// by that spec change, captures ServiceSet.Generation, then reconciles
		// repeatedly and asserts Generation never increases. A growing Generation
		// would signal that the controller is still producing a spec diff against
		// its own stored state.
		DescribeTable("should keep ServiceSet generation stable across reconciles",
			func(services []kcmv1.Service) {
				multiClusterServiceReconciler := &MultiClusterServiceReconciler{
					Client:          mgrClient,
					timeFunc:        func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
					SystemNamespace: testSystemNamespace,
				}

				By("updating MultiClusterService services to the entry's spec")
				Eventually(func(g Gomega) {
					g.Expect(k8sClient.Get(ctx, multiClusterServiceRef, multiClusterService)).To(Succeed())
					multiClusterService.Spec.ServiceSpec.Services = services
					g.Expect(k8sClient.Update(ctx, multiClusterService)).To(Succeed())
				}).Should(Succeed())

				By("draining reconciles until the ServiceSet spec reflects the update")
				// Each reconcile is wrapped in Eventually so that transient
				// conflict errors on MCS status updates (caused by mgrClient
				// cache lag after our spec Update above) get retried until the
				// cache catches up and the reconcile becomes a no-op.
				Eventually(func(g Gomega) {
					_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
					g.Expect(err).NotTo(HaveOccurred())
					fresh := &kcmv1.ServiceSet{}
					g.Expect(k8sClient.Get(ctx, serviceSetKey, fresh)).To(Succeed())
					g.Expect(fresh.Spec.Services).To(HaveLen(len(services)))
				}).Should(Succeed())

				// A couple more reconciles so the controller has converged on a
				// stable spec before we sample Generation.
				for range 2 {
					Eventually(func(g Gomega) {
						_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
						g.Expect(err).NotTo(HaveOccurred())
					}).Should(Succeed())
				}

				fresh := &kcmv1.ServiceSet{}
				Expect(k8sClient.Get(ctx, serviceSetKey, fresh)).To(Succeed())
				initialGeneration := fresh.Generation
				Expect(initialGeneration).To(BeNumerically(">", 0))

				By("asserting ServiceSet generation is stable across repeated reconciles")
				Consistently(func(g Gomega) {
					_, err := multiClusterServiceReconciler.Reconcile(ctx, reconcile.Request{NamespacedName: multiClusterServiceRef})
					g.Expect(err).NotTo(HaveOccurred())
					refreshed := &kcmv1.ServiceSet{}
					g.Expect(k8sClient.Get(ctx, serviceSetKey, refreshed)).To(Succeed())
					g.Expect(refreshed.Generation).To(Equal(initialGeneration),
						"ServiceSet generation bumped from %d to %d — controller is producing a spec diff against its own stored state",
						initialGeneration, refreshed.Generation)
				}, 3*time.Second, 100*time.Millisecond).Should(Succeed())
			},
			Entry("service with inline Values",
				[]kcmv1.Service{
					{
						Template:  serviceTemplate1Name,
						Name:      helmChartReleaseName,
						Namespace: "ns1",
						Values:    "foo: bar",
					},
				},
			),
			Entry("service with ValuesFrom only",
				[]kcmv1.Service{
					{
						Template:  serviceTemplate2Name,
						Name:      helmChartReleaseName,
						Namespace: "ns2",
						ValuesFrom: []kcmv1.ValuesFrom{
							{Kind: "ConfigMap", Name: "helm-values"},
						},
					},
				},
			),
			Entry("service with no values, template with LocalSourceRef and no version",
				[]kcmv1.Service{
					{
						Template:  serviceTemplate3Name,
						Name:      helmChartReleaseName,
						Namespace: "ns3",
					},
				},
			),
			Entry("mixed: inline Values, ValuesFrom, and LocalSourceRef-backed template",
				[]kcmv1.Service{
					{
						Template:  serviceTemplate1Name,
						Name:      helmChartReleaseName,
						Namespace: "ns1",
						Values:    "foo: bar",
					},
					{
						Template:  serviceTemplate2Name,
						Name:      helmChartReleaseName,
						Namespace: "ns2",
						ValuesFrom: []kcmv1.ValuesFrom{
							{Kind: "ConfigMap", Name: "helm-values"},
						},
					},
					{
						Template:  serviceTemplate3Name,
						Name:      helmChartReleaseName,
						Namespace: "ns3",
					},
				},
			),
		)
	})
})

// Test_Reconcile_mixedErrorAndBlockedPersistsMatchingClusters verifies that a reconcile which
// both hits a real, unexpected error on one matching cluster and finds another matching cluster
// blocked on a MultiClusterService dependency still persists the blocked cluster in
// .status.matchingClusters. Reconcile's deferred updateStatus writes the status even when
// reconcileUpdate returns an error, so bailing out before setMatchingClusters ran would persist
// a matchingClusters list that never mentions the blocked cluster - and it would stay that way
// for as long as the unrelated error keeps recurring. It also verifies that, because dependency
// readiness could not be established for cdErr, MultiClusterServiceDependencyReady is persisted
// as Unknown (not False) even though cdBlocked was genuinely found waiting on a dependency.
func Test_Reconcile_mixedErrorAndBlockedPersistsMatchingClusters(t *testing.T) {
	const (
		mcsName     = "mcs-mixed"
		depMCSName  = "dep-mcs"
		cdErrName   = "cd-err"     // its dependency ServiceSet Get fails with a real error
		cdBlockName = "cd-blocked" // its dependency ServiceSet is simply absent -> blocked
		cdNamespace = "test-ns"
		sysNS       = "kcm-system"
	)

	matchingLabels := map[string]string{"test": "true"}
	newCD := func(name string) *kcmv1.ClusterDeployment {
		return &kcmv1.ClusterDeployment{
			Name: name, Namespace: cdNamespace, Labels: matchingLabels,
		}
	}
	cdErr, cdBlocked := newCD(cdErrName), newCD(cdBlockName)

	depMCS := &kcmv1.MultiClusterService{
		Name: depMCSName,
		Spec: kcmv1.MultiClusterServiceSpec{
			ClusterSelector: metav1.LabelSelector{MatchLabels: matchingLabels},
			ServiceSpec: kcmv1.ServiceSpec{
				Services: []kcmv1.Service{{Template: "tmpl", Name: "svc", Namespace: "ns"}},
			},
		},
	}

	// The MCS under test declares no services of its own, so template/service-dependency
	// validation passes trivially and the only thing gating its ServiceSets is depMCS.
	// KeepServicesOnSelectorMismatch avoids the cleanup pass, which is irrelevant here.
	mcs := &kcmv1.MultiClusterService{
		Name:       mcsName,
		Finalizers: []string{kcmv1.MultiClusterServiceFinalizer},
		Labels:     map[string]string{kcmv1.GenericComponentNameLabel: kcmv1.GenericComponentLabelValueKCM},
		Spec: kcmv1.MultiClusterServiceSpec{
			ClusterSelector:                metav1.LabelSelector{MatchLabels: matchingLabels},
			DependsOn:                      []string{depMCSName},
			KeepServicesOnSelectorMismatch: true,
		},
	}
	mgmt := &kcmv1.Management{Name: kcmv1.ManagementName}

	// Fail the Get only for cdErr's dependency ServiceSet; cdBlocked's is absent (NotFound).
	errSSetKey := serviceset.ObjectKey(sysNS, cdErr, depMCS)
	// The gate resolves desired versions before it reaches any ServiceSet.
	depTemplate := &kcmv1.ServiceTemplate{
		Namespace: errSSetKey.Namespace, Name: "tmpl",
		Spec: kcmv1.ServiceTemplateSpec{Version: "1.0.0"},
	}

	c := fake.NewClientBuilder().
		WithScheme(testscheme.Scheme).
		WithObjects(mcs, depMCS, cdErr, cdBlocked, mgmt, depTemplate).
		WithStatusSubresource(&kcmv1.MultiClusterService{}).
		WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetMultiClusterServiceIndexKey, kcmv1.ExtractServiceSetMultiClusterService).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*kcmv1.ServiceSet); ok && key == errSSetKey {
					return errors.New("transient API server error")
				}
				return c.Get(ctx, key, obj, opts...)
			},
		}).
		Build()

	r := &MultiClusterServiceReconciler{
		Client:          c,
		SystemNamespace: sysNS,
		timeFunc:        func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
	}

	_, err := r.Reconcile(t.Context(), reconcile.Request{Name: mcsName})
	if err == nil {
		t.Fatal("expected the real error from the failing cluster to be propagated, got nil")
	}

	got := &kcmv1.MultiClusterService{}
	if getErr := c.Get(t.Context(), client.ObjectKey{Name: mcsName}, got); getErr != nil {
		t.Fatalf("failed to get the reconciled MultiClusterService: %v", getErr)
	}

	// The conditions and matchingClusters are persisted by the same status update. cdErr's real
	// error means dependency readiness as a whole could not be established, so the condition must
	// report Unknown rather than False - False would assert that only cdBlocked is waiting, when
	// cdErr's status is actually unknown, not confirmed ready.
	depCond := apimeta.FindStatusCondition(got.Status.Conditions, kcmv1.MultiClusterServiceDependencyReadyCondition)
	if depCond == nil || depCond.Status != metav1.ConditionUnknown || depCond.Reason != kcmv1.MultiClusterServiceDependencyCheckFailedReason {
		t.Fatalf("expected an Unknown %s condition with reason %s, got %+v",
			kcmv1.MultiClusterServiceDependencyReadyCondition, kcmv1.MultiClusterServiceDependencyCheckFailedReason, depCond)
	}

	if len(got.Status.MatchingClusters) != 1 {
		t.Fatalf("expected the blocked cluster to be persisted in .status.matchingClusters, got %d entries: %+v",
			len(got.Status.MatchingClusters), got.Status.MatchingClusters)
	}
	blockedEntry := got.Status.MatchingClusters[0]
	if blockedEntry.Name != cdBlockName || blockedEntry.Namespace != cdNamespace {
		t.Errorf("expected the entry to be for %s/%s, got %s/%s", cdNamespace, cdBlockName, blockedEntry.Namespace, blockedEntry.Name)
	}
	if blockedEntry.Deployed {
		t.Error("expected the blocked cluster to be reported as not deployed")
	}
	if blockedEntry.Reason != kcmv1.MultiClusterServiceDependencyNotReadyReason {
		t.Errorf("expected reason %q, got %q", kcmv1.MultiClusterServiceDependencyNotReadyReason, blockedEntry.Reason)
	}
	if blockedEntry.Message == "" {
		t.Error("expected a message describing what the blocked cluster is waiting on")
	}
}

// Test_Reconcile_dependencyCheckErrorReportsUnknown verifies the pure error case: when
// okToReconcileServiceSet fails with a real, unexpected error and nothing ends up in blocked
// (no cluster was found waiting on a dependency), MultiClusterServiceDependencyReady must be
// persisted as Unknown - not True. Before this was fixed, len(blocked) == 0 made
// setDependencyReadyCondition report Ready=True/Succeeded despite dependency readiness never
// having actually been established for this matching cluster, and the deferred updateStatus in
// Reconcile persists that misleading status even though reconcileUpdate returns the real error.
func Test_Reconcile_dependencyCheckErrorReportsUnknown(t *testing.T) {
	const (
		mcsName     = "mcs-checkerr"
		depMCSName  = "dep-mcs"
		cdName      = "cd-err"
		cdNamespace = "test-ns"
		sysNS       = "kcm-system"
	)

	matchingLabels := map[string]string{"test": "true"}
	cd := &kcmv1.ClusterDeployment{
		Name: cdName, Namespace: cdNamespace, Labels: matchingLabels,
	}
	depMCS := &kcmv1.MultiClusterService{
		Name: depMCSName,
		Spec: kcmv1.MultiClusterServiceSpec{
			ClusterSelector: metav1.LabelSelector{MatchLabels: matchingLabels},
			ServiceSpec: kcmv1.ServiceSpec{
				Services: []kcmv1.Service{{Template: "tmpl", Name: "svc", Namespace: "ns"}},
			},
		},
	}
	mcs := &kcmv1.MultiClusterService{
		Name:       mcsName,
		Finalizers: []string{kcmv1.MultiClusterServiceFinalizer},
		Labels:     map[string]string{kcmv1.GenericComponentNameLabel: kcmv1.GenericComponentLabelValueKCM},
		Spec: kcmv1.MultiClusterServiceSpec{
			ClusterSelector:                metav1.LabelSelector{MatchLabels: matchingLabels},
			DependsOn:                      []string{depMCSName},
			KeepServicesOnSelectorMismatch: true,
		},
	}
	mgmt := &kcmv1.Management{Name: kcmv1.ManagementName}

	// The only matching cluster's dependency ServiceSet Get fails with a real (non-NotFound)
	// error, so it never lands in blocked - dependencyCheckErrs is the only signal.
	errSSetKey := serviceset.ObjectKey(sysNS, cd, depMCS)
	// The gate resolves the dependency's desired versions from its ServiceTemplate before it
	// reaches any ServiceSet, so the template has to exist for this to test what it says.
	depTemplate := &kcmv1.ServiceTemplate{
		Namespace: errSSetKey.Namespace, Name: "tmpl",
		Spec: kcmv1.ServiceTemplateSpec{Version: "1.0.0"},
	}

	c := fake.NewClientBuilder().
		WithScheme(testscheme.Scheme).
		WithObjects(mcs, depMCS, cd, mgmt, depTemplate).
		WithStatusSubresource(&kcmv1.MultiClusterService{}).
		WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetMultiClusterServiceIndexKey, kcmv1.ExtractServiceSetMultiClusterService).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*kcmv1.ServiceSet); ok && key == errSSetKey {
					return errors.New("transient API server error")
				}
				return c.Get(ctx, key, obj, opts...)
			},
		}).
		Build()

	r := &MultiClusterServiceReconciler{
		Client:          c,
		SystemNamespace: sysNS,
		timeFunc:        func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
	}

	_, err := r.Reconcile(t.Context(), reconcile.Request{Name: mcsName})
	if err == nil {
		t.Fatal("expected the real dependency-check error to be propagated, got nil")
	}

	got := &kcmv1.MultiClusterService{}
	if getErr := c.Get(t.Context(), client.ObjectKey{Name: mcsName}, got); getErr != nil {
		t.Fatalf("failed to get the reconciled MultiClusterService: %v", getErr)
	}

	depCond := apimeta.FindStatusCondition(got.Status.Conditions, kcmv1.MultiClusterServiceDependencyReadyCondition)
	if depCond == nil {
		t.Fatalf("expected the %s condition to be set", kcmv1.MultiClusterServiceDependencyReadyCondition)
	}
	if depCond.Status == metav1.ConditionTrue {
		t.Fatalf("dependency readiness could not be established, but the persisted condition claims True: %+v", depCond)
	}
	if depCond.Status != metav1.ConditionUnknown || depCond.Reason != kcmv1.MultiClusterServiceDependencyCheckFailedReason {
		t.Errorf("expected Unknown/%s, got %s/%s", kcmv1.MultiClusterServiceDependencyCheckFailedReason, depCond.Status, depCond.Reason)
	}
}

// Test_Reconcile_resolvesDependenciesOncePerReconcile verifies that a dependency MultiClusterService
// is fetched exactly once per reconcile, not once per matching target. okToReconcileServiceSet is
// called once for every matching ClusterDeployment (and once more for self-management, if set);
// before resolveDependencies, each of those calls independently re-fetched every entry in
// DependsOn, so the same dependency MCS was Get'd (and deep-copied by the cached client) once per
// target instead of once total - O(targets x len(DependsOn)) work every 10-second reconcile.
func Test_Reconcile_resolvesDependenciesOncePerReconcile(t *testing.T) {
	const (
		mcsName     = "mcs-many-targets"
		depMCSName  = "dep-mcs"
		cdNamespace = "test-ns"
		sysNS       = "kcm-system"
	)

	matchingLabels := map[string]string{"test": "true"}
	cd1 := &kcmv1.ClusterDeployment{Name: "cd1", Namespace: cdNamespace, Labels: matchingLabels}
	cd2 := &kcmv1.ClusterDeployment{Name: "cd2", Namespace: cdNamespace, Labels: matchingLabels}
	depMCS := &kcmv1.MultiClusterService{
		Name: depMCSName,
		Spec: kcmv1.MultiClusterServiceSpec{
			ClusterSelector: metav1.LabelSelector{MatchLabels: matchingLabels},
			ServiceSpec: kcmv1.ServiceSpec{
				Services: []kcmv1.Service{{Template: "tmpl", Name: "svc", Namespace: "ns"}},
			},
		},
	}
	// depMCS never gets a ServiceSet for either cd in this test, so both cd1 and cd2 stay
	// blocked on it - exercising okToReconcileServiceSet for both targets.
	mcs := &kcmv1.MultiClusterService{
		Name:       mcsName,
		Finalizers: []string{kcmv1.MultiClusterServiceFinalizer},
		Labels:     map[string]string{kcmv1.GenericComponentNameLabel: kcmv1.GenericComponentLabelValueKCM},
		Spec: kcmv1.MultiClusterServiceSpec{
			ClusterSelector: metav1.LabelSelector{MatchLabels: matchingLabels},
			DependsOn:       []string{depMCSName},
		},
	}
	mgmt := &kcmv1.Management{Name: kcmv1.ManagementName}

	var depMCSGets int
	c := fake.NewClientBuilder().
		WithScheme(testscheme.Scheme).
		WithObjects(mcs, depMCS, cd1, cd2, mgmt).
		WithStatusSubresource(&kcmv1.MultiClusterService{}).
		WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetMultiClusterServiceIndexKey, kcmv1.ExtractServiceSetMultiClusterService).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*kcmv1.MultiClusterService); ok && key.Name == depMCSName {
					depMCSGets++
				}
				return c.Get(ctx, key, obj, opts...)
			},
		}).
		Build()

	r := &MultiClusterServiceReconciler{
		Client:          c,
		SystemNamespace: sysNS,
		timeFunc:        func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
	}

	if _, err := r.Reconcile(t.Context(), reconcile.Request{Name: mcsName}); err != nil {
		t.Fatalf("expected no error (both targets are merely blocked, not a real failure), got: %v", err)
	}

	if depMCSGets != 1 {
		t.Errorf("expected the dependency MultiClusterService to be fetched exactly once for 2 matching targets, got %d fetches", depMCSGets)
	}

	got := &kcmv1.MultiClusterService{}
	if err := c.Get(t.Context(), client.ObjectKey{Name: mcsName}, got); err != nil {
		t.Fatalf("failed to get the reconciled MultiClusterService: %v", err)
	}
	if len(got.Status.MatchingClusters) != 2 {
		t.Fatalf("expected both matching clusters to be processed and surfaced as blocked, got %d: %+v",
			len(got.Status.MatchingClusters), got.Status.MatchingClusters)
	}
}

// Test_setMatchingClusters_regionalPropagatesAfterUnblock verifies that a cluster first observed
// while blocked - Regional defaults to false then, since it isn't computed for blocked entries -
// picks up its real Regional value once it unblocks and a ServiceSet reports it deployed. The
// merge in setMatchingClusters preserves most fields of a previously observed entry (e.g.
// LastTransitionTime unless Deployed actually changed), but Regional and the object reference
// must always be refreshed from the freshly computed value, or a cluster observed as
// non-regional while blocked would incorrectly stay non-regional forever.
func Test_setMatchingClusters_regionalPropagatesAfterUnblock(t *testing.T) {
	const (
		cdName      = "test-cd"
		cdNamespace = "test-ns"
		credName    = "test-cred"
		sysNS       = "kcm-system"
	)

	cd := &kcmv1.ClusterDeployment{
		Name: cdName, Namespace: cdNamespace,
		Spec: kcmv1.ClusterDeploymentSpec{Credential: credName},
	}
	cred := &kcmv1.Credential{
		Name: credName, Namespace: cdNamespace,
		Spec: kcmv1.CredentialSpec{Region: "us-east-1"},
	}

	r := &MultiClusterServiceReconciler{
		Client:          fake.NewClientBuilder().WithScheme(testscheme.Scheme).WithObjects(cd, cred).Build(),
		SystemNamespace: sysNS,
		timeFunc:        func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
	}

	// Simulate a prior reconcile that observed this cluster while blocked: Regional was never
	// computed for blocked entries before this fix, so it defaulted to false.
	mcs := &kcmv1.MultiClusterService{
		Name: "mcs",
		Status: kcmv1.MultiClusterServiceStatus{
			MatchingClusters: []kcmv1.MatchingCluster{
				{
					ObjectReference: &corev1.ObjectReference{
						Kind:       kcmv1.ClusterDeploymentKind,
						Name:       cdName,
						Namespace:  cdNamespace,
						APIVersion: kcmv1.GroupVersion.WithKind(kcmv1.ClusterDeploymentKind).GroupVersion().String(),
					},
					Regional: false,
					Deployed: false,
					Reason:   kcmv1.MultiClusterServiceDependencyNotReadyReason,
					Message:  "waiting on dependency",
				},
			},
		},
	}

	serviceSets := []kcmv1.ServiceSet{
		{
			Name: "cd-sset", Namespace: cdNamespace,
			Spec: kcmv1.ServiceSetSpec{Cluster: cdName},
			Status: kcmv1.ServiceSetStatus{
				Deployed: true,
				Cluster: &corev1.ObjectReference{
					Kind:       kcmv1.ClusterDeploymentKind,
					Name:       cdName,
					Namespace:  cdNamespace,
					APIVersion: kcmv1.GroupVersion.WithKind(kcmv1.ClusterDeploymentKind).GroupVersion().String(),
				},
			},
		},
	}

	if err := r.setMatchingClusters(t.Context(), mcs, serviceSets, nil); err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if len(mcs.Status.MatchingClusters) != 1 {
		t.Fatalf("expected exactly one matchingClusters entry, got %d: %+v", len(mcs.Status.MatchingClusters), mcs.Status.MatchingClusters)
	}
	got := mcs.Status.MatchingClusters[0]
	if !got.Deployed {
		t.Error("expected the cluster to be reported as deployed")
	}
	if !got.Regional {
		t.Error("expected Regional to be true now that the cluster has unblocked and its Credential region was resolved")
	}
}

// Test_setMatchingClusters_regionalPopulatedWhileBlocked verifies that a blocked ClusterDeployment
// gets its Regional value computed immediately, on first observation, rather than only ever
// defaulting to false because Regional is never looked up for blocked entries.
func Test_setMatchingClusters_regionalPopulatedWhileBlocked(t *testing.T) {
	const (
		cdName      = "test-cd"
		cdNamespace = "test-ns"
		credName    = "test-cred"
		sysNS       = "kcm-system"
	)

	cd := &kcmv1.ClusterDeployment{
		Name: cdName, Namespace: cdNamespace,
		Spec: kcmv1.ClusterDeploymentSpec{Credential: credName},
	}
	cred := &kcmv1.Credential{
		Name: credName, Namespace: cdNamespace,
		Spec: kcmv1.CredentialSpec{Region: "us-east-1"},
	}

	r := &MultiClusterServiceReconciler{
		Client:          fake.NewClientBuilder().WithScheme(testscheme.Scheme).WithObjects(cd, cred).Build(),
		SystemNamespace: sysNS,
		timeFunc:        func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
	}

	mcs := &kcmv1.MultiClusterService{Name: "mcs"}
	blocked := []blockedCluster{
		{
			ref: &corev1.ObjectReference{
				Kind:       kcmv1.ClusterDeploymentKind,
				Name:       cdName,
				Namespace:  cdNamespace,
				APIVersion: kcmv1.GroupVersion.WithKind(kcmv1.ClusterDeploymentKind).GroupVersion().String(),
			},
			msg: "waiting on dependency",
		},
	}

	if err := r.setMatchingClusters(t.Context(), mcs, nil, blocked); err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if len(mcs.Status.MatchingClusters) != 1 {
		t.Fatalf("expected exactly one matchingClusters entry, got %d: %+v", len(mcs.Status.MatchingClusters), mcs.Status.MatchingClusters)
	}
	got := mcs.Status.MatchingClusters[0]
	if got.Deployed {
		t.Error("expected the blocked cluster to be reported as not deployed")
	}
	if !got.Regional {
		t.Error("expected Regional to be true even while the cluster is blocked, since its Credential region is resolvable")
	}
}

// Test_setMatchingClusters_selfManagementAndClusterDeploymentNameCollision verifies that the
// self-management pseudo-target (a SveltosCluster always named mgmt/mgmt) does not collide with
// an unrelated real ClusterDeployment that happens to also be named "mgmt" in namespace "mgmt".
// Both are legitimate, independent matching-cluster targets counted in the readiness denominator;
// keying clusterEntries/observedClustersMap by namespace/name alone would make the blocked
// self-management entry silently overwrite (or be overwritten by) the ClusterDeployment's real,
// deployed status, since blocked is applied after serviceSets and both would land under the same
// map key without Kind in the key.
func Test_setMatchingClusters_selfManagementAndClusterDeploymentNameCollision(t *testing.T) {
	const sysNS = "kcm-system"

	cd := &kcmv1.ClusterDeployment{
		Name: "mgmt", Namespace: "mgmt",
		Spec: kcmv1.ClusterDeploymentSpec{Credential: "cred1"},
	}
	cred := &kcmv1.Credential{
		Name: "cred1", Namespace: "mgmt",
	}

	r := &MultiClusterServiceReconciler{
		Client:          fake.NewClientBuilder().WithScheme(testscheme.Scheme).WithObjects(cd, cred).Build(),
		SystemNamespace: sysNS,
		timeFunc:        func() time.Time { return time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC) },
	}

	mcs := &kcmv1.MultiClusterService{Name: "mcs"}
	serviceSets := []kcmv1.ServiceSet{
		{
			Name: "cd-sset", Namespace: "mgmt",
			Spec: kcmv1.ServiceSetSpec{Cluster: "mgmt"},
			Status: kcmv1.ServiceSetStatus{
				Deployed: true,
				Cluster: &corev1.ObjectReference{
					Kind:       kcmv1.ClusterDeploymentKind,
					Name:       "mgmt",
					Namespace:  "mgmt",
					APIVersion: kcmv1.GroupVersion.WithKind(kcmv1.ClusterDeploymentKind).GroupVersion().String(),
				},
			},
		},
	}
	blocked := []blockedCluster{
		{ref: serviceset.SelfManagementClusterReference(), msg: "waiting on dependency"},
	}

	if err := r.setMatchingClusters(t.Context(), mcs, serviceSets, blocked); err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if len(mcs.Status.MatchingClusters) != 2 {
		t.Fatalf("expected two distinct matchingClusters entries (ClusterDeployment mgmt/mgmt and SveltosCluster mgmt/mgmt), got %d: %+v",
			len(mcs.Status.MatchingClusters), mcs.Status.MatchingClusters)
	}

	var cdEntry, selfMgmtEntry *kcmv1.MatchingCluster
	for i := range mcs.Status.MatchingClusters {
		e := &mcs.Status.MatchingClusters[i]
		switch e.Kind {
		case kcmv1.ClusterDeploymentKind:
			cdEntry = e
		case libsveltosv1beta1.SveltosClusterKind:
			selfMgmtEntry = e
		}
	}
	if cdEntry == nil {
		t.Fatal("expected a ClusterDeployment-kind entry for mgmt/mgmt")
	} else if !cdEntry.Deployed {
		t.Error("expected the ClusterDeployment entry to be reported as deployed")
	}
	if selfMgmtEntry == nil {
		t.Fatal("expected a SveltosCluster-kind entry for the self-management mgmt/mgmt pseudo-target")
	} else if selfMgmtEntry.Deployed {
		t.Error("expected the self-management entry to be reported as not deployed (it's blocked)")
	}
}

// Test_setClustersCondition verifies the numerator of the ClusterInReadyState condition. In
// particular, a ServiceSet left over from an earlier unblocked reconcile keeps reporting
// Deployed after its cluster becomes dependency-blocked again (it is deliberately not deleted),
// but it is no longer kept in sync, so it must not be counted as ready - otherwise this
// condition would contradict the same cluster's .status.matchingClusters entry, which
// setMatchingClusters reports as not deployed with a MultiClusterServiceDependencyNotReady
// reason.
func Test_setClustersCondition(t *testing.T) {
	const (
		cdName      = "test-cd"
		cdNamespace = "test-ns"
		sysNS       = "kcm-system"
	)

	cdServiceSet := func(deployed, deleting bool) kcmv1.ServiceSet {
		ss := kcmv1.ServiceSet{
			Name: "cd-sset", Namespace: cdNamespace,
			Spec:   kcmv1.ServiceSetSpec{Cluster: cdName},
			Status: kcmv1.ServiceSetStatus{Deployed: deployed},
		}
		if deleting {
			now := metav1.Now()
			ss.DeletionTimestamp = &now
			ss.Finalizers = []string{kcmv1.ServiceSetFinalizer}
		}
		return ss
	}

	// The self-management ServiceSet has no .spec.cluster and targets the mgmt pseudo-cluster.
	mgmtServiceSet := kcmv1.ServiceSet{
		Name: "management-sset", Namespace: sysNS,
		Status: kcmv1.ServiceSetStatus{Deployed: true},
	}

	blockedCD := blockedCluster{
		ref: &corev1.ObjectReference{
			Kind:       kcmv1.ClusterDeploymentKind,
			Name:       cdName,
			Namespace:  cdNamespace,
			APIVersion: kcmv1.GroupVersion.WithKind(kcmv1.ClusterDeploymentKind).GroupVersion().String(),
		},
		msg: "waiting on dependency",
	}
	blockedMgmt := blockedCluster{ref: serviceset.SelfManagementClusterReference(), msg: "waiting on dependency"}

	// A ClusterDeployment-backed ServiceSet that happens to target a ClusterDeployment literally
	// named "mgmt" in namespace "mgmt" - same namespace/name as the self-management pseudo-target,
	// but a different Kind (ClusterDeployment vs SveltosCluster) and thus a wholly unrelated target.
	mgmtNamedCDServiceSet := kcmv1.ServiceSet{
		Name: "mgmt-cd-sset", Namespace: "mgmt",
		Spec:   kcmv1.ServiceSetSpec{Cluster: "mgmt"},
		Status: kcmv1.ServiceSetStatus{Deployed: true},
	}

	tests := []struct {
		name        string
		wantMessage string
		wantStatus  metav1.ConditionStatus
		serviceSets []kcmv1.ServiceSet
		blocked     []blockedCluster
		totalCount  int
	}{
		{
			name:        "deployed ServiceSet on a cluster that is not blocked is ready",
			totalCount:  1,
			serviceSets: []kcmv1.ServiceSet{cdServiceSet(true, false)},
			wantMessage: "1/1",
			wantStatus:  metav1.ConditionTrue,
		},
		{
			name:        "stale deployed ServiceSet on a re-blocked cluster is not ready",
			totalCount:  1,
			serviceSets: []kcmv1.ServiceSet{cdServiceSet(true, false)},
			blocked:     []blockedCluster{blockedCD},
			wantMessage: "0/1",
			wantStatus:  metav1.ConditionFalse,
		},
		{
			name:        "stale deployed self-management ServiceSet on a re-blocked mgmt cluster is not ready",
			totalCount:  1,
			serviceSets: []kcmv1.ServiceSet{mgmtServiceSet},
			blocked:     []blockedCluster{blockedMgmt},
			wantMessage: "0/1",
			wantStatus:  metav1.ConditionFalse,
		},
		{
			name:        "only the blocked cluster is excluded, the other still counts",
			totalCount:  2,
			serviceSets: []kcmv1.ServiceSet{cdServiceSet(true, false), mgmtServiceSet},
			blocked:     []blockedCluster{blockedCD},
			wantMessage: "1/2",
			wantStatus:  metav1.ConditionFalse,
		},
		{
			name:        "ServiceSet being deleted is not counted",
			totalCount:  1,
			serviceSets: []kcmv1.ServiceSet{cdServiceSet(true, true)},
			wantMessage: "0/1",
			wantStatus:  metav1.ConditionFalse,
		},
		{
			// Regression: without Kind in blockedKeys, a blocked self-management pseudo-target
			// (SveltosCluster mgmt/mgmt) would collide on namespace/name with this unrelated,
			// deployed ClusterDeployment also named mgmt/mgmt and wrongly get excluded here too.
			name:        "blocked self-management target does not collide with an unrelated ClusterDeployment named mgmt/mgmt",
			totalCount:  1,
			serviceSets: []kcmv1.ServiceSet{mgmtNamedCDServiceSet},
			blocked:     []blockedCluster{blockedMgmt},
			wantMessage: "1/1",
			wantStatus:  metav1.ConditionTrue,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mcs := &kcmv1.MultiClusterService{Name: "mcs"}
			r := &MultiClusterServiceReconciler{SystemNamespace: sysNS}
			r.setClustersCondition(t.Context(), mcs, tt.totalCount, tt.serviceSets, tt.blocked)

			cond := apimeta.FindStatusCondition(mcs.Status.Conditions, kcmv1.ClusterInReadyStateCondition)
			if cond == nil {
				t.Fatalf("expected the %s condition to be set", kcmv1.ClusterInReadyStateCondition)
			}
			if cond.Message != tt.wantMessage {
				t.Errorf("expected message %q, got %q", tt.wantMessage, cond.Message)
			}
			if cond.Status != tt.wantStatus {
				t.Errorf("expected status %q, got %q", tt.wantStatus, cond.Status)
			}
		})
	}
}

// Test_setDependencyReadyCondition verifies that a real, unexpected error checking dependencies
// (checkErr) takes priority over the blocked state: dependency readiness could not be
// established for at least one matching cluster in that case, so the condition must report
// Unknown rather than claiming True (nothing waiting) or False (only these specific clusters
// waiting) - both of which would assert more than is actually known, even when other clusters
// were genuinely found blocked in the same reconcile.
func Test_setDependencyReadyCondition(t *testing.T) {
	blockedCD := blockedCluster{
		ref: &corev1.ObjectReference{Kind: kcmv1.ClusterDeploymentKind, Name: "cd", Namespace: "ns"},
		msg: "waiting on dependency",
	}
	checkErr := errors.New("failed to get MultiClusterService dep: transient API server error")

	tests := []struct {
		name        string
		blocked     []blockedCluster
		checkErr    error
		wantStatus  metav1.ConditionStatus
		wantReason  string
		wantMessage string
	}{
		{
			name:       "nothing blocked, no check error: ready",
			wantStatus: metav1.ConditionTrue,
			wantReason: kcmv1.SucceededReason,
		},
		{
			name:        "blocked, no check error: not ready",
			blocked:     []blockedCluster{blockedCD},
			wantStatus:  metav1.ConditionFalse,
			wantReason:  kcmv1.MultiClusterServiceDependencyNotReadyReason,
			wantMessage: "waiting for MultiClusterService dependencies to be ready on 1 matching cluster(s)",
		},
		{
			name:       "check error, nothing blocked: unknown, not ready=true",
			checkErr:   checkErr,
			wantStatus: metav1.ConditionUnknown,
			wantReason: kcmv1.MultiClusterServiceDependencyCheckFailedReason,
		},
		{
			name:       "check error and blocked: unknown takes priority over blocked",
			blocked:    []blockedCluster{blockedCD},
			checkErr:   checkErr,
			wantStatus: metav1.ConditionUnknown,
			wantReason: kcmv1.MultiClusterServiceDependencyCheckFailedReason,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mcs := &kcmv1.MultiClusterService{Name: "mcs", Generation: 3}
			r := &MultiClusterServiceReconciler{}
			r.setDependencyReadyCondition(mcs, tt.blocked, tt.checkErr)

			cond := apimeta.FindStatusCondition(mcs.Status.Conditions, kcmv1.MultiClusterServiceDependencyReadyCondition)
			if cond == nil {
				t.Fatalf("expected the %s condition to be set", kcmv1.MultiClusterServiceDependencyReadyCondition)
			}
			if cond.Status != tt.wantStatus {
				t.Errorf("expected status %q, got %q", tt.wantStatus, cond.Status)
			}
			if cond.Reason != tt.wantReason {
				t.Errorf("expected reason %q, got %q", tt.wantReason, cond.Reason)
			}
			if tt.wantMessage != "" && cond.Message != tt.wantMessage {
				t.Errorf("expected message %q, got %q", tt.wantMessage, cond.Message)
			}
			if cond.ObservedGeneration != mcs.Generation {
				t.Errorf("expected ObservedGeneration %d, got %d", mcs.Generation, cond.ObservedGeneration)
			}
		})
	}
}

// Test_deployedAtDesiredVersion covers the rule the cross-MCS gate applies per service:
// Deployed is not enough, the reported version has to be the one the ServiceSet asks for,
// and that has to be the one the MultiClusterService asks for.
func Test_deployedAtDesiredVersion(t *testing.T) {
	const ns = "ns"

	desired := func(services ...string) map[client.ObjectKey]string {
		out := make(map[client.ObjectKey]string, len(services))
		for i := 0; i < len(services); i += 2 {
			out[serviceset.ServiceKey(ns, services[i])] = services[i+1]
		}
		return out
	}
	// One service's entry in a ServiceSet's spec and status at once.
	service := func(name, specVersion, statusVersion, state string) (kcmv1.ServiceWithValues, kcmv1.ServiceState) {
		return kcmv1.ServiceWithValues{Name: name, Namespace: ns, Template: "tmpl", Version: specVersion},
			kcmv1.ServiceState{Name: name, Namespace: ns, Template: "tmpl", Version: statusVersion, State: state}
	}
	serviceSet := func(services ...string) *kcmv1.ServiceSet {
		sset := new(kcmv1.ServiceSet)
		for i := 0; i < len(services); i += 4 {
			spec, status := service(services[i], services[i+1], services[i+2], services[i+3])
			sset.Spec.Services = append(sset.Spec.Services, spec)
			sset.Status.Services = append(sset.Status.Services, status)
		}
		return sset
	}

	const (
		v120 = "1.2.0"
		v121 = "1.2.1"
		dep  = kcmv1.ServiceStateDeployed
	)

	tests := []struct {
		name         string
		sset         *kcmv1.ServiceSet
		desired      map[client.ObjectKey]string
		wantDeployed int
		wantLagging  []string
	}{
		{
			name:         "every service Deployed on the desired version",
			sset:         serviceSet("a", v121, v121, dep),
			desired:      desired("a", v121),
			wantDeployed: 1,
		},
		{
			// The observed defect: Deployed, but still on the version before the upgrade.
			name:         "Deployed on the previous version does not count",
			sset:         serviceSet("a", v120, v120, dep),
			desired:      desired("a", v121),
			wantDeployed: 0,
			wantLagging:  []string{"a 1.2.0 -> 1.2.1"},
		},
		{
			name:         "upgrade in flight does not count",
			sset:         serviceSet("a", v121, v120, dep),
			desired:      desired("a", v121),
			wantDeployed: 0,
			wantLagging:  []string{"a 1.2.0 -> 1.2.1"},
		},
		{
			name:         "right version but not Deployed does not count",
			sset:         serviceSet("a", v121, v121, kcmv1.ServiceStateNotDeployed),
			desired:      desired("a", v121),
			wantDeployed: 0,
		},
		{
			// A partially upgraded dependency, what the 3/3-Deployed report hid.
			name:         "only the services that reached the version count",
			sset:         serviceSet("a", v121, v121, dep, "b", v120, v120, dep, "c", v121, v121, dep),
			desired:      desired("a", v121, "b", v121, "c", v121),
			wantDeployed: 2,
			wantLagging:  []string{"b 1.2.0 -> 1.2.1"},
		},
		{
			// Services of another owner sharing the ServiceSet are not this one's business.
			name:         "services outside the dependency are ignored",
			sset:         serviceSet("a", v121, v121, dep, "other", v120, v120, dep),
			desired:      desired("a", v121),
			wantDeployed: 1,
		},
		{
			name:         "the named services stay bounded",
			sset:         serviceSet("a", v120, v120, dep, "b", v120, v120, dep, "c", v120, v120, dep, "d", v120, v120, dep),
			desired:      desired("a", v121, "b", v121, "c", v121, "d", v121),
			wantDeployed: 0,
			wantLagging:  []string{"a 1.2.0 -> 1.2.1", "b 1.2.0 -> 1.2.1", "c 1.2.0 -> 1.2.1"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deployed, lagging := deployedAtDesiredVersion(tt.sset, tt.desired)
			if deployed != tt.wantDeployed {
				t.Fatalf("expected deployed=%d, got %d", tt.wantDeployed, deployed)
			}
			if !slices.Equal(lagging, tt.wantLagging) {
				t.Fatalf("expected lagging=%v, got %v", tt.wantLagging, lagging)
			}
		})
	}
}

// Test_dependencyCheckMessage verifies that the DependencyReady condition's Message stays bounded
// regardless of how many (target, dependency) pairs contributed a real error this reconcile -
// checkErr accumulates one wrapped error per pair, proportional to matching-cluster count x
// len(DependsOn), and unlike checkErr itself (still returned/logged in full by the caller), this
// message is persisted on mcs.Status and must not grow toward API object size limits.
func Test_dependencyCheckMessage(t *testing.T) {
	t.Run("short error is not truncated and reports its count", func(t *testing.T) {
		checkErr := errors.New("failed to get MultiClusterService dep: transient API server error")
		msg := dependencyCheckMessage(checkErr)

		if !strings.Contains(msg, "(1 error(s))") {
			t.Errorf("expected the message to report exactly 1 error, got: %s", msg)
		}
		if !strings.Contains(msg, checkErr.Error()) {
			t.Errorf("expected the full untruncated error text to be present, got: %s", msg)
		}
		if len(msg) > maxDependencyCheckMessageBytes {
			t.Errorf("expected message within %d bytes, got %d", maxDependencyCheckMessageBytes, len(msg))
		}
	})

	t.Run("many joined errors are truncated with a bounded size and an omitted-bytes note", func(t *testing.T) {
		const numErrs = 500
		var checkErr error
		for i := range numErrs {
			checkErr = errors.Join(checkErr, fmt.Errorf("failed to get serviceSet ns/cluster-%04d-sset (owned by MultiClusterService dep-%04d): ServiceSet.k0rdent.mirantis.com \"cluster-%04d-sset\" not found", i, i, i))
		}

		msg := dependencyCheckMessage(checkErr)

		if len(msg) > maxDependencyCheckMessageBytes+200 {
			// +200 slack for the "... (N bytes omitted, ...)" suffix itself.
			t.Errorf("expected a bounded message, got %d bytes", len(msg))
		}
		if !strings.Contains(msg, fmt.Sprintf("(%d error(s))", numErrs)) {
			t.Errorf("expected the message to report the full count of %d errors even though truncated, got: %s", numErrs, msg)
		}
		if !strings.Contains(msg, "bytes omitted") {
			t.Errorf("expected a note about omitted content, got: %s", msg)
		}
		if strings.Contains(msg, fmt.Sprintf("cluster-%04d-sset", numErrs-1)) {
			t.Errorf("expected the last joined error's detail to have been cut by truncation, got: %s", msg)
		}
	})

	t.Run("countJoinedErrors counts leaves of a nested errors.Join tree", func(t *testing.T) {
		leaf1 := errors.New("a")
		leaf2 := errors.New("b")
		leaf3 := errors.New("c")
		nested := errors.Join(errors.Join(leaf1, leaf2), leaf3)

		if got := countJoinedErrors(nested); got != 3 {
			t.Errorf("expected 3 leaf errors, got %d", got)
		}
		if got := countJoinedErrors(nil); got != 0 {
			t.Errorf("expected 0 for nil, got %d", got)
		}
		if got := countJoinedErrors(leaf1); got != 1 {
			t.Errorf("expected 1 for a non-joined error, got %d", got)
		}
	})
}

// Test_okToReconcileServiceSet verifies that okToReconcileServiceSet distinguishes expected
// "dependency not ready" states (missing dependency ServiceSet, dependency not fully deployed)
// - returned via the blocked value and meant to be surfaced only in status - from unexpected
// operational errors (failing to Get the dependency MultiClusterService/ServiceSet, an
// unparsable ClusterSelector) - returned via err and meant to propagate as a real reconcile
// error so controller-runtime retries it with backoff instead of it being silently folded into
// the "waiting on dependency" status.
func Test_okToReconcileServiceSet(t *testing.T) {
	const (
		mcsName     = "mcs2"
		depMCSName  = "mcs1"
		cdName      = "test-cd"
		cdNamespace = "test-ns"
		sysNS       = "kcm-system"
	)

	const (
		deployedVersion = "1.0.0"
		desiredVersion  = "1.1.0"
	)

	depService := kcmv1.Service{Template: "tmpl", Name: "svc", Namespace: "ns"}
	matchingSelector := metav1.LabelSelector{MatchLabels: map[string]string{"test": "true"}}

	// The desired version is resolved from the ServiceTemplate the service names, in the
	// namespace of the dependency's ServiceSet.
	depTemplate := func(namespace, version string) *kcmv1.ServiceTemplate {
		return &kcmv1.ServiceTemplate{
			Namespace: namespace, Name: depService.Template,
			Spec: kcmv1.ServiceTemplateSpec{Version: version},
		}
	}

	// The dependency's ServiceSet reporting its single service at the given versions.
	depServiceSet := func(specVersion, statusVersion, state string) *kcmv1.ServiceSet {
		return &kcmv1.ServiceSet{
			Spec: kcmv1.ServiceSetSpec{
				Services: []kcmv1.ServiceWithValues{{
					Name: depService.Name, Namespace: depService.Namespace,
					Template: depService.Template, Version: specVersion,
				}},
			},
			Status: kcmv1.ServiceSetStatus{
				Services: []kcmv1.ServiceState{{
					Name: depService.Name, Namespace: depService.Namespace,
					Template: depService.Template, Version: statusVersion, State: state,
				}},
			},
		}
	}

	newDepMCS := func(selfManagement bool, clusterSelector metav1.LabelSelector) *kcmv1.MultiClusterService {
		return &kcmv1.MultiClusterService{
			Name: depMCSName,
			Spec: kcmv1.MultiClusterServiceSpec{
				ClusterSelector: clusterSelector,
				ServiceSpec: kcmv1.ServiceSpec{
					Provider: kcmv1.StateManagementProviderConfig{SelfManagement: selfManagement},
					Services: []kcmv1.Service{depService},
				},
			},
		}
	}

	cd := &kcmv1.ClusterDeployment{
		Name:      cdName,
		Namespace: cdNamespace,
		Labels:    map[string]string{"test": "true"},
	}

	tests := []struct {
		name              string
		mcsSelfManagement bool
		cd                *kcmv1.ClusterDeployment // nil to exercise the self-management (mgmt) path
		depMCS            *kcmv1.MultiClusterService
		serviceSet        *kcmv1.ServiceSet
		templateVersion   string // version of the dependency's ServiceTemplate; empty means it is absent
		clientInterceptor *interceptor.Funcs
		wantBlocked       bool
		wantErr           bool
		wantBlockedMsg    string
	}{
		{
			name:   "transient error getting dependency MultiClusterService is a real error, not blocked",
			cd:     cd,
			depMCS: newDepMCS(false, matchingSelector),
			clientInterceptor: &interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*kcmv1.MultiClusterService); ok && key.Name == depMCSName {
						return errors.New("transient API server error")
					}
					return c.Get(ctx, key, obj, opts...)
				},
			},
			wantErr: true,
		},
		{
			name: "malformed ClusterSelector on the dependency is a real error, not blocked",
			cd:   cd,
			depMCS: newDepMCS(false, metav1.LabelSelector{
				MatchExpressions: []metav1.LabelSelectorRequirement{
					{Key: "owner", Operator: "NotAnOperator", Values: []string{"dev-team"}},
				},
			}),
			wantErr: true,
		},
		{
			name:        "dependency ServiceSet not yet created is an expected blocked state",
			cd:          cd,
			depMCS:      newDepMCS(false, matchingSelector),
			wantBlocked: true,
		},
		{
			name:            "transient error getting dependency ServiceSet is a real error, not blocked",
			cd:              cd,
			depMCS:          newDepMCS(false, matchingSelector),
			templateVersion: desiredVersion,
			clientInterceptor: &interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*kcmv1.ServiceSet); ok {
						return errors.New("transient API server error")
					}
					return c.Get(ctx, key, obj, opts...)
				},
			},
			wantErr: true,
		},
		{
			name:   "dependency ServiceSet exists but not all services deployed is an expected blocked state",
			cd:     cd,
			depMCS: newDepMCS(false, matchingSelector),
			serviceSet: &kcmv1.ServiceSet{
				Status: kcmv1.ServiceSetStatus{},
			},
			wantBlocked: true,
		},
		{
			name:            "dependency fully deployed on the desired version: neither blocked nor error",
			cd:              cd,
			depMCS:          newDepMCS(false, matchingSelector),
			templateVersion: desiredVersion,
			serviceSet:      depServiceSet(desiredVersion, desiredVersion, kcmv1.ServiceStateDeployed),
		},
		{
			// The defect: Deployed on the old version used to satisfy the gate at once.
			name:            "dependency Deployed on the version before the upgrade is an expected blocked state",
			cd:              cd,
			depMCS:          newDepMCS(false, matchingSelector),
			templateVersion: desiredVersion,
			serviceSet:      depServiceSet(deployedVersion, deployedVersion, kcmv1.ServiceStateDeployed),
			wantBlocked:     true,
			wantBlockedMsg:  "svc 1.0.0 -> 1.1.0",
		},
		{
			// The dependency's spec advanced but the upgrade has not landed yet.
			name:            "dependency with an upgrade in flight is an expected blocked state",
			cd:              cd,
			depMCS:          newDepMCS(false, matchingSelector),
			templateVersion: desiredVersion,
			serviceSet:      depServiceSet(desiredVersion, deployedVersion, kcmv1.ServiceStateDeployed),
			wantBlocked:     true,
			wantBlockedMsg:  "svc 1.0.0 -> 1.1.0",
		},
		{
			// Same versions everywhere, but not Deployed - the state check still holds.
			name:            "dependency at the desired version but not Deployed is an expected blocked state",
			cd:              cd,
			depMCS:          newDepMCS(false, matchingSelector),
			templateVersion: desiredVersion,
			serviceSet:      depServiceSet(desiredVersion, desiredVersion, kcmv1.ServiceStateNotDeployed),
			wantBlocked:     true,
		},
		{
			// The named ServiceTemplate is missing, so the desired version cannot resolve:
			// expected, not a reconcile error.
			name:           "dependency whose ServiceTemplate is absent is an expected blocked state",
			cd:             cd,
			depMCS:         newDepMCS(false, matchingSelector),
			serviceSet:     depServiceSet(deployedVersion, deployedVersion, kcmv1.ServiceStateDeployed),
			wantBlocked:    true,
			wantBlockedMsg: "desired versions not resolved yet",
		},
		{
			name:              "mgmt path: dependency ServiceSet not yet created is an expected blocked state",
			mcsSelfManagement: true,
			cd:                nil,
			depMCS:            newDepMCS(true, metav1.LabelSelector{}),
			wantBlocked:       true,
		},
		{
			// The self-management ServiceSet lives in the system namespace, so that is where
			// the desired version resolves.
			name:              "mgmt path: dependency fully deployed on the desired version: neither blocked nor error",
			mcsSelfManagement: true,
			cd:                nil,
			depMCS:            newDepMCS(true, metav1.LabelSelector{}),
			templateVersion:   desiredVersion,
			serviceSet:        depServiceSet(desiredVersion, desiredVersion, kcmv1.ServiceStateDeployed),
		},
		{
			// mgmt path, but depMCS does not self-manage, so it never targets the mgmt
			// pseudo-cluster - there is no dependency here and reconcile may proceed.
			name:              "mgmt path: dependency that does not target the mgmt cluster is not a dependency",
			mcsSelfManagement: true,
			cd:                nil,
			depMCS:            newDepMCS(false, matchingSelector),
		},
		{
			// An empty ClusterSelector matches no ClusterDeployment (mirroring reconcileUpdate),
			// so depMCS does not target this cluster and there is no dependency.
			name:   "dependency with empty ClusterSelector is not a dependency",
			cd:     cd,
			depMCS: newDepMCS(false, metav1.LabelSelector{}),
		},
		{
			// depMCS's ClusterSelector does not match the cluster's labels, so it does not
			// target this cluster and there is no dependency.
			name:   "dependency whose ClusterSelector does not match the cluster is not a dependency",
			cd:     cd,
			depMCS: newDepMCS(false, metav1.LabelSelector{MatchLabels: map[string]string{"test": "false"}}),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objs := []client.Object{tt.depMCS}
			if tt.cd != nil {
				objs = append(objs, tt.cd)
			}
			ssKey := serviceset.ObjectKey(sysNS, tt.cd, tt.depMCS)
			if tt.templateVersion != "" {
				objs = append(objs, depTemplate(ssKey.Namespace, tt.templateVersion))
			}
			if tt.serviceSet != nil {
				tt.serviceSet.Name = ssKey.Name
				tt.serviceSet.Namespace = ssKey.Namespace
				objs = append(objs, tt.serviceSet)
			}

			builder := fake.NewClientBuilder().WithScheme(testscheme.Scheme).WithObjects(objs...)
			if tt.clientInterceptor != nil {
				builder = builder.WithInterceptorFuncs(*tt.clientInterceptor)
			}

			mcs := &kcmv1.MultiClusterService{
				Name: mcsName,
				Spec: kcmv1.MultiClusterServiceSpec{
					DependsOn: []string{depMCSName},
					ServiceSpec: kcmv1.ServiceSpec{
						Provider: kcmv1.StateManagementProviderConfig{SelfManagement: tt.mcsSelfManagement},
					},
				},
			}

			r := &MultiClusterServiceReconciler{
				Client:          builder.Build(),
				SystemNamespace: sysNS,
			}

			var blocked []blockedCluster
			deps := r.resolveDependencies(t.Context(), mcs)
			ok, err := r.okToReconcileServiceSet(t.Context(), tt.cd, deps, &blocked)

			// A real, unexpected error is returned via err; an expected blocked state is
			// surfaced only by appending to the blocked slice (err stays nil for it).
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected err, got nil")
				}
			} else if err != nil {
				t.Fatalf("expected no err, got: %v", err)
			}

			gotBlocked := len(blocked) > 0
			if gotBlocked != tt.wantBlocked {
				t.Fatalf("expected blocked=%v, got %v (%v)", tt.wantBlocked, gotBlocked, blocked)
			}

			// The message is what an operator acts on, so it names the versions.
			if tt.wantBlockedMsg != "" && !strings.Contains(blocked[0].msg, tt.wantBlockedMsg) {
				t.Fatalf("expected the blocked message to contain %q, got %q", tt.wantBlockedMsg, blocked[0].msg)
			}

			// ok gates create/update: true only when neither errored nor blocked.
			if wantOk := !tt.wantErr && !tt.wantBlocked; ok != wantOk {
				t.Fatalf("expected ok=%v, got %v", wantOk, ok)
			}
		})
	}
}

// Test_okToReconcileServiceSet_boundedBlockedMessage verifies that a blocked cluster's status
// message stays a bounded size regardless of how many DependsOn entries are blocking: it must
// name only the first maxBlockingDependenciesInMessage dependencies and summarize the rest by
// count, never growing linearly with DependsOn (which is not meaningfully bounded, and this
// message is stored on mcs.Status once per matching cluster).
func Test_okToReconcileServiceSet_boundedBlockedMessage(t *testing.T) {
	const (
		mcsName     = "mcs-many-deps"
		cdName      = "test-cd"
		cdNamespace = "test-ns"
		sysNS       = "kcm-system"
	)

	matchingSelector := metav1.LabelSelector{MatchLabels: map[string]string{"test": "true"}}
	cd := &kcmv1.ClusterDeployment{
		Name: cdName, Namespace: cdNamespace, Labels: map[string]string{"test": "true"},
	}

	// 5 dependencies, all matching the CD and all missing their ServiceSet for it (so all 5
	// block), well beyond maxBlockingDependenciesInMessage.
	depNames := []string{"dep1", "dep2", "dep3", "dep4", "dep5"}
	objs := []client.Object{cd}
	for _, name := range depNames {
		objs = append(objs, &kcmv1.MultiClusterService{
			Name: name,
			Spec: kcmv1.MultiClusterServiceSpec{
				ClusterSelector: matchingSelector,
				ServiceSpec:     kcmv1.ServiceSpec{Services: []kcmv1.Service{{Template: "tmpl", Name: "svc", Namespace: "ns"}}},
			},
		})
	}

	mcs := &kcmv1.MultiClusterService{
		Name: mcsName,
		Spec: kcmv1.MultiClusterServiceSpec{DependsOn: depNames},
	}
	r := &MultiClusterServiceReconciler{
		Client:          fake.NewClientBuilder().WithScheme(testscheme.Scheme).WithObjects(objs...).Build(),
		SystemNamespace: sysNS,
	}

	var blocked []blockedCluster
	deps := r.resolveDependencies(t.Context(), mcs)
	ok, err := r.okToReconcileServiceSet(t.Context(), cd, deps, &blocked)
	if err != nil {
		t.Fatalf("expected no err (all 5 dependencies are merely not-ready, not a real failure), got: %v", err)
	}
	if ok {
		t.Fatal("expected ok=false: the cluster is blocked")
	}
	if len(blocked) != 1 {
		t.Fatalf("expected exactly one blocked cluster, got %d", len(blocked))
	}

	msg := blocked[0].msg
	for _, name := range depNames[:maxBlockingDependenciesInMessage] {
		if !strings.Contains(msg, name) {
			t.Errorf("expected message to name blocking dependency %q, got: %s", name, msg)
		}
	}
	for _, name := range depNames[maxBlockingDependenciesInMessage:] {
		if strings.Contains(msg, name) {
			t.Errorf("expected message to omit dependency %q beyond the cap, got: %s", name, msg)
		}
	}
	omitted := len(depNames) - maxBlockingDependenciesInMessage
	if !strings.Contains(msg, fmt.Sprintf("%d more", omitted)) {
		t.Errorf("expected message to summarize the %d omitted dependencies by count, got: %s", omitted, msg)
	}
}

// Test_okToReconcileServiceSet_errorAndBlocked verifies the mixed case a single-dependency
// table cannot express: when one dependency fails with a real, unexpected error while another
// is merely not-ready-yet, okToReconcileServiceSet must both return a non-nil err (so the
// failure is propagated and retried with backoff) and append the not-ready cluster to blocked
// (so it is still surfaced on mcs.Status). ok must be false.
func Test_okToReconcileServiceSet_errorAndBlocked(t *testing.T) {
	const (
		mcsName     = "mcs3"
		errDepName  = "dep-err" // dependency whose ServiceSet Get fails with a real error
		blkDepName  = "dep-blk" // dependency that is blocked (its ServiceSet does not exist yet)
		cdName      = "test-cd"
		cdNamespace = "test-ns"
		sysNS       = "kcm-system"
	)

	matchingSelector := metav1.LabelSelector{MatchLabels: map[string]string{"test": "true"}}
	depService := kcmv1.Service{Template: "tmpl", Name: "svc", Namespace: "ns"}
	cd := &kcmv1.ClusterDeployment{
		Name: cdName, Namespace: cdNamespace, Labels: map[string]string{"test": "true"},
	}

	newDep := func(name string) *kcmv1.MultiClusterService {
		return &kcmv1.MultiClusterService{
			Name: name,
			Spec: kcmv1.MultiClusterServiceSpec{
				ClusterSelector: matchingSelector,
				ServiceSpec:     kcmv1.ServiceSpec{Services: []kcmv1.Service{depService}},
			},
		}
	}
	errDep := newDep(errDepName)
	blkDep := newDep(blkDepName)
	// The gate resolves desired versions, in the cluster's namespace, before it looks at any
	// ServiceSet.
	depTemplate := &kcmv1.ServiceTemplate{
		Namespace: cdNamespace, Name: depService.Template,
		Spec: kcmv1.ServiceTemplateSpec{Version: "1.0.0"},
	}

	// Fail the Get only for errDep's ServiceSet; blkDep's ServiceSet is simply absent (NotFound).
	errDepSSetKey := serviceset.ObjectKey(sysNS, cd, errDep)
	builder := fake.NewClientBuilder().WithScheme(testscheme.Scheme).
		WithObjects(cd, errDep, blkDep, depTemplate).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*kcmv1.ServiceSet); ok && key == errDepSSetKey {
					return errors.New("transient API server error")
				}
				return c.Get(ctx, key, obj, opts...)
			},
		})

	mcs := &kcmv1.MultiClusterService{
		Name: mcsName,
		Spec: kcmv1.MultiClusterServiceSpec{DependsOn: []string{errDepName, blkDepName}},
	}
	r := &MultiClusterServiceReconciler{Client: builder.Build(), SystemNamespace: sysNS}

	var blocked []blockedCluster
	deps := r.resolveDependencies(t.Context(), mcs)
	ok, err := r.okToReconcileServiceSet(t.Context(), cd, deps, &blocked)

	if err == nil {
		t.Fatal("expected a real error from the failing dependency, got nil")
	}
	if len(blocked) != 1 {
		t.Fatalf("expected exactly one blocked cluster, got %d (%v)", len(blocked), blocked)
	}
	if ok {
		t.Fatal("expected ok=false when both errored and blocked")
	}
}

// Test_okToReconcileServiceSet_nilBlocked verifies the defensive nil-pointer guard: a blocked
// state with a nil blocked slice pointer must not panic. ok is still false so the caller skips
// create/update, and err stays nil since the blocked state is never folded into err.
func Test_okToReconcileServiceSet_nilBlocked(t *testing.T) {
	const (
		mcsName     = "mcs4"
		depMCSName  = "dep"
		cdName      = "test-cd"
		cdNamespace = "test-ns"
		sysNS       = "kcm-system"
	)

	depMCS := &kcmv1.MultiClusterService{
		Name: depMCSName,
		Spec: kcmv1.MultiClusterServiceSpec{
			ClusterSelector: metav1.LabelSelector{MatchLabels: map[string]string{"test": "true"}},
			ServiceSpec:     kcmv1.ServiceSpec{Services: []kcmv1.Service{{Template: "tmpl", Name: "svc", Namespace: "ns"}}},
		},
	}
	cd := &kcmv1.ClusterDeployment{
		Name: cdName, Namespace: cdNamespace, Labels: map[string]string{"test": "true"},
	}
	mcs := &kcmv1.MultiClusterService{
		Name: mcsName,
		Spec: kcmv1.MultiClusterServiceSpec{DependsOn: []string{depMCSName}},
	}

	r := &MultiClusterServiceReconciler{
		Client:          fake.NewClientBuilder().WithScheme(testscheme.Scheme).WithObjects(cd, depMCS).Build(),
		SystemNamespace: sysNS,
	}

	// depMCS's ServiceSet does not exist -> blocked state, but blocked pointer is nil.
	deps := r.resolveDependencies(t.Context(), mcs)
	ok, err := r.okToReconcileServiceSet(t.Context(), cd, deps, nil)
	if err != nil {
		t.Fatalf("expected no err, got: %v", err)
	}
	if ok {
		t.Fatal("expected ok=false for a blocked state")
	}
}

// Test_okToReconcileServiceSet_resolvesInServiceSetNamespace is the KSM-236 regression: a
// TemplateChain copies a ServiceTemplate into the cluster's namespace with only a chartRef, so
// there it resolves to its template name - the version the dependency's ServiceSet is stamped
// with - while the system-namespace original resolves to its chart version. The gate must
// resolve where the ServiceSet lives, or a fully deployed dependency never unblocks.
func Test_okToReconcileServiceSet_resolvesInServiceSetNamespace(t *testing.T) {
	const (
		mcsName      = "metallb-bgppeers"
		depMCSName   = "metallb-static"
		cdName       = "test-cd"
		cdNamespace  = "test-ns"
		sysNS        = "kcm-system"
		templateName = "kacs-metallb-0.16.1"
	)

	depService := kcmv1.Service{Template: templateName, Name: "metallb", Namespace: "metallb-system"}
	depMCS := &kcmv1.MultiClusterService{
		Name: depMCSName,
		Spec: kcmv1.MultiClusterServiceSpec{
			ClusterSelector: metav1.LabelSelector{MatchLabels: map[string]string{"test": "true"}},
			ServiceSpec:     kcmv1.ServiceSpec{Services: []kcmv1.Service{depService}},
		},
	}
	cd := &kcmv1.ClusterDeployment{
		Name: cdName, Namespace: cdNamespace, Labels: map[string]string{"test": "true"},
	}

	// The original: a chartSpec carrying the chart version.
	sysTemplate := &kcmv1.ServiceTemplate{
		Namespace: sysNS, Name: templateName,
		Spec: kcmv1.ServiceTemplateSpec{Helm: &kcmv1.HelmSpec{
			ChartSpec: &sourcev1.HelmChartSpec{Chart: "metallb", Version: "0.16.1"},
		}},
	}
	// The TemplateChain copy: only a chartRef, so no version of its own.
	nsTemplate := &kcmv1.ServiceTemplate{
		Namespace: cdNamespace, Name: templateName,
		Spec: kcmv1.ServiceTemplateSpec{Helm: &kcmv1.HelmSpec{
			ChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{Kind: sourcev1.HelmChartKind, Name: templateName, Namespace: sysNS},
		}},
	}

	// Stamped as ResolveServicesToApply stamps it, from the copy in the cluster's namespace.
	ssKey := serviceset.ObjectKey(sysNS, cd, depMCS)
	depServiceSet := &kcmv1.ServiceSet{
		Name: ssKey.Name, Namespace: ssKey.Namespace,
		Spec: kcmv1.ServiceSetSpec{Services: []kcmv1.ServiceWithValues{{
			Name: depService.Name, Namespace: depService.Namespace,
			Template: templateName, Version: templateName,
		}}},
		Status: kcmv1.ServiceSetStatus{Services: []kcmv1.ServiceState{{
			Name: depService.Name, Namespace: depService.Namespace,
			Template: templateName, Version: templateName, State: kcmv1.ServiceStateDeployed,
		}}},
	}

	mcs := &kcmv1.MultiClusterService{
		Name: mcsName,
		Spec: kcmv1.MultiClusterServiceSpec{DependsOn: []string{depMCSName}},
	}
	r := &MultiClusterServiceReconciler{
		Client: fake.NewClientBuilder().WithScheme(testscheme.Scheme).
			WithObjects(cd, depMCS, sysTemplate, nsTemplate, depServiceSet).Build(),
		SystemNamespace: sysNS,
	}

	var blocked []blockedCluster
	deps := r.resolveDependencies(t.Context(), mcs)
	ok, err := r.okToReconcileServiceSet(t.Context(), cd, deps, &blocked)
	if err != nil {
		t.Fatalf("expected no err, got: %v", err)
	}
	if len(blocked) > 0 {
		t.Fatalf("expected not blocked, got %v", blocked)
	}
	if !ok {
		t.Fatal("expected ok=true for a dependency deployed at the version its ServiceSet was stamped with")
	}
}

// Test_okToReconcileServiceSet_resolvesOncePerNamespace verifies that desired versions, which
// depend on the target's namespace, are still resolved once per namespace per reconcile rather
// than once per matching cluster.
func Test_okToReconcileServiceSet_resolvesOncePerNamespace(t *testing.T) {
	const (
		mcsName    = "mcs-many-targets"
		depMCSName = "dep-mcs"
		nsA        = "ns-a"
		nsB        = "ns-b"
		sysNS      = "kcm-system"
	)

	matchingLabels := map[string]string{"test": "true"}
	cds := []*kcmv1.ClusterDeployment{
		{Name: "cd1", Namespace: nsA, Labels: matchingLabels},
		{Name: "cd2", Namespace: nsA, Labels: matchingLabels},
		{Name: "cd3", Namespace: nsB, Labels: matchingLabels},
	}
	depMCS := &kcmv1.MultiClusterService{
		Name: depMCSName,
		Spec: kcmv1.MultiClusterServiceSpec{
			ClusterSelector: metav1.LabelSelector{MatchLabels: matchingLabels},
			ServiceSpec:     kcmv1.ServiceSpec{Services: []kcmv1.Service{{Template: "tmpl", Name: "svc", Namespace: "ns"}}},
		},
	}
	objs := []client.Object{depMCS}
	for _, ns := range []string{nsA, nsB} {
		objs = append(objs, &kcmv1.ServiceTemplate{
			Namespace: ns, Name: "tmpl",
			Spec: kcmv1.ServiceTemplateSpec{Version: "1.0.0"},
		})
	}
	for _, cd := range cds {
		objs = append(objs, cd)
	}

	templateGets := make(map[string]int)
	r := &MultiClusterServiceReconciler{
		Client: fake.NewClientBuilder().WithScheme(testscheme.Scheme).WithObjects(objs...).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
					if _, ok := obj.(*kcmv1.ServiceTemplate); ok {
						templateGets[key.Namespace]++
					}
					return c.Get(ctx, key, obj, opts...)
				},
			}).Build(),
		SystemNamespace: sysNS,
	}

	mcs := &kcmv1.MultiClusterService{
		Name: mcsName,
		Spec: kcmv1.MultiClusterServiceSpec{DependsOn: []string{depMCSName}},
	}
	deps := r.resolveDependencies(t.Context(), mcs)
	for _, cd := range cds {
		// No dependency ServiceSet exists, so each target is blocked; only the Gets matter here.
		if _, err := r.okToReconcileServiceSet(t.Context(), cd, deps, nil); err != nil {
			t.Fatalf("expected no err for %s, got: %v", client.ObjectKeyFromObject(cd), err)
		}
	}

	want := map[string]int{nsA: 1, nsB: 1}
	if len(templateGets) != len(want) || templateGets[nsA] != want[nsA] || templateGets[nsB] != want[nsB] {
		t.Fatalf("expected ServiceTemplate Gets per namespace %v, got %v", want, templateGets)
	}
}

// Test_createOrUpdateServiceSet_providerSwitch exercises createOrUpdateServiceSet's delete-then-
// recreate path end to end, for both a self-managing MultiClusterService and one targeting a
// matching ClusterDeployment: the first call must delete the old ServiceSet (its provider no
// longer matches desired), and the next call, run as the following reconcile would, must recreate
// it under the new provider with the desired services. An unrelated ServiceSet must survive both
// calls untouched.
func Test_createOrUpdateServiceSet_providerSwitch(t *testing.T) {
	const (
		sysNS        = "kcm-system"
		cdName       = "switch-cd"
		cdNamespace  = "test-ns"
		oldProvider  = "old-provider"
		newProvider  = "new-provider"
		svcName      = "svc"
		svcNamespace = "default"
		tmplName     = "tmpl"
	)

	selector := &metav1.LabelSelector{MatchLabels: map[string]string{"test-selector": "true"}}
	readyProvider := &kcmv1.StateManagementProvider{
		Name:   newProvider,
		Spec:   kcmv1.StateManagementProviderSpec{Selector: selector},
		Status: kcmv1.StateManagementProviderStatus{Ready: true},
	}
	desiredServices := []kcmv1.Service{
		{Name: svcName, Namespace: svcNamespace, Template: tmplName},
	}

	newClient := func(objs ...client.Object) client.Client {
		return fake.NewClientBuilder().
			WithScheme(testscheme.Scheme).
			WithObjects(objs...).
			WithStatusSubresource(&kcmv1.ServiceSet{}).
			WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
			WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetMultiClusterServiceIndexKey, kcmv1.ExtractServiceSetMultiClusterService).
			Build()
	}

	runSwitchAndRecreate := func(t *testing.T, r *MultiClusterServiceReconciler, mcs *kcmv1.MultiClusterService, cd *kcmv1.ClusterDeployment, ssetKey client.ObjectKey) *kcmv1.ServiceSet {
		t.Helper()

		if err := r.createOrUpdateServiceSet(t.Context(), mcs, cd); err != nil {
			t.Fatalf("expected no error on the switch's delete step, got: %v", err)
		}
		if err := r.Client.Get(t.Context(), ssetKey, new(kcmv1.ServiceSet)); !apierrors.IsNotFound(err) {
			t.Fatalf("expected the old ServiceSet to be deleted, got err: %v", err)
		}

		// The following reconcile (triggered by the ServiceSet deletion) recreates it.
		if err := r.createOrUpdateServiceSet(t.Context(), mcs, cd); err != nil {
			t.Fatalf("expected no error recreating the ServiceSet, got: %v", err)
		}
		recreated := new(kcmv1.ServiceSet)
		if err := r.Client.Get(t.Context(), ssetKey, recreated); err != nil {
			t.Fatalf("expected the ServiceSet to be recreated, got err: %v", err)
		}
		return recreated
	}

	t.Run("self-management", func(t *testing.T) {
		mcs := &kcmv1.MultiClusterService{
			Name: "mcs-self-switch",
			Spec: kcmv1.MultiClusterServiceSpec{
				ServiceSpec: kcmv1.ServiceSpec{
					Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
					Services: desiredServices,
				},
			},
		}
		ssetKey := serviceset.ObjectKey(sysNS, nil, mcs)
		existing := &kcmv1.ServiceSet{
			Name: ssetKey.Name, Namespace: ssetKey.Namespace,
			Spec: kcmv1.ServiceSetSpec{
				MultiClusterService: mcs.Name,
				Provider:            kcmv1.ServiceSetProviderConfig{Name: oldProvider, SelfManagement: true},
				Services: []kcmv1.ServiceWithValues{
					{Name: svcName, Namespace: svcNamespace, Template: tmplName, Version: tmplName},
				},
			},
		}
		tmpl := &kcmv1.ServiceTemplate{Name: tmplName, Namespace: sysNS, Spec: kcmv1.ServiceTemplateSpec{Version: "1.0.0"}, Status: kcmv1.ServiceTemplateStatus{TemplateStatusCommon: kcmv1.TemplateStatusCommon{TemplateValidationStatus: kcmv1.TemplateValidationStatus{Valid: true}}}}

		// An unrelated ServiceSet (a different MultiClusterService, unaffected by this switch)
		// must still be there afterwards.
		otherMCS := &kcmv1.MultiClusterService{Name: "other-mcs"}
		otherSSetKey := serviceset.ObjectKey(sysNS, nil, otherMCS)
		other := &kcmv1.ServiceSet{
			Name: otherSSetKey.Name, Namespace: otherSSetKey.Namespace,
			Spec: kcmv1.ServiceSetSpec{
				MultiClusterService: otherMCS.Name,
				Provider:            kcmv1.ServiceSetProviderConfig{Name: oldProvider, SelfManagement: true},
			},
		}

		cl := newClient(mcs, readyProvider.DeepCopy(), existing, tmpl, other)
		r := &MultiClusterServiceReconciler{Client: cl, SystemNamespace: sysNS}

		recreated := runSwitchAndRecreate(t, r, mcs, nil, ssetKey)
		if recreated.Spec.Provider.Name != newProvider {
			t.Fatalf("expected provider %s, got %s", newProvider, recreated.Spec.Provider.Name)
		}
		if !recreated.Spec.Provider.SelfManagement {
			t.Fatal("expected SelfManagement to be preserved across the switch")
		}
		if len(recreated.Spec.Services) != 1 || recreated.Spec.Services[0].Name != svcName {
			t.Fatalf("expected the recreated ServiceSet to carry the desired service, got %+v", recreated.Spec.Services)
		}

		if err := cl.Get(t.Context(), otherSSetKey, new(kcmv1.ServiceSet)); err != nil {
			t.Fatalf("expected the unrelated ServiceSet to be untouched, got err: %v", err)
		}
	})

	t.Run("per-cluster", func(t *testing.T) {
		matchingLabels := map[string]string{"test": "true"}
		cd := &kcmv1.ClusterDeployment{Name: cdName, Namespace: cdNamespace, Labels: matchingLabels}
		mcs := &kcmv1.MultiClusterService{
			Name: "mcs-per-cluster-switch",
			Spec: kcmv1.MultiClusterServiceSpec{
				ClusterSelector: metav1.LabelSelector{MatchLabels: matchingLabels},
				ServiceSpec: kcmv1.ServiceSpec{
					Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
					Services: desiredServices,
				},
			},
		}
		ssetKey := serviceset.ObjectKey(sysNS, cd, mcs)
		existing := &kcmv1.ServiceSet{
			Name: ssetKey.Name, Namespace: ssetKey.Namespace,
			Spec: kcmv1.ServiceSetSpec{
				Cluster:             cd.Name,
				MultiClusterService: mcs.Name,
				Provider:            kcmv1.ServiceSetProviderConfig{Name: oldProvider},
				Services: []kcmv1.ServiceWithValues{
					{Name: svcName, Namespace: svcNamespace, Template: tmplName, Version: tmplName},
				},
			},
		}
		tmpl := &kcmv1.ServiceTemplate{Name: tmplName, Namespace: cdNamespace, Spec: kcmv1.ServiceTemplateSpec{Version: "1.0.0"}, Status: kcmv1.ServiceTemplateStatus{TemplateStatusCommon: kcmv1.TemplateStatusCommon{TemplateValidationStatus: kcmv1.TemplateValidationStatus{Valid: true}}}}

		// A ServiceSet for a different ClusterDeployment under the same MultiClusterService
		// must survive the switch untouched.
		otherCD := &kcmv1.ClusterDeployment{Name: "other-cd", Namespace: cdNamespace, Labels: matchingLabels}
		otherSSetKey := serviceset.ObjectKey(sysNS, otherCD, mcs)
		other := &kcmv1.ServiceSet{
			Name: otherSSetKey.Name, Namespace: otherSSetKey.Namespace,
			Spec: kcmv1.ServiceSetSpec{
				Cluster:             otherCD.Name,
				MultiClusterService: mcs.Name,
				Provider:            kcmv1.ServiceSetProviderConfig{Name: oldProvider},
			},
		}

		cl := newClient(cd, mcs, readyProvider.DeepCopy(), existing, tmpl, other)
		r := &MultiClusterServiceReconciler{Client: cl, SystemNamespace: sysNS}

		recreated := runSwitchAndRecreate(t, r, mcs, cd, ssetKey)
		if recreated.Spec.Provider.Name != newProvider {
			t.Fatalf("expected provider %s, got %s", newProvider, recreated.Spec.Provider.Name)
		}
		if recreated.Spec.Cluster != cd.Name {
			t.Fatalf("expected Cluster %s, got %s", cd.Name, recreated.Spec.Cluster)
		}
		if len(recreated.Spec.Services) != 1 || recreated.Spec.Services[0].Name != svcName {
			t.Fatalf("expected the recreated ServiceSet to carry the desired service, got %+v", recreated.Spec.Services)
		}

		if err := cl.Get(t.Context(), otherSSetKey, new(kcmv1.ServiceSet)); err != nil {
			t.Fatalf("expected the unrelated ClusterDeployment's ServiceSet to be untouched, got err: %v", err)
		}
	})

	t.Run("finalizer delays deletion until it is removed", func(t *testing.T) {
		mcs := &kcmv1.MultiClusterService{
			Name: "mcs-self-switch-finalizer",
			Spec: kcmv1.MultiClusterServiceSpec{
				ServiceSpec: kcmv1.ServiceSpec{
					Provider: kcmv1.StateManagementProviderConfig{Name: newProvider},
					Services: desiredServices,
				},
			},
		}
		ssetKey := serviceset.ObjectKey(sysNS, nil, mcs)
		existing := &kcmv1.ServiceSet{
			Name: ssetKey.Name, Namespace: ssetKey.Namespace,
			Spec: kcmv1.ServiceSetSpec{
				MultiClusterService: mcs.Name,
				Provider:            kcmv1.ServiceSetProviderConfig{Name: oldProvider, SelfManagement: true},
				Services: []kcmv1.ServiceWithValues{
					{Name: svcName, Namespace: svcNamespace, Template: tmplName, Version: tmplName},
				},
			},
			// As the Sveltos adapter sets in a real cluster: deletion must stay pending
			// until this is removed.
			Finalizers: []string{kcmv1.ServiceSetFinalizer},
		}
		tmpl := &kcmv1.ServiceTemplate{Name: tmplName, Namespace: sysNS, Spec: kcmv1.ServiceTemplateSpec{Version: "1.0.0"}, Status: kcmv1.ServiceTemplateStatus{TemplateStatusCommon: kcmv1.TemplateStatusCommon{TemplateValidationStatus: kcmv1.TemplateValidationStatus{Valid: true}}}}

		cl := newClient(mcs, readyProvider.DeepCopy(), existing, tmpl)
		r := &MultiClusterServiceReconciler{Client: cl, SystemNamespace: sysNS}

		if err := r.createOrUpdateServiceSet(t.Context(), mcs, nil); err != nil {
			t.Fatalf("expected no error on the switch's delete step, got: %v", err)
		}
		terminating := new(kcmv1.ServiceSet)
		if err := cl.Get(t.Context(), ssetKey, terminating); err != nil {
			t.Fatalf("expected the ServiceSet to still exist while its finalizer is in place, got err: %v", err)
		}
		if terminating.DeletionTimestamp.IsZero() {
			t.Fatal("expected the ServiceSet to be marked for deletion")
		}

		// A reconcile while deletion is still pending on the finalizer must not error, nor
		// try to recreate the ServiceSet while the old one is still terminating.
		if err := r.createOrUpdateServiceSet(t.Context(), mcs, nil); err != nil {
			t.Fatalf("expected no error while deletion is still pending on the finalizer, got: %v", err)
		}
		// Re-fetch: that reconcile re-issues the Delete, which bumps resourceVersion even
		// though the object does not otherwise change, so the earlier copy is now stale.
		if err := cl.Get(t.Context(), ssetKey, terminating); err != nil {
			t.Fatalf("expected the terminating ServiceSet to still be there, got err: %v", err)
		}

		// The adapter finishes its cleanup and removes the finalizer, letting the deletion complete.
		terminating.Finalizers = nil
		if err := cl.Update(t.Context(), terminating); err != nil {
			t.Fatalf("failed to remove the finalizer: %v", err)
		}
		if err := cl.Get(t.Context(), ssetKey, new(kcmv1.ServiceSet)); !apierrors.IsNotFound(err) {
			t.Fatalf("expected the ServiceSet to be gone once its finalizer is removed, got err: %v", err)
		}

		// The following reconcile recreates it under the new provider.
		if err := r.createOrUpdateServiceSet(t.Context(), mcs, nil); err != nil {
			t.Fatalf("expected no error recreating the ServiceSet, got: %v", err)
		}
		recreated := new(kcmv1.ServiceSet)
		if err := cl.Get(t.Context(), ssetKey, recreated); err != nil {
			t.Fatalf("expected the ServiceSet to be recreated, got err: %v", err)
		}
		if recreated.Spec.Provider.Name != newProvider {
			t.Fatalf("expected provider %s, got %s", newProvider, recreated.Spec.Provider.Name)
		}
	})
}
