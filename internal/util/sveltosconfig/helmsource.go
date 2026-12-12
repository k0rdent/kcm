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
	"context"
	"fmt"

	"github.com/Masterminds/semver/v3"
	sourcev1 "github.com/fluxcd/source-controller/api/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
)

// CheckHelmSourceReady verifies that template's HelmChart (named by its Status.ChartRef) and
// that chart's own source - a HelmRepository or GitRepository - still exist, and that the
// chart's version can still be determined, without resolving any of it into anything
// deployable. The Sveltos adapter's helmChartFromSpecOrRef (internal/controller/adapters/sveltos)
// does the same three things while actually building a Profile's HelmChart entry, as part of
// reconciling a ServiceSet; if any of them fails by then, that reconcile fails. Calling this
// first authorizing a provider switch - which deletes the working ServiceSet so a replacement
// can be created under the new provider - catches that case before the working one is gone,
// rather than after. Only applies to a template using Spec.Helm.ChartRef or ChartSpec, which is
// what populates Status.ChartRef in the first place: a template using Spec.Helm.ChartSource, or
// no Spec.Helm at all, resolves through a different path the adapter's getHelmCharts dispatches
// to instead, and must not be checked as if it were this one - calling this for either is the
// caller's responsibility to avoid, matching that same dispatch.
func CheckHelmSourceReady(ctx context.Context, c client.Client, template *kcmv1.ServiceTemplate) error {
	if template.GetCommonStatus() == nil || template.GetCommonStatus().ChartRef == nil {
		return fmt.Errorf("status for ServiceTemplate %s/%s has not been updated yet", template.Namespace, template.Name)
	}
	chartRef := client.ObjectKey{
		Namespace: template.GetCommonStatus().ChartRef.Namespace,
		Name:      template.GetCommonStatus().ChartRef.Name,
	}
	chart := new(sourcev1.HelmChart)
	if err := c.Get(ctx, chartRef, chart); err != nil {
		return fmt.Errorf("failed to get HelmChart %s referenced by ServiceTemplate %s/%s: %w", chartRef, template.Namespace, template.Name, err)
	}

	// Mirrors helmChartFromSpecOrRef's own chart-version resolution exactly: prefer
	// status.artifact.revision when it is itself valid semver (the resolved version for a
	// chart from a GitRepository), falling back to spec.version (which can be a constraint
	// like "*", not a concrete version) only when that preferred value is absent or invalid.
	chartVersion := chart.Spec.Version
	if chart.Status.Artifact != nil && chart.Status.Artifact.Revision != "" {
		if _, err := semver.NewVersion(chart.Status.Artifact.Revision); err == nil {
			chartVersion = chart.Status.Artifact.Revision
		}
	}
	if _, err := semver.NewVersion(chartVersion); err != nil {
		return fmt.Errorf("failed to determine version %s of HelmChart %s referenced by ServiceTemplate %s/%s: %w",
			chartVersion, chartRef, template.Namespace, template.Name, err)
	}

	repoRef := client.ObjectKey{
		// The source is always in the HelmChart's own namespace, same as helmChartFromSpecOrRef.
		Namespace: chart.Namespace,
		Name:      chart.Spec.SourceRef.Name,
	}
	switch chart.Spec.SourceRef.Kind {
	case sourcev1.HelmRepositoryKind:
		if err := c.Get(ctx, repoRef, new(sourcev1.HelmRepository)); err != nil {
			return fmt.Errorf("failed to get HelmRepository %s referenced by HelmChart %s: %w", repoRef, chartRef, err)
		}
	case sourcev1.GitRepositoryKind:
		if err := c.Get(ctx, repoRef, new(sourcev1.GitRepository)); err != nil {
			return fmt.Errorf("failed to get GitRepository %s referenced by HelmChart %s: %w", repoRef, chartRef, err)
		}
	default:
		return fmt.Errorf("unsupported HelmChart source kind %s for %s", chart.Spec.SourceRef.Kind, chartRef)
	}
	return nil
}
