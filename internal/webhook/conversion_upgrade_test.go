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

package webhook

import (
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/go-logr/logr"
	. "github.com/onsi/gomega"
	admissionv1 "k8s.io/api/admissionregistration/v1"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/yaml"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
	"github.com/K0rdent/kcm/test/util/crds"
)

const (
	legacyVersion = "v1beta1"
	upgradeNS     = "default"
)

// TestUpgradeOfLegacyObjects stores objects under a CRD that only knows v1beta1,
// as a release before v1beta2 did, then installs the current CRDs over it: the
// objects written with the deprecated serviceSpec fields must stay readable and
// writable in both versions.
func TestUpgradeOfLegacyObjects(t *testing.T) {
	g := NewWithT(t)
	logf.SetLogger(logr.Discard())

	chartCRDs, err := crds.Load(filepath.Join("..", "..", "templates", "provider", "kcm", "templates", "crds"))
	g.Expect(err).NotTo(HaveOccurred())
	current := make(map[string]*apiextv1.CustomResourceDefinition)
	var legacy []*apiextv1.CustomResourceDefinition
	for _, crd := range chartCRDs {
		if crd.Name == "clusterdeployments.k0rdent.mirantis.com" || crd.Name == "multiclusterservices.k0rdent.mirantis.com" {
			current[crd.Name] = crd
			legacy = append(legacy, legacyCRD(crd))
		}
	}
	g.Expect(legacy).To(HaveLen(2))

	env := &envtest.Environment{CRDs: legacy}
	cfg, err := env.Start()
	g.Expect(err).NotTo(HaveOccurred())
	t.Cleanup(func() { _ = env.Stop() })

	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(apiextv1.AddToScheme(scheme))
	utilruntime.Must(kcmv1.AddToScheme(scheme))
	utilruntime.Must(kcmv2.AddToScheme(scheme))

	cl, err := client.New(cfg, client.Options{Scheme: scheme})
	g.Expect(err).NotTo(HaveOccurred())
	ctx := t.Context()

	for _, manifest := range []string{`
kind: MultiClusterService
metadata: {name: folded}
spec:
  serviceSpec:
    syncMode: OneTime
    priority: 50
    stopOnConflict: true
    continueOnError: true
    reload: true
    driftExclusions: [{paths: [/spec/replicas]}]
    services: [{name: svc, namespace: ns, template: tpl}]
`, `
kind: MultiClusterService
metadata: {name: status}
spec:
  serviceSpec:
    priority: 50
    stopOnConflict: true
`, `
kind: MultiClusterService
metadata: {name: edited}
spec:
  serviceSpec:
    priority: 50
    services: [{name: svc, namespace: ns, template: tpl}]
`, `
kind: MultiClusterService
metadata: {name: changed}
spec:
  serviceSpec:
    priority: 50
`, `
kind: ClusterDeployment
metadata: {name: edited, namespace: ` + upgradeNS + `}
spec:
  template: tpl
  serviceSpec:
    priority: 50
    services: [{name: svc, namespace: ns, template: tpl}]
`, `
kind: MultiClusterService
metadata: {name: named}
spec:
  serviceSpec:
    provider: {name: other}
    priority: 50
`, `
kind: MultiClusterService
metadata: {name: configured}
spec:
  serviceSpec:
    provider: {config: {priority: 10}}
    stopOnConflict: true
`, `
kind: MultiClusterService
metadata: {name: defaults}
spec:
  serviceSpec:
    services: [{name: svc, namespace: ns, template: tpl}]
`, `
kind: ClusterDeployment
metadata: {name: folded, namespace: ` + upgradeNS + `}
spec:
  template: tpl
  serviceSpec:
    priority: 50
`} {
		obj := new(unstructured.Unstructured)
		g.Expect(yaml.Unmarshal([]byte(manifest), &obj.Object)).To(Succeed())
		obj.SetAPIVersion(kcmv1.GroupVersion.Group + "/" + legacyVersion)
		g.Expect(cl.Create(ctx, obj)).To(Succeed())
	}

	// The upgrade: the webhook server of the new build, then its CRDs.
	opts := &env.WebhookInstallOptions
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme: scheme,
		WebhookServer: webhook.NewServer(webhook.Options{
			Host:    opts.LocalServingHost,
			Port:    opts.LocalServingPort,
			CertDir: opts.LocalServingCertDir,
		}),
		Metrics: metricsserver.Options{BindAddress: "0"},
	})
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(SetupConversionWithManager(mgr)).To(Succeed())
	g.Expect((&ClusterDeploymentValidator{}).SetupWebhookWithManager(mgr)).To(Succeed())
	g.Expect((&MultiClusterServiceValidator{}).SetupWebhookWithManager(mgr)).To(Succeed())
	mgrCtx, stop := context.WithCancel(ctx)
	t.Cleanup(stop)
	go func() { _ = mgr.Start(mgrCtx) }()

	for name, crd := range current {
		installed := new(apiextv1.CustomResourceDefinition)
		g.Expect(cl.Get(ctx, client.ObjectKey{Name: name}, installed)).To(Succeed())
		installed.Spec = *crd.Spec.DeepCopy()
		installed.Spec.Conversion = &apiextv1.CustomResourceConversion{
			Strategy: apiextv1.WebhookConverter,
			Webhook: &apiextv1.WebhookConversion{
				ClientConfig: &apiextv1.WebhookClientConfig{
					URL:      new("https://" + net.JoinHostPort(opts.LocalServingHost, strconv.Itoa(opts.LocalServingPort)) + "/convert"),
					CABundle: opts.LocalServingCAData,
				},
				ConversionReviewVersions: []string{"v1"},
			},
		}
		g.Expect(cl.Update(ctx, installed)).To(Succeed())
	}

	// The v1beta1 validating webhooks, as the chart registers them.
	base := "https://" + net.JoinHostPort(opts.LocalServingHost, strconv.Itoa(opts.LocalServingPort))
	hooks := &admissionv1.ValidatingWebhookConfiguration{Name: "legacy"}
	for _, resource := range []string{"clusterdeployment", "multiclusterservice"} {
		hooks.Webhooks = append(hooks.Webhooks, admissionv1.ValidatingWebhook{
			Name:                    "validation.v1beta1." + resource + ".k0rdent.mirantis.com",
			AdmissionReviewVersions: []string{"v1"},
			SideEffects:             new(admissionv1.SideEffectClassNone),
			MatchPolicy:             new(admissionv1.Exact),
			ClientConfig: admissionv1.WebhookClientConfig{
				URL:      new(base + "/validate-k0rdent-mirantis-com-v1beta1-" + resource),
				CABundle: opts.LocalServingCAData,
			},
			Rules: []admissionv1.RuleWithOperations{{
				Operations:  []admissionv1.OperationType{admissionv1.Create, admissionv1.Update},
				APIGroups:   []string{kcmv1.GroupVersion.Group},
				APIVersions: []string{legacyVersion},
				Resources:   []string{resource + "s"},
			}},
		})
	}
	g.Expect(cl.Create(ctx, hooks)).To(Succeed())

	// read returns the object as served in that version.
	read := func(g Gomega, kind, version, name string) *unstructured.Unstructured {
		obj := new(unstructured.Unstructured)
		obj.SetGroupVersionKind(schema.GroupVersionKind{Group: kcmv1.GroupVersion.Group, Version: version, Kind: kind})
		key := client.ObjectKey{Name: name}
		if kind == kcmv1.ClusterDeploymentKind {
			key.Namespace = upgradeNS
		}
		g.Expect(cl.Get(ctx, key, obj)).To(Succeed())
		return obj
	}
	serviceSpec := func(g Gomega, kind, version, name string) string {
		spec, _, err := unstructured.NestedMap(read(g, kind, version, name).Object, "spec", "serviceSpec")
		g.Expect(err).NotTo(HaveOccurred())
		raw, err := json.Marshal(spec)
		g.Expect(err).NotTo(HaveOccurred())
		return string(raw)
	}

	const mcs = kcmv1.MultiClusterServiceKind
	// The new CRD is served a moment after its update.
	g.Eventually(func(g Gomega) { read(g, mcs, "v1beta2", "defaults") }).Should(Succeed())

	t.Run("deprecated fields are folded into provider.config", func(t *testing.T) {
		g := NewWithT(t)
		// reload is dropped, it was never honoured.
		g.Expect(serviceSpec(g, mcs, "v1beta2", "folded")).To(MatchJSON(`{
			"provider": {"config": {
				"syncMode": "OneTime", "priority": 50, "stopOnConflict": true, "continueOnError": true,
				"driftExclusions": [{"paths": ["/spec/replicas"]}]
			}},
			"services": [{"name": "svc", "namespace": "ns", "template": "tpl"}]
		}`))
		g.Expect(serviceSpec(g, kcmv1.ClusterDeploymentKind, "v1beta2", "folded")).To(MatchJSON(`{"provider": {"config": {"priority": 50}}}`))
	})

	t.Run("deprecated fields the old code ignored are dropped", func(t *testing.T) {
		g := NewWithT(t)
		g.Expect(serviceSpec(g, mcs, "v1beta2", "named")).To(MatchJSON(`{"provider": {"name": "other"}}`))
		g.Expect(serviceSpec(g, mcs, "v1beta2", "configured")).To(MatchJSON(`{"provider": {"config": {"priority": 10}}}`))
	})

	t.Run("CRD defaults make no provider.config", func(t *testing.T) {
		g := NewWithT(t)
		stored := read(g, mcs, legacyVersion, "defaults")
		syncMode, _, _ := unstructured.NestedString(stored.Object, "spec", "serviceSpec", "syncMode")
		g.Expect(syncMode).To(Equal("Continuous"))
		priority, _, _ := unstructured.NestedInt64(stored.Object, "spec", "serviceSpec", "priority")
		g.Expect(priority).To(BeEquivalentTo(100))

		_, found, _ := unstructured.NestedMap(read(g, mcs, "v1beta2", "defaults").Object, "spec", "serviceSpec", "provider", "config")
		g.Expect(found).To(BeFalse())
	})

	t.Run("v1beta1 serves the stored object until it is written", func(t *testing.T) {
		g := NewWithT(t)
		obj := read(g, mcs, legacyVersion, "folded")
		priority, _, _ := unstructured.NestedInt64(obj.Object, "spec", "serviceSpec", "priority")
		g.Expect(priority).To(BeEquivalentTo(50))
		_, found, _ := unstructured.NestedMap(obj.Object, "spec", "serviceSpec", "provider", "config")
		g.Expect(found).To(BeFalse())
	})

	setPriority := func(g Gomega, name string, priority int64) error {
		obj := read(g, mcs, legacyVersion, name)
		g.Expect(unstructured.SetNestedField(obj.Object, priority, "spec", "serviceSpec", "priority")).To(Succeed())
		return cl.Update(ctx, obj)
	}
	configPriority := func(g Gomega, name string) int64 {
		v, _, _ := unstructured.NestedInt64(read(g, mcs, "v1beta2", name).Object, "spec", "serviceSpec", "provider", "config", "priority")
		return v
	}

	legacyPriority := func(g Gomega, name string) int64 {
		v, _, _ := unstructured.NestedInt64(read(g, mcs, legacyVersion, name).Object, "spec", "serviceSpec", "priority")
		return v
	}
	folded := func(g Gomega, version, name string) bool {
		return read(g, mcs, version, name).GetAnnotations()[kcmv2.ProviderConfigFromDeprecatedFieldsAnnotation] == "true"
	}

	t.Run("v1beta1 change of a deprecated field of a legacy object is folded", func(t *testing.T) {
		g := NewWithT(t)
		g.Expect(setPriority(g, "changed", 60)).To(Succeed())
		g.Expect(configPriority(g, "changed")).To(BeEquivalentTo(60))
	})

	t.Run("v1beta1 write that leaves the deprecated fields alone stores v1beta2", func(t *testing.T) {
		g := NewWithT(t)
		obj := read(g, mcs, legacyVersion, "folded")
		obj.SetLabels(map[string]string{"touched": "true"})
		g.Expect(cl.Update(ctx, obj)).To(Succeed())

		g.Expect(configPriority(g, "folded")).To(BeEquivalentTo(50))
		g.Expect(folded(g, "v1beta2", "folded")).To(BeTrue())
	})

	// Stored as v1beta2 from here on, the v1beta1 view of "folded" is a conversion of it.
	t.Run("v1beta1 reads the deprecated fields it wrote", func(t *testing.T) {
		g := NewWithT(t)
		spec, _, _ := unstructured.NestedMap(read(g, mcs, legacyVersion, "folded").Object, "spec", "serviceSpec")
		g.Expect(spec).To(HaveKeyWithValue("syncMode", "OneTime"))
		g.Expect(spec).To(HaveKeyWithValue("priority", BeEquivalentTo(50)))
		g.Expect(spec).To(HaveKeyWithValue("stopOnConflict", true))
		g.Expect(spec).To(HaveKeyWithValue("continueOnError", true))
		g.Expect(spec).To(HaveKey("driftExclusions"))
		g.Expect(spec).NotTo(HaveKey("provider"))
	})

	// What a chart does on its upgrade: the same manifest again, then a changed one.
	t.Run("v1beta1 apply of the same and of a changed deprecated field takes effect", func(t *testing.T) {
		g := NewWithT(t)
		g.Expect(setPriority(g, "folded", 50)).To(Succeed())
		g.Expect(configPriority(g, "folded")).To(BeEquivalentTo(50))

		g.Expect(setPriority(g, "folded", 60)).To(Succeed())
		g.Expect(configPriority(g, "folded")).To(BeEquivalentTo(60))
		g.Expect(legacyPriority(g, "folded")).To(BeEquivalentTo(60))
	})

	t.Run("a key added through v1beta2 survives a v1beta1 write", func(t *testing.T) {
		g := NewWithT(t)
		obj := read(g, mcs, "v1beta2", "folded")
		g.Expect(unstructured.SetNestedField(obj.Object, true, "spec", "serviceSpec", "provider", "config", "extra")).To(Succeed())
		g.Expect(cl.Update(ctx, obj)).To(Succeed())

		g.Expect(setPriority(g, "folded", 70)).To(Succeed())
		config, _, _ := unstructured.NestedMap(read(g, mcs, "v1beta2", "folded").Object, "spec", "serviceSpec", "provider", "config")
		g.Expect(config).To(HaveKeyWithValue("extra", true))
		g.Expect(config).To(HaveKeyWithValue("priority", BeEquivalentTo(70)))
		g.Expect(config).To(HaveKeyWithValue("syncMode", "OneTime"))
	})

	// A manifest on its way to provider.config, with the deprecated field still in it.
	t.Run("a key set in provider.config through v1beta1 wins over the deprecated field", func(t *testing.T) {
		g := NewWithT(t)
		obj := read(g, mcs, legacyVersion, "folded")
		g.Expect(unstructured.SetNestedField(obj.Object, int64(80), "spec", "serviceSpec", "provider", "config", "priority")).To(Succeed())
		g.Expect(cl.Update(ctx, obj)).To(Succeed())

		g.Expect(configPriority(g, "folded")).To(BeEquivalentTo(80))
		g.Expect(legacyPriority(g, "folded")).To(BeEquivalentTo(80))
	})

	t.Run("v1beta1 removal of the deprecated fields removes the config", func(t *testing.T) {
		g := NewWithT(t)
		obj := read(g, mcs, legacyVersion, "changed")
		unstructured.RemoveNestedField(obj.Object, "spec", "serviceSpec", "priority")
		g.Expect(cl.Update(ctx, obj)).To(Succeed())

		_, found, _ := unstructured.NestedMap(read(g, mcs, "v1beta2", "changed").Object, "spec", "serviceSpec", "provider", "config")
		g.Expect(found).To(BeFalse())
		g.Expect(folded(g, "v1beta2", "changed")).To(BeFalse())
	})

	// The fields v1beta1 ignored stay ignored, and sending them again is not an error.
	t.Run("v1beta1 apply of the fields ignored next to a named provider or a config passes", func(t *testing.T) {
		g := NewWithT(t)
		for range 2 {
			g.Expect(setPriority(g, "named", 50)).To(Succeed())
			g.Expect(setPriority(g, "configured", 50)).To(Succeed())
		}
		g.Expect(serviceSpec(g, mcs, "v1beta2", "named")).To(MatchJSON(`{"provider": {"name": "other"}}`))
		g.Expect(serviceSpec(g, mcs, "v1beta2", "configured")).To(MatchJSON(`{"provider": {"config": {"priority": 10}}}`))
		g.Expect(folded(g, "v1beta2", "configured")).To(BeFalse())
	})

	// A restore or a re-sync of manifests written before the upgrade.
	t.Run("v1beta1 create with the deprecated fields is accepted", func(t *testing.T) {
		g := NewWithT(t)
		for name, spec := range map[string]map[string]any{
			"restored":            {"priority": int64(50), "reload": true},
			"restored-configured": {"priority": int64(50), "provider": map[string]any{"config": map[string]any{"priority": int64(10)}}},
		} {
			obj := new(unstructured.Unstructured)
			obj.SetGroupVersionKind(schema.GroupVersionKind{Group: kcmv1.GroupVersion.Group, Version: legacyVersion, Kind: mcs})
			obj.SetName(name)
			g.Expect(unstructured.SetNestedMap(obj.Object, spec, "spec", "serviceSpec")).To(Succeed())
			g.Expect(cl.Create(ctx, obj)).To(Succeed())
		}
		g.Expect(configPriority(g, "restored")).To(BeEquivalentTo(50))
		g.Expect(configPriority(g, "restored-configured")).To(BeEquivalentTo(10))

		// reload never reaches the stored object, so every apply sends it anew
		obj := read(g, mcs, legacyVersion, "restored")
		g.Expect(unstructured.SetNestedField(obj.Object, true, "spec", "serviceSpec", "reload")).To(Succeed())
		g.Expect(cl.Update(ctx, obj)).To(Succeed())
	})

	// The v1beta1 schema defaults the deprecated refs and not the opaque config.
	t.Run("v1beta1 apply of the refs a config of its own holds is accepted", func(t *testing.T) {
		g := NewWithT(t)
		refs := []any{map[string]any{"kind": "ConfigMap", "namespace": "ns", "name": "cm"}}
		spec := map[string]any{"policyRefs": refs, "provider": map[string]any{"config": map[string]any{"policyRefs": refs}}}

		obj := new(unstructured.Unstructured)
		obj.SetGroupVersionKind(schema.GroupVersionKind{Group: kcmv1.GroupVersion.Group, Version: legacyVersion, Kind: mcs})
		obj.SetName("both")
		g.Expect(unstructured.SetNestedMap(obj.Object, spec, "spec", "serviceSpec")).To(Succeed())
		g.Expect(cl.Create(ctx, obj)).To(Succeed())

		obj = read(g, mcs, legacyVersion, "both")
		g.Expect(unstructured.SetNestedSlice(obj.Object, refs, "spec", "serviceSpec", "policyRefs")).To(Succeed())
		g.Expect(cl.Update(ctx, obj)).To(Succeed())
	})

	for _, kind := range []string{mcs, kcmv1.ClusterDeploymentKind} {
		t.Run("v1beta1 edit of the services of a legacy "+kind+" is accepted", func(t *testing.T) {
			g := NewWithT(t)
			obj := read(g, kind, legacyVersion, "edited")
			services := []any{map[string]any{"name": "svc", "namespace": "ns", "template": "other"}}
			g.Expect(unstructured.SetNestedSlice(obj.Object, services, "spec", "serviceSpec", "services")).To(Succeed())
			g.Expect(cl.Update(ctx, obj)).To(Succeed())

			g.Expect(serviceSpec(g, kind, "v1beta2", "edited")).To(MatchJSON(`{
				"provider": {"config": {"priority": 50}},
				"services": [{"name": "svc", "namespace": "ns", "template": "other"}]
			}`))
		})
	}

	// What the controller does on its first reconcile after the upgrade.
	for _, kind := range []string{mcs, kcmv1.ClusterDeploymentKind} {
		t.Run("status write stores "+kind+" as v1beta2 with the folded config", func(t *testing.T) {
			g := NewWithT(t)
			name := "status"
			if kind == kcmv1.ClusterDeploymentKind {
				name = "folded"
			}
			priority := func(version string, path ...string) int64 {
				v, _, _ := unstructured.NestedInt64(read(g, kind, version, name).Object, append([]string{"spec", "serviceSpec"}, path...)...)
				return v
			}
			g.Expect(priority(legacyVersion, "priority")).To(BeEquivalentTo(50))

			obj := read(g, kind, "v1beta2", name)
			g.Expect(unstructured.SetNestedField(obj.Object, int64(1), "status", "observedGeneration")).To(Succeed())
			g.Expect(cl.Status().Update(ctx, obj)).To(Succeed())

			// v1beta1 keeps reading the field it wrote
			g.Expect(priority(legacyVersion, "priority")).To(BeEquivalentTo(50))
			g.Expect(priority("v1beta2", "provider", "config", "priority")).To(BeEquivalentTo(50))

			obj = read(g, kind, legacyVersion, name)
			obj.SetLabels(map[string]string{"touched": "true"})
			g.Expect(cl.Update(ctx, obj)).To(Succeed())

			// and a change of it reaches the config
			obj = read(g, kind, legacyVersion, name)
			g.Expect(unstructured.SetNestedField(obj.Object, int64(60), "spec", "serviceSpec", "priority")).To(Succeed())
			g.Expect(cl.Update(ctx, obj)).To(Succeed())
			g.Expect(priority("v1beta2", "provider", "config", "priority")).To(BeEquivalentTo(60))
		})
	}
}

