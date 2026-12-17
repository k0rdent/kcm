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

package e2e

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	sourcev1 "github.com/fluxcd/source-controller/api/v1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	addoncontrollerv1beta1 "github.com/projectsveltos/addon-controller/api/v1beta1"
	"github.com/projectsveltos/addon-controller/lib/clusterops"
	corev1 "k8s.io/api/core/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clusterapiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
	"github.com/K0rdent/kcm/internal/serviceset"
	kubeutil "github.com/K0rdent/kcm/internal/util/kube"
	"github.com/K0rdent/kcm/test/e2e/clusterdeployment"
	"github.com/K0rdent/kcm/test/e2e/config"
	"github.com/K0rdent/kcm/test/e2e/credential"
	"github.com/K0rdent/kcm/test/e2e/flux"
	"github.com/K0rdent/kcm/test/e2e/kubeclient"
	"github.com/K0rdent/kcm/test/e2e/logs"
	"github.com/K0rdent/kcm/test/e2e/multiclusterservice"
	"github.com/K0rdent/kcm/test/e2e/templates"
)

const (
	helmRepositoryName = "k0rdent-catalog"
	templateChainName  = "ingress-nginx"
	nginxChartName     = "ingress-nginx"
	nginxServiceName   = "managed-ingress-nginx"
	validatorTimeout   = 30 * time.Minute
	validatorPoll      = 10 * time.Second

	// The MultiClusterService release lands in the same cluster as the per-cluster
	// one from the ClusterDeployment, so it needs its own namespace and IngressClass:
	// IngressClass is cluster-scoped and has a fixed name, every other cluster-scoped
	// object the chart renders is release-prefixed.
	mcsServiceNamespace = "nginx-mcs"
	mcsServiceValues    = `ingress-nginx:
  controller:
    ingressClassResource:
      name: nginx-mcs
      controllerValue: k8s.io/ingress-nginx-mcs
`
	mcsServiceValuesUpdated = mcsServiceValues + `    metrics:
      enabled: true
`
)

