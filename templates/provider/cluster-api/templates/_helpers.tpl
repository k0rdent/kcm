{{/*
Build proxy env vars if global.proxy is set
*/}}
{{- define "coreProvider.proxyEnv" -}}
{{- $global := .Values.global | default dict -}}
{{- $proxy := $global.proxy | default dict -}}
{{- $localProxy := .Values.proxy | default dict -}}
{{- if and $localProxy.enabled $proxy.secretName }}
env:
  - name: HTTP_PROXY
    valueFrom:
      secretKeyRef:
        name: {{ $proxy.secretName }}
        key: HTTP_PROXY
        optional: true
  - name: http_proxy
    valueFrom:
      secretKeyRef:
        name: {{ $proxy.secretName }}
        key: HTTP_PROXY
        optional: true
  - name: HTTPS_PROXY
    valueFrom:
      secretKeyRef:
        name: {{ $proxy.secretName }}
        key: HTTPS_PROXY
        optional: true
  - name: https_proxy
    valueFrom:
      secretKeyRef:
        name: {{ $proxy.secretName }}
        key: HTTPS_PROXY
        optional: true
  - name: NO_PROXY
    valueFrom:
      secretKeyRef:
        name: {{ $proxy.secretName }}
        key: NO_PROXY
        optional: true
  - name: no_proxy
    valueFrom:
      secretKeyRef:
        name: {{ $proxy.secretName }}
        key: NO_PROXY
        optional: true
{{- end }}
{{- end }}

{{/*
Image of the core provider manager container, empty when global.registry is not set, so the image from the provider
components is kept. The tag is a separate value from the chart appVersion, since the appVersion also sets
the CoreProvider version and the tag of the components to fetch
*/}}
{{- define "coreProvider.image" -}}
{{- $global := .Values.global | default dict -}}
{{- $image := .Values.image | default dict -}}
{{- if $global.registry -}}
{{- printf "%s/capi/cluster-api-controller:%s" $global.registry ($image.tag | default .Chart.AppVersion) -}}
{{- end -}}
{{- end }}

{{/*
Build the default deployment settings
*/}}
{{- define "coreProvider.deployment.default" -}}
{{- $global := .Values.global | default dict -}}

{{- $deployment := dict -}}
{{- $container := dict "name" "manager" -}}

{{- /* Image */ -}}
{{- with (include "coreProvider.image" .) }}
{{- $_ := set $container "imageUrl" . -}}
{{- end }}

{{- /* Proxy env vars */ -}}
{{- $proxyEnv := include "coreProvider.proxyEnv" . | fromYaml -}}
{{- if $proxyEnv }}
{{- $_ := set $container "env" $proxyEnv.env -}}
{{- end }}

{{- /* Add container only if something was configured */ -}}
{{- if gt (len $container) 1 }}
{{- $_ := set $deployment "containers" (list $container) -}}
{{- end }}

{{- /* Image pull secrets */ -}}
{{- if $global.imagePullSecrets }}
{{- $_ := set $deployment "imagePullSecrets" $global.imagePullSecrets -}}
{{- end }}

{{- toYaml $deployment -}}
{{- end }}

{{/*
Merge deployment settings while preserving default containers.
Containers are merged by name with user values taking precedence.
*/}}
{{- define "coreProvider.deployment.merge" -}}
{{- $default := .default | default dict -}}
{{- $user := .user | default dict -}}
{{- $merged := merge (deepCopy $user) (deepCopy $default) -}}

{{- $hasDefaultContainers := hasKey $default "containers" -}}
{{- $hasUserContainers := hasKey $user "containers" -}}
{{- if or $hasDefaultContainers $hasUserContainers -}}
{{- $defaultContainers := get $default "containers" | default list -}}
{{- $userContainers := get $user "containers" | default list -}}
{{- if and (kindIs "slice" $defaultContainers) (kindIs "slice" $userContainers) -}}
{{- $userContainersByName := dict -}}
{{- range $userContainer := $userContainers -}}
{{- $name := $userContainer.name | default "" -}}
{{- if ne $name "" -}}
{{- $_ := set $userContainersByName $name $userContainer -}}
{{- end -}}
{{- end -}}

