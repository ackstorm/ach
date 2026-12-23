{{/*
The install-wide spend ceiling: the operator writes it, the forwarder stamps
its tag when it is set.
*/}}
{{- define "ach.organizationBudgetEnv" -}}
{{- with .Values.organizationBudget }}
{{- if ne (toString .maxBudget) "" }}
- name: ACH_ORGANIZATION_MAX_BUDGET
  value: {{ .maxBudget | quote }}
- name: ACH_ORGANIZATION_BUDGET_DURATION
  value: {{ .budgetDuration | quote }}
{{- end }}
{{- end }}
{{- end -}}

{{/*
The forwarder's trusted issuer; platform-api verifies the same tokens when it
sets their users up.
*/}}
{{- define "ach.trustedIdPEnv" -}}
{{- with .Values.forwarder.trustedIdP }}
{{- if .issuer }}
- name: ACH_TRUSTED_IDP_ISSUER
  value: {{ .issuer | quote }}
- name: ACH_TRUSTED_IDP_AUDIENCES
  value: {{ .audiences | default list | toJson | quote }}
- name: ACH_TRUSTED_IDP_CLAIM
  value: {{ .claim | default "email" | quote }}
{{- if .provision }}
- name: ACH_TRUSTED_IDP_PROVISION_URL
  value: http://ach-platform-api
{{- end }}
{{- end }}
{{- end }}
{{- end -}}

{{/*
Shared label helpers for the ACH single-binary chart. Each per-mode
Deployment composes the common labels with its own
app.kubernetes.io/component value.
*/}}

{{- define "ach.commonLabels" -}}
app.kubernetes.io/name: ach
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/instance: {{ .Release.Name }}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version | replace "+" "_" }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
{{- end }}

{{- define "ach.image" -}}
{{ .Values.image.repo }}:{{ .Values.image.tag }}
{{- end }}

{{- define "ach.imagePullPolicy" -}}
{{ default "IfNotPresent" .Values.image.pullPolicy }}
{{- end }}

{{/*
ach.podAntiAffinity — the scheduler prefers not to put two pods of one
component on the same node. Preferred, never required: a cluster with fewer
nodes than replicas still schedules them all. Call with the component name,
the value of the Deployment's app.kubernetes.io/component selector:

    {{- include "ach.podAntiAffinity" "forwarder" | nindent 6 }}
*/}}
{{- define "ach.podAntiAffinity" -}}
affinity:
  podAntiAffinity:
    preferredDuringSchedulingIgnoredDuringExecution:
      - weight: 100
        podAffinityTerm:
          topologyKey: kubernetes.io/hostname
          labelSelector:
            matchLabels:
              app.kubernetes.io/name: ach
              app.kubernetes.io/component: {{ . }}
{{- end -}}

{{/*
ach.initContainers renders the pod's `initContainers:` block from the global
`.Values.initContainers` plus the component's own list, mirroring how extraEnv
composes global + per-component. Global entries run FIRST, then the
component's — initContainers execute in list order, so the global ones are the
shared preconditions every component waits on.

Emits nothing at all when both lists are empty, so a pod spec never carries a
stray `initContainers: []`.

Usage (the caller owns the indentation, as with extraEnv):

    {{- include "ach.initContainers" (dict "global" .Values.initContainers "component" .Values.forwarder.initContainers) | nindent 6 }}

Entries are passed through verbatim — a raw container spec, NOT templated.
Reference values from your own values file rather than expecting `{{ ... }}`
inside an entry to be evaluated.
*/}}
{{- define "ach.initContainers" -}}
{{- $all := concat (.global | default list) (.component | default list) -}}
{{- with $all }}
initContainers:
{{ toYaml . }}
{{- end }}
{{- end -}}

