#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
client_dir=$(CDPATH= cd -- "$script_dir/.." && pwd)
test_root=$(mktemp -d "${TMPDIR:-/tmp}/new-api-opencode-runner-test.XXXXXX")
cleanup() {
  rm -rf -- "$test_root"
}
trap cleanup EXIT HUP INT TERM

run_client() {
  result=$1
  turns=$2
  trace=$3
  PATH="$script_dir/fake-bin:$PATH" \
    NEW_API_BASE_URL="http://127.0.0.1:3000/v1" \
    NEW_API_API_KEY="e2e-placeholder-not-a-secret" \
    NEW_API_PUBLIC_MODEL="coding-auto-eval-deepseekv4-flash" \
    FAKE_OPENCODE_EVENT="${FAKE_OPENCODE_EVENT:-}" \
    FAKE_OPENCODE_SESSION_DRIFT_AT="${FAKE_OPENCODE_SESSION_DRIFT_AT:-}" \
    FAKE_OPENCODE_TRACE_FILE="$trace" \
    E2E_EXPERIMENT_ID="offline-test" \
    E2E_CANDIDATE_CONFIG_HASH="sha256:candidate" \
    E2E_ROUTER_IMAGE="semantic-router@sha256:test" \
    E2E_ROUTER_CONFIG_HASH="sha256:router" \
    E2E_ROUTER_THRESHOLD="test-v1" \
    E2E_MODEL_CONTEXT_TOKENS="262144" \
    E2E_MODEL_MAX_OUTPUT_TOKENS="8192" \
    "$client_dir/run.sh" --turns "$turns" --result "$result"
}

run_client "$test_root/result-10.json" 10 "$test_root/trace-10"
jq -e '.status == "pass" and .client == "opencode" and .cache_expectation == "not_requested" and .public_model == "coding-auto-eval-deepseekv4-flash" and .stable_prefix_bytes == 8192 and .turns_requested == 10 and .turns_completed == 10 and .session_continuity == true and .context_check_passed == true and .physical_model_leak == false and .transcript_saved == false' "$test_root/result-10.json" >/dev/null
[ "$(wc -l <"$test_root/trace-10" | tr -d ' ')" -eq 10 ]
[ "$(sed -n '1p' "$test_root/trace-10")" = "new" ]
[ "$(sed -n '2p' "$test_root/trace-10")" = "session" ]

run_client "$test_root/result-50.json" 50 "$test_root/trace-50"
jq -e '.status == "pass" and .turns_requested == 50 and .turns_completed == 50 and .session_continuity == true and .context_check_passed == true' "$test_root/result-50.json" >/dev/null

run_client "$test_root/result-100.json" 100 "$test_root/trace-100"
jq -e '.status == "pass" and .turns_requested == 100 and .turns_completed == 100 and .session_continuity == true and .context_check_passed == true' "$test_root/result-100.json" >/dev/null

if FAKE_OPENCODE_EVENT='{"type":"text","part":{"text":"routed to deepseek-v4-flash"}}' \
  run_client "$test_root/leak-result.json" 10 "$test_root/trace-leak"; then
  echo "physical model leak unexpectedly succeeded" >&2
  exit 1
fi
jq -e '.status == "fail" and .physical_model_leak == true' "$test_root/leak-result.json" >/dev/null

if FAKE_OPENCODE_EVENT= FAKE_OPENCODE_SESSION_DRIFT_AT=3 \
  run_client "$test_root/drift-result.json" 10 "$test_root/trace-drift"; then
  echo "session drift unexpectedly succeeded" >&2
  exit 1
fi
jq -e '.status == "fail" and .session_continuity == false and .failure_reason == "session_id_changed"' "$test_root/drift-result.json" >/dev/null

if run_client "$test_root/invalid-result.json" 11 "$test_root/trace-invalid"; then
  echo "invalid turn count unexpectedly succeeded" >&2
  exit 1
fi

echo "opencode runner offline tests passed"
