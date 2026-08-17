#!/usr/bin/env bash
set -euo pipefail

client_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
scenario="text"
output_format="stream-json"
result_file=""
dry_run=false
turns=1
session_mode="resume"
thinking_mode="${CLAUDE_CODE_THINKING_MODE:-auto}"
long_prefix_bytes="${CLAUDE_CODE_LONG_PREFIX_BYTES:-8192}"
long_prefix_generator="gate-c-cache-prefix-v1"

usage() {
  printf '%s\n' \
    "Usage: $0 [--scenario text|read-search|parallel-read|edit|command]" \
    "          [--output-format text|stream-json] [--turns 1|10|50|100]" \
    "          [--session-mode resume|continue] [--thinking-mode auto|disabled]" \
    "          [--result FILE] [--dry-run]" \
    "" \
    "Required for a live run:" \
    "  CLAUDE_CODE_BASE_URL   Anthropic-compatible gateway base URL" \
    "  CLAUDE_CODE_API_TOKEN  Dedicated low-quota test token" \
    "  NEW_API_PUBLIC_MODEL   Public Auto model under test"
}

while (($#)); do
  case "$1" in
    --scenario)
      scenario="${2:?missing value for --scenario}"
      shift 2
      ;;
    --output-format)
      output_format="${2:?missing value for --output-format}"
      shift 2
      ;;
    --result)
      result_file="${2:?missing value for --result}"
      shift 2
      ;;
    --turns)
      turns="${2:?missing value for --turns}"
      shift 2
      ;;
    --session-mode)
      session_mode="${2:?missing value for --session-mode}"
      shift 2
      ;;
    --thinking-mode)
      thinking_mode="${2:?missing value for --thinking-mode}"
      shift 2
      ;;
    --dry-run)
      dry_run=true
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'unknown argument: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

case "$output_format" in
  text|stream-json) ;;
  *)
    printf 'unsupported output format: %s\n' "$output_format" >&2
    exit 2
    ;;
esac

case "$turns" in
  1|10|50|100) ;;
  *)
    printf 'unsupported turn count: %s (allowed: 1, 10, 50, 100)\n' "$turns" >&2
    exit 2
    ;;
esac

case "$session_mode" in
  resume|continue) ;;
  *)
    printf 'unsupported session mode: %s\n' "$session_mode" >&2
    exit 2
    ;;
esac

case "$thinking_mode" in
  auto|disabled) ;;
  *)
    printf 'unsupported thinking mode: %s\n' "$thinking_mode" >&2
    exit 2
    ;;
esac

if ((turns > 1)) && [[ "$output_format" != "stream-json" ]]; then
  printf 'long sessions require --output-format stream-json\n' >&2
  exit 2
fi

cache_workload_prefix_bytes=0
cache_workload_generator=""
cache_expectation=""
if ((turns > 1)); then
  if [[ ! "$long_prefix_bytes" =~ ^[1-9][0-9]*$ ]] || ((long_prefix_bytes > 1048576)); then
    printf 'CLAUDE_CODE_LONG_PREFIX_BYTES must be an integer between 1 and 1048576\n' >&2
    exit 2
  fi
  cache_workload_prefix_bytes="$long_prefix_bytes"
  cache_workload_generator="$long_prefix_generator"
  cache_expectation="required"
fi

case "$scenario" in
  text)
    prompt_file="$client_dir/prompts/text.txt"
    tools=""
    allowed_tools=()
    ;;
  read-search)
    prompt_file="$client_dir/prompts/read-search.txt"
    tools="Read,Grep,Glob"
    allowed_tools=(--allowedTools "Read,Grep,Glob")
    ;;
  parallel-read)
    prompt_file="$client_dir/prompts/parallel-read.txt"
    tools="Read,Grep,Glob"
    allowed_tools=(--allowedTools "Read,Grep,Glob")
    ;;
  edit)
    prompt_file="$client_dir/prompts/edit.txt"
    tools="Read,Grep,Glob,Edit"
    allowed_tools=(--allowedTools "Read,Grep,Glob,Edit")
    ;;
  command)
    prompt_file="$client_dir/prompts/command.txt"
    tools="Read,Bash"
    allowed_tools=(--allowedTools "Read,Bash(go test ./...)")
    ;;
  *)
    printf 'unsupported scenario: %s\n' "$scenario" >&2
    exit 2
    ;;