{{/*
ach.litellmConnectionEnv — derives the LiteLLM coordinates that
platform-api, the forwarder and content-service read from env
(ACH_LITELLM_BASE_URL + ACH_LITELLM_MASTER_KEY) from the single
litellmConnection values block, so LiteLLM is configured ONCE. The operator
gets the same block as flags and creates LiteLLMConnection/default from it.
Emitted only when litellmConnection.enabled.
*/}}
{{/*
ach.serviceMonitorEndpointTuning — shared interval/scrapeTimeout block for
every ServiceMonitor endpoint, so the three endpoints stay in lock-step.
Both fields render only when set (empty → Prometheus default). Call with the
root context: include "ach.serviceMonitorEndpointTuning" .
*/}}
{{- define "ach.serviceMonitorEndpointTuning" -}}
{{- with .Values.metrics.serviceMonitor.interval }}
interval: {{ . | quote }}
{{- end }}
{{- with .Values.metrics.serviceMonitor.scrapeTimeout }}
scrapeTimeout: {{ . | quote }}
{{- end }}
{{- end -}}

{{- define "ach.litellmConnectionEnv" -}}
{{- if .Values.litellmConnection.enabled -}}
- name: ACH_LITELLM_BASE_URL
  value: {{ required "litellmConnection.endpoint is required when litellmConnection.enabled" .Values.litellmConnection.endpoint | quote }}
- name: ACH_LITELLM_MASTER_KEY
  valueFrom:
    secretKeyRef:
      name: {{ required "litellmConnection.masterKeySecretRef.name is required" .Values.litellmConnection.masterKeySecretRef.name | quote }}
      key: {{ required "litellmConnection.masterKeySecretRef.key is required" .Values.litellmConnection.masterKeySecretRef.key | quote }}
{{- end -}}
{{- end -}}

{{/*
ach.contentServiceContainer — the content-service container spec, shared by
the sidecar in the operator Pod (default) and the standalone Deployment
(contentService.standalone=true, G16 RWX split). Defined ONCE so the two
render paths cannot drift. The container is a READER of the artifact cache
(mounts `cache` readOnly at /var/cache/ach via sendfile(2)); the operator
container is the sole writer. Call with the root context and nindent 8:
  {{- include "ach.contentServiceContainer" . | nindent 8 }}
*/}}
{{/*
ach.contentServiceJWTVolume — the ach-jwt-signing-keys Secret volume the
content-service container mounts (it verifies the OAuth access tokens
hydrate sends). Included by BOTH Pods that can host the container (operator
sidecar, standalone).
*/}}
{{/*
ach.rejectIdentityProfile — the `identity` deployment profile was removed
(one supported topology). A leftover `profile: identity` in a values file
must not silently render the full topology; `profile: full` is tolerated
for upgrades.
*/}}
{{- define "ach.rejectIdentityProfile" -}}
{{- if hasKey .Values "profile" }}
{{- if ne .Values.profile "full" }}
{{- fail (printf "profile=%q is no longer supported: the identity profile was removed. Delete `profile` from your values and install the complete chart (operator + CRDs); publish LiteLLM's own UI/API on its own host." .Values.profile) }}
{{- end }}
{{- end }}
{{- end }}

{{- define "ach.contentServiceJWTVolume" -}}
{{- if .Values.contentService.enabled }}
- name: jwt-signing-keys
  secret:
    secretName: {{ .Values.forwarder.jwtSecretName | default "ach-jwt-signing-keys" }}
    # optional: the operator MINTS this Secret on boot, and as a sidecar the
    # content-service shares the operator's Pod — a required volume would
    # keep that Pod in ContainerCreating forever on a fresh install (nothing
    # can mint what the Pod waits for). The container still refuses to start
    # without the files (jwt.LoadFromDir fails closed) and restarts until
    # kubelet fills the volume once the Secret exists.
    optional: true
{{- end }}
{{- end }}

