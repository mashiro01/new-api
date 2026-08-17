#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
config_source="$script_dir/opencode.json"
result_file=""
if [ "${1:-}" = "--result" ] && [ -n "${2:-}" ] && [ "$#" -eq 2 ]; then
  result_file=$2
elif [ "$#" -ne 0 ]; then
  echo "usage: run.sh [--result FILE]" >&2
  exit 2
fi

if ! command -v opencode >/dev/null 2>&1; then
  echo "opencode is required" >&2
  exit 127
fi
if ! command -v jq >/dev/null 2>&1; then
  echo "jq is required" >&2
  exit 127
fi

client_version=$(opencode --version | awk '{print $NF}')
expected_version=${OPENCODE_EXPECTED_VERSION:-1.18.9}
if [ "$client_version" != "$expected_version" ]; then
  echo "OpenCode version mismatch: expected $expected_version, got $client_version" >&2
  exit 69
fi

: "${NEW_API_BASE_URL:?set NEW_API_BASE_URL to the new-api API root, for example http://127.0.0.1:3000/v1}"
: "${NEW_API_API_KEY:?set NEW_API_API_KEY; it is read from the environment and is never written by this runner}"
: "${NEW_API_PUBLIC_MODEL:?NEW_API_PUBLIC_MODEL is required}"
: "${E2E_EXPERIMENT_ID:?E2E_EXPERIMENT_ID is required}"
: "${E2E_CANDIDATE_CONFIG_HASH:?E2E_CANDIDATE_CONFIG_HASH is required}"
: "${E2E_ROUTER_IMAGE:?E2E_ROUTER_IMAGE is required}"
: "${E2E_ROUTER_CONFIG_HASH:?E2E_ROUTER_CONFIG_HASH is required}"
: "${E2E_ROUTER_THRESHOLD:?E2E_ROUTER_THRESHOLD is required}"
: "${E2E_MODEL_CONTEXT_TOKENS:?E2E_MODEL_CONTEXT_TOKENS is required}"
: "${E2E_MODEL_MAX_OUTPUT_TOKENS:?E2E_MODEL_MAX_OUTPUT_TOKENS is required}"

case "$E2E_MODEL_CONTEXT_TOKENS:$E2E_MODEL_MAX_OUTPUT_TOKENS" in
  *[!0-9:]*|0:*|*:0)
    echo "E2E model token limits must be positive integers" >&2
    exit 2
    ;;
esac

case "$NEW_API_PUBLIC_MODEL" in
  *[!A-Za-z0-9._:/-]*)
    echo "NEW_API_PUBLIC_MODEL contains unsupported characters" >&2
    exit 2
    ;;
esac

case "$NEW_API_BASE_URL" in
  *\?*|*\#*|*://*@*)
    echo "NEW_API_BASE_URL must not contain credentials, a query, or a fragment" >&2
    exit 2
    ;;
  https://*|http://127.0.0.1:*|http://localhost:*) ;;
  *)
    echo "NEW_API_BASE_URL must use HTTPS, except for a loopback HTTP endpoint" >&2
    exit 2
    ;;
esac

run_root=$(mktemp -d "${TMPDIR:-/tmp}/new-api-opencode-e2e.XXXXXX")
cleanup() {
  rm -rf -- "$run_root"
}
trap cleanup EXIT HUP INT TERM

config_home="$run_root/config"
data_home="$run_root/data"
cache_home="$run_root/cache"
state_home="$run_root/state"
work_dir="$run_root/work"
mkdir -p "$config_home/opencode" "$data_home" "$cache_home" "$state_home" "$work_dir"
jq --arg model "$NEW_API_PUBLIC_MODEL" \
  --argjson context_limit "$E2E_MODEL_CONTEXT_TOKENS" \
  --argjson output_limit "$E2E_MODEL_MAX_OUTPUT_TOKENS" '
  .model = ("new-api/" + $model) |
  .provider["new-api"].models = {($model): {
    name: $model,
    limit: {context: $context_limit, output: $output_limit}
  }}
