#!/usr/bin/env bash
# Checks the Helm chart beyond lint and schemas: values that must fail to
# render, and what the chart must (not) render for a few setups.
#
# Requires: helm. --fail-cases-only skips lint/render/kubeconform (CI runs those
# through the shared divmora/.github helm-ci workflow); without it, kubeconform
# is needed too.
set -euo pipefail

CHART="${CHART:-deploy/helm/zenith-console}"
KUBE_VERSION="${KUBE_VERSION:-1.31.0}"
OUT="$(mktemp -d)"
trap 'rm -rf "$OUT"' EXIT

ONLY=false
[[ "${1:-}" == "--fail-cases-only" ]] && ONLY=true

for values in "$CHART"/ci/*-values.yaml; do
  $ONLY && break
  name="$(basename "$values" -values.yaml)"
  echo "==> $name"
  helm lint --strict "$CHART" -f "$values"
  helm template ci "$CHART" -f "$values" --namespace zenith --kube-version "$KUBE_VERSION" > "$OUT/$name.yaml"
  kubeconform -strict -summary -kubernetes-version "$KUBE_VERSION" "$OUT/$name.yaml"
done

min=(-f "$CHART/ci/default-values.yaml")
render() { helm template ci "$CHART" "${min[@]}" "$@"; }

# must_fail <text the error must contain> <helm arguments...>
must_fail() {
  local want="$1"; shift
  if helm template ci "$CHART" "$@" > /dev/null 2> "$OUT/err"; then
    echo "expected render to fail: $want" >&2
    exit 1
  fi
  if ! grep -qF -- "$want" "$OUT/err"; then
    echo "expected an error with \"$want\", got:" >&2
    cat "$OUT/err" >&2
    exit 1
  fi
}
has() { grep -qF -- "$2" "$OUT/$1.yaml" || { echo "$1: missing: $2" >&2; exit 1; }; }
hasnt() { if grep -qF -- "$2" "$OUT/$1.yaml"; then echo "$1: unexpected: $2" >&2; exit 1; fi; }

echo "==> values that must fail"
must_fail "console.publicUrl is required"
must_fail "console.publicUrl is required" "${min[@]}" --set console.publicUrl=https://zenith.example.com/console
must_fail "oidc.issuer is required" "${min[@]}" --set oidc.issuer=
must_fail "nobody can sign in" "${min[@]}" --set oidc.adminEmails=null
must_fail "secret.databaseUrl is required" "${min[@]}" --set secret.databaseUrl=
must_fail "secret.oidcClientId is required" "${min[@]}" --set secret.oidcClientId=
must_fail "more than one replica" "${min[@]}" --set replicaCount=2
must_fail "secret.create=false needs" "${min[@]}" --set secret.create=false
must_fail "have their own keys under secret" "${min[@]}" --set secret.extra.ZENITH_CONSOLE_SECRET=x
must_fail "the chart sets this variable itself" "${min[@]}" --set console.env.ZENITH_CONSOLE_EXECUTOR=docker
must_fail "/metrics is off without a token" "${min[@]}" --set serviceMonitor.enabled=true
must_fail "sandboxes.createNamespace needs" "${min[@]}" --set sandboxes.createNamespace=true
must_fail "/secret/secret" "${min[@]}" --set secret.secret=short
must_fail "/sandboxes/passEnv" "${min[@]}" --set "sandboxes.passEnv={ZENITH_CONSOLE_SECRET}"
must_fail "/sandboxes/tolerations" "${min[@]}" --set "sandboxes.tolerations[0].kye=dedicated"
must_fail "/sandboxes/networkPolicy/blockedCidrs" "${min[@]}" --set "sandboxes.networkPolicy.blockedCidrs={fc00::/7}"
must_fail "/sandboxes/networkPolicy/blockedIpv6Cidrs" "${min[@]}" --set "sandboxes.networkPolicy.blockedIpv6Cidrs={10.0.0.0/8}"

echo "==> what the chart renders"
render > "$OUT/min.yaml"
has min 'resources: ["pods/exec"]'
has min 'policyTypes: ["Ingress"]'
hasnt min 'kind: Namespace'
hasnt min 'ZENITH_CONSOLE_ZENITH_IMAGE'
hasnt min 'ZENITH_CONSOLE_KUBE_TOLERATIONS'
# Tolerations reach the console as JSON, numbers included.
render --set-json 'sandboxes.tolerations=[{"key":"dedicated","operator":"Exists","effect":"NoExecute","tolerationSeconds":3000000}]' \
  --show-only templates/deployment.yaml > "$OUT/tolerations.yaml"
has tolerations 'value: "[{\"effect\":\"NoExecute\",\"key\":\"dedicated\",\"operator\":\"Exists\",\"tolerationSeconds\":3000000}]"'
# The trial database: the URL points at it, the password is kept on uninstall,
# and the console's Service doesn't select it.
render --set postgresql.enabled=true > "$OUT/pg.yaml"
has pg 'postgres://console:$(ZENITH_CONSOLE_POSTGRES_PASSWORD)@ci-zenith-console-postgresql:5432/console'
has pg 'helm.sh/resource-policy: keep'
hasnt pg 'db.example.com'
render --show-only templates/service.yaml > "$OUT/service.yaml"
[[ "$(grep -c 'app.kubernetes.io/component: console' "$OUT/service.yaml")" == 2 ]]
# The ServiceMonitor reads the metrics token from the console's own Secret.
render --set serviceMonitor.enabled=true --set secret.metricsToken=0123456789abcdef \
  --show-only templates/servicemonitor.yaml > "$OUT/monitor.yaml"
has monitor 'key: ZENITH_CONSOLE_METRICS_TOKEN'
# Sandboxes in another namespace: the Role goes there, bound to the console's account.
render --namespace app --set sandboxes.namespace=sandboxes --set sandboxes.createNamespace=true \
  --show-only templates/sandboxes.yaml > "$OUT/sandboxes.yaml"
has sandboxes 'pod-security.kubernetes.io/enforce: restricted'
has sandboxes 'namespace: sandboxes'
has sandboxes 'namespace: app'
# Restricted egress: HTTPS to public IPv4 and IPv6 addresses, each block with
# its own exceptions (Kubernetes rejects an exception outside its block).
render --set sandboxes.networkPolicy.restrictEgress=true \
  --set "sandboxes.networkPolicy.blockedCidrs={10.0.0.0/8}" \
  --set "sandboxes.networkPolicy.blockedIpv6Cidrs={fc00::/7}" \
  --show-only templates/sandboxes.yaml > "$OUT/egress.yaml"
has egress 'policyTypes: ["Ingress", "Egress"]'
[[ "$(grep -A3 'cidr: 0.0.0.0/0' "$OUT/egress.yaml" | tr -s ' \n' ' ')" == *"except: - 10.0.0.0/8 - ipBlock:"* ]]
[[ "$(grep -A3 'cidr: ::/0' "$OUT/egress.yaml" | tr -s ' \n' ' ')" == *"except: - fc00::/7 ports:"* ]]
# The Ingress host is the public URL's, without the port.
render --set ingress.enabled=true --set console.publicUrl=https://zenith.example.com:8443 \
  --show-only templates/ingress.yaml > "$OUT/ingress.yaml"
has ingress 'host: "zenith.example.com"'
echo "ok"