{{- define "ach.contentServiceContainer" -}}
- name: content-service
  image: {{ include "ach.image" . }}
  imagePullPolicy: {{ include "ach.imagePullPolicy" . }}
  args: {{ toYaml .Values.contentService.args | nindent 4 }}
  ports:
    - name: cs-http
      containerPort: 8082
  env:
    - name: ACH_NAMESPACE
      valueFrom:
        fieldRef:
          fieldPath: metadata.namespace
    - name: ACH_CACHE_ROOT
      value: /var/cache/ach
    - name: CONTENT_SERVICE_HEALTH_BIND_ADDRESS
      value: ":8082"
    # ACH_CREDENTIAL_HASH_PEPPER — required by content-service
    # (pepperenv.Load); sourced from the security block, do NOT also
    # set it in extraEnv (duplicate env entry).
    {{- include "ach.pepperEnv" . | nindent 4 }}
    {{- with .Values.extraEnv }}
    {{- toYaml . | nindent 4 }}
    {{- end }}
    # ACH_LITELLM_BASE_URL + ACH_LITELLM_MASTER_KEY derived from the
    # single litellmConnection block — do NOT also set them in extraEnv.
    {{- include "ach.litellmConnectionEnv" . | nindent 4 }}
    # OAuth access tokens reach /content in x-ach-key (hydrate from an
    # OAuth profile); content-service verifies them against the same
    # Ed25519 seed platform-api signs with, read as files like platform-api.
    - name: ACH_JWT_SECRET_DIR
      value: /etc/ach/jwt
  volumeMounts:
    - name: cache
      mountPath: /var/cache/ach
      readOnly: true
    - name: jwt-signing-keys
      mountPath: /etc/ach/jwt
      readOnly: true
  livenessProbe:
    httpGet:
      path: /healthz
      port: 8082
    initialDelaySeconds: 15
    periodSeconds: 20
  readinessProbe:
    httpGet:
      path: /healthz
      port: 8082
    initialDelaySeconds: 5
    periodSeconds: 10
  resources: {{ toYaml .Values.contentService.resources | nindent 4 }}
  securityContext:
    allowPrivilegeEscalation: false
    runAsNonRoot: true
    readOnlyRootFilesystem: true
    capabilities:
      drop:
        - ALL
{{- end -}}

{{/*
At-rest crypto material sourced by REFERENCE from operator-supplied Secrets
(never inline, never chart-generated — rotating the DEK orphans sealed key
material and rotating the pepper invalidates every stored credential hash, so
both MUST stay stable across upgrades). `required` makes a blanked name fail
render loudly rather than crashloop the pod. Who consumes what (the Go modes
abort startup via dekenv.Load / pepperenv.Load otherwise):
  - ACH_CREDENTIAL_HASH_PEPPER (HMAC-SHA256 pepper for pk_/ek_ hashing) —
    operator, content-service, platform-api AND forwarder.
  - ACH_KEY_ENCRYPTION_KEY (AES-256 DEK, base64 of 32 bytes; seals/opens
    LiteLLM key material at rest) — platform-api + forwarder only.
So pepper-only modes include "ach.pepperEnv"; the two seal/open modes include
"ach.securityEnv" (DEK + pepper). Call with the root context.
*/}}
{{- define "ach.dekEnv" -}}
- name: ACH_KEY_ENCRYPTION_KEY
  valueFrom:
    secretKeyRef:
      name: {{ required "security.keyEncryptionKey.secretRef.name is required" .Values.security.keyEncryptionKey.secretRef.name | quote }}
      key: {{ required "security.keyEncryptionKey.secretRef.key is required" .Values.security.keyEncryptionKey.secretRef.key | quote }}
{{- end -}}
{{- define "ach.pepperEnv" -}}
- name: ACH_CREDENTIAL_HASH_PEPPER
  valueFrom:
    secretKeyRef:
      name: {{ required "security.credentialHashPepper.secretRef.name is required" .Values.security.credentialHashPepper.secretRef.name | quote }}
      key: {{ required "security.credentialHashPepper.secretRef.key is required" .Values.security.credentialHashPepper.secretRef.key | quote }}
{{- end -}}
{{- define "ach.securityEnv" -}}
{{ include "ach.dekEnv" . }}
{{ include "ach.pepperEnv" . }}
{{- end -}}