var _ = Describe("Functional e2e tests", Label("provider:cloud", "provider:docker"), Ordered, ContinueOnFailure, func() {
	var (
		clusterName       string
		clusterDeleteFunc func() error

		helmRepositorySpec   sourcev1.HelmRepositorySpec
		serviceTemplateSpecs []kcmv1.ServiceTemplateSpec
		supportedTemplates   []kcmv1.SupportedTemplate
	)

	nginxVersions := []string{"4.11.3", "4.11.5", "4.12.3", "4.13.0"}
	multiClusterServiceTemplate := fmt.Sprintf("%s-%s", nginxChartName, strings.ReplaceAll(nginxVersions[len(nginxVersions)-1], ".", "-"))

	BeforeAll(func() {
		By("Creating kube client")
		kc = kubeclient.NewFromLocal(kubeutil.DefaultSystemNamespace)

		var err error
		clusterTemplates, err = templates.GetSortedClusterTemplates(context.Background(), kc.CrClient, kubeutil.DefaultSystemNamespace)
		Expect(err).NotTo(HaveOccurred())

		By("Providing cluster identity and credentials")
		credential.Apply("", "docker")

		helmRepositorySpec = sourcev1.HelmRepositorySpec{
			Type: "oci",
			URL:  "oci://ghcr.io/k0rdent/catalog/charts",
		}

		serviceTemplateSpecs = make([]kcmv1.ServiceTemplateSpec, 0, len(nginxVersions))
		supportedTemplates = make([]kcmv1.SupportedTemplate, 0, len(nginxVersions))

		for i := range nginxVersions {
			name := fmt.Sprintf("%s-%s", nginxChartName, strings.ReplaceAll(nginxVersions[i], ".", "-"))

			st := kcmv1.SupportedTemplate{
				Name: name,
			}

			if i == len(nginxVersions)-1 {
				supportedTemplates = append(supportedTemplates, st)
				continue
			}

			nextName := fmt.Sprintf("%s-%s", nginxChartName, strings.ReplaceAll(nginxVersions[i+1], ".", "-"))
			st.AvailableUpgrades = append(st.AvailableUpgrades, kcmv1.AvailableUpgrade{
				Name:    nextName,
				Version: nginxVersions[i+1],
			})

			if i == 0 && len(nginxVersions) > 2 {
				skipName := fmt.Sprintf("%s-%s", nginxChartName, strings.ReplaceAll(nginxVersions[i+2], ".", "-"))
				st.AvailableUpgrades = append(st.AvailableUpgrades, kcmv1.AvailableUpgrade{
					Name:    skipName,
					Version: nginxVersions[i+2],
				})
			}

			supportedTemplates = append(supportedTemplates, st)
		}

		for _, v := range nginxVersions {
			serviceTemplateSpecs = append(serviceTemplateSpecs, kcmv1.ServiceTemplateSpec{
				Helm: &kcmv1.HelmSpec{
					ChartSpec: &sourcev1.HelmChartSpec{
						Chart: nginxChartName,
						SourceRef: sourcev1.LocalHelmChartSourceReference{
							Kind: sourcev1.HelmRepositoryKind,
							Name: helmRepositoryName,
						},
						Version: v,
					},
				},
			})
		}

		By("creating HelmRepository and ServiceTemplate")
		flux.CreateHelmRepository(context.Background(), kc.CrClient, kubeutil.DefaultSystemNamespace, helmRepositoryName, helmRepositorySpec)
		for _, serviceTemplateSpec := range serviceTemplateSpecs {
			serviceTemplateName := fmt.Sprintf("%s-%s", serviceTemplateSpec.Helm.ChartSpec.Chart, strings.ReplaceAll(serviceTemplateSpec.Helm.ChartSpec.Version, ".", "-"))
			templates.CreateServiceTemplate(context.Background(), kc.CrClient, kubeutil.DefaultSystemNamespace, serviceTemplateName, serviceTemplateSpec)
		}
		templates.CreateTemplateChain(context.Background(), kc.CrClient, kubeutil.DefaultSystemNamespace, templateChainName, kcmv1.TemplateChainSpec{
			SupportedTemplates: supportedTemplates,
		})
	})

	AfterEach(func() {
		if clusterDeleteFunc != nil {
			err := clusterDeleteFunc()
			clusterDeleteFunc = nil
			Expect(err).NotTo(HaveOccurred(), "failed to delete cluster")
		}

		waitForSveltosResourcesDeleted(context.Background(), kc, clusterName)
	})

	AfterAll(func() {
		if CurrentSpecReport().Failed() && cleanup() {
			By("Collecting the support bundle from the management cluster")
			logs.SupportBundle(kc, "")
		}

		if cleanup() {
			By("Deleting resources")
			if clusterDeleteFunc != nil {
				err := clusterDeleteFunc()
				Expect(err).NotTo(HaveOccurred())
			}
		}
	})

	for i, cfg := range config.Config[config.TestingProviderDocker] {
		It("MultiCluster services no longer match", func() {
			const (
				multiClusterServiceName       = "test-multicluster"
				multiClusterServiceMatchLabel = "k0rdent.mirantis.com/test-cluster-name"
			)

			defer GinkgoRecover()
			ctx := context.Background()
			cfg.SetDefaults(clusterTemplates, config.TestingProviderDocker)

			By(fmt.Sprintf("Testing configuration:\n%s\n", cfg.String()))
			clusterName = clusterdeployment.GenerateUniqueClusterName(fmt.Sprintf("docker-%d", i))

			sd, deleteFn := createAndWaitCluster(ctx, kc, clusterName)
			clusterDeleteFunc = deleteFn

			mcs := multiclusterservice.BuildMultiClusterService(sd, multiClusterServiceTemplate, mcsServiceNamespace, multiClusterServiceMatchLabel, multiClusterServiceName)
			mcs.Spec.ServiceSpec.Services[0].Values = mcsServiceValues
			multiclusterservice.CreateMultiClusterService(ctx, kc.CrClient, mcs)
			multiclusterservice.ValidateMultiClusterService(ctx, kc, multiClusterServiceName, 1)

			updateClusterDeploymentLabel(ctx, kc.CrClient, sd, multiClusterServiceMatchLabel, "not-matched")
			multiclusterservice.ValidateMultiClusterService(ctx, kc, multiClusterServiceName, 0)

			multiclusterservice.DeleteMultiClusterService(ctx, kc.CrClient, mcs)
			Expect(clusterDeleteFunc()).Error().NotTo(HaveOccurred(), "failed to delete cluster")
			clusterDeleteFunc = nil
		})

		It("Pause service deployment", func() {
			defer GinkgoRecover()
			ctx := context.Background()
			cfg.SetDefaults(clusterTemplates, config.TestingProviderDocker)

			By(fmt.Sprintf("Testing configuration:\n%s\n", cfg.String()))

			clusterName = clusterdeployment.GenerateUniqueClusterName(fmt.Sprintf("docker-%d", i))

			sd, deleteFn := createAndWaitCluster(ctx, kc, clusterName)
			clusterDeleteFunc = deleteFn

			serviceSetKey := crclient.ObjectKeyFromObject(sd)
			waitForServiceDeployments(ctx, kc, serviceSetKey, sd.Spec.ServiceSpec.Services, nil)

			// The values of the service come from a ConfigMap: changing it while
			// paused leaves the Profile spec as it is, which only references the
			// ConfigMap, so it is the ClusterSummary pause alone that must hold
			// back the redeployment it would otherwise trigger. Changing the
			// template exercises the Profile pause.
			By("Taking the values of the service from a ConfigMap")
			valuesConfigMap := &corev1.ConfigMap{
				Name: clusterName + "-pause-values", Namespace: sd.Namespace,
				Data: map[string]string{"values.yaml": pauseTestValues("before-pause")},
			}
			Expect(kc.CrClient.Create(ctx, valuesConfigMap)).To(Succeed())
			DeferCleanup(func() {
				Expect(crclient.IgnoreNotFound(kc.CrClient.Delete(context.Background(), valuesConfigMap))).To(Succeed())
			})
			priorHashes := serviceDeployedHashes(ctx, kc, serviceSetKey, sd.Spec.ServiceSpec.Services)
			Eventually(func() error {
				if err := kc.CrClient.Get(ctx, serviceSetKey, sd); err != nil {
					return err
				}
				for i := range sd.Spec.ServiceSpec.Services {
					if sd.Spec.ServiceSpec.Services[i].Name == nginxServiceName {
						sd.Spec.ServiceSpec.Services[i].ValuesFrom = []kcmv1.ValuesFrom{{Kind: "ConfigMap", Name: valuesConfigMap.Name}}
					}
				}
				return kc.CrClient.Update(ctx, sd)
			}, 1*time.Minute, 10*time.Second).Should(Succeed())
			waitForServiceDeployments(ctx, kc, serviceSetKey, sd.Spec.ServiceSpec.Services, priorHashes)

			releaseNamespace := ""
			for _, svc := range sd.Spec.ServiceSpec.Services {
				if svc.Name == nginxServiceName {
					releaseNamespace = svc.Namespace
				}
			}
			Expect(releaseNamespace).NotTo(BeEmpty())
			childClient := kc.NewFromCluster(ctx, releaseNamespace, clusterName)
			pausedRevision, err := helmReleaseRevision(ctx, childClient, releaseNamespace, nginxServiceName)
			Expect(err).NotTo(HaveOccurred())
			priorHashes = serviceDeployedHashes(ctx, kc, serviceSetKey, sd.Spec.ServiceSpec.Services)

			By("Pausing the services of the ClusterDeployment")
			setClusterDeploymentServicesReconciliation(ctx, sd, kcmv1.ServicesReconciliationPaused)
			Eventually(func() error {
				return checkServicesReconciliation(ctx, sd, kcmv1.ServicesReconciliationPaused)
			}, 5*time.Minute, 10*time.Second).Should(Succeed())

			By("Changing the values ConfigMap and the template of the service while paused")
			Eventually(func() error {
				if err := kc.CrClient.Get(ctx, crclient.ObjectKeyFromObject(valuesConfigMap), valuesConfigMap); err != nil {
					return err
				}
				valuesConfigMap.Data = map[string]string{"values.yaml": pauseTestValues("while-paused")}
				return kc.CrClient.Update(ctx, valuesConfigMap)
			}, 1*time.Minute, 10*time.Second).Should(Succeed())
			updateClusterDeploymentTemplate(ctx, sd, nginxVersions[2])
			Eventually(func() error {
				ss := &kcmv1.ServiceSet{}
				if err := kc.CrClient.Get(ctx, serviceSetKey, ss); err != nil {
					return err
				}
				for _, svc := range ss.Spec.Services {
					if svc.Name == nginxServiceName && !strings.HasSuffix(svc.Template, strings.ReplaceAll(nginxVersions[2], ".", "-")) {
						return fmt.Errorf("ServiceSet %s does not carry the updated template yet: %s", serviceSetKey, svc.Template)
					}
				}
				return nil
			}, 5*time.Minute, 10*time.Second).Should(Succeed(), "spec changes must still reach the paused ServiceSet")

			// The ServiceSet status is not collected while paused, so whether
			// anything was rolled out is read from the workload cluster.
			Consistently(func() error {
				if err := checkServicesReconciliation(ctx, sd, kcmv1.ServicesReconciliationPaused); err != nil {
					return err
				}
				revision, err := helmReleaseRevision(ctx, childClient, releaseNamespace, nginxServiceName)
				if err != nil {
					return err
				}
				if revision != pausedRevision {
					return fmt.Errorf("Helm release %s/%s was redeployed while paused: revision %d, was %d",
						releaseNamespace, nginxServiceName, revision, pausedRevision)
				}
				return nil
			}, 3*time.Minute, 15*time.Second).Should(Succeed(), "nothing must be rolled out while paused")

			By("Resuming the services of the ClusterDeployment")
			setClusterDeploymentServicesReconciliation(ctx, sd, kcmv1.ServicesReconciliationActive)
			Eventually(func() error {
				return checkServicesReconciliation(ctx, sd, kcmv1.ServicesReconciliationActive)
			}, 5*time.Minute, 10*time.Second).Should(Succeed())
			waitForServiceDeployments(ctx, kc, serviceSetKey, sd.Spec.ServiceSpec.Services, priorHashes)
			Eventually(func() error {
				revision, err := helmReleaseRevision(ctx, childClient, releaseNamespace, nginxServiceName)
				if err != nil {
					return err
				}
				if revision <= pausedRevision {
					return fmt.Errorf("Helm release %s/%s still at revision %d", releaseNamespace, nginxServiceName, revision)
				}
				return nil
			}, 10*time.Minute, 10*time.Second).Should(Succeed(), "what was held back must be rolled out on resume")

			Expect(clusterDeleteFunc()).Error().NotTo(HaveOccurred(), "failed to delete cluster")
			clusterDeleteFunc = nil
		})

		// TODO sveltos currently doesn't update the status of the helmReleaseSummaries when
		// a deployed helm release is updated to be invalid
		XIt("Invalid multicluster service test", func() {
			const (
				multiClusterServiceName       = "test-multicluster"
				multiClusterServiceMatchLabel = "k0rdent.mirantis.com/test-cluster-name"
			)

			defer GinkgoRecover()
			ctx := context.Background()
			cfg.SetDefaults(clusterTemplates, config.TestingProviderDocker)

			By(fmt.Sprintf("Testing configuration:\n%s\n", cfg.String()))
			clusterName = clusterdeployment.GenerateUniqueClusterName(fmt.Sprintf("docker-%d", i))
			sd, deleteFn := createAndWaitCluster(ctx, kc, clusterName)

			clusterDeleteFunc = deleteFn

			mcs := multiclusterservice.BuildMultiClusterService(sd, multiClusterServiceTemplate, mcsServiceNamespace, multiClusterServiceMatchLabel, multiClusterServiceName)
			mcs.Spec.ServiceSpec.Services[0].Values = mcsServiceValues
			mcsServiceSpec := mcs.Spec.ServiceSpec
			mcs.Spec.ServiceSpec = kcmv2.ServiceSpec{}
			multiclusterservice.CreateMultiClusterService(ctx, kc.CrClient, mcs)

			Eventually(func() error {
				Expect(kc.CrClient.Get(ctx, crclient.ObjectKeyFromObject(mcs), mcs)).NotTo(HaveOccurred(), "failed to fetch MulticlusterService")
				mcs.Spec.ServiceSpec = mcsServiceSpec
				return kc.CrClient.Update(ctx, mcs)
			}).WithTimeout(10 * time.Minute).WithPolling(10 * time.Second).Should(Succeed())

			multiclusterservice.ValidateMultiClusterService(ctx, kc, multiClusterServiceName, 1)

			serviceSetObjectKey := serviceset.ObjectKey(kubeutil.DefaultSystemNamespace, sd, mcs)
			waitForServiceDeployments(ctx, kc, serviceSetObjectKey, mcs.Spec.ServiceSpec.Services, nil)
			validateClusterProfile(ctx, serviceSetObjectKey, mcs.Spec.ServiceSpec, kc)

			Eventually(func() error {
				Expect(kc.CrClient.Get(ctx, crclient.ObjectKeyFromObject(mcs), mcs)).NotTo(HaveOccurred(), "failed to fetch MulticlusterService")
				mcs.Spec.ServiceSpec.Services[0].Values = "invalid, abcd, not valid, not valid"
				Expect(kc.CrClient.Update(ctx, mcs)).NotTo(HaveOccurred())
				return nil
			}).WithTimeout(1 * time.Minute).WithPolling(10 * time.Second).Should(Succeed())

			// TODO validate that the service set service in question is now marked as failed
		})

		It("Valid multicluster service test", func() {
			const (
				multiClusterServiceName       = "test-multicluster"
				multiClusterServiceMatchLabel = "k0rdent.mirantis.com/test-cluster-name"
			)

			defer GinkgoRecover()
			ctx := context.Background()
			cfg.SetDefaults(clusterTemplates, config.TestingProviderDocker)

			By(fmt.Sprintf("Testing configuration:\n%s\n", cfg.String()))
			clusterName = clusterdeployment.GenerateUniqueClusterName(fmt.Sprintf("docker-%d", i))

			sd, deleteFn := createAndWaitCluster(ctx, kc, clusterName)
			waitForServiceDeployments(ctx, kc, crclient.ObjectKeyFromObject(sd), sd.Spec.ServiceSpec.Services, nil)
			clusterDeleteFunc = deleteFn

			mcs := multiclusterservice.BuildMultiClusterService(sd, multiClusterServiceTemplate, mcsServiceNamespace, multiClusterServiceMatchLabel, multiClusterServiceName)
			mcs.Spec.ServiceSpec.Services[0].Values = mcsServiceValues
			mcsServiceSpec := mcs.Spec.ServiceSpec
			mcs.Spec.ServiceSpec = kcmv2.ServiceSpec{}
			multiclusterservice.CreateMultiClusterService(ctx, kc.CrClient, mcs)

			Eventually(func() error {
				Expect(kc.CrClient.Get(ctx, crclient.ObjectKeyFromObject(mcs), mcs)).NotTo(HaveOccurred(), "failed to fetch MulticlusterService")
				mcs.Spec.ServiceSpec = mcsServiceSpec
				return kc.CrClient.Update(ctx, mcs)
			}).WithTimeout(10 * time.Minute).WithPolling(10 * time.Second).Should(Succeed())

			serviceSetObjectKey := serviceset.ObjectKey(kubeutil.DefaultSystemNamespace, sd, mcs)
			waitForServiceSetTransition(ctx, kc, serviceSetObjectKey, mcs.Spec.ServiceSpec.Services)
			multiclusterservice.ValidateMultiClusterService(ctx, kc, multiClusterServiceName, 1)
			validateClusterProfile(ctx, serviceSetObjectKey, mcs.Spec.ServiceSpec, kc)

			// The service name does not change across the values update, so a plain
			// Deployed check is already satisfied by the release from before it.
			priorHashes := serviceDeployedHashes(ctx, kc, serviceSetObjectKey, mcs.Spec.ServiceSpec.Services)

			Eventually(func() error {
				Expect(kc.CrClient.Get(ctx, crclient.ObjectKeyFromObject(mcs), mcs)).NotTo(HaveOccurred(), "failed to fetch MulticlusterService")
				mcs.Spec.ServiceSpec.Services[0].Values = mcsServiceValuesUpdated
				Expect(kc.CrClient.Update(ctx, mcs)).NotTo(HaveOccurred())
				return nil
			}).WithTimeout(1 * time.Minute).WithPolling(10 * time.Second).Should(Succeed())

			waitForServiceDeployments(ctx, kc, serviceSetObjectKey, mcs.Spec.ServiceSpec.Services, priorHashes)
			validateClusterProfile(ctx, serviceSetObjectKey, mcs.Spec.ServiceSpec, kc)

			multiclusterservice.DeleteMultiClusterService(ctx, kc.CrClient, mcs)
			Expect(clusterDeleteFunc()).Error().NotTo(HaveOccurred(), "failed to delete cluster")
			clusterDeleteFunc = nil
		})
	}
})

