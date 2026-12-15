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

package sveltosconfig

import (
	"testing"

	helmcontrollerv2 "github.com/fluxcd/helm-controller/api/v2"
	fluxmeta "github.com/fluxcd/pkg/apis/meta"
	sourcev1 "github.com/fluxcd/source-controller/api/v1"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
)

func Test_CheckHelmSourceReady(t *testing.T) {
	t.Parallel()

	const (
		namespace = "default"
		tmplName  = "tmpl"
		chartName = "chart"
		repoName  = "repo"
	)

	newScheme := func() *runtime.Scheme {
		s := runtime.NewScheme()
		utilruntime.Must(kcmv1.AddToScheme(s))
		utilruntime.Must(sourcev1.AddToScheme(s))
		return s
	}

	newTemplate := func(chartRef *helmcontrollerv2.CrossNamespaceSourceReference) *kcmv1.ServiceTemplate {
		tmpl := &kcmv1.ServiceTemplate{
			Name: tmplName, Namespace: namespace,
		}
		tmpl.Status.ChartRef = chartRef
		return tmpl
	}

	t.Run("a template whose status has not been populated yet is rejected", func(t *testing.T) {
		t.Parallel()
		cl := fake.NewClientBuilder().WithScheme(newScheme()).Build()
		err := CheckHelmSourceReady(t.Context(), cl, newTemplate(nil))
		require.Error(t, err)
	})

	t.Run("a ChartRef naming a HelmChart that no longer exists is rejected", func(t *testing.T) {
		t.Parallel()
		cl := fake.NewClientBuilder().WithScheme(newScheme()).Build()
		tmpl := newTemplate(&helmcontrollerv2.CrossNamespaceSourceReference{Kind: "HelmChart", Namespace: namespace, Name: chartName})
		err := CheckHelmSourceReady(t.Context(), cl, tmpl)
		require.Error(t, err)
	})

	t.Run("a HelmChart whose HelmRepository source no longer exists is rejected", func(t *testing.T) {
		t.Parallel()
		chart := &sourcev1.HelmChart{
			Name: chartName, Namespace: namespace,
			Spec: sourcev1.HelmChartSpec{
				Chart:     "ingress-nginx",
				Version:   "1.0.0",
				SourceRef: sourcev1.LocalHelmChartSourceReference{Kind: sourcev1.HelmRepositoryKind, Name: repoName},
			},
		}
		cl := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(chart).Build()
		tmpl := newTemplate(&helmcontrollerv2.CrossNamespaceSourceReference{Kind: "HelmChart", Namespace: namespace, Name: chartName})
		err := CheckHelmSourceReady(t.Context(), cl, tmpl)
		require.Error(t, err)
	})

	t.Run("a HelmChart whose version cannot be determined is rejected", func(t *testing.T) {
		t.Parallel()
		// "*" is a valid chart version constraint but not a concrete version - exactly what
		// buildProfileSpec's semver.NewVersion call rejects when no artifact revision is
		// available to resolve it to one.
		chart := &sourcev1.HelmChart{
			Name: chartName, Namespace: namespace,
			Spec: sourcev1.HelmChartSpec{
				Chart:     "ingress-nginx",
				Version:   "*",
				SourceRef: sourcev1.LocalHelmChartSourceReference{Kind: sourcev1.HelmRepositoryKind, Name: repoName},
			},
		}
		repo := &sourcev1.HelmRepository{Name: repoName, Namespace: namespace}
		cl := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(chart, repo).Build()
		tmpl := newTemplate(&helmcontrollerv2.CrossNamespaceSourceReference{Kind: "HelmChart", Namespace: namespace, Name: chartName})
		err := CheckHelmSourceReady(t.Context(), cl, tmpl)
		require.Error(t, err)
	})

	t.Run("an unresolvable spec.version is valid when status.artifact.revision resolves it to a concrete version", func(t *testing.T) {
		t.Parallel()
		chart := &sourcev1.HelmChart{
			Name: chartName, Namespace: namespace,
			Spec: sourcev1.HelmChartSpec{
				Chart:     "ingress-nginx",
				Version:   "*",
				SourceRef: sourcev1.LocalHelmChartSourceReference{Kind: sourcev1.HelmRepositoryKind, Name: repoName},
			},
			Status: sourcev1.HelmChartStatus{
				Artifact: &fluxmeta.Artifact{Revision: "1.2.3"},
			},
		}
		repo := &sourcev1.HelmRepository{Name: repoName, Namespace: namespace}
		cl := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(chart, repo).Build()
		tmpl := newTemplate(&helmcontrollerv2.CrossNamespaceSourceReference{Kind: "HelmChart", Namespace: namespace, Name: chartName})
		require.NoError(t, CheckHelmSourceReady(t.Context(), cl, tmpl))
	})

	t.Run("a HelmChart backed by an existing HelmRepository is ready", func(t *testing.T) {
		t.Parallel()
		chart := &sourcev1.HelmChart{
			Name: chartName, Namespace: namespace,
			Spec: sourcev1.HelmChartSpec{
				Chart:     "ingress-nginx",
				Version:   "1.0.0",
				SourceRef: sourcev1.LocalHelmChartSourceReference{Kind: sourcev1.HelmRepositoryKind, Name: repoName},
			},
		}
		repo := &sourcev1.HelmRepository{Name: repoName, Namespace: namespace}
		cl := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(chart, repo).Build()
		tmpl := newTemplate(&helmcontrollerv2.CrossNamespaceSourceReference{Kind: "HelmChart", Namespace: namespace, Name: chartName})
		require.NoError(t, CheckHelmSourceReady(t.Context(), cl, tmpl))
	})

	t.Run("a HelmChart backed by an existing GitRepository is ready", func(t *testing.T) {
		t.Parallel()
		chart := &sourcev1.HelmChart{
			Name: chartName, Namespace: namespace,
			Spec: sourcev1.HelmChartSpec{
				Chart:     "./charts/ingress-nginx",
				Version:   "1.0.0",
				SourceRef: sourcev1.LocalHelmChartSourceReference{Kind: sourcev1.GitRepositoryKind, Name: repoName},
			},
		}
		repo := &sourcev1.GitRepository{Name: repoName, Namespace: namespace}
		cl := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(chart, repo).Build()
		tmpl := newTemplate(&helmcontrollerv2.CrossNamespaceSourceReference{Kind: "HelmChart", Namespace: namespace, Name: chartName})
		require.NoError(t, CheckHelmSourceReady(t.Context(), cl, tmpl))
	})

	t.Run("an unsupported HelmChart source kind is rejected", func(t *testing.T) {
		t.Parallel()
		chart := &sourcev1.HelmChart{
			Name: chartName, Namespace: namespace,
			Spec: sourcev1.HelmChartSpec{
				Chart:     "ingress-nginx",
				Version:   "1.0.0",
				SourceRef: sourcev1.LocalHelmChartSourceReference{Kind: "Bucket", Name: repoName},
			},
		}
		cl := fake.NewClientBuilder().WithScheme(newScheme()).WithObjects(chart).Build()
		tmpl := newTemplate(&helmcontrollerv2.CrossNamespaceSourceReference{Kind: "HelmChart", Namespace: namespace, Name: chartName})
		err := CheckHelmSourceReady(t.Context(), cl, tmpl)
		require.Error(t, err)
	})
}
