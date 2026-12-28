#!/usr/bin/env bash
# Renders deploy/ack with every combination of the optional components and
# validates the result. Needs kustomize and kubeconform on PATH.
# Used by .github/workflows/meicet-deploy-check.yml; run locally the same way.
# With the secret file of an overlay as argument (check.sh ../my-overlay/
# secret.yaml) its JWT_SECRET is checked too.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fail() { echo "FAIL [$1]: $2" >&2; exit 1; }

# all of TRUSTED_PROXY_CIDRS in file $1: however it is quoted, with spaces
# after the commas (the backend skips them) or folded over several lines
proxies() {
  awk '/^  TRUSTED_PROXY_CIDRS:/{on=1; sub(/^[^:]*:/, ""); print; next} !/^    /{on=0} on' "$1" \
    | sed 's/ #.*//' | tr -d "\"' \n"
}

# hosts, console and callback address, trusted proxies and ipBlocks of the
# rendered manifests $1
values() {
  awk '/^ *(- )?(host|cidr): / || /^  WECOM_(ADMIN_CONSOLE|CALLBACK_BASE)_URL: / {print $NF}
    /^ *(- )?hosts:$/ {h=1; next}
    h && /^ *- [^ ]+$/ {print $2; next}
    {h=0}' "$1"
  proxies "$1" | tr ',' '\n'; echo
}

# JWT_SECRET of secret file $1: what keeps share links off ("" when fine),
# as backend/domain ShareLinkSecretProblem: missing, the placeholder, or
# shorter than 32 characters. The value itself is never printed.
jwt_problem() {
  local v
  v=$(awk '/^  JWT_SECRET:/{sub(/^  JWT_SECRET:[ ]*/, ""); sub(/[ ]+#.*$/, ""); gsub(/^["\047]|["\047]$/, ""); print; exit}' "$1")
  if [ -z "$v" ]; then echo "JWT_SECRET is missing"; return; fi
  if [ "$(printf %s "$v" | tr '[:lower:]' '[:upper:]')" = CHANGE_ME ]; then echo "JWT_SECRET is the placeholder CHANGE_ME"; return; fi
  [ "$(printf %s "$v" | LC_ALL=C.UTF-8 wc -m | tr -d ' ')" -ge 32 ] || echo "JWT_SECRET is shorter than 32 characters"
}
# the example keeps the placeholder, which the backend knows as one
[ "$(jwt_problem "$here/secret.example.yaml")" = "JWT_SECRET is the placeholder CHANGE_ME" ] || fail secret "secret.example.yaml: JWT_SECRET must stay the placeholder CHANGE_ME"
grep -q 'shareLinkSecretPlaceholders = \[\]string{"CHANGE_ME"}' "$here/../../backend/domain/share_link.go" \
  || fail secret "the backend no longer refuses the placeholder of secret.example.yaml"
