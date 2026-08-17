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

Only a redacted JSON summary is retained. Raw events, stderr, and the last
message stay in the private temporary run directory and are deleted on exit.
The source fixture is never modified.

Safety properties:

- The API key is neither accepted as an argument nor written to config.
- Raw event and message artifacts are never retained by the runner.
- Plain HTTP is accepted only for loopback gateways; remote gateways must use HTTPS.
- The runner exposes no arbitrary Codex argument passthrough and never enables full-access or sandbox bypass flags.
- `--ephemeral` prevents session persistence; the temporary home and copied workspace are removed on exit.
- Provider retries are disabled so gateway retry/attempt accounting remains observable.
- Web search and multi-agent namespace tools are disabled because the fixed
  Responses-to-Chat arm only certifies portable function-tool semantics.

Run the offline self-test with `./test/run_test.sh`. It substitutes a fake Codex binary and makes no network calls.
