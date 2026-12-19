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
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	helmcontrollerv2 "github.com/fluxcd/helm-controller/api/v2"
	fluxmeta "github.com/fluxcd/pkg/apis/meta"
	fluxconditions "github.com/fluxcd/pkg/runtime/conditions"
	sourcev1 "github.com/fluxcd/source-controller/api/v1"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	apiserverv1 "k8s.io/apiserver/pkg/apis/apiserver/v1"
	auditv1 "k8s.io/apiserver/pkg/apis/audit/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	clusterapiv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
	ctrl "sigs.k8s.io/controller-runtime"
	crclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/yaml"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
	"github.com/K0rdent/kcm/internal/controller/rbac"
	"github.com/K0rdent/kcm/internal/helm"
	conditionsutil "github.com/K0rdent/kcm/internal/util/conditions"
	kubeutil "github.com/K0rdent/kcm/internal/util/kube"
	testscheme "github.com/K0rdent/kcm/test/scheme"
)

const (
	kubernetesVersion = "v1.35.1"
	testFinalizer     = "kcm.cluster.k0sproject.io/test-finalizer"

	// Global certificate secret names
	k0sURLCertSecretName   = "test-k0s-url-cert"
	registryCertSecretName = "test-registry-cert"

	// Region configuration
	regionName               = "test-region-cld"
	regionalKubeconfigSecret = "test-regional-kubeconfig"
	regionalKubeconfigKey    = "value"

	// ClusterAuthentication configuration
	clAuthCASecretName = "test-cluster-auth-ca-cert"
	clAuthCASecretKey  = "data"

	// DataSource configuration
	dataSourceName                = "test-data-source"
	dataSourceAuthSecretName      = "test-data-source-auth"
	dataSourceSecretUsernameKey   = "username"
	dataSourceSecretUsernameValue = "user1"
	dataSourceSecretPasswordKey   = "password"
	dataSourceSecretPasswordValue = "123456"
	dataSourceCASecretName        = "test-data-source-ca-cert"
	dataSourceCASecretKey         = "data"

	// ClusterDataSource status references
	cdsCASecretName             = "test-cds-ca-secret"
	cdsKineDataSourceSecretName = "test-kine-datasource-secret"
)

var (
	clusterTemplate = &kcmv1.ClusterTemplate{}

	k0sURLCertSecretData   = map[string][]byte{"data": []byte("test-k0s-url-cert-data")}
	registryCertSecretData = map[string][]byte{"data": []byte("test-registry-cert-data")}

	authConfiguration = &kcmv1.ClusterAuthenticationSpec{
		AuthenticationConfiguration: kcmv1.AuthenticationConfiguration{
			JWT: []apiserverv1.JWTAuthenticator{
				{
					Issuer: apiserverv1.Issuer{
						URL:       "https://issuer.example.com",
						Audiences: []string{"example-audience"},
					},
				},
			},
		},
	}
	anonAuthConfiguration = &kcmv1.ClusterAuthenticationSpec{
		AuthenticationConfiguration: kcmv1.AuthenticationConfiguration{
			JWT: []apiserverv1.JWTAuthenticator{
				{
					Issuer: apiserverv1.Issuer{
						URL:       "https://issuer.example.com",
						Audiences: []string{"example-audience"},
					},
				},
			},
			Anonymous: &apiserverv1.AnonymousAuthConfig{
				Enabled: true,
			},
		},
	}
	invalidAuthConfiguration = &kcmv1.ClusterAuthenticationSpec{
		AuthenticationConfiguration: kcmv1.AuthenticationConfiguration{
			JWT: []apiserverv1.JWTAuthenticator{
				{
					Issuer: apiserverv1.Issuer{
						URL: "123",
					},
				},
			},
		},
	}
	clAuthCASecretData = []byte("test-cluster-auth-ca-cert-data")

	dataSourceCASecretData = []byte("test-data-source-ca-cert-data")
	dataSourceEndpoints    = []string{"postgres-db1.example.com:5432"}
)

// customAuditPolicy returns a custom audit policy with specific rules for use in tests.
func customAuditPolicy() *kcmv1.ClusterAuditPolicySpec {
	return &kcmv1.ClusterAuditPolicySpec{
		Policy: kcmv1.Policy{
			Rules: []auditv1.PolicyRule{
				{
					Level: auditv1.LevelMetadata,
					Resources: []auditv1.GroupResources{
						{
							Group:     "",
							Resources: []string{"secrets", "configmaps"},
						},
					},
				},
				{
					Level: auditv1.LevelRequestResponse,
					Verbs: []string{"create", "update", "delete"},
				},
				{
					Level: auditv1.LevelNone,
					Users: []string{"system:kube-proxy"},
				},
			},
		},
	}
}

type fakeHelmActor struct{}

func (*fakeHelmActor) DownloadChartFromArtifact(_ context.Context, _ *fluxmeta.Artifact) (*chart.Chart, error) {
	return &chart.Chart{
		Metadata: &chart.Metadata{
			APIVersion: "v2",
			Version:    "0.1.0",
			Name:       "test-cluster-chart",
		},
	}, nil
}

func (*fakeHelmActor) InitializeConfiguration(_ *kcmv2.ClusterDeployment, _ action.DebugLog) (*action.Configuration, error) {
	return &action.Configuration{}, nil
}

func (*fakeHelmActor) EnsureReleaseWithValues(_ context.Context, _ *action.Configuration, _ *chart.Chart, _ *kcmv2.ClusterDeployment) error {
	return nil
}

// cldTestCase holds parameters for a single ClusterDeployment reconciliation test.
type cldTestCase struct {
	// Global reconciler settings
	globalRegistry         string
	globalK0sURL           string
	k0sURLCertSecretName   string
	registryCertSecretName string
	isDisabledValidationWH bool

	// ClusterDeployment spec overrides
	region      string
	dryRun      bool
	authConfig  *kcmv1.ClusterAuthenticationSpec
	auditPolicy *kcmv1.ClusterAuditPolicySpec
	dataSource  string
	config      map[string]any
}

// hasGlobalValues reports whether any global override is configured.
func (tc *cldTestCase) hasGlobalValues() bool {
	return tc.globalK0sURL != "" || tc.globalRegistry != "" ||
		tc.k0sURLCertSecretName != "" || tc.registryCertSecretName != ""
}

// ensureCredential creates an AWS Credential with ready status.
func (tc *cldTestCase) ensureCredential(namespace string) *kcmv1.Credential {
	GinkgoHelper()

	cred := &kcmv1.Credential{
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
	if tc.region != "" {
		cred.Spec.Region = tc.region
	}

	Expect(k8sClient.Create(ctx, cred)).To(Succeed())

	cred.Status = kcmv1.CredentialStatus{Ready: true}
	Expect(k8sClient.Status().Update(ctx, cred)).To(Succeed())

	Eventually(func(g Gomega) {
		g.Expect(mgrClient.Get(ctx, crclient.ObjectKeyFromObject(cred), cred)).To(Succeed())
		g.Expect(cred.Status.Ready).To(BeTrue())
	}).Should(Succeed())

	return cred
}

// ensureClusterAuthentication creates an ClusterAuthentication object.
func (tc *cldTestCase) ensureClusterAuthentication(namespace string) *kcmv1.ClusterAuthentication {
	GinkgoHelper()

	clAuth := &kcmv1.ClusterAuthentication{
		GenerateName: "test-cl-auth",
		Namespace:    namespace,
		Spec:         *tc.authConfig,
	}

	clAuth.Spec.CASecret = kcmv1.SecretKeyReference{
		Namespace: namespace,
		Name:      clAuthCASecretName,
		Key:       clAuthCASecretKey,
	}

	Expect(k8sClient.Create(ctx, clAuth)).To(Succeed())
	Eventually(func(g Gomega) {
		g.Expect(mgrClient.Get(ctx, crclient.ObjectKeyFromObject(clAuth), clAuth)).To(Succeed())
	}).Should(Succeed())

	return clAuth
}

// ensureClusterAuditPolicy creates a ClusterAuditPolicy object with the given policy.
func (tc *cldTestCase) ensureClusterAuditPolicy(namespace string) *kcmv1.ClusterAuditPolicy {
	GinkgoHelper()

	clAuditPolicy := &kcmv1.ClusterAuditPolicy{
		GenerateName: "test-cl-audit-policy-",
		Namespace:    namespace,
		Spec:         *tc.auditPolicy,
	}

	Expect(k8sClient.Create(ctx, clAuditPolicy)).To(Succeed())
	Eventually(func(g Gomega) {
		g.Expect(mgrClient.Get(ctx, crclient.ObjectKeyFromObject(clAuditPolicy), clAuditPolicy)).To(Succeed())
	}).Should(Succeed())

	return clAuditPolicy
}

// ensureClusterDeployment creates a ClusterDeployment with the given spec overrides.
// Returns the created ClusterDeployment.
func (tc *cldTestCase) ensureClusterDeployment(namespace, clusterTemplateName, credentialName, clAuthName, auditPolicyName string) *kcmv2.ClusterDeployment {
	GinkgoHelper()

	cld := &kcmv2.ClusterDeployment{
		GenerateName: "test-cluster-deployment-",
		Namespace:    namespace,
		Spec: kcmv2.ClusterDeploymentSpec{
			Template:    clusterTemplateName,
			Credential:  credentialName,
			ClusterAuth: clAuthName,
			DryRun:      tc.dryRun,
		},
	}
	if auditPolicyName != "" {
		cld.Spec.AuditPolicy = auditPolicyName
	}
	if tc.dataSource != "" {
		cld.Spec.DataSource = tc.dataSource
	}
	if tc.config != nil {
		Expect(cld.SetHelmValues(tc.config)).NotTo(HaveOccurred())
	}

	Expect(k8sClient.Create(ctx, cld)).To(Succeed())
	Eventually(func(g Gomega) {
		g.Expect(mgrClient.Get(ctx, crclient.ObjectKeyFromObject(cld), cld)).To(Succeed())
	}).Should(Succeed())

	return cld
}

func (tc *cldTestCase) newTestClusterDeploymentReconciler() *ClusterDeploymentReconciler {
	return &ClusterDeploymentReconciler{
		MgmtClient:             mgrClient,
		APIReader:              mgrClient,
		helmActor:              &fakeHelmActor{},
		SystemNamespace:        systemNamespace,
		GlobalRegistry:         tc.globalRegistry,
		GlobalK0sURL:           tc.globalK0sURL,
		K0sURLCertSecretName:   tc.k0sURLCertSecretName,
		RegistryCertSecretName: tc.registryCertSecretName,

		IsDisabledValidationWH: tc.isDisabledValidationWH,
		HelmDisableWait:        helm.DisableWait{Install: true, Upgrade: true},

		DefaultHelmTimeout: 20 * time.Minute,
		defaultRequeueTime: 10 * time.Second,
	}
}

// testClusterDeploymentReconciliation drives the full reconciliation lifecycle:
// finalizer, labels, region pause/unpause, cert secrets, template/credential validation,
// HelmRelease creation, CAPI Cluster status reflection, and final ready condition.
func (tc *cldTestCase) testClusterDeploymentReconciliation(reconciler *ClusterDeploymentReconciler, cldName types.NamespacedName) {
	GinkgoHelper()

	var (
		err    error
		result ctrl.Result
		cld    = &kcmv2.ClusterDeployment{}
	)

	By("First reconciliation, should add finalizer", func() {
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
		Expect(err).NotTo(HaveOccurred())
		Eventually(func(g Gomega) {
			g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
			g.Expect(cld.Finalizers).To(ContainElement(kcmv1.ClusterDeploymentFinalizer))
		}).Should(Succeed())
	})

	By("Should add KCM component label", func() {
		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
		Expect(err).NotTo(HaveOccurred())
		Eventually(func(g Gomega) {
			g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
			g.Expect(cld.Labels).To(HaveKeyWithValue(kcmv1.GenericComponentNameLabel, kcmv1.GenericComponentLabelValueKCM))
		}).Should(Succeed())
	})

	if tc.region != "" {
		region := &kcmv1.Region{}
		By("Should not reconcile ClusterDeployment if region is paused", func() {
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: tc.region}, region)).To(Succeed())

			if region.Annotations == nil {
				region.Annotations = make(map[string]string)
			}
			region.Annotations[kcmv1.RegionPauseAnnotation] = "true"
			Expect(k8sClient.Update(ctx, region)).To(Succeed())

			Eventually(func(g Gomega) {
				g.Expect(mgrClient.Get(ctx, types.NamespacedName{Name: tc.region}, region)).To(Succeed())
				g.Expect(region.Annotations[kcmv1.RegionPauseAnnotation]).To(Equal("true"))
			}).Should(Succeed())

			result, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.RequeueAfter).To(BeZero())

			Eventually(func(g Gomega) {
				g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
				g.Expect(cld).Should(
					HaveField("Status.Conditions", ContainElement(SatisfyAll(
						HaveField("Type", kcmv1.PausedCondition),
						HaveField("Status", metav1.ConditionTrue),
						HaveField("Reason", kcmv1.PausedReason),
						HaveField("Message", Equal(fmt.Sprintf("Related Region %s is paused", tc.region))),
					))),
				)
			}).Should(Succeed())
		})

		By("Should reconcile ClusterDeployment when region is unpaused", func() {
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: tc.region}, region)).To(Succeed())

			delete(region.Annotations, kcmv1.RegionPauseAnnotation)
			Expect(k8sClient.Update(ctx, region)).To(Succeed())

			Eventually(func(g Gomega) {
				g.Expect(mgrClient.Get(ctx, types.NamespacedName{Name: regionName}, region)).To(Succeed())
				g.Expect(region.Annotations).NotTo(HaveKey(kcmv1.RegionPauseAnnotation))
			}).Should(Succeed())

			Eventually(func(g Gomega) {
				region := &kcmv1.Region{}
				g.Expect(mgrClient.Get(ctx, types.NamespacedName{Name: regionName}, region)).To(Succeed())
				g.Expect(region.Annotations).NotTo(HaveKey(kcmv1.RegionPauseAnnotation))
			}).Should(Succeed())

			result, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.RequeueAfter).NotTo(BeZero())

			Eventually(func(g Gomega) {
				g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
				g.Expect(cld).Should(
					HaveField("Status.Conditions", ContainElement(SatisfyAll(
						HaveField("Type", kcmv1.PausedCondition),
						HaveField("Status", metav1.ConditionFalse),
						HaveField("Reason", kcmv1.NotPausedReason),
					))),
				)
			}).Should(Succeed())
		})
	}

	result, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
	Expect(err).NotTo(HaveOccurred())

	if tc.k0sURLCertSecretName != "" || tc.registryCertSecretName != "" {
		By("Should copy registry and k0s URL cert secrets to the cluster namespace if specified", func() {
			if cld.Namespace == reconciler.SystemNamespace {
				return
			}
			Eventually(func(g Gomega) {
				secret := &corev1.Secret{}
				if tc.k0sURLCertSecretName != "" {
					// TODO: use regional client if region is specified
					g.Expect(mgrClient.Get(ctx, types.NamespacedName{Namespace: cld.Namespace, Name: tc.k0sURLCertSecretName}, secret)).To(Succeed())
					g.Expect(secret.Data).To(Equal(k0sURLCertSecretData))
				}
				if tc.registryCertSecretName != "" {
					g.Expect(mgrClient.Get(ctx, types.NamespacedName{Namespace: cld.Namespace, Name: tc.registryCertSecretName}, secret)).To(Succeed())
					g.Expect(secret.Data).To(Equal(registryCertSecretData))
				}
			}).Should(Succeed())
		})
	}

	// TODO: add IPAM tests

	By("Should not be ready if the template is not valid", func() {
		setClusterTemplateValidationStatus(clusterTemplate, "some cluster template error", false)

		Eventually(func(g Gomega) {
			_, reconcileErr := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
			if tc.isDisabledValidationWH {
				g.Expect(reconcileErr).NotTo(HaveOccurred())
			} else {
				g.Expect(reconcileErr).To(HaveOccurred())
			}

			g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
			g.Expect(cld).Should(
				HaveField("Status.Conditions", ContainElement(SatisfyAll(
					HaveField("Type", kcmv1.TemplateReadyCondition),
					HaveField("Status", metav1.ConditionFalse),
					HaveField("Reason", kcmv1.FailedReason),
					HaveField("Message", Equal(
						fmt.Sprintf(
							"ClusterTemplate %s/%s is not marked as valid: some cluster template error",
							clusterTemplate.Namespace, clusterTemplate.Name,
						),
					)),
				))),
			)
		}).Should(Succeed())

		setClusterTemplateValidationStatus(clusterTemplate, "", true)
	})

	cred := &kcmv1.Credential{}
	By("Should not be ready if the credential is not ready", func() {
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: cld.Namespace, Name: cld.Spec.Credential}, cred)).To(Succeed())

		setCredentialReadyStatus(cred, false)

		if !tc.isDisabledValidationWH {
			By("Should set Credential ready condition to false", func() {
				Eventually(func(g Gomega) {
					_, reconcileErr := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
					g.Expect(reconcileErr).NotTo(HaveOccurred())
					g.Expect(mgrClient.Get(ctx, crclient.ObjectKeyFromObject(cld), cld)).To(Succeed())
					g.Expect(cld).Should(
						HaveField("Status.Conditions", ContainElement(SatisfyAll(
							HaveField("Type", kcmv1.CredentialReadyCondition),
							HaveField("Status", metav1.ConditionFalse),
							HaveField("Reason", kcmv1.FailedReason),
						))),
					)
				}).Should(Succeed())
			})
		}

		setCredentialReadyStatus(cred, true)
	})

	By("Reconciling ClusterDeployment", func() {
		result, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
		Expect(err).NotTo(HaveOccurred())

		Eventually(func(g Gomega) {
			g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
			g.Expect(cld.Status.KubernetesVersion).To(Equal(kubernetesVersion))
			g.Expect(cld).Should(
				HaveField("Status.Conditions", ContainElement(SatisfyAll(
					HaveField("Type", kcmv1.TemplateReadyCondition),
					HaveField("Status", metav1.ConditionTrue),
					HaveField("Reason", kcmv1.SucceededReason),
				))),
			)
			if !tc.isDisabledValidationWH {
				g.Expect(cld).Should(
					HaveField("Status.Conditions", ContainElement(SatisfyAll(
						HaveField("Type", kcmv1.CredentialReadyCondition),
						HaveField("Status", metav1.ConditionTrue),
						HaveField("Reason", kcmv1.SucceededReason),
					))),
				)
			}
			if tc.region != "" {
				g.Expect(cld.Status.Region).To(Equal(tc.region))
			} else {
				g.Expect(cld.Status.Region).To(BeEmpty())
			}
		}).Should(Succeed())
	})

	if tc.dryRun {
		By("Expect HelmRelease to not be created in DryRun mode", func() {
			hr := &helmcontrollerv2.HelmRelease{}
			Expect(apierrors.IsNotFound(k8sClient.Get(ctx, crclient.ObjectKeyFromObject(cld), hr))).To(BeTrue())
		})
		return
	}

	if tc.authConfig != nil {
		By("Should create the secret with authentication configuration", func() {
			secretName := cld.Name + "-auth-config"

			rawAuthConfData, err := json.Marshal(tc.authConfig.GetAuthConfig())
			Expect(err).NotTo(HaveOccurred())

			var expectedAuthConfData apiserverv1.AuthenticationConfiguration
			Expect(json.Unmarshal(rawAuthConfData, &expectedAuthConfData)).NotTo(HaveOccurred())

			for i := range expectedAuthConfData.JWT {
				expectedAuthConfData.JWT[i].Issuer.CertificateAuthority = string(clAuthCASecretData)
			}
			data, err := yaml.Marshal(expectedAuthConfData)
			Expect(err).NotTo(HaveOccurred())

			Eventually(func(g Gomega) {
				secret := &corev1.Secret{}
				g.Expect(mgrClient.Get(ctx, types.NamespacedName{Namespace: cld.Namespace, Name: secretName}, secret)).To(Succeed())
				g.Expect(string(secret.Data[authConfigSecretKey])).To(MatchYAML(string(data)))
			}).Should(Succeed())
		})
	}

	if tc.auditPolicy != nil {
		By("Should create the ConfigMap with audit policy", func() {
			expectedData, err := yaml.Marshal(*tc.auditPolicy.GetPolicy())
			Expect(err).NotTo(HaveOccurred())

			cmName := cld.Name + "-audit-policy"
			Eventually(func(g Gomega) {
				cm := &corev1.ConfigMap{}
				g.Expect(mgrClient.Get(ctx, types.NamespacedName{Namespace: cld.Namespace, Name: cmName}, cm)).To(Succeed())
				g.Expect(cm.Data).To(HaveKey("policy"))
				g.Expect(cm.Data["policy"]).To(MatchYAML(string(expectedData)))
			}).Should(Succeed())
		})

		By("Should set ClusterAuditPolicyReady condition to true", func() {
			Eventually(func(g Gomega) {
				g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
				g.Expect(cld).Should(
					HaveField("Status.Conditions", ContainElement(SatisfyAll(
						HaveField("Type", kcmv1.ClusterAuditPolicyReadyCondition),
						HaveField("Status", metav1.ConditionTrue),
						HaveField("Reason", kcmv1.SucceededReason),
					))),
				)
			}).Should(Succeed())
		})
	} else {
		By("Should not create the ConfigMap with audit policy", func() {
			Eventually(func(g Gomega) {
				g.Expect(mgrClient.Get(ctx, types.NamespacedName{Namespace: cld.Namespace, Name: cld.Name + "-audit-policy"}, &corev1.ConfigMap{})).To(Satisfy(apierrors.IsNotFound))
			}).Should(Succeed())
		})
	}

	if tc.dataSource != "" {
		By("Should create the ClusterDataSource object", func() {
			cds := &kcmv1.ClusterDataSource{}
			Eventually(func(g Gomega) {
				g.Expect(mgrClient.Get(ctx, types.NamespacedName{Namespace: cld.Namespace, Name: cld.Name}, cds)).To(Succeed())
				g.Expect(cds.Labels).To(HaveKeyWithValue(kcmv1.GenericComponentNameLabel, kcmv1.GenericComponentLabelValueKCM))
				g.Expect(cds.Labels).To(HaveKeyWithValue(kcmv1.KCMManagedLabelKey, kcmv1.KCMManagedLabelValue))
				g.Expect(cds.Finalizers).To(ContainElement(kcmv1.ClusterDataSourceFinalizer))
				g.Expect(cds.OwnerReferences).To(ContainElement(SatisfyAll(
					HaveField("APIVersion", "k0rdent.mirantis.com/v1beta2"),
					HaveField("Kind", "ClusterDeployment"),
					HaveField("Name", cld.Name),
				)))
				g.Expect(cds.Spec.Schema).To(HavePrefix(strings.ReplaceAll(fmt.Sprintf("%s-%s", cld.Namespace, cld.Name), "-", "_")))
				// length should be namespace + name + 2 for the hyphen + 5 for the hash suffix
				g.Expect(cds.Spec.Schema).To(HaveLen(len(cld.Namespace) + len(cld.Name) + 7))
				g.Expect(cds.Spec.DataSource).To(Equal(cld.Spec.DataSource))

				g.Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: cld.Namespace, Name: cld.Name}, cld)).To(Succeed())
				g.Expect(cld).Should(
					HaveField("Status.Conditions", ContainElement(SatisfyAll(
						HaveField("Type", kcmv1.ClusterDataSourceReadyCondition),
						HaveField("Status", metav1.ConditionFalse),
						HaveField("Reason", kcmv1.ProgressingReason),
						HaveField("Message", fmt.Sprintf("cross-referenced ClusterDataSource %s/%s is not yet ready", cld.Namespace, cld.Name)),
					))),
				)
			}).To(Succeed())
		})
		By("Expect the reconcile to requeue until the cluster data source is ready", func() {
			Expect(result.RequeueAfter).To(Equal(reconciler.defaultRequeueTime))
			Expect(err).NotTo(HaveOccurred())
		})
		By("Set ClusterDataSource as Ready", func() {
			cdsCASecret := ensureSecret(cld.Namespace, cdsCASecretName, map[string][]byte{})
			cdsKineDataSourceSecret := ensureSecret(cld.Namespace, cdsKineDataSourceSecretName, map[string][]byte{})
			DeferCleanup(k8sClient.Delete, cdsCASecret)
			DeferCleanup(k8sClient.Delete, cdsKineDataSourceSecret)

			cds := &kcmv1.ClusterDataSource{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: cld.Namespace, Name: cld.Name}, cds)).To(Succeed())
			cds.Status.ObservedGeneration = cds.Generation
			cds.Status.CASecret = cdsCASecretName
			cds.Status.KineDataSourceSecret = cdsKineDataSourceSecretName
			cds.Status.Ready = true

			Expect(k8sClient.Status().Update(ctx, cds)).To(Succeed())
			Eventually(func(g Gomega) {
				g.Expect(mgrClient.Get(ctx, types.NamespacedName{Namespace: cld.Namespace, Name: cld.Name}, cds)).To(Succeed())
				g.Expect(cds.Status.ObservedGeneration).To(Equal(cds.Generation))
				g.Expect(cds.Status.CASecret).To(Equal(cdsCASecretName))
				g.Expect(cds.Status.KineDataSourceSecret).To(Equal(cdsKineDataSourceSecretName))
				g.Expect(cds.Status.Ready).To(BeTrue())
			}).Should(Succeed())

			result, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
			Expect(err).NotTo(HaveOccurred())

			Eventually(func(g Gomega) {
				g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
				g.Expect(cld).Should(HaveField("Status.Conditions", ContainElement(SatisfyAll(
					HaveField("Type", kcmv1.ClusterDataSourceReadyCondition),
					HaveField("Status", metav1.ConditionTrue),
					HaveField("Reason", kcmv1.SucceededReason),
				))))
			}).Should(Succeed())
		})
	}

	if tc.region != "" {
		By("Expect regional kubeconfig secret has been copied to the cluster deployment namespace", func() {
			Eventually(func(g Gomega) {
				kubeconfigSecret := &corev1.Secret{}
				g.Expect(mgrClient.Get(ctx, types.NamespacedName{Namespace: cld.Namespace, Name: regionalKubeconfigSecret}, kubeconfigSecret)).To(Succeed())
				g.Expect(kubeconfigSecret.Data[regionalKubeconfigKey]).To(Equal(buildKubeconfigFromRestConfig(cfg)))
			}).To(Succeed())
		})
	}

	By("Expect HelmRelease to be created with expected values", func() {
		var actualValues map[string]any
		expectedValues := tc.buildExpectedHelmReleaseValues(cred, cld.Name)

		Eventually(func(g Gomega) {
			hr := &helmcontrollerv2.HelmRelease{}
			g.Expect(mgrClient.Get(ctx, crclient.ObjectKeyFromObject(cld), hr)).NotTo(HaveOccurred())
			g.Expect(hr.Labels).To(HaveKeyWithValue(kcmv1.KCMManagedLabelKey, kcmv1.KCMManagedLabelValue))
			g.Expect(hr.OwnerReferences).To(ContainElement(SatisfyAll(
				HaveField("APIVersion", "k0rdent.mirantis.com/v1beta2"),
				HaveField("Kind", "ClusterDeployment"),
				HaveField("Name", cld.Name),
			)))
			g.Expect(hr.Spec.Install).To(HaveField("DisableWait", reconciler.HelmDisableWait.Install))
			g.Expect(hr.Spec.Upgrade).To(HaveField("DisableWait", reconciler.HelmDisableWait.Upgrade))

			err := json.Unmarshal(hr.Spec.Values.Raw, &actualValues)
			g.Expect(err).NotTo(HaveOccurred())
			g.Expect(actualValues).To(Equal(expectedValues))
		}).Should(Succeed())
	})

	By("Adding testing finalizer on a HelmRelease", func() {
		hr := &helmcontrollerv2.HelmRelease{}
		Expect(k8sClient.Get(ctx, crclient.ObjectKeyFromObject(cld), hr)).NotTo(HaveOccurred())
		hr.Finalizers = append(hr.Finalizers, testFinalizer)
		Expect(k8sClient.Update(ctx, hr)).To(Succeed())

		Eventually(func(g Gomega) {
			hr := &helmcontrollerv2.HelmRelease{}
			g.Expect(mgrClient.Get(ctx, crclient.ObjectKeyFromObject(cld), hr)).NotTo(HaveOccurred())
			g.Expect(hr.Finalizers).To(ContainElement(testFinalizer))
		}).Should(Succeed())
	})

	By("Expect the ClusterDeployment status to reflect actual CAPI Cluster state", func() {
		Expect(result.RequeueAfter).To(Equal(reconciler.defaultRequeueTime))

		By("Expect ClusterDeployment to not to have CAPI Cluster summary condition when CAPI cluster is not yet created", func() {
			Eventually(func(g Gomega) {
				g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
				g.Expect(cld).Should(Not(
					HaveField("Status.Conditions", ContainElement(
						HaveField("Type", kcmv1.CAPIClusterSummaryCondition),
					)),
				))
			}).Should(Succeed())
		})

		cluster := clusterapiv1.Cluster{
			Name:      cld.Name,
			Namespace: cld.Namespace,
			Labels:    map[string]string{kcmv1.FluxHelmChartNameKey: cld.Name},
			Spec:      clusterapiv1.ClusterSpec{Paused: new(false)},
		}
		Expect(k8sClient.Create(ctx, &cluster)).To(Succeed())
		DeferCleanup(func() error {
			return crclient.IgnoreNotFound(k8sClient.Delete(ctx, &cluster))
		})

		Eventually(func(g Gomega) {
			g.Expect(mgrClient.Get(ctx, types.NamespacedName{Namespace: cld.Namespace, Name: cld.Name}, &cluster)).To(Succeed())
		}).Should(Succeed())

		By("Expect ClusterDeployment to have CAPI Cluster summary condition after the next reconcile", func() {
			result, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
			Expect(err).NotTo(HaveOccurred())
			Expect(result.RequeueAfter).To(Equal(reconciler.defaultRequeueTime))

			Eventually(func(g Gomega) {
				g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
				g.Expect(cld).Should(HaveField("Status.Conditions", ContainElement(SatisfyAll(
					HaveField("Type", kcmv1.CAPIClusterSummaryCondition),
					HaveField("Status", metav1.ConditionUnknown),
					HaveField("Reason", "UnknownReported"),
					HaveField("Message", SatisfyAll(
						ContainSubstring("InfrastructureReady"),
						ContainSubstring("ControlPlaneInitialized"),
						ContainSubstring("ControlPlaneAvailable"),
						ContainSubstring("WorkersAvailable"),
						ContainSubstring("RemoteConnectionProbe"),
					)),
				))))
			}).Should(Succeed())
		})

		By("Expect ClusterDeployment to have ready CAPI Cluster summary condition when CAPI Cluster is ready", func() {
			cluster.Status = clusterapiv1.ClusterStatus{
				Conditions: getCAPIClusterReadyConditions(),
			}
			Expect(k8sClient.Status().Update(ctx, &cluster)).To(Succeed())

			Eventually(func(g Gomega) {
				g.Expect(mgrClient.Get(ctx, types.NamespacedName{Namespace: cld.Namespace, Name: cld.Name}, &cluster)).To(Succeed())
				g.Expect(cluster.Status.Conditions).To(ContainElement(SatisfyAll(
					HaveField("Type", clusterapiv1.ReadyCondition),
					HaveField("Status", metav1.ConditionTrue),
				)))
				g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
				g.Expect(cld.Status.Conditions).To(ContainElement(
					HaveField("Type", kcmv1.CAPIClusterSummaryCondition),
				))
			}).Should(Succeed())

			result, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
			Expect(err).NotTo(HaveOccurred())

			Eventually(func(g Gomega) {
				g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
				g.Expect(cld).Should(HaveField("Status.Conditions", ContainElement(SatisfyAll(
					HaveField("Type", kcmv1.CAPIClusterSummaryCondition),
					HaveField("Status", metav1.ConditionTrue),
					HaveField("Reason", "InfoReported"),
					HaveField("Message", SatisfyAll(
						ContainSubstring("InfrastructureReady"),
						ContainSubstring("ControlPlaneInitialized"),
						ContainSubstring("ControlPlaneAvailable"),
						ContainSubstring("WorkersAvailable"),
						ContainSubstring("RemoteConnectionProbe"),
					)),
				))))
			}).Should(Succeed())
		})
	})

	By("Expect ClusterDeployment to have Ready condition once HelmRelease is ready", func() {
		// Expect the reconciler to requeue until the HelmRelease is ready
		Expect(result.RequeueAfter).To(Equal(reconciler.defaultRequeueTime))

		hr := &helmcontrollerv2.HelmRelease{}
		Expect(k8sClient.Get(ctx, crclient.ObjectKeyFromObject(cld), hr)).NotTo(HaveOccurred())
		// Mimic the helm-controller: the status must observe the current generation to be trusted.
		hr.Status.ObservedGeneration = hr.Generation
		fluxconditions.Set(hr, &metav1.Condition{
			Type:               fluxmeta.ReadyCondition,
			Reason:             "HelmReleaseReady",
			Status:             metav1.ConditionTrue,
			ObservedGeneration: hr.Generation,
		})
		Expect(k8sClient.Status().Update(ctx, hr)).To(Succeed())

		Eventually(func(g Gomega) {
			hr := &helmcontrollerv2.HelmRelease{}
			g.Expect(mgrClient.Get(ctx, crclient.ObjectKeyFromObject(cld), hr)).To(Succeed())
			g.Expect(fluxconditions.IsTrue(hr, fluxmeta.ReadyCondition)).To(BeTrue())
			g.Expect(hr.Status.ObservedGeneration).To(Equal(hr.Generation))
		}).Should(Succeed())

		_, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
		Expect(err).NotTo(HaveOccurred())

		Eventually(func(g Gomega) {
			g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
			g.Expect(cld).Should(HaveField("Status.Conditions", ContainElement(SatisfyAll(
				HaveField("Type", kcmv1.ReadyCondition),
				HaveField("Status", metav1.ConditionTrue),
				HaveField("Reason", kcmv1.SucceededReason),
				HaveField("Message", "Object is ready"),
			))))
		}).Should(Succeed())
	})
}

