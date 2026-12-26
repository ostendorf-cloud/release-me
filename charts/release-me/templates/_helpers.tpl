{{/* SPDX-License-Identifier: Apache-2.0 */}}
{{/* The chart name. */}}
{{- define "release-me.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/* The base of every resource name. */}}
{{- define "release-me.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/* The name of a component resource. Argument: dict "root" . "component" "landing" */}}
{{- define "release-me.componentName" -}}
{{- printf "%s-%s" (include "release-me.fullname" .root) .component | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "release-me.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/* Argument: dict "root" . "component" "landing" */}}
{{- define "release-me.selectorLabels" -}}
app.kubernetes.io/name: {{ include "release-me.name" .root }}
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end }}

{{- define "release-me.labels" -}}
helm.sh/chart: {{ include "release-me.chart" .root }}
{{ include "release-me.selectorLabels" . }}
app.kubernetes.io/version: {{ .root.Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .root.Release.Service }}
{{- end }}

{{/* The names of the enabled components, separated by commas. */}}
{{- define "release-me.enabled" -}}
{{- $enabled := list }}
{{- range $name := list "landing" "docs" }}
{{- if (index $.Values $name).enabled }}{{ $enabled = append $enabled $name }}{{ end }}
{{- end }}
{{- join "," $enabled -}}
{{- end }}

{{/* The image reference. A digest wins over a tag. The tag defaults to appVersion. Argument: dict "root" . "values" <component values> */}}
{{- define "release-me.image" -}}
{{- if .values.imageDigest -}}
{{- printf "%s@%s" .values.imageRepository .values.imageDigest -}}
{{- else -}}
{{- printf "%s:%s" .values.imageRepository (default .root.Chart.AppVersion .values.imageTag) -}}
{{- end -}}
{{- end }}

{{/* The public address of a component: the value, or built from host, path and TLS secret, or empty. */}}
{{- define "release-me.publicUrl" -}}
{{- if .publicUrl -}}
{{- trimSuffix "/" .publicUrl -}}
{{- else if .ingressHost -}}
{{- printf "%s://%s%s" (ternary "https" "http" (ne (default "" .ingressTlsSecret) "")) .ingressHost (trimSuffix "/" (default "" .ingressPath)) -}}
{{- end -}}
{{- end }}

{{/* The path of a routing rule: the path, or / at the root of a host. */}}
{{- define "release-me.rulePath" -}}
{{- if . -}}{{ . }}{{- else -}}/{{- end -}}
{{- end }}

{{/* The address of the documentation for the landing page: the value, or the enabled docs component, or empty. */}}
{{- define "release-me.docsUrl" -}}
{{- if not .Values.landing.showDocsLink -}}
{{- else if .Values.landing.docsUrl -}}
{{- trimSuffix "/" .Values.landing.docsUrl -}}
{{- else if .Values.docs.enabled -}}
{{- include "release-me.publicUrl" .Values.docs -}}
{{- end -}}
{{- end }}

{{/*
The security context of the pod. With hardeningEnabled it is fixed and a value cannot weaken it (the
schema rejects one). Without it the chart sets none and the operator's podSecurityContext applies.
Argument: the values of the component.
*/}}
{{- define "release-me.podSecurityContext" -}}
{{- if .hardeningEnabled -}}
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
fsGroup: 65532
seccompProfile:
  type: RuntimeDefault
{{- else -}}
{{- with .podSecurityContext }}{{ toYaml . }}{{ end -}}
{{- end -}}
{{- end }}

{{/* The security context of the container, by the same rule. Argument: the values of the component. */}}
{{- define "release-me.securityContext" -}}
{{- if .hardeningEnabled -}}
{{ include "release-me.hardenedContainerContext" . }}
{{- else -}}
{{- with .securityContext }}{{ toYaml . }}{{ end -}}
{{- end -}}
{{- end }}

{{- define "release-me.hardenedContainerContext" -}}
privileged: false
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
capabilities:
  drop: ["ALL"]
seccompProfile:
  type: RuntimeDefault
{{- end }}

{{/* The variables the chart sets itself. extraEnv may not name one of them. */}}
{{- define "release-me.ownedEnv" -}}
STATIC_SERVER_LISTEN_ADDR STATIC_SERVER_PUBLIC_URL STATIC_SERVER_VAR_IMPRINT_URL STATIC_SERVER_VAR_PRIVACY_URL STATIC_SERVER_VAR_DOCS_URL STATIC_SERVER_VAR_REPOSITORY_URL STATIC_SERVER_VAR_PRIVACY_SELF_HOSTING STATIC_SERVER_VAR_PRIVACY_HETZNER_HOSTING STATIC_SERVER_VAR_PRIVACY_CLOUDFLARE STATIC_SERVER_VAR_PRIVACY_HETZNER_MAIL STATIC_SERVER_VAR_OPERATOR_NAME STATIC_SERVER_VAR_OPERATOR_STREET STATIC_SERVER_VAR_OPERATOR_POSTAL_CODE STATIC_SERVER_VAR_OPERATOR_CITY STATIC_SERVER_VAR_OPERATOR_EMAIL STATIC_SERVER_VAR_OPERATOR_COUNTRY STATIC_SERVER_VAR_OPERATOR_PHONE STATIC_SERVER_VAR_OPERATOR_REPRESENTATIVE STATIC_SERVER_VAR_OPERATOR_REGISTER STATIC_SERVER_VAR_OPERATOR_VAT_ID STATIC_SERVER_VAR_OPERATOR_CONTENT_RESPONSIBLE STATIC_SERVER_VAR_OPERATOR_DATA_PROTECTION STATIC_SERVER_METRICS_LISTEN_ADDR STATIC_SERVER_TLS_CERT_FILE STATIC_SERVER_TLS_KEY_FILE STATIC_SERVER_BEHIND_TLS_PROXY STATIC_SERVER_LOG_LEVEL STATIC_SERVER_DIR STATIC_SERVER_MANIFEST STATIC_SERVER_MODE
{{- end }}

{{/* Fails when extraEnv names a variable that the chart owns, any other setting of the server
(STATIC_SERVER_ without VAR_) or GODEBUG. A value of a manifest variable (STATIC_SERVER_VAR_*) is
allowed unless the chart sets it. Argument: the list. */}}
{{- define "release-me.checkExtraEnv" -}}
{{- $owned := splitList " " (include "release-me.ownedEnv" .) }}
{{- range . }}
{{- if or (has .name $owned) (and (hasPrefix "STATIC_SERVER_" .name) (not (hasPrefix "STATIC_SERVER_VAR_" .name))) (eq .name "GODEBUG") }}
{{- fail (printf "extraEnv: %s is set by the chart or changes the server. Use the values of the chart instead" .name) }}
{{- end }}
{{- end }}
{{- end }}

{{/* The variables of the legal pages of the landing page, only when set. The server reads any value
of a switch as on, also "false", so a switch that is off sets no variable. Argument: the root. */}}
{{- define "release-me.legalEnv" -}}
{{- range $key := list "privacySelfHosting" "privacyHetznerHosting" "privacyCloudflare" "privacyHetznerMail" }}
{{- if index $.Values $key }}
- name: STATIC_SERVER_VAR_{{ $key | snakecase | upper }}
  value: "true"
{{- end }}
{{- end }}
{{- range $field := list "name" "street" "postalCode" "city" "email" "country" "phone" "representative" "register" "vatId" "contentResponsible" "dataProtection" }}
{{- with index $.Values.operator $field }}
- name: STATIC_SERVER_VAR_OPERATOR_{{ $field | snakecase | upper }}
  value: {{ . | quote }}
{{- end }}
{{- end }}
{{- end }}

{{/* The environment of the server container of a component, as the items of an env list.
Argument: dict "root" . "component" "landing" "values" <component values> */}}
{{- define "release-me.containerEnv" -}}
{{- $values := .values }}
- name: STATIC_SERVER_LISTEN_ADDR
  value: ":3000"
{{- with include "release-me.publicUrl" $values }}
- name: STATIC_SERVER_PUBLIC_URL
  value: {{ . | quote }}
{{- end }}
{{- /* The server refuses a variable that the manifest does not declare. The manifest of the landing page declares all below, the one of the documentation only the two legal addresses. The addresses of the landing page are always set, also to an empty value: an empty value removes the link that the image has by default. The documentation gets its two only when set, and so do the operator and the switches. */}}
{{- if eq .component "landing" }}
- name: STATIC_SERVER_VAR_IMPRINT_URL
  value: {{ .root.Values.imprintUrl | quote }}
- name: STATIC_SERVER_VAR_PRIVACY_URL
  value: {{ .root.Values.privacyUrl | quote }}
- name: STATIC_SERVER_VAR_DOCS_URL
  value: {{ include "release-me.docsUrl" .root | quote }}
- name: STATIC_SERVER_VAR_REPOSITORY_URL
  value: {{ $values.repositoryUrl | quote }}
{{- include "release-me.legalEnv" .root }}
{{- else }}
{{- with .root.Values.imprintUrl }}
- name: STATIC_SERVER_VAR_IMPRINT_URL
  value: {{ . | quote }}
{{- end }}
{{- with .root.Values.privacyUrl }}
- name: STATIC_SERVER_VAR_PRIVACY_URL
  value: {{ . | quote }}
{{- end }}
{{- end }}
{{- if $values.metricsEnabled }}
- name: STATIC_SERVER_METRICS_LISTEN_ADDR
  value: "0.0.0.0:9091"
{{- end }}
{{- if $values.tlsSecretName }}
- name: STATIC_SERVER_TLS_CERT_FILE
  value: /tls/tls.crt
- name: STATIC_SERVER_TLS_KEY_FILE
  value: /tls/tls.key
{{- end }}
- name: STATIC_SERVER_BEHIND_TLS_PROXY
  value: {{ $values.behindTlsProxy | quote }}
- name: STATIC_SERVER_LOG_LEVEL
  value: {{ $values.logLevel | quote }}
{{- with $values.extraEnv }}
{{- include "release-me.checkExtraEnv" . }}
{{ toYaml . }}
{{- end }}
{{- end }}

{{/* The image of the test pod: repository, tag and digest. */}}
{{- define "release-me.testImage" -}}
{{- if .digest -}}
{{- printf "%s:%s@%s" .repository .tag .digest -}}
{{- else -}}
{{- printf "%s:%s" .repository .tag -}}
{{- end -}}
{{- end }}

{{/* The base path of a component: the path of its public address, without a trailing slash, or empty. */}}
{{- define "release-me.basePath" -}}
{{- $url := include "release-me.publicUrl" . -}}
{{- if $url -}}
{{- $parts := regexSplit "^https?://[^/]+" $url 2 -}}
{{- trimSuffix "/" (last $parts) -}}
{{- end -}}
{{- end }}