{{- $defaultNames := dict -}}
{{- $mergedContainers := list -}}
{{- range $defaultContainer := $defaultContainers -}}
{{- $name := $defaultContainer.name | default "" -}}
{{- if ne $name "" -}}
{{- $_ := set $defaultNames $name true -}}
{{- end -}}
{{- if and (ne $name "") (hasKey $userContainersByName $name) -}}
{{- $mergedContainer := merge (deepCopy (get $userContainersByName $name)) (deepCopy $defaultContainer) -}}
{{- $hasDefaultEnv := hasKey $defaultContainer "env" -}}
{{- $userContainer := get $userContainersByName $name -}}
{{- $hasUserEnv := hasKey $userContainer "env" -}}
{{- if or $hasDefaultEnv $hasUserEnv -}}
{{- $defaultEnv := get $defaultContainer "env" | default list -}}
{{- $userEnv := get $userContainer "env" | default list -}}
{{- if and (kindIs "slice" $defaultEnv) (kindIs "slice" $userEnv) -}}
{{- $userEnvByName := dict -}}
{{- range $item := $userEnv -}}
{{- $envName := $item.name | default "" -}}
{{- if ne $envName "" -}}
{{- $_ := set $userEnvByName $envName $item -}}
{{- end -}}
{{- end -}}

{{- $defaultEnvNames := dict -}}
{{- $mergedEnv := list -}}
{{- range $item := $defaultEnv -}}
{{- $envName := $item.name | default "" -}}
{{- if ne $envName "" -}}
{{- $_ := set $defaultEnvNames $envName true -}}
{{- end -}}
{{- if and (ne $envName "") (hasKey $userEnvByName $envName) -}}
{{- $mergedEnv = append $mergedEnv (get $userEnvByName $envName) -}}
{{- else -}}
{{- $mergedEnv = append $mergedEnv $item -}}
{{- end -}}
{{- end -}}

{{- range $item := $userEnv -}}
{{- $envName := $item.name | default "" -}}
{{- if or (eq $envName "") (not (hasKey $defaultEnvNames $envName)) -}}
{{- $mergedEnv = append $mergedEnv $item -}}
{{- end -}}
{{- end -}}

{{- $_ := set $mergedContainer "env" $mergedEnv -}}
{{- end -}}
{{- end -}}
{{- $mergedContainers = append $mergedContainers $mergedContainer -}}
{{- else -}}
{{- $mergedContainers = append $mergedContainers $defaultContainer -}}
{{- end -}}
{{- end -}}

{{- range $userContainer := $userContainers -}}
{{- $name := $userContainer.name | default "" -}}
{{- if or (eq $name "") (not (hasKey $defaultNames $name)) -}}
{{- $mergedContainers = append $mergedContainers $userContainer -}}
{{- end -}}
{{- end -}}

{{- $_ := set $merged "containers" $mergedContainers -}}
{{- end -}}
{{- end -}}

{{- $hasDefaultImagePullSecrets := hasKey $default "imagePullSecrets" -}}
{{- $hasUserImagePullSecrets := hasKey $user "imagePullSecrets" -}}
{{- if or $hasDefaultImagePullSecrets $hasUserImagePullSecrets -}}
{{- $defaultImagePullSecrets := get $default "imagePullSecrets" | default list -}}
{{- $userImagePullSecrets := get $user "imagePullSecrets" | default list -}}
{{- if and (kindIs "slice" $defaultImagePullSecrets) (kindIs "slice" $userImagePullSecrets) -}}
{{- $userImagePullSecretsByName := dict -}}
{{- range $secret := $userImagePullSecrets -}}
{{- $name := $secret.name | default "" -}}
{{- if ne $name "" -}}
{{- $_ := set $userImagePullSecretsByName $name $secret -}}
{{- end -}}
{{- end -}}

