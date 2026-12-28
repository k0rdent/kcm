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
	"reflect"
	"testing"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
)

func TestExtractTemplateNameFromClusterDeployment(t *testing.T) {
	if got := ExtractTemplateNameFromClusterDeployment(&ClusterDeployment{Spec: ClusterDeploymentSpec{Template: "tpl1"}}); !reflect.DeepEqual(got, []string{"tpl1"}) {
		t.Errorf("got %v, want [tpl1]", got)
	}
	if got := ExtractTemplateNameFromClusterDeployment(&kcmv1.Region{}); got != nil {
		t.Errorf("got %v, want nil for non-ClusterDeployment object", got)
	}
}

func TestExtractServiceTemplateNamesFromClusterDeployment(t *testing.T) {
	cd := &ClusterDeployment{Spec: ClusterDeploymentSpec{ServiceSpec: ServiceSpec{
		Services: []kcmv1.Service{{Template: "svc1"}, {Template: "svc2"}},
	}}}
	if got := ExtractServiceTemplateNamesFromClusterDeployment(cd); !reflect.DeepEqual(got, []string{"svc1", "svc2"}) {
		t.Errorf("got %v, want [svc1 svc2]", got)
	}
	if got := ExtractServiceTemplateNamesFromClusterDeployment(&kcmv1.Region{}); got != nil {
		t.Errorf("got %v, want nil for non-ClusterDeployment object", got)
	}
}

func TestExtractServiceTemplateChainNameFromClusterDeployment(t *testing.T) {
	cd := &ClusterDeployment{Spec: ClusterDeploymentSpec{ServiceSpec: ServiceSpec{
		Services: []kcmv1.Service{{Template: "svc1", TemplateChain: "chain1"}, {Template: "svc2"}},
	}}}
	if got := ExtractServiceTemplateChainNameFromClusterDeployment(cd); !reflect.DeepEqual(got, []string{"chain1"}) {
		t.Errorf("got %v, want [chain1] (svc2 has no chain)", got)
	}
	if got := ExtractServiceTemplateChainNameFromClusterDeployment(&kcmv1.Region{}); got != nil {
		t.Errorf("got %v, want nil for non-ClusterDeployment object", got)
	}
}

func TestExtractCredentialNameFromClusterDeployment(t *testing.T) {
	if got := ExtractCredentialNameFromClusterDeployment(&ClusterDeployment{Spec: ClusterDeploymentSpec{Credential: "cred1"}}); !reflect.DeepEqual(got, []string{"cred1"}) {
		t.Errorf("got %v, want [cred1]", got)
	}
	if got := ExtractCredentialNameFromClusterDeployment(&kcmv1.Region{}); got != nil {
		t.Errorf("got %v, want nil for non-ClusterDeployment object", got)
	}
}

func TestExtractClusterAuthenticationNameFromClusterDeployment(t *testing.T) {
	if got := ExtractClusterAuthenticationNameFromClusterDeployment(&ClusterDeployment{Spec: ClusterDeploymentSpec{ClusterAuth: "auth1"}}); !reflect.DeepEqual(got, []string{"auth1"}) {
		t.Errorf("got %v, want [auth1]", got)
	}
	if got := ExtractClusterAuthenticationNameFromClusterDeployment(&ClusterDeployment{}); got != nil {
		t.Errorf("got %v, want nil for empty ClusterAuth", got)
	}
	if got := ExtractClusterAuthenticationNameFromClusterDeployment(&kcmv1.Region{}); got != nil {
		t.Errorf("got %v, want nil for non-ClusterDeployment object", got)
	}
}

func TestExtractClusterAuditPolicyNameFromClusterDeployment(t *testing.T) {
	if got := ExtractClusterAuditPolicyNameFromClusterDeployment(&ClusterDeployment{Spec: ClusterDeploymentSpec{AuditPolicy: "policy1"}}); !reflect.DeepEqual(got, []string{"policy1"}) {
		t.Errorf("got %v, want [policy1]", got)
	}
	if got := ExtractClusterAuditPolicyNameFromClusterDeployment(&ClusterDeployment{}); got != nil {
		t.Errorf("got %v, want nil for empty AuditPolicy", got)
	}
	if got := ExtractClusterAuditPolicyNameFromClusterDeployment(&kcmv1.Region{}); got != nil {
		t.Errorf("got %v, want nil for non-ClusterDeployment object", got)
	}
}

func TestExtractRBACPolicyNameFromClusterDeployment(t *testing.T) {
	if got := ExtractRBACPolicyNameFromClusterDeployment(&ClusterDeployment{Spec: ClusterDeploymentSpec{RBACPolicy: "rbac1"}}); !reflect.DeepEqual(got, []string{"rbac1"}) {
		t.Errorf("got %v, want [rbac1]", got)
	}
	if got := ExtractRBACPolicyNameFromClusterDeployment(&ClusterDeployment{}); got != nil {
		t.Errorf("got %v, want nil for empty RBACPolicy", got)
	}
}

func TestExtractServiceTemplateNamesFromMultiClusterService(t *testing.T) {
	mcs := &MultiClusterService{Spec: MultiClusterServiceSpec{ServiceSpec: ServiceSpec{
		Services: []kcmv1.Service{{Template: "svc1"}, {Template: "svc2"}},
	}}}
	if got := ExtractServiceTemplateNamesFromMultiClusterService(mcs); !reflect.DeepEqual(got, []string{"svc1", "svc2"}) {
		t.Errorf("got %v, want [svc1 svc2]", got)
	}
	if got := ExtractServiceTemplateNamesFromMultiClusterService(&kcmv1.Region{}); got != nil {
		t.Errorf("got %v, want nil for non-MultiClusterService object", got)
	}
}

func TestExtractServiceTemplateChainNamesFromMultiClusterService(t *testing.T) {
	mcs := &MultiClusterService{Spec: MultiClusterServiceSpec{ServiceSpec: ServiceSpec{
		Services: []kcmv1.Service{{Template: "svc1", TemplateChain: "chain1"}, {Template: "svc2"}},
	}}}
	if got := ExtractServiceTemplateChainNamesFromMultiClusterService(mcs); !reflect.DeepEqual(got, []string{"chain1"}) {
		t.Errorf("got %v, want [chain1]", got)
	}
	if got := ExtractServiceTemplateChainNamesFromMultiClusterService(&kcmv1.Region{}); got != nil {
		t.Errorf("got %v, want nil for non-MultiClusterService object", got)
	}
}