func waitForServiceSetTransition(
	ctx context.Context,
	kc *kubeclient.KubeClient,
	key crclient.ObjectKey,
	expectedServices []kcmv1.Service,
) {
	serviceSet := &kcmv1.ServiceSet{}
	Eventually(func() error {
		if err := kc.CrClient.Get(ctx, key, serviceSet); err != nil {
			return fmt.Errorf("failed to get ServiceSet %s: %w", key, err)
		}
		trackedNames := make(map[string]struct{}, len(serviceSet.Status.Services))
		for _, s := range serviceSet.Status.Services {
			trackedNames[s.Name] = struct{}{}
		}
		for _, svc := range expectedServices {
			if _, ok := trackedNames[svc.Name]; !ok {
				return fmt.Errorf("service %q not yet tracked in ServiceSet %s", svc.Name, key)
			}
		}
		if !serviceSet.Status.Deployed {
			return fmt.Errorf("ServiceSet %s services tracked but not yet Deployed=true", key)
		}
		return nil
	}).WithTimeout(10 * time.Minute).WithPolling(10 * time.Second).Should(Succeed())
}

func validateClusterProfile(ctx context.Context, key crclient.ObjectKey, spec kcmv2.ServiceSpec, kc *kubeclient.KubeClient) {
	profile := new(addoncontrollerv1beta1.Profile)
	Eventually(func() error {
		Expect(kc.CrClient.Get(ctx, key, profile)).Error().NotTo(HaveOccurred(), "failed to fetch Profile")
		return validateProfileSpec(ctx, profile.Spec, spec, kc)
	}).WithTimeout(20 * time.Minute).WithPolling(10 * time.Second).Should(Succeed())
}

