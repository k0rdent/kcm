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

package clusterdeployment

import (
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
)

const (
	DefaultName      = "clusterdeployment"
	DefaultNamespace = metav1.NamespaceDefault
)

type Opt func(clusterDeployment *kcmv2.ClusterDeployment)

func NewClusterDeployment(opts ...Opt) *kcmv2.ClusterDeployment {
	p := &kcmv2.ClusterDeployment{
		Name:      DefaultName,
		Namespace: DefaultNamespace,
	}

	for _, opt := range opts {
		opt(p)
	}
	return p
}

func WithName(name string) Opt {
	return func(p *kcmv2.ClusterDeployment) {
		p.Name = name
	}
}

func WithNamespace(namespace string) Opt {
	return func(p *kcmv2.ClusterDeployment) {
		p.Namespace = namespace
	}
}

func WithDryRun(dryRun bool) Opt {
	return func(p *kcmv2.ClusterDeployment) {
		p.Spec.DryRun = dryRun
	}
}

func WithClusterTemplate(templateName string) Opt {
	return func(p *kcmv2.ClusterDeployment) {
		p.Spec.Template = templateName
	}
}

func WithConfig(config string) Opt {
	return func(p *kcmv2.ClusterDeployment) {
		p.Spec.Config = &apiextv1.JSON{
			Raw: []byte(config),
		}
	}
}

func WithServiceTemplate(templateName string) Opt {
	return func(p *kcmv2.ClusterDeployment) {
		p.Spec.ServiceSpec.Services = append(p.Spec.ServiceSpec.Services, kcmv1.Service{
			Template: templateName,
		})
	}
}

func WithServiceSpec(serviceSpec kcmv2.ServiceSpec) Opt {
	return func(p *kcmv2.ClusterDeployment) {
		p.Spec.ServiceSpec = serviceSpec
	}
}

func WithCredential(credName string) Opt {
	return func(p *kcmv2.ClusterDeployment) {
		p.Spec.Credential = credName
	}
}

func WithDataSource(dsName string) Opt {
	return func(p *kcmv2.ClusterDeployment) {
		p.Spec.DataSource = dsName
	}
}

func WithClusterAuthentication(clAuthName string) Opt {
	return func(p *kcmv2.ClusterDeployment) {
		p.Spec.ClusterAuth = clAuthName
	}
}

func WithClusterAuditPolicy(auditPolicy string) Opt {
	return func(p *kcmv2.ClusterDeployment) {
		p.Spec.AuditPolicy = auditPolicy
	}
}

func WithRBACPolicy(rbacPolicy string) Opt {
	return func(p *kcmv2.ClusterDeployment) {
		p.Spec.RBACPolicy = rbacPolicy
	}
}

func WithAvailableUpgrades(availableUpgrades []string) Opt {
	return func(p *kcmv2.ClusterDeployment) {
		p.Status.AvailableUpgrades = availableUpgrades
	}
}

func WithRegion(region string) Opt {
	return func(p *kcmv2.ClusterDeployment) {
		p.Status.Region = region
	}
}
