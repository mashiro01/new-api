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

jq -e '.status == "pass" and .client == "codex" and .client_version == "0.147.0" and .public_model == "coding-auto-eval-deepseekv4-flash" and .physical_model_leak == false and .stable_prefix_bytes == 0 and .stable_prefix_generator == "" and .stable_prefix_sha256 == "" and .transcript_saved == false' "$test_root/result.json" >/dev/null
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

for turns in 10 50 100; do
  PATH="$script_dir/fake-bin:$PATH" \
  NEW_API_BASE_URL="http://127.0.0.1:3000/v1" \
  NEW_API_API_KEY="e2e-placeholder-not-a-secret" \
  NEW_API_PUBLIC_MODEL="coding-auto-eval-deepseekv4-flash" \
  E2E_EXPERIMENT_ID="offline-long-test" \
  E2E_CANDIDATE_CONFIG_HASH="sha256:candidate" \
  E2E_ROUTER_IMAGE="semantic-router@sha256:test" \
  E2E_ROUTER_CONFIG_HASH="sha256:router" \
  E2E_ROUTER_THRESHOLD="test-v1" \
  "$client_dir/run.sh" \
    --fixture "$test_root/fixture" \
    --prompt-file "$test_root/prompt.txt" \
    --turns "$turns" \
    --result "$test_root/long-$turns.json"

  jq -e --argjson turns "$turns" '
    .status == "pass" and
    .cache_expectation == "required" and
    .turns_requested == $turns and
    .turns_completed == $turns and
    .resume_invocations == ($turns - 1) and
    .session_id_observable == true and
    .session_continuity == true and
    .stable_prefix_bytes == 8192 and
    .stable_prefix_generator == "codex-gate-c-prefix-v1" and
    (.stable_prefix_sha256 | length) == 64 and
    (.session_id_sha256 | length) == 64 and
    (.turn_results | length) == $turns and
    ([.turn_results[] | select(.turn > 1 and (.resumed != true or .session_match != true))] | length) == 0 and
    .transcript_saved == false
  ' "$test_root/long-$turns.json" >/dev/null
  ! grep -Fq 'fixture-ok' "$test_root/long-$turns.json"
  ! grep -Fq '019a1234-5678-7000-8000-000000000001' "$test_root/long-$turns.json"
  ! grep -Fq 'new-api Gate C stable cache prefix' "$test_root/long-$turns.json"
done

if PATH="$script_dir/fake-bin:$PATH" \
  NEW_API_BASE_URL="http://127.0.0.1:3000/v1" \
  NEW_API_API_KEY="e2e-placeholder-not-a-secret" \
  NEW_API_PUBLIC_MODEL="coding-auto-eval-deepseekv4-flash" \
  FAKE_CODEX_CHANGE_SESSION_AT_TURN=3 \
  E2E_EXPERIMENT_ID="offline-continuity-failure" \
  E2E_CANDIDATE_CONFIG_HASH="sha256:candidate" \
  E2E_ROUTER_IMAGE="semantic-router@sha256:test" \
  E2E_ROUTER_CONFIG_HASH="sha256:router" \
  E2E_ROUTER_THRESHOLD="test-v1" \
  "$client_dir/run.sh" \
    --fixture "$test_root/fixture" \
    --prompt-file "$test_root/prompt.txt" \
    --turns 10 \
    --result "$test_root/continuity-failure.json"; then
  echo "changed session id unexpectedly succeeded" >&2
  exit 1
fi
jq -e '
  .status == "fail" and
  .turns_completed == 2 and
  .resume_invocations == 2 and
  .session_continuity == false and
  .turn_results[-1].turn == 3 and
  .turn_results[-1].session_match == false
' "$test_root/continuity-failure.json" >/dev/null

if PATH="$script_dir/fake-bin:$PATH" \
  NEW_API_BASE_URL="http://127.0.0.1:3000/v1" \
  NEW_API_API_KEY="e2e-placeholder-not-a-secret" \
  NEW_API_PUBLIC_MODEL="coding-auto-eval-deepseekv4-flash" \
  FAKE_CODEX_FAIL_AT_TURN=3 \
  E2E_EXPERIMENT_ID="offline-turn-failure" \
  E2E_CANDIDATE_CONFIG_HASH="sha256:candidate" \
  E2E_ROUTER_IMAGE="semantic-router@sha256:test" \
  E2E_ROUTER_CONFIG_HASH="sha256:router" \
  E2E_ROUTER_THRESHOLD="test-v1" \
  "$client_dir/run.sh" \
    --fixture "$test_root/fixture" \
    --prompt-file "$test_root/prompt.txt" \
    --turns 10 \
    --result "$test_root/turn-failure.json"; then
  echo "failed resumed turn unexpectedly succeeded" >&2
  exit 1
fi
jq -e '
  .status == "fail" and
  .exit_code == 42 and
  .turns_completed == 2 and
  .resume_invocations == 2 and
  .session_continuity == true and
  .turn_results[-1].turn == 3 and
  .turn_results[-1].exit_code == 42
' "$test_root/turn-failure.json" >/dev/null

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
