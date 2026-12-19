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
	"fmt"

	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/conversion"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
)

// SetupConversionWithManager serves /convert for the kinds with more than one version.
// It is apart from the admission webhooks: the API server cannot read an object in a
// version other than the stored one without it, whether or not admission is enabled.
func SetupConversionWithManager(mgr ctrl.Manager) error {
	if err := ctrl.NewWebhookManagedBy(mgr, &kcmv2.ClusterDeployment{}).
		WithConverter(newClusterDeploymentConverter).
		Complete(); err != nil {
		return err
	}
	return ctrl.NewWebhookManagedBy(mgr, &kcmv2.MultiClusterService{}).
		WithConverter(newMultiClusterServiceConverter).
		Complete()
}

// The converters are registered explicitly instead of the Hub/Convertible methods:
// v1beta2 reuses types of v1beta1, so v1beta1 cannot import it back.

type clusterDeploymentConverter struct{}

func newClusterDeploymentConverter(*runtime.Scheme) (conversion.Converter, error) {
	return clusterDeploymentConverter{}, nil
}

func (clusterDeploymentConverter) ConvertObject(_ context.Context, src, dst runtime.Object) error {
	switch s := src.(type) {
	case *kcmv1.ClusterDeployment:
		if d, ok := dst.(*kcmv2.ClusterDeployment); ok {
			return kcmv2.ConvertClusterDeploymentFromV1beta1(s, d)
		}
	case *kcmv2.ClusterDeployment:
		if d, ok := dst.(*kcmv1.ClusterDeployment); ok {
			kcmv2.ConvertClusterDeploymentToV1beta1(s, d)
			return nil
		}
	}
	return fmt.Errorf("unsupported conversion from %T to %T", src, dst)
}

type multiClusterServiceConverter struct{}

func newMultiClusterServiceConverter(*runtime.Scheme) (conversion.Converter, error) {
	return multiClusterServiceConverter{}, nil
}

func (multiClusterServiceConverter) ConvertObject(_ context.Context, src, dst runtime.Object) error {
	switch s := src.(type) {
	case *kcmv1.MultiClusterService:
		if d, ok := dst.(*kcmv2.MultiClusterService); ok {
			return kcmv2.ConvertMultiClusterServiceFromV1beta1(s, d)
		}
	case *kcmv2.MultiClusterService:
		if d, ok := dst.(*kcmv1.MultiClusterService); ok {
			kcmv2.ConvertMultiClusterServiceToV1beta1(s, d)
			return nil
		}
	}
	return fmt.Errorf("unsupported conversion from %T to %T", src, dst)
}
