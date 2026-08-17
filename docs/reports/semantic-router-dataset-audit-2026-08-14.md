# Semantic Router dataset audit — 2026-08-14

## Verdict

The previous 75% expected-set match is not a valid routing-quality result. It
measured agreement with manually guessed model sets, not whether the selected
model completed the task best under the virtual model's commercial objective.

The data-plane availability result remains valid: all 20 route probes were
accepted and exposed valid VSR decision metadata. The latency and selected-model
distribution are also valid observations. Only the quality interpretation is
invalidated.

## Problems found

1. The labels were inferred from task descriptions without executing every
   candidate on the task.
2. Acceptable sets were often two or three models wide. Membership scoring made
   weak guesses look like quality ground truth.
3. Labels contradicted the candidate profiles. For example, `opus46` was
   excluded from formal-reasoning cases despite its routing description naming
   formal proofs and concurrency reasoning, while it was accepted for simpler
   CRUD work.
4. The suite mixed quality, cost, and latency preferences into one implicit
   notion of “expected”. There was no declared routing objective or utility
   function.
5. The 20-case seed and its labels were authored alongside the route recipe, so
   it was neither an independent nor frozen holdout.
6. One-token fixture responses validate routing mechanics only. They cannot
   establish answer quality or the correct model winner.
7. Public benchmark summaries are useful for forming candidate profiles, but
   cross-vendor scores with different harnesses cannot adjudicate individual
   tasks reliably.

## Corrections applied

- Every dataset case now declares a semantic `task_class` and routing
  `objective`.
- Seed datasets are unscored until candidates actually execute the same tasks.
- `expected_models` is optional and requires a non-empty `label_basis` when
  present.
- The evaluator reports `scored_cases` and `scored_accepted`; match rate uses
  only accepted scored cases. Unscored cases can no longer dilute or inflate it.
- Per-class summaries are emitted so selection collapse can be inspected without
  pretending that a guessed winner is ground truth.

## Correct test stack

1. **Contract suite:** protocol conversion, tools, streaming, output limits,
   context limits, thinking/effort, cache behavior, billing, and stable errors.
   These are deterministic pass/fail checks.
2. **Router behavior suite:** full-conversation visibility, valid decision
   metadata, availability, latency overhead, per-class model distribution,
   repeated-run stability, and failure exclusion.
3. **Execution quality suite:** run every eligible candidate on the same coding
   and Agent task with the same protocol and effort budget. Grade task completion
   using repository tests or deterministic task graders.
4. **Commercial policy score:** combine measured quality, latency, and cost using
   an explicit objective. Report regret against the best eligible candidate, not
   agreement with a hand-authored model name.
5. **Frozen holdout:** tune on a calibration split, then evaluate once on a
   versioned holdout with dataset, candidate-profile, router-config, and grader
   hashes recorded together.

## Next gate

The next routing-quality number must come from execution results. Until then,
the current seed suite should be read as a route-distribution diagnostic. The
immediate optimization target is RouterDC discrimination: the current cosine
scores are tightly clustered and the selector still over-concentrates on
`opus48` despite seeing the complete conversation.
