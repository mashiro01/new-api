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
single_stdin_log="$fake_bin/single-stdin-metrics"
prompt_bytes="$(wc -c <"$client_dir/prompts/text.txt" | tr -d ' ')"
prompt_sha256="$(shasum -a 256 "$client_dir/prompts/text.txt" | awk '{print $1}')"
separator_bytes="$(printf '\n\n--- CURRENT TURN ---\n' | wc -c | tr -d ' ')"

assert_cache_workload() {
  local result=$1
  local stdin_log=$2
  local expected_turns=$3
  local expected_first_bytes=$((8192 + separator_bytes + prompt_bytes))

  jq -e '
    .cache_expectation == "required" and
    .cache_workload_prefix_bytes == 8192 and
    .cache_workload_generator == "gate-c-cache-prefix-v1" and
    (.cache_workload_prefix_sha256 | length) == 64
  ' "$result" >/dev/null
  awk -v turns="$expected_turns" \
      -v first_bytes="$expected_first_bytes" \
      -v later_bytes="$prompt_bytes" \
      -v later_sha="$prompt_sha256" '
    NR == 1 && ($1 != 1 || $2 != first_bytes) { exit 1 }
    NR > 1 && ($1 != NR || $2 != later_bytes || $3 != later_sha) { exit 1 }
    END { if (NR != turns) exit 1 }
  ' "$stdin_log"
}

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
  CLAUDE_CODE_THINKING_MODE=disabled \
  NEW_API_PUBLIC_MODEL="coding-auto-eval-deepseekv4-flash" \
  FAKE_CLAUDE_STDIN_METRICS_LOG="$single_stdin_log" \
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
  .cache_expectation == null and
  .cache_workload_prefix_bytes == 0 and
  .cache_workload_generator == null and
  .cache_workload_prefix_sha256 == null and
  .transcript_saved == false
' "$fake_result" >/dev/null
awk -v bytes="$prompt_bytes" -v sha="$prompt_sha256" '
  NR == 1 && $1 == 1 && $2 == bytes && $3 == sha { matched = 1 }
  END { exit !(NR == 1 && matched) }
' "$single_stdin_log"

if PATH="$fake_bin:$PATH" \
  CLAUDE_CODE_BASE_URL="http://127.0.0.1:1" \
  CLAUDE_CODE_API_TOKEN="synthetic-test-token" \
  CLAUDE_CODE_TIMEOUT_SECONDS=5 \
  CLAUDE_CODE_THINKING_MODE=disabled \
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
  CLAUDE_CODE_THINKING_MODE=disabled \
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

resume_result="$fake_bin/resume-result.json"
resume_log="$fake_bin/resume-args"
resume_stdin_log="$fake_bin/resume-stdin-metrics"
PATH="$fake_bin:$PATH" \
  CLAUDE_CODE_BASE_URL="http://127.0.0.1:1" \
  CLAUDE_CODE_API_TOKEN="synthetic-test-token" \
  CLAUDE_CODE_TIMEOUT_SECONDS=5 \
  CLAUDE_CODE_THINKING_MODE=disabled \
  NEW_API_PUBLIC_MODEL="coding-auto-eval-deepseekv4-flash" \
  FAKE_CLAUDE_INVOCATION_LOG="$resume_log" \
  FAKE_CLAUDE_STDIN_METRICS_LOG="$resume_stdin_log" \
  E2E_EXPERIMENT_ID="synthetic-resume" \
  E2E_CANDIDATE_CONFIG_HASH="synthetic" \
  E2E_ROUTER_IMAGE="synthetic" \
  E2E_ROUTER_CONFIG_HASH="synthetic" \
  E2E_ROUTER_THRESHOLD="synthetic" \
  "$client_dir/run.sh" --scenario text --turns 10 --session-mode resume --result "$resume_result"

jq -e '
  .status == "pass" and
  .requested_turns == 10 and
  .completed_turns == 10 and
  .session_mode == "resume" and
  .same_session == true and
  .session_id_count == 1 and
  .transcript_saved == false and
  (has("session_id") | not)
' "$resume_result" >/dev/null
[[ "$(wc -l <"$resume_log" | tr -d ' ')" == 10 ]]
[[ "$(grep -c -- '--session-id' "$resume_log")" == 1 ]]
[[ "$(grep -c -- '--resume' "$resume_log")" == 9 ]]
assert_cache_workload "$resume_result" "$resume_stdin_log" 10