esac

for command_name in claude jq git perl uuidgen; do
  if ! command -v "$command_name" >/dev/null 2>&1; then
    printf 'required command not found: %s\n' "$command_name" >&2
    exit 2
  fi
done

client_version="$(claude --version | awk '{print $1}')"
expected_version="${CLAUDE_CODE_EXPECTED_VERSION:-2.1.220}"
if [[ "$client_version" != "$expected_version" ]]; then
  printf 'Claude Code version mismatch: got %s, want %s\n' "$client_version" "$expected_version" >&2
  exit 2
fi

timeout_seconds="${CLAUDE_CODE_TIMEOUT_SECONDS:-90}"
if [[ ! "$timeout_seconds" =~ ^[1-9][0-9]*$ ]]; then
  printf 'CLAUDE_CODE_TIMEOUT_SECONDS must be a positive integer\n' >&2
  exit 2
fi

: "${NEW_API_PUBLIC_MODEL:?NEW_API_PUBLIC_MODEL is required}"
if [[ ! "$NEW_API_PUBLIC_MODEL" =~ ^[A-Za-z0-9._:/-]+$ ]]; then
  printf 'NEW_API_PUBLIC_MODEL contains unsupported characters\n' >&2
  exit 2
fi

if [[ "$dry_run" == true ]]; then
  jq -n \
    --arg client "claude-code" \
    --arg version "$client_version" \
    --arg scenario "$scenario" \
    --arg output_format "$output_format" \
    --arg model "$NEW_API_PUBLIC_MODEL" \
    --arg session_mode "$session_mode" \
    --arg thinking_mode "$thinking_mode" \
    --arg cache_expectation "$cache_expectation" \
    --arg cache_workload_generator "$cache_workload_generator" \
    --argjson requested_turns "$turns" \
    --argjson cache_workload_prefix_bytes "$cache_workload_prefix_bytes" \
    '{client: $client, client_version: $version, scenario: $scenario, output_format: $output_format, public_model: $model, requested_turns: $requested_turns, session_mode: $session_mode, thinking_mode: $thinking_mode, builtins_mode: "disabled", cache_expectation: (if $cache_expectation == "" then null else $cache_expectation end), cache_workload_prefix_bytes: $cache_workload_prefix_bytes, cache_workload_generator: (if $cache_workload_generator == "" then null else $cache_workload_generator end), cache_workload_prefix_sha256: null, network_attempted: false, transcript_saved: false}'
  exit 0
fi

: "${CLAUDE_CODE_BASE_URL:?CLAUDE_CODE_BASE_URL is required}"
: "${CLAUDE_CODE_API_TOKEN:?CLAUDE_CODE_API_TOKEN is required}"
: "${E2E_EXPERIMENT_ID:?E2E_EXPERIMENT_ID is required}"
: "${E2E_CANDIDATE_CONFIG_HASH:?E2E_CANDIDATE_CONFIG_HASH is required}"
: "${E2E_ROUTER_IMAGE:?E2E_ROUTER_IMAGE is required}"
: "${E2E_ROUTER_CONFIG_HASH:?E2E_ROUTER_CONFIG_HASH is required}"
: "${E2E_ROUTER_THRESHOLD:?E2E_ROUTER_THRESHOLD is required}"

