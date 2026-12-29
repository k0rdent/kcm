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

package sveltos

import (
	"fmt"
	"reflect"
	"slices"
	"time"

	helmcontrollerv2 "github.com/fluxcd/helm-controller/api/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	addoncontrollerv1beta1 "github.com/projectsveltos/addon-controller/api/v1beta1"
	"github.com/projectsveltos/addon-controller/lib/clusterops"
	libsveltosv1beta1 "github.com/projectsveltos/libsveltos/api/v1beta1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	clusterapiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	"sigs.k8s.io/controller-runtime/pkg/client"
	. "sigs.k8s.io/controller-runtime/pkg/envtest/komega"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
)

const (
	emptyString         = ""
	multiClusterService = "sample-multiclusterservice"

	adapterAPIVersion = "sample-version/v1"
	adapterKind       = "SampleAdapter"
	adapterName       = "sample-adapter"
	adapterNamespace  = "sample-namespace"

	provisionerAPIVersion = "sample-version/v1"
	provisionerKind       = "SampleProvisioner"
	provisionerName       = "sample-provisioner"
	provisionerNamespace  = "sample-namespace"

	provisionerCRDGroup    = "sample-crd-group"
	provisionerCRDResource = "sample-crd-resources"
)

var testLabel = map[string]string{"integration-test": "true"}

