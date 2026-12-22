#!/usr/bin/env bash
# Renders deploy/ack with every combination of the optional components and
# validates the result. Needs kustomize and kubeconform on PATH.
# Used by .github/workflows/meicet-deploy-check.yml; run locally the same way.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fail() { echo "FAIL [$1]: $2" >&2; exit 1; }

for variant in base redis postgres redis+postgres; do
  dir="$work/$variant"
  cp -R "$here" "$dir"
  if [ "$variant" != base ]; then
    echo "components:" >> "$dir/kustomization.yaml"
    for c in ${variant//+/ }; do echo "  - components/$c" >> "$dir/kustomization.yaml"; done
  fi
  out="$work/$variant.yaml"
  kustomize build "$dir" > "$out"
  kubeconform -strict -summary -ignore-missing-schemas "$out"

  # only Caddy and the admin nginx are NodePort
  nodeports=$(awk '/^kind: Service$/{svc=1} /^---/{svc=0} svc && /^  name:/{name=$2} svc && /type: NodePort/{print name}' "$out" | sort | tr '\n' ' ')
  [ "$nodeports" = "panda-wiki-caddy panda-wiki-nginx " ] || fail "$variant" "NodePort services: $nodeports"
  grep -q 'sentry.baizhi.cloud' "$out" || fail "$variant" "app hostAliases for sentry.baizhi.cloud missing"
  grep -q "REDIS_KEY_PREFIX: 'pandawiki:'" "$out" || fail "$variant" "REDIS_KEY_PREFIX is not pandawiki:"
  grep -q 'key: MYSQL_DSN' "$out" || fail "$variant" "MYSQL_DSN not wired into api/consumer"
  # "optional" of a secret key in the api and consumer env (keys render sorted:
  # key, name, optional)
  optional_of() { grep -A2 "key: $1\$" "$out" | awk '/optional:/{print $2}' | sort -u | tr '\n' ' '; }
  [ "$(grep -c "key: MYSQL_DSN\$" "$out")" = 2 ] || fail "$variant" "MYSQL_DSN must be in exactly api and consumer"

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
  case "$variant" in
    *postgres*)
      grep -q 'RDS_HOST: panda-wiki-postgres' "$out" || fail "$variant" "RDS_HOST not switched"
      grep -q 'postgres-zhparser@sha256:' "$out" || fail "$variant" "postgres image not pinned by digest"
      grep -q 'kind: CronJob' "$out" || fail "$variant" "backup CronJob missing"
      grep -q 'DB_DRIVER: postgres' "$out" || fail "$variant" "DB_DRIVER not switched to postgres"
      [ "$(optional_of PG_DSN)" = "false " ] || fail "$variant" "postgres: PG_DSN must be required, got optional=$(optional_of PG_DSN)"
      [ "$(optional_of MYSQL_DSN)" = "true " ] || fail "$variant" "postgres: MYSQL_DSN must be optional"
      ;;
    *)
      if grep -q 'name: panda-wiki-postgres$' "$out"; then fail "$variant" "in-cluster postgres deployed by default"; fi
      grep -q 'DB_DRIVER: mysql' "$out" || fail "$variant" "DB_DRIVER should default to mysql"
      grep -q 'MYSQL_DATABASE: pandawiki' "$out" || fail "$variant" "MYSQL_DATABASE missing"
      [ "$(optional_of MYSQL_DSN)" = "false " ] || fail "$variant" "mysql: MYSQL_DSN must be required, got optional=$(optional_of MYSQL_DSN)"
      [ "$(optional_of PG_DSN)" = "true " ] || fail "$variant" "mysql: PG_DSN must be optional"
      ;;
  esac
  echo "ok: $variant"
done
