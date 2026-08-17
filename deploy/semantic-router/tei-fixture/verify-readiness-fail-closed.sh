#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
compose_file="$script_dir/docker-compose.yml"
evidence_dir=${TEI_EVIDENCE_DIR:-/tmp/routerdc-tei-evidence}
mkdir -p "$evidence_dir"

compose() {
  docker compose --profile tei -f "$compose_file" "$@"
}

restore_stack() {
  compose up -d tei >/dev/null 2>&1 || true
  compose up -d semantic-router >/dev/null 2>&1 || true
}
trap restore_stack EXIT HUP INT TERM

compose up -d tei semantic-router

attempt=0
until curl -fsS http://127.0.0.1:18081/ready >"$evidence_dir/vsr-ready-positive.json"; do
  attempt=$((attempt + 1))
  if [ "$attempt" -ge 60 ]; then
    compose logs --no-color semantic-router >"$evidence_dir/vsr-positive.log" 2>&1
    echo 'VSR did not become ready with healthy TEI' >&2
    exit 1
  fi
  sleep 2
done

compose stop semantic-router tei
compose up -d --no-deps semantic-router

attempt=0
while [ "$attempt" -lt 30 ]; do
  state=$(compose ps --format json semantic-router || true)
  printf '%s\n' "$state" >"$evidence_dir/vsr-without-tei-state.json"
  if ! printf '%s' "$state" | grep -Eq '"State":"running"|"State": "running"'; then
    break
  fi
  attempt=$((attempt + 1))
  sleep 1
done

compose logs --no-color semantic-router >"$evidence_dir/vsr-without-tei.log" 2>&1
if curl -fsS http://127.0.0.1:18081/ready >"$evidence_dir/vsr-ready-without-tei.json" 2>/dev/null; then
  echo 'VSR incorrectly reported ready without its required remote embedding provider' >&2
  exit 1
fi
if grep -Eq '"State":"running"|"State": "running"' "$evidence_dir/vsr-without-tei-state.json"; then
  echo 'VSR remained running after required remote embedding initialization failed' >&2
  exit 1
fi

echo "VSR remote embedding readiness failed closed; evidence: $evidence_dir"