var _ = Describe("ServiceSet Controller integration tests", Ordered, func() {
	var (
		reconciler ServiceSetReconciler

		namespace               corev1.Namespace
		credential              kcmv1.Credential
		clusterDeployment       kcmv1.ClusterDeployment
		serviceSet              kcmv1.ServiceSet
		stateManagementProvider kcmv1.StateManagementProvider

		cluster clusterapiv1.Cluster

		profile        addoncontrollerv1beta1.Profile
		clusterProfile addoncontrollerv1beta1.ClusterProfile
	)

	// createClusterSummary creates a ClusterSummary labeled the way sveltos
	// labels the ClusterSummaries of the given profile kind and name.
	createClusterSummary := func(name, profileKind, profileName string, annotations map[string]string, finalizers ...string) *addoncontrollerv1beta1.ClusterSummary {
		GinkgoHelper()
		labelKey := clusterops.ProfileLabelName
		if profileKind == addoncontrollerv1beta1.ClusterProfileKind {
			labelKey = clusterops.ClusterProfileLabelName
		}
		summary := &addoncontrollerv1beta1.ClusterSummary{
			Name:        name,
			Namespace:   namespace.Name,
			Labels:      map[string]string{labelKey: profileName},
			Annotations: annotations,
			Finalizers:  finalizers,
			Spec: addoncontrollerv1beta1.ClusterSummarySpec{
				ClusterNamespace: namespace.Name,
				ClusterName:      clusterDeployment.Name,
				ClusterType:      libsveltosv1beta1.ClusterTypeCapi,
			},
		}
		Expect(cl.Create(ctx, summary)).To(Succeed())
		DeferCleanup(func() {
			s := &addoncontrollerv1beta1.ClusterSummary{}
			if err := cl.Get(ctx, client.ObjectKeyFromObject(summary), s); err != nil {
				return
			}
			if len(s.Finalizers) > 0 {
				s.Finalizers = nil
				Expect(cl.Update(ctx, s)).To(Succeed())
			}
			Expect(client.IgnoreNotFound(cl.Delete(ctx, s))).To(Succeed())
		})
		return summary
	}

	getClusterSummary := func(summary *addoncontrollerv1beta1.ClusterSummary) *addoncontrollerv1beta1.ClusterSummary {
		GinkgoHelper()
		s := &addoncontrollerv1beta1.ClusterSummary{}
		Expect(cl.Get(ctx, client.ObjectKeyFromObject(summary), s)).To(Succeed())
		return s
	}

	BeforeEach(func() {
		By("creating a namespace", func() {
			namespace = corev1.Namespace{GenerateName: "namespace-test-"}
			Expect(cl.Create(ctx, &namespace)).To(Succeed())
		})

		By("creating a StateManagementProvider", func() {
			stateManagementProvider = prepareStateManagementProvider()
			Expect(cl.Create(ctx, &stateManagementProvider)).To(Succeed())
		})

		By("creating a Credential", func() {
			credential = prepareCredential(namespace.Name)
			Expect(cl.Create(ctx, &credential)).To(Succeed())
		})

		By("creating a ClusterDeployment", func() {
			clusterDeployment = prepareClusterDeployment(namespace.Name, credential.Name)
			Expect(cl.Create(ctx, &clusterDeployment)).To(Succeed())
		})

		By("creating a CAPI Cluster", func() {
			cluster = prepareCAPICluster(clusterDeployment.Name, clusterDeployment.Namespace)
			Expect(cl.Create(ctx, &cluster)).To(Succeed())
		})

		By("creating a ServiceSet", func() {
			serviceSet = prepareServiceSet(namespace.Name, stateManagementProvider.Name, clusterDeployment.Name)
			Expect(cl.Create(ctx, &serviceSet)).To(Succeed())
		})

		By("creating reconciler", func() {
			reconciler = ServiceSetReconciler{
				Client:          cl,
				timeFunc:        func() time.Time { return time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC) },
				requeueInterval: 1 * time.Second,
			}
		})
	})

	AfterEach(func() {
		Expect(client.IgnoreNotFound(cl.Delete(ctx, &serviceSet))).To(Succeed())
		Expect(client.IgnoreNotFound(cl.Delete(ctx, &clusterDeployment))).To(Succeed())
		Expect(client.IgnoreNotFound(cl.Delete(ctx, &credential))).To(Succeed())
		Expect(client.IgnoreNotFound(cl.Delete(ctx, &stateManagementProvider))).To(Succeed())
		Expect(client.IgnoreNotFound(cl.Delete(ctx, &namespace))).To(Succeed())
	})

	type tc struct {
		name string
		src  *kcmv1.ServiceHelmOptions
		dst  *kcmv1.ServiceHelmOptions
		want *kcmv1.ServiceHelmOptions
	}
	testTimeout := &metav1.Duration{Duration: time.Minute * 5}
	DescribeTable(
		"merge behavior",
		func(t tc) {
			mergeHelmOptions(t.src, t.dst)
			Expect(reflect.DeepEqual(t.dst, t.want)).To(BeTrue(),
				"test case failed: %s\ndst=%#v\nwant=%#v", t.name, t.dst, t.want)
		},
		Entry(
			"src=nil → no change",
			tc{
				name: "src nil",
				src:  nil,
				dst:  &kcmv1.ServiceHelmOptions{},
				want: &kcmv1.ServiceHelmOptions{},
			},
		),

		Entry(
			"dst=nil → safely does nothing",
			tc{
				name: "dst nil",
				src:  &kcmv1.ServiceHelmOptions{Atomic: new(true)},
				dst:  nil,
				want: nil,
			},
		),

		Entry(
			"src empty → dst unchanged",
			tc{
				name: "src empty",
				src:  &kcmv1.ServiceHelmOptions{},
				dst:  &kcmv1.ServiceHelmOptions{Atomic: new(false)},
				want: &kcmv1.ServiceHelmOptions{Atomic: new(false)},
			},
		),

		Entry(
			"copy all boolean fields",
			tc{
				name: "copy all bools",
				src: &kcmv1.ServiceHelmOptions{
					EnableClientCache:        new(true),
					DependencyUpdate:         new(true),
					Wait:                     new(false),
					WaitForJobs:              new(true),
					CreateNamespace:          new(false), //nolint:staticcheck // SA1019: deprecated field still copied for compatibility
					SkipCRDs:                 new(true),
					Atomic:                   new(false),
					DisableHooks:             new(true),
					DisableOpenAPIValidation: new(true),
					SkipSchemaValidation:     new(true),
					Replace:                  new(false), //nolint:staticcheck // SA1019: deprecated field still copied for compatibility
				},
				dst: &kcmv1.ServiceHelmOptions{},
				want: &kcmv1.ServiceHelmOptions{
					EnableClientCache:        new(true),
					DependencyUpdate:         new(true),
					Wait:                     new(false),
					WaitForJobs:              new(true),
					CreateNamespace:          new(false), //nolint:staticcheck // SA1019: deprecated field still copied for compatibility
					SkipCRDs:                 new(true),
					Atomic:                   new(false),
					DisableHooks:             new(true),
					DisableOpenAPIValidation: new(true),
					SkipSchemaValidation:     new(true),
					Replace:                  new(false), //nolint:staticcheck // SA1019: deprecated field still copied for compatibility
				},
			},
		),

		Entry(
			"copy Timeout",
			tc{
				name: "copy timeout",
				src:  &kcmv1.ServiceHelmOptions{Timeout: testTimeout},
				dst:  &kcmv1.ServiceHelmOptions{},
				want: &kcmv1.ServiceHelmOptions{Timeout: testTimeout},
			},
		),

		Entry(
			"copy map",
			tc{
				name: "copy labels map",
				src:  &kcmv1.ServiceHelmOptions{Labels: &map[string]string{"env": "prod"}},
				dst:  &kcmv1.ServiceHelmOptions{},
				want: &kcmv1.ServiceHelmOptions{Labels: &map[string]string{"env": "prod"}},
			},
		),

		Entry(
			"merge maps",
			tc{
				name: "merge labels map",
				src:  &kcmv1.ServiceHelmOptions{Labels: &map[string]string{"env": "prod"}},
				dst:  &kcmv1.ServiceHelmOptions{Labels: &map[string]string{"test": "true"}},
				want: &kcmv1.ServiceHelmOptions{Labels: &map[string]string{"test": "true", "env": "prod"}},
			},
		),
		Entry(
			"copy Description",
			tc{
				name: "copy description",
				src:  &kcmv1.ServiceHelmOptions{Description: "hello"},
				dst:  &kcmv1.ServiceHelmOptions{},
				want: &kcmv1.ServiceHelmOptions{Description: "hello"},
			},
		),

		Entry(
			"src non-zero only → dst keeps existing values",
			tc{
				name: "src non-zero only",
				src: &kcmv1.ServiceHelmOptions{
					Atomic: new(true),
				},
				dst: &kcmv1.ServiceHelmOptions{
					Timeout: testTimeout,
				},
				want: &kcmv1.ServiceHelmOptions{
					Atomic:  new(true),
					Timeout: testTimeout,
				},
			},
		),

		Entry(
			"full mixed merge",
			tc{
				name: "mixed merge",
				src: &kcmv1.ServiceHelmOptions{
					EnableClientCache: new(true),
					Description:       "new",
				},
				dst: &kcmv1.ServiceHelmOptions{
					Atomic:      new(false),
					SkipCRDs:    new(true),
					Description: "old",
					Timeout:     testTimeout,
				},
				want: &kcmv1.ServiceHelmOptions{
					EnableClientCache: new(true),
					Description:       "new",
					Atomic:            new(false),
					SkipCRDs:          new(true),
					Timeout:           testTimeout,
				},
			},
		),
	)

	DescribeTable(
		"helm options conversion",
		func(options *kcmv1.ServiceHelmOptions, want *addoncontrollerv1beta1.HelmOptions) {
			Expect(convertHelmOptions(options)).To(Equal(want))
		},
		Entry(
			"options=nil → result=nil",
			nil,
			nil,
		),
		Entry(
			"empty options → empty result",
			&kcmv1.ServiceHelmOptions{},
			&addoncontrollerv1beta1.HelmOptions{},
		),
		Entry(
			"options are copied as is",
			&kcmv1.ServiceHelmOptions{Timeout: testTimeout, Wait: new(true)},
			&addoncontrollerv1beta1.HelmOptions{Timeout: testTimeout, Wait: true},
		),
		Entry(
			"atomic explicitly disabled → kept as is",
			&kcmv1.ServiceHelmOptions{Atomic: new(false)},
			&addoncontrollerv1beta1.HelmOptions{Atomic: false},
		),
		Entry(
			"atomic explicitly enabled → kept as is",
			&kcmv1.ServiceHelmOptions{Atomic: new(true)},
			&addoncontrollerv1beta1.HelmOptions{Atomic: true},
		),
	)

	Context("When StateManagementProvider is not ready", func() {
		It("should only update the status of the ServiceSet", func() {
			By("checking the StateManagementProvider is not ready", func() {
				Expect(Object(&stateManagementProvider)()).Should(SatisfyAll(
					HaveField("Status.Ready", BeFalse()),
				))
			})

			By("reconciling the ServiceSet", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
				Expect(Object(&serviceSet)()).Should(SatisfyAll(
					HaveField("Status.Provider.Ready", BeFalse()),
					HaveField("Status.Provider.Suspended", BeFalse()),
					HaveField("Status.Cluster.APIVersion", kcmv1.GroupVersion.WithKind(kcmv1.ClusterDeploymentKind).GroupVersion().String()),
					HaveField("Status.Cluster.Kind", kcmv1.ClusterDeploymentKind),
					HaveField("Status.Cluster.Name", clusterDeployment.Name),
					HaveField("Status.Cluster.Namespace", clusterDeployment.Namespace),
				))

				profile = addoncontrollerv1beta1.Profile{}
				err = cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &profile)
				Expect(err).To(HaveOccurred())
				Expect(apierrors.IsNotFound(err)).To(BeTrue())
			})
		})
	})

	Context("When StateManagementProvider is suspended", func() {
		It("should only update the status of the ServiceSet", func() {
			By("updating the StateManagementProvider to be ready and suspended", func() {
				stateManagementProvider.Spec.Suspend = true
				Expect(cl.Update(ctx, &stateManagementProvider)).To(Succeed())
				stateManagementProvider.Status.Ready = true
				Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
				Expect(Object(&stateManagementProvider)()).Should(SatisfyAll(
					HaveField("Spec.Suspend", BeTrue()),
					HaveField("Status.Ready", BeTrue()),
				))
			})

			By("reconciling the ServiceSet", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
				Expect(Object(&serviceSet)()).Should(SatisfyAll(
					HaveField("Status.Provider.Ready", BeTrue()),
					HaveField("Status.Provider.Suspended", BeTrue()),
					HaveField("Status.Cluster.APIVersion", kcmv1.GroupVersion.WithKind(kcmv1.ClusterDeploymentKind).GroupVersion().String()),
					HaveField("Status.Cluster.Kind", kcmv1.ClusterDeploymentKind),
					HaveField("Status.Cluster.Name", clusterDeployment.Name),
					HaveField("Status.Cluster.Namespace", clusterDeployment.Namespace),
				))

				profile = addoncontrollerv1beta1.Profile{}
				err = cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &profile)
				Expect(err).To(HaveOccurred())
				Expect(apierrors.IsNotFound(err)).To(BeTrue())
			})
		})
	})

	Context("When ServiceSet is SelfManagement", func() {
		It("should create ClusterProfile", func() {
			By("updating the StateManagementProvider to be ready", func() {
				stateManagementProvider.Status.Ready = true
				Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
				Expect(Object(&stateManagementProvider)()).Should(SatisfyAll(
					HaveField("Status.Ready", BeTrue()),
				))
			})

			By("updating the ServiceSet to be SelfManagement", func() {
				serviceSet.Spec.Cluster = emptyString
				serviceSet.Spec.MultiClusterService = multiClusterService
				serviceSet.Spec.Provider.SelfManagement = true
				Expect(cl.Update(ctx, &serviceSet)).To(Succeed())
				Expect(Object(&serviceSet)()).Should(SatisfyAll(
					HaveField("Spec.Provider.SelfManagement", BeTrue()),
				))
			})

			By("reconciling the ServiceSet", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
				Expect(Object(&serviceSet)()).Should(SatisfyAll(
					HaveField("Status.Provider.Ready", BeTrue()),
					HaveField("Status.Provider.Suspended", BeFalse()),
					HaveField("Status.Cluster.APIVersion", libsveltosv1beta1.GroupVersion.WithKind(libsveltosv1beta1.SveltosClusterKind).GroupVersion().String()),
					HaveField("Status.Cluster.Kind", libsveltosv1beta1.SveltosClusterKind),
					HaveField("Status.Cluster.Name", managementSveltosCluster),
					HaveField("Status.Cluster.Namespace", managementSveltosCluster),
				))

				clusterProfile = addoncontrollerv1beta1.ClusterProfile{}
				err = cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &clusterProfile)
				Expect(err).ShouldNot(HaveOccurred())
			})
		})
	})

	Context("When ServiceSet provider configuration is defined", func() {
		It("should create Profile and pass config to it", func() {
			By("updating the StateManagementProvider to be ready", func() {
				stateManagementProvider.Status.Ready = true
				Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
				Expect(Object(&stateManagementProvider)()).Should(SatisfyAll(
					HaveField("Status.Ready", BeTrue()),
				))
			})

			By("updating the ServiceSet with provider config", func() {
				providerConfig := `
{
	"stopMatchingBehavior": "LeavePolicies",
	"syncMode": "OneTime",
	"maxConsecutiveFailures": 3
}
`
				serviceSet.Spec.Provider.Config = &apiextv1.JSON{
					Raw: []byte(providerConfig),
				}
				Expect(cl.Update(ctx, &serviceSet)).To(Succeed())
				Expect(Object(&serviceSet)()).Should(SatisfyAll(
					HaveField("Spec.Provider.Config", Not(BeNil())),
				))
			})

			By("reconciling the ServiceSet", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
				Expect(Object(&serviceSet)()).Should(SatisfyAll(
					HaveField("Status.Conditions", ContainElement(SatisfyAll(
						HaveField("Type", kcmv1.ServiceSetProfileCondition),
						HaveField("Status", metav1.ConditionTrue),
						HaveField("Reason", kcmv1.ServiceSetProfileReadyReason),
					))),
					HaveField("Status.Cluster.APIVersion", kcmv1.GroupVersion.WithKind(kcmv1.ClusterDeploymentKind).GroupVersion().String()),
					HaveField("Status.Cluster.Kind", kcmv1.ClusterDeploymentKind),
					HaveField("Status.Cluster.Name", clusterDeployment.Name),
					HaveField("Status.Cluster.Namespace", clusterDeployment.Namespace),
				))

				profile = addoncontrollerv1beta1.Profile{}
				err = cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &profile)
				Expect(err).ShouldNot(HaveOccurred())
				Expect(Object(&profile)()).Should(SatisfyAll(
					HaveField("Spec.StopMatchingBehavior", Equal(addoncontrollerv1beta1.LeavePolicies)),
					HaveField("Spec.SyncMode", Equal(addoncontrollerv1beta1.SyncModeOneTime)),
					HaveField("Spec.MaxConsecutiveFailures", HaveValue(Equal(uint(3)))),
				))
			})
		})
	})

	Context("When ServiceSet provider configuration has an invalid priority", func() {
		It("should surface the build failure in the ServiceSet status", func() {
			By("updating the StateManagementProvider to be ready", func() {
				stateManagementProvider.Status.Ready = true
				Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
				Expect(Object(&stateManagementProvider)()).Should(SatisfyAll(
					HaveField("Status.Ready", BeTrue()),
				))
			})

			By("updating the ServiceSet with an invalid priority in the provider config and a pending service", func() {
				providerConfig := `
{
	"priority": 0
}
`
				serviceSet.Spec.Provider.Config = &apiextv1.JSON{
					Raw: []byte(providerConfig),
				}
				// a service declared in spec but not yet reflected in status
				// reproduces the case where fillNotDeployedServices would run
				// before the service type was ever resolved.
				serviceSet.Spec.Services = []kcmv1.ServiceWithValues{
					{Name: "test-svc", Namespace: namespace.Name, Template: "does-not-exist"},
				}
				Expect(cl.Update(ctx, &serviceSet)).To(Succeed())
				Expect(Object(&serviceSet)()).Should(SatisfyAll(
					HaveField("Spec.Provider.Config", Not(BeNil())),
				))
			})

			By("reconciling and expecting the failure reason and message on the ServiceSet status", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to build Profile"))
				// the status update itself must succeed, otherwise the failure
				// reason/message never gets persisted to the ServiceSet.
				Expect(err.Error()).NotTo(ContainSubstring("is invalid"))
				Expect(Object(&serviceSet)()).Should(SatisfyAll(
					HaveField("Status.Conditions", ContainElement(SatisfyAll(
						HaveField("Type", kcmv1.ServiceSetProfileCondition),
						HaveField("Status", metav1.ConditionFalse),
						HaveField("Reason", kcmv1.ServiceSetProfileBuildFailedReason),
						HaveField("Message", ContainSubstring("priority has to be between")),
					))),
				))
			})
		})
	})

	Context("When ServiceSet provider configuration got updated", func() {
		It("should create Profile and update its config on ServiceSet config update", func() {
			By("updating the StateManagementProvider to be ready", func() {
				stateManagementProvider.Status.Ready = true
				Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
				Expect(Object(&stateManagementProvider)()).Should(SatisfyAll(
					HaveField("Status.Ready", BeTrue()),
				))
			})

			By("updating the ServiceSet with provider config", func() {
				providerConfig := `
{
	"stopMatchingBehavior": "LeavePolicies",
	"syncMode": "OneTime",
	"maxConsecutiveFailures": 3
}
`
				serviceSet.Spec.Provider.Config = &apiextv1.JSON{
					Raw: []byte(providerConfig),
				}
				Expect(cl.Update(ctx, &serviceSet)).To(Succeed())
				Expect(Object(&serviceSet)()).Should(SatisfyAll(
					HaveField("Spec.Provider.Config", Not(BeNil())),
				))
			})

			By("reconciling the ServiceSet", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
				Expect(Object(&serviceSet)()).Should(SatisfyAll(
					HaveField("Status.Conditions", ContainElement(SatisfyAll(
						HaveField("Type", kcmv1.ServiceSetProfileCondition),
						HaveField("Status", metav1.ConditionTrue),
						HaveField("Reason", kcmv1.ServiceSetProfileReadyReason),
					))),
					HaveField("Status.Cluster.APIVersion", kcmv1.GroupVersion.WithKind(kcmv1.ClusterDeploymentKind).GroupVersion().String()),
					HaveField("Status.Cluster.Kind", kcmv1.ClusterDeploymentKind),
					HaveField("Status.Cluster.Name", clusterDeployment.Name),
					HaveField("Status.Cluster.Namespace", clusterDeployment.Namespace),
				))

				profile = addoncontrollerv1beta1.Profile{}
				err = cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &profile)
				Expect(err).ShouldNot(HaveOccurred())
				Expect(Object(&profile)()).Should(SatisfyAll(
					HaveField("Spec.StopMatchingBehavior", Equal(addoncontrollerv1beta1.LeavePolicies)),
					HaveField("Spec.SyncMode", Equal(addoncontrollerv1beta1.SyncModeOneTime)),
					HaveField("Spec.MaxConsecutiveFailures", HaveValue(Equal(uint(3)))),
				))
			})

			By("updating the ServiceSet with provider config", func() {
				providerConfig := `
{
	"stopMatchingBehavior": "WithdrawPolicies",
	"continueOnError": true,
	"maxConsecutiveFailures": 5
}
`
				serviceSet.Spec.Provider.Config = &apiextv1.JSON{
					Raw: []byte(providerConfig),
				}
				Expect(cl.Update(ctx, &serviceSet)).To(Succeed())
				Expect(Object(&serviceSet)()).Should(SatisfyAll(
					HaveField("Spec.Provider.Config", Not(BeNil())),
				))
			})

			By("reconciling ServiceSet again", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
				Expect(Object(&serviceSet)()).Should(SatisfyAll(
					HaveField("Status.Conditions", ContainElement(SatisfyAll(
						HaveField("Type", kcmv1.ServiceSetProfileCondition),
						HaveField("Status", metav1.ConditionTrue),
						HaveField("Reason", kcmv1.ServiceSetProfileReadyReason),
					))),
					HaveField("Status.Cluster.APIVersion", kcmv1.GroupVersion.WithKind(kcmv1.ClusterDeploymentKind).GroupVersion().String()),
					HaveField("Status.Cluster.Kind", kcmv1.ClusterDeploymentKind),
					HaveField("Status.Cluster.Name", clusterDeployment.Name),
					HaveField("Status.Cluster.Namespace", clusterDeployment.Namespace),
				))

				profile = addoncontrollerv1beta1.Profile{}
				err = cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &profile)
				Expect(err).ShouldNot(HaveOccurred())
				Expect(Object(&profile)()).Should(SatisfyAll(
					HaveField("Spec.StopMatchingBehavior", Equal(addoncontrollerv1beta1.WithdrawPolicies)),
					HaveField("Spec.SyncMode", Equal(addoncontrollerv1beta1.SyncModeContinuous)),
					HaveField("Spec.ContinueOnError", BeTrue()),
					HaveField("Spec.MaxConsecutiveFailures", HaveValue(Equal(uint(5)))),
				))
			})
		})
	})

	Context("When ServiceSet does not exist in the cluster", func() {
		It("should return nil without error", func() {
			_, err := reconciler.Reconcile(ctx, reconcile.Request{
				Name: "non-existent-ss", Namespace: namespace.Name,
			})
			Expect(err).To(Succeed())
		})
	})

	Context("When ServiceSet has no finalizer on first reconcile", func() {
		It("should add the finalizer and return without further processing", func() {
			noFinalizerSS := kcmv1.ServiceSet{
				GenerateName: "ss-no-fin-",
				Namespace:    namespace.Name,
				Labels:       testLabel,
				Spec: kcmv1.ServiceSetSpec{
					Cluster: clusterDeployment.Name,
					Provider: kcmv1.StateManagementProviderConfig{
						Name: stateManagementProvider.Name,
					},
				},
			}
			Expect(cl.Create(ctx, &noFinalizerSS)).To(Succeed())

			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&noFinalizerSS)})
			Expect(err).To(Succeed())

			Expect(Object(&noFinalizerSS)()).Should(
				HaveField("Finalizers", ContainElement(kcmv1.ServiceSetFinalizer)),
			)

			noFinalizerSS.Finalizers = nil
			Expect(cl.Update(ctx, &noFinalizerSS)).To(Succeed())
			Expect(cl.Delete(ctx, &noFinalizerSS)).To(Succeed())
		})
	})

	Context("When ServiceSet has a service referencing a non-existent ServiceTemplate", func() {
		It("should fail reconciliation with a helm charts build error", func() {
			By("making StateManagementProvider ready", func() {
				stateManagementProvider.Status.Ready = true
				Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
			})

			By("adding a service with a non-existent template reference", func() {
				serviceSet.Spec.Services = []kcmv1.ServiceWithValues{
					{
						Name:      "test-svc",
						Namespace: namespace.Name,
						Template:  "does-not-exist",
					},
				}
				Expect(cl.Update(ctx, &serviceSet)).To(Succeed())
			})

			By("reconciling and expecting an error", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to build Profile"))
			})
		})
	})

	Context("When ServiceSet has a service referencing a Kustomize ServiceTemplate", func() {
		It("should create a Profile with KustomizationRef", func() {
			By("making StateManagementProvider ready", func() {
				stateManagementProvider.Status.Ready = true
				Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
			})

			By("creating a Kustomize ServiceTemplate and setting its status", func() {
				tmpl := &kcmv1.ServiceTemplate{
					Name: "kust-tmpl", Namespace: namespace.Name,
					Spec: kcmv1.ServiceTemplateSpec{
						Kustomize: &kcmv1.SourceSpec{
							DeploymentType: "Local",
							LocalSourceRef: &kcmv1.LocalSourceRef{Kind: "ConfigMap", Name: "kust-src"},
						},
					},
				}
				Expect(cl.Create(ctx, tmpl)).To(Succeed())
				tmpl.Status.Valid = true
				tmpl.Status.SourceStatus = &kcmv1.SourceStatus{Kind: "ConfigMap", Name: "kust-src", Namespace: namespace.Name}
				Expect(cl.Status().Update(ctx, tmpl)).To(Succeed())
				DeferCleanup(cl.Delete, tmpl)
			})

			By("adding a service referencing the Kustomize template", func() {
				serviceSet.Spec.Services = []kcmv1.ServiceWithValues{
					{Name: "kust-svc", Namespace: namespace.Name, Template: "kust-tmpl"},
				}
				Expect(cl.Update(ctx, &serviceSet)).To(Succeed())
			})

			By("reconciling and verifying Profile has KustomizationRef", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())

				prof := addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &prof)).To(Succeed())
				Expect(prof.Spec.KustomizationRefs).To(HaveLen(1))
				Expect(prof.Spec.KustomizationRefs[0].Kind).To(Equal("ConfigMap"))
			})
		})
	})

	Context("When ServiceSet has a service referencing a Resources ServiceTemplate", func() {
		It("should create a Profile with PolicyRef from Resources template", func() {
			By("making StateManagementProvider ready", func() {
				stateManagementProvider.Status.Ready = true
				Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
			})

			By("creating a Resources ServiceTemplate and setting its status", func() {
				tmpl := &kcmv1.ServiceTemplate{
					Name: "res-tmpl", Namespace: namespace.Name,
					Spec: kcmv1.ServiceTemplateSpec{
						Resources: &kcmv1.SourceSpec{
							DeploymentType: "Local",
							LocalSourceRef: &kcmv1.LocalSourceRef{Kind: "ConfigMap", Name: "res-src"},
						},
					},
				}
				Expect(cl.Create(ctx, tmpl)).To(Succeed())
				tmpl.Status.Valid = true
				tmpl.Status.SourceStatus = &kcmv1.SourceStatus{Kind: "ConfigMap", Name: "res-src", Namespace: namespace.Name}
				Expect(cl.Status().Update(ctx, tmpl)).To(Succeed())
				DeferCleanup(cl.Delete, tmpl)
			})

			By("adding a service referencing the Resources template", func() {
				serviceSet.Spec.Services = []kcmv1.ServiceWithValues{
					{Name: "res-svc", Namespace: namespace.Name, Template: "res-tmpl"},
				}
				Expect(cl.Update(ctx, &serviceSet)).To(Succeed())
			})

			By("reconciling and verifying Profile has the Resources PolicyRef", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())

				prof := addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &prof)).To(Succeed())
				Expect(prof.Spec.PolicyRefs).To(ContainElement(
					HaveField("Kind", "ConfigMap"),
				))
			})
		})
	})

	Context("When ServiceSet has a service with a Helm template that has no status ChartRef", func() {
		It("should fail with 'status not updated' error covering helmChartFromSpecOrRef", func() {
			By("making StateManagementProvider ready", func() {
				stateManagementProvider.Status.Ready = true
				Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
			})

			By("creating a Helm ServiceTemplate with ChartRef but no status ChartRef", func() {
				tmpl := &kcmv1.ServiceTemplate{
					Name: "helm-no-status", Namespace: namespace.Name,
					Spec: kcmv1.ServiceTemplateSpec{
						Helm: &kcmv1.HelmSpec{
							ChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
								Kind: "HelmChart",
								Name: "test-chart",
							},
						},
					},
				}
				Expect(cl.Create(ctx, tmpl)).To(Succeed())
				DeferCleanup(cl.Delete, tmpl)
			})

			By("adding a service referencing the Helm template", func() {
				serviceSet.Spec.Services = []kcmv1.ServiceWithValues{
					{Name: "helm-svc", Namespace: namespace.Name, Template: "helm-no-status"},
				}
				Expect(cl.Update(ctx, &serviceSet)).To(Succeed())
			})

			By("reconciling and expecting a 'status not updated' error", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(HaveOccurred())
				Expect(err.Error()).To(ContainSubstring("failed to build Profile"))
			})
		})
	})

	invalidSourceTemplateTest := func(contextDesc, itDesc, tmplName, srcName, svcName string, specFn func(*kcmv1.ServiceTemplateSpec, *kcmv1.SourceSpec)) {
		Context(contextDesc, func() {
			It(itDesc, func() {
				By("making StateManagementProvider ready", func() {
					stateManagementProvider.Status.Ready = true
					Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
				})

				By("creating a ServiceTemplate with Valid=false", func() {
					spec := &kcmv1.ServiceTemplateSpec{}
					src := &kcmv1.SourceSpec{
						DeploymentType: "Local",
						LocalSourceRef: &kcmv1.LocalSourceRef{Kind: "ConfigMap", Name: srcName},
					}
					specFn(spec, src)
					tmpl := &kcmv1.ServiceTemplate{
						Name: tmplName, Namespace: namespace.Name,
						Spec: *spec,
					}
					Expect(cl.Create(ctx, tmpl)).To(Succeed())
					tmpl.Status.SourceStatus = &kcmv1.SourceStatus{Kind: "ConfigMap", Name: srcName, Namespace: namespace.Name}
					Expect(cl.Status().Update(ctx, tmpl)).To(Succeed())
					DeferCleanup(cl.Delete, tmpl)
				})

				By("adding a service referencing the invalid template", func() {
					serviceSet.Spec.Services = []kcmv1.ServiceWithValues{
						{Name: svcName, Namespace: namespace.Name, Template: tmplName},
					}
					Expect(cl.Update(ctx, &serviceSet)).To(Succeed())
				})

				By("reconciling and expecting a profile build error", func() {
					_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
					Expect(err).To(HaveOccurred())
					Expect(err.Error()).To(ContainSubstring("failed to build Profile"))
				})
			})
		})
	}

	invalidSourceTemplateTest(
		"When ServiceSet has a Kustomize template with invalid status (Valid=false)",
		"should fail with kustomization refs build error",
		"kust-invalid", "kust-src", "kust-inv-svc",
		func(spec *kcmv1.ServiceTemplateSpec, src *kcmv1.SourceSpec) { spec.Kustomize = src },
	)

	invalidSourceTemplateTest(
		"When ServiceSet has a Resources template with invalid status (Valid=false)",
		"should fail with policy refs build error",
		"res-invalid", "res-src", "res-inv-svc",
		func(spec *kcmv1.ServiceTemplateSpec, src *kcmv1.SourceSpec) { spec.Resources = src },
	)

	Context("When ServiceSet labels do not match the StateManagementProvider selector", func() {
		It("should skip reconciliation without creating a Profile", func() {
			By("marking StateManagementProvider as ready", func() {
				stateManagementProvider.Status.Ready = true
				Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
			})

			By("clearing ServiceSet labels so they no longer match the provider selector", func() {
				serviceSet.Labels = nil
				Expect(cl.Update(ctx, &serviceSet)).To(Succeed())
			})

			By("reconciling the ServiceSet", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
			})

			By("verifying no Profile was created", func() {
				prof := addoncontrollerv1beta1.Profile{}
				err := cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &prof)
				Expect(apierrors.IsNotFound(err)).To(BeTrue())
			})
		})
	})

	Context("When ServiceSet is deleted after a Profile was created", func() {
		It("should delete the Profile then remove the finalizer on the next reconcile", func() {
			By("making StateManagementProvider ready", func() {
				stateManagementProvider.Status.Ready = true
				Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
			})

			By("reconciling to create the Profile", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
				prof := addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &prof)).To(Succeed())
			})

			By("deleting the ServiceSet", func() {
				Expect(cl.Delete(ctx, &serviceSet)).To(Succeed())
			})

			By("first reconcile: should delete the Profile", func() {
				result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
				Expect(result.RequeueAfter).To(Equal(reconciler.requeueInterval))

				prof := addoncontrollerv1beta1.Profile{}
				err = cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &prof)
				Expect(apierrors.IsNotFound(err)).To(BeTrue())
			})

			By("second reconcile: should remove the finalizer", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
			})

			By("verifying the ServiceSet is eventually removed", func() {
				Eventually(func() bool {
					ss := &kcmv1.ServiceSet{}
					return apierrors.IsNotFound(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss))
				}).Should(BeTrue())
			})
		})
	})

	Context("When ServiceSet is deleted while its Profile is still paused", func() {
		It("should unpause the Profile so that sveltos can finalize it", func() {
			const sveltosProfileFinalizer = "profilefinalizer.projectsveltos.io"

			By("making StateManagementProvider ready", func() {
				stateManagementProvider.Status.Ready = true
				Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
			})

			By("reconciling to create the Profile", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
			})

			By("holding the Profile with the sveltos finalizer", func() {
				prof := addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &prof)).To(Succeed())
				prof.Finalizers = append(prof.Finalizers, sveltosProfileFinalizer)
				Expect(cl.Update(ctx, &prof)).To(Succeed())

				// Registered as soon as the finalizer is held: an assertion failing
				// below would otherwise leave both objects undeletable and hang the
				// namespace teardown in AfterEach, hiding the real failure behind
				// whichever Ordered spec trips over the leftovers first.
				DeferCleanup(func() {
					p := addoncontrollerv1beta1.Profile{}
					if err := cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &p); err == nil {
						p.Finalizers = nil
						Expect(cl.Update(ctx, &p)).To(Succeed())
					}

					ss := &kcmv1.ServiceSet{}
					if err := cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss); err == nil {
						ss.Finalizers = nil
						Expect(cl.Update(ctx, ss)).To(Succeed())
					}
				})
			})

			By("pausing the ServiceSet and propagating the pause to the Profile", func() {
				ss := &kcmv1.ServiceSet{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss)).To(Succeed())
				ss.SetAnnotations(map[string]string{kcmv1.ServiceSetPausedAnnotation: "true"})
				Expect(cl.Update(ctx, ss)).To(Succeed())

				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())

				prof := addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &prof)).To(Succeed())
				Expect(prof.Annotations).To(HaveKey(addoncontrollerv1beta1.ProfilePausedAnnotation))
			})

			By("deleting the ServiceSet while the Profile is paused", func() {
				Expect(cl.Delete(ctx, &serviceSet)).To(Succeed())
			})

			By("first reconcile: the Profile is deleted but stays paused while live", func() {
				result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
				Expect(result.RequeueAfter).To(Equal(reconciler.requeueInterval))

				prof := addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &prof)).To(Succeed())
				Expect(prof.DeletionTimestamp.IsZero()).To(BeFalse())
				Expect(prof.Annotations).To(HaveKey(addoncontrollerv1beta1.ProfilePausedAnnotation),
					"a live Profile must not be unpaused: sveltos would reconcile what the pause held back")
			})

			By("second reconcile: the terminating Profile loses the pause annotation", func() {
				result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
				Expect(result.RequeueAfter).To(Equal(reconciler.requeueInterval))

				prof := addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &prof)).To(Succeed())
				Expect(prof.Annotations).NotTo(HaveKey(addoncontrollerv1beta1.ProfilePausedAnnotation))
			})
		})
	})

	Context("When the reconciliation of services is paused", func() {
		reconcileServiceSet := func() {
			GinkgoHelper()
			_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
			Expect(err).To(Succeed())
		}

		// updateServiceSet sets the reconciliation of the ServiceSet and,
		// if not empty, its provider config.
		updateServiceSet := func(reconciliation kcmv1.ServicesReconciliation, providerConfig string) {
			GinkgoHelper()
			ss := &kcmv1.ServiceSet{}
			Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss)).To(Succeed())
			ss.Spec.Reconciliation = reconciliation
			if providerConfig != "" {
				ss.Spec.Provider.Config = &apiextv1.JSON{Raw: []byte(providerConfig)}
			}
			Expect(cl.Update(ctx, ss)).To(Succeed())
		}

		expectPausedCondition := func(status metav1.ConditionStatus, reason string) {
			GinkgoHelper()
			ss := &kcmv1.ServiceSet{}
			Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss)).To(Succeed())
			Expect(ss.Status.Conditions).To(ContainElement(SatisfyAll(
				HaveField("Type", kcmv1.PausedCondition),
				HaveField("Status", status),
				HaveField("Reason", reason),
			)))
		}

		BeforeEach(func() {
			stateManagementProvider.Status.Ready = true
			Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
		})

		It("should pause the Profile and its ClusterSummaries, hold back changes, and resume them", func() {
			var summary *addoncontrollerv1beta1.ClusterSummary

			By("reconciling to create the Profile and a ClusterSummary for it", func() {
				reconcileServiceSet()
				prof := &addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
				Expect(prof.Spec.SyncMode).To(Equal(addoncontrollerv1beta1.SyncModeContinuous))
				expectPausedCondition(metav1.ConditionFalse, kcmv1.NotPausedReason)

				summary = createClusterSummary("summary-"+serviceSet.Name, addoncontrollerv1beta1.ProfileKind, serviceSet.Name, nil)
			})

			By("pausing the ServiceSet along with a change to its spec", func() {
				updateServiceSet(kcmv1.ServicesReconciliationPaused, `{"syncMode": "OneTime"}`)
				reconcileServiceSet()

				prof := &addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
				Expect(prof.Annotations).To(HaveKey(addoncontrollerv1beta1.ProfilePausedAnnotation))
				Expect(prof.Spec.SyncMode).To(Equal(addoncontrollerv1beta1.SyncModeContinuous),
					"the spec change must be held back while paused")
				Expect(getClusterSummary(summary).Annotations).To(HaveKey(clusterapiv1.PausedAnnotation))
				expectPausedCondition(metav1.ConditionTrue, kcmv1.PausedReason)
			})

			By("restoring the ClusterSummary pause should sveltos drop it", func() {
				s := getClusterSummary(summary)
				delete(s.Annotations, clusterapiv1.PausedAnnotation)
				Expect(cl.Update(ctx, s)).To(Succeed())

				reconcileServiceSet()
				Expect(getClusterSummary(summary).Annotations).To(HaveKey(clusterapiv1.PausedAnnotation))
			})

			var retrigger string
			By("resuming the ServiceSet", func() {
				updateServiceSet(kcmv1.ServicesReconciliationActive, "")
				reconcileServiceSet()

				prof := &addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
				Expect(prof.Annotations).NotTo(HaveKey(addoncontrollerv1beta1.ProfilePausedAnnotation))
				Expect(prof.Spec.SyncMode).To(Equal(addoncontrollerv1beta1.SyncModeOneTime),
					"the change held back while paused must be applied on resume")
				Expect(prof.Annotations).NotTo(HaveKey(resumePendingAnnotation),
					"the pending resume must be cleared once the ClusterSummaries are resumed")

				s := getClusterSummary(summary)
				Expect(s.Annotations).NotTo(HaveKey(clusterapiv1.PausedAnnotation))
				Expect(s.Annotations).To(HaveKey(sveltosRetriggerAnnotation),
					"removing the pause alone does not get sveltos to reconcile the ClusterSummary")
				retrigger = s.Annotations[sveltosRetriggerAnnotation]
				expectPausedCondition(metav1.ConditionFalse, kcmv1.NotPausedReason)
			})

			By("not retriggering the ClusterSummary once resumed", func() {
				reconcileServiceSet()
				Expect(getClusterSummary(summary).Annotations).To(HaveKeyWithValue(sveltosRetriggerAnnotation, retrigger))
			})
		})

		It("should not create a Profile while paused", func() {
			By("pausing the ServiceSet before its first reconcile", func() {
				updateServiceSet(kcmv1.ServicesReconciliationPaused, "")
				reconcileServiceSet()

				err := cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &addoncontrollerv1beta1.Profile{})
				Expect(apierrors.IsNotFound(err)).To(BeTrue())
				expectPausedCondition(metav1.ConditionTrue, kcmv1.PausedReason)
			})

			By("resuming the ServiceSet", func() {
				updateServiceSet(kcmv1.ServicesReconciliationActive, "")
				reconcileServiceSet()

				prof := &addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
				Expect(prof.Annotations).NotTo(HaveKey(addoncontrollerv1beta1.ProfilePausedAnnotation))
				expectPausedCondition(metav1.ConditionFalse, kcmv1.NotPausedReason)
			})
		})

		It("should pause the ClusterProfile of a self-management ServiceSet and its ClusterSummaries", func() {
			By("making the ServiceSet self-management and reconciling to create the ClusterProfile", func() {
				ss := &kcmv1.ServiceSet{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss)).To(Succeed())
				ss.Spec.Cluster = emptyString
				ss.Spec.MultiClusterService = multiClusterService
				ss.Spec.Provider.SelfManagement = true
				Expect(cl.Update(ctx, ss)).To(Succeed())

				reconcileServiceSet()
				Expect(cl.Get(ctx, client.ObjectKey{Name: serviceSet.Name}, &addoncontrollerv1beta1.ClusterProfile{})).To(Succeed())
				DeferCleanup(func() {
					Expect(client.IgnoreNotFound(cl.Delete(ctx, &addoncontrollerv1beta1.ClusterProfile{Name: serviceSet.Name}))).To(Succeed())
				})
			})

			summary := createClusterSummary("summary-"+serviceSet.Name, addoncontrollerv1beta1.ClusterProfileKind, serviceSet.Name, nil)

			By("pausing the ServiceSet with the annotation", func() {
				ss := &kcmv1.ServiceSet{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss)).To(Succeed())
				ss.SetAnnotations(map[string]string{kcmv1.ServiceSetPausedAnnotation: "true"})
				Expect(cl.Update(ctx, ss)).To(Succeed())
				reconcileServiceSet()

				cp := &addoncontrollerv1beta1.ClusterProfile{}
				Expect(cl.Get(ctx, client.ObjectKey{Name: serviceSet.Name}, cp)).To(Succeed())
				Expect(cp.Annotations).To(HaveKey(addoncontrollerv1beta1.ProfilePausedAnnotation))
				Expect(getClusterSummary(summary).Annotations).To(HaveKey(clusterapiv1.PausedAnnotation))
				expectPausedCondition(metav1.ConditionTrue, kcmv1.PausedReason)
			})
		})

		It("should resume a ClusterSummary deleted while the ServiceSet stays paused", func() {
			const holdFinalizer = "test.k0rdent.mirantis.com/hold"
			var summary *addoncontrollerv1beta1.ClusterSummary

			By("pausing the ServiceSet with a ClusterSummary for its Profile", func() {
				reconcileServiceSet()
				summary = createClusterSummary("summary-"+serviceSet.Name, addoncontrollerv1beta1.ProfileKind, serviceSet.Name, nil, holdFinalizer)
				updateServiceSet(kcmv1.ServicesReconciliationPaused, "")
				reconcileServiceSet()
				Expect(getClusterSummary(summary).Annotations).To(HaveKey(clusterapiv1.PausedAnnotation))
			})

			By("deleting the ClusterSummary and reconciling the still paused ServiceSet", func() {
				Expect(cl.Delete(ctx, summary)).To(Succeed())
				reconcileServiceSet()

				s := getClusterSummary(summary)
				Expect(s.DeletionTimestamp.IsZero()).To(BeFalse())
				Expect(s.Annotations).NotTo(HaveKey(clusterapiv1.PausedAnnotation),
					"pausing must not keep sveltos from finalizing a deleted ClusterSummary")
				Expect(s.Annotations).To(HaveKey(sveltosRetriggerAnnotation))
				expectPausedCondition(metav1.ConditionTrue, kcmv1.PausedReason)
			})
		})

		It("should release a Profile deleted while the ServiceSet stays paused, and not recreate it", func() {
			const holdFinalizer = "test.k0rdent.mirantis.com/hold"
			var summary *addoncontrollerv1beta1.ClusterSummary

			By("pausing the ServiceSet with a held Profile and ClusterSummary", func() {
				reconcileServiceSet()
				prof := &addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
				prof.Finalizers = append(prof.Finalizers, holdFinalizer)
				Expect(cl.Update(ctx, prof)).To(Succeed())
				DeferCleanup(func() {
					p := &addoncontrollerv1beta1.Profile{}
					if err := cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), p); err == nil && len(p.Finalizers) > 0 {
						p.Finalizers = nil
						Expect(cl.Update(ctx, p)).To(Succeed())
					}
				})
				summary = createClusterSummary("summary-"+serviceSet.Name, addoncontrollerv1beta1.ProfileKind, serviceSet.Name, nil, holdFinalizer)

				updateServiceSet(kcmv1.ServicesReconciliationPaused, "")
				reconcileServiceSet()
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
				Expect(prof.Annotations).To(HaveKey(addoncontrollerv1beta1.ProfilePausedAnnotation))
				Expect(getClusterSummary(summary).Annotations).To(HaveKey(clusterapiv1.PausedAnnotation))
			})

			By("deleting the Profile and its ClusterSummary, and reconciling the still paused ServiceSet", func() {
				Expect(cl.Delete(ctx, &addoncontrollerv1beta1.Profile{Name: serviceSet.Name, Namespace: serviceSet.Namespace})).To(Succeed())
				Expect(cl.Delete(ctx, summary)).To(Succeed())
				reconcileServiceSet()

				prof := &addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
				Expect(prof.DeletionTimestamp.IsZero()).To(BeFalse())
				Expect(prof.Annotations).NotTo(HaveKey(addoncontrollerv1beta1.ProfilePausedAnnotation),
					"pausing must not keep sveltos from finalizing a deleted Profile")
				Expect(getClusterSummary(summary).Annotations).NotTo(HaveKey(clusterapiv1.PausedAnnotation),
					"pausing must not keep sveltos from finalizing a deleted ClusterSummary")
				expectPausedCondition(metav1.ConditionTrue, kcmv1.PausedReason)
			})

			By("letting the Profile go, and reconciling the still paused ServiceSet", func() {
				prof := &addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
				prof.Finalizers = nil
				Expect(cl.Update(ctx, prof)).To(Succeed())
				Eventually(func() bool {
					return apierrors.IsNotFound(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &addoncontrollerv1beta1.Profile{}))
				}).Should(BeTrue())

				reconcileServiceSet()
				err := cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &addoncontrollerv1beta1.Profile{})
				Expect(apierrors.IsNotFound(err)).To(BeTrue(), "the Profile must not be recreated while paused")
				expectPausedCondition(metav1.ConditionTrue, kcmv1.PausedReason)
			})
		})

		It("should pause while the StateManagementProvider is not ready, but not resume", func() {
			var summary *addoncontrollerv1beta1.ClusterSummary

			By("reconciling to create the Profile and a ClusterSummary for it", func() {
				reconcileServiceSet()
				summary = createClusterSummary("summary-"+serviceSet.Name, addoncontrollerv1beta1.ProfileKind, serviceSet.Name, nil)
			})

			By("making the StateManagementProvider not ready", func() {
				stateManagementProvider.Status.Ready = false
				Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
			})

			By("pausing the ServiceSet", func() {
				updateServiceSet(kcmv1.ServicesReconciliationPaused, "")
				reconcileServiceSet()

				prof := &addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
				Expect(prof.Annotations).To(HaveKey(addoncontrollerv1beta1.ProfilePausedAnnotation))
				Expect(getClusterSummary(summary).Annotations).To(HaveKey(clusterapiv1.PausedAnnotation))
				expectPausedCondition(metav1.ConditionTrue, kcmv1.PausedReason)
			})

			By("resuming the ServiceSet, which waits for the provider", func() {
				updateServiceSet(kcmv1.ServicesReconciliationActive, "")
				reconcileServiceSet()

				prof := &addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
				Expect(prof.Annotations).To(HaveKey(addoncontrollerv1beta1.ProfilePausedAnnotation))
				expectPausedCondition(metav1.ConditionTrue, kcmv1.PausedReason)
			})
		})

		It("should leave the status of the services as it was while paused", func() {
			const (
				deployedHash = "deployed-hash"
				otherService = "other-service"
			)

			By("seeding the status of a service deployed at its first version", func() {
				ss := &kcmv1.ServiceSet{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss)).To(Succeed())
				now := metav1.Now()
				ss.Status.Services = []kcmv1.ServiceState{{
					Name:                    "test-service",
					Namespace:               namespace.Name,
					Type:                    kcmv1.ServiceTypeHelm,
					Template:                "test-template-1-0-0",
					Version:                 "1.0.0",
					State:                   kcmv1.ServiceStateDeployed,
					LastDeployedHash:        deployedHash,
					LastStateTransitionTime: &now,
				}}
				Expect(cl.Status().Update(ctx, ss)).To(Succeed())
			})

			By("pausing the ServiceSet, moving the service to a new version and adding another one", func() {
				ss := &kcmv1.ServiceSet{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss)).To(Succeed())
				ss.Spec.Reconciliation = kcmv1.ServicesReconciliationPaused
				ss.Spec.Services = []kcmv1.ServiceWithValues{
					{Name: "test-service", Namespace: namespace.Name, Template: "test-template-2-0-0", Version: "2.0.0"},
					{Name: otherService, Namespace: namespace.Name, Template: "other-template"},
				}
				Expect(cl.Update(ctx, ss)).To(Succeed())
			})

			By("reconciling several times while paused", func() {
				for range 3 {
					reconcileServiceSet()
				}

				ss := &kcmv1.ServiceSet{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss)).To(Succeed())
				Expect(ss.Status.Services).To(ConsistOf(SatisfyAll(
					HaveField("Name", "test-service"),
					HaveField("Template", "test-template-1-0-0"),
					HaveField("Version", "1.0.0"),
					HaveField("State", kcmv1.ServiceStateDeployed),
					HaveField("LastDeployedHash", deployedHash),
				)), "nothing is deployed while paused, so neither must the status of the services change")
				expectPausedCondition(metav1.ConditionTrue, kcmv1.PausedReason)
			})
		})

		It("should resume the ClusterSummaries of a pause interrupted before its condition was persisted", func() {
			var summary *addoncontrollerv1beta1.ClusterSummary

			By("reconciling to create the Profile and a ClusterSummary for it", func() {
				reconcileServiceSet()
				summary = createClusterSummary("summary-"+serviceSet.Name, addoncontrollerv1beta1.ProfileKind, serviceSet.Name, nil)
			})

			By("leaving the Profile and the ClusterSummary paused, as an interrupted pause would", func() {
				prof := &addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
				prof.Annotations = map[string]string{addoncontrollerv1beta1.ProfilePausedAnnotation: "true"}
				Expect(cl.Update(ctx, prof)).To(Succeed())

				s := getClusterSummary(summary)
				s.Annotations = map[string]string{clusterapiv1.PausedAnnotation: "true"}
				Expect(cl.Update(ctx, s)).To(Succeed())

				expectPausedCondition(metav1.ConditionFalse, kcmv1.NotPausedReason)
			})

			By("reconciling the active ServiceSet", func() {
				reconcileServiceSet()

				prof := &addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
				Expect(prof.Annotations).NotTo(HaveKey(addoncontrollerv1beta1.ProfilePausedAnnotation))

				s := getClusterSummary(summary)
				Expect(s.Annotations).NotTo(HaveKey(clusterapiv1.PausedAnnotation))
				Expect(s.Annotations).To(HaveKey(sveltosRetriggerAnnotation))
			})
		})

		It("should retry resuming the ClusterSummaries after a resume that failed once the Profile was unpaused", func() {
			var summary *addoncontrollerv1beta1.ClusterSummary

			By("reconciling to create the Profile and a ClusterSummary for it", func() {
				reconcileServiceSet()
				summary = createClusterSummary("summary-"+serviceSet.Name, addoncontrollerv1beta1.ProfileKind, serviceSet.Name, nil)
			})

			By("leaving the state a failed resume leaves: Profile unpaused, resume pending, ClusterSummary paused", func() {
				prof := &addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
				prof.Annotations = map[string]string{resumePendingAnnotation: "true"}
				Expect(cl.Update(ctx, prof)).To(Succeed())

				s := getClusterSummary(summary)
				s.Annotations = map[string]string{clusterapiv1.PausedAnnotation: "true"}
				Expect(cl.Update(ctx, s)).To(Succeed())

				expectPausedCondition(metav1.ConditionFalse, kcmv1.NotPausedReason)
			})

			By("reconciling the active ServiceSet", func() {
				reconcileServiceSet()

				s := getClusterSummary(summary)
				Expect(s.Annotations).NotTo(HaveKey(clusterapiv1.PausedAnnotation))
				Expect(s.Annotations).To(HaveKey(sveltosRetriggerAnnotation))

				prof := &addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
				Expect(prof.Annotations).NotTo(HaveKey(resumePendingAnnotation))
			})
		})

		It("should resume only the ClusterSummaries being deleted", func() {
			const holdFinalizer = "test.k0rdent.mirantis.com/hold"
			paused := map[string]string{clusterapiv1.PausedAnnotation: "true"}
			live := createClusterSummary("live-"+serviceSet.Name, addoncontrollerv1beta1.ProfileKind, serviceSet.Name, paused)
			terminating := createClusterSummary("terminating-"+serviceSet.Name, addoncontrollerv1beta1.ProfileKind, serviceSet.Name, paused, holdFinalizer)
			Expect(cl.Delete(ctx, terminating)).To(Succeed())

			prof := &addoncontrollerv1beta1.Profile{Name: serviceSet.Name, Namespace: namespace.Name}
			Expect(resumeTerminatingClusterSummaries(ctx, cl, prof)).To(Succeed())

			Expect(getClusterSummary(live).Annotations).To(HaveKey(clusterapiv1.PausedAnnotation),
				"a live ClusterSummary must stay paused during the teardown")
			s := getClusterSummary(terminating)
			Expect(s.Annotations).NotTo(HaveKey(clusterapiv1.PausedAnnotation))
			Expect(s.Annotations).To(HaveKey(sveltosRetriggerAnnotation))
		})
	})

	Context("When ServiceSet is deleted with no Profile and empty service list", func() {
		It("should remove the finalizer and allow object deletion", func() {
			By("deleting the ServiceSet to trigger reconcileDelete", func() {
				Expect(cl.Delete(ctx, &serviceSet)).To(Succeed())
			})

			By("reconciling the deleted ServiceSet", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
			})

			By("verifying the ServiceSet is eventually deleted", func() {
				Eventually(func() bool {
					ss := &kcmv1.ServiceSet{}
					return apierrors.IsNotFound(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss))
				}).Should(BeTrue())
			})
		})
	})

	Context("When ServiceSet is deleted but has services in non-Deleting state", func() {
		It("should transition service states to Deleting and requeue", func() {
			now := metav1.Now()
			By("seeding a service status on the ServiceSet", func() {
				serviceSet.Status.Services = []kcmv1.ServiceState{
					{
						Name:                    "test-service",
						Type:                    kcmv1.ServiceTypeHelm,
						State:                   kcmv1.ServiceStateProvisioning,
						Template:                "test-template",
						LastStateTransitionTime: &now,
					},
				}
				Expect(cl.Status().Update(ctx, &serviceSet)).To(Succeed())
			})

			By("deleting the ServiceSet", func() {
				Expect(cl.Delete(ctx, &serviceSet)).To(Succeed())
			})

			By("reconciling the deleted ServiceSet", func() {
				result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
				// reconcileDelete returns immediately after updating statuses
				Expect(result.RequeueAfter).To(BeZero())
			})

			By("verifying services transitioned to Deleting state", func() {
				ss := &kcmv1.ServiceSet{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss)).To(Succeed())
				Expect(ss.Status.Services).To(HaveLen(1))
				Expect(ss.Status.Services[0].State).To(Equal(kcmv1.ServiceStateDeleting))
			})

			By("cleaning up: remove finalizer so AfterEach can delete the ServiceSet", func() {
				ss := &kcmv1.ServiceSet{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss)).To(Succeed())
				ss.Finalizers = nil
				Expect(cl.Update(ctx, ss)).To(Succeed())
			})
		})
	})

	Context("When ServiceSet is deleted with the orphan-services-on-delete annotation", func() {
		const sveltosProfileFinalizer = "profilefinalizer.projectsveltos.io"

		reconcileServiceSet := func() reconcile.Result {
			GinkgoHelper()
			result, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
			Expect(err).To(Succeed())
			return result
		}

		getProfile := func() *addoncontrollerv1beta1.Profile {
			GinkgoHelper()
			prof := &addoncontrollerv1beta1.Profile{}
			Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
			return prof
		}

		// holdProfile adds the sveltos finalizer to the Profile, so that its deletion
		// can be observed, and registers the release of everything it holds back.
		holdProfile := func() {
			GinkgoHelper()
			prof := getProfile()
			prof.Finalizers = append(prof.Finalizers, sveltosProfileFinalizer)
			Expect(cl.Update(ctx, prof)).To(Succeed())

			DeferCleanup(func() {
				p := &addoncontrollerv1beta1.Profile{}
				if err := cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), p); err == nil {
					p.Finalizers = nil
					Expect(cl.Update(ctx, p)).To(Succeed())
				}

				ss := &kcmv1.ServiceSet{}
				if err := cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss); err == nil {
					ss.Finalizers = nil
					Expect(cl.Update(ctx, ss)).To(Succeed())
				}
			})
		}

		// annotateAndDelete sets the given annotations on the ServiceSet, seeds a deployed
		// service in its status and deletes it.
		annotateAndDelete := func(annotations map[string]string) {
			GinkgoHelper()
			ss := &kcmv1.ServiceSet{}
			Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss)).To(Succeed())
			for k, v := range annotations {
				setAnnotation(ss, k, v)
			}
			Expect(cl.Update(ctx, ss)).To(Succeed())

			now := metav1.Now()
			ss.Status.Services = []kcmv1.ServiceState{{
				Name:                    "test-service",
				Type:                    kcmv1.ServiceTypeHelm,
				State:                   kcmv1.ServiceStateDeployed,
				Template:                "test-template",
				LastStateTransitionTime: &now,
			}}
			Expect(cl.Status().Update(ctx, ss)).To(Succeed())
			Expect(cl.Delete(ctx, ss)).To(Succeed())
		}

		expectServiceStates := func(state string) {
			GinkgoHelper()
			ss := &kcmv1.ServiceSet{}
			Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss)).To(Succeed())
			Expect(ss.Status.Services).To(HaveLen(1))
			Expect(ss.Status.Services[0].State).To(Equal(state))
		}

		BeforeEach(func() {
			stateManagementProvider.Status.Ready = true
			Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
		})

		It("should set LeavePolicies on the Profile and its ClusterSummaries before deleting the Profile", func() {
			var summary *addoncontrollerv1beta1.ClusterSummary

			By("reconciling to create the Profile and a ClusterSummary for it", func() {
				reconcileServiceSet()
				Expect(getProfile().Spec.StopMatchingBehavior).To(Equal(addoncontrollerv1beta1.WithdrawPolicies))
				summary = createClusterSummary("summary-"+serviceSet.Name, addoncontrollerv1beta1.ProfileKind, serviceSet.Name, nil)
				holdProfile()
			})

			By("deleting the ServiceSet with the annotation", func() {
				annotateAndDelete(map[string]string{kcmv1.ServiceSetOrphanServicesOnDeleteAnnotation: "true"})
			})

			By("first reconcile: the services are reported as being orphaned", func() {
				reconcileServiceSet()
				expectServiceStates(kcmv1.ServiceStateOrphaning)
			})

			By("second reconcile: LeavePolicies is set, and the Profile is kept until it is settled", func() {
				Expect(reconcileServiceSet().RequeueAfter).To(Equal(reconciler.requeueInterval))
				prof := getProfile()
				Expect(prof.DeletionTimestamp.IsZero()).To(BeTrue(),
					"the Profile must not be deleted in the reconcile that set LeavePolicies")
				Expect(prof.Spec.StopMatchingBehavior).To(Equal(addoncontrollerv1beta1.LeavePolicies))
				Expect(getClusterSummary(summary).Spec.ClusterProfileSpec.StopMatchingBehavior).
					To(Equal(addoncontrollerv1beta1.LeavePolicies))
			})

			By("setting the ClusterSummary back as sveltos might from a stale Profile", func() {
				s := getClusterSummary(summary)
				s.Spec.ClusterProfileSpec.StopMatchingBehavior = addoncontrollerv1beta1.WithdrawPolicies
				Expect(cl.Update(ctx, s)).To(Succeed())
			})

			By("third reconcile: the ClusterSummary is set again, and the Profile still kept", func() {
				Expect(reconcileServiceSet().RequeueAfter).To(Equal(reconciler.requeueInterval))
				Expect(getProfile().DeletionTimestamp.IsZero()).To(BeTrue())
				Expect(getClusterSummary(summary).Spec.ClusterProfileSpec.StopMatchingBehavior).
					To(Equal(addoncontrollerv1beta1.LeavePolicies))
			})

			By("fourth reconcile: everything leaves the services in place, so the Profile is deleted", func() {
				Expect(reconcileServiceSet().RequeueAfter).To(Equal(reconciler.requeueInterval))
				Expect(getProfile().DeletionTimestamp.IsZero()).To(BeFalse())
				expectServiceStates(kcmv1.ServiceStateOrphaning)
			})
		})

		It("should set LeavePolicies on the ClusterSummaries of a paused Profile before resuming them", func() {
			var summary *addoncontrollerv1beta1.ClusterSummary

			By("reconciling to create the Profile and a ClusterSummary for it", func() {
				reconcileServiceSet()
				summary = createClusterSummary("summary-"+serviceSet.Name, addoncontrollerv1beta1.ProfileKind, serviceSet.Name, nil)
				holdProfile()
			})

			By("pausing the ServiceSet", func() {
				ss := &kcmv1.ServiceSet{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), ss)).To(Succeed())
				setAnnotation(ss, kcmv1.ServiceSetPausedAnnotation, "true")
				Expect(cl.Update(ctx, ss)).To(Succeed())
				reconcileServiceSet()

				Expect(getProfile().Annotations).To(HaveKey(addoncontrollerv1beta1.ProfilePausedAnnotation))
				Expect(getClusterSummary(summary).Annotations).To(HaveKey(clusterapiv1.PausedAnnotation))
			})

			By("deleting the paused ServiceSet with the annotation", func() {
				annotateAndDelete(map[string]string{kcmv1.ServiceSetOrphanServicesOnDeleteAnnotation: "true"})
				reconcileServiceSet()
				expectServiceStates(kcmv1.ServiceStateOrphaning)
			})

			By("setting LeavePolicies while everything stays paused", func() {
				Expect(reconcileServiceSet().RequeueAfter).To(Equal(reconciler.requeueInterval))
				prof := getProfile()
				Expect(prof.DeletionTimestamp.IsZero()).To(BeTrue())
				Expect(prof.Annotations).To(HaveKey(addoncontrollerv1beta1.ProfilePausedAnnotation))
				Expect(prof.Spec.StopMatchingBehavior).To(Equal(addoncontrollerv1beta1.LeavePolicies))

				s := getClusterSummary(summary)
				Expect(s.Annotations).To(HaveKey(clusterapiv1.PausedAnnotation),
					"the ClusterSummary must stay paused: nothing gets deployed while LeavePolicies is set")
				Expect(s.Spec.ClusterProfileSpec.StopMatchingBehavior).To(Equal(addoncontrollerv1beta1.LeavePolicies))
			})

			By("deleting the Profile, still paused while live", func() {
				Expect(reconcileServiceSet().RequeueAfter).To(Equal(reconciler.requeueInterval))
				prof := getProfile()
				Expect(prof.DeletionTimestamp.IsZero()).To(BeFalse())
				Expect(prof.Annotations).To(HaveKey(addoncontrollerv1beta1.ProfilePausedAnnotation))
			})

			By("deleting the ClusterSummary as sveltos does for a deleted Profile", func() {
				s := getClusterSummary(summary)
				s.Finalizers = append(s.Finalizers, addoncontrollerv1beta1.ClusterSummaryFinalizer)
				Expect(cl.Update(ctx, s)).To(Succeed())
				Expect(cl.Delete(ctx, s)).To(Succeed())
			})

			By("resuming the terminating Profile and ClusterSummary, which leave the services in place", func() {
				Expect(reconcileServiceSet().RequeueAfter).To(Equal(reconciler.requeueInterval))
				Expect(getProfile().Annotations).NotTo(HaveKey(addoncontrollerv1beta1.ProfilePausedAnnotation))

				s := getClusterSummary(summary)
				Expect(s.Annotations).NotTo(HaveKey(clusterapiv1.PausedAnnotation))
				Expect(s.Spec.ClusterProfileSpec.StopMatchingBehavior).To(Equal(addoncontrollerv1beta1.LeavePolicies))
			})
		})

		It("should remove the services as usual when the annotation is not \"true\"", func() {
			var summary *addoncontrollerv1beta1.ClusterSummary

			By("reconciling to create the Profile and a ClusterSummary for it", func() {
				reconcileServiceSet()
				summary = createClusterSummary("summary-"+serviceSet.Name, addoncontrollerv1beta1.ProfileKind, serviceSet.Name, nil)
				holdProfile()
			})

			By("deleting the ServiceSet with the annotation set to another value", func() {
				annotateAndDelete(map[string]string{kcmv1.ServiceSetOrphanServicesOnDeleteAnnotation: "false"})
				reconcileServiceSet()
				expectServiceStates(kcmv1.ServiceStateDeleting)
			})

			By("deleting the Profile right away, leaving StopMatchingBehavior as it was", func() {
				Expect(reconcileServiceSet().RequeueAfter).To(Equal(reconciler.requeueInterval))
				prof := getProfile()
				Expect(prof.DeletionTimestamp.IsZero()).To(BeFalse())
				Expect(prof.Spec.StopMatchingBehavior).To(Equal(addoncontrollerv1beta1.WithdrawPolicies))
				Expect(getClusterSummary(summary).Spec.ClusterProfileSpec.StopMatchingBehavior).
					NotTo(Equal(addoncontrollerv1beta1.LeavePolicies))
			})
		})
	})

	Context("When Profile has MatchingClusterRefs and a ClusterSummary exists", func() {
		It("should successfully collect service statuses via collectServiceStatusesFromProfileOrClusterProfile", func() {
			By("making StateManagementProvider ready", func() {
				stateManagementProvider.Status.Ready = true
				Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
			})

			By("first reconcile to create the Profile", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
				prof := &addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
			})

			By("setting Profile.Status.MatchingClusterRefs to the CAPI cluster", func() {
				prof := &addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
				prof.Status.MatchingClusterRefs = []corev1.ObjectReference{
					{
						APIVersion: clusterapiv1.GroupVersion.String(),
						Kind:       "Cluster",
						Name:       clusterDeployment.Name,
						Namespace:  namespace.Name,
					},
				}
				Expect(cl.Status().Update(ctx, prof)).To(Succeed())
			})

			By("creating a ClusterSummary with the name computed by clusterops", func() {
				summaryName := clusterops.GetClusterSummaryName(
					addoncontrollerv1beta1.ProfileKind,
					serviceSet.Name,
					clusterDeployment.Name,
					false,
				)
				summary := &addoncontrollerv1beta1.ClusterSummary{
					Name:      summaryName,
					Namespace: namespace.Name,
					Spec: addoncontrollerv1beta1.ClusterSummarySpec{
						ClusterNamespace: namespace.Name,
						ClusterName:      clusterDeployment.Name,
						ClusterType:      libsveltosv1beta1.ClusterTypeCapi,
					},
				}
				Expect(cl.Create(ctx, summary)).To(Succeed())
				DeferCleanup(cl.Delete, summary)
			})

			By("second reconcile should succeed and collectServiceStatuses finds the ClusterSummary", func() {
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
			})
		})
	})

	Context("Profile owner references", func() {
		var profileSpec addoncontrollerv1beta1.Spec

		BeforeEach(func() {
			profileSpec = addoncontrollerv1beta1.Spec{
				SyncMode: addoncontrollerv1beta1.SyncModeContinuous,
			}
		})

		It("should set the controller owner reference on the Profile when no region is in play", func() {
			By("creating the Profile", func() {
				_, _, err := reconciler.createOrUpdateProfile(ctx, cl, &serviceSet, &profileSpec)
				Expect(err).To(Succeed())
				profile = addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &profile)).To(Succeed())
				DeferCleanup(func() {
					Expect(client.IgnoreNotFound(cl.Delete(ctx, &profile))).To(Succeed())
				})
				Expect(profile.OwnerReferences).To(HaveLen(1))
				Expect(profile.OwnerReferences[0]).To(SatisfyAll(
					HaveField("Kind", kcmv1.ServiceSetKind),
					HaveField("Name", serviceSet.Name),
					HaveField("UID", serviceSet.UID),
					HaveField("Controller", HaveValue(BeTrue())),
				))
			})

			By("updating the Profile", func() {
				updatedSpec := profileSpec
				updatedSpec.StopMatchingBehavior = addoncontrollerv1beta1.LeavePolicies
				_, _, err := reconciler.createOrUpdateProfile(ctx, cl, &serviceSet, &updatedSpec)
				Expect(err).To(Succeed())
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &profile)).To(Succeed())
				Expect(profile.Spec.StopMatchingBehavior).To(Equal(addoncontrollerv1beta1.LeavePolicies))
				Expect(profile.OwnerReferences).To(HaveLen(1))
			})
		})

		It("should not set owner references on the Profile when using a regional (non-management) client", func() {
			// Simulate a regional client by creating a separate client instance (even if it points
			// at the same API server); owner references are gated on the client being the exact
			// same object as the reconciler's client.
			rgnCl, err := client.New(config, client.Options{Scheme: scheme.Scheme})
			Expect(err).NotTo(HaveOccurred())

			By("creating the Profile", func() {
				_, _, err := reconciler.createOrUpdateProfile(ctx, rgnCl, &serviceSet, &profileSpec)
				Expect(err).To(Succeed())
				profile = addoncontrollerv1beta1.Profile{}
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &profile)).To(Succeed())
				DeferCleanup(func() {
					Expect(client.IgnoreNotFound(cl.Delete(ctx, &profile))).To(Succeed())
				})
				Expect(profile.OwnerReferences).To(BeEmpty())
			})

			By("updating the Profile", func() {
				updatedSpec := profileSpec
				updatedSpec.StopMatchingBehavior = addoncontrollerv1beta1.LeavePolicies
				_, _, err := reconciler.createOrUpdateProfile(ctx, rgnCl, &serviceSet, &updatedSpec)
				Expect(err).To(Succeed())
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), &profile)).To(Succeed())
				Expect(profile.Spec.StopMatchingBehavior).To(Equal(addoncontrollerv1beta1.LeavePolicies))
				Expect(profile.OwnerReferences).To(BeEmpty())
			})
		})
	})

	// Regression coverage for reviewer comment
	// https://github.com/k0rdent/kcm/pull/2891#discussion_r3596677308 — the
	// verifier must never promote a Provisioning service to Deployed when
	// the sveltos-side fingerprint has advanced past what we last confirmed
	// on cluster, because the healthy pods the verifier just observed may
	// be stale pre-rollout pods.
	Context("Verifier state decision — hash-gated promotion", func() {
		const (
			releaseName  = "verifier-hashgate"
			chartRepo    = "https://example.invalid/charts"
			chartVersion = "1.0.0"
			appVersion   = "1.0.0"
			specVersion  = "1.1.0"
		)
		valuesHash := []byte("values-hash-verifier-hashgate")

		// releaseNs is set per-It to the ServiceSet's own namespace so the
		// helper cleans up alongside the outer AfterEach. Envtest cannot
		// actually finish namespace teardown (no ns-lifecycle controller),
		// so reusing a shared release namespace would leak state across
		// test cases.
		var releaseNs string

		// prepareVerifierArtifacts wires up everything verifyServiceStates
		// needs: rules ConfigMap, healthy target Deployment, Profile with
		// MatchingClusterRefs, ClusterSummary with the release, and a
		// ClusterConfiguration owned by the Profile carrying the chart
		// entry. Returns the service hash the verifier will compute from
		// these artifacts — callers pre-seed LastDeployedHash to make the
		// hash match or mismatch as required by the test case.
		prepareVerifierArtifacts := func() string {
			releaseNs = namespace.Name

			By("targeting the reconciler at the ServiceSet's namespace for tier-1 rules", func() {
				reconciler.SystemNamespace = namespace.Name
			})

			By("creating a healthy Deployment labeled with the release name", func() {
				var replicas int32 = 1
				d := &appsv1.Deployment{
					Name:       releaseName,
					Namespace:  releaseNs,
					Generation: 1,
					Labels:     map[string]string{"release": releaseName},
					Spec: appsv1.DeploymentSpec{
						Replicas: &replicas,
						Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": releaseName}},
						Template: corev1.PodTemplateSpec{
							ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": releaseName}},
							Spec: corev1.PodSpec{
								Containers: []corev1.Container{{Name: "c", Image: "busybox"}},
							},
						},
					},
				}
				Expect(cl.Create(ctx, d)).To(Succeed())
				d.Status = appsv1.DeploymentStatus{
					ObservedGeneration: 1,
					Replicas:           1,
					ReadyReplicas:      1,
					UpdatedReplicas:    1,
				}
				Expect(cl.Status().Update(ctx, d)).To(Succeed())
				DeferCleanup(cl.Delete, d)
			})

			By("creating a namespace-global rules ConfigMap", func() {
				cm := &corev1.ConfigMap{
					Name:      "verifier-hashgate-rules",
					Namespace: namespace.Name,
					Labels:    map[string]string{healthRuleTargetLabel: healthRuleTargetGlobal},
					Data:      map[string]string{healthRuleConfigMapDataKey: testRulesYAML},
				}
				Expect(cl.Create(ctx, cm)).To(Succeed())
				DeferCleanup(cl.Delete, cm)
			})

			By("marking the StateManagementProvider ready and reconciling to create the Profile", func() {
				stateManagementProvider.Status.Ready = true
				Expect(cl.Status().Update(ctx, &stateManagementProvider)).To(Succeed())
				_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&serviceSet)})
				Expect(err).To(Succeed())
			})

			prof := &addoncontrollerv1beta1.Profile{}
			By("setting Profile.Status.MatchingClusterRefs and capturing its UID", func() {
				Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
				prof.Status.MatchingClusterRefs = []corev1.ObjectReference{
					{
						APIVersion: clusterapiv1.GroupVersion.String(),
						Kind:       "Cluster",
						Name:       clusterDeployment.Name,
						Namespace:  namespace.Name,
					},
				}
				Expect(cl.Status().Update(ctx, prof)).To(Succeed())
			})

			var expectedHash string
			By("creating a ClusterSummary with a HelmReleaseSummary for the release", func() {
				summaryName := clusterops.GetClusterSummaryName(
					addoncontrollerv1beta1.ProfileKind,
					serviceSet.Name,
					clusterDeployment.Name,
					false,
				)
				summary := &addoncontrollerv1beta1.ClusterSummary{
					Name:      summaryName,
					Namespace: namespace.Name,
					Spec: addoncontrollerv1beta1.ClusterSummarySpec{
						ClusterNamespace: namespace.Name,
						ClusterName:      clusterDeployment.Name,
						ClusterType:      libsveltosv1beta1.ClusterTypeCapi,
					},
				}
				Expect(cl.Create(ctx, summary)).To(Succeed())
				summary.Status.HelmReleaseSummaries = []addoncontrollerv1beta1.HelmChartSummary{
					{
						ReleaseName:      releaseName,
						ReleaseNamespace: releaseNs,
						Status:           addoncontrollerv1beta1.HelmChartStatusManaging,
						ValuesHash:       valuesHash,
						ChartName:        releaseName,
					},
				}
				Expect(cl.Status().Update(ctx, summary)).To(Succeed())
				DeferCleanup(cl.Delete, summary)

				now := metav1.NewTime(reconciler.timeFunc())
				chart := &addoncontrollerv1beta1.Chart{
					RepoURL:         chartRepo,
					ReleaseName:     releaseName,
					Namespace:       releaseNs,
					ChartVersion:    chartVersion,
					AppVersion:      appVersion,
					LastAppliedTime: &now,
				}
				expectedHash = computeServiceHash(&summary.Status.HelmReleaseSummaries[0], chart)
				Expect(expectedHash).ToNot(BeEmpty())
			})

			By("creating a ClusterConfiguration owned by the Profile with the chart entry", func() {
				cc := &addoncontrollerv1beta1.ClusterConfiguration{
					Name:      "cc-" + serviceSet.Name,
					Namespace: namespace.Name,
					OwnerReferences: []metav1.OwnerReference{{
						APIVersion: addoncontrollerv1beta1.GroupVersion.String(),
						Kind:       addoncontrollerv1beta1.ProfileKind,
						Name:       prof.Name,
						UID:        prof.UID,
					}},
				}
				Expect(cl.Create(ctx, cc)).To(Succeed())
				now := metav1.NewTime(reconciler.timeFunc())
				cc.Status.ProfileResources = []addoncontrollerv1beta1.ProfileResource{
					{
						ProfileName: serviceSet.Name,
						Features: []addoncontrollerv1beta1.Feature{
							{
								FeatureID: libsveltosv1beta1.FeatureHelm,
								Charts: []addoncontrollerv1beta1.Chart{
									{
										RepoURL:         chartRepo,
										ReleaseName:     releaseName,
										Namespace:       releaseNs,
										ChartVersion:    chartVersion,
										AppVersion:      appVersion,
										LastAppliedTime: &now,
									},
								},
							},
						},
					},
				}
				Expect(cl.Status().Update(ctx, cc)).To(Succeed())
				DeferCleanup(cl.Delete, cc)
			})

			By("creating the CAPI kubeconfig Secret that resolveChildClient reads", func() {
				// resolveChildClient always dereferences the "<cluster>-kubeconfig"
				// Secret on rgnClient (which in this test is the envtest apiserver).
				// Point the child kubeconfig back at the same apiserver so
				// DefaultClientFactory builds a working client — collapsing all
				// three logical clusters (mgmt / regional / child) onto one
				// envtest is the standard shape for this test suite.
				kc := &corev1.Secret{
					Name:      clusterDeployment.Name + "-kubeconfig",
					Namespace: namespace.Name,
					Data:      map[string][]byte{"value": kubeconfigForRestConfig(config)},
				}
				Expect(cl.Create(ctx, kc)).To(Succeed())
				DeferCleanup(cl.Delete, kc)
			})

			return expectedHash
		}

		// seedServiceStatus prepares the in-memory ServiceSet with a Helm
		// service in the given state, so verifyServiceStates has a target
		// to iterate. Spec.Services carries the "next intended version"
		// used by the stamp block.
		seedServiceStatus := func(state, lastDeployedHash, currentVersion string) {
			serviceSet.Spec.Services = []kcmv1.ServiceWithValues{{
				Name:      releaseName,
				Namespace: releaseNs,
				Version:   specVersion,
			}}
			curVer := currentVersion
			serviceSet.Status.Services = []kcmv1.ServiceState{{
				Type:             kcmv1.ServiceTypeHelm,
				Name:             releaseName,
				Namespace:        releaseNs,
				State:            state,
				LastDeployedHash: lastDeployedHash,
				Version:          curVer,
			}}
		}

		It("Case A: promotes on hash match (unrelated apply demoted us)", func() {
			expectedHash := prepareVerifierArtifacts()
			// Sveltos-side hash equals what we last confirmed → the pods
			// the verifier sees ARE the confirmed version → safe to
			// promote back from the aggregate-demoted Provisioning.
			seedServiceStatus(kcmv1.ServiceStateProvisioning, expectedHash, "1.0.0")

			pendingStamp, err := reconciler.verifyServiceStates(ctx, cl, &serviceSet, nil)
			Expect(err).To(Succeed())
			Expect(pendingStamp).To(BeFalse(), "hash already stamped — no requeue needed")

			svc := serviceSet.Status.Services[0]
			Expect(svc.State).To(Equal(kcmv1.ServiceStateDeployed), "should promote to Deployed on hash match")
			Expect(svc.LastDeployedHash).To(Equal(expectedHash), "hash unchanged")
			Expect(svc.Version).To(Equal("1.0.0"), "version unchanged — no stamp on hash match")
		})

		It("Case B: does NOT promote when hash advanced (our real apply in progress)", func() {
			_ = prepareVerifierArtifacts()
			// Sveltos-side hash has moved past what we last confirmed →
			// sveltos is applying a new version of THIS service. The
			// healthy pods the verifier just observed could be stale
			// previous-version pods. Refuse to promote.
			staleHash := "sha256:previous-confirmed-hash"
			seedServiceStatus(kcmv1.ServiceStateProvisioning, staleHash, "1.0.0")

			pendingStamp, err := reconciler.verifyServiceStates(ctx, cl, &serviceSet, nil)
			Expect(err).To(Succeed())
			Expect(pendingStamp).To(BeFalse(), "service stays Provisioning; pendingStamp only fires on Deployed with empty hash")

			svc := serviceSet.Status.Services[0]
			Expect(svc.State).To(Equal(kcmv1.ServiceStateProvisioning), "must stay Provisioning when hash advanced")
			Expect(svc.LastDeployedHash).To(Equal(staleHash), "hash must NOT advance without sveltos-side confirmation")
			Expect(svc.Version).To(Equal("1.0.0"), "version must not advance to spec value prematurely")
		})

		It("Case C: stamps hash+version when both sveltos and verifier agree on new hash", func() {
			expectedHash := prepareVerifierArtifacts()
			// Sveltos already says Deployed, verifier confirms healthy,
			// hash has advanced since last confirmed. This is the "both
			// authoritative signals agree" intersection — safe to record
			// the new version as landed.
			staleHash := "sha256:previous-confirmed-hash"
			seedServiceStatus(kcmv1.ServiceStateDeployed, staleHash, "1.0.0")

			pendingStamp, err := reconciler.verifyServiceStates(ctx, cl, &serviceSet, nil)
			Expect(err).To(Succeed())
			Expect(pendingStamp).To(BeFalse(), "stamp fired this round — no requeue needed")

			svc := serviceSet.Status.Services[0]
			Expect(svc.State).To(Equal(kcmv1.ServiceStateDeployed), "both agreed → stays Deployed")
			Expect(svc.LastDeployedHash).To(Equal(expectedHash), "hash advances to sveltos-side fingerprint")
			Expect(svc.Version).To(Equal(specVersion), "version stamps to Spec.Services[i].Version")
		})

		// setHelmCharts puts the release's chart into the Profile spec and the
		// ClusterSummary spec, as sveltos would have copied it.
		setHelmCharts := func(profileChartVersion, summaryChartVersion string) []addoncontrollerv1beta1.HelmChart {
			chart := func(v string) []addoncontrollerv1beta1.HelmChart {
				return []addoncontrollerv1beta1.HelmChart{{
					RepositoryURL:    chartRepo,
					RepositoryName:   "repo",
					ReleaseName:      releaseName,
					ReleaseNamespace: releaseNs,
					ChartName:        releaseName,
					ChartVersion:     v,
				}}
			}

			prof := &addoncontrollerv1beta1.Profile{}
			Expect(cl.Get(ctx, client.ObjectKeyFromObject(&serviceSet), prof)).To(Succeed())
			prof.Spec.HelmCharts = chart(profileChartVersion)
			Expect(cl.Update(ctx, prof)).To(Succeed())

			summary := &addoncontrollerv1beta1.ClusterSummary{}
			Expect(cl.Get(ctx, client.ObjectKey{
				Namespace: namespace.Name,
				Name: clusterops.GetClusterSummaryName(
					addoncontrollerv1beta1.ProfileKind, serviceSet.Name, clusterDeployment.Name, false,
				),
			}, summary)).To(Succeed())
			summary.Spec.ClusterProfileSpec.HelmCharts = chart(summaryChartVersion)
			Expect(cl.Update(ctx, summary)).To(Succeed())
			// As ensureProfile builds it: defaulted like the stored Profile.
			return prof.Spec.HelmCharts
		}

		It("Case D: stamps version when spec moved but the rendered release did not (KSM-207)", func() {
			expectedHash := prepareVerifierArtifacts()
			desired := setHelmCharts(chartVersion, chartVersion)
			// The new spec version renders the same release, so the hash
			// stays at what was last confirmed. Without a stamp the service
			// lags its spec forever and holds its dependents.
			seedServiceStatus(kcmv1.ServiceStateDeployed, expectedHash, "1.0.0")

			_, err := reconciler.verifyServiceStates(ctx, cl, &serviceSet, desired)
			Expect(err).To(Succeed())

			svc := serviceSet.Status.Services[0]
			Expect(svc.State).To(Equal(kcmv1.ServiceStateDeployed))
			Expect(svc.LastDeployedHash).To(Equal(expectedHash))
			Expect(svc.Version).To(Equal(specVersion), "version must catch up with spec")
		})

		It("Case E: does NOT stamp an unchanged hash while the ClusterSummary lags the Profile", func() {
			expectedHash := prepareVerifierArtifacts()
			// Sveltos has not copied the new chart into the ClusterSummary
			// yet: its Deployed and its hash describe the previous spec.
			desired := setHelmCharts("2.0.0", chartVersion)
			seedServiceStatus(kcmv1.ServiceStateDeployed, expectedHash, "1.0.0")

			_, err := reconciler.verifyServiceStates(ctx, cl, &serviceSet, desired)
			Expect(err).To(Succeed())

			svc := serviceSet.Status.Services[0]
			Expect(svc.Version).To(Equal("1.0.0"), "version must wait until sveltos has the current spec")
		})

		It("Case F: does NOT stamp an unchanged hash while the previous release is still deployed", func() {
			expectedHash := prepareVerifierArtifacts()
			// Both specs ask for the new chart, but the ClusterConfiguration
			// still records the old one: the Deployed verdict is stale.
			desired := setHelmCharts("2.0.0", "2.0.0")
			seedServiceStatus(kcmv1.ServiceStateDeployed, expectedHash, "1.0.0")

			_, err := reconciler.verifyServiceStates(ctx, cl, &serviceSet, desired)
			Expect(err).To(Succeed())

			svc := serviceSet.Status.Services[0]
			Expect(svc.Version).To(Equal("1.0.0"), "version must wait until the new release is deployed")
		})

		It("Case G: does NOT stamp when the cached Profile still has the previous chart", func() {
			expectedHash := prepareVerifierArtifacts()
			// Right after ensureProfile the cache can still serve the old
			// Profile, matching the old ClusterSummary and release (ksm 504).
			old := setHelmCharts(chartVersion, chartVersion)
			desired := slices.Clone(old)
			desired[0].ChartVersion = "2.0.0"
			seedServiceStatus(kcmv1.ServiceStateDeployed, expectedHash, "1.0.0")

			_, err := reconciler.verifyServiceStates(ctx, cl, &serviceSet, desired)
			Expect(err).To(Succeed())

			svc := serviceSet.Status.Services[0]
			Expect(svc.Version).To(Equal("1.0.0"), "version must wait for the chart just written to the Profile")
		})

		It("Case H: stamps version from the sveltos verdict when the child cluster rejects the verifier", func() {
			expectedHash := prepareVerifierArtifacts()
			desired := setHelmCharts(chartVersion, chartVersion)
			seedServiceStatus(kcmv1.ServiceStateDeployed, expectedHash, "1.0.0")

			By("rewriting the child kubeconfig with a token the apiserver rejects", func() {
				kc := &corev1.Secret{}
				Expect(cl.Get(ctx, client.ObjectKey{Namespace: namespace.Name, Name: clusterDeployment.Name + "-kubeconfig"}, kc)).To(Succeed())
				bad := rest.CopyConfig(config)
				bad.CertData, bad.KeyData, bad.BearerToken = nil, nil, "rejected"
				kc.Data["value"] = kubeconfigForRestConfig(bad)
				Expect(cl.Update(ctx, kc)).To(Succeed())
			})

			_, err := reconciler.verifyServiceStates(ctx, cl, &serviceSet, desired)
			Expect(err).To(MatchError(ContainSubstring("verify service")))

			svc := serviceSet.Status.Services[0]
			Expect(svc.State).To(Equal(kcmv1.ServiceStateDeployed))
			Expect(svc.Version).To(Equal(specVersion), "version must not wait for a verdict the verifier cannot render")
			Expect(svc.LastDeployedHash).To(Equal(expectedHash), "hash must be stamped with the version")
		})

		It("Case I: a fallback stamp does not let the next spec bump ride on a stale hash", func() {
			expectedHash := prepareVerifierArtifacts()
			desired := setHelmCharts(chartVersion, chartVersion)
			// The last confirmed hash predates the deployed release.
			seedServiceStatus(kcmv1.ServiceStateDeployed, "stale", "1.0.0")

			kc := &corev1.Secret{}
			kcKey := client.ObjectKey{Namespace: namespace.Name, Name: clusterDeployment.Name + "-kubeconfig"}
			By("stamping through the fallback while the child cluster rejects the verifier", func() {
				Expect(cl.Get(ctx, kcKey, kc)).To(Succeed())
				bad := rest.CopyConfig(config)
				bad.CertData, bad.KeyData, bad.BearerToken = nil, nil, "rejected"
				kc.Data["value"] = kubeconfigForRestConfig(bad)
				Expect(cl.Update(ctx, kc)).To(Succeed())

				_, err := reconciler.verifyServiceStates(ctx, cl, &serviceSet, desired)
				Expect(err).To(HaveOccurred())
				Expect(serviceSet.Status.Services[0].Version).To(Equal(specVersion))
				Expect(serviceSet.Status.Services[0].LastDeployedHash).To(Equal(expectedHash))
			})

			By("bumping the spec again with the verifier back", func() {
				Expect(cl.Get(ctx, kcKey, kc)).To(Succeed())
				kc.Data["value"] = kubeconfigForRestConfig(config)
				Expect(cl.Update(ctx, kc)).To(Succeed())
				serviceSet.Spec.Services[0].Version = "3.0.0"
				desired[0].ChartVersion = "2.0.0"
			})

			_, err := reconciler.verifyServiceStates(ctx, cl, &serviceSet, desired)
			Expect(err).To(Succeed())

			svc := serviceSet.Status.Services[0]
			Expect(svc.Version).To(Equal(specVersion), "version must wait until the new release is deployed")
		})
	})
})

