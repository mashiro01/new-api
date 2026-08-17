# Claude Code E2E runner

This runner exercises Claude Code 2.1.220 against the Anthropic-compatible
the public Auto model named by `NEW_API_PUBLIC_MODEL`. Every run uses a fresh
copy of the synthetic fixture and disables plugins, hooks, MCP servers, Web
access, unsupported built-ins, and dangerous permission bypasses. Single-turn
runs disable session persistence. Long runs persist one session only inside the
private temporary run directory and delete it on exit.

## Safety contract

- Use a dedicated, low-quota test token through `CLAUDE_CODE_API_TOKEN`. The
  token is never placed in arguments, settings, results, or debug logs.
- The base URL is supplied only through `CLAUDE_CODE_BASE_URL`; no endpoint or
  credential is written to the result.
- Prompts are synthetic files. Raw stdout/stderr live only in a private
  temporary directory and are deleted on exit. The persisted JSON contains
  counts, hashes, status, and leak indicators, never the full transcript.
- The runner unsets ambient Anthropic/OAuth/Bedrock credentials so a missing
  test token cannot silently fall back to a developer account.
- Claude Code 2.1.220 requires `CLAUDE_CODE_USE_GATEWAY=1` to honor a custom
  gateway base URL with `ANTHROPIC_AUTH_TOKEN`; the runner sets it internally.
- Tool scenarios operate only on a disposable fixture. Network tools and
  dangerous shell commands are denied. Do not use real repositories or prompts.

## Static check (no network)

```bash
./test_runner.sh
./run.sh --scenario text --dry-run
```

## Live examples

```bash
export CLAUDE_CODE_BASE_URL='http://127.0.0.1:3000'
read -rs CLAUDE_CODE_API_TOKEN
export CLAUDE_CODE_API_TOKEN

./run.sh --scenario text --output-format text --result /tmp/claude-text.json
./run.sh --scenario read-search --result /tmp/claude-read.json
./run.sh --scenario parallel-read --result /tmp/claude-parallel.json
./run.sh --scenario edit --result /tmp/claude-edit.json
./run.sh --scenario command --result /tmp/claude-command.json

# One logical Claude Code session, exercised through both supported mechanisms.
./run.sh --scenario text --output-format stream-json --turns 10 --session-mode resume --result /tmp/claude-resume-10.json
./run.sh --scenario text --output-format stream-json --turns 50 --session-mode continue --result /tmp/claude-continue-50.json
./run.sh --scenario text --output-format stream-json --turns 100 --session-mode resume --result /tmp/claude-resume-100.json

# DeepSeek is eligible only with thinking explicitly disabled.
./run.sh --scenario text --output-format stream-json --turns 10 --thinking-mode disabled --result /tmp/claude-deepseek-10.json
```

Set `CLAUDE_CODE_PHYSICAL_MODEL_PATTERN` when the deployment has additional
physical model names that must not appear in public events. A run fails if the
pattern matches client output. The default catches common Claude and DeepSeek
physical identifiers. A live run also fails on a non-zero client exit, malformed
stream JSON, missing/error result event, a turn-count mismatch, multiple session
IDs, or an empty text response. DeepSeek aliases fail closed before any network
attempt unless `--thinking-mode disabled` (or
`CLAUDE_CODE_THINKING_MODE=disabled`) is set. Disabled thinking is enforced with
`MAX_THINKING_TOKENS=0`. Unsupported or non-equivalent built-ins remain disabled
rather than being silently projected onto a different capability.

Long sessions prepend an 8192-byte deterministic synthetic context to the first
turn only. Resumed turns reuse that stable session prefix to exercise virtual
cache cold/warm behavior without inflating every new prompt. Override the bounded
prefix size with `CLAUDE_CODE_LONG_PREFIX_BYTES`. Results retain only the prefix
byte count, generator version, and SHA-256 hash; the generated content remains in
the private temporary run directory and is deleted with the transcript. Single-
turn runs do not generate or inject this workload. Long-session summaries mark
this contract explicitly with `cache_expectation: "required"`.

Each Claude invocation is capped at 90 seconds by default; override with a
positive integer in `CLAUDE_CODE_TIMEOUT_SECONDS`. A long session therefore has
one timeout budget per requested turn, not one aggregate wall-clock budget. The safe summary includes timeout state,
result subtype, turn count, API retry count, retry HTTP statuses, and coarse
retry classes. It deliberately discards retry error strings and result text.

The summary intentionally reports `request_id_observable: false`: Claude Code's
public event stream does not guarantee the gateway request ID. Correlate the run
with the gateway's experiment/log prefix in the shared harness instead of
inventing an ID here.
