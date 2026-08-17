# Request ID and billing audit

This command correlates the redacted client E2E JSONL with an isolated SQLite
`logs` database. It is a release-evidence check, not a production database
reader. Copy only the isolated test log database into a restricted temporary
directory before running it.

```sh
go run ./eval/client-e2e/audit \
  -results /tmp/new-api-client-e2e.jsonl \
  -log-db /tmp/new-api-e2e-logs.db \
  -model newapi-auto \
  -out /tmp/new-api-client-e2e-audit.json
```

The database is opened read-only with SQLite `query_only`. For every unique
runner request ID, the audit requires:

- a passing runner result whose requested and observed model both match `-model`;
- non-negative runner usage;
- exactly one matching row, and that row is a consume log;
- `model_name` remains the configured public identity;
- non-negative prompt, completion, cache/other token usage and quota;
- `other.admin_info.auto_route.virtual_model` matches the configured public identity;
- a non-empty `other.admin_info.usage_billing_path`.
- a non-empty request-attempt chain;
- no attempt after one marked `output_started` (`retry_after_output_zero`).

The report contains only request IDs, check names, counts and pass/fail status.
It never emits database model values, candidate IDs, channel IDs, prompts,
content, upstream request IDs, response bodies or credentials. A failing report
is still written, then the command exits non-zero.

This audit deliberately requires a single log row, not merely a single consume
row. Cancellation, error and retry cases that legitimately produce additional
rows need a separately specified exact-once settlement audit and must not be
silently counted as a clean success here.
