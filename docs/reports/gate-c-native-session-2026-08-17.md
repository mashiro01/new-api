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
| Claude Code 2.1.220 | 10 | existing real run FAIL | not eligible | required | FAIL, no rerun |

Codex 50 and OpenCode 50 each had exactly one evaluation, settled ledger, supplier attempt and
consume log per completed turn; no retry-after-output, negative quota, physical-model leak, or
public-model mismatch was observed. The audit also requires experiment-scoped stable prefixes, so
Redis warmth from an earlier experiment cannot turn a cold run into a false hit.

## Reproducible artifacts

- `/private/tmp/new-api-gate-c-codex-fixed-ds-r1.json` and `-audit.json`
- `/private/tmp/new-api-gate-c-codex-fixed-ds-50-r2.json` and `-audit.json`
- `/private/tmp/new-api-gate-c-opencode-fixed-ds-r3.json` and `-audit.json`
- `/private/tmp/new-api-gate-c-opencode-fixed-ds-50-r1.json` and `-audit.json`
- Failed Claude baseline: `/private/tmp/claude-code-gate-c-sonnet5-resume-10.json`

The summaries and audits retain only aggregate metadata, hashes, statuses and check counts. They do
not retain prompts, responses, credentials, raw session IDs, physical targets or URLs.

## Decision

The virtual-model loop is ready for the next deterministic/EvalScope wiring step for Codex and
OpenCode at 10/50 turns. Production release remains blocked by the existing Claude failure, the
unverified 100-turn run, production Redis topology, and missing multi-model Semantic quality proof.
Reuse the existing EvalScope baselines after these correctness gates; do not create a duplicate
baseline or claim fixed-DeepSeek continuity as routing diversity evidence.

The existing EvalScope suite was revalidated after this gate: `validate`, `plan --profile smoke`,
and all 36 Python tests passed. The generated plan remains a dry-run with invalid endpoints; live
multi-model generation stays gated on the Claude/provider quota and Semantic quality prerequisites.