// legacyCRD turns a current CRD into what a release before v1beta2 installed:
// v1beta1 alone, stored, with the deprecated serviceSpec fields still accepted.
func legacyCRD(crd *apiextv1.CustomResourceDefinition) *apiextv1.CustomResourceDefinition {
	old := crd.DeepCopy()
	old.Spec.Conversion = nil
	old.Spec.Versions = slices.DeleteFunc(old.Spec.Versions, func(v apiextv1.CustomResourceDefinitionVersion) bool {
		return v.Name != legacyVersion
	})
	version := &old.Spec.Versions[0]
	version.Storage, version.Deprecated, version.DeprecationWarning = true, false, nil
	return old
}

// TestConversionWithoutAdmission serves the conversion alone, as with the admission
// webhook turned off: an object stored as v1beta1 must still be readable as v1beta2.
func TestConversionWithoutAdmission(t *testing.T) {
	g := NewWithT(t)
	const name = "multiclusterservices.k0rdent.mirantis.com"

	chartCRDs, err := crds.Load(filepath.Join("..", "..", "templates", "provider", "kcm", "templates", "crds"))
	g.Expect(err).NotTo(HaveOccurred())
	i := slices.IndexFunc(chartCRDs, func(crd *apiextv1.CustomResourceDefinition) bool { return crd.Name == name })
	g.Expect(i).To(BeNumerically(">=", 0))
	current := chartCRDs[i]

	env := &envtest.Environment{CRDs: []*apiextv1.CustomResourceDefinition{legacyCRD(current)}}
	cfg, err := env.Start()
	g.Expect(err).NotTo(HaveOccurred())
	t.Cleanup(func() { _ = env.Stop() })

	scheme := runtime.NewScheme()
	utilruntime.Must(apiextv1.AddToScheme(scheme))
	utilruntime.Must(kcmv1.AddToScheme(scheme))
	utilruntime.Must(kcmv2.AddToScheme(scheme))
	cl, err := client.New(cfg, client.Options{Scheme: scheme})
	g.Expect(err).NotTo(HaveOccurred())
	ctx := t.Context()

	legacy := &kcmv1.MultiClusterService{
		Name: "legacy",
		Spec: kcmv1.MultiClusterServiceSpec{ServiceSpec: kcmv1.ServiceSpec{Priority: 50}}, //nolint:staticcheck // SA1019: a legacy object is what is stored
	}
	g.Expect(cl.Create(ctx, legacy)).To(Succeed())

	opts := &env.WebhookInstallOptions
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme: scheme,
		WebhookServer: webhook.NewServer(webhook.Options{
			Host:    opts.LocalServingHost,
			Port:    opts.LocalServingPort,
			CertDir: opts.LocalServingCertDir,
		}),
		Metrics: metricsserver.Options{BindAddress: "0"},
	})
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(SetupConversionWithManager(mgr)).To(Succeed())
	mgrCtx, stop := context.WithCancel(ctx)
	t.Cleanup(stop)
	go func() { _ = mgr.Start(mgrCtx) }()

	installed := new(apiextv1.CustomResourceDefinition)
	g.Expect(cl.Get(ctx, client.ObjectKey{Name: name}, installed)).To(Succeed())
	installed.Spec = *current.Spec.DeepCopy()
	installed.Spec.Conversion = &apiextv1.CustomResourceConversion{
		Strategy: apiextv1.WebhookConverter,
		Webhook: &apiextv1.WebhookConversion{
			ClientConfig: &apiextv1.WebhookClientConfig{
				URL:      new("https://" + net.JoinHostPort(opts.LocalServingHost, strconv.Itoa(opts.LocalServingPort)) + "/convert"),
				CABundle: opts.LocalServingCAData,
			},
			ConversionReviewVersions: []string{"v1"},
		},
	}
	g.Expect(cl.Update(ctx, installed)).To(Succeed())

	g.Eventually(func(g Gomega) {
		mcs := new(kcmv2.MultiClusterService)
		g.Expect(cl.Get(ctx, client.ObjectKey{Name: "legacy"}, mcs)).To(Succeed())
		g.Expect(mcs.Spec.ServiceSpec.Provider.Config).NotTo(BeNil())
		g.Expect(mcs.Spec.ServiceSpec.Provider.Config.Raw).To(MatchJSON(`{"priority":50}`))
	}).Should(Succeed())
}