func validateProfileSpec(ctx context.Context, profileSpec addoncontrollerv1beta1.Spec, serviceSpec kcmv2.ServiceSpec, kc *kubeclient.KubeClient) error {
	serviceTemplatesToCharts := make(map[string]string)
	for _, svc := range serviceSpec.Services {
		svcTemplate := &kcmv1.ServiceTemplate{}
		if err := kc.CrClient.Get(ctx, crclient.ObjectKey{Namespace: kubeutil.DefaultSystemNamespace, Name: svc.Template}, svcTemplate); err != nil {
			return err
		}
		if svcTemplate.HelmChartSpec() != nil {
			serviceTemplatesToCharts[svc.Template] = svcTemplate.HelmChartSpec().Chart
		}
	}

	allFound := false
	for _, helmChart := range profileSpec.HelmCharts {
		for _, svc := range serviceSpec.Services {
			if serviceTemplatesToCharts[svc.Template] == helmChart.ChartName {
				if helmChart.Values == svc.Values {
					allFound = true
				}
				break
			}
		}
	}
	if !allFound {
		return fmt.Errorf("failed to validate profile")
	}
	return nil
}

// createAndWaitCluster centralizes cluster creation, waiting for deploy and returns the created ClusterDeployment + delete function.
func createAndWaitCluster(ctx context.Context, kc *kubeclient.KubeClient, clusterName string) (*kcmv2.ClusterDeployment, func() error) {
	dockerTemplates := templates.FindLatestTemplatesWithType(
		clusterTemplates,
		templates.TemplateDockerCluster,
		1,
	)
	Expect(dockerTemplates).NotTo(BeEmpty(), "expected at least one Docker template")
	clusterTemplate := dockerTemplates[0]

	templateBy(templates.TemplateDockerCluster, fmt.Sprintf("Creating ClusterDeployment %s with template %s", clusterName, clusterTemplate))
	sd := clusterdeployment.Generate(templates.TemplateDockerCluster, clusterName, clusterTemplate)
	sd.Spec.ServiceSpec.Services[0].TemplateChain = templateChainName

	deleteClusterFn := clusterdeployment.Create(ctx, kc.CrClient, sd)

	deleteFn := func() error {
		By(fmt.Sprintf("Deleting ClusterDeployment %s", clusterName))
		Expect(deleteClusterFn()).NotTo(HaveOccurred(), "failed to delete cluster")

		By(fmt.Sprintf("Verifying ClusterDeployment %s deletion", clusterName))
		validator := clusterdeployment.NewProviderValidator(templates.TemplateDockerCluster, clusterName, clusterdeployment.ValidationActionDelete)
		Eventually(func() error { return validator.Validate(ctx, kc) }, 30*time.Minute, 10*time.Second).Should(Succeed())
		return nil
	}

	templateBy(templates.TemplateDockerCluster, "Waiting for infrastructure to deploy successfully")
	deployValidator := clusterdeployment.NewProviderValidator(templates.TemplateDockerCluster, clusterName, clusterdeployment.ValidationActionDeploy)
	Eventually(func() error { return deployValidator.Validate(ctx, kc) }, 30*time.Minute, 10*time.Second).Should(Succeed())

	return sd, deleteFn
}

