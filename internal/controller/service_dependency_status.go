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

package controller

import (
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/equality"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kcmv1 "github.com/K0rdent/kcm/api/v1beta1"
	"github.com/K0rdent/kcm/internal/serviceset"
)

// heldService is a declared service whose desired spec has not reached an owned ServiceSet.
type heldService struct {
	key client.ObjectKey
	// want is the desired template, with the version when only that differs.
	want string
	// got is the template in the ServiceSet spec, empty when absent.
	got string
	// staleConfig marks a matching template with outdated values or Helm settings.
	staleConfig bool
	// clusters counts the ServiceSets holding it back.
	clusters int
}

// maxHeldServicesListed bounds how many held services the message names.
const maxHeldServicesListed = 3

// maxHeldServicesMessageBytes bounds the message persisted on the owner's status.
const maxHeldServicesMessageBytes = 1024

// setServiceDependencyReadyCondition sets ServiceDependencyReady: False while
// FilterServiceDependencies holds any declared service at its previous spec in an
// owned ServiceSet. Without it a hold that never resolves looks converged (KSM-207).
// Missing ServiceSets are reported by the caller's other conditions.
func setServiceDependencyReadyCondition(
	conditions *[]metav1.Condition,
	generation int64,
	desiredServices []kcmv1.Service,
	serviceSets []kcmv1.ServiceSet,
) {
	c := metav1.Condition{
		Type:               kcmv1.ServiceDependencyReadyCondition,
		Status:             metav1.ConditionTrue,
		Reason:             kcmv1.SucceededReason,
		ObservedGeneration: generation,
	}

	if held, desired := heldServices(desiredServices, serviceSets); len(held) > 0 {
		c.Status = metav1.ConditionFalse
		c.Reason = kcmv1.ServiceDependencyNotReadyReason
		c.Message = heldServicesMessage(held, desired)
	}

	apimeta.SetStatusCondition(conditions, c)
}

// heldServices returns, in declaration order, the services not yet propagated to every
// owned ServiceSet, and the number of services expected to propagate.
// Disabled services are never emitted, so they are skipped.
func heldServices(desiredServices []kcmv1.Service, serviceSets []kcmv1.ServiceSet) (_ []heldService, desired int) {
	wanted := make(map[client.ObjectKey]kcmv1.Service, len(desiredServices))
	order := make([]client.ObjectKey, 0, len(desiredServices))
	for _, svc := range desiredServices {
		if svc.Disable {
			continue
		}
		key := serviceset.ServiceKey(svc.Namespace, svc.Name)
		if _, seen := wanted[key]; !seen {
			order = append(order, key)
		}
		wanted[key] = svc
	}
	if len(wanted) == 0 {
		return nil, 0
	}

	held := make(map[client.ObjectKey]*heldService, len(wanted))
	for _, ss := range serviceSets {
		if !ss.DeletionTimestamp.IsZero() {
			continue
		}

		deployed := make(map[client.ObjectKey]kcmv1.ServiceWithValues, len(ss.Spec.Services))
		for _, svc := range ss.Spec.Services {
			deployed[serviceset.ServiceKey(svc.Namespace, svc.Name)] = svc
		}

		for key, want := range wanted {
			got, present := deployed[key]
			sameTemplate := present && got.Template == want.Template
			// An omitted version is resolved later and is not a mismatch.
			staleVersion := sameTemplate && want.Version != "" && got.Version != want.Version
			staleConfig := sameTemplate && !staleVersion && !sameConfig(got, want)
			if sameTemplate && !staleVersion && !staleConfig {
				continue
			}
			h, ok := held[key]
			if !ok {
				h = &heldService{key: key, want: want.Template, got: got.Template}
				if staleVersion {
					h.want += "@" + want.Version
					h.got += "@" + got.Version
				}
				held[key] = h
			}
			h.staleConfig = h.staleConfig || staleConfig
			h.clusters++
		}
	}
	if len(held) == 0 {
		return nil, len(wanted)
	}

	result := make([]heldService, 0, len(held))
	for _, key := range order {
		if h, ok := held[key]; ok {
			result = append(result, *h)
		}
	}
	return result, len(wanted)
}

// sameConfig reports whether got carries want's values and Helm settings; a held
// service keeps its stored ones (BuildServicesList).
func sameConfig(got kcmv1.ServiceWithValues, want kcmv1.Service) bool {
	return got.Values == want.Values &&
		equality.Semantic.DeepEqual(got.ValuesFrom, want.ValuesFrom) &&
		equality.Semantic.DeepEqual(got.HelmOptions, want.HelmOptions) &&
		got.HelmAction == want.HelmAction
}

// heldServicesMessage renders held into a message bounded to maxHeldServicesMessageBytes.
func heldServicesMessage(held []heldService, desired int) string {
	listed := min(len(held), maxHeldServicesListed)
	parts := make([]string, 0, listed)
	for _, h := range held[:listed] {
		got := h.got
		if got == "" {
			got = "<not present>"
		}
		part := fmt.Sprintf("%s/%s has %s, wants %s", h.key.Namespace, h.key.Name, got, h.want)
		if h.staleConfig {
			part = fmt.Sprintf("%s/%s has outdated values or Helm settings at %s", h.key.Namespace, h.key.Name, h.want)
		}
		if h.clusters > 1 {
			part += fmt.Sprintf(" (on %d clusters)", h.clusters)
		}
		parts = append(parts, part)
	}

	msg := fmt.Sprintf("%d of %d service(s) not yet propagated to the owned ServiceSet(s), waiting on service dependencies: %s",
		len(held), desired, strings.Join(parts, "; "))
	if len(held) > listed {
		msg += fmt.Sprintf("; and %d more", len(held)-listed)
	}
	if len(msg) <= maxHeldServicesMessageBytes {
		return msg
	}

	omittedBytes := len(msg) - maxHeldServicesMessageBytes
	truncated := strings.ToValidUTF8(msg[:maxHeldServicesMessageBytes], "")
	return fmt.Sprintf("%s... (%d bytes omitted, diff the spec against the owned ServiceSet(s) for the full list)",
		truncated, omittedBytes)
}
