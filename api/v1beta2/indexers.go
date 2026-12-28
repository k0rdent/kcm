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

package v1beta2

import (
	"context"
	"errors"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
)

// SetupIndexers registers every indexer of the API: the v1beta1 ones plus those of the
// kinds that moved to v1beta2.
func SetupIndexers(ctx context.Context, mgr ctrl.Manager) error {
	merr := kcmv1.SetupIndexers(ctx, mgr)
	for _, f := range []func(context.Context, ctrl.Manager) error{
		setupClusterDeploymentIndexer,
		setupClusterDeploymentServicesIndexer,
		setupClusterDeploymentServiceTemplateChainIndexer,
		setupClusterDeploymentCredentialIndexer,
		setupClusterDeploymentAuthenticationIndexer,
		setupClusterDeploymentAuditPolicyIndexer,
		setupClusterDeploymentRBACPolicyIndexer,
		setupMultiClusterServiceServicesIndexer,
		setupMultiClusterServiceTemplateChainIndexer,
	} {
		merr = errors.Join(merr, f(ctx, mgr))
	}

	return merr
}

// cluster deployment

// ClusterDeploymentTemplateIndexKey indexer field name to extract ClusterTemplate name reference from a ClusterDeployment object.
const ClusterDeploymentTemplateIndexKey = ".spec.template"

func setupClusterDeploymentIndexer(ctx context.Context, mgr ctrl.Manager) error {
	return mgr.GetFieldIndexer().IndexField(ctx, &ClusterDeployment{}, ClusterDeploymentTemplateIndexKey, ExtractTemplateNameFromClusterDeployment)
}

// ExtractTemplateNameFromClusterDeployment returns referenced ClusterTemplate name
// declared in a ClusterDeployment object.
func ExtractTemplateNameFromClusterDeployment(rawObj client.Object) []string {
	cluster, ok := rawObj.(*ClusterDeployment)
	if !ok {
		return nil
	}

	return []string{cluster.Spec.Template}
}

// ClusterDeploymentServiceTemplatesIndexKey indexer field name to extract service templates names from a ClusterDeployment object.
const ClusterDeploymentServiceTemplatesIndexKey = ".spec.services[].Template"

func setupClusterDeploymentServicesIndexer(ctx context.Context, mgr ctrl.Manager) error {
	return mgr.GetFieldIndexer().IndexField(ctx, &ClusterDeployment{}, ClusterDeploymentServiceTemplatesIndexKey, ExtractServiceTemplateNamesFromClusterDeployment)
}

// ExtractServiceTemplateNamesFromClusterDeployment returns a list of service templates names
// declared in a ClusterDeployment object.
func ExtractServiceTemplateNamesFromClusterDeployment(rawObj client.Object) []string {
	cluster, ok := rawObj.(*ClusterDeployment)
	if !ok {
		return nil
	}

	templates := []string{}
	for _, s := range cluster.Spec.ServiceSpec.Services {
		templates = append(templates, s.Template)
	}

	return templates
}

// ClusterDeploymentServiceTemplateChainIndexKey indexer field name to extract service template chain name from a ClusterDeployment object.
const ClusterDeploymentServiceTemplateChainIndexKey = ".spec.serviceSpec.services[].templateChain"

func setupClusterDeploymentServiceTemplateChainIndexer(ctx context.Context, mgr ctrl.Manager) error {
	return mgr.GetFieldIndexer().IndexField(ctx, &ClusterDeployment{}, ClusterDeploymentServiceTemplateChainIndexKey, ExtractServiceTemplateChainNameFromClusterDeployment)
}

// ExtractServiceTemplateChainNameFromClusterDeployment returns a list of service template chain names
// declared in a ClusterDeployment object.
func ExtractServiceTemplateChainNameFromClusterDeployment(rawObj client.Object) []string {
	cluster, ok := rawObj.(*ClusterDeployment)
	if !ok {
		return nil
	}

	templateChains := []string{}
	for _, s := range cluster.Spec.ServiceSpec.Services {
		if s.TemplateChain == "" {
			continue
		}
		templateChains = append(templateChains, s.TemplateChain)
	}

	return templateChains
}

// ClusterDeploymentCredentialIndexKey indexer field name to extract Credential name reference from a ClusterDeployment object.
const ClusterDeploymentCredentialIndexKey = ".spec.credential"

func setupClusterDeploymentCredentialIndexer(ctx context.Context, mgr ctrl.Manager) error {
	return mgr.GetFieldIndexer().IndexField(ctx, &ClusterDeployment{}, ClusterDeploymentCredentialIndexKey, ExtractCredentialNameFromClusterDeployment)
}

// ExtractCredentialNameFromClusterDeployment returns referenced Credential name
// declared in a ClusterDeployment object.
func ExtractCredentialNameFromClusterDeployment(rawObj client.Object) []string {
	cluster, ok := rawObj.(*ClusterDeployment)
	if !ok {
		return nil
	}

	return []string{cluster.Spec.Credential}
}

// ClusterDeploymentAuthenticationIndexKey indexer field name to extract ClusterAuthentication name reference from a ClusterDeployment object.
const ClusterDeploymentAuthenticationIndexKey = ".spec.authentication"