// updateClusterDeploymentTemplate updates the template for a service inside a ClusterDeployment.
func updateClusterDeploymentTemplate(ctx context.Context, sd *kcmv2.ClusterDeployment, version string) {
	Eventually(func() error {
		Expect(kc.CrClient.Get(ctx, crclient.ObjectKeyFromObject(sd), sd)).NotTo(HaveOccurred(), "failed to fetch ServiceDeployment")

		newTemplate := fmt.Sprintf("%s-%s", nginxChartName, strings.ReplaceAll(version, ".", "-"))
		for i, service := range sd.Spec.ServiceSpec.Services {
			if service.Name == nginxServiceName {
				sd.Spec.ServiceSpec.Services[i].Template = newTemplate
			}
		}

		By(fmt.Sprintf("Update service to:%s\n", newTemplate))
		err := kc.CrClient.Update(ctx, sd)
		if err != nil {
			logs.WarnErrorf(err, "failed to update ClusterDeployment")
		}
		return err
	}, 1*time.Minute, 10*time.Second).Should(Succeed())
}

// setClusterDeploymentServicesReconciliation sets the reconciliation of the services of the given ClusterDeployment.
func setClusterDeploymentServicesReconciliation(ctx context.Context, cd *kcmv2.ClusterDeployment, reconciliation kcmv1.ServicesReconciliation) {
	GinkgoHelper()
	Eventually(func() error {
		if err := kc.CrClient.Get(ctx, crclient.ObjectKeyFromObject(cd), cd); err != nil {
			return err
		}
		cd.Spec.ServiceSpec.Reconciliation = reconciliation
		return kc.CrClient.Update(ctx, cd)
	}, 1*time.Minute, 10*time.Second).Should(Succeed())
}

