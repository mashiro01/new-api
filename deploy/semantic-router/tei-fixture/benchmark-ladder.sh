#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
compose_file="$script_dir/docker-compose.yml"
output_root=${1:-"/tmp/routerdc-tei-ladder-$(date +%Y%m%d-%H%M%S)"}
startup_timeout_seconds=${TEI_LADDER_STARTUP_TIMEOUT_SECONDS:-180}
request_repeat=${TEI_LADDER_REQUEST_REPEAT:-3}
tiers=${TEI_LADDER_TOKENS:-"512 2048 4096 8192 16384 32768"}

mkdir -p "$output_root"

cleanup() {
  docker compose --profile tei -f "$compose_file" rm -sf tei >/dev/null 2>&1 || true
}
trap cleanup EXIT HUP INT TERM

# shellcheck disable=SC2086
for tokens in $tiers; do
  case "$tokens" in
    32768) auto_truncate=false ;;
    *) auto_truncate=true ;;
  esac

  evidence_dir="$output_root/$tokens"
  mkdir -p "$evidence_dir"
  cleanup

  started_at=$(date +%s)
  TEI_AUTO_TRUNCATE="$auto_truncate" \
  TEI_MAX_BATCH_TOKENS="$tokens" \
  TEI_MAX_BATCH_REQUESTS=1 \
  TEI_MAX_CLIENT_BATCH_SIZE=1 \
  TEI_MAX_CONCURRENT_REQUESTS=1 \
    docker compose --profile tei -f "$compose_file" up -d --force-recreate tei \
    >"$evidence_dir/compose-up.txt" 2>&1

  container_id=$(docker compose --profile tei -f "$compose_file" ps -q --all tei)
  if [ -z "$container_id" ]; then
    echo "TEI container was not created for $tokens tokens" >&2
    exit 1
  fi

  (
    while docker inspect "$container_id" --format '{{.State.Running}}' 2>/dev/null | grep -q true; do
      printf '%s\t' "$(date +%s)"
      docker stats --no-stream --format '{{.MemUsage}}\t{{.MemPerc}}' "$container_id" || true
      sleep 1
    done
  ) >"$evidence_dir/docker-stats.tsv" 2>&1 &
  stats_pid=$!

  ready=false
  ready_at=0
  deadline=$((started_at + startup_timeout_seconds))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    health=$(docker inspect "$container_id" --format '{{if .State.Health}}{{.State.Health.Status}}{{end}}' 2>/dev/null || true)
    if [ "$health" = healthy ]; then
      ready=true
      ready_at=$(date +%s)
      break
    fi
    running=$(docker inspect "$container_id" --format '{{.State.Running}}' 2>/dev/null || true)
    if [ "$running" != true ]; then
      break
    fi
    sleep 1
  done

  verified=false
  if [ "$ready" = true ]; then
    # Docker does not publish host ports for an internal-only network on every
    # runtime (notably OrbStack). The diagnostic container has no credentials,
    # so attach the default bridge only while executing the request checks.
    docker network connect bridge "$container_id"
    set -- \
      --expected-max-input-tokens "$tokens" \
      --expected-max-batch-tokens "$tokens" \
      --expected-max-batch-requests 4 \
      --expected-max-client-batch-size 1 \
      --expected-max-concurrent-requests 1
    if [ "$auto_truncate" = true ]; then
      set -- "$@" --expected-auto-truncate
    fi
    if python3 "$script_dir/verify_tei.py" \
        --evidence-dir "$evidence_dir" \
        --request-tokens "$tokens" \
        --request-repeat "$request_repeat" \
        "$@" \
        >"$evidence_dir/verify-output.json" 2>"$evidence_dir/verify-error.txt"; then
      verified=true
    fi
  fi

  docker inspect "$container_id" >"$evidence_dir/container-inspect.json"
  docker logs "$container_id" >"$evidence_dir/container.log" 2>&1 || true
  finished_at=$(date +%s)
  if [ "$ready" = true ]; then
    startup_observation_seconds=$((ready_at - started_at))
  else
    startup_observation_seconds=$((finished_at - started_at))
  fi
  printf '{"tokens":%s,"auto_truncate":%s,"ready":%s,"verified":%s,"startup_observation_seconds":%s,"tier_elapsed_seconds":%s}\n' \
    "$tokens" "$auto_truncate" "$ready" "$verified" \
    "$startup_observation_seconds" "$((finished_at - started_at))" \
    >>"$output_root/summary.jsonl"

  kill "$stats_pid" >/dev/null 2>&1 || true
  wait "$stats_pid" 2>/dev/null || true
done

printf '%s\n' "$output_root"
