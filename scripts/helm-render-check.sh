#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Render-smoke the documented non-default Helm topologies. Catches
# template regressions in paths no e2e cluster exercises (G16 standalone
# content-service, gateway disabled, ingress enabled). Render-only — no
# cluster, no kubectl.
set -euo pipefail

CHART="deploy/helm/ach"
fail() { echo "helm-render-check FAIL: $1" >&2; exit 1; }
render() { helm template ach "$CHART" "$@" 2>&1 || fail "helm template $* exited non-zero"; }

# 1. Default topology: gateway present, no standalone CS Deployment, no Ingress.
out="$(render)"
grep -q "name: ach-gateway" <<<"$out" || fail "default: ach-gateway missing"
grep -q "kind: Ingress" <<<"$out" && fail "default: unexpected Ingress"

# 2. Gateway disabled.
out="$(render --set gateway.enabled=false)"
grep -q "name: ach-gateway" <<<"$out" && fail "gateway.enabled=false: ach-gateway still rendered"

# 3. Ingress enabled.
out="$(render --set ingress.enabled=true)"
grep -q "kind: Ingress" <<<"$out" || fail "ingress.enabled=true: no Ingress rendered"

# 4. G16 standalone content-service (requires RWX cache).
out="$(render --set contentService.standalone=true \
              --set operator.cache.accessMode=ReadWriteMany \
              --set operator.cache.storageClassName=rwx-test)"
grep -q "name: ach-content-service" <<<"$out" || fail "standalone: ach-content-service Deployment missing"

# 4b. Classifier: off by default; on, its secrets come only from its own Secret.
grep -q "name: ach-classifier" <<<"$(render)" && fail "default: unexpected ach-classifier"
out="$(render --set enterprise.enabled=true --set classifier.enabled=true --set classifier.secretName=cls \
              --set classifier.clickhouseUrl=http://ch:8123 --set classifier.modelUrl=http://gw/v1)"
grep -q "name: ach-classifier" <<<"$out" || fail "classifier.enabled=true: ach-classifier Deployment missing"
grep -q "ACH_CLASSIFIER_LANGFUSE_URL" <<<"$out" && fail "classifier: Langfuse URL rendered without langfuseUrl (must be a dry run)"
# 4c. Classifier taxonomy: built-in unless set; set, a ConfigMap, its env and a restart checksum.
grep -q "ach-classifier-taxonomy" <<<"$out" && fail "classifier: taxonomy ConfigMap without classifier.taxonomy"
out="$(render --set enterprise.enabled=true --set classifier.enabled=true --set classifier.secretName=cls \
              --set classifier.clickhouseUrl=http://ch:8123 --set classifier.modelUrl=http://gw/v1 \
              --set 'classifier.taxonomy.categories[0].id=ops.fleet' \
              --set 'classifier.taxonomy.categories[0].fits=Routes')"
grep -q "name: ach-classifier-taxonomy" <<<"$out" || fail "classifier.taxonomy: ConfigMap missing"
grep -q "ACH_CLASSIFIER_TAXONOMY_FILE" <<<"$out" || fail "classifier.taxonomy: env missing"
grep -q "ach.ackstorm.ai/taxonomy-checksum" <<<"$out" || fail "classifier.taxonomy: restart checksum missing"

# 5. Grafana dashboards enabled. Off by default, so topologies 1-4 never parse
# past the `if` guard — a break in the template body would reach users untested.
out="$(render --set metrics.dashboards.enabled=true)"
grep -q "name: ach-dashboard-" <<<"$out" || fail "dashboards.enabled=true: no dashboard ConfigMap rendered"
# A label key repeated in metrics.dashboards.labels must merge, not emit a
# duplicate mapping key (which aborts the whole release, not just this object).
render --set metrics.dashboards.enabled=true \
       --set metrics.dashboards.labels.grafana_dashboard=1 >/dev/null

# 6. Enterprise: off by default, the flag reaches platform-api, and Enterprise
# values render nothing while it is off.
grep -A1 "name: ACH_ENTERPRISE" <<<"$(render)" | grep -q 'value: "false"' || fail "default: ACH_ENTERPRISE must be \"false\""
grep -A1 "name: ACH_ENTERPRISE" <<<"$(render --set enterprise.enabled=true)" | grep -q 'value: "true"' || fail "enterprise.enabled=true: ACH_ENTERPRISE not \"true\""
out="$(render --set enterprise.enabled=true --set classifier.enabled=true --set classifier.secretName=cls \
              --set classifier.clickhouseUrl=http://ch:8123 --set classifier.modelUrl=http://gw/v1)"