// pauseTestValues returns Helm values for the ingress-nginx service that differ by marker
// only, through an annotation of the controller pods, so that changing the marker upgrades
// the release.
func pauseTestValues(marker string) string {
	return fmt.Sprintf(`ingress-nginx:
  controller:
    podAnnotations:
      k0rdent.mirantis.com/e2e-pause: %q
`, marker)
}

// helmReleaseRevision returns the latest revision of the given Helm release on the cluster
// of the given client, read from the release secrets Helm keeps for each revision.
func helmReleaseRevision(ctx context.Context, cl *kubeclient.KubeClient, namespace, release string) (int, error) {
	secrets, err := cl.Client.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{
		LabelSelector: "owner=helm,name=" + release,
	})
	if err != nil {
		return 0, fmt.Errorf("failed to list the secrets of Helm release %s/%s: %w", namespace, release, err)
	}

	latest := 0
	for _, secret := range secrets.Items {
		revision, err := strconv.Atoi(secret.Labels["version"])
		if err != nil {
			return 0, fmt.Errorf("invalid revision of Helm release secret %s/%s: %w", namespace, secret.Name, err)
		}
		latest = max(latest, revision)
	}
	if latest == 0 {
		return 0, fmt.Errorf("no revision found for Helm release %s/%s", namespace, release)
	}
	return latest, nil
}

