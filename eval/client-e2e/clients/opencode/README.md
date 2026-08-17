# OpenCode client E2E

This runner checks a persistent 10, 50, or 100-turn OpenCode conversation against the virtual model named by
`NEW_API_PUBLIC_MODEL` through an
isolated custom provider. It is intentionally a small, non-destructive probe:
the prompt is fixed, tools that can mutate or leave the fixture are denied, and
OpenCode's config, cache, state, data, and workspace live under a temporary
directory that is removed on exit.

## Run

OpenCode 1.18.9 was used when this harness was added. Confirm the installed CLI
surface before a release run:

```sh
opencode --version
opencode run --help
```

Then provide a dedicated, least-privilege test key via the environment:

```sh
export NEW_API_BASE_URL='https://gateway.example.test/v1'
read -r -s NEW_API_API_KEY
export NEW_API_API_KEY
./eval/client-e2e/clients/opencode/run.sh --turns 10 --result /tmp/opencode-e2e.json
unset NEW_API_API_KEY
```

Do not put keys in `opencode.json`, command-line arguments, shell history, or
captured artifacts. The runner retains only a redacted summary. Its raw JSON
event stream and stderr are deleted with the temporary run directory.

## Protocol evidence

The provider uses `@ai-sdk/openai-compatible`. For this probe the expected wire
contract is OpenAI-compatible Chat Completions: `POST /chat/completions` under
`NEW_API_BASE_URL`, with an SSE response. Preserve the matching gateway request
log/request ID as the authoritative wire record. The client-side `--format json`
output is OpenCode's event protocol, not an HTTP capture, and must not be treated
as proof of the upstream wire format.

The first turn creates one session and captures its ID only inside the temporary
run directory. Every later turn uses `--session` with that same ID. The final
turn asks for a marker supplied only in the first turn, so independent repeated
requests cannot satisfy the conversation check. The summary records only turn
counts and continuity booleans; it never records the session ID, prompts, or
responses.

Long runs include one deterministic 8 KiB synthetic prefix on the first turn
and retain it only through native session history. OpenCode's Chat requests do
not declare cache read/write controls, so the summary explicitly records
`cache_expectation: not_requested`; the audit requires empty virtual/provider
cache evidence instead of claiming a cache hit. Codex/Claude cache-controlled
runs provide the cold/warm virtual-cache gate. Later turns never repeat this
prefix in the new user message, and the result records only its byte count.

Record only these non-sensitive fields in the test report:

- OpenCode version and runner revision;
- gateway request ID, HTTP path/status, and stream/non-stream mode;
- requested virtual model and whether a physical model leaked;
- first-event latency, total duration, and pass/fail reason.

Never attach authorization headers, request/response bodies, prompts, tool
results, or exported OpenCode sessions.

## Offline verification

`verify.sh` parses the JSON, checks shell syntax, and asks OpenCode to resolve
the config using isolated XDG paths and a loopback placeholder. It sends no model
request:

```sh
./eval/client-e2e/clients/opencode/verify.sh
```
