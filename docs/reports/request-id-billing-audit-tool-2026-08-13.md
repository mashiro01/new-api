# Request ID / usage / billing audit evidence

Date: 2026-08-13

Status: **tooling and real isolated database audit passed**.

Implemented `eval/client-e2e/audit` to align redacted runner JSONL entries with
SQLite consume logs by request ID. The output contract exposes only request IDs,
fixed check names, aggregate counts and status. It cannot serialize physical
model values, prompts, log content, upstream request IDs, response bodies or
keys.

Deterministic tests cover:

- one valid request and one unique consume log;
- duplicate runner IDs and duplicate consume logs;
- negative runner usage, log usage, cache usage and quota;
- a non-public database model without echoing its value;
- missing Auto route and usage billing-path admin metadata;
- sensitive content and upstream IDs being absent from the report.

Verification command:

```sh
go test ./eval/client-e2e/audit
```

The report also emits a separate `supplier_reconciliation` summary. It counts
physical transport attempts and checks for per-attempt supplier usage and cost
evidence without treating the final user charge as supplier cost. Passing
`-require-supplier-reconciliation` turns missing evidence into a non-zero gate.
The current attempt schema does not contain complete supplier evidence, so this
gate intentionally reports `inconclusive` rather than inventing a reconciliation.

The Gate 1 HTTP run was audited against `/tmp/new-api-auto-shadow.db`: all 15
request IDs passed all twelve checks. This proves log uniqueness, non-negative
usage/quota, required Auto/billing audit metadata, attempt-chain presence, and
zero retry after visible output for this run. It does not
yet prove exact supplier-invoice reconciliation, failed-attempt cost policy or
refund behavior. The retained redacted evidence is
`eval/client-e2e/gate1-audit-2026-08-13-summary.json`.