if [[ ! "$CLAUDE_CODE_BASE_URL" =~ ^https://[A-Za-z0-9._:/-]+$ ]] &&
   [[ ! "$CLAUDE_CODE_BASE_URL" =~ ^http://(127\.0\.0\.1|localhost|\[::1\])(:[0-9]+)?(/[A-Za-z0-9._/-]*)?$ ]]; then
  printf 'CLAUDE_CODE_BASE_URL must be HTTPS, or HTTP on a loopback host, with no credentials, query or fragment\n' >&2
  exit 2
fi

if [[ "$CLAUDE_CODE_API_TOKEN" == *PLACEHOLDER* || "$CLAUDE_CODE_API_TOKEN" == *replace-me* ]]; then
  printf 'refusing placeholder CLAUDE_CODE_API_TOKEN\n' >&2
  exit 2
fi

if [[ "$NEW_API_PUBLIC_MODEL" =~ [Dd]eep[Ss]eek ]] && [[ "$thinking_mode" != "disabled" ]]; then
  blocked_summary="$(jq -n \
    --arg client_version "$client_version" \
    --arg scenario "$scenario" \
    --arg public_model "$NEW_API_PUBLIC_MODEL" \
    --arg experiment_id "$E2E_EXPERIMENT_ID" \
    --arg session_mode "$session_mode" \
    --arg cache_expectation "$cache_expectation" \
    --arg cache_workload_generator "$cache_workload_generator" \
    --argjson requested_turns "$turns" \
    --argjson cache_workload_prefix_bytes "$cache_workload_prefix_bytes" \
    '{
      status: "blocked",
      block_reason: "deepseek_requires_disabled_thinking",
      client: "claude-code",
      client_version: $client_version,
      scenario: $scenario,
      public_model: $public_model,
      experiment_id: $experiment_id,
      requested_turns: $requested_turns,
      completed_turns: 0,
      session_mode: $session_mode,
      thinking_mode: "auto",
      builtins_mode: "disabled",
      cache_expectation: (if $cache_expectation == "" then null else $cache_expectation end),
      cache_workload_prefix_bytes: $cache_workload_prefix_bytes,
      cache_workload_generator: (if $cache_workload_generator == "" then null else $cache_workload_generator end),
      cache_workload_prefix_sha256: null,
      network_attempted: false,
      request_id_observable: false,
      transcript_saved: false
    }')"
  if [[ -n "$result_file" ]]; then
    mkdir -p "$(dirname "$result_file")"
    (umask 077; printf '%s\n' "$blocked_summary" >"$result_file")
    chmod 600 "$result_file"
  else
    printf '%s\n' "$blocked_summary"
  fi
  exit 1
fi

run_dir="$(mktemp -d "${TMPDIR:-/tmp}/new-api-claude-e2e.XXXXXX")"
raw_output="$run_dir/client-output"
raw_error="$run_dir/client-error"
fixture_dir="$run_dir/fixture"
claude_config_dir="$run_dir/claude-config"
first_turn_prompt="$prompt_file"
cache_workload_prefix_sha256=""
cleanup() {
  rm -rf -- "$run_dir"
}
trap cleanup EXIT INT TERM

cp -R "$client_dir/fixture" "$fixture_dir"
mkdir -m 700 "$claude_config_dir"
git -C "$fixture_dir" init -q
git -C "$fixture_dir" add .

if ((turns > 1)); then
  long_prefix_file="$run_dir/cache-workload-prefix"
  first_turn_prompt="$run_dir/first-turn-prompt"
  perl -e '
    use strict;
    use warnings;
    my $size = shift;
    my $experiment = shift;
    my $output = "";
    for (my $record = 0; length($output) < $size; $record++) {
      $output .= sprintf(
        "gate-c-cache-prefix-v1 experiment %s record %06d: deterministic synthetic context for canonical session continuity and virtual cache validation.\\n",
        $experiment, $record,
      );
    }
    print substr($output, 0, $size);
  ' "$cache_workload_prefix_bytes" "$E2E_EXPERIMENT_ID" >"$long_prefix_file"
  if [[ "$(wc -c <"$long_prefix_file" | tr -d ' ')" != "$cache_workload_prefix_bytes" ]]; then
    printf 'failed to generate the requested stable cache workload prefix\n' >&2
    exit 1
  fi
  cache_workload_prefix_sha256="$(shasum -a 256 "$long_prefix_file" | awk '{print $1}')"
  perl -e '
    use strict;
    use warnings;
    for my $path (@ARGV) {
      open my $input, "<", $path or die "open: $!";
      binmode $input;
      while (read $input, my $chunk, 65536) {
        print $chunk;
      }
      close $input or die "close: $!";
      print "\n\n--- CURRENT TURN ---\n" if $path eq $ARGV[0];
    }
  ' "$long_prefix_file" "$prompt_file" >"$first_turn_prompt"
fi

start_epoch="$(date +%s)"
: >"$raw_output"
: >"$raw_error"
set +e
(
  cd "$fixture_dir"
  unset ANTHROPIC_API_KEY CLAUDE_CODE_OAUTH_TOKEN AWS_BEARER_TOKEN_BEDROCK MAX_THINKING_TOKENS
  export CLAUDE_CODE_USE_GATEWAY=1
  export CLAUDE_CONFIG_DIR="$claude_config_dir"
  export ANTHROPIC_BASE_URL="$CLAUDE_CODE_BASE_URL"
  export ANTHROPIC_AUTH_TOKEN="$CLAUDE_CODE_API_TOKEN"
  export ANTHROPIC_CUSTOM_HEADERS="X-New-API-Eval-Experiment-Id: $E2E_EXPERIMENT_ID"
  if [[ "$thinking_mode" == "disabled" ]]; then
    export MAX_THINKING_TOKENS=0
  fi
  claude_args=(--bare --print \
    --model "$NEW_API_PUBLIC_MODEL" \
    --output-format "$output_format" \
    --verbose \
    --permission-mode dontAsk \
    --strict-mcp-config \
    --mcp-config '{"mcpServers":{}}' \
    --settings "$client_dir/settings.template.json" \
    --max-budget-usd "${CLAUDE_CODE_MAX_BUDGET_USD:-0.50}" \
    --tools "$tools")
  if [[ ${#allowed_tools[@]} -gt 0 ]]; then
    claude_args+=("${allowed_tools[@]}")
  fi
  session_id="$(uuidgen | tr '[:upper:]' '[:lower:]')"
  for ((turn=1; turn<=turns; turn++)); do
    turn_args=("${claude_args[@]}")
    turn_prompt="$prompt_file"
    if ((turns == 1)); then
      turn_args+=(--no-session-persistence)
    elif ((turn == 1)); then
      turn_args+=(--session-id "$session_id")
      turn_prompt="$first_turn_prompt"
    elif [[ "$session_mode" == "resume" ]]; then
      turn_args+=(--resume "$session_id")
    else
      turn_args+=(--continue)
    fi
    perl -e 'alarm shift; exec @ARGV' "$timeout_seconds" claude "${turn_args[@]}" \
      <"$turn_prompt" >>"$raw_output" 2>>"$raw_error"
    turn_exit=$?
    if ((turn_exit != 0)); then
      exit "$turn_exit"
    fi
  done
)
client_exit=$?
set -e
end_epoch="$(date +%s)"

output_bytes="$(wc -c <"$raw_output" | tr -d ' ')"
stderr_bytes="$(wc -c <"$raw_error" | tr -d ' ')"
prompt_sha256="$(shasum -a 256 "$prompt_file" | awk '{print $1}')"
settings_sha256="$(shasum -a 256 "$client_dir/settings.template.json" | awk '{print $1}')"
physical_model_pattern="${CLAUDE_CODE_PHYSICAL_MODEL_PATTERN:-claude-(opus|sonnet|haiku)-[0-9]|deepseek[-_/a-z0-9.]*}"

model_leak=false
sanitized_output="$run_dir/sanitized-output"
if jq -r -s --arg public_model "$NEW_API_PUBLIC_MODEL" \
    '.. | strings | split($public_model) | join("")' "$raw_output" >"$sanitized_output" 2>/dev/null &&
   LC_ALL=C grep -Eiq "$physical_model_pattern" "$sanitized_output"; then
  model_leak=true
fi

parse_ok=true
event_metrics='{"event_count":0,"assistant_event_count":0,"result_event":false,"result_event_count":0,"successful_result_count":0,"result_is_error":false,"result_subtypes":[],"turn_count":0,"api_retry_count":0,"api_retry_statuses":[],"api_retry_classes":[],"session_id_count":0,"same_session":false}'
if [[ "$output_format" == "stream-json" ]]; then
  if ! jq -e -s '.' "$raw_output" >/dev/null 2>&1; then
    parse_ok=false
  else
    event_metrics="$(jq -s -f "$client_dir/summarize.jq" "$raw_output")"
  fi
else
  if [[ ! -s "$raw_output" ]]; then
    parse_ok=false
  fi
fi

status="pass"
if ((client_exit != 0)) || [[ "$parse_ok" != true || "$model_leak" == true ]]; then
  status="fail"
elif [[ "$output_format" == "stream-json" ]] && ! jq -e \
    --argjson requested_turns "$turns" \
    '.result_event_count == $requested_turns and
     .successful_result_count == $requested_turns and
     .result_is_error == false and
     .session_id_count == 1 and
     .same_session == true' <<<"$event_metrics" >/dev/null; then
  status="fail"
fi

timed_out=false
if ((client_exit == 142)); then
  timed_out=true
fi

summary="$(jq -n \
  --arg status "$status" \
  --arg client "claude-code" \
  --arg client_version "$client_version" \
  --arg scenario "$scenario" \
  --arg output_format "$output_format" \
  --arg public_model "$NEW_API_PUBLIC_MODEL" \
  --arg experiment_id "$E2E_EXPERIMENT_ID" \
  --arg candidate_config_hash "$E2E_CANDIDATE_CONFIG_HASH" \
  --arg router_image "$E2E_ROUTER_IMAGE" \
  --arg router_config_hash "$E2E_ROUTER_CONFIG_HASH" \
  --arg router_threshold "$E2E_ROUTER_THRESHOLD" \
  --arg session_mode "$session_mode" \
  --arg thinking_mode "$thinking_mode" \
  --arg cache_expectation "$cache_expectation" \
  --arg cache_workload_generator "$cache_workload_generator" \
  --arg cache_workload_prefix_sha256 "$cache_workload_prefix_sha256" \
  --arg taxonomy_version "${E2E_TAXONOMY_VERSION:-coding-v1}" \
  --arg prompt_sha256 "$prompt_sha256" \
  --arg settings_sha256 "$settings_sha256" \
  --argjson exit_code "$client_exit" \
  --argjson duration_seconds "$((end_epoch - start_epoch))" \
  --argjson output_bytes "$output_bytes" \
  --argjson stderr_bytes "$stderr_bytes" \
  --argjson parse_ok "$parse_ok" \
  --argjson timed_out "$timed_out" \
  --argjson event_metrics "$event_metrics" \
  --argjson physical_model_leak "$model_leak" \
  --argjson requested_turns "$turns" \
  --argjson cache_workload_prefix_bytes "$cache_workload_prefix_bytes" \
  '{
    status: $status,
    client: $client,
    client_version: $client_version,
    scenario: $scenario,
    output_format: $output_format,
    public_model: $public_model,
    experiment_id: $experiment_id,
    candidate_config_hash: $candidate_config_hash,
    router_image: $router_image,
    router_config_hash: $router_config_hash,
    router_threshold: $router_threshold,
    requested_turns: $requested_turns,
    completed_turns: $event_metrics.successful_result_count,
    session_mode: $session_mode,
    thinking_mode: $thinking_mode,
    builtins_mode: "disabled",
    cache_expectation: (if $cache_expectation == "" then null else $cache_expectation end),
    cache_workload_prefix_bytes: $cache_workload_prefix_bytes,
    cache_workload_generator: (if $cache_workload_generator == "" then null else $cache_workload_generator end),
    cache_workload_prefix_sha256: (if $cache_workload_prefix_sha256 == "" then null else $cache_workload_prefix_sha256 end),
    taxonomy_version: $taxonomy_version,
    prompt_sha256: $prompt_sha256,
    settings_sha256: $settings_sha256,
    exit_code: $exit_code,
    duration_seconds: $duration_seconds,
    output_bytes: $output_bytes,
    stderr_bytes: $stderr_bytes,
    parse_ok: $parse_ok,
    timed_out: $timed_out,
    physical_model_leak: $physical_model_leak,
    network_attempted: true,
    request_id_observable: false,
    transcript_saved: false
  } + $event_metrics')"

if [[ -n "$result_file" ]]; then
  mkdir -p "$(dirname "$result_file")"
  (umask 077; printf '%s\n' "$summary" >"$result_file")
  chmod 600 "$result_file"
else
  printf '%s\n' "$summary"
fi

[[ "$status" == "pass" ]]
