# Codex CLI E2E runner

This runner exercises the public Auto model named by `NEW_API_PUBLIC_MODEL` through a custom Codex provider. The provider is pinned to the Responses wire protocol, takes its bearer token only from `NEW_API_API_KEY`, and runs with a fresh `CODEX_HOME` and a copied temporary Git fixture on every invocation.

Prerequisites:

- Codex CLI `0.147.0` (override `CODEX_EXPECTED_VERSION` only when deliberately testing another pinned version).
- A disposable new-api E2E token with a low quota.
- A synthetic fixture and prompt that contain no customer data, credentials, or private transcripts.

Example:

```bash
export NEW_API_BASE_URL=https://gateway.example.invalid/v1
export NEW_API_API_KEY='set-this-outside-shell-history'

eval/client-e2e/clients/codex/run.sh \
  --fixture /path/to/synthetic-fixture \
  --prompt-file /path/to/synthetic-prompt.txt \
  --result /tmp/codex-e2e-result.json
```

Gate C long-conversation runs accept only the certified lengths 10, 50, and
100. The first turn creates a persisted session inside the private temporary
`CODEX_HOME`; every later turn explicitly resumes the session ID observed in
the first turn. Long runs prepend an 8192-byte deterministic context block to
turn one so cache audits have a stable cold/warm workload; use
`--long-prefix-bytes` to select a different bounded size:

```bash
eval/client-e2e/clients/codex/run.sh \
  --fixture /path/to/synthetic-fixture \
  --prompt-file /path/to/synthetic-prompt.txt \
  --turns 10 \
  --result /tmp/codex-gate-c-10.json
```

Only a redacted JSON summary is retained. Raw events, stderr, and the last
message stay in the private temporary run directory and are deleted on exit.
The source fixture is never modified.

Safety properties:

- The API key is neither accepted as an argument nor written to config.
- Raw event and message artifacts are never retained by the runner.
- Plain HTTP is accepted only for loopback gateways; remote gateways must use HTTPS.
- The runner exposes no arbitrary Codex argument passthrough and never enables full-access or sandbox bypass flags.
- Single-turn runs use `--ephemeral`. Long runs persist only inside the private
  temporary home so `codex exec resume <session-id>` can maintain one session;
  that home and the copied workspace are removed on exit.
- Long-run summaries contain only a SHA-256 digest of the session ID and
  per-turn exit/parse/event/continuity metadata. Stable-prefix reporting is
  limited to its byte count, generator version, and SHA-256 digest. Summaries
  contain no session ID, prompt, generated prefix, response, stderr, or last
  message.
- Provider retries are disabled so gateway retry/attempt accounting remains observable.
- Web search and multi-agent namespace tools are disabled because the fixed
  Responses-to-Chat arm only certifies portable function-tool semantics.

Run the offline self-test with `./test/run_test.sh`. It substitutes a fake Codex binary and makes no network calls.
