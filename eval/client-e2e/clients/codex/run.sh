#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "usage: run.sh --fixture DIR --prompt-file FILE [--result FILE]" >&2
}

fixture_dir=""
prompt_file=""
result_file=""

while (($#)); do
  case "$1" in
    --fixture)
      [[ $# -ge 2 ]] || { usage; exit 64; }
      fixture_dir=$2
      shift 2
      ;;
    --prompt-file)
      [[ $# -ge 2 ]] || { usage; exit 64; }
      prompt_file=$2
      shift 2
      ;;
    --result)
      [[ $# -ge 2 ]] || { usage; exit 64; }
      result_file=$2
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "unknown argument: $1" >&2
      usage
      exit 64
      ;;
  esac
done

[[ -n "$fixture_dir" && -d "$fixture_dir" ]] || { echo "--fixture must be a directory" >&2; exit 64; }
[[ -n "$prompt_file" && -f "$prompt_file" ]] || { echo "--prompt-file must be a file" >&2; exit 64; }
[[ -n "${NEW_API_BASE_URL:-}" ]] || { echo "NEW_API_BASE_URL is required" >&2; exit 78; }
[[ -n "${NEW_API_API_KEY:-}" ]] || { echo "NEW_API_API_KEY is required" >&2; exit 78; }
[[ -n "${NEW_API_PUBLIC_MODEL:-}" ]] || { echo "NEW_API_PUBLIC_MODEL is required" >&2; exit 78; }
[[ "$NEW_API_PUBLIC_MODEL" =~ ^[A-Za-z0-9._:/-]+$ ]] || { echo "NEW_API_PUBLIC_MODEL contains unsupported characters" >&2; exit 78; }
for name in E2E_EXPERIMENT_ID E2E_CANDIDATE_CONFIG_HASH E2E_ROUTER_IMAGE E2E_ROUTER_CONFIG_HASH E2E_ROUTER_THRESHOLD; do
  [[ -n "${!name:-}" ]] || { echo "$name is required" >&2; exit 78; }
done

# TOML-safe URLs only. Plain HTTP is intentionally limited to a local test gateway.
if [[ ! "$NEW_API_BASE_URL" =~ ^https://[A-Za-z0-9._:/-]+$ ]] &&
   [[ ! "$NEW_API_BASE_URL" =~ ^http://(127\.0\.0\.1|localhost|\[::1\])(:[0-9]+)?(/[A-Za-z0-9._/-]*)?$ ]]; then
  echo "NEW_API_BASE_URL must be HTTPS, or HTTP on a loopback host, with no query or fragment" >&2
  exit 78
fi

command -v codex >/dev/null 2>&1 || { echo "codex CLI is not installed" >&2; exit 69; }
command -v jq >/dev/null 2>&1 || { echo "jq is not installed" >&2; exit 69; }
actual_version=$(codex --version | awk '{print $NF}')
expected_version=${CODEX_EXPECTED_VERSION:-0.147.0}
if [[ "$actual_version" != "$expected_version" ]]; then
  echo "codex CLI version mismatch: expected $expected_version, got $actual_version" >&2
  exit 69
fi

script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
run_root=$(mktemp -d "${TMPDIR:-/tmp}/new-api-codex-e2e.XXXXXX")
cleanup() {
  rm -rf -- "$run_root"
}
trap cleanup EXIT
trap 'exit 130' INT TERM HUP
umask 077

export CODEX_HOME="$run_root/codex-home"
workspace="$run_root/workspace"
mkdir -p "$CODEX_HOME" "$workspace"
cp -R "$fixture_dir"/. "$workspace"/

base_url=${NEW_API_BASE_URL%/}
sed -e "s|__NEW_API_BASE_URL__|$base_url|g" \
  -e "s|__NEW_API_PUBLIC_MODEL__|$NEW_API_PUBLIC_MODEL|g" \
  "$script_dir/config.toml.template" >"$CODEX_HOME/config.toml"

# A private temporary Git repository keeps all agent writes away from the source fixture.
git -C "$workspace" init -q
git -C "$workspace" config user.name "new-api E2E"
git -C "$workspace" config user.email "e2e@invalid.example"
git -C "$workspace" add -A
git -C "$workspace" commit -qm "fixture"

events_file="$run_root/events.jsonl"
stderr_file="$run_root/stderr.log"
last_message_file="$run_root/last-message.txt"
: >"$events_file"
: >"$stderr_file"
: >"$last_message_file"

started=$(date +%s)
set +e
codex --ask-for-approval never exec \
  --strict-config \
  --ephemeral \
  --json \
  --sandbox workspace-write \
  --cd "$workspace" \
  --output-last-message "$last_message_file" \
  - <"$prompt_file" >"$events_file" 2>"$stderr_file"
exit_code=$?
set -e
finished=$(date +%s)

parse_ok=true
if ! jq -e -s '.' "$events_file" >/dev/null 2>&1; then
  parse_ok=false
fi
physical_model_leak=false
sanitized_events="$run_root/sanitized-events"
if jq -r -s --arg public_model "$NEW_API_PUBLIC_MODEL" \
    '.. | strings | split($public_model) | join("")' "$events_file" >"$sanitized_events" 2>/dev/null &&
   LC_ALL=C grep -Eiq 'claude-(opus|sonnet|haiku)-[0-9]|deepseek[-_/a-z0-9.]*' "$sanitized_events"; then
  physical_model_leak=true
fi
status=pass
if ((exit_code != 0)) || [[ "$parse_ok" != true ]] || [[ "$physical_model_leak" == true ]]; then
  status=fail
fi
event_count=0
if [[ "$parse_ok" == true ]]; then
  event_count=$(jq -s 'length' "$events_file")
fi
summary=$(jq -n \
  --arg status "$status" \
  --arg client "codex" \
  --arg client_version "$actual_version" \
  --arg public_model "$NEW_API_PUBLIC_MODEL" \
  --arg experiment_id "$E2E_EXPERIMENT_ID" \
  --arg candidate_config_hash "$E2E_CANDIDATE_CONFIG_HASH" \
  --arg router_image "$E2E_ROUTER_IMAGE" \
  --arg router_config_hash "$E2E_ROUTER_CONFIG_HASH" \
  --arg router_threshold "$E2E_ROUTER_THRESHOLD" \
  --arg taxonomy_version "${E2E_TAXONOMY_VERSION:-coding-v1}" \
  --arg prompt_sha256 "$(shasum -a 256 "$prompt_file" | awk '{print $1}')" \
  --arg config_sha256 "$(shasum -a 256 "$script_dir/config.toml.template" | awk '{print $1}')" \
  --argjson exit_code "$exit_code" \
  --argjson duration_seconds "$((finished - started))" \
  --argjson event_count "$event_count" \
  --argjson parse_ok "$parse_ok" \
  --argjson physical_model_leak "$physical_model_leak" \
  '{status:$status,client:$client,client_version:$client_version,public_model:$public_model,experiment_id:$experiment_id,candidate_config_hash:$candidate_config_hash,router_image:$router_image,router_config_hash:$router_config_hash,router_threshold:$router_threshold,taxonomy_version:$taxonomy_version,prompt_sha256:$prompt_sha256,config_sha256:$config_sha256,exit_code:$exit_code,duration_seconds:$duration_seconds,event_count:$event_count,parse_ok:$parse_ok,physical_model_leak:$physical_model_leak,request_id_observable:false,transcript_saved:false}')

if [[ -n "$result_file" ]]; then
  mkdir -p "$(dirname "$result_file")"
  (umask 077; printf '%s\n' "$summary" >"$result_file")
  chmod 600 "$result_file"
else
  printf '%s\n' "$summary"
fi
[[ "$status" == pass ]]
