#!/usr/bin/env bash
set -euo pipefail

client_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

bash -n "$client_dir/run.sh"
summary="$(NEW_API_PUBLIC_MODEL=newapi-auto $client_dir/run.sh --scenario parallel-read --output-format stream-json --dry-run)"

jq -e '
  .client == "claude-code" and
  .client_version == "2.1.220" and
  .scenario == "parallel-read" and
  .output_format == "stream-json" and
  .public_model == "newapi-auto" and
  .network_attempted == false and
  .transcript_saved == false
' <<<"$summary" >/dev/null

event_summary="$(jq -s -f "$client_dir/summarize.jq" "$client_dir/testdata/retry-events.jsonl")"
jq -e '
  .event_count == 4 and
  .assistant_event_count == 0 and
  .result_event == true and
  .result_is_error == true and
  .result_subtypes == ["error_during_execution"] and
  .turn_count == 0 and
  .api_retry_count == 2 and
  .api_retry_statuses == [503] and
  .api_retry_classes == ["service_unavailable"]
' <<<"$event_summary" >/dev/null

if NEW_API_PUBLIC_MODEL=newapi-auto "$client_dir/run.sh" --scenario unknown --dry-run >/dev/null 2>&1; then
  printf 'unknown scenario unexpectedly succeeded\n' >&2
  exit 1
fi

if NEW_API_PUBLIC_MODEL=newapi-auto CLAUDE_CODE_TIMEOUT_SECONDS=invalid "$client_dir/run.sh" --dry-run >/dev/null 2>&1; then
  printf 'invalid timeout unexpectedly succeeded\n' >&2
  exit 1
fi

fake_bin="$(mktemp -d "${TMPDIR:-/tmp}/claude-code-runner-test.XXXXXX")"
fake_result="$fake_bin/result.json"
cleanup() {
  rm -rf -- "$fake_bin"
}
trap cleanup EXIT INT TERM

cp "$client_dir/testdata/fake-claude.sh" "$fake_bin/claude"
chmod 700 "$fake_bin/claude"
PATH="$fake_bin:$PATH" \
  CLAUDE_CODE_BASE_URL="http://127.0.0.1:1" \
  CLAUDE_CODE_API_TOKEN="synthetic-test-token" \
  CLAUDE_CODE_TIMEOUT_SECONDS=5 \
  NEW_API_PUBLIC_MODEL="coding-auto-eval-deepseekv4-flash" \
  E2E_EXPERIMENT_ID="synthetic" \
  E2E_CANDIDATE_CONFIG_HASH="synthetic" \
  E2E_ROUTER_IMAGE="synthetic" \
  E2E_ROUTER_CONFIG_HASH="synthetic" \
  E2E_ROUTER_THRESHOLD="synthetic" \
  "$client_dir/run.sh" --scenario text --result "$fake_result"

jq -e '
  .status == "pass" and
  .public_model == "coding-auto-eval-deepseekv4-flash" and
  .physical_model_leak == false and
  .exit_code == 0 and
  .assistant_event_count == 1 and
  .result_event == true and
  .result_is_error == false and
  .result_subtypes == ["success"] and
  .turn_count == 1 and
  .api_retry_count == 0 and
  .transcript_saved == false
' "$fake_result" >/dev/null

if PATH="$fake_bin:$PATH" \
  CLAUDE_CODE_BASE_URL="http://127.0.0.1:1" \
  CLAUDE_CODE_API_TOKEN="synthetic-test-token" \
  CLAUDE_CODE_TIMEOUT_SECONDS=5 \
  NEW_API_PUBLIC_MODEL="coding-auto-eval-deepseekv4-flash" \
  FAKE_CLAUDE_ASSISTANT_EVENT='{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"routed to deepseek-v4-flash"}]},"session_id":"synthetic"}' \
  E2E_EXPERIMENT_ID="synthetic" \
  E2E_CANDIDATE_CONFIG_HASH="synthetic" \
  E2E_ROUTER_IMAGE="synthetic" \
  E2E_ROUTER_CONFIG_HASH="synthetic" \
  E2E_ROUTER_THRESHOLD="synthetic" \
  "$client_dir/run.sh" --scenario text --result "$fake_result"; then
  printf 'physical model leak unexpectedly succeeded\n' >&2
  exit 1
fi
jq -e '.status == "fail" and .physical_model_leak == true' "$fake_result" >/dev/null

if PATH="$fake_bin:$PATH" \
  CLAUDE_CODE_BASE_URL="http://127.0.0.1:1" \
  CLAUDE_CODE_API_TOKEN="synthetic-test-token" \
  CLAUDE_CODE_TIMEOUT_SECONDS=5 \
  NEW_API_PUBLIC_MODEL="coding-auto-eval-deepseekv4-flash" \
  FAKE_CLAUDE_RESULT_EVENT='{"type":"result","subtype":"success","is_error":true,"num_turns":1,"result":"API Error","session_id":"synthetic"}' \
  FAKE_CLAUDE_EXIT_CODE=1 \
  E2E_EXPERIMENT_ID="synthetic" \
  E2E_CANDIDATE_CONFIG_HASH="synthetic" \
  E2E_ROUTER_IMAGE="synthetic" \
  E2E_ROUTER_CONFIG_HASH="synthetic" \
  E2E_ROUTER_THRESHOLD="synthetic" \
  "$client_dir/run.sh" --scenario text --result "$fake_result"; then
  printf 'error result with success subtype unexpectedly succeeded\n' >&2
  exit 1
fi
jq -e '
  .status == "fail" and
  .exit_code == 1 and
  .result_subtypes == ["success"] and
  .result_is_error == true
' "$fake_result" >/dev/null

if CLAUDE_CODE_BASE_URL=http://remote.example.invalid \
  CLAUDE_CODE_API_TOKEN=offline-placeholder \
  NEW_API_PUBLIC_MODEL=newapi-auto \
  E2E_EXPERIMENT_ID=test \
  E2E_CANDIDATE_CONFIG_HASH=test \
  E2E_ROUTER_IMAGE=test \
  E2E_ROUTER_CONFIG_HASH=test \
  E2E_ROUTER_THRESHOLD=test \
  "$client_dir/run.sh" --scenario text >/dev/null 2>&1; then
  printf 'remote plain HTTP unexpectedly succeeded\n' >&2
  exit 1
fi

printf 'claude-code runner static checks passed\n'