awk -v RS='\n---\n' '/kind: Deployment/ && /name: ach-classifier/' <<<"$out" \
  | grep -A1 "name: ACH_ENTERPRISE" | grep -q 'value: "true"' || fail "enterprise.enabled=true: classifier Deployment lacks ACH_ENTERPRISE \"true\""
out="$(render --set classifier.enabled=true --set classifier.secretName=cls \
              --set classifier.clickhouseUrl=http://ch:8123 --set classifier.modelUrl=http://gw/v1 \
              --set 'classifier.taxonomy.categories[0].id=ops.fleet' --set 'classifier.taxonomy.categories[0].fits=Routes' \
              --set platformApi.observability.clickhouseUrl=http://ch:8123 --set platformApi.observability.secretName=obs \
              --set 'platformApi.observability.projectIds[0]=p1' \
              --set platformApi.observability.thanosUrl=http://thanos)"
grep -qE "name: ach-classifier|ACH_CLASSIFIER_TAXONOMY_FILE|ACH_OBSERVABILITY_(THANOS|CLICKHOUSE)_URL" <<<"$out" \
  && fail "enterprise.enabled=false: Enterprise values rendered"
out="$(render --set enterprise.enabled=true \
              --set platformApi.observability.clickhouseUrl=http://ch:8123 --set platformApi.observability.secretName=obs \
              --set 'platformApi.observability.projectIds[0]=p1')"
grep -q "name: ACH_OBSERVABILITY_CLICKHOUSE_URL" <<<"$out" \
  || fail "enterprise.enabled=true: ACH_OBSERVABILITY_CLICKHOUSE_URL not rendered"

# 7. Key exchange: platform-api may call TokenReview and nothing else.
grep -q "name: system:auth-delegator" <<<"$(render --show-only templates/platform-api-rbac.yaml)" \
  || fail "default: platform-api lacks the system:auth-delegator binding (TokenReview)"
grep -A1 "name: ACH_KEY_EXCHANGE_TOKEN_TTL" <<<"$(render)" | grep -q 'value: "15m"' \
  || fail "default: ACH_KEY_EXCHANGE_TOKEN_TTL must be \"15m\""

# 8. KeyGrant authoring: writing one is acting as its identity. The editor
# role ships bound to nobody and never aggregates into admin/edit; nothing the
# chart renders aggregates keygrants into those roles; the operator can read
# grants and manage their finalizer and status.
editor="$(render --show-only templates/keygrant-editor-role.yaml)"
grep -q "name: ach-keygrant-editor" <<<"$editor" || fail "ach-keygrant-editor ClusterRole missing"
grep -q "kind: ClusterRoleBinding" <<<"$editor" && fail "ach-keygrant-editor must ship bound to nobody"
grep -q "aggregate-to" <<<"$editor" && fail "ach-keygrant-editor must not aggregate into a built-in role"
awk -v RS='\n---\n' '/aggregate-to-(admin|edit)/' <<<"$(render)" | grep -q keygrants \
  && fail "a role aggregated into admin/edit names keygrants"
grep -q "keygrants/finalizers" <<<"$(render --show-only templates/operator-rbac.yaml)" \
  || fail "operator RBAC lacks keygrants"

# 8b. scope=namespace: nothing cluster-scoped, CRDs included (installCRDs=true
# fails the render); platform-api reads the token's pod and ServiceAccount in
# its namespace; the editor role is a Role.
ns=(--set scope=namespace --set installCRDs=false)
out="$(render "${ns[@]}")"
grep -qE "^kind: (ClusterRole|ClusterRoleBinding|CustomResourceDefinition)$" <<<"$out" \
  && fail "scope=namespace: a cluster-scoped object rendered"
grep -A1 "name: ACH_SCOPE" <<<"$out" | grep -q 'value: "namespace"' \
  || fail "scope=namespace: ACH_SCOPE not passed to platform-api"
grep -q 'resources: \["pods", "serviceaccounts"\]' <<<"$(render "${ns[@]}" --show-only templates/platform-api-rbac.yaml)" \
  || fail "scope=namespace: platform-api cannot read pods and serviceaccounts"
