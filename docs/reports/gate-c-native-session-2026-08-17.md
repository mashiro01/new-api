# Gate C 原生客户端长会话报告（2026-08-17）

本报告验证客户闭环：原生客户端 → 公开虚拟模型 → canonical session/cache/protocol →
provider → response → billing/evaluation/supplier-attempt/consume audit。所有运行使用固定
DeepSeek candidate，不能替代 Semantic Router 质量评测。

## 结果

| Client | Turns | Client | DB audit | Cache evidence | Result |
| --- | ---: | --- | --- | --- | --- |
| Codex CLI 0.147.0 | 10 | PASS, same thread | PASS, 10 each | 1 miss + 9 hits | PASS |
| Codex CLI 0.147.0 | 50 | PASS, 9 resumes | PASS, 50 each | 1 miss + 49 hits | PASS |
| Codex CLI 0.147.0 | 100 | stopped at turn 67 | not eligible | incomplete | BLOCKED: test/provider quota |
| OpenCode 1.18.9 | 10 | PASS, same session | PASS, 10 each | `not_requested`, all zero | PASS |
| OpenCode 1.18.9 | 50 | PASS, same session | PASS, 50 each | `not_requested`, all zero | PASS |
| Claude Code 2.1.220 | 10 | PASS, same session | PASS, 10 primary + 1 auxiliary | 1 miss + 9 hits | PASS |

Codex 50 and OpenCode 50 each had exactly one evaluation, settled ledger, supplier attempt and
consume log per completed turn; no retry-after-output, negative quota, physical-model leak, or
public-model mismatch was observed. The audit also requires experiment-scoped stable prefixes, so
Redis warmth from an earlier experiment cannot turn a cold run into a false hit.

Claude Code completed 10/10 turns through the Anthropic-compatible ingress with
`max_tokens=32000` under the public `262144 context / 131072 output` contract. It produced one
additional first-turn auxiliary request without cache controls. The audit accounts for that request
instead of hiding it: in this run it had its own successful evaluation, settled ledger, supplier
attempt and consume log. The ten primary requests had exactly one virtual-cache miss followed by
nine hits.

An earlier run exposed the other valid outcome for that auxiliary race: once the cache-controlled
request won, Claude Code canceled the non-cache request. The gateway had incorrectly recorded the
cancel as provider `500 bad_response`. Client cancellation is now a first-class outcome: supplier
attempt `canceled`, route evaluation `canceled`, no channel-health penalty and no runtime failure
sample. Before output it is refunded with no consume log; after output it is settled and logged so
partial output cannot be consumed for free. A deterministic gateway process test exercises the pre-output
transition. The audit identifies Claude's auxiliary request from its request requirements rather than
assuming that any request with missing cache evidence is auxiliary. The
live rerun happened to complete the auxiliary request before cancellation.

## Reproducible artifacts

- `/private/tmp/new-api-gate-c-codex-fixed-ds-r1.json` and `-audit.json`
- `/private/tmp/new-api-gate-c-codex-fixed-ds-50-r2.json` and `-audit.json`
- `/private/tmp/new-api-gate-c-opencode-fixed-ds-r3.json` and `-audit.json`
- `/private/tmp/new-api-gate-c-opencode-fixed-ds-50-r1.json` and `-audit.json`
- `/private/tmp/new-api-gate-c-claude-fixed-ds-10-r2-256k-cancel.json` and `-audit.json`
- Failed Claude baseline: `/private/tmp/claude-code-gate-c-sonnet5-resume-10.json`

The summaries and audits retain only aggregate metadata, hashes, statuses and check counts. They do
not retain prompts, responses, credentials, raw session IDs, physical targets or URLs.

## Decision

The virtual-model loop is ready for the next deterministic/EvalScope wiring step for Claude Code,
Codex and OpenCode at the proven turn counts. Production release remains blocked by the unverified
100-turn run, remaining Claude tool/compact cases, production Redis topology, supplier invoice
reconciliation, concurrency/soak evidence and missing multi-model Semantic quality proof.
Reuse the existing EvalScope baselines after these correctness gates; do not create a duplicate
baseline or claim fixed-DeepSeek continuity as routing diversity evidence.

The existing EvalScope suite was revalidated after this gate: `validate`, `plan --profile smoke`,
and all 36 Python tests passed. The generated plan remains a dry-run with invalid endpoints; live
multi-model generation stays gated on readiness evidence, provider budget and Semantic quality
prerequisites.