// testClusterDeploymentCleanup drives the deletion lifecycle:
// deleting condition, ServiceSet cleanup, CAPI Cluster/HelmRelease/ClusterDataSource
// cleanup, and final finalizer removal.
func (tc *cldTestCase) testClusterDeploymentCleanup(reconciler *ClusterDeploymentReconciler, cldName types.NamespacedName) {
	GinkgoHelper()

	var (
		err    error
		result ctrl.Result
		cld    = &kcmv2.ClusterDeployment{}
	)

	if tc.isDisabledValidationWH {
		By("Should block ClusterDeployment deletion if referenced by existing region", func() {
			regionName := "test-rgn-referencing-cld"
			region := &kcmv1.Region{
				Name: regionName,
				Spec: kcmv1.RegionSpec{
					ClusterDeployment: &kcmv1.ClusterDeploymentRef{
						Name:      cldName.Name,
						Namespace: cldName.Namespace,
					},
				},
			}
			Expect(k8sClient.Create(ctx, region)).To(Succeed())
			DeferCleanup(func() error {
				return crclient.IgnoreNotFound(k8sClient.Delete(ctx, region))
			})

			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: regionName}, region)).Should(Succeed())

			result, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
			Expect(err).To(MatchError(fmt.Sprintf("ClusterDeployment cannot be deleted: referenced by Region %q", regionName)))

			Expect(k8sClient.Delete(ctx, region)).To(Succeed())

			Eventually(func(g Gomega) {
				g.Expect(apierrors.IsNotFound(mgrClient.Get(ctx, types.NamespacedName{Name: regionName}, region))).To(BeTrue())
			}).Should(Succeed())
		})
	}

	By("First deletion reconciliation should set deleting condition", func() {
		result, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
		Expect(err).NotTo(HaveOccurred())

		Eventually(func(g Gomega) {
			g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
			g.Expect(cld).Should(HaveField("Status.Conditions", ContainElement(SatisfyAll(
				HaveField("Type", kcmv1.DeletingCondition),
				HaveField("Status", metav1.ConditionTrue),
			))))
		}).Should(Succeed())
	})

	By("ServiceSet should be deleted if created", func() {
		Expect(result.RequeueAfter).To(Equal(reconciler.defaultRequeueTime))

		ss := kcmv1.ServiceSet{
			Namespace: cld.Namespace,
			Name:      cld.Name,
		}
		Eventually(func(g Gomega) {
			g.Expect(apierrors.IsNotFound(mgrClient.Get(ctx, crclient.ObjectKeyFromObject(cld), &ss))).To(BeTrue())
		}).Should(Succeed())
	})

	if tc.dryRun {
		By("DryRun mode: deletion should complete immediately", func() {
			result, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
			Expect(err).NotTo(HaveOccurred())

			Eventually(func(g Gomega) {
				err := mgrClient.Get(ctx, cldName, cld)
				g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
			}).WithTimeout(10 * time.Second).WithPolling(250 * time.Millisecond).Should(Succeed())
		})
		return
	}

	By("Should wait for CAPI Cluster deletion", func() {
		result, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
		Expect(err).NotTo(HaveOccurred())

		// Expect requeue while Cluster still exists
		Expect(result.RequeueAfter).To(Equal(reconciler.defaultRequeueTime))

		Eventually(func(g Gomega) {
			g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
			g.Expect(cld).Should(HaveField("Status.Conditions", ContainElement(SatisfyAll(
				HaveField("Type", kcmv1.DeletingCondition),
				HaveField("Status", metav1.ConditionTrue),
				HaveField("Reason", kcmv1.WaitingForClusterDeletionReason),
			))))
		}).Should(Succeed())

		cluster := &clusterapiv1.Cluster{}
		err := k8sClient.Get(ctx, cldName, cluster)
		if err == nil {
			Expect(k8sClient.Delete(ctx, cluster)).To(Succeed())
			Eventually(func() bool {
				return apierrors.IsNotFound(mgrClient.Get(ctx, cldName, cluster))
			}).Should(BeTrue())
		}

		Eventually(func() bool {
			return apierrors.IsNotFound(mgrClient.Get(ctx, cldName, &clusterapiv1.Cluster{}))
		}).Should(BeTrue())
	})

	By("Should wait for HelmRelease deletion", func() {
		result, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
		Expect(err).NotTo(HaveOccurred())

		Eventually(func(g Gomega) {
			g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
			g.Expect(cld).Should(HaveField("Status.Conditions", ContainElement(SatisfyAll(
				HaveField("Type", kcmv1.DeletingCondition),
				HaveField("Status", metav1.ConditionTrue),
				HaveField("Reason", kcmv1.WaitingForHelmReleaseDeletionReason),
			))))
		}).Should(Succeed())

		// Expect requeue while HelmRelease still exists
		Expect(result.RequeueAfter).To(Equal(reconciler.defaultRequeueTime))
	})

	By("Deleting the HelmRelease", func() {
		hr := &helmcontrollerv2.HelmRelease{}
		err := k8sClient.Get(ctx, cldName, hr)
		if err == nil {
			hr.Finalizers = nil
			Expect(k8sClient.Update(ctx, hr)).To(Succeed())
			Eventually(func(g Gomega) {
				err := mgrClient.Get(ctx, cldName, hr)
				g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
			}).Should(Succeed())
		}

		Eventually(func() bool {
			return apierrors.IsNotFound(mgrClient.Get(ctx, cldName, &helmcontrollerv2.HelmRelease{}))
		}).Should(BeTrue())
	})

	if tc.dataSource != "" {
		By("Should wait for ClusterDataSource deletion", func() {
			result, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
			Expect(err).NotTo(HaveOccurred())

			Expect(result.RequeueAfter).To(Equal(reconciler.defaultRequeueTime))

			Eventually(func(g Gomega) {
				g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
				g.Expect(cld).Should(HaveField("Status.Conditions", ContainElement(SatisfyAll(
					HaveField("Type", kcmv1.DeletingCondition),
					HaveField("Status", metav1.ConditionTrue),
					HaveField("Reason", kcmv1.WaitingForClusterDataSourceDeletionReason),
				))))
			}).Should(Succeed())

			cds := &kcmv1.ClusterDataSource{}
			err := k8sClient.Get(ctx, cldName, cds)
			if err == nil {
				cds.Finalizers = nil
				Expect(k8sClient.Update(ctx, cds)).To(Succeed())
				Eventually(func(g Gomega) {
					err := mgrClient.Get(ctx, cldName, cds)
					g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
				}).Should(Succeed())
			}

			Eventually(func() bool {
				return apierrors.IsNotFound(mgrClient.Get(ctx, cldName, &kcmv1.ClusterDataSource{}))
			}).Should(BeTrue())
		})
	}

	By("Final reconciliation should remove finalizer and complete deletion", func() {
		result, err = reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: cldName})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.RequeueAfter).To(BeZero())

		Eventually(func(g Gomega) {
			err := mgrClient.Get(ctx, cldName, cld)
			g.Expect(apierrors.IsNotFound(err)).To(BeTrue())
		}).Should(Succeed())
	})
}

// buildExpectedHelmReleaseValues constructs the expected Helm values map for a
// given test case, credential, and ClusterDeployment name.
func (tc *cldTestCase) buildExpectedHelmReleaseValues(cred *kcmv1.Credential, cldName string) map[string]any {
	GinkgoHelper()

	expected := map[string]any{
		"clusterIdentity": map[string]any{
			"namespace":  cred.Spec.IdentityRef.Namespace,
			"apiVersion": cred.Spec.IdentityRef.APIVersion,
			"kind":       cred.Spec.IdentityRef.Kind,
			"name":       cred.Spec.IdentityRef.Name,
		},
		"clusterLabels": map[string]any{
			"k0rdent.mirantis.com/component": "kcm",
		},
	}

	if tc.hasGlobalValues() {
		expected["global"] = map[string]any{
			"k0sURL":             tc.globalK0sURL,
			"registry":           tc.globalRegistry,
			"k0sURLCertSecret":   tc.k0sURLCertSecretName,
			"registryCertSecret": tc.registryCertSecretName,
		}
	}

	if tc.authConfig != nil {
		expected["auth"] = buildExpectedAuthValues(cldName, tc.authConfig)
	}

	if tc.auditPolicy != nil {
		data, err := yaml.Marshal(*tc.auditPolicy.GetPolicy())
		Expect(err).NotTo(HaveOccurred())
		hash := sha256.Sum256(data)

		expected["audit"] = map[string]any{
			"policyRef": map[string]any{
				"name": cldName + "-audit-policy",
				"key":  auditPolicyConfigKey,
				"hash": hex.EncodeToString(hash[:4]),
			},
		}
	}

	if tc.dataSource != "" {
		expected["dataSource"] = map[string]any{
			"caSecret": map[string]any{
				"key":  dataSourceCASecretKey,
				"name": cdsCASecretName,
			},
			"kineDataSourceSecretName": cdsKineDataSourceSecretName,
		}
	}

	return chartutil.CoalesceTables(expected, tc.config)
}

var _ = Describe("ClusterDeployment Controller", Ordered, func() {
	var reconciler *ClusterDeploymentReconciler

	var (
		namespace                corev1.Namespace
		pi                       kcmv1.ProviderInterface
		serviceTemplate          kcmv1.ServiceTemplate
		helmRepo                 sourcev1.HelmRepository
		clusterTemplateHelmChart sourcev1.HelmChart
		serviceTemplateHelmChart sourcev1.HelmChart
	)

	BeforeAll(func() {
		By("ensuring system namespace exists", func() {
			namespace = corev1.Namespace{
				Name: systemNamespace,
			}
			Expect(crclient.IgnoreAlreadyExists(k8sClient.Create(ctx, &namespace))).To(Succeed())
		})

		By("creating test cluster namespace", func() {
			namespace = corev1.Namespace{
				GenerateName: "test-namespace-",
			}
			Expect(k8sClient.Create(ctx, &namespace)).To(Succeed())
			DeferCleanup(k8sClient.Delete, &namespace)
		})

		By("creating ProviderInterface", func() {
			pi = kcmv1.ProviderInterface{
				GenerateName: "aws-provider-",
			}
			Expect(k8sClient.Create(ctx, &pi)).To(Succeed())
			DeferCleanup(k8sClient.Delete, &pi)
		})

		By("creating regional kubeconfig secret and Region", func() {
			kubeconfigData := buildKubeconfigFromRestConfig(cfg)
			kubeconfigSecret := ensureSecret(systemNamespace, regionalKubeconfigSecret, map[string][]byte{regionalKubeconfigKey: kubeconfigData})
			DeferCleanup(k8sClient.Delete, kubeconfigSecret)

			region := kcmv1.Region{
				Name: regionName,
				Spec: kcmv1.RegionSpec{
					KubeConfig: &fluxmeta.SecretKeyReference{
						Name: regionalKubeconfigSecret,
						Key:  regionalKubeconfigKey,
					},
				},
			}
			Expect(k8sClient.Create(ctx, &region)).To(Succeed())
			DeferCleanup(k8sClient.Delete, &region)
		})

		By("creating HelmRepository", func() {
			helmRepo = sourcev1.HelmRepository{
				GenerateName: "test-repository-",
				Namespace:    namespace.Name,
				Spec: sourcev1.HelmRepositorySpec{
					Insecure: true,
					Interval: metav1.Duration{
						Duration: 10 * time.Minute,
					},
					Provider: "generic",
					Type:     "oci",
					URL:      "oci://kcm-local-registry:5000/charts",
				},
			}
			Expect(k8sClient.Create(ctx, &helmRepo)).To(Succeed())
			DeferCleanup(k8sClient.Delete, &helmRepo)
		})

		By("creating HelmChart resources", func() {
			clusterTemplateHelmChart = sourcev1.HelmChart{
				GenerateName: "test-cluster-template-chart-",
				Namespace:    namespace.Name,
				Spec: sourcev1.HelmChartSpec{
					Chart: "test-cluster",
					Interval: metav1.Duration{
						Duration: 10 * time.Minute,
					},
					ReconcileStrategy: sourcev1.ReconcileStrategyChartVersion,
					SourceRef: sourcev1.LocalHelmChartSourceReference{
						Kind: "HelmRepository",
						Name: helmRepo.Name,
					},
					Version: "0.1.0",
				},
			}
			Expect(k8sClient.Create(ctx, &clusterTemplateHelmChart)).To(Succeed())
			DeferCleanup(k8sClient.Delete, &clusterTemplateHelmChart)

			serviceTemplateHelmChart = sourcev1.HelmChart{
				GenerateName: "test-service-template-chart-",
				Namespace:    namespace.Name,
				Spec: sourcev1.HelmChartSpec{
					Chart: "test-service",
					Interval: metav1.Duration{
						Duration: 10 * time.Minute,
					},
					ReconcileStrategy: sourcev1.ReconcileStrategyChartVersion,
					SourceRef: sourcev1.LocalHelmChartSourceReference{
						Kind: "HelmRepository",
						Name: helmRepo.Name,
					},
					Version: "0.1.0",
				},
			}
			Expect(k8sClient.Create(ctx, &serviceTemplateHelmChart)).To(Succeed())
			DeferCleanup(k8sClient.Delete, &serviceTemplateHelmChart)
		})

		clusterTemplate = ensureClusterTemplate(namespace.Name, clusterTemplateHelmChart.Name)
		DeferCleanup(k8sClient.Delete, clusterTemplate)

		setClusterTemplateValidationStatus(clusterTemplate, "", true)

		By("creating ServiceTemplate", func() {
			serviceTemplate = kcmv1.ServiceTemplate{
				GenerateName: "test-service-template-",
				Namespace:    namespace.Name,
				Spec: kcmv1.ServiceTemplateSpec{
					Helm: &kcmv1.HelmSpec{
						ChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
							Kind:      "HelmChart",
							Name:      serviceTemplateHelmChart.Name,
							Namespace: namespace.Name,
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, &serviceTemplate)).To(Succeed())
			DeferCleanup(k8sClient.Delete, &serviceTemplate)

			serviceTemplate.Status = kcmv1.ServiceTemplateStatus{
				ChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
					Kind:      "HelmChart",
					Name:      serviceTemplateHelmChart.Name,
					Namespace: namespace.Name,
				},
				Valid: true,
			}
			Expect(k8sClient.Status().Update(ctx, &serviceTemplate)).To(Succeed())
		})

		By("creating CA secret for ClusterAuthentication", func() {
			clAuthCASecret := ensureSecret(namespace.Name, clAuthCASecretName, map[string][]byte{clAuthCASecretKey: clAuthCASecretData})
			DeferCleanup(k8sClient.Delete, clAuthCASecret)
		})

		By("creating DataSource and its secrets", func() {
			dsCASecret := ensureSecret(namespace.Name, dataSourceCASecretName, map[string][]byte{dataSourceCASecretKey: dataSourceCASecretData})
			dsAuthSecret := ensureSecret(namespace.Name, dataSourceAuthSecretName, map[string][]byte{
				dataSourceSecretUsernameKey: []byte(dataSourceSecretUsernameValue),
				dataSourceSecretPasswordKey: []byte(dataSourceSecretPasswordValue),
			})
			DeferCleanup(k8sClient.Delete, dsCASecret)
			DeferCleanup(k8sClient.Delete, dsAuthSecret)

			ds := kcmv1.DataSource{
				Namespace: namespace.Name,
				Name:      dataSourceName,
				Spec: kcmv1.DataSourceSpec{
					CertificateAuthority: *newSecretRef(namespace.Name, dataSourceCASecretName, dataSourceCASecretKey),
					Auth: kcmv1.DataSourceAuth{
						Username: *newSecretRef(namespace.Name, dataSourceAuthSecretName, dataSourceSecretUsernameKey),
						Password: *newSecretRef(namespace.Name, dataSourceAuthSecretName, dataSourceSecretPasswordKey),
					},
					Type:      "postgresql",
					Endpoints: dataSourceEndpoints,
				},
			}
			Expect(k8sClient.Create(ctx, &ds)).To(Succeed())
			DeferCleanup(k8sClient.Delete, &ds)
		})

		By("creating certificate secrets in system namespace", func() {
			k0sURLCertSecret := ensureSecret(systemNamespace, k0sURLCertSecretName, k0sURLCertSecretData)
			registryCertSecret := ensureSecret(systemNamespace, registryCertSecretName, registryCertSecretData)
			DeferCleanup(k8sClient.Delete, registryCertSecret)
			DeferCleanup(k8sClient.Delete, k0sURLCertSecret)
		})
	})

	DescribeTable(
		"ClusterDeployment Reconciliation",
		func(tc cldTestCase) {
			awsCredential := tc.ensureCredential(namespace.Name)
			DeferCleanup(k8sClient.Delete, awsCredential)

			clAuthName := ""
			if tc.authConfig != nil {
				clAuth := tc.ensureClusterAuthentication(namespace.Name)
				DeferCleanup(k8sClient.Delete, clAuth)
				clAuthName = clAuth.Name
			}

			auditPolicyName := ""
			if tc.auditPolicy != nil {
				clAuditPolicy := tc.ensureClusterAuditPolicy(namespace.Name)
				DeferCleanup(k8sClient.Delete, clAuditPolicy)
				auditPolicyName = clAuditPolicy.Name
			}

			cld := tc.ensureClusterDeployment(namespace.Name, clusterTemplate.Name, awsCredential.Name, clAuthName, auditPolicyName)
			DeferCleanup(func() error { return crclient.IgnoreNotFound(k8sClient.Delete(ctx, cld)) })

			cldName := types.NamespacedName{Namespace: namespace.Name, Name: cld.Name}

			reconciler = tc.newTestClusterDeploymentReconciler()
			tc.testClusterDeploymentReconciliation(reconciler, cldName)

			deleteClusterDeployment(cldName)
			tc.testClusterDeploymentCleanup(reconciler, cldName)
		},
		Entry("ClusterDeployment is in DryRun mode", cldTestCase{
			dryRun:                 true,
			k0sURLCertSecretName:   k0sURLCertSecretName,
			registryCertSecretName: registryCertSecretName,
		}),
		Entry("ClusterDeployment with clusterAuth and dataSource and no config", cldTestCase{
			registryCertSecretName: registryCertSecretName,
			k0sURLCertSecretName:   k0sURLCertSecretName,
			authConfig:             authConfiguration,
			dataSource:             dataSourceName,
		}),
		Entry("ClusterDeployment with anonymous authentication config", cldTestCase{
			authConfig: anonAuthConfiguration,
			config: map[string]any{
				"customField1": map[string]any{
					"customField2": "customValue2",
				},
			},
		}),
		Entry("ClusterDeployment with registry, k0s URL with certs, auth, dataSource configuration and custom config", cldTestCase{
			globalK0sURL:           "https://custom-k0s-url.example.com",
			globalRegistry:         "custom-registry.example.com",
			registryCertSecretName: registryCertSecretName,
			k0sURLCertSecretName:   k0sURLCertSecretName,
			authConfig:             authConfiguration,
			dataSource:             dataSourceName,
			config: map[string]any{
				"customField1": map[string]any{
					"customField2": "customValue2",
				},
			},
		}),
		Entry("ClusterDeployment in region", cldTestCase{
			region: regionName,
		}),
		Entry("ClusterDeployment in region with registry, k0s URL with certs, auth, dataSource configuration and custom config", cldTestCase{
			region:                 regionName,
			globalK0sURL:           "https://custom-k0s-url.example.com",
			globalRegistry:         "custom-registry.example.com",
			registryCertSecretName: registryCertSecretName,
			k0sURLCertSecretName:   k0sURLCertSecretName,
			authConfig:             anonAuthConfiguration,
			dataSource:             dataSourceName,
			config: map[string]any{
				"customField1": map[string]any{
					"customField2": "customValue2",
				},
				"customField3": "customValue3",
			},
		}),
		Entry("ClusterDeployment with custom audit policy", cldTestCase{
			auditPolicy: customAuditPolicy(),
			authConfig:  authConfiguration,
			config: map[string]any{
				"customField1": "customValue1",
			},
		}),
	)

	// Regression test: setServicesCondition used to increment readyServices for
	// every ServiceState found, instead of at most once per (namespace, name).
	// When the same Service is owned by both a CD-owned ServiceSet and an
	// MCS-owned ServiceSet - which is legitimate and explicitly handled by the
	// surrounding logic - both reporting Deployed would push readyServices
	// above totalServices (the user-reported "9/5" symptom).
	//
	// We seed two ServiceSets pointing at the same cluster, each carrying the
	// same Service entry in Deployed state, then drive setServicesCondition
	// directly and assert the message is "1/1".
	It("ServicesInReadyState must not double-count services duplicated across ServiceSets", func() {
		const clusterName = "test-cd-dedup"
		serviceSetCommon := func(suffix, mcs string) *kcmv1.ServiceSet {
			return &kcmv1.ServiceSet{
				Name:      clusterName + "-" + suffix,
				Namespace: namespace.Name,
				Spec: kcmv1.ServiceSetSpec{
					Cluster:             clusterName,
					MultiClusterService: mcs,
					Provider:            kcmv1.StateManagementProviderConfig{Name: "dummy"},
				},
			}
		}
		deployedState := []kcmv1.ServiceState{
			{
				Type:                    "Helm",
				LastStateTransitionTime: &metav1.Time{Time: time.Now()},
				Namespace:               "ns-shared",
				Name:                    "svc-shared",
				Template:                "tmpl-shared",
				State:                   kcmv1.ServiceStateDeployed,
			},
		}

		By("creating a CD-owned ServiceSet reporting svc-shared as Deployed", func() {
			ssCD := serviceSetCommon("cd", "")
			Expect(k8sClient.Create(ctx, ssCD)).To(Succeed())
			DeferCleanup(func() error { return crclient.IgnoreNotFound(k8sClient.Delete(ctx, ssCD)) })
			ssCD.Status.Services = deployedState
			Expect(k8sClient.Status().Update(ctx, ssCD)).To(Succeed())
		})

		By("creating an MCS-owned ServiceSet reporting the same svc-shared as Deployed", func() {
			ssMCS := serviceSetCommon("mcs", "owning-mcs")
			Expect(k8sClient.Create(ctx, ssMCS)).To(Succeed())
			DeferCleanup(func() error { return crclient.IgnoreNotFound(k8sClient.Delete(ctx, ssMCS)) })
			ssMCS.Status.Services = deployedState
			Expect(k8sClient.Status().Update(ctx, ssMCS)).To(Succeed())
		})

		By("waiting for the cached client to observe both ServiceSets via the cluster index", func() {
			Eventually(func(g Gomega) {
				list := &kcmv1.ServiceSetList{}
				g.Expect(mgrClient.List(ctx, list, crclient.MatchingFields{kcmv1.ServiceSetClusterIndexKey: clusterName})).To(Succeed())
				g.Expect(list.Items).To(HaveLen(2))
				for _, ss := range list.Items {
					g.Expect(ss.Status.Services).To(HaveLen(1))
					g.Expect(ss.Status.Services[0].State).To(Equal(kcmv1.ServiceStateDeployed))
				}
			}).Should(Succeed())
		})

		By("running setServicesCondition and asserting ready does not exceed total", func() {
			ssCD := serviceSetCommon("cd", "")
			ssCD.Status.Services = deployedState
			cd := &kcmv2.ClusterDeployment{
				Name:      clusterName,
				Namespace: namespace.Name,
				Spec: kcmv2.ClusterDeploymentSpec{
					ServiceSpec: kcmv2.ServiceSpec{
						Services: []kcmv1.Service{
							{Namespace: "ns-shared", Name: "svc-shared", Template: "tmpl-shared"},
						},
					},
				},
			}

			r := &ClusterDeploymentReconciler{MgmtClient: mgrClient}
			r.setServicesCondition(cd, []kcmv1.ServiceSet{*ssCD})

			Expect(cd.Status.Conditions).To(ContainElement(SatisfyAll(
				HaveField("Type", kcmv1.ServicesInReadyStateCondition),
				HaveField("Status", metav1.ConditionTrue),
				HaveField("Reason", kcmv1.SucceededReason),
				HaveField("Message", "1/1"),
			)))
		})
	})
})

