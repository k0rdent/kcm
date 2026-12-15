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

package helm

import (
	"context"
	"maps"
	"time"

	helmcontrollerv2 "github.com/fluxcd/helm-controller/api/v2"
	fluxmeta "github.com/fluxcd/pkg/apis/meta"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
)

const (
	DefaultReconcileInterval = 10 * time.Minute
)

type ReconcileHelmReleaseOpts struct {
	Values            *apiextv1.JSON
	OwnerReference    *metav1.OwnerReference
	ChartRef          *helmcontrollerv2.CrossNamespaceSourceReference
	ReconcileInterval *time.Duration
	Install           *helmcontrollerv2.Install
	Upgrade           *helmcontrollerv2.Upgrade
	// DisableWait, if set, sets only spec.install.disableWait and spec.upgrade.disableWait, after Install and
	// Upgrade are applied. A false value is written only where spec.install or spec.upgrade already exists, so a
	// HelmRelease that never had the option keeps its spec as it is.
	DisableWait   *DisableWait
	KubeConfigRef *fluxmeta.SecretKeyReference
	Labels        map[string]string

	ReleaseName     string
	TargetNamespace string
	DependsOn       []helmcontrollerv2.DependencyReference
	Timeout         time.Duration
}

// DisableWait holds the values for a HelmRelease's spec.install.disableWait and spec.upgrade.disableWait.
type DisableWait struct {
	Install bool
	Upgrade bool
}

func ReconcileHelmRelease(ctx context.Context,
	cl client.Client,
	name string,
	namespace string,
	opts ReconcileHelmReleaseOpts,
) (*helmcontrollerv2.HelmRelease, controllerutil.OperationResult, error) {
	hr := &helmcontrollerv2.HelmRelease{
		Name:      name,
		Namespace: namespace,
	}

	operation, err := ctrl.CreateOrUpdate(ctx, cl, hr, func() error {
		if hr.Labels == nil {
			hr.Labels = make(map[string]string)
		}
		hr.Labels[kcmv1.KCMManagedLabelKey] = kcmv1.KCMManagedLabelValue
		maps.Copy(hr.Labels, opts.Labels)

		if opts.OwnerReference != nil {
			hr.OwnerReferences = []metav1.OwnerReference{*opts.OwnerReference}
		}

		hr.Spec.ChartRef = opts.ChartRef
		hr.Spec.Interval = metav1.Duration{Duration: func() time.Duration {
			if opts.ReconcileInterval != nil {
				return *opts.ReconcileInterval
			}
			return DefaultReconcileInterval
		}()}
		hr.Spec.ReleaseName = name
		if opts.ReleaseName != "" {
			hr.Spec.ReleaseName = opts.ReleaseName
		}

		if opts.Values != nil {
			hr.Spec.Values = opts.Values
		}
		if opts.DependsOn != nil {
			hr.Spec.DependsOn = opts.DependsOn
		}
		if opts.TargetNamespace != "" {
			hr.Spec.TargetNamespace = opts.TargetNamespace
		}
		if opts.Timeout != 0 {
			hr.Spec.Timeout = &metav1.Duration{Duration: opts.Timeout}
		}
		if opts.Install != nil {
			hr.Spec.Install = opts.Install
		}
		if opts.Upgrade != nil {
			hr.Spec.Upgrade = opts.Upgrade
		}
		if opts.DisableWait != nil {
			if opts.DisableWait.Install || hr.Spec.Install != nil {
				if hr.Spec.Install == nil {
					hr.Spec.Install = &helmcontrollerv2.Install{}
				}
				hr.Spec.Install.DisableWait = opts.DisableWait.Install
			}
			if opts.DisableWait.Upgrade || hr.Spec.Upgrade != nil {
				if hr.Spec.Upgrade == nil {
					hr.Spec.Upgrade = &helmcontrollerv2.Upgrade{}
				}
				hr.Spec.Upgrade.DisableWait = opts.DisableWait.Upgrade
			}
		}
		if opts.KubeConfigRef != nil {
			hr.Spec.KubeConfig = &fluxmeta.KubeConfigReference{
				SecretRef: opts.KubeConfigRef,
			}
		}
		return nil
	})
	if err != nil {
		return nil, operation, err
	}

	return hr, operation, nil
}

func DeleteHelmRelease(ctx context.Context, cl client.Client, name, namespace string) error {
	err := cl.Delete(ctx, &helmcontrollerv2.HelmRelease{
		Name:      name,
		Namespace: namespace,
	})
	if client.IgnoreNotFound(err) != nil {
		return err
	}
	return nil
}

// ReleaseName constructs a helm release name by combining an optional prefix with a name. If prefix is empty,
// it returns the name unchanged. This is used for HelmRelease naming conventions where regional resources
// are prefixed with the region name.
func ReleaseName(prefix, name string) string {
	if prefix != "" {
		return prefix + "-" + name
	}
	return name
}