editor="$(render "${ns[@]}" --show-only templates/keygrant-editor-role.yaml)"
grep -q "^kind: Role$" <<<"$editor" || fail "scope=namespace: ach-keygrant-editor must be a Role"
grep -q "kind: RoleBinding" <<<"$editor" && fail "scope=namespace: ach-keygrant-editor must ship bound to nobody"
grep -A1 "name: ACH_SCOPE" <<<"$(render)" | grep -q 'value: "cluster"' || fail "default: ACH_SCOPE must be \"cluster\""
helm template ach "$CHART" --set scope=tenant >/dev/null 2>&1 && fail "scope=tenant: an unknown scope must fail the render"
if out="$(helm template ach "$CHART" --set scope=namespace 2>&1)"; then
  fail "scope=namespace with installCRDs=true must fail the render"
fi
grep -q "kubectl apply -k" <<<"$out" || fail "scope=namespace with installCRDs=true: the error must name the kustomize command"
helm template ach "$CHART" --set litellmConnection.masterKeySecretRef.namespace=other >/dev/null 2>&1 \
  && fail "the removed litellmConnection.masterKeySecretRef.namespace must fail the render"
grep -q "name: ACH_JWT_SECRET_DIR" <<<"$(render --show-only templates/forwarder-deployment.yaml)" \
  || fail "forwarder: the JWT signing keys must be mounted as files"

# No rule of the operator's ClusterRole/Role may let it author a KeyGrant.
# Each rule starts at a "- apiGroups" line; a rule naming the bare keygrants
# resource, or every resource ("*"), must carry none of the authoring verbs.
render --show-only templates/operator-rbac.yaml | awk '
  function flush(   v) {
    # The verbs value, flow ([a, b]) or block style, quoted or not.
    v = rule
    if (!sub(/^.*verbs:/, "", v)) { rule = ""; return }
    sub(/\n *(apiGroups|resources|resourceNames|nonResourceURLs):.*$/, "", v)
    if ((rule ~ /(^|[^a-z\/])keygrants([^a-z\/]|$)/ || rule ~ /resources: *\[[^]]*[*]/ || rule ~ /resources:\n *- *.?[*]/) \
        && v ~ /(^|[^a-z])(create|delete|deletecollection|patch)([^a-z]|$)|[*]/) bad = 1
    rule = ""
  }
  /^- apiGroups/ { flush() }
  { rule = rule "\n" $0 }
  END { flush(); exit bad }
' || fail "operator RBAC grants create/delete/patch on keygrants (directly or through a \"*\" resource)"

# 9. Scheduling: every Deployment prefers spreading its pods across nodes; a
# PDB renders only for a stateless component scaled above 1, never at 1.
out="$(render)"
[ "$(grep -c 'podAntiAffinity:' <<<"$out")" -eq "$(grep -c '^kind: Deployment' <<<"$out")" ] \
  || fail "default: a Deployment lacks podAntiAffinity"
grep -q "kind: PodDisruptionBudget" <<<"$out" && fail "default: PDB rendered at 1 replica"
out="$(render --set platformApi.replicas=2 --set forwarder.replicas=2 --set gateway.replicas=2 \
              --set contentService.standalone=true --set contentService.replicas=2 \
              --set operator.cache.accessMode=ReadWriteMany --set operator.cache.storageClassName=rwx-test \
              --set operator.replicas=2)"
for c in platform-api forwarder gateway content-service; do
  grep -A3 "kind: PodDisruptionBudget" <<<"$out" | grep -q "name: ach-${c}$" || fail "replicas=2: PDB ach-${c} missing"
done
grep -A3 "kind: PodDisruptionBudget" <<<"$out" | grep -q "name: ach-operator$" && fail "operator must never get a PDB"

# 10. Least privilege: the operator's grants are namespaced; the top-level
# extraEnv never reaches the gateway; platformApi.extraEnv reaches platform-api only.
grep -q "kind: ClusterRole" <<<"$(render --show-only templates/operator-rbac.yaml)" \
  && fail "operator RBAC must be namespaced (no ClusterRole or ClusterRoleBinding)"
probe=(--set 'extraEnv[0].name=GLOBAL_PROBE' --set 'extraEnv[0].value=x'
       --set 'platformApi.extraEnv[0].name=PAPI_PROBE' --set 'platformApi.extraEnv[0].value=x')
grep -q "GLOBAL_PROBE" <<<"$(render "${probe[@]}" --show-only templates/gateway-deployment.yaml)" \
  && fail "top-level extraEnv reached the gateway"
grep -q "PAPI_PROBE" <<<"$(render "${probe[@]}" --show-only templates/platform-api-deployment.yaml)" \
  || fail "platformApi.extraEnv not rendered into platform-api"
[ "$(render "${probe[@]}" | grep -c "PAPI_PROBE")" -eq 1 ] \
  || fail "platformApi.extraEnv reached a component other than platform-api"

echo "helm-render-check OK (11 topologies)"
