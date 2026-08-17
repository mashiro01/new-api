# Native session DB audit

`session-audit` correlates one redacted native-client summary with isolated
SQLite snapshots of the main and log databases. It emits only aggregate counts,
check states, and failed check names. It never emits request IDs, session IDs,
physical targets, channels, prompts, tool payloads, credentials, or URLs.

```bash
go run ./eval/client-e2e/session-audit \
  -summary /path/to/client-summary.json \
  -main-db /path/to/main-snapshot.db \
  -log-db /path/to/log-snapshot.db \
  -model newapi-auto \
  -experiment-id gate-c.codex.10 \
  -expected-turns 10 \
  -out /path/to/redacted-audit.json
```

Both databases are opened in SQLite read-only/query-only mode. Use a dedicated
experiment ID and isolated snapshots. A passing report requires the pinned
client version and native-session continuity, one successful primary route
evaluation per turn, exact billing/consume-log cardinality, consistent supplier
attempts, no retry after output, and auditable virtual/provider cache fields.
Claude Code may emit one additional first-turn auxiliary request. The audit
identifies it from the Anthropic request requirements, not from missing cache
evidence. A successful auxiliary request must be independently settled and
logged. Cancellation before output must be refunded with no consume log;
cancellation after output starts must be settled and logged. Provider cache
hits are not required.

The client summary must declare `cache_expectation` as `required` or
`not_requested`. `required` enforces an initial virtual-cache miss followed by
at least one hit. `not_requested` is reported explicitly, skips the cold/warm
check, and requires an empty ledger cache status with all virtual and provider
cache token fields equal to zero. Codex and Claude Code summaries must declare
`required`; OpenCode Chat summaries must declare `not_requested`.