// checkServicesReconciliation checks that the services of the given ClusterDeployment are
// paused, or active, at every level: the ServiceSet, its sveltos Profile and ClusterSummaries,
// and the ClusterDeployment itself.
func checkServicesReconciliation(ctx context.Context, cd *kcmv2.ClusterDeployment, want kcmv1.ServicesReconciliation) error {
	key := crclient.ObjectKeyFromObject(cd)
	paused := want == kcmv1.ServicesReconciliationPaused

	serviceSet := &kcmv1.ServiceSet{}
	if err := kc.CrClient.Get(ctx, key, serviceSet); err != nil {
		return err
	}
	if apimeta.IsStatusConditionTrue(serviceSet.Status.Conditions, kcmv1.PausedCondition) != paused {
		return fmt.Errorf("ServiceSet %s: Paused condition is not %t", key, paused)
	}

	profile := &addoncontrollerv1beta1.Profile{}
	if err := kc.CrClient.Get(ctx, key, profile); err != nil {
		return err
	}
	if _, ok := profile.Annotations[addoncontrollerv1beta1.ProfilePausedAnnotation]; ok != paused {
		return fmt.Errorf("Profile %s: paused annotation present is %t, expected %t", key, ok, paused)
	}

	summaries := &addoncontrollerv1beta1.ClusterSummaryList{}
	if err := kc.CrClient.List(ctx, summaries, crclient.InNamespace(key.Namespace),
		crclient.MatchingLabels{clusterops.ProfileLabelName: key.Name}); err != nil {
		return err
	}
	if len(summaries.Items) == 0 {
		return fmt.Errorf("no ClusterSummary found for Profile %s", key)
	}
	for _, summary := range summaries.Items {
		if _, ok := summary.Annotations[clusterapiv1.PausedAnnotation]; ok != paused {
			return fmt.Errorf("ClusterSummary %s: paused annotation present is %t, expected %t", crclient.ObjectKeyFromObject(&summary), ok, paused)
		}
	}

	current := &kcmv2.ClusterDeployment{}
	if err := kc.CrClient.Get(ctx, key, current); err != nil {
		return err
	}
	if apimeta.IsStatusConditionTrue(current.Status.Conditions, kcmv1.ServicesPausedCondition) != paused {
		return fmt.Errorf("ClusterDeployment %s: ServicesPaused condition is not %t", key, paused)
	}
	return nil
}

// updateClusterDeploymentLabel sets the given label value on the given ClusterDeployment.
func updateClusterDeploymentLabel(ctx context.Context, cl crclient.Client, cd *kcmv2.ClusterDeployment, label, value string) {
	toUpdate := kcmv2.ClusterDeployment{}
	Expect(cl.Get(ctx, crclient.ObjectKeyFromObject(cd), &toUpdate)).NotTo(HaveOccurred())
	if toUpdate.Labels == nil {
		toUpdate.Labels = map[string]string{}
	}
	toUpdate.Labels[label] = value
	clusterdeployment.Update(ctx, cl, &toUpdate)
}

// serviceDeployedHashes snapshots the LastDeployedHash of the given services so a
// later wait can tell a redeployment apart from the release it replaced. It waits
// until the ServiceSet tracks every expected service: one missing from the snapshot
// leaves the later wait with nothing to compare against, and the release being
// replaced satisfies it again.
func serviceDeployedHashes(
	ctx context.Context,
	kc *kubeclient.KubeClient,
	key crclient.ObjectKey,
	services []kcmv1.Service,
) map[string]string {
	hashes := make(map[string]string, len(services))
	Eventually(func() error {
		serviceSet := &kcmv1.ServiceSet{}
		if err := kc.CrClient.Get(ctx, key, serviceSet); err != nil {
			return fmt.Errorf("could not get ServiceSet %s: %w", key, err)
		}

		stateMap := make(map[string]kcmv1.ServiceState, len(serviceSet.Status.Services))
		for _, ss := range serviceSet.Status.Services {
			stateMap[ss.Name] = ss
		}

		clear(hashes)
		for _, service := range services {
			serviceState, ok := stateMap[service.Name]
			if !ok {
				logs.Printf("Service %s is not tracked in ServiceSet %s yet", service.Name, key)
				return fmt.Errorf("service %s is not tracked in ServiceSet %s yet", service.Name, key)
			}
			hashes[service.Name] = serviceState.LastDeployedHash
		}

		return nil
	}, 10*time.Minute, 10*time.Second).Should(Succeed())

	return hashes
}

