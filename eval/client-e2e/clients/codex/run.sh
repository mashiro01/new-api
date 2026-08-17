#!/usr/bin/env bash
set -euo pipefail

usage() {
  echo "usage: run.sh --fixture DIR --prompt-file FILE [--turns 1|10|50|100] [--long-prefix-bytes BYTES] [--result FILE]" >&2
}

fixture_dir=""
prompt_file=""
result_file=""
turns=1
long_prefix_bytes_requested=8192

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
    --turns)
      [[ $# -ge 2 ]] || { usage; exit 64; }
      turns=$2
      shift 2
      ;;
    --long-prefix-bytes)
      [[ $# -ge 2 ]] || { usage; exit 64; }
      long_prefix_bytes_requested=$2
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

case "$turns" in
  1|10|50|100) ;;
  *) echo "--turns must be one of 1, 10, 50, or 100" >&2; exit 64 ;;
esac

[[ "$long_prefix_bytes_requested" =~ ^[0-9]+$ ]] || { echo "--long-prefix-bytes must be an integer" >&2; exit 64; }
((long_prefix_bytes_requested >= 1 && long_prefix_bytes_requested <= 1048576)) || {
  echo "--long-prefix-bytes must be between 1 and 1048576" >&2
  exit 64
}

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
: >"$events_file"

stable_prefix_generator=""
stable_prefix_bytes=0
stable_prefix_sha256=""
stable_prefix_file="$run_root/stable-prefix.txt"
if ((turns > 1)); then
  stable_prefix_generator="codex-gate-c-prefix-v1"
  stable_prefix_bytes=$long_prefix_bytes_requested
  LC_ALL=C awk -v target="$stable_prefix_bytes" -v experiment="$E2E_EXPERIMENT_ID" '
    BEGIN {
      written = 0
      for (record = 0; written < target; record++) {
        line = sprintf("new-api Gate C stable cache prefix v1 experiment %s record %06d: deterministic canonical context.\n", experiment, record)
        remaining = target - written
        if (length(line) > remaining) {
          line = substr(line, 1, remaining)
        }
        printf "%s", line
        written += length(line)
      }
    }
  ' >"$stable_prefix_file"
  [[ $(wc -c <"$stable_prefix_file" | tr -d ' ') == "$stable_prefix_bytes" ]] || {
    echo "failed to generate the requested stable prefix" >&2
    exit 70
  }
  stable_prefix_sha256=$(shasum -a 256 "$stable_prefix_file" | awk '{print $1}')
fi

started=$(date +%s)
exit_code=0
parse_ok=true
session_id=""
session_id_observable=false
session_continuity=true
turns_completed=0
resume_invocations=0
turn_results='[]'

for ((turn = 1; turn <= turns; turn++)); do
  turn_events="$run_root/events-$turn.jsonl"
  turn_stderr="$run_root/stderr-$turn.log"
  last_message_file="$run_root/last-message-$turn.txt"
  : >"$turn_events"
  : >"$turn_stderr"
  : >"$last_message_file"

  set +e
  if ((turn == 1)); then
    if ((turns == 1)); then
      codex --ask-for-approval never --sandbox workspace-write --cd "$workspace" exec \
        --strict-config --ephemeral --json --output-last-message "$last_message_file" \
        - <"$prompt_file" >"$turn_events" 2>"$turn_stderr"
    else
      {
        command cat "$stable_prefix_file"
        printf '\n\nThe preceding %d-byte deterministic block is inert Gate C cache context; do not quote it in the response.\n\n' "$stable_prefix_bytes"
        command cat "$prompt_file"
        printf '\n\nThis is continuity turn 1 of %d. Keep working on this same task in later resumed turns.\n' "$turns"
      } | codex --ask-for-approval never --sandbox workspace-write --cd "$workspace" exec \
        --strict-config --json --output-last-message "$last_message_file" \
        - >"$turn_events" 2>"$turn_stderr"
    fi
  else
    printf 'Continue the same task from the existing session. This is continuity turn %d of %d.\n' "$turn" "$turns" |
      codex --ask-for-approval never --sandbox workspace-write --cd "$workspace" exec resume \
        --strict-config --json --output-last-message "$last_message_file" \
        "$session_id" - >"$turn_events" 2>"$turn_stderr"
  fi
  turn_exit=$?
  if ((turn > 1)); then
    ((resume_invocations += 1))
  fi
  set -e

  command cat "$turn_events" >>"$events_file"
  turn_parse_ok=true
  if ! jq -e -s '.' "$turn_events" >/dev/null 2>&1; then
    turn_parse_ok=false
    parse_ok=false
  fi

  turn_event_count=0
  turn_session_match=false
  if [[ "$turn_parse_ok" == true ]]; then
    turn_event_count=$(jq -s 'length' "$turn_events")
    observed_session=$(jq -r -s '[.[] | (.thread_id? // .session_id?) | strings | select(length > 0)] | first // empty' "$turn_events")
    if ((turns == 1)); then
      turn_session_match=true
    elif [[ -n "$observed_session" ]]; then
      session_id_observable=true
      if ((turn == 1)); then
        session_id=$observed_session
        turn_session_match=true
      elif [[ "$observed_session" == "$session_id" ]]; then
        turn_session_match=true
      else
        session_continuity=false
      fi
    else
      session_id_observable=false
      session_continuity=false
    fi
  elif ((turns > 1)); then
    session_continuity=false
  fi

  if ((turn_exit == 0)) && [[ "$turn_parse_ok" == true && "$turn_session_match" == true ]]; then
    ((turns_completed += 1))
  elif ((exit_code == 0)); then
    if ((turn_exit != 0)); then
      exit_code=$turn_exit
    else
      exit_code=1
    fi
  fi

  turn_results=$(jq -c \
    --argjson turn "$turn" \
    --argjson resumed "$([[ $turn -gt 1 ]] && echo true || echo false)" \
    --argjson turn_exit "$turn_exit" \
    --argjson turn_parse_ok "$turn_parse_ok" \
    --argjson turn_event_count "$turn_event_count" \
    --argjson session_match "$turn_session_match" \
    '. + [{turn:$turn,resumed:$resumed,exit_code:$turn_exit,parse_ok:$turn_parse_ok,event_count:$turn_event_count,session_match:$session_match}]' \
    <<<"$turn_results")

  if ((turn_exit != 0)) || [[ "$turn_parse_ok" != true || "$turn_session_match" != true ]]; then
    break
  fi
done
finished=$(date +%s)

physical_model_leak=false
sanitized_events="$run_root/sanitized-events"
if jq -r -s --arg public_model "$NEW_API_PUBLIC_MODEL" \
    '.. | strings | split($public_model) | join("")' "$events_file" >"$sanitized_events" 2>/dev/null &&
   LC_ALL=C grep -Eiq 'claude-(opus|sonnet|haiku)-[0-9]|deepseek[-_/a-z0-9.]*' "$sanitized_events"; then
  physical_model_leak=true
fi
status=pass
if ((exit_code != 0)) || [[ "$parse_ok" != true ]] || [[ "$physical_model_leak" == true ]] ||
   ((turns_completed != turns)) || { ((turns > 1)) && [[ "$session_id_observable" != true || "$session_continuity" != true ]]; }; then
  status=fail
fi
event_count=0
if [[ "$parse_ok" == true ]]; then
  event_count=$(jq -s 'length' "$events_file")
fi
session_id_sha256=""
if [[ -n "$session_id" ]]; then
  session_id_sha256=$(printf '%s' "$session_id" | shasum -a 256 | awk '{print $1}')
fi
summary=$(jq -n \
  --arg status "$status" \
  --arg client "codex" \
  --arg client_version "$actual_version" \
  --arg cache_expectation "required" \
  --arg public_model "$NEW_API_PUBLIC_MODEL" \
  --arg experiment_id "$E2E_EXPERIMENT_ID" \
  --arg candidate_config_hash "$E2E_CANDIDATE_CONFIG_HASH" \
  --arg router_image "$E2E_ROUTER_IMAGE" \
  --arg router_config_hash "$E2E_ROUTER_CONFIG_HASH" \
  --arg router_threshold "$E2E_ROUTER_THRESHOLD" \
  --arg taxonomy_version "${E2E_TAXONOMY_VERSION:-coding-v1}" \
  --arg prompt_sha256 "$(shasum -a 256 "$prompt_file" | awk '{print $1}')" \
  --arg config_sha256 "$(shasum -a 256 "$script_dir/config.toml.template" | awk '{print $1}')" \
  --arg stable_prefix_generator "$stable_prefix_generator" \
  --arg stable_prefix_sha256 "$stable_prefix_sha256" \
  --arg session_id_sha256 "$session_id_sha256" \
  --argjson exit_code "$exit_code" \
  --argjson duration_seconds "$((finished - started))" \
  --argjson event_count "$event_count" \
  --argjson parse_ok "$parse_ok" \
  --argjson physical_model_leak "$physical_model_leak" \
  --argjson turns_requested "$turns" \
  --argjson turns_completed "$turns_completed" \
  --argjson resume_invocations "$resume_invocations" \
  --argjson session_id_observable "$session_id_observable" \
  --argjson session_continuity "$session_continuity" \
  --argjson turn_results "$turn_results" \
  --argjson stable_prefix_bytes "$stable_prefix_bytes" \
  '{status:$status,client:$client,client_version:$client_version,cache_expectation:$cache_expectation,public_model:$public_model,experiment_id:$experiment_id,candidate_config_hash:$candidate_config_hash,router_image:$router_image,router_config_hash:$router_config_hash,router_threshold:$router_threshold,taxonomy_version:$taxonomy_version,prompt_sha256:$prompt_sha256,config_sha256:$config_sha256,stable_prefix_bytes:$stable_prefix_bytes,stable_prefix_generator:$stable_prefix_generator,stable_prefix_sha256:$stable_prefix_sha256,session_id_sha256:$session_id_sha256,exit_code:$exit_code,duration_seconds:$duration_seconds,event_count:$event_count,parse_ok:$parse_ok,physical_model_leak:$physical_model_leak,turns_requested:$turns_requested,turns_completed:$turns_completed,resume_invocations:$resume_invocations,session_id_observable:$session_id_observable,session_continuity:$session_continuity,turn_results:$turn_results,request_id_observable:false,transcript_saved:false}')

if [[ -n "$result_file" ]]; then
  mkdir -p "$(dirname "$result_file")"
  (umask 077; printf '%s\n' "$summary" >"$result_file")
  chmod 600 "$result_file"
else
  printf '%s\n' "$summary"
fi
[[ "$status" == pass ]]
