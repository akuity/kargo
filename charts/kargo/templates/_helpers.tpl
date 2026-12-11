{{/* vim: set filetype=mustache: */}}
{{/*
Expand the name of the chart.
*/}}
{{- define "kargo.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/*
kargo.validateNoLegacySecretNamespaces fails the render if either
global.clusterSecretsNamespace or controller.globalCredentials.namespaces
remains set. Both were replaced by global.systemResources.namespace and
global.sharedResources.namespace, respectively, as of v1.9.0. The automatic
Secret migration that bridged the old and new settings was removed in
v1.12.0, so upgrading with either legacy setting still defined is no longer
safe.

Call this from the top-level conditional of any template belonging to a
component that consumes global.systemResources.namespace or
global.sharedResources.namespace. NOTES.txt is not a reliable place for this
check: it is never rendered by `helm template`, which is how most GitOps
tooling (e.g. Argo CD) applies this chart.
*/}}
{{- define "kargo.validateNoLegacySecretNamespaces" -}}
{{- if dig "clusterSecretsNamespace" "" .Values.global }}
{{- fail "global.clusterSecretsNamespace is no longer supported as of v1.12.0 and the automatic Secret migration that used to bridge it to global.systemResources.namespace has been removed. Remove this setting from your values. If you GitOps your Secrets, Kargo will no longer read from, or sync to, the old namespace -- make sure the Secrets it referenced already exist in the namespace specified by global.systemResources.namespace before upgrading." }}
{{- end }}
{{- if dig "globalCredentials" "namespaces" list .Values.controller }}
{{- fail "controller.globalCredentials.namespaces is no longer supported as of v1.12.0 and the automatic Secret migration that used to bridge it to global.sharedResources.namespace has been removed. Remove this setting from your values. If you GitOps your Secrets, Kargo will no longer read from, or sync to, the old namespace(s) -- make sure the Secrets they referenced already exist in the namespace specified by global.sharedResources.namespace before upgrading." }}
{{- end }}
{{- end -}}

{{/*
kargo.controller.suffix returns `-<controller.id>` when controller.id is set,
empty otherwise.
*/}}
{{- define "kargo.controller.suffix" -}}
{{- if .Values.controller.id -}}-{{ .Values.controller.id }}{{- end -}}
{{- end -}}

{{/*
kargo.controller.fullname returns the controller's base name, suffixed, if
applicable with `-<controller.id>`. Setting `controller.id` therefore allows for
installing multiple controllers into a single cluster or even a single namespace
(each as its own, separate Helm release) without name collisions.
*/}}
{{- define "kargo.controller.fullname" -}}
kargo-controller{{ include "kargo.controller.suffix" . }}
{{- end -}}

{{/*
kargo.controller.idLabel emits the `akuity.io/kargo-controller-id` label line
when controller.id is set, empty otherwise. Used inside `labels:` /
`matchLabels:` blocks across templates in the controller's install set.
Callers handle indentation via `| nindent N`.
*/}}
{{- define "kargo.controller.idLabel" -}}
{{- with .Values.controller.id -}}
akuity.io/kargo-controller-id: {{ . | quote }}
{{- end -}}
{{- end -}}

{{/*
Create image reference as used by resources.
*/}}
{{- define "kargo.image" -}}
{{- $tag := default .Chart.AppVersion .Values.image.tag -}}
{{- printf "%s:%s" .Values.image.repository $tag -}}
{{- end -}}