func prepareStateManagementProvider() kcmv1.StateManagementProvider {
	return kcmv1.StateManagementProvider{
		GenerateName: "state-management-provider-",
		Spec: kcmv1.StateManagementProviderSpec{
			Selector: &metav1.LabelSelector{
				MatchLabels: testLabel,
			},
			Adapter: kcmv1.ResourceReference{
				APIVersion: adapterAPIVersion,
				Kind:       adapterKind,
				Name:       adapterName,
				Namespace:  adapterNamespace,
				ReadinessRule: `self.status.availableReplicas == self.status.replicas &&
self.status.availableReplicas == self.status.updatedReplicas &&
self.status.availableReplicas == self.status.readyReplicas`,
			},
			Provisioner: []kcmv1.ResourceReference{
				{
					APIVersion: provisionerAPIVersion,
					Kind:       provisionerKind,
					Name:       provisionerName,
					Namespace:  provisionerNamespace,
					ReadinessRule: `self.status.availableReplicas == self.status.replicas &&
self.status.availableReplicas == self.status.updatedReplicas &&
self.status.availableReplicas == self.status.readyReplicas`,
				},
			},
			ProvisionerCRDs: []kcmv1.ProvisionerCRD{
				{
					Group:   provisionerCRDGroup,
					Version: "v1",
					Resources: []string{
						provisionerCRDResource,
					},
				},
			},
		},
	}
}