// deleteClusterDeployment triggers deletion and waits for DeletionTimestamp to appear.
func deleteClusterDeployment(cldName types.NamespacedName) {
	GinkgoHelper()

	By("deleting the ClusterDeployment", func() {
		cld := &kcmv2.ClusterDeployment{}
		err := k8sClient.Get(ctx, cldName, cld)
		if apierrors.IsNotFound(err) {
			return
		}
		Expect(err).NotTo(HaveOccurred())
		Expect(k8sClient.Delete(ctx, cld)).To(Succeed())
		Eventually(func(g Gomega) {
			g.Expect(mgrClient.Get(ctx, cldName, cld)).To(Succeed())
			g.Expect(cld.DeletionTimestamp).NotTo(BeNil())
		}).Should(Succeed())
	})
}

// ensureSecret creates a Secret with the given data.
func ensureSecret(namespace, name string, data map[string][]byte) *corev1.Secret {
	GinkgoHelper()

	secret := &corev1.Secret{
		Namespace: namespace,
		Name:      name,
		Data:      data,
	}
	Expect(k8sClient.Create(ctx, secret)).To(Succeed())
	return secret
}

// newSecretRef builds a SecretKeyReference pointing to the given namespace/name/key.
func newSecretRef(namespace, name, key string) *kcmv1.SecretKeyReference {
	return &kcmv1.SecretKeyReference{
		Namespace: namespace,
		Name:      name,
		Key:       key,
	}
}

// ensureClusterTemplate creates a ClusterTemplate with the given HelmChart reference.
// Returns the created cluster template with status populated.
func ensureClusterTemplate(namespace, helmChartName string) *kcmv1.ClusterTemplate {
	GinkgoHelper()

	ct := &kcmv1.ClusterTemplate{
		GenerateName: "test-cluster-template-",
		Namespace:    namespace,
		Spec: kcmv1.ClusterTemplateSpec{
			Helm: kcmv1.HelmSpec{
				ChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
					Kind:      "HelmChart",
					Name:      helmChartName,
					Namespace: namespace,
				},
			},
		},
	}
	Expect(k8sClient.Create(ctx, ct)).To(Succeed())

	const exposedProviderName = "test-provider-name"

	ct.Status = kcmv1.ClusterTemplateStatus{
		KubernetesVersion: kubernetesVersion,
		ChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
			Kind:      "HelmChart",
			Name:      helmChartName,
			Namespace: namespace,
		},
		Providers: kcmv1.Providers{exposedProviderName},
	}
	Expect(k8sClient.Status().Update(ctx, ct)).To(Succeed())

	Eventually(func(g Gomega) {
		g.Expect(mgrClient.Get(ctx, crclient.ObjectKeyFromObject(ct), ct)).To(Succeed())
		g.Expect(ct.Status.Providers).To(ContainElement(exposedProviderName))
		g.Expect(ct.Status.ChartRef).NotTo(BeNil())
	}).Should(Succeed())

	return ct
}

// setClusterTemplateValidationStatus updates the template's validation status
// and waits for the change to be observable.
func setClusterTemplateValidationStatus(ct *kcmv1.ClusterTemplate, errorMsg string, valid bool) {
	GinkgoHelper()

	By(fmt.Sprintf("setting ClusterTemplate validation status to valid=%t", valid), func() {
		Expect(k8sClient.Get(ctx, crclient.ObjectKeyFromObject(ct), ct)).To(Succeed())
		ct.Status.TemplateValidationStatus = kcmv1.TemplateValidationStatus{
			Valid:           valid,
			ValidationError: errorMsg,
		}
		Expect(k8sClient.Status().Update(ctx, ct)).To(Succeed())

		Eventually(func(g Gomega) {
			g.Expect(mgrClient.Get(ctx, crclient.ObjectKeyFromObject(ct), ct)).To(Succeed())
			g.Expect(ct.Status.Valid).To(Equal(valid))
			if errorMsg != "" {
				g.Expect(ct.Status.ValidationError).To(ContainSubstring(errorMsg))
			}
		}).Should(Succeed())
	})
}

// setCredentialReadyStatus updates the credential's ready status
// and waits for the change to be observable.
func setCredentialReadyStatus(cred *kcmv1.Credential, ready bool) {
	GinkgoHelper()

	By(fmt.Sprintf("setting Credential readiness status to %t", ready), func() {
		Expect(k8sClient.Get(ctx, crclient.ObjectKeyFromObject(cred), cred)).To(Succeed())
		cred.Status.Ready = ready
		Expect(k8sClient.Status().Update(ctx, cred)).To(Succeed())

		Eventually(func(g Gomega) {
			g.Expect(mgrClient.Get(ctx, crclient.ObjectKeyFromObject(cred), cred)).To(Succeed())
			g.Expect(cred.Status.Ready).To(Equal(ready))
		}).Should(Succeed())
	})
}

// buildExpectedAuthValues constructs the expected "auth" section of Helm values
// for the given auth configuration.
func buildExpectedAuthValues(cldName string, clAuthSpec *kcmv1.ClusterAuthenticationSpec) map[string]any {
	GinkgoHelper()

	authCfg := clAuthSpec.GetAuthConfig()

	authConfCopy := authCfg.DeepCopy()
	for i := range authConfCopy.JWT {
		authConfCopy.JWT[i].Issuer.CertificateAuthority = string(clAuthCASecretData)
	}
	authData, err := yaml.Marshal(authConfCopy)
	Expect(err).NotTo(HaveOccurred())

	hash := sha256.Sum256(authData)
	val := map[string]any{
		"configSecret": map[string]any{
			"hash": hex.EncodeToString(hash[:4]),
			"key":  authConfigSecretKey,
			"name": cldName + "-auth-config",
		},
	}

	if authCfg.Anonymous != nil {
		val["configWithAnon"] = true
	}

	return val
}

// getCAPIClusterReadyConditions returns a set of CAPI Cluster conditions all
// marked as True/Succeeded, simulating a fully healthy cluster.
func getCAPIClusterReadyConditions() []metav1.Condition {
	conditionTypes := []string{
		clusterapiv1.ClusterInfrastructureReadyCondition,
		clusterapiv1.ClusterControlPlaneInitializedCondition,
		clusterapiv1.ClusterControlPlaneAvailableCondition,
		clusterapiv1.ClusterControlPlaneMachinesReadyCondition,
		clusterapiv1.ClusterWorkersAvailableCondition,
		clusterapiv1.ClusterWorkerMachinesReadyCondition,
		clusterapiv1.ClusterRemoteConnectionProbeCondition,
		clusterapiv1.ReadyCondition,
	}

	conditions := make([]metav1.Condition, 0, len(conditionTypes))
	now := metav1.Now()
	for _, ct := range conditionTypes {
		conditions = append(conditions, metav1.Condition{
			Type:               ct,
			Status:             metav1.ConditionTrue,
			Reason:             "Succeeded",
			Message:            "Condition is Ready",
			LastTransitionTime: now,
		})
	}
	return conditions
}

// buildKubeconfigFromRestConfig creates kubeconfig bytes from rest.Config.
// This is used to build a "regional" kubeconfig that points back to the same envtest API server.
func buildKubeconfigFromRestConfig(restCfg *rest.Config) []byte {
	GinkgoHelper()
	const contextName = "test-regional"

	kubeconfig := clientcmdapi.Config{
		Clusters: map[string]*clientcmdapi.Cluster{
			contextName: {
				Server:                   restCfg.Host,
				CertificateAuthorityData: restCfg.CAData,
			},
		},
		AuthInfos: map[string]*clientcmdapi.AuthInfo{
			contextName: {
				ClientCertificateData: restCfg.CertData,
				ClientKeyData:         restCfg.KeyData,
			},
		},
		Contexts: map[string]*clientcmdapi.Context{
			contextName: {
				Cluster:  contextName,
				AuthInfo: contextName,
			},
		},
		CurrentContext: contextName,
	}

	data, err := clientcmd.Write(kubeconfig)
	Expect(err).NotTo(HaveOccurred())
	return data
}

func Test_updateClusterDeploymentConditions(t *testing.T) {
	const generation = 2
	type testInput struct {
		name                   string
		currentConditions      []metav1.Condition
		expectedReadyCondition metav1.Condition
	}
	tests := []testInput{
		{
			name: "No conditions exist; should add Ready condition with Unknown status.",
			expectedReadyCondition: metav1.Condition{
				Type:               kcmv1.ReadyCondition,
				Status:             metav1.ConditionUnknown,
				Reason:             kcmv1.ProgressingReason,
				ObservedGeneration: generation,
			},
		},
		{
			name: "Some conditions exist with Unknown status; should add Ready condition with Unknown status.",
			currentConditions: []metav1.Condition{
				{
					Type:    kcmv1.CredentialReadyCondition,
					Status:  metav1.ConditionUnknown,
					Reason:  "CredentialStatusUnknown",
					Message: "Credential status is unknown",
				},
				{
					Type:               kcmv1.ReadyCondition,
					Status:             metav1.ConditionUnknown,
					Reason:             kcmv1.ProgressingReason,
					Message:            "Some old Ready condition message",
					ObservedGeneration: 1,
				},
			},
			expectedReadyCondition: metav1.Condition{
				Type:               kcmv1.ReadyCondition,
				Status:             metav1.ConditionUnknown,
				Reason:             kcmv1.ProgressingReason,
				Message:            "Credential status is unknown",
				ObservedGeneration: generation,
			},
		},
		{
			name: "Credential and Template are not Ready; should reflect both errors in Ready condition.",
			currentConditions: []metav1.Condition{
				{
					Type:    kcmv1.CredentialReadyCondition,
					Status:  metav1.ConditionFalse,
					Reason:  "SomeCredentialError",
					Message: "Some error with credentials",
				},
				{
					Type:    kcmv1.TemplateReadyCondition,
					Status:  metav1.ConditionFalse,
					Reason:  "SomeTemplateError",
					Message: "Some error with cluster template",
				},
				{
					Type:               kcmv1.ReadyCondition,
					Status:             metav1.ConditionUnknown,
					Reason:             kcmv1.ProgressingReason,
					Message:            "Some old Ready condition message",
					ObservedGeneration: 1,
				},
			},
			expectedReadyCondition: metav1.Condition{
				Type:               kcmv1.ReadyCondition,
				Status:             metav1.ConditionFalse,
				Reason:             kcmv1.FailedReason,
				Message:            "Some error with credentials. Some error with cluster template",
				ObservedGeneration: generation,
			},
		},
		{
			name: "ClusterDataSource and ClusterIdentity are not Ready; should reflect both errors in Ready condition.",
			currentConditions: []metav1.Condition{
				{
					Type:    kcmv1.CredentialReadyCondition,
					Status:  metav1.ConditionTrue,
					Reason:  kcmv1.SucceededReason,
					Message: "Credential is ready",
				},
				{
					Type:    kcmv1.TemplateReadyCondition,
					Status:  metav1.ConditionTrue,
					Reason:  kcmv1.SucceededReason,
					Message: "ClusterTemplate is ready",
				},
				{
					Type:    kcmv1.ClusterDataSourceReadyCondition,
					Status:  metav1.ConditionFalse,
					Reason:  kcmv1.FailedReason,
					Message: "Some error with cluster data source",
				},
				{
					Type:    kcmv1.ClusterAuthenticationReadyCondition,
					Status:  metav1.ConditionFalse,
					Reason:  kcmv1.FailedReason,
					Message: "Some error with cluster authentication",
				},
				{
					Type:               kcmv1.CAPIClusterSummaryCondition,
					Status:             metav1.ConditionFalse,
					Reason:             "IssuesReported",
					LastTransitionTime: metav1.Time{Time: time.Now().Add(-5 * time.Minute)},
					Message:            "InfrastructureReady: OpenStackCluster status.initialization.provisioned is false",
				},
				{
					Type:               kcmv1.ReadyCondition,
					Status:             metav1.ConditionUnknown,
					Reason:             kcmv1.ProgressingReason,
					Message:            "Some old Ready condition message",
					ObservedGeneration: 1,
				},
			},
			expectedReadyCondition: metav1.Condition{
				Type:               kcmv1.ReadyCondition,
				Status:             metav1.ConditionFalse,
				Reason:             kcmv1.FailedReason,
				Message:            "Some error with cluster data source. Some error with cluster authentication",
				ObservedGeneration: generation,
			},
		},
		{
			name: "CAPI Cluster is provisioning for 5 minutes; should reflect Progressing reason in Ready condition.",
			currentConditions: []metav1.Condition{
				{
					Type:    kcmv1.ClusterAuthenticationReadyCondition,
					Status:  metav1.ConditionTrue,
					Reason:  kcmv1.SucceededReason,
					Message: "ClusterAuthentication is ready",
				},
				{
					Type:               kcmv1.CAPIClusterSummaryCondition,
					Status:             metav1.ConditionFalse,
					Reason:             "IssuesReported",
					LastTransitionTime: metav1.Time{Time: time.Now().Add(-5 * time.Minute)},
					Message:            "InfrastructureReady: OpenStackCluster status.initialization.provisioned is false",
				},
				{
					Type:               kcmv1.ReadyCondition,
					Status:             metav1.ConditionUnknown,
					Reason:             kcmv1.ProgressingReason,
					Message:            "Some old Ready condition message",
					ObservedGeneration: 1,
				},
			},
			expectedReadyCondition: metav1.Condition{
				Type:               kcmv1.ReadyCondition,
				Status:             metav1.ConditionFalse,
				Reason:             kcmv1.ProgressingReason,
				Message:            "InfrastructureReady: OpenStackCluster status.initialization.provisioned is false",
				ObservedGeneration: generation,
			},
		},
		{
			name: "CAPI Cluster is provisioning for a long time; should still reflect Progressing reason in Ready condition.",
			currentConditions: []metav1.Condition{
				{
					Type:               kcmv1.CAPIClusterSummaryCondition,
					Status:             metav1.ConditionFalse,
					Reason:             "IssuesReported",
					LastTransitionTime: metav1.Time{Time: time.Now().Add(-5 * time.Hour)},
					Message:            "InfrastructureReady: OpenStackCluster status.initialization.provisioned is false",
				},
				{
					Type:               kcmv1.ReadyCondition,
					Status:             metav1.ConditionUnknown,
					Reason:             kcmv1.ProgressingReason,
					Message:            "Some old Ready condition message",
					ObservedGeneration: 1,
				},
			},
			expectedReadyCondition: metav1.Condition{
				Type:               kcmv1.ReadyCondition,
				Status:             metav1.ConditionFalse,
				Reason:             kcmv1.ProgressingReason,
				Message:            "InfrastructureReady: OpenStackCluster status.initialization.provisioned is false",
				ObservedGeneration: generation,
			},
		},
		{
			name: "Cluster is ready, should reflect Succeeded reason in Ready condition.",
			currentConditions: []metav1.Condition{
				{
					Type:    kcmv1.CAPIClusterSummaryCondition,
					Status:  metav1.ConditionTrue,
					Reason:  kcmv1.SucceededReason,
					Message: "Cluster is ready",
				},
				{
					Type:               kcmv1.ReadyCondition,
					Status:             metav1.ConditionUnknown,
					Reason:             kcmv1.ProgressingReason,
					Message:            "Some old Ready condition message",
					ObservedGeneration: 1,
				},
			},
			expectedReadyCondition: metav1.Condition{
				Type:               kcmv1.ReadyCondition,
				Status:             metav1.ConditionTrue,
				Reason:             kcmv1.SucceededReason,
				Message:            "Object is ready",
				ObservedGeneration: generation,
			},
		},
		{
			name: "Cluster is deleting, Ready condition should be equal to Deleting condition",
			currentConditions: []metav1.Condition{
				{
					Type:    kcmv1.DeletingCondition,
					Status:  metav1.ConditionTrue,
					Reason:  "IssuesReported",
					Message: "Some error with cluster deletion",
				},
				{
					Type:               kcmv1.ReadyCondition,
					Status:             metav1.ConditionUnknown,
					Reason:             kcmv1.ProgressingReason,
					Message:            "Some old Ready condition message",
					ObservedGeneration: 1,
				},
			},
			expectedReadyCondition: metav1.Condition{
				Type:               kcmv1.ReadyCondition,
				Status:             metav1.ConditionFalse,
				Reason:             kcmv1.DeletingReason,
				Message:            "Some error with cluster deletion",
				ObservedGeneration: generation,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := conditionsutil.UpdateReadyCondition(tt.currentConditions, generation, handleClusterDeploymentFailedConditions)
			checkReadyCondition(t, result, tt.expectedReadyCondition)
		})
	}
}

// checkReadyCondition verifies if the Ready condition in the list of all conditions matches the expected Ready condition.
func checkReadyCondition(t *testing.T, conditions []metav1.Condition, expectedReadyCondition metav1.Condition) {
	t.Helper()

	for _, cond := range conditions {
		if cond.Type == kcmv1.ReadyCondition {
			if cond.Status != expectedReadyCondition.Status || cond.Reason != expectedReadyCondition.Reason ||
				cond.Message != expectedReadyCondition.Message || cond.ObservedGeneration != expectedReadyCondition.ObservedGeneration {
				printCondition := func(c metav1.Condition) string {
					return fmt.Sprintf("{Status: %s, Reason: %s, Message: %s, ObservedGeneration: %d}", c.Status, c.Reason, c.Message, c.ObservedGeneration)
				}
				t.Errorf("Ready condition does not match expected.\nGot: %s,\nWant: %s", printCondition(cond), printCondition(expectedReadyCondition))
			}
			return
		}
	}
	t.Errorf("Ready condition not found")
}

