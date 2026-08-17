#!/usr/bin/env bash
set -euo pipefail

if [[ "${1:-}" == "--version" ]]; then
  printf '2.1.220 (Claude Code)\n'
  exit 0
fi

[[ "${CLAUDE_CODE_USE_GATEWAY:-}" == "1" ]]
[[ "${ANTHROPIC_BASE_URL:-}" == "http://127.0.0.1:1" ]]
[[ "${ANTHROPIC_AUTH_TOKEN:-}" == "synthetic-test-token" ]]
[[ -z "${ANTHROPIC_API_KEY:-}" ]]
[[ -z "${CLAUDE_CODE_OAUTH_TOKEN:-}" ]]

assistant_event=${FAKE_CLAUDE_ASSISTANT_EVENT:-}
if [[ -z "$assistant_event" ]]; then
  assistant_event='{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"coding-auto-eval-deepseekv4-flash"}]},"session_id":"synthetic"}'
fi
result_event=${FAKE_CLAUDE_RESULT_EVENT:-}
if [[ -z "$result_event" ]]; then
  result_event='{"type":"result","subtype":"success","is_error":false,"num_turns":1,"result":"synthetic","session_id":"synthetic"}'
fi
printf '%s\n' \
  '{"type":"system","subtype":"init","session_id":"synthetic"}' \
  "$assistant_event" \
  "$result_event"

exit "${FAKE_CLAUDE_EXIT_CODE:-0}"
