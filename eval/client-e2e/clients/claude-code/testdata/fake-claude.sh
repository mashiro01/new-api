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

printf '%s\n' \
  '{"type":"system","subtype":"init","session_id":"synthetic"}' \
  '{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"synthetic"}]},"session_id":"synthetic"}' \
  '{"type":"result","subtype":"success","is_error":false,"num_turns":1,"result":"synthetic","session_id":"synthetic"}'