func prepareServiceSet(namespace, providerName, clusterName string) kcmv1.ServiceSet {
	return kcmv1.ServiceSet{
		GenerateName: "service-set-",
		Namespace:    namespace,
		Labels:       testLabel,
		Finalizers:   []string{kcmv1.ServiceSetFinalizer},
		Spec: kcmv1.ServiceSetSpec{
			Cluster: clusterName,
			Provider: kcmv1.StateManagementProviderConfig{
				Name: providerName,
			},
		},
	}
}

func prepareCredential(namespace string) kcmv1.Credential {
	return kcmv1.Credential{
		GenerateName: "test-credential-aws-",
		Namespace:    namespace,
		Spec: kcmv1.CredentialSpec{
			IdentityRef: &corev1.ObjectReference{
				APIVersion: "infrastructure.cluster.x-k8s.io/v1beta2",
				Kind:       "AWSClusterStaticIdentity",
				Name:       "foo",
			},
		},
	}
}

func prepareClusterDeployment(namespace, credentialName string) kcmv1.ClusterDeployment {
	return kcmv1.ClusterDeployment{
		GenerateName: "cluster-deployment-",
		Namespace:    namespace,
		Spec: kcmv1.ClusterDeploymentSpec{
			Template:   "sample-template",
			Credential: credentialName,
			Config: &apiextv1.JSON{
				Raw: []byte(`{"foo":"bar"}`),
			},
		},
	}
}

