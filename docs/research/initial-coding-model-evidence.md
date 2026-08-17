# Initial coding-model public evidence matrix

> Snapshot: 2026-08-12. Scope: first-party model documentation/model cards and benchmark-project-owned material only. Prices are first-party API list prices in USD per million tokens (MTok), before negotiated discounts. This is an evidence inventory, not a single ranking.

## Reading rules

- Scores are comparable only when the benchmark version, harness, tool set, effort/thinking mode, and budget are the same. A shared benchmark name is insufficient.
- Vendor system-card results are retained as first-party evidence, but receive lower confidence than a benchmark owner's independently maintained leaderboard when the latter identifies the exact model and run configuration.
- `missing` means the selected primary sources do not publish the needed field. It must not be interpreted as zero capability.
- DeepSeek exposes one API model with two inference modes. A published score that does not identify the mode cannot be assigned to either router variant.

## Deployment and API evidence

| Router variant | First-party API model ID and inference profile | Release | Context / synchronous max output | Tool / structured output / reasoning | Cache and protocol | Current first-party price | Evidence confidence |
|---|---|---:|---|---|---|---|---|
| `claude-opus-4-8` | `claude-opus-4-8`; dateless ID is a pinned snapshot. Thinking is off unless `thinking.type=adaptive`; effort supports `low`–`max`, defaults to `high`; Anthropic recommends `xhigh` for most coding/agent work. | 2026-05-28 | 1M / 128k (Message Batches: 300k with beta header) | Native tool use; strict tool schemas and JSON schema output; adaptive thinking. | Claude Messages API; prompt caching, 1,024-token minimum; 5m/1h writes. | input $5; output $25; cache hit $0.50; 5m write $6.25; 1h write $10. Fast mode: $10/$50. | High (API docs + release + system card) |
| `claude-sonnet-5` | `claude-sonnet-5`; pinned snapshot. Adaptive thinking is on by default; manual `thinking.type=enabled` is rejected; effort defaults to `high`. | 2026-06-30 | 1M / 128k (Message Batches: 300k with beta header) | Native tool use; structured output/strict tools; adaptive thinking. Assistant prefill and non-default sampling parameters are rejected. | Claude Messages API; prompt caching, 1,024-token minimum. | input $2; output $10; cache hit $0.20; 5m write $2.50; 1h write $4. The pricing page now says the launch price is permanent. | High (API docs + release + system card) |
| `claude-opus-4-6` | `claude-opus-4-6`; pinned snapshot. Adaptive thinking recommended; `effort` is the primary control (launch default `high`). | 2026-02-05 | 1M GA / 128k (Message Batches: 300k with beta header) | Native tool use; structured output/strict tools; adaptive/manual extended thinking (manual mode deprecated); no assistant prefill. | Claude Messages API; prompt caching, 4,096-token minimum; context compaction supported. | input $5; output $25; cache hit $0.50; 5m write $6.25; 1h write $10. Fast mode was removed 2026-06-29. | High (API docs + release + system card) |
| `deepseek-v4-flash:non-thinking` | `deepseek-v4-flash` with `thinking.type=disabled`; former compatibility alias `deepseek-chat` was retired 2026-07-24. | 2026-04-24 | 1M / 384k maximum | Tool calls and JSON output; no reasoning trace in this mode; FIM beta is supported. | Official OpenAI Chat Completions and Anthropic-compatible endpoints; automatic context cache. | cache hit $0.0028; cache miss input $0.14; output $0.28. | High for API facts; benchmark confidence provisional |
| `deepseek-v4-flash:thinking` | `deepseek-v4-flash` with `thinking.type=enabled` (API default); `reasoning_effort=high|max`, with some complex agents automatically using `max`; former alias `deepseek-reasoner` retired 2026-07-24. | 2026-04-24 | 1M / 384k maximum | Tool calls and JSON output. Returns `reasoning_content`; tool-call turns require it to be replayed. `temperature`, `top_p`, and presence/frequency penalties have no effect; FIM is unavailable. | Same OpenAI Chat Completions and Anthropic-compatible endpoints and cache price. The official compatibility guide documents extra history constraints for thinking + tools. | cache hit $0.0028; cache miss input $0.14; output $0.28. | High for API facts; benchmark confidence provisional |