// waitForServiceDeployments waits until every expected service is Deployed in the
// ServiceSet identified by key. The key matters: a ClusterDeployment's own services
// live in a ServiceSet named after it, the ones a MultiClusterService contributes
// live in a separate ServiceSet, and asking the wrong one finds no service at all.
//
// priorHashes, when given, holds the LastDeployedHash each service was at before the
// change being waited on. A service then has to report a different, non-empty hash to
// count as deployed: without that, an update that keeps the service name would be
// satisfied by the state left behind by the release it is replacing.
func waitForServiceDeployments(
	ctx context.Context,
	kc *kubeclient.KubeClient,
	key crclient.ObjectKey,
	services []kcmv1.Service,
	priorHashes map[string]string,
) {
	Eventually(func() error {
		serviceSet := &kcmv1.ServiceSet{}
		if err := kc.CrClient.Get(ctx, key, serviceSet); err != nil {
			return fmt.Errorf("could not get ServiceSet %s: %w", key, err)
		}

		stateMap := make(map[string]kcmv1.ServiceState, len(serviceSet.Status.Services))
		for _, ss := range serviceSet.Status.Services {
			stateMap[ss.Name] = ss
		}

		for _, service := range services {
			// A service absent from the status is not yet tracked, which is a
			// state to wait out, not to pass over: skipping it silently lets a
			// ServiceSet that never learns about the service report success.
			serviceState, ok := stateMap[service.Name]
			if !ok {
				logs.Printf("Service %s is not tracked in ServiceSet %s yet", service.Name, key)
				return fmt.Errorf("service %s is not tracked in ServiceSet %s yet", service.Name, key)
			}

			if serviceState.State != kcmv1.ServiceStateDeployed {
				logs.Printf("Service %s in %s state: %s", service.Name, serviceState.State, serviceState.FailureMessage)
				return fmt.Errorf("service %s in %s state: %s", service.Name, serviceState.State, serviceState.FailureMessage)
			}

			if prior, waited := priorHashes[service.Name]; waited {
				if serviceState.LastDeployedHash == "" || serviceState.LastDeployedHash == prior {
					logs.Printf("Service %s still at the pre-update hash %q", service.Name, prior)
					return fmt.Errorf("service %s still at the pre-update hash %q", service.Name, prior)
				}
			}

			logs.Printf("Service %s is deployed", service.Name)
		}

		return nil
	}, 10*time.Minute, 10*time.Second).Should(Succeed())
}

func waitForSveltosResourcesDeleted(ctx context.Context, kc *kubeclient.KubeClient, clusterName string) {
	GinkgoHelper()
	Eventually(func() error {
		ssList := &kcmv1.ServiceSetList{}
		By(fmt.Sprintf("List servicesets for cluster:%s\n", clusterName))
		if err := kc.CrClient.List(ctx, ssList, crclient.InNamespace(kc.Namespace),
			crclient.MatchingLabels{kubeutil.DefaultStateManagementProviderSelectorKey: kubeutil.DefaultStateManagementProviderSelectorValue}); err != nil {
			return err
		}
		if len(ssList.Items) > 0 {
			return fmt.Errorf("found %d ServiceSet CR(s) for cluster %q", len(ssList.Items), clusterName)
		}

		By(fmt.Sprintf("List profile for cluster:%s\n", clusterName))
		profileList := &addoncontrollerv1beta1.ProfileList{}
		if err := kc.CrClient.List(ctx, profileList, crclient.InNamespace(kc.Namespace), crclient.MatchingLabels{kcmv1.KCMManagedLabelKey: kcmv1.KCMManagedLabelValue}); err != nil {
			return err
		}
		if len(profileList.Items) > 0 {
			return fmt.Errorf("found %d Profile CR(s) for cluster %q", len(profileList.Items), clusterName)
		}

		By(fmt.Sprintf("List ClusterSummaries for cluster:%s\n", clusterName))
		clusterSummaryList := &addoncontrollerv1beta1.ClusterSummaryList{}
		if err := kc.CrClient.List(ctx, clusterSummaryList, crclient.InNamespace(kc.Namespace)); err != nil {
			return err
		}
		if len(clusterSummaryList.Items) > 0 {
			return fmt.Errorf("found %d ClusterSummary CR(s) for cluster %q", len(clusterSummaryList.Items), clusterName)
		}

		return nil
	}, 10*time.Minute, 15*time.Second).Should(Succeed())
}