// Test_updateServices_k8sConstraint pins what the k8s constraint does to service
// delivery: it is checked on every reconcile, not only when the webhook is off or
// when spec.template changes, and a violation holds the whole set back instead of
// deploying it (#2304).
func Test_updateServices_k8sConstraint(t *testing.T) {
	const (
		namespace  = "test-ns"
		cdName     = "test-cd"
		svcTplName = "test-svc-tpl"
	)

	clusterTpl := func(k8sVersion string) *kcmv1.ClusterTemplate {
		return &kcmv1.ClusterTemplate{
			Namespace: namespace, Name: "test-cluster-tpl",
			Status: kcmv1.ClusterTemplateStatus{KubernetesVersion: k8sVersion},
		}
	}
	svcTpl := func(constraint string) *kcmv1.ServiceTemplate {
		return &kcmv1.ServiceTemplate{
			Namespace: namespace, Name: svcTplName,
			Status: kcmv1.ServiceTemplateStatus{KubernetesConstraint: constraint},
		}
	}
	cd := func() *kcmv2.ClusterDeployment {
		return &kcmv2.ClusterDeployment{
			Namespace: namespace, Name: cdName,
			Spec: kcmv2.ClusterDeploymentSpec{
				ServiceSpec: kcmv2.ServiceSpec{
					Services: []kcmv1.Service{{Template: svcTplName, Name: "svc", Namespace: "svc-ns"}},
				},
			},
		}
	}

	for _, tt := range []struct {
		name                 string
		disabledValidationWH bool
		k8sVersion           string
		constraint           string
		noServiceTpl         bool
		wantBlocked          bool
		wantLookupErr        bool
	}{
		{
			// The reported defect: the webhook lets a service added to an existing
			// ClusterDeployment through, so the controller is the only thing left to
			// catch it - and it has to do so with the webhook enabled.
			name:        "constraint not satisfied: blocked with the webhook enabled",
			k8sVersion:  "v1.32.8",
			constraint:  "<1.30",
			wantBlocked: true,
		},
		{
			name:                 "constraint not satisfied: blocked with the webhook disabled",
			disabledValidationWH: true,
			k8sVersion:           "v1.32.8",
			constraint:           "<1.30",
			wantBlocked:          true,
		},
		{
			name:       "constraint satisfied: not blocked",
			k8sVersion: "v1.32.8",
			constraint: ">=1.30",
		},
		{
			// No version to compare against: the gate has nothing to say, which is
			// the state every shipped ClusterTemplate is in.
			name:       "ClusterTemplate declares no version: not blocked",
			constraint: "<1.30",
		},
		{
			// Not a violation but a read that failed: the services are not
			// reconciled, and the error has to reach the caller so it is tried
			// again instead of being mistaken for a permanent mismatch.
			name:          "ServiceTemplate missing: returned as an error, not swallowed",
			k8sVersion:    "v1.32.8",
			constraint:    "<1.30",
			noServiceTpl:  true,
			wantLookupErr: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			deployment := cd()
			objs := []crclient.Object{deployment}
			if !tt.noServiceTpl {
				objs = append(objs, svcTpl(tt.constraint))
			}
			c := fake.NewClientBuilder().
				WithScheme(testscheme.Scheme).
				WithObjects(objs...).
				Build()

			r := &ClusterDeploymentReconciler{
				MgmtClient:             c,
				SystemNamespace:        namespace,
				IsDisabledValidationWH: tt.disabledValidationWH,
			}

			// What updateCluster leaves behind before the services are reconciled.
			templateReady := func() {
				meta.SetStatusCondition(&deployment.Status.Conditions, metav1.Condition{
					Type: kcmv1.TemplateReadyCondition, Status: metav1.ConditionTrue, Reason: kcmv1.SucceededReason,
				})
			}
			templateReady()
			err := r.updateServices(t.Context(), clusterTpl(tt.k8sVersion), deployment)

			// The gate reports on its own condition and never touches TemplateReady.
			if tr := meta.FindStatusCondition(deployment.Status.Conditions, kcmv1.TemplateReadyCondition); tr.Status != metav1.ConditionTrue {
				t.Fatalf("expected TemplateReady to stay True, got: %+v", tr)
			}
			cond := meta.FindStatusCondition(deployment.Status.Conditions, kcmv1.ServicesK8sCompatibleCondition)

			if tt.wantLookupErr {
				if err == nil || !strings.Contains(err.Error(), "k8s constraints") {
					t.Fatalf("expected the lookup failure to be returned, got: %v", err)
				}
				// The check did not run, so it must not keep a verdict that Ready would trust.
				if cond == nil || cond.Status != metav1.ConditionUnknown {
					t.Fatalf("a failed read is not a verdict, expected Unknown, got: %+v", cond)
				}
				return
			}

			blocked := cond != nil && cond.Status == metav1.ConditionFalse && strings.Contains(cond.Message, "k8s constraint")
			if blocked != tt.wantBlocked {
				t.Fatalf("expected blocked=%v, got %v (condition: %+v, err: %v)", tt.wantBlocked, blocked, cond, err)
			}
			// Success is recorded once the resolved services pass too, which this fake
			// client never gets to, so the gate only has to leave no verdict behind.
			if !tt.wantBlocked && cond != nil {
				t.Fatalf("expected no verdict before the ServiceSet was built, got: %+v", cond)
			}

			if tt.wantBlocked {
				// Held back rather than failed: nothing retries a constraint that
				// cannot resolve itself, and no ServiceSet is left behind.
				if err != nil {
					t.Fatalf("expected no error so the reconcile is not retried, got: %v", err)
				}
				serviceSets := new(kcmv1.ServiceSetList)
				if listErr := c.List(t.Context(), serviceSets); listErr != nil {
					t.Fatalf("failed to list ServiceSets: %v", listErr)
				}
				if len(serviceSets.Items) > 0 {
					t.Fatalf("expected no ServiceSet, got %d", len(serviceSets.Items))
				}

				// Another reconcile with nothing changed must not rewrite the status.
				before := slices.Clone(deployment.Status.Conditions)
				templateReady()
				if err := r.updateServices(t.Context(), clusterTpl(tt.k8sVersion), deployment); err != nil {
					t.Fatalf("expected no error on the repeated reconcile, got: %v", err)
				}
				if !equality.Semantic.DeepEqual(before, deployment.Status.Conditions) {
					t.Fatalf("expected the conditions to stay put, before: %+v, after: %+v", before, deployment.Status.Conditions)
				}
				return
			}

			// Past the gate the service path runs on, and reaches for the provider
			// this fake client has none of. That error is the evidence the gate let
			// it through rather than returning early.
			if err == nil || !strings.Contains(err.Error(), "ServiceSet") {
				t.Fatalf("expected the reconcile to proceed into the service path, got: %v", err)
			}
		})
	}
}

// The constraint gates the cluster as well, not only its services: without the webhook,
// switching to a template whose version an already deployed service excludes has to stop in
// validateDeployOnce, or the cluster upgrades out from under that service.
func Test_validateDeployOnce_k8sConstraint(t *testing.T) {
	const (
		namespace  = "test-ns"
		svcTplName = "test-svc-tpl"
	)

	clusterTpl := &kcmv1.ClusterTemplate{
		Namespace: namespace, Name: "test-cluster-tpl",
		Status: kcmv1.ClusterTemplateStatus{Valid: true, KubernetesVersion: "v1.32.8"},
	}

	for _, tt := range []struct {
		name          string
		constraint    string
		wantViolation bool
	}{
		{
			name:          "constraint not satisfied: the cluster is held back",
			constraint:    "<1.30",
			wantViolation: true,
		},
		{
			name:       "constraint satisfied: the cluster is not held back",
			constraint: ">=1.30",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cd := &kcmv2.ClusterDeployment{
				Namespace: namespace, Name: "test-cd",
				Spec: kcmv2.ClusterDeploymentSpec{
					ServiceSpec: kcmv2.ServiceSpec{
						Services: []kcmv1.Service{{Template: svcTplName, Name: "svc", Namespace: "svc-ns"}},
					},
				},
			}
			svcTpl := &kcmv1.ServiceTemplate{
				Namespace: namespace, Name: svcTplName,
				Status: kcmv1.ServiceTemplateStatus{KubernetesConstraint: tt.constraint},
			}
			c := fake.NewClientBuilder().
				WithScheme(testscheme.Scheme).
				WithObjects(cd, svcTpl).
				Build()

			r := &ClusterDeploymentReconciler{
				MgmtClient:             c,
				SystemNamespace:        namespace,
				IsDisabledValidationWH: true,
			}

			// The providers and the Credential do not validate against this client either,
			// so the constraint is told apart by its message, not by the error being set.
			err := r.validateDeployOnce(t.Context(), clusterTpl, cd)
			violated := err != nil && strings.Contains(err.Error(), "does not satisfy k8s constraint")
			if violated != tt.wantViolation {
				t.Fatalf("expected violation=%v, got %v (err: %v)", tt.wantViolation, violated, err)
			}

			if tt.wantViolation {
				// What the caller does with it: stop the cluster short of its Helm release
				// without an error to retry.
				if err := r.validateAndPrepareCluster(t.Context(), clusterTpl, &clusterScope{cd: cd}); !errors.Is(err, errNoRetrigger) {
					t.Fatalf("expected the violation to stop the cluster, got: %v", err)
				}
			}
		})
	}
}

// status.k8sVersion is written after the validation, so a ClusterDeployment held back by the
// constraint keeps the version it was last accepted on instead of the one it was refused for.
// The counterpart - a successful reconcile propagating the version - is covered by the
// envtest spec above.
func Test_updateCluster_k8sVersionSetAfterValidation(t *testing.T) {
	const (
		namespace  = "test-ns"
		svcTplName = "test-svc-tpl"
	)

	cd := &kcmv2.ClusterDeployment{
		Namespace: namespace, Name: "test-cd",
		Spec: kcmv2.ClusterDeploymentSpec{
			ServiceSpec: kcmv2.ServiceSpec{
				Services: []kcmv1.Service{{Template: svcTplName, Name: "svc", Namespace: "svc-ns"}},
			},
		},
		Status: kcmv1.ClusterDeploymentStatus{KubernetesVersion: "v1.29.0"},
	}
	svcTpl := &kcmv1.ServiceTemplate{
		Namespace: namespace, Name: svcTplName,
		Status: kcmv1.ServiceTemplateStatus{KubernetesConstraint: "<1.30"},
	}
	clusterTpl := &kcmv1.ClusterTemplate{
		Namespace: namespace, Name: "test-cluster-tpl",
		Status: kcmv1.ClusterTemplateStatus{Valid: true, KubernetesVersion: "v1.32.8"},
	}

	c := fake.NewClientBuilder().
		WithScheme(testscheme.Scheme).
		WithObjects(cd, svcTpl).
		Build()

	r := &ClusterDeploymentReconciler{
		MgmtClient:             c,
		SystemNamespace:        namespace,
		IsDisabledValidationWH: true,
	}

	res, err := r.updateCluster(t.Context(), clusterTpl, &clusterScope{cd: cd})
	if err != nil {
		t.Fatalf("expected no error so the violation is not retried, got: %v", err)
	}
	if !res.IsZero() {
		t.Fatalf("expected no requeue, got: %+v", res)
	}
	if cd.Status.KubernetesVersion != "v1.29.0" {
		t.Fatalf("expected the status to keep v1.29.0, got: %s", cd.Status.KubernetesVersion)
	}
}

// An upgrade chain puts its own intermediate templates into the ServiceSet, and validating
// the requested services never sees them: asking for C over a chain A -> B -> C deploys B
// first, whatever B's k8s constraint says (#3153).
// An upgrade chain puts its own intermediate templates into the ServiceSet, and validating
// the requested services never sees them: asking for C over a chain A -> B -> C deploys B
// first, whatever B's k8s constraint says (#3153).
func Test_updateServices_k8sConstraintOnUpgradeChain(t *testing.T) {
	const (
		namespace = "test-ns"
		cdName    = "test-cd"
		svcName   = "svc"
		svcNs     = "svc-ns"
		chainName = "test-chain"
	)

	svcTpl := func(name, version, constraint string) *kcmv1.ServiceTemplate {
		return &kcmv1.ServiceTemplate{
			Namespace: namespace, Name: name,
			Spec:   kcmv1.ServiceTemplateSpec{Version: version},
			Status: kcmv1.ServiceTemplateStatus{Valid: true, KubernetesConstraint: constraint},
		}
	}

	for _, tt := range []struct {
		name          string
		hopConstraint string
		withDisabled  bool
		wantBlocked   bool
	}{
		{
			name:          "incompatible intermediate hop: held back",
			hopConstraint: "<1.30",
			wantBlocked:   true,
		},
		{
			name:          "compatible intermediate hop: deployed",
			hopConstraint: ">=1.30",
		},
		{
			// A disabled service keeps its entry in the ServiceSet at the version it
			// sits on, and the requested-template check skips it. Checking it here
			// would hold back every other service over a service nobody deploys.
			name:          "incompatible template of a disabled service: ignored",
			hopConstraint: ">=1.30",
			withDisabled:  true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			services := []kcmv1.Service{{
				Template: "tpl-c", TemplateChain: chainName, Name: svcName, Namespace: svcNs,
			}}
			stored := []kcmv1.ServiceWithValues{{
				Name: svcName, Namespace: svcNs, Template: "tpl-a", Version: "1.0.0",
			}}
			deployed := []kcmv1.ServiceState{{
				Name: svcName, Namespace: svcNs, Template: "tpl-a",
				Version: "1.0.0", State: kcmv1.ServiceStateDeployed,
			}}
			if tt.withDisabled {
				services = append(services, kcmv1.Service{
					Template: "tpl-off", Name: "svc-off", Namespace: svcNs, Disable: true,
				})
				stored = append(stored, kcmv1.ServiceWithValues{
					Name: "svc-off", Namespace: svcNs, Template: "tpl-off", Version: "1.0.0",
				})
				deployed = append(deployed, kcmv1.ServiceState{
					Name: "svc-off", Namespace: svcNs, Template: "tpl-off",
					Version: "1.0.0", State: kcmv1.ServiceStateDeployed,
				})
			}

			cd := &kcmv2.ClusterDeployment{
				Namespace: namespace, Name: cdName,
				Spec: kcmv2.ClusterDeploymentSpec{
					ServiceSpec: kcmv2.ServiceSpec{Services: services},
				},
				// What the chain hops are measured against.
				Status: kcmv1.ClusterDeploymentStatus{KubernetesVersion: "v1.32.8"},
			}
			chain := &kcmv1.ServiceTemplateChain{
				Namespace: namespace, Name: chainName,
				Spec: kcmv1.TemplateChainSpec{SupportedTemplates: []kcmv1.SupportedTemplate{
					{Name: "tpl-a", AvailableUpgrades: []kcmv1.AvailableUpgrade{{Name: "tpl-b"}}},
					{Name: "tpl-b", AvailableUpgrades: []kcmv1.AvailableUpgrade{{Name: "tpl-c"}}},
					{Name: "tpl-c"},
				}},
			}
			// A is deployed; without that the hop counts as in flight and is not picked.
			serviceSet := &kcmv1.ServiceSet{
				Namespace: namespace, Name: cdName,
				Spec:   kcmv1.ServiceSetSpec{Cluster: cdName, Services: stored},
				Status: kcmv1.ServiceSetStatus{Services: deployed},
			}
			provider := &kcmv1.StateManagementProvider{
				Name: kubeutil.DefaultStateManagementProvider,
				Spec: kcmv1.StateManagementProviderSpec{
					Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"provider": "test"}},
				},
			}

			c := fake.NewClientBuilder().
				WithScheme(testscheme.Scheme).
				WithObjects(cd, chain, serviceSet, provider,
					svcTpl("tpl-a", "1.0.0", ""),
					svcTpl("tpl-b", "2.0.0", tt.hopConstraint),
					svcTpl("tpl-c", "3.0.0", ""),
					svcTpl("tpl-off", "1.0.0", "<1.30")).
				WithStatusSubresource(&kcmv1.ServiceSet{}).
				WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
				Build()

			r := &ClusterDeploymentReconciler{MgmtClient: c, SystemNamespace: namespace}

			clusterTpl := &kcmv1.ClusterTemplate{
				Namespace: namespace, Name: "test-cluster-tpl",
				Status: kcmv1.ClusterTemplateStatus{Valid: true, KubernetesVersion: "v1.32.8"},
			}
			err := r.updateServices(t.Context(), clusterTpl, cd)

			got := new(kcmv1.ServiceSet)
			if getErr := c.Get(t.Context(), crclient.ObjectKeyFromObject(serviceSet), got); getErr != nil {
				t.Fatalf("failed to get the ServiceSet: %v", getErr)
			}
			template := func(name string) string {
				for _, svc := range got.Spec.Services {
					if svc.Name == name {
						return svc.Template
					}
				}
				return ""
			}
			cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.ServicesK8sCompatibleCondition)

			if tt.wantBlocked {
				// Held back, not failed: nothing retries a constraint that cannot resolve itself.
				if err != nil {
					t.Fatalf("expected no error so the reconcile is not retried, got: %v", err)
				}
				if cond == nil || cond.Status != metav1.ConditionFalse || !strings.Contains(cond.Message, "tpl-b") {
					t.Fatalf("expected the condition to name the offending hop, got: %+v", cond)
				}
				if got := template(svcName); got != "tpl-a" {
					t.Fatalf("expected the ServiceSet to keep tpl-a, got: %s", got)
				}

				// Nothing changed, so a second pass must not rewrite the status or
				// warn again: the verdict is reached once, not flipped on the way.
				before := slices.Clone(cd.Status.Conditions)
				if err := r.updateServices(t.Context(), clusterTpl, cd); err != nil {
					t.Fatalf("expected no error on the repeated reconcile, got: %v", err)
				}
				if !equality.Semantic.DeepEqual(before, cd.Status.Conditions) {
					t.Fatalf("expected the conditions to stay put, before: %+v, after: %+v", before, cd.Status.Conditions)
				}
				return
			}

			if err != nil {
				t.Fatalf("expected the upgrade to proceed, got: %v", err)
			}
			// The hop, not the requested template: that is what the chain prescribes.
			if got := template(svcName); got != "tpl-b" {
				t.Fatalf("expected the ServiceSet to move to tpl-b, got: %s", got)
			}
			if cond == nil || cond.Status != metav1.ConditionTrue {
				t.Fatalf("expected the condition to be True once everything passed, got: %+v", cond)
			}
		})
	}
}

// The ServiceSet needing no update does not mean its services are still compatible: the
// version they are measured against moves with the cluster, so a hop that was fine when it
// was picked can stop being fine while it sits there (#3183 review).
func Test_updateServices_k8sConstraintOnUnchangedServiceSet(t *testing.T) {
	const (
		namespace = "test-ns"
		cdName    = "test-cd"
		svcName   = "svc"
		svcNs     = "svc-ns"
		chainName = "test-chain"
	)

	svcTpl := func(name, version, constraint string) *kcmv1.ServiceTemplate {
		return &kcmv1.ServiceTemplate{
			Namespace: namespace, Name: name,
			Spec:   kcmv1.ServiceTemplateSpec{Version: version},
			Status: kcmv1.ServiceTemplateStatus{Valid: true, KubernetesConstraint: constraint},
		}
	}

	cd := &kcmv2.ClusterDeployment{
		Namespace: namespace, Name: cdName,
		Spec: kcmv2.ClusterDeploymentSpec{
			ServiceSpec: kcmv2.ServiceSpec{Services: []kcmv1.Service{{
				Template: "tpl-c", TemplateChain: chainName, Name: svcName, Namespace: svcNs,
			}}},
		},
		Status: kcmv1.ClusterDeploymentStatus{KubernetesVersion: "v1.29.0"},
	}
	chain := &kcmv1.ServiceTemplateChain{
		Namespace: namespace, Name: chainName,
		Spec: kcmv1.TemplateChainSpec{SupportedTemplates: []kcmv1.SupportedTemplate{
			{Name: "tpl-a", AvailableUpgrades: []kcmv1.AvailableUpgrade{{Name: "tpl-b"}}},
			{Name: "tpl-b", AvailableUpgrades: []kcmv1.AvailableUpgrade{{Name: "tpl-c"}}},
			{Name: "tpl-c"},
		}},
	}
	serviceSet := &kcmv1.ServiceSet{
		Namespace: namespace, Name: cdName,
		Spec: kcmv1.ServiceSetSpec{Cluster: cdName, Services: []kcmv1.ServiceWithValues{{
			Name: svcName, Namespace: svcNs, Template: "tpl-a", Version: "1.0.0",
		}}},
		Status: kcmv1.ServiceSetStatus{Services: []kcmv1.ServiceState{{
			Name: svcName, Namespace: svcNs, Template: "tpl-a",
			Version: "1.0.0", State: kcmv1.ServiceStateDeployed,
		}}},
	}
	provider := &kcmv1.StateManagementProvider{
		Name: kubeutil.DefaultStateManagementProvider,
		Spec: kcmv1.StateManagementProviderSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"provider": "test"}},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(testscheme.Scheme).
		WithObjects(cd, chain, serviceSet, provider,
			svcTpl("tpl-a", "1.0.0", ""),
			svcTpl("tpl-b", "2.0.0", "<1.30"),
			svcTpl("tpl-c", "3.0.0", "")).
		WithStatusSubresource(&kcmv1.ServiceSet{}).
		WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
		Build()

	r := &ClusterDeploymentReconciler{MgmtClient: c, SystemNamespace: namespace}
	clusterTpl := &kcmv1.ClusterTemplate{
		Namespace: namespace, Name: "test-cluster-tpl",
		Status: kcmv1.ClusterTemplateStatus{Valid: true, KubernetesVersion: "v1.29.0"},
	}

	// v1.29 satisfies the hop, so it is picked and written.
	if err := r.updateServices(t.Context(), clusterTpl, cd); err != nil {
		t.Fatalf("expected the hop to be accepted on v1.29.0, got: %v", err)
	}
	stored := new(kcmv1.ServiceSet)
	if err := c.Get(t.Context(), crclient.ObjectKeyFromObject(serviceSet), stored); err != nil {
		t.Fatalf("failed to get the ServiceSet: %v", err)
	}
	if got := stored.Spec.Services[0].Template; got != "tpl-b" {
		t.Fatalf("expected the ServiceSet to move to tpl-b, got: %s", got)
	}

	// The cluster moves on while the hop sits there; the ServiceSet itself needs no update.
	cd.Status.KubernetesVersion = "v1.32.8"
	clusterTpl.Status.KubernetesVersion = "v1.32.8"

	if err := r.updateServices(t.Context(), clusterTpl, cd); err != nil {
		t.Fatalf("expected no error so the reconcile is not retried, got: %v", err)
	}
	cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.ServicesK8sCompatibleCondition)
	if cond == nil || cond.Status != metav1.ConditionFalse || !strings.Contains(cond.Message, "tpl-b") {
		t.Fatalf("expected the unchanged ServiceSet to be reported incompatible, got: %+v", cond)
	}
}

// A constraint on a chain hop that cannot be parsed is not a verdict: the services are left
// alone, the error is returned so the reconcile is retried, and the previous verdict is
// replaced with Unknown rather than left standing as confirmed compatibility.
func Test_updateServices_k8sConstraintUnreadableOnUpgradeChain(t *testing.T) {
	const (
		namespace = "test-ns"
		cdName    = "test-cd"
		svcName   = "svc"
		svcNs     = "svc-ns"
		chainName = "test-chain"
	)

	svcTpl := func(name, version, constraint string) *kcmv1.ServiceTemplate {
		return &kcmv1.ServiceTemplate{
			Namespace: namespace, Name: name,
			Spec:   kcmv1.ServiceTemplateSpec{Version: version},
			Status: kcmv1.ServiceTemplateStatus{Valid: true, KubernetesConstraint: constraint},
		}
	}

	cd := &kcmv2.ClusterDeployment{
		Namespace: namespace, Name: cdName,
		Spec: kcmv2.ClusterDeploymentSpec{
			ServiceSpec: kcmv2.ServiceSpec{Services: []kcmv1.Service{{
				Template: "tpl-c", TemplateChain: chainName, Name: svcName, Namespace: svcNs,
			}}},
		},
		Status: kcmv1.ClusterDeploymentStatus{KubernetesVersion: "v1.32.8"},
	}
	// What an earlier pass left behind, and what must not survive a check that did not run.
	meta.SetStatusCondition(&cd.Status.Conditions, metav1.Condition{
		Type: kcmv1.ServicesK8sCompatibleCondition, Status: metav1.ConditionTrue, Reason: kcmv1.SucceededReason,
	})

	chain := &kcmv1.ServiceTemplateChain{
		Namespace: namespace, Name: chainName,
		Spec: kcmv1.TemplateChainSpec{SupportedTemplates: []kcmv1.SupportedTemplate{
			{Name: "tpl-a", AvailableUpgrades: []kcmv1.AvailableUpgrade{{Name: "tpl-b"}}},
			{Name: "tpl-b", AvailableUpgrades: []kcmv1.AvailableUpgrade{{Name: "tpl-c"}}},
			{Name: "tpl-c"},
		}},
	}
	serviceSet := &kcmv1.ServiceSet{
		Namespace: namespace, Name: cdName,
		Spec: kcmv1.ServiceSetSpec{Cluster: cdName, Services: []kcmv1.ServiceWithValues{{
			Name: svcName, Namespace: svcNs, Template: "tpl-a", Version: "1.0.0",
		}}},
		Status: kcmv1.ServiceSetStatus{Services: []kcmv1.ServiceState{{
			Name: svcName, Namespace: svcNs, Template: "tpl-a",
			Version: "1.0.0", State: kcmv1.ServiceStateDeployed,
		}}},
	}
	provider := &kcmv1.StateManagementProvider{
		Name: kubeutil.DefaultStateManagementProvider,
		Spec: kcmv1.StateManagementProviderSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"provider": "test"}},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(testscheme.Scheme).
		WithObjects(cd, chain, serviceSet, provider,
			svcTpl("tpl-a", "1.0.0", ""),
			svcTpl("tpl-b", "2.0.0", "not-a-constraint"), // only the hop carries it
			svcTpl("tpl-c", "3.0.0", "")).
		WithStatusSubresource(&kcmv1.ServiceSet{}).
		WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
		Build()

	r := &ClusterDeploymentReconciler{MgmtClient: c, SystemNamespace: namespace}

	err := r.updateServices(t.Context(), &kcmv1.ClusterTemplate{
		Namespace: namespace, Name: "test-cluster-tpl",
		Status: kcmv1.ClusterTemplateStatus{Valid: true, KubernetesVersion: "v1.32.8"},
	}, cd)

	if err == nil || !strings.Contains(err.Error(), "k8s constraints") {
		t.Fatalf("expected the failure to be returned so the reconcile is retried, got: %v", err)
	}
	cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.ServicesK8sCompatibleCondition)
	if cond == nil || cond.Status != metav1.ConditionUnknown || cond.Reason != kcmv1.ProgressingReason {
		t.Fatalf("a check that did not run is not a verdict, expected Unknown, got: %+v", cond)
	}

	stored := new(kcmv1.ServiceSet)
	if getErr := c.Get(t.Context(), crclient.ObjectKeyFromObject(serviceSet), stored); getErr != nil {
		t.Fatalf("failed to get the ServiceSet: %v", getErr)
	}
	if got := stored.Spec.Services[0].Template; got != "tpl-a" {
		t.Fatalf("expected the ServiceSet to be left alone, got: %s", got)
	}
}

