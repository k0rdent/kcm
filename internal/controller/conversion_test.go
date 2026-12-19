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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
)

var _ = Describe("MultiClusterService conversion", func() {
	const name = "conversion-mcs"

	AfterEach(func() {
		mcs := &kcmv2.MultiClusterService{Name: name}
		Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, mcs))).To(Succeed())
	})

	It("should serve a v1beta2 object as v1beta1 with the provider config", func() {
		mcs := &kcmv2.MultiClusterService{
			Name: name,
			Spec: kcmv2.MultiClusterServiceSpec{
				ServiceSpec: kcmv2.ServiceSpec{
					Provider: kcmv1.StateManagementProviderConfig{
						Config: &apiextv1.JSON{Raw: []byte(`{"priority":50}`)},
					},
				},
			},
		}
		Expect(k8sClient.Create(ctx, mcs)).To(Succeed())

		legacy := new(kcmv1.MultiClusterService)
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: name}, legacy)).To(Succeed())
		Expect(legacy.Spec.ServiceSpec.Provider.Config).NotTo(BeNil())
		Expect(legacy.Spec.ServiceSpec.Provider.Config.Raw).To(MatchJSON(`{"priority":50}`))
		// A config written through v1beta2 is not unfolded, and the v1beta1 defaults only apply on writes.
		Expect(legacy.Spec.ServiceSpec.Priority).To(BeZero()) //nolint:staticcheck // the deprecated field is under test
	})

	It("should store a v1beta1 object with only the CRD defaults without a provider config", func() {
		legacy := &kcmv1.MultiClusterService{Name: name}
		Expect(k8sClient.Create(ctx, legacy)).To(Succeed())

		mcs := new(kcmv2.MultiClusterService)
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: name}, mcs)).To(Succeed())
		Expect(mcs.Spec.ServiceSpec.Provider.Config).To(BeNil())
	})

	It("should fold the deprecated field of a v1beta1 object into the provider config", func() {
		legacy := &kcmv1.MultiClusterService{
			Name: name,
			Spec: kcmv1.MultiClusterServiceSpec{
				ServiceSpec: kcmv1.ServiceSpec{Priority: 50}, //nolint:staticcheck // the folding of the deprecated field is under test
			},
		}
		Expect(k8sClient.Create(ctx, legacy)).To(Succeed())

		mcs := new(kcmv2.MultiClusterService)
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: name}, mcs)).To(Succeed())
		Expect(mcs.Spec.ServiceSpec.Provider.Config).NotTo(BeNil())
		Expect(mcs.Spec.ServiceSpec.Provider.Config.Raw).To(MatchJSON(`{"priority":50}`))

		By("serving the field back through v1beta1")
		Expect(k8sClient.Get(ctx, client.ObjectKey{Name: name}, legacy)).To(Succeed())
		Expect(legacy.Spec.ServiceSpec.Priority).To(BeEquivalentTo(50)) //nolint:staticcheck // the deprecated field is under test
		Expect(legacy.Spec.ServiceSpec.Provider.Config).To(BeNil())
	})
})

var _ = Describe("ClusterDeployment conversion", func() {
	// The defaulter fills the config from the template; that mutation must leave the
	// deprecated field to conversion, which folds it.
	It("should default a v1beta1 object and fold its deprecated field", func() {
		template := ensureClusterTemplate(metav1.NamespaceDefault, "conversion-chart")
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(template), template)).To(Succeed())
		template.Status.Config = &apiextv1.JSON{Raw: []byte(`{"foo":"bar"}`)}
		template.Status.Valid = true
		Expect(k8sClient.Status().Update(ctx, template)).To(Succeed())
		Eventually(func(g Gomega) {
			g.Expect(mgrClient.Get(ctx, client.ObjectKeyFromObject(template), template)).To(Succeed())
			g.Expect(template.Status.Config).NotTo(BeNil())
		}).Should(Succeed())

		legacy := &kcmv1.ClusterDeployment{
			Name: "conversion-cd", Namespace: metav1.NamespaceDefault,
			Spec: kcmv1.ClusterDeploymentSpec{
				Template:    template.Name,
				ServiceSpec: kcmv1.ServiceSpec{Priority: 50}, //nolint:staticcheck // the folding of the deprecated field is under test
			},
		}
		Expect(k8sClient.Create(ctx, legacy)).To(Succeed())
		DeferCleanup(func() {
			Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, legacy))).To(Succeed())
		})
		Expect(legacy.Spec.DryRun).To(BeTrue())
		Expect(legacy.Spec.Config).NotTo(BeNil())
		Expect(legacy.Spec.Config.Raw).To(MatchJSON(`{"foo":"bar"}`))

		stored := new(kcmv2.ClusterDeployment)
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(legacy), stored)).To(Succeed())
		Expect(stored.Spec.ServiceSpec.Provider.Config).NotTo(BeNil())
		Expect(stored.Spec.ServiceSpec.Provider.Config.Raw).To(MatchJSON(`{"priority":50}`))
	})
})
