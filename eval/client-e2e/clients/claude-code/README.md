# Claude Code E2E runner

This runner exercises Claude Code 2.1.220 against the Anthropic-compatible
the public Auto model named by `NEW_API_PUBLIC_MODEL`. Every run uses a fresh copy of the synthetic fixture,
disables session persistence, plugins, hooks, MCP servers, Web access, and
dangerous permission bypasses.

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
```

Set `CLAUDE_CODE_PHYSICAL_MODEL_PATTERN` when the deployment has additional
physical model names that must not appear in public events. A run fails if the
pattern matches client output. The default catches common Claude and DeepSeek
physical identifiers. A live run also fails on a non-zero client exit, malformed
stream JSON, missing/error result event, or empty text response.

Live calls are capped at 90 seconds by default; override with a positive integer
in `CLAUDE_CODE_TIMEOUT_SECONDS`. The safe summary includes timeout state,
result subtype, turn count, API retry count, retry HTTP statuses, and coarse
retry classes. It deliberately discards retry error strings and result text.

The summary intentionally reports `request_id_observable: false`: Claude Code's
public event stream does not guarantee the gateway request ID. Correlate the run
with the gateway's experiment/log prefix in the shared harness instead of
inventing an ID here.