func Test_detectHelmChartNameChange(t *testing.T) {
	const (
		cdName      = "test-cd"
		cdNamespace = "default"
	)

	tests := []struct {
		name                  string
		existingHelmRelease   *helmcontrollerv2.HelmRelease
		templateChartRef      *helmcontrollerv2.CrossNamespaceSourceReference
		clientInterceptor     *interceptor.Funcs
		expectConditionSet    bool
		expectConditionStatus metav1.ConditionStatus
		preExistingCondition  bool // whether to pre-set the HelmChartNameChanged condition
		expectError           bool
	}{
		{
			name:                "no existing HelmRelease, no condition set",
			existingHelmRelease: nil,
			templateChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
				Kind: "HelmChart",
				Name: "some-chart",
			},
			expectConditionSet: false,
		},
		{
			name: "chart name unchanged, no condition set",
			existingHelmRelease: &helmcontrollerv2.HelmRelease{
				Name:      cdName,
				Namespace: cdNamespace,
				Spec: helmcontrollerv2.HelmReleaseSpec{
					ChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
						Kind: "HelmChart",
						Name: "same-chart",
					},
				},
			},
			templateChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
				Kind: "HelmChart",
				Name: "same-chart",
			},
			expectConditionSet: false,
		},
		{
			name: "chart name changed, condition should be set",
			existingHelmRelease: &helmcontrollerv2.HelmRelease{
				Name:      cdName,
				Namespace: cdNamespace,
				Spec: helmcontrollerv2.HelmReleaseSpec{
					ChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
						Kind: "HelmChart",
						Name: "old-chart",
					},
				},
			},
			templateChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
				Kind: "HelmChart",
				Name: "new-chart",
			},
			expectConditionSet:    true,
			expectConditionStatus: metav1.ConditionTrue,
		},
		{
			name: "existing HelmRelease has nil ChartRef, no condition set",
			existingHelmRelease: &helmcontrollerv2.HelmRelease{
				Name:      cdName,
				Namespace: cdNamespace,
				Spec:      helmcontrollerv2.HelmReleaseSpec{},
			},
			templateChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
				Kind: "HelmChart",
				Name: "new-chart",
			},
			expectConditionSet: false,
		},
		{
			name:             "template has nil ChartRef, method returns early",
			templateChartRef: nil,
			existingHelmRelease: &helmcontrollerv2.HelmRelease{
				Name:      cdName,
				Namespace: cdNamespace,
				Spec: helmcontrollerv2.HelmReleaseSpec{
					ChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
						Kind: "HelmChart",
						Name: "old-chart",
					},
				},
			},
			expectConditionSet: false,
		},
		{
			name: "chart name back to same, pre-existing condition should be removed",
			existingHelmRelease: &helmcontrollerv2.HelmRelease{
				Name:      cdName,
				Namespace: cdNamespace,
				Spec: helmcontrollerv2.HelmReleaseSpec{
					ChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
						Kind: "HelmChart",
						Name: "same-chart",
					},
				},
			},
			templateChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
				Kind: "HelmChart",
				Name: "same-chart",
			},
			preExistingCondition: true,
			expectConditionSet:   false,
		},
		{
			name: "transient Get error should return error",
			clientInterceptor: &interceptor.Funcs{
				Get: func(_ context.Context, _ crclient.WithWatch, _ crclient.ObjectKey, obj crclient.Object, _ ...crclient.GetOption) error {
					if _, ok := obj.(*helmcontrollerv2.HelmRelease); ok {
						return errors.New("transient API server error")
					}
					return nil
				},
			},
			templateChartRef: &helmcontrollerv2.CrossNamespaceSourceReference{
				Kind: "HelmChart",
				Name: "some-chart",
			},
			expectConditionSet: false,
			expectError:        true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var existingObjects []runtime.Object
			if tt.existingHelmRelease != nil {
				existingObjects = append(existingObjects, tt.existingHelmRelease)
			}

			clientBuilder := fake.NewClientBuilder().
				WithScheme(testscheme.Scheme).
				WithRuntimeObjects(existingObjects...)
			if tt.clientInterceptor != nil {
				clientBuilder = clientBuilder.WithInterceptorFuncs(*tt.clientInterceptor)
			}
			c := clientBuilder.Build()

			cd := &kcmv2.ClusterDeployment{
				Name:      cdName,
				Namespace: cdNamespace,
			}

			if tt.preExistingCondition {
				meta.SetStatusCondition(&cd.Status.Conditions, metav1.Condition{
					Type:    kcmv1.HelmChartNameChangedCondition,
					Status:  metav1.ConditionTrue,
					Reason:  kcmv1.HelmChartNameChangedReason,
					Message: "previously set",
				})
			}

			clusterTpl := &kcmv1.ClusterTemplate{
				Status: kcmv1.ClusterTemplateStatus{
					TemplateStatusCommon: kcmv1.TemplateStatusCommon{
						ChartRef: tt.templateChartRef,
					},
				},
			}

			r := &ClusterDeploymentReconciler{
				MgmtClient: c,
			}

			err := r.detectHelmChartNameChange(t.Context(), cd, clusterTpl)
			if tt.expectError {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.HelmChartNameChangedCondition)
			if tt.expectConditionSet {
				if cond == nil {
					t.Fatalf("expected %s condition to be set, but it was not", kcmv1.HelmChartNameChangedCondition)
				}
				if cond.Status != tt.expectConditionStatus {
					t.Errorf("expected condition status %s, got %s", tt.expectConditionStatus, cond.Status)
				}
				if cond.Reason != kcmv1.HelmChartNameChangedReason {
					t.Errorf("expected condition reason %s, got %s", kcmv1.HelmChartNameChangedReason, cond.Reason)
				}
			} else if cond != nil {
				t.Errorf("expected %s condition to not be set, but got: %+v", kcmv1.HelmChartNameChangedCondition, cond)
			}
		})
	}
}

func Test_fillClusterAuditPolicyValues(t *testing.T) {
	cdName := "test-cd"
	r := &ClusterDeploymentReconciler{}

	tests := []struct {
		name           string
		scope          *clusterScope
		values         map[string]any
		expectedValues map[string]any
	}{
		{
			name: "audit nil - policyRef removed but other audit values preserved",
			scope: &clusterScope{
				audit: nil,
				cd:    &kcmv2.ClusterDeployment{Name: cdName},
			},
			values: map[string]any{
				"audit": map[string]any{
					"policyRef": map[string]any{"name": "old", "key": "old", "hash": "old"},
					"logPath":   "/var/log/audit",
				},
			},
			expectedValues: map[string]any{
				"audit": map[string]any{
					"logPath": "/var/log/audit",
				},
			},
		},
		{
			name: "audit.policy nil - policyRef removed but other audit values preserved",
			scope: &clusterScope{
				audit: &auditConfig{policy: nil},
				cd:    &kcmv2.ClusterDeployment{Name: cdName},
			},
			values: map[string]any{
				"audit": map[string]any{
					"policyRef": map[string]any{"name": "old"},
					"logPath":   "-",
				},
			},
			expectedValues: map[string]any{
				"audit": map[string]any{
					"logPath": "-",
				},
			},
		},
		{
			name: "audit nil - no audit key in values, nothing happens",
			scope: &clusterScope{
				audit: nil,
				cd:    &kcmv2.ClusterDeployment{Name: cdName},
			},
			values:         map[string]any{"foo": "bar"},
			expectedValues: map[string]any{"foo": "bar"},
		},
		{
			name: "audit with policy - policyRef is set, existing audit values preserved",
			scope: &clusterScope{
				audit: &auditConfig{policy: &auditv1.Policy{}, hash: "abc123"},
				cd:    &kcmv2.ClusterDeployment{Name: cdName},
			},
			values: map[string]any{
				"audit": map[string]any{
					"logPath": "/var/log/audit.log",
				},
			},
			expectedValues: map[string]any{
				"audit": map[string]any{
					"logPath": "/var/log/audit.log",
					"policyRef": map[string]any{
						"name": cdName + "-audit-policy",
						"key":  "policy",
						"hash": "abc123",
					},
				},
			},
		},
		{
			name: "audit with policy - no existing audit key, audit map created",
			scope: &clusterScope{
				audit: &auditConfig{policy: &auditv1.Policy{}, hash: "def456"},
				cd:    &kcmv2.ClusterDeployment{Name: cdName},
			},
			values: map[string]any{},
			expectedValues: map[string]any{
				"audit": map[string]any{
					"policyRef": map[string]any{
						"name": cdName + "-audit-policy",
						"key":  "policy",
						"hash": "def456",
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r.fillClusterAuditPolicyValues(tt.scope, tt.values)
			if !reflect.DeepEqual(tt.values, tt.expectedValues) {
				t.Errorf("expected values %v, got %v", tt.expectedValues, tt.values)
			}
		})
	}
}

func Test_getClusterScope(t *testing.T) {
	const (
		namespace      = "test-ns"
		credName       = "test-cred"
		auditName      = "test-audit-policy"
		authName       = "test-auth"
		dsName         = "test-datasource"
		rbacPolicyName = "test-rbac-policy"
	)

	baseCred := &kcmv1.Credential{
		Name:      credName,
		Namespace: namespace,
		Spec: kcmv1.CredentialSpec{
			IdentityRef: &corev1.ObjectReference{
				APIVersion: "infrastructure.cluster.x-k8s.io/v1beta2",
				Kind:       "AWSClusterStaticIdentity",
				Name:       "foo",
			},
		},
	}

	validAuditPolicy := &kcmv1.ClusterAuditPolicy{
		Name:      auditName,
		Namespace: namespace,
		Spec:      *customAuditPolicy(),
	}

	invalidAuditPolicy := &kcmv1.ClusterAuditPolicy{
		Name:      auditName,
		Namespace: namespace,
		Spec: kcmv1.ClusterAuditPolicySpec{
			Policy: kcmv1.Policy{
				Rules: []auditv1.PolicyRule{
					{
						Level: "wrong",
					},
				},
			},
		},
	}

	clusterAuth := &kcmv1.ClusterAuthentication{
		Name:      authName,
		Namespace: namespace,
		Spec:      *authConfiguration,
	}

	invalidClusterAuth := &kcmv1.ClusterAuthentication{
		Name:      authName,
		Namespace: namespace,
		Spec:      *invalidAuthConfiguration,
	}

	baseDataSource := &kcmv1.DataSource{
		Name:      dsName,
		Namespace: namespace,
	}

	validRBACPolicy := &kcmv1.RBACPolicy{
		Name:      rbacPolicyName,
		Namespace: namespace,
		Spec: kcmv1.RBACPolicySpec{
			Bindings: []kcmv1.RBACPolicyBinding{
				{Name: "compute-admin", ClusterRole: "admin"},
			},
		},
	}

	invalidRBACPolicy := &kcmv1.RBACPolicy{
		Name:      rbacPolicyName,
		Namespace: namespace,
		Spec: kcmv1.RBACPolicySpec{
			Bindings: []kcmv1.RBACPolicyBinding{
				{Name: "compute-admin", ClusterRole: "admin"},
				{Name: "compute-admin", ClusterRole: "view"},
			},
		},
	}

	tests := []struct {
		name                   string
		cd                     *kcmv2.ClusterDeployment
		objects                []crclient.Object
		isDisabledValidationWH bool
		expectErrMsg           string
		expectConditionType    string
		expectConditionStatus  metav1.ConditionStatus
	}{
		{
			name: "missing credential sets CredentialReady=False and persists status",
			cd: &kcmv2.ClusterDeployment{
				Name: "test-cd", Namespace: namespace,
				Spec: kcmv2.ClusterDeploymentSpec{Credential: credName},
			},
			objects:               nil,
			expectErrMsg:          fmt.Sprintf("failed to get Credential %s/%s: credentials.k0rdent.mirantis.com \"%s\" not found", namespace, credName, credName),
			expectConditionType:   kcmv1.CredentialReadyCondition,
			expectConditionStatus: metav1.ConditionFalse,
		},
		{
			name: "missing DataSource sets DataSourceReady=False and persists status",
			cd: &kcmv2.ClusterDeployment{
				Name: "test-cd", Namespace: namespace,
				Spec: kcmv2.ClusterDeploymentSpec{
					Credential: credName,
					DataSource: dsName,
				},
			},
			objects:               []crclient.Object{baseCred},
			expectErrMsg:          fmt.Sprintf("failed to get DataSource %s/%s: datasources.k0rdent.mirantis.com \"%s\" not found", namespace, dsName, dsName),
			expectConditionType:   kcmv1.DataSourceReadyCondition,
			expectConditionStatus: metav1.ConditionFalse,
		},
		{
			name: "missing ClusterAuthentication sets ClusterAuthenticationReady=False and persists status",
			cd: &kcmv2.ClusterDeployment{
				Name: "test-cd", Namespace: namespace,
				Spec: kcmv2.ClusterDeploymentSpec{
					Credential:  credName,
					ClusterAuth: authName,
				},
			},
			objects:               []crclient.Object{baseCred},
			expectErrMsg:          fmt.Sprintf("failed to get ClusterAuthentication %s/%s: clusterauthentications.k0rdent.mirantis.com \"%s\" not found", namespace, authName, authName),
			expectConditionType:   kcmv1.ClusterAuthenticationReadyCondition,
			expectConditionStatus: metav1.ConditionFalse,
		},
		{
			name: "invalid ClusterAuthentication with disabled webhook sets ClusterAuthentication=False and returns errNoRetrigger",
			cd: &kcmv2.ClusterDeployment{
				Name: "test-cd", Namespace: namespace,
				Spec: kcmv2.ClusterDeploymentSpec{
					Credential:  credName,
					ClusterAuth: authName,
				},
			},
			objects:                []crclient.Object{baseCred, invalidClusterAuth},
			isDisabledValidationWH: true,
			expectErrMsg:           "validation failed with webhooks disabled, will not retrigger",
			expectConditionType:    kcmv1.ClusterAuthenticationReadyCondition,
			expectConditionStatus:  metav1.ConditionFalse,
		},
		{
			name: "missing ClusterAuditPolicy sets ClusterAuditPolicyReady=False and persists status",
			cd: &kcmv2.ClusterDeployment{
				Name: "test-cd", Namespace: namespace,
				Spec: kcmv2.ClusterDeploymentSpec{
					Credential:  credName,
					AuditPolicy: auditName,
				},
			},
			objects:               []crclient.Object{baseCred},
			expectErrMsg:          fmt.Sprintf("failed to get ClusterAuditPolicy %s/%s: clusterauditpolicies.k0rdent.mirantis.com \"%s\" not found", namespace, auditName, auditName),
			expectConditionType:   kcmv1.ClusterAuditPolicyReadyCondition,
			expectConditionStatus: metav1.ConditionFalse,
		},
		{
			name: "invalid ClusterAuditPolicy with disabled webhook sets ClusterAuditPolicyReady=False and returns errNoRetrigger",
			cd: &kcmv2.ClusterDeployment{
				Name: "test-cd", Namespace: namespace,
				Spec: kcmv2.ClusterDeploymentSpec{
					Credential:  credName,
					AuditPolicy: auditName,
				},
			},
			objects:                []crclient.Object{baseCred, invalidAuditPolicy},
			isDisabledValidationWH: true,
			expectErrMsg:           "validation failed with webhooks disabled, will not retrigger",
			expectConditionType:    kcmv1.ClusterAuditPolicyReadyCondition,
			expectConditionStatus:  metav1.ConditionFalse,
		},
		{
			// the condition is owned by revokeRBACPolicy, which reports the dangling name only
			// once it knows nothing is left granted in the child cluster
			name: "missing RBACPolicy does not fail the scope",
			cd: &kcmv2.ClusterDeployment{
				Name: "test-cd", Namespace: namespace,
				Spec: kcmv2.ClusterDeploymentSpec{
					Credential: credName,
					RBACPolicy: rbacPolicyName,
				},
			},
			objects: []crclient.Object{baseCred},
		},
		{
			name: "invalid RBACPolicy with disabled webhook sets RBACPolicyReady=False and returns errNoRetrigger",
			cd: &kcmv2.ClusterDeployment{
				Name: "test-cd", Namespace: namespace,
				Spec: kcmv2.ClusterDeploymentSpec{
					Credential: credName,
					RBACPolicy: rbacPolicyName,
				},
			},
			objects:                []crclient.Object{baseCred, invalidRBACPolicy},
			isDisabledValidationWH: true,
			expectErrMsg:           "validation failed with webhooks disabled, will not retrigger",
			expectConditionType:    kcmv1.RBACPolicyReadyCondition,
			expectConditionStatus:  metav1.ConditionFalse,
		},
		{
			name: "all references exist returns scope successfully",
			cd: &kcmv2.ClusterDeployment{
				Name: "test-cd", Namespace: namespace,
				Spec: kcmv2.ClusterDeploymentSpec{
					Credential:  credName,
					DataSource:  dsName,
					ClusterAuth: authName,
					AuditPolicy: auditName,
					RBACPolicy:  rbacPolicyName,
				},
			},
			objects: []crclient.Object{baseCred, baseDataSource, clusterAuth, validAuditPolicy, validRBACPolicy},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			objects := make([]crclient.Object, 0, len(tt.objects)+1)
			objects = append(objects, tt.cd.DeepCopy())
			objects = append(objects, tt.objects...)

			c := fake.NewClientBuilder().
				WithScheme(testscheme.Scheme).
				WithObjects(objects...).
				WithStatusSubresource(&kcmv2.ClusterDeployment{}).
				Build()

			r := &ClusterDeploymentReconciler{
				MgmtClient:             c,
				IsDisabledValidationWH: tt.isDisabledValidationWH,
			}

			cd := &kcmv2.ClusterDeployment{}
			if err := c.Get(t.Context(), crclient.ObjectKeyFromObject(tt.cd), cd); err != nil {
				t.Fatalf("failed to get ClusterDeployment: %v", err)
			}

			scope, err := r.getClusterScope(ctx, cd)

			if tt.expectErrMsg != "" {
				if err.Error() != tt.expectErrMsg {
					t.Fatalf("expected error message '%s', got: '%s'", tt.expectErrMsg, err.Error())
				}

				cond := meta.FindStatusCondition(cd.Status.Conditions, tt.expectConditionType)
				if cond == nil {
					t.Fatalf("expected condition %s to be persisted, but it was not found", tt.expectConditionType)
				}
				if cond.Status != tt.expectConditionStatus {
					t.Errorf("expected condition status %s, got %s", tt.expectConditionStatus, cond.Status)
				}
				if scope != nil {
					t.Error("expected nil scope on error")
				}
			} else {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if scope == nil {
					t.Fatal("expected non-nil scope")
				}
				if scope.cd != cd {
					t.Error("scope.cd does not match input ClusterDeployment")
				}
				if tt.expectConditionType != "" {
					cond := meta.FindStatusCondition(cd.Status.Conditions, tt.expectConditionType)
					if cond == nil {
						t.Fatalf("expected condition %s to be set, but it was not found", tt.expectConditionType)
					}
					if cond.Status != tt.expectConditionStatus {
						t.Errorf("expected condition status %s, got %s", tt.expectConditionStatus, cond.Status)
					}
				}
			}
		})
	}

	t.Run("an RBACPolicy failure before the sync reports the failure and keeps the grant marker", func(t *testing.T) {
		g := NewWithT(t)
		cd := &kcmv2.ClusterDeployment{
			Name: "test-cd", Namespace: namespace,
			Spec: kcmv2.ClusterDeploymentSpec{
				Credential: credName,
				RBACPolicy: rbacPolicyName,
			},
		}
		// an earlier reconcile already granted part of the policy
		cd.Status.RBACPolicy = kcmv1.RBACPolicyStatus{Grant: kcmv1.RBACPolicyGrantedState}
		meta.SetStatusCondition(&cd.Status.Conditions, metav1.Condition{
			Type:   kcmv1.RBACPolicyReadyCondition,
			Status: metav1.ConditionFalse,
			Reason: kcmv1.RBACPolicyPartiallyAppliedReason,
		})

		c := fake.NewClientBuilder().
			WithScheme(testscheme.Scheme).
			WithObjects(cd.DeepCopy(), baseCred, invalidRBACPolicy).
			WithStatusSubresource(&kcmv2.ClusterDeployment{}).
			Build()
		r := &ClusterDeploymentReconciler{MgmtClient: c, IsDisabledValidationWH: true}

		_, err := r.getClusterScope(ctx, cd)
		g.Expect(err).To(MatchError(errNoRetrigger))
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Status).To(Equal(metav1.ConditionFalse))
		// the Reason describes what went wrong here, not what an earlier sync granted
		g.Expect(cond.Reason).To(Equal(kcmv1.FailedReason))
		g.Expect(rbacGranted(cd)).To(BeTrue())
	})
}