func prepareCAPICluster(name, namespace string) clusterapiv1.Cluster {
	return clusterapiv1.Cluster{
		Name:      name,
		Namespace: namespace,
		Spec:      clusterapiv1.ClusterSpec{Paused: new(false)},
	}
}

// kubeconfigForRestConfig synthesises a kubeconfig YAML pointing at the
// given rest.Config. Used by verifier tests to seed the CAPI
// "<cluster>-kubeconfig" Secret that resolveChildClient reads —
// pointing back at the same envtest apiserver so DefaultClientFactory
// builds a working "child" client that queries the same fake used by
// the mgmt path.
func kubeconfigForRestConfig(cfg *rest.Config) []byte {
	const ctxName = "envtest"
	apiCfg := clientcmdapi.NewConfig()
	apiCfg.Clusters[ctxName] = &clientcmdapi.Cluster{
		Server:                   cfg.Host,
		CertificateAuthorityData: cfg.CAData,
		InsecureSkipTLSVerify:    cfg.Insecure,
	}
	apiCfg.AuthInfos[ctxName] = &clientcmdapi.AuthInfo{
		ClientCertificateData: cfg.CertData,
		ClientKeyData:         cfg.KeyData,
		Token:                 cfg.BearerToken,
	}
	apiCfg.Contexts[ctxName] = &clientcmdapi.Context{
		Cluster:  ctxName,
		AuthInfo: ctxName,
	}
	apiCfg.CurrentContext = ctxName
	out, err := clientcmd.Write(*apiCfg)
	if err != nil {
		panic(fmt.Errorf("serialize kubeconfig: %w", err))
	}
	return out
}
