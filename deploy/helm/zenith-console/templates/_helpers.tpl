{{/* Chart name. */}}
{{- define "zc.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/* Fully qualified app name. */}}
{{- define "zc.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 50 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 50 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 50 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{- define "zc.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "zc.selectorLabels" -}}
app.kubernetes.io/name: {{ include "zc.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/* The console's own pods, and not the trial database's. */}}
{{- define "zc.consoleSelectorLabels" -}}
{{ include "zc.selectorLabels" . }}
app.kubernetes.io/component: console
{{- end }}

{{- define "zc.labels" -}}
helm.sh/chart: {{ include "zc.chart" . }}
{{ include "zc.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: zenith
{{- with .Values.commonLabels }}
{{ toYaml . }}
{{- end }}
{{- end }}

{{- define "zc.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "zc.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "zc.image" -}}
{{- if .Values.image.digest }}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest }}
{{- else }}
{{- printf "%s:%s" .Values.image.repository (default .Chart.AppVersion .Values.image.tag) }}
{{- end }}
{{- end }}

{{/* Namespace task sandboxes run in. */}}
{{- define "zc.sandboxNamespace" -}}
{{- default .Release.Namespace .Values.sandboxes.namespace }}
{{- end }}

{{/* Service account of sandbox pods; empty when none is set. */}}
{{- define "zc.sandboxServiceAccountName" -}}
{{- if .Values.sandboxes.serviceAccount.create }}
{{- default (printf "%s-sandbox" (include "zc.fullname" .)) .Values.sandboxes.serviceAccount.name }}
{{- else }}
{{- .Values.sandboxes.serviceAccount.name }}
{{- end }}
{{- end }}

{{/* Name of the Secret holding the console's secrets. */}}
{{- define "zc.secretName" -}}
{{- default (include "zc.fullname" .) .Values.secret.existingSecret }}
{{- end }}

{{- define "zc.postgresql.fullname" -}}
{{- printf "%s-postgresql" (include "zc.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "zc.postgresql.secretName" -}}
{{- default (include "zc.postgresql.fullname" .) .Values.postgresql.auth.existingSecret }}
{{- end }}

{{- define "zc.postgresql.secretKey" -}}
{{- if .Values.postgresql.auth.existingSecret }}{{ .Values.postgresql.auth.existingSecretKey }}{{ else }}password{{ end }}
{{- end }}

{{/* Host of console.publicUrl without its port, for the Ingress. */}}
{{- define "zc.ingressHost" -}}
{{- if .Values.ingress.host }}
{{- .Values.ingress.host }}
{{- else }}
{{- (urlParse .Values.console.publicUrl).hostname }}
{{- end }}
{{- end }}

{{/*
Fail early on values that would start a console that can't work.
*/}}
{{- define "zc.validate" -}}
{{- if not (regexMatch "^https?://[^/?#]+/?$" .Values.console.publicUrl) }}
{{- fail "console.publicUrl is required: the URL people open, http(s)://host with no path, e.g. https://zenith.example.com" }}
{{- end }}
{{- with .Values.oidc }}
{{- if not .issuer }}
{{- fail "oidc.issuer is required: people sign in with OpenID Connect" }}
{{- end }}
{{- if not (or .adminEmails .memberEmails .approverEmails .adminGroups .approverGroups .memberGroups .memberDomains) }}
{{- fail "set at least oidc.adminEmails, or nobody can sign in" }}
{{- end }}
{{- end }}
{{- with .Values.smtp }}
{{- if and (not .address) (or .from .username .tls) }}
{{- fail "smtp.address is required when another smtp value is set" }}
{{- end }}
{{- if and .address (not .from) }}
{{- fail "smtp.from is required with smtp.address: the sender of the emails" }}
{{- end }}
{{- if and .username (eq .tls "none") }}
{{- fail "smtp.tls=none would send the password in the clear: use starttls or tls, or leave out smtp.username" }}
{{- end }}
{{- end }}
{{- if and .Values.secret.create (not .Values.secret.existingSecret) }}
{{- if ne (empty .Values.smtp.username) (empty .Values.secret.smtpPassword) }}
{{- fail "smtp.username and secret.smtpPassword go together" }}
{{- end }}
{{- if and (not .Values.secret.databaseUrl) (not .Values.postgresql.enabled) }}
{{- fail "secret.databaseUrl is required (PostgreSQL), or set postgresql.enabled=true for a trial database, or secret.existingSecret" }}
{{- end }}
{{- if not .Values.secret.oidcClientId }}
{{- fail "secret.oidcClientId is required, or set secret.existingSecret" }}
{{- end }}
{{- if and (gt (int .Values.replicaCount) 1) (not .Values.secret.secret) }}
{{- fail "secret.secret (32+ random characters) is required with more than one replica" }}
{{- end }}
{{- if and .Values.serviceMonitor.enabled (not .Values.serviceMonitor.bearerTokenSecret.name) (not .Values.secret.metricsToken) }}
{{- fail "serviceMonitor.enabled needs secret.metricsToken: /metrics is off without a token" }}
{{- end }}
{{- range $k, $v := .Values.secret.extra }}
{{- if hasPrefix "ZENITH_CONSOLE_" $k }}
{{- fail (printf "secret.extra.%s: names starting with ZENITH_CONSOLE_ have their own keys under secret" $k) }}
{{- end }}
{{- end }}
{{- end }}
{{- if and (not .Values.secret.create) (not .Values.secret.existingSecret) }}
{{- fail "secret.create=false needs secret.existingSecret" }}
{{- end }}
{{- if and .Values.sandboxes.createNamespace (eq (include "zc.sandboxNamespace" .) .Release.Namespace) }}
{{- fail "sandboxes.createNamespace needs sandboxes.namespace, other than the release namespace" }}
{{- end }}
{{- if and .Values.sandboxes.egressAllow (not .Values.sandboxes.networkPolicy.enabled) }}
{{- fail "sandboxes.egressAllow needs sandboxes.networkPolicy.enabled: the network policy is what keeps sandboxes to the allowlist" }}
{{- end }}
{{- $managed := list "ZENITH_CONSOLE_SANDBOX_EGRESS_ALLOW" "ZENITH_CONSOLE_EGRESS_IMAGE" "ZENITH_CONSOLE_EXECUTOR" "ZENITH_CONSOLE_KUBE_NAMESPACE" "ZENITH_CONSOLE_KUBE_SERVICE_ACCOUNT" "ZENITH_CONSOLE_PUBLIC_URL" "ZENITH_CONSOLE_ADDR" }}
{{- range $k, $v := .Values.console.env }}
{{- if has $k $managed }}
{{- fail (printf "console.env.%s: the chart sets this variable itself" $k) }}
{{- end }}
{{- end }}
{{- end }}

{{/* Egress rules of networkPolicy.restrictEgress: DNS, public HTTPS and extraEgress. */}}
{{- define "zc.publicEgress" -}}
- to:
    {{- toYaml (list .dnsSelector) | nindent 4 }}
  ports:
    - { port: 53, protocol: UDP }
    - { port: 53, protocol: TCP }
- to:
    - ipBlock:
        cidr: 0.0.0.0/0
        {{- with .blockedCidrs }}
        except:
          {{- toYaml . | nindent 10 }}
        {{- end }}
    - ipBlock:
        cidr: ::/0
        {{- with .blockedIpv6Cidrs }}
        except:
          {{- toYaml . | nindent 10 }}
        {{- end }}
  ports:
    - { port: 443, protocol: TCP }
{{- with .extraEgress }}
{{ toYaml . }}
{{- end }}
{{- end }}

{{/* Env var, only when the value is not empty. */}}
{{- define "zc.optEnv" -}}
{{- if .value }}
- name: {{ .name }}
  value: {{ .value | toString | quote }}
{{- end }}
{{- end }}

{{- define "zc.env" -}}
- name: ZENITH_CONSOLE_PUBLIC_URL
  value: {{ .Values.console.publicUrl | quote }}
- name: ZENITH_CONSOLE_EXECUTOR
  value: kubernetes
- name: ZENITH_CONSOLE_KUBE_NAMESPACE
  value: {{ include "zc.sandboxNamespace" . | quote }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_KUBE_SERVICE_ACCOUNT" "value" (include "zc.sandboxServiceAccountName" .)) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_SESSION_TTL" "value" .Values.console.sessionTTL) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_TRIGGER_LABEL" "value" .Values.console.triggerLabel) }}
{{- with .Values.sandboxes }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_ZENITH_IMAGE" "value" .image) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_SANDBOX_CPUS" "value" .cpu) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_SANDBOX_MEMORY" "value" .memory) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_KUBE_EPHEMERAL_STORAGE" "value" .ephemeralStorage) }}
{{- $selector := list }}
{{- range $k, $v := .nodeSelector }}
{{- $selector = append $selector (printf "%s=%s" $k (toString $v)) }}
{{- end }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_KUBE_NODE_SELECTOR" "value" (join "," $selector)) }}
{{- with .tolerations }}
- name: ZENITH_CONSOLE_KUBE_TOLERATIONS
  value: {{ toJson . | quote }}
{{- end }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_TASK_TIMEOUT" "value" .taskTimeout) }}
- name: ZENITH_CONSOLE_CLONE_DEPTH
  value: {{ .cloneDepth | int | quote }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_MAX_CONCURRENCY" "value" (int .maxConcurrency)) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_SANDBOX_PASS_ENV" "value" (join "," .passEnv)) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_KUBE_CACHE_CLAIM" "value" .cache.existingClaim) }}
{{- with .egressAllow }}
- name: ZENITH_CONSOLE_SANDBOX_EGRESS_ALLOW
  value: {{ join "," . | quote }}
- name: ZENITH_CONSOLE_EGRESS_IMAGE
  value: {{ include "zc.image" $ | quote }}
{{- end }}
{{- end }}
{{- with .Values.smtp }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_SMTP_ADDR" "value" .address) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_SMTP_FROM" "value" .from) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_SMTP_USERNAME" "value" .username) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_SMTP_TLS" "value" .tls) }}
{{- end }}
{{- with .Values.oidc }}
- name: ZENITH_CONSOLE_OIDC_ISSUER
  value: {{ .issuer | quote }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_OIDC_SCOPES" "value" (join "," .scopes)) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_OIDC_ADMIN_EMAILS" "value" (join "," .adminEmails)) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_OIDC_MEMBER_EMAILS" "value" (join "," .memberEmails)) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_OIDC_APPROVER_EMAILS" "value" (join "," .approverEmails)) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_OIDC_ADMIN_GROUPS" "value" (join "," .adminGroups)) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_OIDC_APPROVER_GROUPS" "value" (join "," .approverGroups)) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_OIDC_MEMBER_GROUPS" "value" (join "," .memberGroups)) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_OIDC_MEMBER_DOMAINS" "value" (join "," .memberDomains)) }}
{{- include "zc.optEnv" (dict "name" "ZENITH_CONSOLE_OIDC_GROUPS_CLAIM" "value" .groupsClaim) }}
{{- if not (kindIs "invalid" .requireEmailVerified) }}
- name: ZENITH_CONSOLE_OIDC_REQUIRE_EMAIL_VERIFIED
  value: {{ .requireEmailVerified | quote }}
{{- end }}
{{- end }}
{{- range $k, $v := .Values.console.env }}
- name: {{ $k }}
  value: {{ $v | toString | quote }}
{{- end }}
{{- if .Values.postgresql.enabled }}
# Kubernetes expands $(ZENITH_CONSOLE_POSTGRES_PASSWORD) below. The
# ZENITH_CONSOLE_ prefix keeps the password out of sandboxes and host settings.
- name: ZENITH_CONSOLE_POSTGRES_PASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ include "zc.postgresql.secretName" . }}
      key: {{ include "zc.postgresql.secretKey" . }}
- name: ZENITH_CONSOLE_DATABASE_URL
  value: {{ printf "postgres://%s:$(ZENITH_CONSOLE_POSTGRES_PASSWORD)@%s:5432/%s?sslmode=disable" .Values.postgresql.auth.username (include "zc.postgresql.fullname" .) .Values.postgresql.auth.database | quote }}
{{- end }}
{{- with .Values.extraEnv }}
{{ toYaml . }}
{{- end }}
{{- end }}