func Test_ensureRBACPolicy(t *testing.T) {
	const namespace = "test-ns"

	newCD := func(rbacPolicy, clusterAuth string) *kcmv2.ClusterDeployment {
		return &kcmv2.ClusterDeployment{
			Name: "test-cd", Namespace: namespace,
			Spec: kcmv2.ClusterDeploymentSpec{
				RBACPolicy:  rbacPolicy,
				ClusterAuth: clusterAuth,
			},
		}
	}

	kubeconfigSecret := func(cdName string) *corev1.Secret {
		return &corev1.Secret{
			Name: cdName + "-kubeconfig", Namespace: namespace,
			Data: map[string][]byte{"value": []byte("dummy")},
		}
	}

	capiCluster := func(cdName string) *clusterapiv1.Cluster {
		c := &clusterapiv1.Cluster{Name: cdName, Namespace: namespace}
		c.Status.Initialization.ControlPlaneInitialized = new(true)
		return c
	}

	// The ClusterDeployment is always in the management client: markRBACGranted persists
	// status.rbacPolicy.grant there before anything is written to the child cluster.
	mgmtClient := func(cd *kcmv2.ClusterDeployment, objs ...crclient.Object) crclient.WithWatch {
		return fake.NewClientBuilder().
			WithScheme(testscheme.Scheme).
			WithStatusSubresource(&kcmv2.ClusterDeployment{}).
			WithObjects(append(objs, cd)...).
			Build()
	}

	policy := &kcmv1.RBACPolicy{
		Name: "test-rbac-policy", Namespace: namespace,
		Spec: kcmv1.RBACPolicySpec{
			Bindings: []kcmv1.RBACPolicyBinding{
				{
					Name:        "compute-admin",
					ClusterRole: "admin",
					Subjects: []kcmv1.RBACPolicySubject{
						{Kind: rbacv1.GroupKind, Name: "compute-admin-group"},
					},
				},
			},
		},
	}

	t.Run("no-op when RBACPolicy and ClusterAuth are unset", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD("", "")
		mgmtCl := mgmtClient(cd)
		r := &ClusterDeploymentReconciler{MgmtClient: mgmtCl}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl}

		res, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(res).To(Equal(ctrl.Result{}))
		g.Expect(meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)).To(BeNil())
	})

	t.Run("no-op, no error, when there's no CAPI Cluster (adopted cluster)", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		// deliberately no clusterapiv1.Cluster and no kubeconfig Secret in mgmtCl
		mgmtCl := mgmtClient(cd)
		r := &ClusterDeploymentReconciler{MgmtClient: mgmtCl, defaultRequeueTime: 5 * time.Second}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}

		res, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(res).To(Equal(ctrl.Result{})) // no retry loop chasing a Secret that will never appear
		g.Expect(meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)).To(BeNil())
	})

	t.Run("a CAPI Cluster deleted out-of-band does not wipe RBAC from a reachable child cluster", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		// kubeconfig Secret is still there, the CAPI Cluster is not
		mgmtCl := mgmtClient(cd, kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}

		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Status).To(Equal(metav1.ConditionTrue))
		g.Expect(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-compute-admin"}, &rbacv1.ClusterRoleBinding{})).To(Succeed())
	})

	t.Run("waits for the control plane to be initialized even when the kubeconfig exists", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cluster := capiCluster(cd.Name)
		cluster.Status.Initialization.ControlPlaneInitialized = nil
		mgmtCl := mgmtClient(cd, cluster, kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient:         mgmtCl,
			defaultRequeueTime: 5 * time.Second,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}

		res, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(res.RequeueAfter).To(Equal(5 * time.Second))
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Status).To(Equal(metav1.ConditionUnknown))
		g.Expect(rbacGranted(cd)).To(BeFalse()) // nothing written, nothing to revoke
		g.Expect(apierrors.IsNotFound(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-compute-admin"}, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())

		// once the control plane is initialized, the policy is applied
		g.Expect(mgmtCl.Get(t.Context(), crclient.ObjectKeyFromObject(cluster), cluster)).To(Succeed())
		cluster.Status.Initialization.ControlPlaneInitialized = new(true)
		g.Expect(mgmtCl.Update(t.Context(), cluster)).To(Succeed())

		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		cond = meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Status).To(Equal(metav1.ConditionTrue))
		g.Expect(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-compute-admin"}, &rbacv1.ClusterRoleBinding{})).To(Succeed())
	})

	t.Run("a deleted RBACPolicy revokes access and keeps the reference visible", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.Status.RBACPolicy = kcmv1.RBACPolicyStatus{Grant: kcmv1.RBACPolicyGrantedState}
		meta.SetStatusCondition(&cd.Status.Conditions, metav1.Condition{
			Type: kcmv1.RBACPolicyReadyCondition, Status: metav1.ConditionTrue, Reason: kcmv1.SucceededReason,
		})
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		stale := &rbacv1.ClusterRoleBinding{
			Name: "k0rdent-compute-admin", Labels: map[string]string{rbac.ManagedByLabelKey: rbac.ManagedByLabelValue},
		}
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).WithObjects(stale).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		// rbacPolicy left nil: getClusterScope could not resolve it, but a sync had succeeded before
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl}

		res, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(res).To(Equal(ctrl.Result{}))
		g.Expect(apierrors.IsNotFound(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-compute-admin"}, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())
		// the dangling spec.rbacPolicy stays reported
		g.Expect(meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)).NotTo(BeNil())
	})

	t.Run("a reference that never synced does not touch the child cluster", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD("typo", "test-auth")
		meta.SetStatusCondition(&cd.Status.Conditions, metav1.Condition{
			Type: kcmv1.RBACPolicyReadyCondition, Status: metav1.ConditionFalse, Reason: kcmv1.FailedReason,
		})
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return nil, errors.New("child client must not be built for a reference that never synced")
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl}

		res, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(res).To(Equal(ctrl.Result{}))
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Status).To(Equal(metav1.ConditionFalse))
	})

	t.Run("an unchanged policy is not re-read until the resync interval elapses", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "fresh-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
		calls := 0
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				calls++
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}

		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(calls).To(Equal(1))

		res, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(calls).To(Equal(1)) // skipped, no child-cluster reads
		g.Expect(res.RequeueAfter).To(BeNumerically(">", time.Duration(0)))

		// a policy edit bypasses the guard
		bumped := policy.DeepCopy()
		bumped.Generation = policy.Generation + 1
		scope.rbacPolicy = bumped
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(calls).To(Equal(2))
	})

	t.Run("switching to another policy at the same generation still syncs", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "switch-cd-uid"
		policyA := policy.DeepCopy()
		policyA.Name, policyA.UID = "policy-a", "uid-a"
		policyA.Spec.Bindings[0].Name = "a"
		policyB := policy.DeepCopy()
		policyB.Name, policyB.UID = "policy-b", "uid-b"
		policyB.Spec.Bindings[0].Name = "b"
		g.Expect(policyA.Generation).To(Equal(policyB.Generation))

		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}

		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policyA}
		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-a"}, &rbacv1.ClusterRoleBinding{})).To(Succeed())

		cd.Spec.RBACPolicy = policyB.Name
		scope.rbacPolicy = policyB
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-b"}, &rbacv1.ClusterRoleBinding{})).To(Succeed())
		g.Expect(apierrors.IsNotFound(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-a"}, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())
	})

	t.Run("a failed revoke is retried on the next reconcile", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.Status.RBACPolicy = kcmv1.RBACPolicyStatus{Grant: kcmv1.RBACPolicyGrantedState}
		meta.SetStatusCondition(&cd.Status.Conditions, metav1.Condition{
			Type: kcmv1.RBACPolicyReadyCondition, Status: metav1.ConditionTrue, Reason: kcmv1.SucceededReason,
		})
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		stale := &rbacv1.ClusterRoleBinding{
			Name: "k0rdent-compute-admin", Labels: map[string]string{rbac.ManagedByLabelKey: rbac.ManagedByLabelValue},
		}
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).WithObjects(stale).Build()
		reachable := false
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				if !reachable {
					return nil, errors.New("child cluster unreachable")
				}
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl}

		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(HaveOccurred())
		g.Expect(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-compute-admin"}, &rbacv1.ClusterRoleBinding{})).To(Succeed())

		reachable = true
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(apierrors.IsNotFound(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-compute-admin"}, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())
	})

	t.Run("soft-requeues when child kubeconfig Secret is missing", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name))
		r := &ClusterDeploymentReconciler{MgmtClient: mgmtCl, defaultRequeueTime: 5 * time.Second}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}

		res, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(res).To(Equal(ctrl.Result{RequeueAfter: 5 * time.Second}))
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		// Unknown, not False: this is normal transient provisioning state, not a hard failure.
		g.Expect(cond.Status).To(Equal(metav1.ConditionUnknown))
	})

	t.Run("child client factory error surfaces as RBACPolicyReadyCondition=False and returns error", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return nil, errors.New("boom")
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}

		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(HaveOccurred())
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Status).To(Equal(metav1.ConditionFalse))
	})

	t.Run("success syncs objects, sets Ready=True and requeues at rbacResyncInterval", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}

		res, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		// jittered, so a range rather than an exact interval
		g.Expect(res.RequeueAfter).To(BeNumerically("~", rbacResyncInterval, rbacResyncInterval/10))

		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Status).To(Equal(metav1.ConditionTrue))
		g.Expect(cond.Message).To(ContainSubstring("generation"))

		binding := &rbacv1.ClusterRoleBinding{}
		g.Expect(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-compute-admin"}, binding)).To(Succeed())
	})

	managedLabels := map[string]string{kcmv1.KCMManagedLabelKey: kcmv1.KCMManagedLabelValue, rbac.ManagedByLabelKey: rbac.ManagedByLabelValue}

	t.Run("clears stale ClusterRoles and ClusterRoleBindings when RBACPolicy is unset after being set", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD("", "")
		cd.Status.RBACPolicy = kcmv1.RBACPolicyStatus{Grant: kcmv1.RBACPolicyGrantedState}
		meta.SetStatusCondition(&cd.Status.Conditions, metav1.Condition{
			Type: kcmv1.RBACPolicyReadyCondition, Status: metav1.ConditionTrue, Reason: kcmv1.SucceededReason, Message: "ok",
		})
		mgmtCl := mgmtClient(cd, kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).WithObjects(
			&rbacv1.ClusterRoleBinding{Name: "k0rdent-stale", Labels: managedLabels},
			&rbacv1.ClusterRole{Name: "custom-admin", Labels: managedLabels},
		).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl}

		res, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(res).To(Equal(ctrl.Result{}))
		g.Expect(meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)).To(BeNil())

		err = childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-stale"}, &rbacv1.ClusterRoleBinding{})
		g.Expect(crclient.IgnoreNotFound(err)).To(Succeed())
		g.Expect(err).To(HaveOccurred())

		err = childCl.Get(t.Context(), crclient.ObjectKey{Name: "custom-admin"}, &rbacv1.ClusterRole{})
		g.Expect(crclient.IgnoreNotFound(err)).To(Succeed())
		g.Expect(err).To(HaveOccurred())
	})

	// partialPolicy applies its first binding and always fails the second: "admin" already exists
	// in the child cluster unmanaged, so supplying rules for it is a terminal error.
	partialPolicy := &kcmv1.RBACPolicy{
		Name: "partial-rbac-policy", Namespace: namespace, UID: "partial-uid",
		Spec: kcmv1.RBACPolicySpec{
			Bindings: []kcmv1.RBACPolicyBinding{
				{
					Name:        "good",
					ClusterRole: "view",
					Subjects:    []kcmv1.RBACPolicySubject{{Kind: rbacv1.GroupKind, Name: "viewers"}},
				},
				{
					Name:        "bad",
					ClusterRole: "admin",
					Rules:       []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"*"}}},
					Subjects:    []kcmv1.RBACPolicySubject{{Kind: rbacv1.GroupKind, Name: "admins"}},
				},
			},
		},
	}

	t.Run("a partially applied policy is still revoked once its RBACPolicy is deleted", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(partialPolicy.Name, "test-auth")
		cd.UID = "partial-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		// "admin" pre-exists and is not managed by the operator, so the second binding can never apply
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).WithObjects(
			&rbacv1.ClusterRole{Name: "admin"},
		).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}

		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: partialPolicy}
		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed()) // terminal, so no retrigger
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Status).To(Equal(metav1.ConditionFalse))
		g.Expect(cond.Reason).To(Equal(kcmv1.RBACPolicyPartiallyAppliedReason))
		// the good binding really is live in the child cluster
		g.Expect(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-good"}, &rbacv1.ClusterRoleBinding{})).To(Succeed())

		// the RBACPolicy is deleted out from under the ClusterDeployment
		scope.rbacPolicy = nil
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(apierrors.IsNotFound(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-good"}, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())
	})

	t.Run("a repeatedly failing sync keeps reporting that grants are live", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(partialPolicy.Name, "test-auth")
		cd.UID = "sticky-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).WithObjects(
			&rbacv1.ClusterRole{Name: "admin"},
		).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: partialPolicy}

		// the second pass changes nothing in the child cluster (the good binding already matches),
		// so nothing about it says anything is granted; the marker has to hold on its own
		for range 2 {
			_, err := r.ensureRBACPolicy(t.Context(), scope)
			g.Expect(err).To(Succeed())
		}
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Reason).To(Equal(kcmv1.RBACPolicyPartiallyAppliedReason))
		g.Expect(rbacGranted(cd)).To(BeTrue())
	})

	t.Run("a partial grant is revoked even if the status write that recorded it was lost", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(partialPolicy.Name, "test-auth")
		cd.UID = "lost-status-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).WithObjects(
			&rbacv1.ClusterRole{Name: "admin"},
		).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: partialPolicy}

		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-good"}, &rbacv1.ClusterRoleBinding{})).To(Succeed())

		// The reconcile's own status write never landed and the process restarted: re-read the
		// ClusterDeployment as the new one would, keeping only what reached the API server, and
		// revoke through a reconciler with none of the first one's in-memory state.
		restarted := &kcmv2.ClusterDeployment{}
		g.Expect(mgmtCl.Get(t.Context(), crclient.ObjectKeyFromObject(cd), restarted)).To(Succeed())
		g.Expect(meta.FindStatusCondition(restarted.Status.Conditions, kcmv1.RBACPolicyReadyCondition)).To(BeNil())
		g.Expect(rbacGranted(restarted)).To(BeTrue()) // written before the sync, so it survived

		r = &ClusterDeploymentReconciler{MgmtClient: mgmtCl, childClientFactory: r.childClientFactory}
		_, err = r.ensureRBACPolicy(t.Context(), &clusterScope{cd: restarted, rgnClient: mgmtCl})
		g.Expect(err).To(Succeed())
		g.Expect(apierrors.IsNotFound(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-good"}, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())
		g.Expect(rbacGranted(restarted)).To(BeFalse())
	})

	t.Run("a revoke that cannot reach the child cluster keeps the grant marker", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "unreachable-cd-uid"
		secret := kubeconfigSecret(cd.Name)
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), secret)
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}

		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-compute-admin"}, &rbacv1.ClusterRoleBinding{})).To(Succeed())

		// the kubeconfig Secret goes away while the CAPI Cluster stays: the grants are still live
		g.Expect(mgmtCl.Delete(t.Context(), secret)).To(Succeed())
		scope.rbacPolicy = nil
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(HaveOccurred())
		g.Expect(meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)).NotTo(BeNil())
		g.Expect(rbacGranted(cd)).To(BeTrue())

		// once it is back the revoke goes through
		g.Expect(mgmtCl.Create(t.Context(), kubeconfigSecret(cd.Name))).To(Succeed())
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(apierrors.IsNotFound(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-compute-admin"}, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())
		g.Expect(rbacGranted(cd)).To(BeFalse())
	})

	t.Run("a revoke with no child cluster left to reach completes", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD("", "test-auth")
		cd.UID = "no-child-cd-uid"
		mgmtCl := mgmtClient(cd)
		r := &ClusterDeploymentReconciler{MgmtClient: mgmtCl}
		// an adopted cluster: a grant to clear, no CAPI Cluster and no kubeconfig Secret
		cd.Status.RBACPolicy = kcmv1.RBACPolicyStatus{Grant: kcmv1.RBACPolicyGrantedState}
		meta.SetStatusCondition(&cd.Status.Conditions, metav1.Condition{
			Type:   kcmv1.RBACPolicyReadyCondition,
			Status: metav1.ConditionTrue,
			Reason: kcmv1.SucceededReason,
		})

		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl})
		g.Expect(err).To(Succeed())
		g.Expect(meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)).To(BeNil())
		g.Expect(rbacGranted(cd)).To(BeFalse())
	})

	t.Run("the freshness skip keeps the condition up to date", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "reassert-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}

		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())

		// the status write is lost and the ClusterDeployment spec then changes
		meta.RemoveStatusCondition(&cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		cd.Generation = 7

		res, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(res.RequeueAfter).To(BeNumerically(">", time.Duration(0))) // still fresh, not re-synced
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Status).To(Equal(metav1.ConditionTrue))
		g.Expect(cond.ObservedGeneration).To(Equal(int64(7)))
	})

	t.Run("freshness is measured against the jittered deadline the sync handed back", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "jitter-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}

		res, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())

		// the wakeup the sync asks for finds it due rather than early
		left, fresh := rbacSyncFresh(cd, rbacSyncHash(cd, policy))
		g.Expect(fresh).To(BeTrue())
		g.Expect(left).To(BeNumerically("<=", res.RequeueAfter))
		// the jitter is stable per ClusterDeployment
		g.Expect(rbacResyncIn(cd)).To(Equal(rbacResyncIn(cd)))
		g.Expect(rbacResyncIn(cd)).To(BeNumerically("~", rbacResyncInterval, rbacResyncInterval/10))
	})

	t.Run("the deleted-RBACPolicy condition settles instead of being rewritten", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "settle-cd-uid"
		cd.Status.RBACPolicy = kcmv1.RBACPolicyStatus{Grant: kcmv1.RBACPolicyGrantedState}
		meta.SetStatusCondition(&cd.Status.Conditions, metav1.Condition{
			Type: kcmv1.RBACPolicyReadyCondition, Status: metav1.ConditionTrue, Reason: kcmv1.SucceededReason,
		})
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).WithObjects(
			&rbacv1.ClusterRoleBinding{Name: "k0rdent-compute-admin", Labels: managedLabels},
		).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl}

		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		revoked := *meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(revoked.Reason).To(Equal(kcmv1.RBACPolicyNotFoundReason))

		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		settled := *meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(settled.Message).To(Equal(revoked.Message))
		g.Expect(settled.LastTransitionTime).To(Equal(revoked.LastTransitionTime))
	})

	t.Run("a restarted controller does not resync a freshly synced ClusterDeployment", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "restart-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
		calls := 0
		factory := func([]byte, *runtime.Scheme) (crclient.Client, error) {
			calls++
			return childCl, nil
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}

		_, err := (&ClusterDeploymentReconciler{MgmtClient: mgmtCl, childClientFactory: factory}).ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(calls).To(Equal(1))

		// the state lives in status, so a new reconciler finds it fresh
		_, err = (&ClusterDeploymentReconciler{MgmtClient: mgmtCl, childClientFactory: factory}).ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(calls).To(Equal(1))
	})

	t.Run("the grant is recorded before anything is written to the child cluster", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "ordering-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))

		// What the API server held at the moment of the first write to the child cluster. A
		// marker written after the sync would be missing for exactly the objects a controller
		// that died part-way through this call left behind.
		grantedAtFirstWrite, seen := false, false
		observe := func(ctx context.Context) {
			if seen {
				return
			}
			seen = true
			stored := &kcmv2.ClusterDeployment{}
			if err := mgmtCl.Get(ctx, crclient.ObjectKeyFromObject(cd), stored); err == nil {
				grantedAtFirstWrite = rbacGranted(stored)
			}
		}
		childCl := fake.NewClientBuilder().
			WithScheme(testscheme.Scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				Create: func(ctx context.Context, cl crclient.WithWatch, obj crclient.Object, opts ...crclient.CreateOption) error {
					observe(ctx)
					return cl.Create(ctx, obj, opts...)
				},
				Patch: func(ctx context.Context, cl crclient.WithWatch, obj crclient.Object, patch crclient.Patch, opts ...crclient.PatchOption) error {
					observe(ctx)
					return cl.Patch(ctx, obj, patch, opts...)
				},
			}).
			Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}

		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy})
		g.Expect(err).To(Succeed())
		g.Expect(seen).To(BeTrue())
		g.Expect(grantedAtFirstWrite).To(BeTrue())
	})

	t.Run("a grant that cannot be recorded reports the failure and writes nothing to the child cluster", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "unrecordable-cd-uid"
		mgmtCl := fake.NewClientBuilder().
			WithScheme(testscheme.Scheme).
			WithStatusSubresource(&kcmv2.ClusterDeployment{}).
			WithObjects(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name)).
			WithInterceptorFuncs(interceptor.Funcs{
				SubResourcePatch: func(context.Context, crclient.Client, string, crclient.Object, crclient.Patch, ...crclient.SubResourcePatchOption) error {
					return errors.New("boom")
				},
			}).
			Build()
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}

		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy})
		g.Expect(err).To(HaveOccurred())
		g.Expect(rbacGranted(cd)).To(BeFalse())
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Status).To(Equal(metav1.ConditionFalse))
		g.Expect(cond.Reason).To(Equal(kcmv1.FailedReason))
		g.Expect(apierrors.IsNotFound(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-compute-admin"}, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())
	})

	t.Run("a missing child kubeconfig does not drop the grant marker", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "kubeconfig-gone-cd-uid"
		cd.Status.RBACPolicy = kcmv1.RBACPolicyStatus{Grant: kcmv1.RBACPolicyGrantedState}
		meta.SetStatusCondition(&cd.Status.Conditions, metav1.Condition{
			Type: kcmv1.RBACPolicyReadyCondition, Status: metav1.ConditionTrue, Reason: kcmv1.SucceededReason,
		})
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).WithObjects(
			&rbacv1.ClusterRoleBinding{Name: "k0rdent-compute-admin", Labels: managedLabels},
		).Build()
		r := &ClusterDeploymentReconciler{
			defaultRequeueTime: 5 * time.Second,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}

		// the kubeconfig Secret is gone (rotation, restore, an out-of-band delete) while the CAPI
		// Cluster is still there
		noSecret := mgmtClient(cd, capiCluster(cd.Name))
		r.MgmtClient = noSecret
		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: noSecret, rbacPolicy: policy})
		g.Expect(err).To(Succeed())
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		// a cluster that had a kubeconfig has lost it, rather than not being provisioned yet
		g.Expect(cond.Status).To(Equal(metav1.ConditionFalse))
		g.Expect(cond.Reason).To(Equal(kcmv1.RBACPolicyClusterUnreachableReason))
		g.Expect(rbacGranted(cd)).To(BeTrue())

		// the Secret comes back and the RBACPolicy is deleted: the grant still has to be revoked
		withSecret := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		r.MgmtClient = withSecret
		_, err = r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: withSecret})
		g.Expect(err).To(Succeed())
		g.Expect(apierrors.IsNotFound(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-compute-admin"}, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())
	})
	// failingChild is a child cluster that answers every call with err.
	failingChild := func(err error) crclient.WithWatch {
		return fake.NewClientBuilder().
			WithScheme(testscheme.Scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(context.Context, crclient.WithWatch, crclient.ObjectKey, crclient.Object, ...crclient.GetOption) error {
					return err
				},
				List: func(context.Context, crclient.WithWatch, crclient.ObjectList, ...crclient.ListOption) error {
					return err
				},
			}).
			Build()
	}
	dialErr := &url.Error{Op: "Get", URL: "https://child:6443", Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}}
	forbiddenErr := apierrors.NewForbidden(schema.GroupResource{Group: rbacv1.GroupName, Resource: "clusterrolebindings"}, "", errors.New("denied"))

	for _, tc := range []struct {
		name       string
		err        error
		wantReason string
	}{
		{name: "unreachable", err: dialErr, wantReason: kcmv1.RBACPolicyClusterUnreachableReason},
		{name: "refused", err: forbiddenErr, wantReason: kcmv1.RBACPolicyPartiallyAppliedReason},
		{name: "server error", err: apierrors.NewInternalError(errors.New("etcd down")), wantReason: kcmv1.RBACPolicyPartiallyAppliedReason},
	} {
		t.Run("a "+tc.name+" child cluster on sync reports "+tc.wantReason, func(t *testing.T) {
			g := NewWithT(t)
			cd := newCD(policy.Name, "test-auth")
			cd.UID = types.UID("sync-" + tc.name)
			mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
			r := &ClusterDeploymentReconciler{
				MgmtClient: mgmtCl,
				childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
					return failingChild(tc.err), nil
				},
			}

			_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy})
			g.Expect(err).To(HaveOccurred())
			cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
			g.Expect(cond).NotTo(BeNil())
			g.Expect(cond.Status).To(Equal(metav1.ConditionFalse))
			g.Expect(cond.Reason).To(Equal(tc.wantReason))
			g.Expect(cd.Status.RBACPolicy.LastAppliedTime).To(BeNil())
			g.Expect(cd.Status.RBACPolicy.LastAppliedGeneration).To(BeZero())
			g.Expect(cd.Status.RBACPolicy.LastSyncTime).NotTo(BeNil())
		})

		t.Run("a "+tc.name+" child cluster on revoke reports "+tc.wantReason, func(t *testing.T) {
			g := NewWithT(t)
			cd := newCD("", "test-auth")
			cd.UID = types.UID("revoke-" + tc.name)
			cd.Status.RBACPolicy = kcmv1.RBACPolicyStatus{Grant: kcmv1.RBACPolicyGrantedState}
			mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
			r := &ClusterDeploymentReconciler{
				MgmtClient: mgmtCl,
				childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
					return failingChild(tc.err), nil
				},
			}

			_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl})
			g.Expect(err).To(HaveOccurred())
			cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
			g.Expect(cond).NotTo(BeNil())
			g.Expect(cond.Status).To(Equal(metav1.ConditionFalse))
			g.Expect(cond.Reason).To(Equal(tc.wantReason))
			g.Expect(rbacGranted(cd)).To(BeTrue())
			g.Expect(cd.Status.RBACPolicy.LastSyncTime).NotTo(BeNil())
		})
	}

	t.Run("a repeatedly failing sync does not rewrite status on every retry", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "retry-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return failingChild(dialErr), nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}

		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(HaveOccurred())
		first := cd.Status.RBACPolicy.LastSyncTime
		g.Expect(first).NotTo(BeNil())

		// a retry of the same attempt leaves status as it was, so it does not requeue itself
		old := metav1.NewTime(first.Add(-time.Minute))
		cd.Status.RBACPolicy.LastSyncTime = &old
		before := cd.Status.DeepCopy()
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(HaveOccurred())
		g.Expect(cd.Status).To(Equal(*before))

		// a retry still failing after the resync interval is recorded again
		stale := metav1.NewTime(time.Now().Add(-rbacResyncInterval))
		cd.Status.RBACPolicy.LastSyncTime = &stale
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(HaveOccurred())
		g.Expect(cd.Status.RBACPolicy.LastSyncTime.After(stale.Time)).To(BeTrue())

		// so is the first attempt after a resync request
		cd.Status.RBACPolicy.LastSyncTime = &old
		cd.Annotations = map[string]string{kcmv1.RBACPolicyResyncAnnotation: "1"}
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(HaveOccurred())
		g.Expect(cd.Status.RBACPolicy.LastSyncTime.After(old.Time)).To(BeTrue())
	})

	t.Run("a dangling reference with nothing granted clears the sync status", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD("gone", "test-auth")
		synced := metav1.Now()
		cd.Status.RBACPolicy = kcmv1.RBACPolicyStatus{LastSyncTime: &synced}
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		r := &ClusterDeploymentReconciler{MgmtClient: mgmtCl}

		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl})
		g.Expect(err).To(Succeed())
		g.Expect(cd.Status.RBACPolicy).To(BeZero())
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Reason).To(Equal(kcmv1.RBACPolicyNotFoundReason))
	})

	t.Run("a revoke with nothing granted does not report a revoke failure", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD("", "test-auth")
		meta.SetStatusCondition(&cd.Status.Conditions, metav1.Condition{
			Type: kcmv1.RBACPolicyReadyCondition, Status: metav1.ConditionUnknown, Reason: kcmv1.ProgressingReason,
		})
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return nil, errors.New("malformed kubeconfig")
			},
		}

		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl})
		g.Expect(err).To(HaveOccurred())
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Status).To(Equal(metav1.ConditionUnknown))
		g.Expect(cd.Status.RBACPolicy).To(BeZero())
	})

	t.Run("recording the grant keeps status changes made earlier in the reconcile", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "grant-keeps-status-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		// set by an earlier step, not yet written
		meta.SetStatusCondition(&cd.Status.Conditions, metav1.Condition{
			Type: kcmv1.HelmReleaseReadyCondition, Status: metav1.ConditionTrue, Reason: kcmv1.SucceededReason,
		})

		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy})
		g.Expect(err).To(Succeed())
		g.Expect(rbacGranted(cd)).To(BeTrue())
		g.Expect(meta.FindStatusCondition(cd.Status.Conditions, kcmv1.HelmReleaseReadyCondition)).NotTo(BeNil())

		// the resourceVersion follows the patch, so the end-of-reconcile update does not conflict
		g.Expect(mgmtCl.Status().Update(t.Context(), cd)).To(Succeed())
	})

	t.Run("a sync whose failed requests got no response is unreachable even if earlier ones changed the child cluster", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "partial-timeout-cd-uid"
		twoBindings := policy.DeepCopy()
		twoBindings.Spec.Bindings = append(twoBindings.Spec.Bindings, kcmv1.RBACPolicyBinding{
			Name: "viewers", ClusterRole: "view", Subjects: []kcmv1.RBACPolicySubject{{Kind: rbacv1.GroupKind, Name: "viewers"}},
		})
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().
			WithScheme(testscheme.Scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				Create: func(ctx context.Context, cl crclient.WithWatch, obj crclient.Object, opts ...crclient.CreateOption) error {
					if obj.GetName() == "k0rdent-viewers" {
						return dialErr
					}
					return cl.Create(ctx, obj, opts...)
				},
			}).
			Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}

		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: twoBindings})
		g.Expect(err).To(HaveOccurred())
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Reason).To(Equal(kcmv1.RBACPolicyClusterUnreachableReason))
	})

	t.Run("a ClusterDeployment with no policy, grant or condition drops leftover sync status", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD("", "test-auth")
		synced := metav1.Now()
		cd.Status.RBACPolicy = kcmv1.RBACPolicyStatus{LastSyncTime: &synced}
		mgmtCl := mgmtClient(cd)
		r := &ClusterDeploymentReconciler{MgmtClient: mgmtCl}

		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl})
		g.Expect(err).To(Succeed())
		g.Expect(cd.Status.RBACPolicy).To(BeZero())
	})

	t.Run("a revoke whose child kubeconfig is gone reports the cluster unreachable", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD("", "test-auth")
		cd.Status.RBACPolicy = kcmv1.RBACPolicyStatus{Grant: kcmv1.RBACPolicyGrantedState}
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name))
		r := &ClusterDeploymentReconciler{MgmtClient: mgmtCl}

		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl})
		g.Expect(err).To(HaveOccurred())
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Reason).To(Equal(kcmv1.RBACPolicyClusterUnreachableReason))
	})

	t.Run("a grant recorded by an earlier release is revoked once its RBACPolicy is deleted", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth") // still referenced, the RBACPolicy itself is gone
		cd.UID = "legacy-grant-revoke-cd-uid"
		cd.Status.RBACPolicyGrant = kcmv1.RBACPolicyGrantedState //nolint:staticcheck // legacy marker under test
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).WithObjects(
			&rbacv1.ClusterRoleBinding{Name: "k0rdent-compute-admin", Labels: managedLabels},
		).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}

		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl})
		g.Expect(err).To(Succeed())
		g.Expect(apierrors.IsNotFound(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-compute-admin"}, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())
		g.Expect(rbacGranted(cd)).To(BeFalse())
		g.Expect(cd.Status.RBACPolicyGrant).To(BeEmpty()) //nolint:staticcheck // legacy marker under test
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Reason).To(Equal(kcmv1.RBACPolicyNotFoundReason))
	})

	t.Run("a sync records a grant from an earlier release in both markers", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "legacy-grant-migrate-cd-uid"
		cd.Status.RBACPolicyGrant = kcmv1.RBACPolicyGrantedState //nolint:staticcheck // legacy marker under test
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build(), nil
			},
		}

		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy})
		g.Expect(err).To(Succeed())
		g.Expect(cd.Status.RBACPolicy.Grant).To(Equal(kcmv1.RBACPolicyGrantedState))
		g.Expect(cd.Status.RBACPolicyGrant).To(Equal(kcmv1.RBACPolicyGrantedState)) //nolint:staticcheck // legacy marker under test

		// persisted on its own, ahead of the end-of-reconcile status update
		stored := &kcmv2.ClusterDeployment{}
		g.Expect(mgmtCl.Get(t.Context(), crclient.ObjectKeyFromObject(cd), stored)).To(Succeed())
		g.Expect(stored.Status.RBACPolicy.Grant).To(Equal(kcmv1.RBACPolicyGrantedState))
		g.Expect(stored.Status.RBACPolicyGrant).To(Equal(kcmv1.RBACPolicyGrantedState)) //nolint:staticcheck // legacy marker under test
	})

	t.Run("a new grant is also recorded in the legacy marker, so it survives a downgrade", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "dual-grant-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build(), nil
			},
		}

		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy})
		g.Expect(err).To(Succeed())
		stored := &kcmv2.ClusterDeployment{}
		g.Expect(mgmtCl.Get(t.Context(), crclient.ObjectKeyFromObject(cd), stored)).To(Succeed())
		g.Expect(stored.Status.RBACPolicy.Grant).To(Equal(kcmv1.RBACPolicyGrantedState))
		g.Expect(stored.Status.RBACPolicyGrant).To(Equal(kcmv1.RBACPolicyGrantedState)) //nolint:staticcheck // legacy marker under test
	})

	t.Run("a sync is unreachable when only its failed requests got no response, and skips the prune", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "reached-unchanged-cd-uid"
		twoBindings := policy.DeepCopy()
		twoBindings.Generation = 2
		twoBindings.Spec.Bindings = append(twoBindings.Spec.Bindings, kcmv1.RBACPolicyBinding{
			Name: "viewers", ClusterRole: "view", Subjects: []kcmv1.RBACPolicySubject{{Kind: rbacv1.GroupKind, Name: "viewers"}},
		})
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		lists := 0
		childCl := fake.NewClientBuilder().
			WithScheme(testscheme.Scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				List: func(ctx context.Context, cl crclient.WithWatch, list crclient.ObjectList, opts ...crclient.ListOption) error {
					lists++
					return cl.List(ctx, list, opts...)
				},
				Create: func(ctx context.Context, cl crclient.WithWatch, obj crclient.Object, opts ...crclient.CreateOption) error {
					if obj.GetName() == "k0rdent-viewers" {
						return dialErr
					}
					return cl.Create(ctx, obj, opts...)
				},
			}).
			Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy})
		g.Expect(err).To(Succeed())

		// the existing binding already matches, so nothing changes before the new one times out
		lists = 0
		_, err = r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: twoBindings})
		g.Expect(err).To(HaveOccurred())
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Reason).To(Equal(kcmv1.RBACPolicyClusterUnreachableReason))
		g.Expect(lists).To(BeZero())
	})

	t.Run("a revoke whose prune listed the child cluster before timing out is unreachable", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD("", "test-auth")
		cd.Status.RBACPolicy = kcmv1.RBACPolicyStatus{Grant: kcmv1.RBACPolicyGrantedState}
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().
			WithScheme(testscheme.Scheme).
			WithObjects(&rbacv1.ClusterRole{Name: "custom-admin", Labels: managedLabels}).
			WithInterceptorFuncs(interceptor.Funcs{
				Delete: func(context.Context, crclient.WithWatch, crclient.Object, ...crclient.DeleteOption) error {
					return dialErr
				},
			}).
			Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}

		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl})
		g.Expect(err).To(HaveOccurred())
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Reason).To(Equal(kcmv1.RBACPolicyClusterUnreachableReason))
		g.Expect(rbacGranted(cd)).To(BeTrue())
	})

	t.Run("a revoke that cannot look up the CAPI Cluster reports the failure", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD("", "test-auth")
		cd.Status.RBACPolicy = kcmv1.RBACPolicyStatus{Grant: kcmv1.RBACPolicyGrantedState}
		meta.SetStatusCondition(&cd.Status.Conditions, metav1.Condition{
			Type: kcmv1.RBACPolicyReadyCondition, Status: metav1.ConditionTrue, Reason: kcmv1.SucceededReason,
		})
		// no kubeconfig Secret, and the CAPI Cluster lookup fails
		mgmtCl := fake.NewClientBuilder().
			WithScheme(testscheme.Scheme).
			WithStatusSubresource(&kcmv2.ClusterDeployment{}).
			WithObjects(cd).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(ctx context.Context, cl crclient.WithWatch, key crclient.ObjectKey, obj crclient.Object, opts ...crclient.GetOption) error {
					if p, ok := obj.(*metav1.PartialObjectMetadata); ok && p.Kind == clusterapiv1.ClusterKind {
						return apierrors.NewServiceUnavailable("management API server unavailable")
					}
					return cl.Get(ctx, key, obj, opts...)
				},
			}).
			Build()
		r := &ClusterDeploymentReconciler{MgmtClient: mgmtCl}

		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl})
		g.Expect(err).To(HaveOccurred())
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond).NotTo(BeNil())
		g.Expect(cond.Status).To(Equal(metav1.ConditionFalse))
		g.Expect(cond.Reason).To(Equal(kcmv1.FailedReason))
		g.Expect(cd.Status.RBACPolicy.LastSyncTime).NotTo(BeNil())
		g.Expect(rbacGranted(cd)).To(BeTrue())
	})

	for _, tc := range []struct {
		name       string
		withSecret bool
		fails      func(crclient.Object) bool
	}{
		{
			name: "the CAPI Cluster lookup",
			fails: func(obj crclient.Object) bool {
				p, ok := obj.(*metav1.PartialObjectMetadata)
				return ok && p.Kind == clusterapiv1.ClusterKind
			},
		},
		{
			name:       "the control plane check",
			withSecret: true,
			fails: func(obj crclient.Object) bool {
				_, ok := obj.(*clusterapiv1.Cluster)
				return ok
			},
		},
	} {
		t.Run("a due resync of a granted cluster whose "+tc.name+" fails reports the failure", func(t *testing.T) {
			g := NewWithT(t)
			cd := newCD(policy.Name, "test-auth")
			cd.UID = "sync-lookup-fails-cd-uid"
			due := metav1.NewTime(time.Now().Add(-rbacResyncInterval * 2).Truncate(time.Second))
			cd.Status.RBACPolicy = kcmv1.RBACPolicyStatus{
				Grant: kcmv1.RBACPolicyGrantedState, SyncHash: rbacSyncHash(cd, policy),
				LastAppliedTime: &due, LastSyncTime: &due,
			}
			setRBACPolicyReady(cd, policy)
			objs := []crclient.Object{cd, capiCluster(cd.Name)}
			if tc.withSecret {
				objs = append(objs, kubeconfigSecret(cd.Name))
			}
			mgmtCl := fake.NewClientBuilder().
				WithScheme(testscheme.Scheme).
				WithStatusSubresource(&kcmv2.ClusterDeployment{}).
				WithObjects(objs...).
				WithInterceptorFuncs(interceptor.Funcs{
					Get: func(ctx context.Context, cl crclient.WithWatch, key crclient.ObjectKey, obj crclient.Object, opts ...crclient.GetOption) error {
						if tc.fails(obj) {
							return apierrors.NewServiceUnavailable("management API server unavailable")
						}
						return cl.Get(ctx, key, obj, opts...)
					},
				}).
				Build()
			r := &ClusterDeploymentReconciler{
				MgmtClient: mgmtCl,
				childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
					return fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build(), nil
				},
			}

			_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy})
			g.Expect(err).To(HaveOccurred())
			cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
			g.Expect(cond).NotTo(BeNil())
			g.Expect(cond.Status).To(Equal(metav1.ConditionFalse))
			g.Expect(cond.Reason).To(Equal(kcmv1.FailedReason))
			g.Expect(cd.Status.RBACPolicy.LastSyncTime.After(due.Time)).To(BeTrue())
			g.Expect(cd.Status.RBACPolicy.LastAppliedTime).To(Equal(&due))
		})
	}

	t.Run("a retry failing for the same reason with a new message leaves status alone", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "retry-new-message-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		port := 40000
		// a connection reset names a new ephemeral source port every time
		reset := func() error {
			port++
			return &url.Error{Op: "Get", URL: "https://child:6443", Err: fmt.Errorf("read tcp 10.0.0.1:%d->10.0.0.2:6443: read: connection reset by peer", port)}
		}
		childCl := fake.NewClientBuilder().
			WithScheme(testscheme.Scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				Get: func(context.Context, crclient.WithWatch, crclient.ObjectKey, crclient.Object, ...crclient.GetOption) error {
					return reset()
				},
				List: func(context.Context, crclient.WithWatch, crclient.ObjectList, ...crclient.ListOption) error {
					return reset()
				},
			}).
			Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}

		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(HaveOccurred())
		before := cd.Status.DeepCopy()

		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(HaveOccurred())
		g.Expect(err.Error()).NotTo(Equal(meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition).Message))
		g.Expect(cd.Status).To(Equal(*before))
	})

	t.Run("a retry failing for the same reason with a different refusal, or after a spec edit, updates the condition", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "retry-different-refusal-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		refused := "k0rdent-compute-admin"
		childCl := fake.NewClientBuilder().
			WithScheme(testscheme.Scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				Create: func(ctx context.Context, cl crclient.WithWatch, obj crclient.Object, opts ...crclient.CreateOption) error {
					if obj.GetName() == refused {
						return apierrors.NewForbidden(schema.GroupResource{Group: rbacv1.GroupName, Resource: "clusterrolebindings"}, refused, errors.New("denied"))
					}
					return cl.Create(ctx, obj, opts...)
				},
			}).
			Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}
		message := func() string {
			return meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition).Message
		}

		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(HaveOccurred())
		first := message()

		// the same refusal again is deduplicated
		before := cd.Status.DeepCopy()
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(HaveOccurred())
		g.Expect(cd.Status).To(Equal(*before))

		// a different refusal with the same reason is not
		childCl = fake.NewClientBuilder().
			WithScheme(testscheme.Scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				Create: func(context.Context, crclient.WithWatch, crclient.Object, ...crclient.CreateOption) error {
					return apierrors.NewInvalid(schema.GroupKind{Group: rbacv1.GroupName, Kind: "ClusterRoleBinding"}, "k0rdent-compute-admin", nil)
				},
			}).
			Build()
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(HaveOccurred())
		g.Expect(message()).NotTo(Equal(first))
		g.Expect(meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition).Reason).To(Equal(kcmv1.RBACPolicyPartiallyAppliedReason))

		// nor is the same failure after a spec edit
		cd.Generation++
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(HaveOccurred())
		g.Expect(meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition).ObservedGeneration).To(Equal(cd.Generation))
	})

	t.Run("a sync with a refusal before the unreachable request skips the prune", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "refused-then-unreachable-cd-uid"
		twoBindings := policy.DeepCopy()
		twoBindings.Spec.Bindings = append(twoBindings.Spec.Bindings, kcmv1.RBACPolicyBinding{
			Name: "viewers", ClusterRole: "view", Subjects: []kcmv1.RBACPolicySubject{{Kind: rbacv1.GroupKind, Name: "viewers"}},
		})
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		lists := 0
		childCl := fake.NewClientBuilder().
			WithScheme(testscheme.Scheme).
			WithInterceptorFuncs(interceptor.Funcs{
				List: func(ctx context.Context, cl crclient.WithWatch, list crclient.ObjectList, opts ...crclient.ListOption) error {
					lists++
					return cl.List(ctx, list, opts...)
				},
				Create: func(_ context.Context, _ crclient.WithWatch, obj crclient.Object, _ ...crclient.CreateOption) error {
					if obj.GetName() == "k0rdent-viewers" {
						return dialErr
					}
					return forbiddenErr
				},
			}).
			Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}

		_, err := r.ensureRBACPolicy(t.Context(), &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: twoBindings})
		g.Expect(err).To(HaveOccurred())
		g.Expect(meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition).Reason).To(Equal(kcmv1.RBACPolicyPartiallyAppliedReason))
		g.Expect(lists).To(BeZero())
	})

	t.Run("a resync request always records a new attempt, whether the sync succeeds or not", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "resync-echo-cd-uid"
		cd.Annotations = map[string]string{kcmv1.RBACPolicyResyncAnnotation: "req-1"}
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		var childCl crclient.Client = fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}

		// the signal a client waits on: syncHash changes and lastSyncTime advances
		requested := func(value string) (string, *metav1.Time) {
			prev := metav1.NewTime(time.Now().Add(-time.Minute).Truncate(time.Second))
			cd.Status.RBACPolicy.LastSyncTime = &prev
			hash := cd.Status.RBACPolicy.SyncHash
			cd.Annotations[kcmv1.RBACPolicyResyncAnnotation] = value
			return hash, &prev
		}

		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())

		// a successful sync
		hash, prev := requested("req-2")
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(cd.Status.RBACPolicy.SyncHash).NotTo(Equal(hash))
		g.Expect(cd.Status.RBACPolicy.LastSyncTime.After(prev.Time)).To(BeTrue())

		// a failing one, then a request while it keeps failing the same way within the interval
		childCl = failingChild(dialErr)
		for _, v := range []string{"req-3", "req-4"} {
			hash, prev = requested(v)
			_, err = r.ensureRBACPolicy(t.Context(), scope)
			g.Expect(err).To(HaveOccurred())
			g.Expect(cd.Status.RBACPolicy.SyncHash).NotTo(Equal(hash))
			g.Expect(cd.Status.RBACPolicy.LastSyncTime.After(prev.Time)).To(BeTrue())
		}
	})

	t.Run("each successful resync advances the last applied time but not the condition", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "last-applied-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}

		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		first := cd.Status.RBACPolicy.LastAppliedTime
		g.Expect(first).NotTo(BeNil())
		transition := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition).LastTransitionTime

		// a fresh skip re-asserts the time of the sync it skips, it does not invent a new one
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(cd.Status.RBACPolicy.LastAppliedTime).To(Equal(first))

		// the periodic resync falls due
		due := metav1.NewTime(first.Add(-rbacResyncInterval * 2))
		cd.Status.RBACPolicy.LastAppliedTime = &due

		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(cd.Status.RBACPolicy.LastAppliedTime.After(due.Time)).To(BeTrue())
		cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.RBACPolicyReadyCondition)
		g.Expect(cond.Status).To(Equal(metav1.ConditionTrue))
		g.Expect(cond.LastTransitionTime).To(Equal(transition))

		// a failed resync leaves it as it was
		r.childClientFactory = func([]byte, *runtime.Scheme) (crclient.Client, error) {
			return failingChild(dialErr), nil
		}
		cd.Status.RBACPolicy.LastAppliedTime = &due
		cd.Status.RBACPolicy.LastSyncTime = &due
		applied := cd.Status.RBACPolicy.LastAppliedTime
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(HaveOccurred())
		g.Expect(cd.Status.RBACPolicy.LastAppliedTime).To(Equal(applied))
		// the attempt itself is still recorded
		g.Expect(cd.Status.RBACPolicy.LastSyncTime.After(due.Time)).To(BeTrue())
	})

	t.Run("the applied generation follows a policy change only once it reaches the child cluster", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "applied-generation-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
		reachable := true
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				if !reachable {
					return failingChild(dialErr), nil
				}
				return childCl, nil
			},
		}
		v1 := policy.DeepCopy()
		v1.Generation = 1
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: v1}

		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(cd.Status.RBACPolicy.LastAppliedGeneration).To(Equal(int64(1)))

		// a binding is removed while the child cluster cannot be reached
		v2 := v1.DeepCopy()
		v2.Generation = 2
		v2.Spec.Bindings = nil
		scope.rbacPolicy = v2
		reachable = false
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(HaveOccurred())
		g.Expect(cd.Status.RBACPolicy.LastAppliedGeneration).To(Equal(int64(1)))
		g.Expect(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-compute-admin"}, &rbacv1.ClusterRoleBinding{})).To(Succeed())

		reachable = true
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(cd.Status.RBACPolicy.LastAppliedGeneration).To(Equal(int64(2)))
		g.Expect(apierrors.IsNotFound(childCl.Get(t.Context(), crclient.ObjectKey{Name: "k0rdent-compute-admin"}, &rbacv1.ClusterRoleBinding{}))).To(BeTrue())

		// a completed revoke leaves nothing applied
		scope.rbacPolicy = nil
		cd.Spec.RBACPolicy = ""
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(cd.Status.RBACPolicy).To(BeZero())
	})

	t.Run("the applied policy name tells a pending switch apart from an applied one", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD("policy-a", "test-auth")
		cd.UID = "applied-name-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
		reachable := true
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				if !reachable {
					return failingChild(dialErr), nil
				}
				return childCl, nil
			},
		}
		policyA := policy.DeepCopy()
		policyA.Name, policyA.UID, policyA.Generation = "policy-a", "uid-a", 3
		policyB := policy.DeepCopy()
		policyB.Name, policyB.UID, policyB.Generation = "policy-b", "uid-b", 3

		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policyA}
		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())

		// same generation, but B has not reached the child cluster
		cd.Spec.RBACPolicy, scope.rbacPolicy = policyB.Name, policyB
		reachable = false
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(HaveOccurred())
		g.Expect(cd.Status.RBACPolicy.LastAppliedPolicy).To(Equal(policyA.Name))

		reachable = true
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(cd.Status.RBACPolicy.LastAppliedPolicy).To(Equal(policyB.Name))
		g.Expect(cd.Status.RBACPolicy.LastAppliedGeneration).To(Equal(int64(3)))
	})

	t.Run("a resync request bypasses freshness, other changes do not", func(t *testing.T) {
		g := NewWithT(t)
		cd := newCD(policy.Name, "test-auth")
		cd.UID = "resync-cd-uid"
		mgmtCl := mgmtClient(cd, capiCluster(cd.Name), kubeconfigSecret(cd.Name))
		childCl := fake.NewClientBuilder().WithScheme(testscheme.Scheme).Build()
		calls := 0
		r := &ClusterDeploymentReconciler{
			MgmtClient: mgmtCl,
			childClientFactory: func([]byte, *runtime.Scheme) (crclient.Client, error) {
				calls++
				return childCl, nil
			},
		}
		scope := &clusterScope{cd: cd, rgnClient: mgmtCl, rbacPolicy: policy}

		_, err := r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(calls).To(Equal(1))

		// unrelated annotation and spec changes stay skipped
		cd.Annotations = map[string]string{"example.com/other": "1"}
		cd.Generation++
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(calls).To(Equal(1))

		cd.Annotations[kcmv1.RBACPolicyResyncAnnotation] = "1"
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(calls).To(Equal(2))

		// the same value again is already handled
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(calls).To(Equal(2))

		cd.Annotations[kcmv1.RBACPolicyResyncAnnotation] = "2"
		_, err = r.ensureRBACPolicy(t.Context(), scope)
		g.Expect(err).To(Succeed())
		g.Expect(calls).To(Equal(3))
	})
}

