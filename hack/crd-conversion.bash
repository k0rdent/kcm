#!/usr/bin/env bash

# Copyright 2026
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

# Adds the conversion webhook to every generated CRD that serves more than one
# version. The endpoint is served by the KCM webhook server and signed by its
# certificate. Unconditional on purpose: the chart is also installed by a plain
# `helm install`, with no webhook server yet, before the Management turns it on
# (conversionWebhook.enabled, apart from the admission webhook), and the strategy
# must not flip with that switch. The API server only calls the webhook for a
# request in a version other than the stored one.
# Run by `make manifests` after controller-gen, on the chart's CRD files.
set -euo pipefail

YQ="${YQ:-yq}"

for crd in "$@"; do
	[[ "$("$YQ" eval '.spec.versions | length' "$crd")" -gt 1 ]] || continue

	grep -q '^  conversion:$' "$crd" && { echo "$crd: conversion already set" >&2; exit 1; }

	# Both insertions sit at fixed, unique lines of the controller-gen output.
	sed -i \
		-e '/^    helm.sh\/resource-policy: keep$/a\
    cert-manager.io/inject-ca-from: {{ include "kcm.webhook.certNamespace" . }}/{{ include "kcm.webhook.certName" . }}' \
		-e '/^spec:$/a\
  conversion:\
    strategy: Webhook\
    webhook:\
      clientConfig:\
        service:\
          name: {{ include "kcm.webhook.serviceName" . }}\
          namespace: {{ include "kcm.webhook.serviceNamespace" . }}\
          path: /convert\
      conversionReviewVersions:\
        - v1' \
		"$crd"
	echo "$crd: conversion webhook added"
done
