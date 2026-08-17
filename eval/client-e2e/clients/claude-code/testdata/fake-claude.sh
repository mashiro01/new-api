#!/usr/bin/env bash
set -euo pipefail

if [[ "${1:-}" == "--version" ]]; then
  printf '2.1.220 (Claude Code)\n'
  exit 0
fi

if [[ -n "${FAKE_CLAUDE_INVOCATION_LOG:-}" ]]; then
  printf '%q ' "$@" >>"$FAKE_CLAUDE_INVOCATION_LOG"
  printf '\n' >>"$FAKE_CLAUDE_INVOCATION_LOG"
fi

[[ "${CLAUDE_CODE_USE_GATEWAY:-}" == "1" ]]
[[ "${ANTHROPIC_BASE_URL:-}" == "http://127.0.0.1:1" ]]
[[ "${ANTHROPIC_AUTH_TOKEN:-}" == "synthetic-test-token" ]]
[[ "${ANTHROPIC_CUSTOM_HEADERS:-}" == "X-New-API-Eval-Experiment-Id: ${E2E_EXPERIMENT_ID:?E2E_EXPERIMENT_ID is required}" ]]
[[ -z "${ANTHROPIC_API_KEY:-}" ]]
[[ -z "${CLAUDE_CODE_OAUTH_TOKEN:-}" ]]

session_id="synthetic"
session_state="${CLAUDE_CONFIG_DIR:?CLAUDE_CONFIG_DIR is required}/fake-session-id"
turn_state="$CLAUDE_CONFIG_DIR/fake-turn-count"
for ((index=1; index <= $#; index++)); do
  argument="${!index}"
  case "$argument" in
    --session-id)
      next=$((index + 1))
      session_id="${!next}"
      printf '%s\n' "$session_id" >"$session_state"
      ;;
    --resume)
      next=$((index + 1))
      session_id="${!next}"
      [[ -f "$session_state" && "$(<"$session_state")" == "$session_id" ]]
      ;;
    --continue)
      [[ -f "$session_state" ]]
      session_id="$(<"$session_state")"
      ;;
  esac
done

turn=1
if [[ -f "$turn_state" ]]; then
  turn=$(( $(<"$turn_state") + 1 ))
fi
printf '%s\n' "$turn" >"$turn_state"

if [[ -n "${FAKE_CLAUDE_STDIN_METRICS_LOG:-}" ]]; then
  stdin_payload="$CLAUDE_CONFIG_DIR/fake-stdin-$turn"
  command tee "$stdin_payload" >/dev/null
  stdin_bytes="$(wc -c <"$stdin_payload" | tr -d ' ')"
  stdin_sha256="$(shasum -a 256 "$stdin_payload" | awk '{print $1}')"
  printf '%s %s %s\n' "$turn" "$stdin_bytes" "$stdin_sha256" >>"$FAKE_CLAUDE_STDIN_METRICS_LOG"
  rm -f -- "$stdin_payload"
else
  command cat >/dev/null
fi

assistant_event=${FAKE_CLAUDE_ASSISTANT_EVENT:-}
if [[ -z "$assistant_event" ]]; then
  assistant_event="{\"type\":\"assistant\",\"message\":{\"role\":\"assistant\",\"content\":[{\"type\":\"text\",\"text\":\"coding-auto-eval-deepseekv4-flash\"}]},\"session_id\":\"$session_id\"}"
fi
result_event=${FAKE_CLAUDE_RESULT_EVENT:-}
if [[ -z "$result_event" ]]; then
  result_event="{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"num_turns\":$turn,\"result\":\"synthetic\",\"session_id\":\"$session_id\"}"
fi
printf '%s\n' \
  "{\"type\":\"system\",\"subtype\":\"init\",\"session_id\":\"$session_id\"}" \
  "$assistant_event" \
  "$result_event"

exit "${FAKE_CLAUDE_EXIT_CODE:-0}"