func Test_ensureAuthConfigSecret(t *testing.T) {
	const (
		cdName      = "test-cd"
		cdNamespace = "default"
		secretName  = cdName + "-auth-config"
	)

	caSecret := &corev1.Secret{
		Name:      clAuthCASecretName,
		Namespace: cdNamespace,
		Data:      map[string][]byte{clAuthCASecretKey: clAuthCASecretData},
	}

	clAuth := &kcmv1.ClusterAuthentication{
		Name:      "test-auth",
		Namespace: cdNamespace,
		Spec:      *authConfiguration,
	}
	clAuth.Spec.CASecret = kcmv1.SecretKeyReference{
		Namespace: cdNamespace,
		Name:      clAuthCASecretName,
		Key:       clAuthCASecretKey,
	}

	tests := []struct {
		name                  string
		auth                  *authConfig
		existingObjects       []crclient.Object
		preConditions         []metav1.Condition
		expectError           bool
		expectErrorContains   string
		expectSecretExists    bool
		expectConditionExists bool
	}{
		{
			name:                  "no auth config, no condition - no-op",
			auth:                  nil,
			expectSecretExists:    false,
			expectConditionExists: false,
		},
		{
			name: "no auth config, condition exists, no secret - removes condition only",
			auth: nil,
			preConditions: []metav1.Condition{
				{
					Type:   kcmv1.ClusterAuthenticationReadyCondition,
					Status: metav1.ConditionTrue,
					Reason: kcmv1.SucceededReason,
				},
			},
			expectSecretExists:    false,
			expectConditionExists: false,
		},
		{
			name: "no auth config, condition exists, secret exists - deletes secret and removes condition",
			auth: nil,
			existingObjects: []crclient.Object{
				&corev1.Secret{
					Name:      secretName,
					Namespace: cdNamespace,
					Data:      map[string][]byte{authConfigSecretKey: []byte("old-data")},
				},
			},
			preConditions: []metav1.Condition{
				{
					Type:   kcmv1.ClusterAuthenticationReadyCondition,
					Status: metav1.ConditionTrue,
					Reason: kcmv1.SucceededReason,
				},
			},
			expectSecretExists:    false,
			expectConditionExists: false,
		},
		{
			name: "auth config present - creates secret and sets condition",
			auth: &authConfig{clAuth: clAuth},
			existingObjects: []crclient.Object{
				caSecret,
			},
			expectSecretExists:    true,
			expectConditionExists: true,
		},
		{
			name:                  "auth with nil clAuth - no-op (no condition exists)",
			auth:                  &authConfig{clAuth: nil},
			expectSecretExists:    false,
			expectConditionExists: false,
		},
		{
			name: "auth without AuthenticationConfiguration spec - condition exists, deletes secret",
			auth: &authConfig{
				clAuth: &kcmv1.ClusterAuthentication{
					Name:      "test-auth",
					Namespace: cdNamespace,
					Spec:      kcmv1.ClusterAuthenticationSpec{},
				},
			},
			preConditions: []metav1.Condition{
				{
					Type:   kcmv1.ClusterAuthenticationReadyCondition,
					Status: metav1.ConditionTrue,
					Reason: kcmv1.SucceededReason,
				},
			},
			expectSecretExists:    false,
			expectConditionExists: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cd := &kcmv2.ClusterDeployment{
				Name:      cdName,
				Namespace: cdNamespace,
			}
			if len(tt.preConditions) > 0 {
				cd.Status.Conditions = tt.preConditions
			}

			objects := make([]crclient.Object, 0, len(tt.existingObjects))
			objects = append(objects, tt.existingObjects...)

			c := fake.NewClientBuilder().
				WithScheme(testscheme.Scheme).
				WithObjects(objects...).
				Build()

			r := &ClusterDeploymentReconciler{
				MgmtClient: c,
			}

			scope := &clusterScope{
				cd:        cd,
				auth:      tt.auth,
				rgnClient: c,
			}

			err := r.ensureAuthConfigSecret(t.Context(), scope)

			if tt.expectError {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if tt.expectErrorContains != "" && !strings.Contains(err.Error(), tt.expectErrorContains) {
					t.Errorf("expected error containing %q, got: %v", tt.expectErrorContains, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			// Check secret existence
			secret := &corev1.Secret{}
			secretErr := c.Get(t.Context(), crclient.ObjectKey{Name: secretName, Namespace: cdNamespace}, secret)
			if tt.expectSecretExists {
				if secretErr != nil {
					t.Fatalf("expected secret %s to exist, but got error: %v", secretName, secretErr)
				}
				if _, ok := secret.Data[authConfigSecretKey]; !ok {
					t.Error("expected secret to contain auth config data key")
				}
			} else {
				if !apierrors.IsNotFound(secretErr) && secretErr != nil {
					t.Fatalf("unexpected error checking secret: %v", secretErr)
				}
				if secretErr == nil {
					t.Errorf("expected secret %s to not exist, but it does", secretName)
				}
			}

			// Check condition
			cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.ClusterAuthenticationReadyCondition)
			if tt.expectConditionExists {
				if cond == nil {
					t.Fatal("expected ClusterAuthenticationReadyCondition to exist")
				}
				if cond.Status != metav1.ConditionTrue {
					t.Errorf("expected condition status True, got %s", cond.Status)
				}
			} else if cond != nil {
				t.Errorf("expected ClusterAuthenticationReadyCondition to not exist, but found: %+v", cond)
			}
		})
	}
}

func Test_ensureAuditPolicyConfigMap(t *testing.T) {
	const (
		cdName      = "test-cd"
		cdNamespace = "default"
		cmName      = cdName + "-audit-policy"
	)

	auditPolicy := customAuditPolicy().GetPolicy()

	tests := []struct {
		name                  string
		audit                 *auditConfig
		existingObjects       []crclient.Object
		preConditions         []metav1.Condition
		expectError           bool
		expectErrorContains   string
		expectConfigMapExists bool
		expectConditionExists bool
	}{
		{
			name:                  "no audit config, no condition - no-op",
			audit:                 nil,
			expectConfigMapExists: false,
			expectConditionExists: false,
		},
		{
			name:  "no audit config, condition exists, no configmap - removes condition only",
			audit: nil,
			preConditions: []metav1.Condition{
				{
					Type:   kcmv1.ClusterAuditPolicyReadyCondition,
					Status: metav1.ConditionTrue,
					Reason: kcmv1.SucceededReason,
				},
			},
			expectConfigMapExists: false,
			expectConditionExists: false,
		},
		{
			name:  "no audit config, condition exists, configmap exists - deletes configmap and removes condition",
			audit: nil,
			existingObjects: []crclient.Object{
				&corev1.ConfigMap{
					Name:      cmName,
					Namespace: cdNamespace,
					Data:      map[string]string{auditPolicyConfigKey: "old-policy"},
				},
			},
			preConditions: []metav1.Condition{
				{
					Type:   kcmv1.ClusterAuditPolicyReadyCondition,
					Status: metav1.ConditionTrue,
					Reason: kcmv1.SucceededReason,
				},
			},
			expectConfigMapExists: false,
			expectConditionExists: false,
		},
		{
			name: "audit config present - creates configmap and sets condition",
			audit: &auditConfig{
				policy: auditPolicy,
			},
			expectConfigMapExists: true,
			expectConditionExists: true,
		},
		{
			name: "audit config with nil policy - condition exists, deletes configmap",
			audit: &auditConfig{
				policy: nil,
			},
			preConditions: []metav1.Condition{
				{
					Type:   kcmv1.ClusterAuditPolicyReadyCondition,
					Status: metav1.ConditionTrue,
					Reason: kcmv1.SucceededReason,
				},
			},
			expectConfigMapExists: false,
			expectConditionExists: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cd := &kcmv2.ClusterDeployment{
				Name:      cdName,
				Namespace: cdNamespace,
			}
			if len(tt.preConditions) > 0 {
				cd.Status.Conditions = tt.preConditions
			}

			objects := make([]crclient.Object, 0, len(tt.existingObjects))
			objects = append(objects, tt.existingObjects...)

			c := fake.NewClientBuilder().
				WithScheme(testscheme.Scheme).
				WithObjects(objects...).
				Build()

			r := &ClusterDeploymentReconciler{
				MgmtClient: c,
			}

			scope := &clusterScope{
				cd:        cd,
				audit:     tt.audit,
				rgnClient: c,
			}

			err := r.ensureAuditPolicyConfigMap(t.Context(), scope)

			if tt.expectError {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if tt.expectErrorContains != "" && !strings.Contains(err.Error(), tt.expectErrorContains) {
					t.Errorf("expected error containing %q, got: %v", tt.expectErrorContains, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			// Check configmap existence
			cm := &corev1.ConfigMap{}
			cmErr := c.Get(t.Context(), crclient.ObjectKey{Name: cmName, Namespace: cdNamespace}, cm)
			if tt.expectConfigMapExists {
				if cmErr != nil {
					t.Fatalf("expected configmap %s to exist, but got error: %v", cmName, cmErr)
				}
				if _, ok := cm.Data[auditPolicyConfigKey]; !ok {
					t.Error("expected configmap to contain audit policy data key")
				}
			} else {
				if !apierrors.IsNotFound(cmErr) && cmErr != nil {
					t.Fatalf("unexpected error checking configmap: %v", cmErr)
				}
				if cmErr == nil {
					t.Errorf("expected configmap %s to not exist, but it does", cmName)
				}
			}

			// Check condition
			cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.ClusterAuditPolicyReadyCondition)
			if tt.expectConditionExists {
				if cond == nil {
					t.Fatal("expected ClusterAuditPolicyReadyCondition to exist")
				}
				if cond.Status != metav1.ConditionTrue {
					t.Errorf("expected condition status True, got %s", cond.Status)
				}
			} else if cond != nil {
				t.Errorf("expected ClusterAuditPolicyReadyCondition to not exist, but found: %+v", cond)
			}

			// Verify hash is set when audit config is created
			if tt.audit != nil && tt.audit.policy != nil && tt.expectConfigMapExists {
				if scope.audit.hash == "" {
					t.Error("expected audit hash to be set on scope")
				}
			}
		})
	}
}

func Test_releaseProviderCluster(t *testing.T) {
	const (
		cdName    = "test-cd"
		cdNs      = "default"
		infraGrp  = "infrastructure.cluster.x-k8s.io"
		infraKind = "AWSCluster"
		infraCRD  = "awsclusters.infrastructure.cluster.x-k8s.io"
		otherFin  = "kcm.test/other"
	)

	newCapiCluster := func(withRef bool) *clusterapiv1.Cluster {
		c := &clusterapiv1.Cluster{
			Name: cdName, Namespace: cdNs,
		}
		if withRef {
			c.Spec.InfrastructureRef = clusterapiv1.ContractVersionedObjectReference{
				APIGroup: infraGrp,
				Kind:     infraKind,
				Name:     cdName,
			}
		}
		return c
	}

	// newInfraCRD returns the CRD carrying the CAPI contract label so
	// external.GetObjectFromContractVersionedRef resolves the API version to v1beta2
	newInfraCRD := func() *apiextv1.CustomResourceDefinition {
		return &apiextv1.CustomResourceDefinition{
			Name: infraCRD,
			Labels: map[string]string{
				clusterapiv1.GroupVersion.Group + "/v1beta2": "v1beta2",
			},
		}
	}

	newInfraCluster := func(finalizers ...string) *unstructured.Unstructured {
		u := new(unstructured.Unstructured)
		u.SetAPIVersion(infraGrp + "/v1beta2")
		u.SetKind(infraKind)
		u.SetName(cdName)
		u.SetNamespace(cdNs)
		if len(finalizers) > 0 {
			u.SetFinalizers(finalizers)
		}
		return u
	}

	newMachine := func(name string) *clusterapiv1.Machine {
		return &clusterapiv1.Machine{
			Name:      name,
			Namespace: cdNs,
			Labels:    map[string]string{clusterapiv1.ClusterNameLabel: cdName},
		}
	}

	tests := []struct {
		clientInterceptor *interceptor.Funcs
		name              string
		wantErrContains   string
		objects           []crclient.Object
		wantFinalizers    []string // nil = do not assert; non-nil = expect exact set on the infra Cluster
		wantErr           bool
	}{
		{
			name: "no CAPI Cluster - noop",
		},
		{
			name:    "CAPI Cluster with empty infrastructureRef - noop",
			objects: []crclient.Object{newCapiCluster(false)},
		},
		{
			name: "infra Cluster not found - noop",
			objects: []crclient.Object{
				newCapiCluster(true),
				newInfraCRD(),
			},
		},
		{
			name:    "infra provider CRD not discoverable - noop (NoMatch)",
			objects: []crclient.Object{newCapiCluster(true)},
			clientInterceptor: &interceptor.Funcs{
				Get: func(ctx context.Context, c crclient.WithWatch, key crclient.ObjectKey, obj crclient.Object, opts ...crclient.GetOption) error {
					if pm, ok := obj.(*metav1.PartialObjectMetadata); ok &&
						pm.GetObjectKind().GroupVersionKind().Kind == "CustomResourceDefinition" {
						return &meta.NoKindMatchError{
							GroupKind: schema.GroupKind{Group: infraGrp, Kind: infraKind},
						}
					}
					return c.Get(ctx, key, obj, opts...)
				},
			},
		},
		{
			name:    "infra provider CRD absent - noop (NotFound)",
			objects: []crclient.Object{newCapiCluster(true)},
		},
		{
			name:    "transient error on infra provider CRD Get returns error",
			objects: []crclient.Object{newCapiCluster(true), newInfraCRD()},
			clientInterceptor: &interceptor.Funcs{
				Get: func(ctx context.Context, c crclient.WithWatch, key crclient.ObjectKey, obj crclient.Object, opts ...crclient.GetOption) error {
					if pm, ok := obj.(*metav1.PartialObjectMetadata); ok &&
						pm.GetObjectKind().GroupVersionKind().Kind == "CustomResourceDefinition" {
						return errors.New("transient API server error")
					}
					return c.Get(ctx, key, obj, opts...)
				},
			},
			wantErr:         true,
			wantErrContains: "failed to get CustomResourceDefinition " + infraCRD,
		},
		{
			name:    "infra provider CRD present but version not served returns error (NoMatch)",
			objects: []crclient.Object{newCapiCluster(true), newInfraCRD()},
			clientInterceptor: &interceptor.Funcs{
				Get: func(ctx context.Context, c crclient.WithWatch, key crclient.ObjectKey, obj crclient.Object, opts ...crclient.GetOption) error {
					if _, ok := obj.(*unstructured.Unstructured); ok {
						return &meta.NoKindMatchError{
							GroupKind:        schema.GroupKind{Group: infraGrp, Kind: infraKind},
							SearchedVersions: []string{"v1beta2"},
						}
					}
					return c.Get(ctx, key, obj, opts...)
				},
			},
			wantErr:         true,
			wantErrContains: "failed to get infrastructure Cluster",
		},
		{
			name: "machines still exist - blocking finalizer preserved",
			objects: []crclient.Object{
				newCapiCluster(true),
				newInfraCRD(),
				newInfraCluster(kcmv1.BlockingFinalizer, otherFin),
				newMachine("m1"),
			},
			wantFinalizers: []string{kcmv1.BlockingFinalizer, otherFin},
		},
		{
			name: "no machines - blocking finalizer removed, others kept",
			objects: []crclient.Object{
				newCapiCluster(true),
				newInfraCRD(),
				newInfraCluster(kcmv1.BlockingFinalizer, otherFin),
			},
			wantFinalizers: []string{otherFin},
		},
		{
			name: "no machines, no blocking finalizer - noop",
			objects: []crclient.Object{
				newCapiCluster(true),
				newInfraCRD(),
				newInfraCluster(otherFin),
			},
			wantFinalizers: []string{otherFin},
		},
		{
			name: "transient error on CAPI Cluster Get returns error",
			clientInterceptor: &interceptor.Funcs{
				Get: func(_ context.Context, _ crclient.WithWatch, _ crclient.ObjectKey, obj crclient.Object, _ ...crclient.GetOption) error {
					if _, ok := obj.(*clusterapiv1.Cluster); ok {
						return errors.New("transient API server error")
					}
					return nil
				},
			},
			wantErr:         true,
			wantErrContains: "failed to get CAPI Cluster",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := fake.NewClientBuilder().WithScheme(testscheme.Scheme)
			if len(tt.objects) > 0 {
				b = b.WithObjects(tt.objects...)
			}
			if tt.clientInterceptor != nil {
				b = b.WithInterceptorFuncs(*tt.clientInterceptor)
			}
			c := b.Build()

			r := &ClusterDeploymentReconciler{MgmtClient: c}
			scope := &clusterScope{
				cd:        &kcmv2.ClusterDeployment{Name: cdName, Namespace: cdNs},
				rgnClient: c,
			}

			err := r.releaseProviderCluster(t.Context(), scope)

			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if tt.wantErrContains != "" && !strings.Contains(err.Error(), tt.wantErrContains) {
					t.Errorf("expected error containing %q, got %v", tt.wantErrContains, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if tt.wantFinalizers == nil {
				return
			}
			got := newInfraCluster()
			if err := c.Get(t.Context(), crclient.ObjectKeyFromObject(got), got); err != nil {
				t.Fatalf("failed to Get infra Cluster: %v", err)
			}

			gotFin := slices.Sorted(slices.Values(got.GetFinalizers()))
			wantFin := slices.Sorted(slices.Values(tt.wantFinalizers))
			if !slices.Equal(gotFin, wantFin) {
				t.Errorf("finalizers mismatch: got %v, want %v", got.GetFinalizers(), tt.wantFinalizers)
			}
		})
	}
}

func Test_onlyRBACSyncTimesChanged(t *testing.T) {
	t1, t2 := metav1.NewTime(time.Unix(1000, 0)), metav1.NewTime(time.Unix(2000, 0))
	base := &kcmv2.ClusterDeployment{Name: "cd", Namespace: "ns", ResourceVersion: "1"}
	base.Status.RBACPolicy = kcmv1.RBACPolicyStatus{Grant: kcmv1.RBACPolicyGrantedState, LastAppliedTime: &t1, LastSyncTime: &t1}
	resynced := func(mutate func(*kcmv2.ClusterDeployment)) *kcmv2.ClusterDeployment {
		cd := base.DeepCopy()
		cd.ResourceVersion = "2"
		cd.Status.RBACPolicy.LastAppliedTime = &t2
		cd.Status.RBACPolicy.LastSyncTime = &t2
		if mutate != nil {
			mutate(cd)
		}
		return cd
	}

	for _, tc := range []struct {
		name string
		new  *kcmv2.ClusterDeployment
		want bool
	}{
		{name: "a periodic resync's status write is dropped", new: resynced(nil), want: true},
		{name: "a failed attempt refreshing only lastSyncTime is dropped", new: func() *kcmv2.ClusterDeployment {
			cd := base.DeepCopy()
			cd.ResourceVersion = "2"
			cd.Status.RBACPolicy.LastSyncTime = &t2
			return cd
		}(), want: true},
		{name: "a write that changes something else as well is kept", new: resynced(func(cd *kcmv2.ClusterDeployment) {
			cd.Status.Conditions = []metav1.Condition{{Type: kcmv1.ReadyCondition, Status: metav1.ConditionFalse}}
		}), want: false},
		{name: "a resync request is kept", new: resynced(func(cd *kcmv2.ClusterDeployment) {
			cd.Annotations = map[string]string{kcmv1.RBACPolicyResyncAnnotation: "1"}
		}), want: false},
		{name: "an update that leaves the times alone is kept", new: func() *kcmv2.ClusterDeployment {
			cd := base.DeepCopy()
			cd.ResourceVersion = "2"
			return cd
		}(), want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			NewWithT(t).Expect(onlyRBACSyncTimesChanged(base, tc.new)).To(Equal(tc.want))
		})
	}
}

// syncServicesReconciliation runs ahead of the rollout of the services, and of the checks
// that can hold it back, so it alone has to keep both the pause of the ClusterDeployment's
// own ServiceSet and the ServicesPaused condition up to date.
func Test_syncServicesReconciliation(t *testing.T) {
	const (
		namespace = "ns"
		cdName    = "cd"
	)
	pausedCondition := metav1.Condition{Type: kcmv1.PausedCondition, Status: metav1.ConditionTrue, Reason: kcmv1.PausedReason}

	cd := &kcmv2.ClusterDeployment{
		Namespace: namespace, Name: cdName, Generation: 3,
		Spec: kcmv2.ClusterDeploymentSpec{
			ServiceSpec: kcmv2.ServiceSpec{Reconciliation: kcmv1.ServicesReconciliationPaused},
		},
	}
	ownServiceSet := &kcmv1.ServiceSet{
		Namespace: namespace, Name: cdName,
		Spec: kcmv1.ServiceSetSpec{Cluster: cdName},
	}
	// a MultiClusterService's ServiceSet on the same cluster, paused by its own owner
	mcsServiceSet := &kcmv1.ServiceSet{
		Namespace: namespace, Name: cdName + "-mcs",
		Spec:   kcmv1.ServiceSetSpec{Cluster: cdName, MultiClusterService: "mcs"},
		Status: kcmv1.ServiceSetStatus{Conditions: []metav1.Condition{pausedCondition}},
	}
	otherServiceSet := &kcmv1.ServiceSet{
		Namespace: namespace, Name: "other",
		Spec:   kcmv1.ServiceSetSpec{Cluster: "other"},
		Status: kcmv1.ServiceSetStatus{Conditions: []metav1.Condition{pausedCondition}},
	}

	c := fake.NewClientBuilder().
		WithScheme(testscheme.Scheme).
		WithObjects(cd, ownServiceSet, mcsServiceSet, otherServiceSet).
		WithStatusSubresource(&kcmv1.ServiceSet{}).
		WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
		Build()
	r := &ClusterDeploymentReconciler{MgmtClient: c}

	g := NewWithT(t)
	g.Expect(r.syncServicesReconciliation(t.Context(), cd)).To(Succeed())

	for _, ss := range []*kcmv1.ServiceSet{ownServiceSet, mcsServiceSet} {
		got := new(kcmv1.ServiceSet)
		g.Expect(c.Get(t.Context(), crclient.ObjectKeyFromObject(ss), got)).To(Succeed())
		if ss == ownServiceSet {
			g.Expect(got.Spec.Reconciliation).To(Equal(kcmv1.ServicesReconciliationPaused))
		} else {
			g.Expect(got.Spec.Reconciliation).To(BeEmpty(), "only the ClusterDeployment's own ServiceSet follows its pause")
		}
	}

	cond := meta.FindStatusCondition(cd.Status.Conditions, kcmv1.ServicesPausedCondition)
	g.Expect(cond).NotTo(BeNil())
	g.Expect(cond.Status).To(Equal(metav1.ConditionTrue))
	g.Expect(cond.ObservedGeneration).To(Equal(int64(3)))
	g.Expect(cond.Message).To(HaveSuffix(namespace+"/"+cdName+"-mcs"),
		"the own ServiceSet is not reported until the adapter has paused it, the other cluster's never")
}

func Test_Reconcile_syncsServicesReconciliationWithoutClusterScope(t *testing.T) {
	const (
		namespace = "ns"
		cdName    = "cd"
	)
	pausedCondition := metav1.Condition{Type: kcmv1.PausedCondition, Status: metav1.ConditionTrue, Reason: kcmv1.PausedReason}

	// a ClusterAuthentication that does not exist keeps the cluster scope from being built
	cd := &kcmv2.ClusterDeployment{
		Namespace: namespace, Name: cdName, Generation: 2,
		Spec: kcmv2.ClusterDeploymentSpec{
			Credential:  "cred",
			ClusterAuth: "missing",
			ServiceSpec: kcmv2.ServiceSpec{Reconciliation: kcmv1.ServicesReconciliationPaused},
		},
	}
	cred := &kcmv1.Credential{Namespace: namespace, Name: "cred"}
	ownServiceSet := &kcmv1.ServiceSet{
		Namespace: namespace, Name: cdName,
		Spec:   kcmv1.ServiceSetSpec{Cluster: cdName},
		Status: kcmv1.ServiceSetStatus{Conditions: []metav1.Condition{pausedCondition}},
	}

	c := fake.NewClientBuilder().
		WithScheme(testscheme.Scheme).
		WithObjects(&kcmv1.Management{Name: kcmv1.ManagementName}, cd, cred, ownServiceSet).
		WithStatusSubresource(&kcmv2.ClusterDeployment{}, &kcmv1.ServiceSet{}).
		WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
		Build()
	r := &ClusterDeploymentReconciler{MgmtClient: c}

	g := NewWithT(t)
	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: crclient.ObjectKeyFromObject(cd)})
	g.Expect(err).To(MatchError(ContainSubstring("failed to get ClusterAuthentication")))

	gotServiceSet := new(kcmv1.ServiceSet)
	g.Expect(c.Get(t.Context(), crclient.ObjectKeyFromObject(ownServiceSet), gotServiceSet)).To(Succeed())
	g.Expect(gotServiceSet.Spec.Reconciliation).To(Equal(kcmv1.ServicesReconciliationPaused),
		"the pause must reach the ServiceSet even though the cluster scope cannot be built")

	gotCD := new(kcmv2.ClusterDeployment)
	g.Expect(c.Get(t.Context(), crclient.ObjectKeyFromObject(cd), gotCD)).To(Succeed())
	cond := meta.FindStatusCondition(gotCD.Status.Conditions, kcmv1.ServicesPausedCondition)
	g.Expect(cond).NotTo(BeNil(), "the ServicesPaused condition must be persisted on that path too")
	g.Expect(cond.Status).To(Equal(metav1.ConditionTrue))
}

