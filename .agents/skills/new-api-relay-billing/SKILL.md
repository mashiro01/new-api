---
name: new-api-relay-billing
description: Mandatory project-specific safety guidance for new-api relay, provider adapter, quota, billing, task settlement, and request validation changes. Use when editing `relay/`, `dto/` relay request structs, provider channels, billing expression code, quota math, pre-consume/settle/refund paths, task logs, or model/channel pricing behavior.
---

# new-api Relay and Billing Safety

Use this skill for any relay/provider/billing/quota work.

## Mandatory Reads

1. Read root `AGENTS.md` relevant backend rules before editing.
2. For tiered or expression-based billing, read `pkg/billingexpr/expr.md` first.
3. Inspect existing provider/channel behavior before changing request DTOs or billing paths.

## Safety Invariants

- Optional scalar fields parsed from client JSON and re-marshaled upstream must use pointer types with `omitempty` so explicit zero values are preserved.
- Bound every user-controlled billing multiplier before quota calculation: image counts, task durations, max-token fields, passthrough metadata, multipart fields, and upstream-reported durations/deductions.
- Reuse existing bounds such as `dto.MaxImageN`, `relaycommon.MaxTaskDurationSeconds`, and `maxTokensLimit` instead of ad hoc limits.
- Never convert quota with bare casts from float/decimal. Use `common.QuotaFromFloat`, `common.QuotaRound`, `common.QuotaFromDecimal`, or their `*Checked` variants.
- Billing paths that can clamp must surface `QuotaClamp` to logs through the existing `attachQuotaSaturation` path.
- Use `types.PriceData.AddOtherRatio`; do not write `PriceData.OtherRatios` directly.
- Pre-consume and settle/refund paths must never produce negative charges from overflow or unvalidated input.
- All DB logic must stay compatible with SQLite, MySQL, and PostgreSQL.

## Verification

Run focused Go tests for the changed boundary. If touching relaykit, also run:

```bash
cd relaykit && GOWORK=off go build ./...
```

For root backend changes, prefer focused `go test` packages over broad unverified claims.