{{- $defaultImagePullSecretNames := dict -}}
{{- $mergedImagePullSecrets := list -}}
{{- range $secret := $defaultImagePullSecrets -}}
{{- $name := $secret.name | default "" -}}
{{- if ne $name "" -}}
{{- $_ := set $defaultImagePullSecretNames $name true -}}
{{- end -}}
{{- if and (ne $name "") (hasKey $userImagePullSecretsByName $name) -}}
{{- $mergedImagePullSecrets = append $mergedImagePullSecrets (get $userImagePullSecretsByName $name) -}}
{{- else -}}
{{- $mergedImagePullSecrets = append $mergedImagePullSecrets $secret -}}
{{- end -}}
{{- end -}}

{{- range $secret := $userImagePullSecrets -}}
{{- $name := $secret.name | default "" -}}
{{- if or (eq $name "") (not (hasKey $defaultImagePullSecretNames $name)) -}}
{{- $mergedImagePullSecrets = append $mergedImagePullSecrets $secret -}}
{{- end -}}
{{- end -}}

{{- $_ := set $merged "imagePullSecrets" $mergedImagePullSecrets -}}
{{- end -}}
{{- end -}}

{{- $hasDefaultTolerations := hasKey $default "tolerations" -}}
{{- $hasUserTolerations := hasKey $user "tolerations" -}}
{{- if or $hasDefaultTolerations $hasUserTolerations -}}
{{- $defaultTolerations := get $default "tolerations" | default list -}}
{{- $userTolerations := get $user "tolerations" | default list -}}
{{- if and (kindIs "slice" $defaultTolerations) (kindIs "slice" $userTolerations) -}}
{{- $_ := set $merged "tolerations" (concat $defaultTolerations $userTolerations) -}}
{{- end -}}
{{- end -}}

{{- toYaml $merged -}}
{{- end }}

{{/*
Merge default deployment settings with user-provided overrides
*/}}
{{- define "coreProvider.deployment" -}}
{{- $default := include "coreProvider.deployment.default" . | fromYaml | default dict -}}
{{- $user := .Values.deployment | default dict -}}
{{- include "coreProvider.deployment.merge" (dict "default" $default "user" $user) -}}
{{- end }}

{{/*
Build default core provider patches
*/}}
{{- define "coreProvider.patches.default" -}}
{{- $global := .Values.global | default dict -}}
{{- if and (hasKey $global "imagePullSecrets") (not $global.imagePullSecrets) }}
- patch: |
    - op: add
      path: /spec/template/spec/imagePullSecrets
      value:
        []
  target:
    group: apps
    version: v1
    kind: Deployment
    namespace: {{ .Release.Namespace }}
{{- end }}
{{- if hasKey $global "enableProvidersReload" }}
- patch: |
    apiVersion: apps/v1
    kind: Deployment
    metadata:
      annotations:
        reloader.stakater.com/auto: {{ if $global.enableProvidersReload }}"true"{{ else }}"false"{{ end }}
  target:
    group: apps
    version: v1
    kind: Deployment
    namespace: {{ .Release.Namespace }}
{{- end }}
{{- with (include "coreProvider.logDiscoveryConfig" . | trim) }}
- patch: |
    apiVersion: apps/v1
    kind: Deployment
    spec:
      template:
        metadata:
          annotations:
            io.opentelemetry.discovery.logs.manager/enabled: "true"
            io.opentelemetry.discovery.logs.manager/config: |
              {{- . | nindent 14 }}
  target:
    group: apps
    version: v1
    kind: Deployment
    namespace: {{ $.Release.Namespace }}
{{- end }}
{{- end }}