Sources: [Anthropic model overview](https://platform.claude.com/docs/en/about-claude/models/overview), [Anthropic pricing](https://platform.claude.com/docs/en/about-claude/pricing), [Anthropic release notes](https://platform.claude.com/docs/en/release-notes/overview), [Opus 4.8 launch](https://www.anthropic.com/news/claude-opus-4-8), [Opus 4.8 prompting](https://platform.claude.com/docs/en/build-with-claude/prompt-engineering/prompting-claude-opus-4-8), [Sonnet 5 launch](https://www.anthropic.com/news/claude-sonnet-5), [Sonnet 5 API changes](https://platform.claude.com/docs/en/about-claude/models/whats-new-sonnet-5), [Opus 4.6 launch](https://www.anthropic.com/news/claude-opus-4-6), [Anthropic thinking limits](https://platform.claude.com/docs/en/about-claude/models/extended-thinking-models), [Anthropic structured outputs](https://platform.claude.com/docs/en/build-with-claude/structured-outputs), [DeepSeek V4 release](https://api-docs.deepseek.com/news/news260424/), [DeepSeek models and pricing](https://api-docs.deepseek.com/quick_start/pricing/), [DeepSeek thinking mode](https://api-docs.deepseek.com/guides/thinking_mode), [DeepSeek model card](https://huggingface.co/deepseek-ai/DeepSeek-V4-Flash), and [DeepSeek Anthropic compatibility](https://api-docs.deepseek.com/guides/anthropic_api).

## Coding and agent benchmark evidence

The tables below are deliberately grouped by a common evaluation setup. Do not compare numbers between tables as if they formed one leaderboard.

### Anthropic Opus 4.8 system-card suite

These are Anthropic-run results reproduced from the Opus 4.8 system card. Within each row the shown Claude results share Anthropic's stated setup; the card should be consulted before treating different rows as having the same budget. Confidence is **medium**: exact scores and some harness notes are public, but these are vendor-run rather than benchmark-owner-verified runs.

| Benchmark | Opus 4.8 | Published condition | Comparability note |
|---|---:|---|---|
| SWE-bench Verified | 88.6% | System-card agentic coding run; exact per-task token budget is not exposed in the summary table. | Compare only with entries in the same system-card row. |
| SWE-bench Pro | 69.2% | Same caveat. | Not interchangeable with SWE-bench Verified. |
| SWE-bench Multilingual | 84.4% | Same caveat. | Separate benchmark/task set. |
| SWE-bench Multimodal | 38.4% | Same caveat. | Separate multimodal task set. |
| Terminal-Bench 2.1 | 74.6% | Terminus-2 public harness; Anthropic notes harness sensitivity. | Do not compare to Codex CLI runs or Terminal-Bench 2.0. |

Source: [Claude Opus 4.8 system card](https://www-cdn.anthropic.com/0b4915911bb0d19eca5b5ee635c80fef830a37ea.pdf) and its [launch footnotes](https://www.anthropic.com/news/claude-opus-4-8).

### Anthropic Sonnet 5 system-card suite

Confidence is **medium**, for the same vendor-run reason.

| Benchmark | Sonnet 5 | Published condition | Comparability note |
|---|---:|---|---|
| SWE-bench Verified | 85.2% | Adaptive thinking, max effort, default sampling; five-trial average with thinking tokens included. | Compare only with matching system-card setup. |
| SWE-bench Pro | 63.2% | System-card agentic coding run; exact per-task budget is not exposed in the summary table. | Comparable to Sonnet 4.6's 58.1 in this same row, not to other SWE-bench variants. |
| SWE-bench Multilingual | 78.3% | Same standard setup and five-trial averaging. | Separate benchmark/task set. |
| SWE-bench Multimodal | 28.1% | Same standard setup and five-trial averaging. | Separate multimodal task set. |
| Terminal-Bench 2.1 | 80.4% | `xhigh`; mini-SWE-agent on GKE; 1x timeout, 3x memory ceiling; 89 tasks × 5 trials. | The card separately labels GPT-5.5's 83.4 as Codex CLI, so that number is not apples-to-apples. |
| BrowseComp | 84.7% single-agent; 86.6% multi-agent | 10M-token budget, context compaction, programmatic tool calling; launch post says its chart was corrected to this standard method. | Do not merge single- and multi-agent scores. |
| FrontierCode v1 | 38.8% | System-card evaluation; detailed budget missing in summary. | Provisional for routing until full run metadata is encoded. |

Sources: [Claude Sonnet 5 system card](https://www-cdn.anthropic.com/73ad94ca3c0502e75e46637cc62c8bd9532a7f2c/Claude%20Sonnet%205%20System%20Card.pdf) and [launch methodology note](https://www.anthropic.com/news/claude-sonnet-5).

### Anthropic Opus 4.6 system-card suite

| Benchmark | Opus 4.6 | Published condition | Comparability note |
|---|---:|---|---|
| SWE-bench Verified | 80.84% | Adaptive thinking, max effort, default sampling; 25 trials. | Compare only with matching system-card setup. |
| SWE-bench Multilingual | 77.83% | Same standard setup; 25 trials. | Separate benchmark/task set. |
| Terminal-Bench 2.0 | 65.4% | Adaptive thinking, `max`; Harbor + Terminus-2/default parser; 89 tasks × 15 trials across three batches. The same card reports medium 61.1 and low 55.1. | Only compare with Terminal-Bench 2.0 under the same harness; not 2.1. |

Source: [Claude Opus 4.6 system card](https://www-cdn.anthropic.com/14e4fb01875d2a69f646fa5e574dea2b1c0ff7b5.pdf). Confidence: **medium**. Other coding numbers visible only in charts or without sufficiently clear harness/budget metadata are intentionally omitted rather than transcribed as comparable facts.

### DeepSeek V4 Flash model-card results

DeepSeek's official model card separates non-thinking, High, and Max results. The card recommends local sampling at temperature 1.0/top-p 1.0 and at least a 384k context window for Think Max, but says agent coding was evaluated with an internally developed framework and does not disclose enough task-budget/harness detail for normalization against Anthropic. Confidence is **medium for within-card mode comparison** and **low for cross-vendor comparison**. `thinking:enabled` defaults to High, so Max must remain a separate observed profile rather than being silently attributed to the enabled default.

| Benchmark | Non-thinking | Thinking High | Thinking Max | Harness / budget metadata |
|---|---:|---:|---:|---|
| SWE-bench Verified | 73.7% | 78.6% | 79.0% | Internal agent-coding framework; full task budget missing. |
| SWE-bench Pro | 49.1% | 52.3% | 52.6% | Same caveat. |
| SWE-bench Multilingual | 69.7% | 70.2% | 73.3% | Same caveat. |
| Terminal-Bench 2.0 | 49.1% | 56.6% | 56.9% | Exact external harness/budget not sufficiently documented for normalization. |
| MCPAtlas | 64.0% | 67.4% | 69.0% | Vendor-reported setup; full budget missing. |
| Toolathlon | 40.7% | 43.5% | 47.8% | Vendor-reported setup; full budget missing. |

Source: [DeepSeek-V4-Flash official model card](https://huggingface.co/deepseek-ai/DeepSeek-V4-Flash). The technical report/model card says Flash-Max approaches Pro reasoning with a larger thinking budget, but that qualitative statement does not resolve the API mode used by the attached score records.

## Official benchmark-leaderboard coverage gaps

As of the snapshot date, the reviewed primary materials do not provide benchmark-owner leaderboard rows with complete, exact run metadata for all five variants. In particular:

- DeepSeek does separate non-thinking, High, and Max, but does not expose enough agent harness/budget detail to normalize those results against Anthropic's runs.
- The selected official SWE-bench and Terminal-Bench materials do not supply a single common harness/budget matrix covering all three Claude snapshots and both DeepSeek modes.
- Anthropic's Opus 4.8, Sonnet 5, and Opus 4.6 system cards use different benchmark versions and/or evaluation conditions. Their headline scores therefore remain separate evidence groups.
- Exact public coding/agent results for several effort levels are missing. A router profile should encode the observed effort level rather than treating a model name as one invariant score.

## Initial routing interpretation

| Variant | Initial capability status | Why |
|---|---|---|
| Opus 4.8 | `rated / medium confidence` | Several recent vendor-run coding/agent evaluations plus complete API evidence, but no common five-variant independent run. |
| Sonnet 5 | `rated / medium confidence` | Strong recent system-card evidence with useful methodology notes; separate harness/version from some Opus results. |
| Opus 4.6 | `rated / medium-low confidence` | Exact Terminal-Bench 2.0 max-effort result exists, but it is older and not directly comparable to 2.1 results. |
| V4 Flash non-thinking | `rated / medium-low confidence` | Exact first-party mode scores exist, but agent harness/budget details limit cross-vendor use. |
| V4 Flash thinking | `rated / medium-low confidence` | High and Max scores exist; API default is High and the two profiles must not be collapsed. |

The safe Phase 0 choice is to store these rows as evidence records with `benchmark_version`, `harness`, `effort`, `budget`, `source_type`, and `confidence`, leaving unknown fields null. Route-policy weights should not be synthesized from incomparable headline scores.