continue_result="$fake_bin/continue-result.json"
continue_log="$fake_bin/continue-args"
continue_stdin_log="$fake_bin/continue-stdin-metrics"
PATH="$fake_bin:$PATH" \
  CLAUDE_CODE_BASE_URL="http://127.0.0.1:1" \
  CLAUDE_CODE_API_TOKEN="synthetic-test-token" \
  CLAUDE_CODE_TIMEOUT_SECONDS=5 \
  CLAUDE_CODE_THINKING_MODE=disabled \
  NEW_API_PUBLIC_MODEL="coding-auto-eval-deepseekv4-flash" \
  FAKE_CLAUDE_INVOCATION_LOG="$continue_log" \
  FAKE_CLAUDE_STDIN_METRICS_LOG="$continue_stdin_log" \
  E2E_EXPERIMENT_ID="synthetic-continue" \
  E2E_CANDIDATE_CONFIG_HASH="synthetic" \
  E2E_ROUTER_IMAGE="synthetic" \
  E2E_ROUTER_CONFIG_HASH="synthetic" \
  E2E_ROUTER_THRESHOLD="synthetic" \
  "$client_dir/run.sh" --scenario text --turns 10 --session-mode continue --result "$continue_result"

jq -e '
  .status == "pass" and
  .requested_turns == 10 and
  .completed_turns == 10 and
  .session_mode == "continue" and
  .same_session == true and
  .session_id_count == 1
' "$continue_result" >/dev/null
[[ "$(grep -c -- '--session-id' "$continue_log")" == 1 ]]
[[ "$(grep -c -- '--continue' "$continue_log")" == 9 ]]
assert_cache_workload "$continue_result" "$continue_stdin_log" 10

blocked_result="$fake_bin/blocked-result.json"
blocked_log="$fake_bin/blocked-args"
if PATH="$fake_bin:$PATH" \
  CLAUDE_CODE_BASE_URL="http://127.0.0.1:1" \
  CLAUDE_CODE_API_TOKEN="synthetic-test-token" \
  CLAUDE_CODE_TIMEOUT_SECONDS=5 \
  NEW_API_PUBLIC_MODEL="coding-auto-eval-deepseekv4-flash" \
  FAKE_CLAUDE_INVOCATION_LOG="$blocked_log" \
  E2E_EXPERIMENT_ID="synthetic-blocked" \
  E2E_CANDIDATE_CONFIG_HASH="synthetic" \
  E2E_ROUTER_IMAGE="synthetic" \
  E2E_ROUTER_CONFIG_HASH="synthetic" \
  E2E_ROUTER_THRESHOLD="synthetic" \
  "$client_dir/run.sh" --scenario text --turns 10 --session-mode resume --result "$blocked_result"; then
  printf 'DeepSeek long session without disabled thinking unexpectedly succeeded\n' >&2
  exit 1
fi
jq -e '.status == "blocked" and .block_reason == "deepseek_requires_disabled_thinking" and .network_attempted == false' "$blocked_result" >/dev/null
[[ ! -e "$blocked_log" ]]

for supported_turns in 50 100; do
  scale_result="$fake_bin/scale-${supported_turns}.json"
  scale_stdin_log="$fake_bin/scale-${supported_turns}-stdin-metrics"
  PATH="$fake_bin:$PATH" \
    CLAUDE_CODE_BASE_URL="http://127.0.0.1:1" \
    CLAUDE_CODE_API_TOKEN="synthetic-test-token" \
    CLAUDE_CODE_TIMEOUT_SECONDS=5 \
    CLAUDE_CODE_THINKING_MODE=disabled \
    NEW_API_PUBLIC_MODEL="coding-auto-eval-deepseekv4-flash" \
    FAKE_CLAUDE_STDIN_METRICS_LOG="$scale_stdin_log" \
    E2E_EXPERIMENT_ID="synthetic-scale-${supported_turns}" \
    E2E_CANDIDATE_CONFIG_HASH="synthetic" \
    E2E_ROUTER_IMAGE="synthetic" \
    E2E_ROUTER_CONFIG_HASH="synthetic" \
    E2E_ROUTER_THRESHOLD="synthetic" \
    "$client_dir/run.sh" --scenario text --turns "$supported_turns" --session-mode resume --result "$scale_result"
  jq -e --argjson turns "$supported_turns" '
    .status == "pass" and
    .requested_turns == $turns and
    .completed_turns == $turns and
    .result_event_count == $turns and
    .same_session == true
  ' "$scale_result" >/dev/null
  assert_cache_workload "$scale_result" "$scale_stdin_log" "$supported_turns"
done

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