{{/*
Create chart name and version as used by the chart label.
*/}}
{{- define "kargo.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/*
Resolve the namespace where many of Kargo's own resources (accessed at runtime)
reside. By default this is the chart's release namespace. In rare situations,
Kargo workloads may run in one namespace (the chart's release namespace) while
some resources accessed at runtime reside in another.
*/}}
{{- define "kargo.dataNamespace" -}}
{{- .Values.global.kargoNamespace | default .Release.Namespace -}}
{{- end -}}

{{/*
Check if TLS should be used for a service.
*/}}
{{- define "kargo.useTLS" -}}
{{- $service := . -}}
{{- or (and $service.ingress.enabled $service.ingress.tls.enabled)
       (and (not $service.ingress.enabled) $service.tls.enabled)
       $service.tls.terminatedUpstream -}}
{{- end -}}

{{/*
Generate base URL for a service.
*/}}
{{- define "kargo.baseURL" -}}
{{- $service := .service -}}
{{- $host := .host -}}
{{- $basePath := .basePath | default "" -}}
{{- if eq (include "kargo.useTLS" $service) "true" -}}
{{- printf "https://%s%s" $host $basePath -}}
{{- else -}}
{{- printf "http://%s%s" $host $basePath -}}
{{- end -}}
{{- end -}}

{{/*
Generate the base URL for the API service.
*/}}
{{- define "kargo.api.baseURL" -}}
{{- include "kargo.baseURL" (dict "service" .Values.api "host" .Values.api.host "basePath" .Values.api.basePath) -}}
{{- end -}}

{{/*
Generate the address at which the controller reaches the API server, from
which it reads Targets: the operator's, else the API server's internal Service
when the chart installs one. Empty when there is neither.
*/}}
{{- define "kargo.controller.apiServerAddress" -}}
{{- if .Values.controller.apiServer.address -}}
{{- .Values.controller.apiServer.address -}}
{{- else if .Values.api.enabled -}}
{{- if .Values.api.internal.tls.enabled -}}
{{- printf "https://kargo-api-internal.%s.svc" .Release.Namespace -}}
{{- else -}}
{{- printf "http://kargo-api-internal.%s.svc" .Release.Namespace -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Whether the controller must be given the chart's own CA to reach the API
server: it does when it uses the API server's internal Service and the chart's
own CA issued the internal port's certificate.
*/}}
{{- define "kargo.controller.mountsAPIServerCA" -}}
{{- if and (not .Values.controller.apiServer.address) .Values.api.enabled .Values.api.internal.tls.enabled (include "kargo.tls.usesChartCA" .Values.api.internal.tls) -}}
true
{{- end -}}
{{- end -}}

{{/*
Whether the API server must be given the chart's own CA to reach Dex: it does
when the chart installs Dex and the chart's own CA issued Dex's certificate.
*/}}
{{- define "kargo.api.trustsDexCA" -}}
{{- if and .Values.api.oidc.enabled .Values.api.oidc.dex.enabled (include "kargo.tls.usesChartCA" .Values.api.oidc.dex.tls) -}}
true
{{- end -}}
{{- end -}}

{{/*
kargo.tls.usesChartCA returns the string "true" when the passed TLS settings
leave both the cert and its issuer to the chart, so that the chart's own
self-signed CA issues the cert; empty string otherwise.

Usage:
  {{- if (include "kargo.tls.usesChartCA" .Values.api.tls) }}
*/}}
{{- define "kargo.tls.usesChartCA" -}}
{{- if and (not .existingSecret) (empty .certManager.issuerRef) -}}
true
{{- end -}}
{{- end -}}

{{/*
kargo.tls.issuerRef renders the issuerRef of a chart-generated Certificate: the
passed issuerRef when it is set, otherwise a reference to the chart's own CA
Issuer.

Usage:
  issuerRef:
    {{- include "kargo.tls.issuerRef" .Values.api.tls.certManager.issuerRef | nindent 4 }}
*/}}
{{- define "kargo.tls.issuerRef" -}}
{{- if . -}}
{{- toYaml . -}}
{{- else -}}
group: cert-manager.io
kind: Issuer
name: kargo-ca
{{- end -}}
{{- end -}}

{{/*
kargo.tls.validateNoLegacyValues fails the render if any server's TLS settings
still contain selfSignedCert or secretName. Both were part of Kargo 1.x's TLS
configuration, which changed in 2.0. This check is out of an abundance of
caution, so that anyone who upgrades without realizing their old configuration
is incompatible is not silently harmed. Without it, the chart would ignore those
settings, and its own Certificate could overwrite a cert Secret they provided.

Usage:
  {{- include "kargo.tls.validateNoLegacyValues" . }}
*/}}
{{- define "kargo.tls.validateNoLegacyValues" -}}
{{- $settings := dict
      "api.tls" .Values.api.tls
      "api.ingress.tls" .Values.api.ingress.tls
      "api.oidc.dex.tls" .Values.api.oidc.dex.tls
      "externalWebhooksServer.tls" .Values.externalWebhooksServer.tls
      "externalWebhooksServer.ingress.tls" .Values.externalWebhooksServer.ingress.tls
      "webhooksServer.tls" .Values.webhooksServer.tls
}}
{{- range $path, $tls := $settings }}
{{- if or (hasKey $tls "selfSignedCert") (hasKey $tls "secretName") }}
{{- fail (printf "%[1]s.selfSignedCert and %[1]s.secretName are no longer supported. Remove them from your values. To use a cert Secret you provide, set %[1]s.existingSecret to its name." $path) }}
{{- end }}
{{- end }}
{{- end -}}

{{/*
Generate the base URL for the external webhook server. When the external
webhooks server has its own Ingress, the URL is composed from its own host,
TLS configuration, and basePath. When it instead piggybacks on the API
server's Ingress, the URL is composed from the API server's host and TLS
configuration, plus either an explicitly-set externalWebhooksServer.basePath
or, by default, <api.basePath>/webhooks.
*/}}
{{- define "kargo.externalWebhooksServer.baseURL" -}}
{{- $apiService := .Values.api -}}
{{- $webhookService := .Values.externalWebhooksServer -}}
{{- if and (not $webhookService.ingress.enabled) $apiService.enabled $apiService.ingress.enabled -}}
{{- $basePath := $webhookService.basePath | default (printf "%s/webhooks" ($apiService.basePath | default "")) -}}
{{- include "kargo.baseURL" (dict "service" $apiService "host" $apiService.host "basePath" $basePath) -}}
{{- else -}}
{{- include "kargo.baseURL" (dict "service" $webhookService "host" $webhookService.host "basePath" $webhookService.basePath) -}}
{{- end -}}
{{- end -}}

{{/*
Create default controlplane user regular expression with well-known service accounts.
*/}}
{{- define "kargo.controlplane.defaultUserRegex" -}}
{{- $components := dict
    "api" .Values.api.enabled
    "controller" .Values.controller.enabled
    "garbage-collector" .Values.garbageCollector.enabled
    "management-controller" .Values.managementController.enabled -}}
{{- $serviceAccounts := list -}}
{{- range $name, $enabled := $components -}}
{{- if $enabled -}}
{{- if eq $name "controller" -}}
{{- $serviceAccounts = append $serviceAccounts (include "kargo.controller.fullname" $) -}}
{{- else -}}
{{- $serviceAccounts = append $serviceAccounts (printf "kargo-%s" $name) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if $serviceAccounts -}}
{{- printf "^system:serviceaccount:%s:(%s)$" (include "kargo.dataNamespace" .) (join "|" $serviceAccounts) -}}
{{- end -}}
{{- end -}}

{{/*
Determine the most appropriate CPU resource field for GOMAXPROCS.
*/}}
{{- define "kargo.selectCpuResourceField" -}}
{{- $resources := .resources -}}
{{- $cpu := dict -}}
{{- if $resources -}}
{{- if and $resources.limits $resources.limits.cpu -}}
{{- $cpu = set $cpu "field" "limits.cpu" -}}
{{- else if and $resources.requests $resources.requests.cpu -}}
{{- $cpu = set $cpu "field" "requests.cpu" -}}
{{- else -}}
{{- $cpu = set $cpu "field" "limits.cpu" -}}
{{- end -}}
{{- else -}}
{{- $cpu = set $cpu "field" "limits.cpu" -}}
{{- end -}}
{{- $cpu.field -}}
{{- end -}}

{{/*
kargo.annotations renders a complete metadata annotations block by merging
.Values.global.annotations with a per-component annotations map.

Call it by passing a dict with two keys:
  - "root": the top-level chart context (.)
  - "annotations": the component-specific annotations map (e.g. .Values.controller.annotations)

Example:
  {{- include "kargo.annotations" (dict "root" . "annotations" .Values.controller.annotations) | nindent 2 }}

When the merged result is empty the helper emits nothing, so it is always safe to
include unconditionally — no surrounding `with` is required.

Use this helper only when the annotations block consists solely of the merged
global + component values. When additional static annotations are required (e.g.
cert-manager CA injection, configmap checksums), write the annotations block
inline and call mergeOverwrite directly.

For resources that have no component-specific annotations, omit the "annotations"
key or pass an empty dict:
  {{- include "kargo.annotations" (dict "root" .) | nindent 2 }}
*/}}
{{- define "kargo.annotations" -}}
{{- with (mergeOverwrite (deepCopy .root.Values.global.annotations) (.annotations | default dict)) -}}
annotations:
  {{- range $key, $value := . }}
  {{ $key }}: {{ $value | quote }}
  {{- end }}
{{- end }}
{{- end -}}

{{/*
Environment variables that configure distributed tracing, for inclusion in
the ConfigMap of every Kargo component. OTEL_SDK_DISABLED is always set, as
components trace when it is unset; the rest only when tracing is enabled.
*/}}
{{- define "kargo.tracing.configMapData" -}}
{{- with .Values.global.tracing -}}
OTEL_SDK_DISABLED: {{ ternary "false" "true" .enabled | quote }}
{{- if .enabled }}
OTEL_EXPORTER_OTLP_PROTOCOL: {{ quote .otlp.protocol }}
{{- if .otlp.endpoint }}
OTEL_EXPORTER_OTLP_ENDPOINT: {{ quote .otlp.endpoint }}
{{- end }}
OTEL_TRACES_SAMPLER: {{ quote .sampler }}
{{- if .samplerArg }}
OTEL_TRACES_SAMPLER_ARG: {{ quote .samplerArg }}
{{- end }}
{{- with .categories }}
TRACING_CATEGORIES: {{ join "," . | quote }}
{{- end }}
{{- end }}
{{- end }}
{{- end -}}

{{/*
Common labels
*/}}
{{- define "kargo.labels" -}}
{{ include "kargo.standardLabels" . }}
{{- with .Values.global.labels }}
{{ toYaml . }}
{{- end }}
{{- end -}}

{{/*
Standard labels, without global.labels.
*/}}
{{- define "kargo.standardLabels" -}}
helm.sh/chart: {{ include "kargo.chart" . }}
{{ include "kargo.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/*
Standard labels plus global.labels merged with a component's own labels, the
component's winning. Use this in place of kargo.labels wherever a component
has a labels value: emitting global.labels through kargo.labels and again
through the merge would repeat any key set in both, which YAML forbids.
Takes a dict with "root" (the root context) and "labels" (the component's).
*/}}
{{- define "kargo.componentLabels" -}}
{{ include "kargo.standardLabels" .root }}
{{- with (mergeOverwrite (deepCopy .root.Values.global.labels) (.labels | default dict)) }}
{{- range $key, $value := . }}
{{ $key }}: {{ $value | quote }}
{{- end }}
{{- end }}
{{- end -}}

{{/*
Pod labels for bundled components whose images don't track Kargo's version:
kargo.labels without helm.sh/chart or app.kubernetes.io/version, so that a
Kargo upgrade doesn't restart these pods.
*/}}
{{- define "kargo.bundledPodLabels" -}}
{{ include "kargo.selectorLabels" . }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- with .Values.global.labels }}
{{ toYaml . }}
{{- end }}
{{- end -}}

{{/*
Selector labels
*/}}
{{- define "kargo.selectorLabels" -}}
app.kubernetes.io/name: {{ include "kargo.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "kargo.api.labels" -}}
app.kubernetes.io/component: api
{{- end -}}

{{- define "kargo.controller.labels" -}}
app.kubernetes.io/component: controller
{{- end -}}

{{- define "kargo.dexServer.labels" -}}
app.kubernetes.io/component: dex-server
{{- end -}}

{{- define "kargo.externalWebhooksServer.labels" -}}
app.kubernetes.io/component: external-webhooks-server
{{- end -}}

{{- define "kargo.garbageCollector.labels" -}}
app.kubernetes.io/component: garbage-collector
{{- end -}}

{{- define "kargo.kubernetesWebhooksServer.labels" -}}
app.kubernetes.io/component: kubernetes-webhooks-server
{{- end -}}

{{- define "kargo.managementController.labels" -}}
app.kubernetes.io/component: management-controller
{{- end -}}

{{- define "kargo.postgres.labels" -}}
app.kubernetes.io/component: postgres
{{- end -}}

{{- define "kargo.migrations.labels" -}}
app.kubernetes.io/component: migrations
{{- end -}}

{{/*
kargo.migrations.enabled returns "true" when the migration Job should be
rendered: migrations are enabled and there is a database to migrate.
*/}}
{{- define "kargo.migrations.enabled" -}}
{{- if and .Values.workloads.install .Values.database.migrations.enabled (or .Values.database.postgres.enabled .Values.database.external.secretName) -}}
true
{{- end -}}
{{- end -}}

{{/*
kargo.migrations.podTemplate renders the migration Job's pod template. It is
a named template so that kargo.migrations.jobName can hash exactly what
Kubernetes treats as immutable.
*/}}
{{- define "kargo.migrations.podTemplate" -}}
metadata:
  labels:
    {{- include "kargo.labels" . | nindent 4 }}
    {{- include "kargo.migrations.labels" . | nindent 4 }}
  {{- with (mergeOverwrite (deepCopy .Values.global.podLabels) .Values.database.migrations.podLabels) }}
    {{- range $key, $value := . }}
    {{ $key }}: {{ $value | quote }}
    {{- end }}
  {{- end }}
  annotations:
    configmap/checksum: {{ pick ( include (print $.Template.BasePath "/migrations/configmap.yaml") . | fromYaml ) "data" | toYaml | sha256sum }}
  {{- with (mergeOverwrite (deepCopy .Values.global.podAnnotations) .Values.database.migrations.podAnnotations) }}
    {{- range $key, $value := . }}
    {{ $key }}: {{ $value | quote }}
    {{- end }}
  {{- end }}
spec:
  # Each attempt gets a fresh Pod whose logs survive for inspection.
  restartPolicy: Never
  serviceAccountName: kargo-migrate
  automountServiceAccountToken: {{ .Values.database.migrations.automountServiceAccountToken | default false }}
  {{- with .Values.database.migrations.affinity | default .Values.global.affinity }}
  affinity:
    {{- toYaml . | nindent 4 }}
  {{- end }}
  {{- with .Values.database.migrations.priorityClassName | default .Values.global.priorityClassName }}
  priorityClassName: {{ . }}
  {{- end }}
  {{- with .Values.image.pullSecrets }}
  imagePullSecrets:
    {{- toYaml . | nindent 4 }}
  {{- end }}
  containers:
  - name: migrate
    image: {{ include "kargo.image" . }}
    imagePullPolicy: {{ .Values.image.pullPolicy }}
    command: ["/sbin/tini", "--", "/usr/local/bin/kargo"]
    args: ["migrate"]
    env:
    {{- include "kargo.database.env" . | nindent 4 }}
    {{- with (concat .Values.global.env .Values.database.migrations.env) }}
    {{- tpl (toYaml .) $ | nindent 4 }}
    {{- end }}
    envFrom:
    - configMapRef:
        name: kargo-migrate
    {{- with (concat .Values.global.envFrom .Values.database.migrations.envFrom) }}
    {{- tpl (toYaml .) $ | nindent 4 }}
    {{- end }}
    {{- with .Values.database.migrations.securityContext | default .Values.global.securityContext }}
    securityContext:
      {{- toYaml . | nindent 6 }}
    {{- end }}
    resources:
      {{- toYaml .Values.database.migrations.resources | nindent 6 }}
  {{- with .Values.database.migrations.nodeSelector | default .Values.global.nodeSelector }}
  nodeSelector:
    {{- toYaml . | nindent 4 }}
  {{- end }}
  {{- with .Values.database.migrations.tolerations | default .Values.global.tolerations }}
  tolerations:
    {{- toYaml . | nindent 4 }}
  {{- end }}
{{- end -}}

{{/*
kargo.migrations.jobName returns a name for the migration Job that changes
whenever its pod template does. A Job's pod template is immutable, so an
upgrade that would change it must create a new Job rather than patch the old
one, and an upgrade that leaves it alone must not. Hashing the rendered
template rather than selected values keeps the two in step and keeps the
database password, which some values carry, out of a resource name.
Re-running against an already-migrated database is a no-op.
*/}}
{{- define "kargo.migrations.jobName" -}}
kargo-migrate-{{ include "kargo.migrations.podTemplate" . | sha256sum | trunc 10 }}
{{- end -}}

{{/*
kargo.database.validate fails the render if both the bundled PostgreSQL and an
external database are configured, since only one can be the database.
*/}}
{{- define "kargo.database.validate" -}}
{{- if and .Values.database.postgres.enabled .Values.database.external.secretName }}
{{- fail "database.postgres.enabled and database.external.secretName cannot both be set. Disable the bundled PostgreSQL to use an external database." }}
{{- end }}
{{- if and .Values.database.postgres.password .Values.database.postgres.existingSecret }}
{{- fail "database.postgres.password and database.postgres.existingSecret cannot both be set." }}
{{- end }}
{{- end -}}

{{/*
kargo.database.env renders the environment variables that point a component
at the database, for every component that uses one: the bundled PostgreSQL
when it is enabled, otherwise the external database's connection string.
For the bundled database the binary composes the connection string from
these parts, escaping the password, which a $(VAR) reference could not.
Renders nothing when no database is configured, which leaves database
features disabled.
*/}}
{{- define "kargo.database.env" -}}
{{- if .Values.database.postgres.enabled }}
- name: DATABASE_HOST
  value: kargo-postgres.{{ .Release.Namespace }}.svc
- name: DATABASE_PORT
  value: "5432"
- name: DATABASE_NAME
  value: kargo
- name: DATABASE_USER
  value: kargo
- name: DATABASE_PASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ include "kargo.postgres.secretName" . }}
      key: password
- name: DATABASE_SSL_MODE
  value: disable
{{- else if .Values.database.external.secretName }}
- name: DATABASE_URL
  valueFrom:
    secretKeyRef:
      name: {{ .Values.database.external.secretName }}
      key: {{ .Values.database.external.secretKey }}
{{- end }}
{{- end -}}

{{/*
kargo.postgres.secretName returns the name of the Secret holding the bundled
PostgreSQL's password: the operator's, when database.postgres.existingSecret
is set, otherwise the chart's own.
*/}}
{{- define "kargo.postgres.secretName" -}}
{{- .Values.database.postgres.existingSecret | default "kargo-postgres" -}}
{{- end -}}

{{/*
kargo.cabundle.sources returns, as a YAML list of projected volume sources,
the CA certs that the named component trusts beyond its image's own:

  controller           — controller.cabundle; the chart's CA, when the
                         controller reaches the API server's internal port and
                         the chart's CA issued that port's certificate; and
                         the NATS CA
  api                  — api.cabundle; the chart's CA, when the chart installs
                         Dex and the chart's CA issued Dex's certificate; and
                         the NATS CA
  managementController — the NATS CA
  webhooksServer       — the NATS CA

The NATS CA is nats.external.tls.caSecret, when NATS is external. The chart's
CA is read from the `ca.crt` of the certificate Secret it issued.

Args (dict):
  component — one of the names above
  context   — the chart context. Templates inside this chart pass `.` (their
              chart root). Templates in a parent chart that depends on this
              one as a subchart pass `.Subcharts.kargo` to point at this
              chart's context.
*/}}
{{- define "kargo.cabundle.sources" -}}
{{- if not (has .component (list "controller" "api" "managementController" "webhooksServer")) -}}
{{- fail (printf "kargo.cabundle.sources: unknown component %q" .component) -}}
{{- end -}}
{{- $values := .context.Values -}}
{{- $sources := list -}}
{{- if eq .component "controller" -}}
{{- with $values.controller.cabundle -}}
{{- if .secretName -}}
{{- $sources = append $sources (dict "secret" (dict "name" .secretName)) -}}
{{- else if .configMapName -}}
{{- $sources = append $sources (dict "configMap" (dict "name" .configMapName)) -}}
{{- end -}}
{{- end -}}
{{- if include "kargo.controller.mountsAPIServerCA" .context -}}
{{- $sources = append $sources (dict "secret" (dict "name" "kargo-api-internal-cert" "items" (list (dict "key" "ca.crt" "path" "kargo-api-server-ca.crt")))) -}}
{{- end -}}
{{- else if eq .component "api" -}}
{{- with $values.api.cabundle -}}
{{- if .secretName -}}
{{- $sources = append $sources (dict "secret" (dict "name" .secretName)) -}}
{{- else if .configMapName -}}
{{- $sources = append $sources (dict "configMap" (dict "name" .configMapName)) -}}
{{- end -}}
{{- end -}}
{{- if include "kargo.api.trustsDexCA" .context -}}
{{- $sources = append $sources (dict "secret" (dict "name" "kargo-dex-server-cert" "items" (list (dict "key" "ca.crt" "path" "kargo-dex-ca.crt")))) -}}
{{- end -}}
{{- end -}}
{{- /* Every component connects to NATS. */ -}}
{{- $natsCA := dig "tls" "caSecret" dict $values.nats.external -}}
{{- if and (not $values.nats.enabled) $natsCA.name -}}
{{- $sources = append $sources (dict "secret" (dict "name" $natsCA.name "items" (list (dict "key" $natsCA.key "path" "kargo-nats-ca.crt")))) -}}
{{- end -}}
{{- toYaml $sources -}}
{{- end -}}

{{/*
kargo.cabundle.enabled returns the string "true" when the named component
trusts any CA certs beyond its image's own (see kargo.cabundle.sources); empty
string otherwise. Useful inside `or` expressions in callers' outer guards.

Args (dict): component, context — as for kargo.cabundle.sources.

Usage:
  {{- $trustStore := dict "component" "api" "context" . }}
  {{- if or $kc (include "kargo.cabundle.enabled" $trustStore) }}
  volumeMounts:
  ...
*/}}
{{- define "kargo.cabundle.enabled" -}}
{{- if fromYamlArray (include "kargo.cabundle.sources" .) -}}
true
{{- end -}}
{{- end -}}

{{/*
kargo.cabundle.volumeMount renders the volumeMount entry for the trust store
at /etc/ssl/certs, if the named component trusts any CA certs beyond its
image's own. Empty otherwise.

Pair with kargo.cabundle.initContainer and kargo.cabundle.volumes.

Args (dict): component, context — as for kargo.cabundle.sources.

Usage:
  volumeMounts:
  ...
  {{- include "kargo.cabundle.volumeMount" $trustStore | nindent 8 }}
*/}}
{{- define "kargo.cabundle.volumeMount" -}}
{{- if (include "kargo.cabundle.enabled" .) -}}
- mountPath: /etc/ssl/certs
  name: certs
{{- end -}}
{{- end -}}

{{/*
kargo.cabundle.initContainer renders the `parse-cabundle` init container that
builds a trust store at /tmp/target from the kargo image's own CA certs and
those the named component trusts beyond them, mounted at /tmp/source. It
copies the image's /etc/ssl/certs and appends the whole PEM-encoded certs from
every source file to its ca-certificates.crt, so it needs no root. Anything
else a source file holds, such as a private key in a user-supplied Secret, is
left out. Pair with kargo.cabundle.volumes which exposes the `cabundle` and `certs`
volumes the init container expects.

Args (dict):
  component       — as for kargo.cabundle.sources
  securityContext — the security context of the component's own container,
                    which the init container runs with too
  context         — as for kargo.cabundle.sources. Its .Values.image and
                    .Chart also back the kargo image lookup.

Empty when the named component trusts no CA certs beyond its image's own.

Usage:
  initContainers:
  ...
  {{- include "kargo.cabundle.initContainer" (dict "component" "api" "securityContext" (.Values.api.securityContext | default .Values.global.securityContext) "context" .) | nindent 6 }}
*/}}
{{- define "kargo.cabundle.initContainer" -}}
{{- if (include "kargo.cabundle.enabled" .) -}}
- name: parse-cabundle
  image: {{ include "kargo.image" .context }}
  imagePullPolicy: {{ .context.Values.image.pullPolicy }}
  {{- with .securityContext }}
  securityContext:
    {{- toYaml . | nindent 4 }}
  {{- end }}
  command:
  - "/bin/sh"
  - "-c"
  args:
  - |
    set -e
    cp -P /etc/ssl/certs/* /tmp/target/
    rm -f /tmp/target/ca-certificates.crt
    awk 1 /etc/ssl/certs/ca-certificates.crt > /tmp/target/ca-certificates.crt
    for f in /tmp/source/*; do
      if [ -e "$f" ]; then
        # Copy only whole certs. Each BEGIN line starts a new block, which is
        # collected only if it is a cert. A collected block is written out
        # when its END line arrives. Anything else, such as a key, other text,
        # or a cert cut off before its END line, is never written.
        awk '
          /^-----BEGIN / { cert = ""; keep = ($0 ~ /^-----BEGIN CERTIFICATE-----/) }
          keep { cert = cert $0 "\n" }
          keep && /^-----END CERTIFICATE-----/ { printf "%s", cert; keep = 0 }
        ' "$f" >> /tmp/target/ca-certificates.crt
      fi
    done
  volumeMounts:
  - name: cabundle
    mountPath: /tmp/source
  - name: certs
    mountPath: /tmp/target
{{- end -}}
{{- end -}}

{{/*
kargo.cabundle.volumes renders the `cabundle` volume, which projects every
source the named component trusts (see kargo.cabundle.sources), and the
writable `certs` emptyDir volume that the init container populates.

Empty when the named component trusts no CA certs beyond its image's own.

Args (dict): component, context — as for kargo.cabundle.sources.

Usage:
  volumes:
  ...
  {{- include "kargo.cabundle.volumes" $trustStore | nindent 6 }}
*/}}
{{- define "kargo.cabundle.volumes" -}}
{{- with fromYamlArray (include "kargo.cabundle.sources" .) -}}
- name: cabundle
  projected:
    sources:
    {{- toYaml . | nindent 4 }}
