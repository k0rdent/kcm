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

package serviceset

import kcmv1 "github.com/K0rdent/kcm/api/v1beta1"

// OrphansServicesOnDelete reports whether the deletion of the given ServiceSet is requested
// to leave its services deployed, through the
// [github.com/K0rdent/kcm/api/v1beta1.ServiceSetOrphanServicesOnDeleteAnnotation] set to "true".
func OrphansServicesOnDelete(serviceSet *kcmv1.ServiceSet) bool {
	return serviceSet.GetAnnotations()[kcmv1.ServiceSetOrphanServicesOnDeleteAnnotation] == "true"
}
