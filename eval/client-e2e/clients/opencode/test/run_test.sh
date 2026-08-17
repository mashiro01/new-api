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
  PATH="$script_dir/fake-bin:$PATH" \
    NEW_API_BASE_URL="http://127.0.0.1:3000/v1" \
    NEW_API_API_KEY="e2e-placeholder-not-a-secret" \
    NEW_API_PUBLIC_MODEL="coding-auto-eval-deepseekv4-flash" \
    FAKE_OPENCODE_EVENT="${FAKE_OPENCODE_EVENT:-}" \
    E2E_EXPERIMENT_ID="offline-test" \
    E2E_CANDIDATE_CONFIG_HASH="sha256:candidate" \
    E2E_ROUTER_IMAGE="semantic-router@sha256:test" \
    E2E_ROUTER_CONFIG_HASH="sha256:router" \
    E2E_ROUTER_THRESHOLD="test-v1" \
    E2E_MODEL_CONTEXT_TOKENS="262144" \
    E2E_MODEL_MAX_OUTPUT_TOKENS="8192" \
    "$client_dir/run.sh" --result "$1"
}

run_client "$test_root/result.json"
jq -e '.status == "pass" and .client == "opencode" and .public_model == "coding-auto-eval-deepseekv4-flash" and .physical_model_leak == false' "$test_root/result.json" >/dev/null

if FAKE_OPENCODE_EVENT='{"type":"text","part":{"text":"routed to deepseek-v4-flash"}}' \
  run_client "$test_root/leak-result.json"; then
  echo "physical model leak unexpectedly succeeded" >&2
  exit 1
fi
jq -e '.status == "fail" and .physical_model_leak == true' "$test_root/leak-result.json" >/dev/null

echo "opencode runner offline tests passed"