{{/*
Merge default core provider patches with user-provided overrides
*/}}
{{- define "coreProvider.patches" -}}
{{- $defaultYAML := include "coreProvider.patches.default" . -}}
{{- $default := list -}}
{{- if ne (trim $defaultYAML) "" -}}
{{- $default = ($defaultYAML | fromYamlArray) -}}
{{- end -}}
{{- $user := .Values.patches | default list -}}
{{- if not (kindIs "slice" $user) -}}
{{- $user = list -}}
{{- end -}}
{{- $items := concat $user $default -}}
{{- if gt (len $items) 0 -}}
{{- toYaml $items -}}
{{- end -}}
{{- end }}

{{/*
Build default core provider feature gates
*/}}
{{- define "coreProvider.featureGates.default" -}}
{{- if eq (include "inPlaceUpdates.enabled" .) "true" }}
InPlaceUpdates: true
RuntimeSDK: true
{{- end }}
{{- end }}

{{/*
Manager settings with the default feature gates and JSON logging, user-provided feature gates and additional args take precedence.
Fails if the resulting InPlaceUpdates feature gate is enabled without the RuntimeSDK one,
since the core provider manager exits on start with such a combination
*/}}
{{- define "coreProvider.manager" -}}
{{- $manager := deepCopy (.Values.manager | default dict) -}}
{{- $default := include "coreProvider.featureGates.default" . | fromYaml | default dict -}}
{{- if $default -}}
{{- $featureGates := $manager.featureGates | default dict -}}
{{- range $gate, $value := $default -}}
{{- if not (hasKey $featureGates $gate) -}}
{{- $_ := set $featureGates $gate $value -}}
{{- end -}}
{{- end -}}
{{- $_ := set $manager "featureGates" $featureGates -}}
{{- end -}}
{{- $additionalArgs := $manager.additionalArgs | default dict -}}
{{- if not (hasKey $additionalArgs "--logging-format") -}}
{{- $_ := set $additionalArgs "--logging-format" "json" -}}
{{- end -}}
{{- $_ := set $manager "additionalArgs" $additionalArgs -}}
{{- $featureGates := $manager.featureGates | default dict -}}
{{- if and (eq (toString (get $featureGates "InPlaceUpdates")) "true") (ne (toString (get $featureGates "RuntimeSDK")) "true") -}}
{{- fail "manager.featureGates.InPlaceUpdates requires manager.featureGates.RuntimeSDK to be enabled" -}}
{{- end -}}
{{- toYaml $manager -}}
{{- end }}

{{/*
Whether in-place updates are enabled, the chart value takes precedence over the global one
*/}}
{{- define "inPlaceUpdates.enabled" -}}
{{- $global := .Values.global | default dict -}}
{{- $enabled := (.Values.inPlaceUpdates | default dict).enabled -}}
{{- if kindIs "bool" $enabled -}}
{{- $enabled -}}
{{- else -}}
{{- $global.enableInPlaceUpdates | default false -}}
{{- end -}}
{{- end }}

{{/*
KOF log-discovery config for the manager container, which writes klog JSON
(--logging-format=json): epoch milliseconds in ts, verbosity in v, and err only on error lines
*/}}
{{- define "coreProvider.logDiscoveryConfig" -}}
operators:
  - id: container-parser
    type: container
    max_log_size: 102400
  - id: json-parser
    type: json_parser
    if: body matches "^\\s*\\{"
    parse_from: body
    parse_to: attributes
    on_error: send_quiet
    timestamp:
      parse_from: attributes.ts
      layout_type: epoch
      layout: ms
  - id: error-level
    type: add
    if: attributes.err != nil
    field: attributes.log_level
    value: error
  - id: info-level
    type: add
    if: attributes.err == nil and attributes.v != nil
    field: attributes.log_level
    value: info
  - id: severity
    type: severity_parser
    if: attributes.log_level != nil
    parse_from: attributes.log_level
{{- end }}