- name: certs
  emptyDir: {}
{{- end -}}
{{- end -}}

{{/*
kargo.nats.url returns the URL Kargo components use to connect to NATS. When
the NATS subchart is enabled, the URL of its client Service is derived from the
subchart's values. Otherwise, nats.external.url is used, and rendering fails
if it has not been set, since the components that use NATS require it.
*/}}
{{- define "kargo.nats.url" -}}
{{- if .Values.nats.enabled -}}
{{- $namespace := .Values.nats.namespaceOverride | default .Release.Namespace -}}
{{- $port := dig "config" "nats" "port" 4222 .Values.nats -}}
{{- printf "nats://%s.%s.svc.cluster.local:%v" .Values.nats.fullnameOverride $namespace $port -}}
{{- else if .Values.nats.external.url -}}
{{- .Values.nats.external.url -}}
{{- else -}}
{{- fail "nats.external.url must be set when nats.enabled is false: the API server, controller, management controller, and Kubernetes webhooks server require a NATS server to connect to" -}}
{{- end -}}
{{- end -}}

{{/*
kargo.nats.validateAuth fails rendering if the settings for authenticating
with an external NATS server conflict. Renders nothing otherwise.
Authentication is only supported with an external NATS server; the NATS
installed by this chart does not require it, so these settings are ignored
when nats.enabled is true.
*/}}
{{- define "kargo.nats.validateAuth" -}}
{{- if not .Values.nats.enabled -}}
{{- $set := list -}}
{{- range list "nkeySeedSecret" "credsSecret" "tokenSecret" "userPasswordSecret" -}}
{{- if dig . "name" "" $.Values.nats.external -}}
{{- $set = append $set (printf "nats.external.%s.name" .) -}}
{{- end -}}
{{- end -}}
{{- if gt (len $set) 1 -}}
{{- fail (printf "only one of nats.external.nkeySeedSecret.name, nats.external.credsSecret.name, nats.external.tokenSecret.name, or nats.external.userPasswordSecret.name may be set, but %s are all set" (join ", " $set)) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
kargo.nats.secretFiles returns, as a YAML list, the Secret keys that Kargo
components read from files to authenticate with, and secure their connection
to, an external NATS server. Each entry names the Secret and key, the filename
it is projected to under /etc/kargo/nats, and the environment variable that
points pkg/nats.ConfigFromEnv at that file. The list is empty when nats.enabled
is true.

Credentials that can be rotated belong here rather than in kargo.nats.env.
Kargo re-reads these files on every reconnect, and the kubelet updates them
when the Secret changes, so a rotation reaches running Pods without a restart.
An environment variable is fixed for the life of the container.
*/}}
{{- define "kargo.nats.secretFiles" -}}
{{- include "kargo.nats.validateAuth" . -}}
{{- $files := list -}}
{{- if not .Values.nats.enabled -}}
{{- $ext := .Values.nats.external -}}
{{- with dig "nkeySeedSecret" "name" "" $ext -}}
{{- $files = append $files (dict "env" "NATS_SEED_KEY_FILE" "path" "seed.nk" "secretName" . "key" $ext.nkeySeedSecret.key) -}}
{{- end -}}
{{- with dig "credsSecret" "name" "" $ext -}}
{{- $files = append $files (dict "env" "NATS_CREDS_FILE" "path" "user.creds" "secretName" . "key" $ext.credsSecret.key) -}}
{{- end -}}
{{- with dig "userPasswordSecret" "name" "" $ext -}}
{{- $files = append $files (dict "env" "NATS_USERNAME_FILE" "path" "username" "secretName" . "key" $ext.userPasswordSecret.usernameKey) -}}
{{- $files = append $files (dict "env" "NATS_PASSWORD_FILE" "path" "password" "secretName" . "key" $ext.userPasswordSecret.passwordKey) -}}
{{- end -}}
{{- with dig "tls" "clientCertSecret" "name" "" $ext -}}
{{- $files = append $files (dict "env" "NATS_TLS_CERT_FILE" "path" "tls.crt" "secretName" . "key" "tls.crt") -}}
{{- $files = append $files (dict "env" "NATS_TLS_KEY_FILE" "path" "tls.key" "secretName" . "key" "tls.key") -}}
{{- end -}}
{{- end -}}
{{- toYaml $files -}}
{{- end -}}