# check.sh ../my-overlay/secret.yaml: the secret of an environment as well
if [ $# -gt 0 ]; then
  problem=$(jwt_problem "$1")
  [ -z "$problem" ] || fail secret "$1: $problem: share links cannot be switched on (use openssl rand -hex 32)"
  echo "ok: secret"
fi

for variant in base redis; do
  dir="$work/$variant"
  cp -R "$here" "$dir"
  if [ "$variant" != base ]; then
    echo "components:" >> "$dir/kustomization.yaml"
    for c in ${variant//+/ }; do echo "  - components/$c" >> "$dir/kustomization.yaml"; done
  fi
  out="$work/$variant.yaml"
  kustomize build "$dir" > "$out"
  # example values only (example.com, RFC 5737): an environment's own belong in
  # its overlay (README 5). What was found is not printed, the logs are public.
  values "$out" | tr -d "\"'" | awk NF > "$work/values"
  if grep -qvE '(^|[./])example\.(com|org|net)(:[0-9]+)?/?$|^(192\.0\.2|198\.51\.100|203\.0\.113)\.[0-9]+(/(2[4-9]|3[0-2]))?$' "$work/values"; then
    fail "$variant" "a host, address, trusted proxy or ipBlock is not an example value: put your own in an overlay"
  fi
  kubeconform -strict -summary -ignore-missing-schemas "$out"

  # only Caddy and the admin nginx are NodePort
  nodeports=$(awk '/^kind: Service$/{svc=1} /^---/{svc=0} svc && /^  name:/{name=$2} svc && /type: NodePort/{print name}' "$out" | sort | tr '\n' ' ')
  [ "$nodeports" = "panda-wiki-caddy panda-wiki-nginx " ] || fail "$variant" "NodePort services: $nodeports"
  # both keep the ALB's source address (no SNAT to the node)
  [ "$(grep -c 'externalTrafficPolicy: Local' "$out")" = 2 ] || fail "$variant" "NodePort services must use externalTrafficPolicy: Local"
  # the admin nginx reaches the api over loopback, so no pod address is trusted
  grep -q 'server 127.0.0.1:8000;' "$out" || fail "$variant" "admin nginx must proxy to 127.0.0.1:8000"
  # /share and /static-file requests through the admin console never carry a
  # client-chosen knowledge base (both /share locations and /static-file
  # clear X-KB-ID)
  [ "$(grep -c 'proxy_set_header X-KB-ID "";' "$out")" = 3 ] || fail "$variant" "admin nginx must clear X-KB-ID on /share and /static-file"
  tp=$(proxies "$out")
  [ -n "$tp" ] || fail "$variant" "TRUSTED_PROXY_CIDRS empty"
  # single addresses only: a range would trust pods or nodes as well
  case "${tp//\/32/}" in */*|*CHANGE_ME*) fail "$variant" "TRUSTED_PROXY_CIDRS must list only the ALB addresses";; esac
  # requests come back from the front end through the panda-wiki-api Service;
  # only the api process that configured this Caddy accepts its proxy mark, so
  # there must never be two of them (README 6)
  api=$(awk 'BEGIN{RS="---"} $0 ~ "kind: Deployment" && $0 ~ "\n  name: panda-wiki-api\n" {print}' "$out")
  grep -q '^  replicas: 1$' <<<"$api" || fail "$variant" "panda-wiki-api must have exactly 1 replica"
  grep -q '^    type: Recreate$' <<<"$api" || fail "$variant" "panda-wiki-api must use the Recreate strategy"
  grep -q 'UPSTREAM_APP: panda-wiki-app:3010' "$out" || fail "$variant" "Caddy must send pages to panda-wiki-app:3010"
  grep -q "PROXY_MARK_ENABLED: \"true\"" "$out" || fail "$variant" "PROXY_MARK_ENABLED is not true: every visitor would be recorded as the front end's pod"
  # the official front end reports failed requests with all headers, the proxy
  # mark included: its Sentry host must lead nowhere (README 6)
  app=$(awk 'BEGIN{RS="---"} $0 ~ "kind: Deployment" && $0 ~ "\n  name: panda-wiki-app\n" {print}' "$out")
  grep -A3 'hostAliases:' <<<"$app" | tr -d '\n' | grep -Eq 'hostnames: +- sentry\.baizhi\.cloud +ip: 127\.0\.0\.1' \
    || fail "$variant" "panda-wiki-app must resolve sentry.baizhi.cloud to 127.0.0.1"
  grep -q "REDIS_KEY_PREFIX: 'pandawiki:'" "$out" || fail "$variant" "REDIS_KEY_PREFIX is not pandawiki:"
  grep -q 'key: MYSQL_DSN' "$out" || fail "$variant" "MYSQL_DSN not wired into api/consumer"
  # "optional" of a secret key in the api and consumer env (keys render sorted:
  # key, name, optional)
  optional_of() { grep -A2 "key: $1\$" "$out" | awk '/optional:/{print $2}' | sort -u | tr '\n' ' '; }
  [ "$(grep -c "key: MYSQL_DSN\$" "$out")" = 2 ] || fail "$variant" "MYSQL_DSN must be in exactly api and consumer"

  # no cloud disks: nothing may claim a PersistentVolume
  if grep -qE 'kind: PersistentVolumeClaim|volumeClaimTemplates|persistentVolumeClaim:' "$out"; then
    fail "$variant" "PersistentVolumeClaim found"
  fi
  # raglite, qdrant and an in-cluster PostgreSQL are gone
  if grep -qiE 'raglite|qdrant|postgres' "$out"; then
    fail "$variant" "raglite / qdrant / postgres still referenced: $(grep -niE 'raglite|qdrant|postgres' "$out" | head -3)"
  fi
  grep -q 'RAG_PROVIDER: builtin' "$out" || fail "$variant" "RAG_PROVIDER is not builtin"
  grep -q 'DB_DRIVER: mysql' "$out" || fail "$variant" "DB_DRIVER is not mysql"
  # MinIO and NATS keep their data on emptyDir
  for app in panda-wiki-minio panda-wiki-nats; do
    kustomize build "$dir" | awk -v app="$app" 'BEGIN{RS="---"} $0 ~ "kind: Deployment" && $0 ~ "name: "app"\n" {print}' | grep -q 'emptyDir' \
      || fail "$variant" "$app must be a Deployment on emptyDir"
  done
  # the admin console is not limited to source IPs by default (README 6)
  if grep -q 'SourceIp' "$out"; then fail "$variant" "admin SourceIp allow list must be opt-in"; fi

  case "$variant" in
    *redis*)
      grep -q 'REDIS_ADDR: panda-wiki-redis:6379' "$out" || fail "$variant" "REDIS_ADDR not switched"
      grep -q 'emptyDir' "$out" || fail "$variant" "redis must use emptyDir"
      ;;
    *)
      if grep -q 'name: panda-wiki-redis$' "$out"; then fail "$variant" "in-cluster redis deployed by default"; fi
      grep -q 'REDIS_ADDR: r-CHANGE_ME' "$out" || fail "$variant" "REDIS_ADDR should point at the external Redis"
      ;;
  esac
  # the business database is MySQL (built-in retrieval requires it)
  grep -q 'DB_DRIVER: mysql' "$out" || fail "$variant" "DB_DRIVER should default to mysql"
  grep -q 'MYSQL_DATABASE: pandawiki' "$out" || fail "$variant" "MYSQL_DATABASE missing"
  [ "$(optional_of MYSQL_DSN)" = "false " ] || fail "$variant" "mysql: MYSQL_DSN must be required, got optional=$(optional_of MYSQL_DSN)"
  [ "$(optional_of PG_DSN)" = "true " ] || fail "$variant" "mysql: PG_DSN must be optional"
  echo "ok: $variant"
done
