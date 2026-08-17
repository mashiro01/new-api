# RFCs

RFCs record substantial proposed changes before implementation. They are the source of truth for problem evidence, scope, alternatives, module boundaries, dependencies, and acceptance criteria while a proposal is being discussed.

## File naming

Use `NNNN-short-title.md`, with a four-digit sequence allocated in ascending order. Supporting evidence, fixtures, or diagrams belong in `docs/rfcs/NNNN-short-title/` when keeping them inline would make the RFC hard to review.

## Status

- `draft`: evidence or design is incomplete; open questions remain.
- `proposed`: decision-complete and ready for maintainer review.
- `accepted`: approved for implementation.
- `implemented`: accepted work has passed its acceptance criteria.
- `rejected`: reviewed and intentionally not pursued.
- `superseded`: replaced by another RFC or ADR; link the replacement.

## Required header

```markdown
# RFC NNNN: Title

- Status: draft
- Authors: ...
- Created: YYYY-MM-DD
- Updated: YYYY-MM-DD
- Related: links to issues, PRs, RFCs, or ADRs
```

## Required sections

1. Summary
2. Motivation and problem statement
3. Evidence and confidence
4. Goals and non-goals
5. Proposed design or module boundaries
6. Compatibility and failure behavior
7. Test and acceptance plan
8. Alternatives considered
9. Risks
10. Open questions
11. References

Evidence must distinguish observed code behavior, mock results, external primary-source findings, and assumptions. Current behavior must not become the target contract merely because it already exists.

An accepted RFC may lead to one or more implementation changes. Stable, long-lived decisions that future work must preserve should be summarized separately as ADRs after approval; exploratory findings do not belong in ADRs.