{{/*
kargo.nats.configMapData renders the ConfigMap entries consumed by
pkg/nats.ConfigFromEnv. File paths must agree with the mount path used by
kargo.nats.volumeMount.

Usage:
  data:
  {{- include "kargo.nats.configMapData" . | nindent 2 }}
*/}}
{{- define "kargo.nats.configMapData" -}}
NATS_SERVER_URL: {{ include "kargo.nats.url" . | quote }}
{{- range fromYamlArray (include "kargo.nats.secretFiles" .) }}
{{ .env }}: /etc/kargo/nats/{{ .path }}
{{- end }}
{{- end -}}

{{/*
kargo.nats.env renders the NATS environment variables that cannot come from a
ConfigMap, either because they differ per pod or because they are secret.
NATS_CLIENT_NAME is the pod name so that connections reported by the NATS
server identify an exact replica.

Usage:
  env:
  {{- include "kargo.nats.env" . | nindent 8 }}
*/}}
{{- define "kargo.nats.env" -}}
{{- include "kargo.nats.validateAuth" . -}}
- name: NATS_CLIENT_NAME
  valueFrom:
    fieldRef:
      fieldPath: metadata.name
{{- if not .Values.nats.enabled }}
{{- with .Values.nats.external.tokenSecret }}
{{- if .name }}
- name: NATS_TOKEN
  valueFrom:
    secretKeyRef:
      name: {{ .name }}
      key: {{ .key }}
{{- end }}
{{- end }}
{{- end }}
{{- end -}}

