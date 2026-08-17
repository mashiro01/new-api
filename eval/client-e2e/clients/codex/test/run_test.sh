#!/usr/bin/env bash
set -euo pipefail

script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
client_dir=$(cd "$script_dir/.." && pwd)
test_root=$(mktemp -d "${TMPDIR:-/tmp}/new-api-codex-runner-test.XXXXXX")
cleanup() {
  rm -rf -- "$test_root"
}
trap cleanup EXIT INT TERM

mkdir -p "$test_root/fixture"
printf '%s\n' 'fixture-value' >"$test_root/fixture/value.txt"
printf '%s\n' 'Return the fixture value.' >"$test_root/prompt.txt"

PATH="$script_dir/fake-bin:$PATH" \
NEW_API_BASE_URL="http://127.0.0.1:3000/v1" \
NEW_API_API_KEY="e2e-placeholder-not-a-secret" \
NEW_API_PUBLIC_MODEL="coding-auto-eval-deepseekv4-flash" \
E2E_EXPERIMENT_ID="offline-test" \
E2E_CANDIDATE_CONFIG_HASH="sha256:candidate" \
E2E_ROUTER_IMAGE="semantic-router@sha256:test" \
E2E_ROUTER_CONFIG_HASH="sha256:router" \
E2E_ROUTER_THRESHOLD="test-v1" \
"$client_dir/run.sh" \
  --fixture "$test_root/fixture" \
  --prompt-file "$test_root/prompt.txt" \
  --result "$test_root/result.json"

jq -e '.status == "pass" and .client == "codex" and .client_version == "0.147.0" and .public_model == "coding-auto-eval-deepseekv4-flash" and .physical_model_leak == false and .transcript_saved == false' "$test_root/result.json" >/dev/null
! grep -Fq 'fixture-ok' "$test_root/result.json"
[[ ! -e "$test_root/fixture/.git" ]]

if PATH="$script_dir/fake-bin:$PATH" \
  NEW_API_BASE_URL="http://127.0.0.1:3000/v1" \
  NEW_API_API_KEY="e2e-placeholder-not-a-secret" \
  NEW_API_PUBLIC_MODEL="coding-auto-eval-deepseekv4-flash" \
  FAKE_CODEX_EVENT='{"type":"item.completed","item":{"type":"agent_message","text":"routed to deepseek-v4-flash"}}' \
  E2E_EXPERIMENT_ID="offline-test" \
  E2E_CANDIDATE_CONFIG_HASH="sha256:candidate" \
  E2E_ROUTER_IMAGE="semantic-router@sha256:test" \
  E2E_ROUTER_CONFIG_HASH="sha256:router" \
  E2E_ROUTER_THRESHOLD="test-v1" \
  "$client_dir/run.sh" \
    --fixture "$test_root/fixture" \
    --prompt-file "$test_root/prompt.txt" \
    --result "$test_root/leak-result.json"; then
  echo "physical model leak unexpectedly succeeded" >&2
  exit 1
fi
jq -e '.status == "fail" and .physical_model_leak == true' "$test_root/leak-result.json" >/dev/null

if PATH="$script_dir/fake-bin:$PATH" \
  NEW_API_BASE_URL="http://remote.example.invalid/v1" \
  NEW_API_API_KEY="e2e-placeholder-not-a-secret" \
  NEW_API_PUBLIC_MODEL="newapi-auto" \
  E2E_EXPERIMENT_ID="offline-test" \
  E2E_CANDIDATE_CONFIG_HASH="sha256:candidate" \
  E2E_ROUTER_IMAGE="semantic-router@sha256:test" \
  E2E_ROUTER_CONFIG_HASH="sha256:router" \
  E2E_ROUTER_THRESHOLD="test-v1" \
  "$client_dir/run.sh" \
    --fixture "$test_root/fixture" \
    --prompt-file "$test_root/prompt.txt" >/dev/null 2>&1; then
  echo "remote plain HTTP should have been rejected" >&2
  exit 1
fi

echo "codex runner offline tests passed"
