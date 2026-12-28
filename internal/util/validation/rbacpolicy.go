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

package validation

import (
	"context"
	"fmt"
	"strings"

	apivalidation "k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	kcmv2 "github.com/K0rdent/kcm/api/v1beta2"
)

// ValidateRBACPolicy performs structural validation that cannot be expressed via CRD schema
// (e.g. cross-field uniqueness).
func ValidateRBACPolicy(policy *kcmv1.RBACPolicy) error {
	names := make(map[string]struct{}, len(policy.Spec.Bindings))
	rolesWithRules := make(map[string]struct{}, len(policy.Spec.Bindings))
	for _, binding := range policy.Spec.Bindings {
		if _, exists := names[binding.Name]; exists {
			return fmt.Errorf("duplicate binding name %q", binding.Name)
		}
		names[binding.Name] = struct{}{}

		// binding.Name is concatenated into the generated ClusterRoleBinding's metadata.name, which
		// the child cluster's API server requires to be a valid DNS-1123 subdomain. Checking the
		// combined form here fails fast instead of only when the operator applies it.
		objectName := kcmv1.ClusterRoleBindingNamePrefix + binding.Name
		if errs := apivalidation.IsDNS1123Subdomain(objectName); len(errs) > 0 {
			return fmt.Errorf("binding name %q produces an invalid ClusterRoleBinding name %q: %s", binding.Name, objectName, strings.Join(errs, "; "))
		}

		seen := make(map[kcmv1.RBACPolicySubject]struct{}, len(binding.Subjects))
		for _, subject := range binding.Subjects {
			if _, exists := seen[subject]; exists {
				return fmt.Errorf("binding %q: duplicate subject %s %q", binding.Name, subject.Kind, subject.Name)
			}
			seen[subject] = struct{}{}
		}

		if len(binding.Rules) == 0 {
			continue
		}
		// With rules set, binding.ClusterRole names a ClusterRole this operator creates, so it has
		// to be a valid object name too.
		if errs := apivalidation.IsDNS1123Subdomain(binding.ClusterRole); len(errs) > 0 {
			return fmt.Errorf("binding %q: clusterRole %q is not a valid ClusterRole name: %s", binding.Name, binding.ClusterRole, strings.Join(errs, "; "))
		}
		if _, exists := rolesWithRules[binding.ClusterRole]; exists {
			return fmt.Errorf("clusterRole %q has rules defined in more than one binding", binding.ClusterRole)
		}
		rolesWithRules[binding.ClusterRole] = struct{}{}
	}

	return nil
}

// RBACPolicyDeletionAllowed returns an error if the given RBACPolicy is still referenced by any
// ClusterDeployment in its namespace, since those ClusterDeployments would be left pointing at a
// missing object.
func RBACPolicyDeletionAllowed(ctx context.Context, mgmtClient client.Client, policy *kcmv1.RBACPolicy) error {
	return deletionAllowedIfUnreferenced(ctx, mgmtClient, policy, kcmv2.ClusterDeploymentRBACPolicyIndexKey, "RBACPolicy")
}