func Test_Reconcile_retriesServicesReconciliationOnNonRetriableScopeError(t *testing.T) {
	const (
		namespace = "ns"
		cdName    = "cd"
	)

	// an invalid ClusterAuditPolicy, with the validation webhook disabled, makes the
	// scope error non-retriable
	cd := &kcmv2.ClusterDeployment{
		Namespace: namespace, Name: cdName,
		Spec: kcmv2.ClusterDeploymentSpec{
			Credential:  "cred",
			AuditPolicy: "invalid",
			ServiceSpec: kcmv2.ServiceSpec{Reconciliation: kcmv1.ServicesReconciliationPaused},
		},
	}
	invalidAuditPolicy := &kcmv1.ClusterAuditPolicy{
		Namespace: namespace, Name: "invalid",
		Spec: kcmv1.ClusterAuditPolicySpec{
			Policy: kcmv1.Policy{Rules: []auditv1.PolicyRule{{Level: "wrong"}}},
		},
	}
	ownServiceSet := &kcmv1.ServiceSet{
		Namespace: namespace, Name: cdName,
		Spec: kcmv1.ServiceSetSpec{Cluster: cdName},
	}

	c := fake.NewClientBuilder().
		WithScheme(testscheme.Scheme).
		WithObjects(&kcmv1.Management{Name: kcmv1.ManagementName}, cd, invalidAuditPolicy, ownServiceSet,
			&kcmv1.Credential{Namespace: namespace, Name: "cred"}).
		WithStatusSubresource(&kcmv2.ClusterDeployment{}, &kcmv1.ServiceSet{}).
		WithIndex(&kcmv1.ServiceSet{}, kcmv1.ServiceSetClusterIndexKey, kcmv1.ExtractServiceSetCluster).
		WithInterceptorFuncs(interceptor.Funcs{
			Patch: func(ctx context.Context, cl crclient.WithWatch, obj crclient.Object, patch crclient.Patch, opts ...crclient.PatchOption) error {
				if _, ok := obj.(*kcmv1.ServiceSet); ok {
					return errors.New("patch failed")
				}
				return cl.Patch(ctx, obj, patch, opts...)
			},
		}).
		Build()
	r := &ClusterDeploymentReconciler{MgmtClient: c, IsDisabledValidationWH: true}

	g := NewWithT(t)
	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: crclient.ObjectKeyFromObject(cd)})
	g.Expect(err).To(MatchError(ContainSubstring("patch failed")),
		"a failure to pause the ServiceSet must be retried even though the scope error is not")
	g.Expect(err).NotTo(MatchError(errNoRetrigger))
}