func setupClusterDeploymentAuthenticationIndexer(ctx context.Context, mgr ctrl.Manager) error {
	return mgr.GetFieldIndexer().IndexField(ctx, &ClusterDeployment{}, ClusterDeploymentAuthenticationIndexKey, ExtractClusterAuthenticationNameFromClusterDeployment)
}

// ExtractClusterAuthenticationNameFromClusterDeployment returns referenced ClusterAuthentication name
// declared in a ClusterDeployment object.
func ExtractClusterAuthenticationNameFromClusterDeployment(rawObj client.Object) []string {
	cluster, ok := rawObj.(*ClusterDeployment)
	if !ok || cluster.Spec.ClusterAuth == "" {
		return nil
	}

	return []string{cluster.Spec.ClusterAuth}
}

// ClusterDeploymentAuditPolicyIndexKey indexer field name to extract ClusterAuditPolicy name reference from a ClusterDeployment object.
const ClusterDeploymentAuditPolicyIndexKey = ".spec.auditPolicy"

func setupClusterDeploymentAuditPolicyIndexer(ctx context.Context, mgr ctrl.Manager) error {
	return mgr.GetFieldIndexer().IndexField(ctx, &ClusterDeployment{}, ClusterDeploymentAuditPolicyIndexKey, ExtractClusterAuditPolicyNameFromClusterDeployment)
}

// ExtractClusterAuditPolicyNameFromClusterDeployment returns referenced [github.com/K0rdent/kcm/api/v1beta1.ClusterAuditPolicy] name
// declared in a ClusterDeployment object.
func ExtractClusterAuditPolicyNameFromClusterDeployment(rawObj client.Object) []string {
	cluster, ok := rawObj.(*ClusterDeployment)
	if !ok || cluster.Spec.AuditPolicy == "" {
		return nil
	}

	return []string{cluster.Spec.AuditPolicy}
}

// ClusterDeploymentRBACPolicyIndexKey indexer field name to extract RBACPolicy name reference from a ClusterDeployment object.
const ClusterDeploymentRBACPolicyIndexKey = ".spec.rbacPolicy"

func setupClusterDeploymentRBACPolicyIndexer(ctx context.Context, mgr ctrl.Manager) error {
	return mgr.GetFieldIndexer().IndexField(ctx, &ClusterDeployment{}, ClusterDeploymentRBACPolicyIndexKey, ExtractRBACPolicyNameFromClusterDeployment)
}

// ExtractRBACPolicyNameFromClusterDeployment returns referenced [github.com/K0rdent/kcm/api/v1beta1.RBACPolicy] name
// declared in a ClusterDeployment object.
func ExtractRBACPolicyNameFromClusterDeployment(rawObj client.Object) []string {
	cluster, ok := rawObj.(*ClusterDeployment)
	if !ok || cluster.Spec.RBACPolicy == "" {
		return nil
	}

	return []string{cluster.Spec.RBACPolicy}
}

// multicluster service

// MultiClusterServiceTemplatesIndexKey indexer field name to extract service templates names from a MultiClusterService object.
const MultiClusterServiceTemplatesIndexKey = "serviceTemplates"

func setupMultiClusterServiceServicesIndexer(ctx context.Context, mgr ctrl.Manager) error {
	return mgr.GetFieldIndexer().IndexField(ctx, &MultiClusterService{}, MultiClusterServiceTemplatesIndexKey, ExtractServiceTemplateNamesFromMultiClusterService)
}

// ExtractServiceTemplateNamesFromMultiClusterService returns a list of service templates names
// declared in a MultiClusterService object.
func ExtractServiceTemplateNamesFromMultiClusterService(rawObj client.Object) []string {
	mcs, ok := rawObj.(*MultiClusterService)
	if !ok {
		return nil
	}

	templates := make([]string, len(mcs.Spec.ServiceSpec.Services))
	for i, s := range mcs.Spec.ServiceSpec.Services {
		templates[i] = s.Template
	}

	return templates
}

// MultiClusterServiceTemplateChainIndexKey indexer field name to extract template chain names from a MultiClusterService object.
const MultiClusterServiceTemplateChainIndexKey = ".spec.serviceSpec.services[].templateChain"

func setupMultiClusterServiceTemplateChainIndexer(ctx context.Context, mgr ctrl.Manager) error {
	return mgr.GetFieldIndexer().IndexField(ctx, &MultiClusterService{}, MultiClusterServiceTemplateChainIndexKey, ExtractServiceTemplateChainNamesFromMultiClusterService)
}

// ExtractServiceTemplateChainNamesFromMultiClusterService returns a list of template chain names
// declared in a MultiClusterService object.
func ExtractServiceTemplateChainNamesFromMultiClusterService(rawObj client.Object) []string {
	mcs, ok := rawObj.(*MultiClusterService)
	if !ok {
		return nil
	}

	templateChains := []string{}
	for _, s := range mcs.Spec.ServiceSpec.Services {
		if s.TemplateChain == "" {
			continue
		}
		templateChains = append(templateChains, s.TemplateChain)
	}

	return templateChains
}