{{/*
kargo.nats.volumeMount renders the volumeMount for files used to connect to
NATS, if applicable. Empty otherwise. Pair with kargo.nats.volume.

The volume is mounted as a directory. Do not mount its files individually with
subPath: the kubelet never updates a subPath mount, so rotated credentials
would not reach the Pod.

Usage:
  volumeMounts:
  ...
  {{- include "kargo.nats.volumeMount" . | nindent 8 }}
*/}}
{{- define "kargo.nats.volumeMount" -}}
{{- if fromYamlArray (include "kargo.nats.secretFiles" .) -}}
- mountPath: /etc/kargo/nats
  name: nats
  readOnly: true
{{- end -}}
{{- end -}}

{{/*
kargo.nats.volume renders the volume containing files used to connect to NATS,
if applicable. Empty otherwise. Each Secret key is projected to the fixed
filename that kargo.nats.configMapData points the corresponding environment
variable at.

Usage:
  volumes:
  ...
  {{- include "kargo.nats.volume" . | nindent 6 }}
*/}}
{{- define "kargo.nats.volume" -}}
{{- with fromYamlArray (include "kargo.nats.secretFiles" .) -}}
- name: nats
  projected:
    sources:
    {{- range . }}
    - secret:
        name: {{ .secretName }}
        items:
        - key: {{ .key }}
          path: {{ .path }}
    {{- end }}
{{- end -}}
{{- end -}}