' "$config_source" >"$config_home/opencode/opencode.json"

prompt='Reply with exactly OPENCODE_E2E_OK. Do not inspect or modify files.'
raw_output="$run_root/client-output.jsonl"
raw_error="$run_root/client-error"

started=$(date +%s)
set +e
XDG_CONFIG_HOME="$config_home" \
XDG_DATA_HOME="$data_home" \
XDG_CACHE_HOME="$cache_home" \
XDG_STATE_HOME="$state_home" \
  opencode run \
    --pure \
    --format json \
    --dir "$work_dir" \
    --model "new-api/$NEW_API_PUBLIC_MODEL" \
    --title new-api-opencode-e2e \
    "$prompt" >"$raw_output" 2>"$raw_error"
exit_code=$?
set -e
finished=$(date +%s)

parse_ok=true
if ! jq -e -s '.' "$raw_output" >/dev/null 2>&1; then
  parse_ok=false
fi
physical_model_leak=false
sanitized_output="$run_root/sanitized-output"
if jq -r -s --arg public_model "$NEW_API_PUBLIC_MODEL" \
    '.. | strings | split($public_model) | join("")' "$raw_output" >"$sanitized_output" 2>/dev/null &&
   LC_ALL=C grep -Eiq 'claude-(opus|sonnet|haiku)-[0-9]|deepseek[-_/a-z0-9.]*' "$sanitized_output"; then
  physical_model_leak=true
fi
status=pass
if [ "$exit_code" -ne 0 ] || [ "$parse_ok" != true ] || [ "$physical_model_leak" = true ]; then
  status=fail
fi
event_count=0
if [ "$parse_ok" = true ]; then
  event_count=$(jq -s 'length' "$raw_output")
fi
summary=$(jq -n \
  --arg status "$status" \
  --arg client "opencode" \
  --arg client_version "$client_version" \
  --arg public_model "$NEW_API_PUBLIC_MODEL" \
  --arg experiment_id "$E2E_EXPERIMENT_ID" \
  --arg candidate_config_hash "$E2E_CANDIDATE_CONFIG_HASH" \
  --arg router_image "$E2E_ROUTER_IMAGE" \
  --arg router_config_hash "$E2E_ROUTER_CONFIG_HASH" \
  --arg router_threshold "$E2E_ROUTER_THRESHOLD" \
  --argjson model_context_tokens "$E2E_MODEL_CONTEXT_TOKENS" \
  --argjson model_max_output_tokens "$E2E_MODEL_MAX_OUTPUT_TOKENS" \
  --arg taxonomy_version "${E2E_TAXONOMY_VERSION:-coding-v1}" \
  --arg config_sha256 "$(shasum -a 256 "$config_source" | awk '{print $1}')" \
  --argjson exit_code "$exit_code" \
  --argjson duration_seconds "$((finished - started))" \
  --argjson event_count "$event_count" \
  --argjson parse_ok "$parse_ok" \
  --argjson physical_model_leak "$physical_model_leak" \
  '{status:$status,client:$client,client_version:$client_version,public_model:$public_model,experiment_id:$experiment_id,candidate_config_hash:$candidate_config_hash,router_image:$router_image,router_config_hash:$router_config_hash,router_threshold:$router_threshold,taxonomy_version:$taxonomy_version,model_context_tokens:$model_context_tokens,model_max_output_tokens:$model_max_output_tokens,config_sha256:$config_sha256,exit_code:$exit_code,duration_seconds:$duration_seconds,event_count:$event_count,parse_ok:$parse_ok,physical_model_leak:$physical_model_leak,request_id_observable:false,transcript_saved:false}')

if [ -n "$result_file" ]; then
  mkdir -p "$(dirname "$result_file")"
  (umask 077; printf '%s\n' "$summary" >"$result_file")
  chmod 600 "$result_file"
else
  printf '%s\n' "$summary"
fi
[ "$status" = pass ]
