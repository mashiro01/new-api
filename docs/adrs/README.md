# Architecture Decision Records

ADRs record accepted, long-lived engineering decisions and their consequences. They do not hold active research, unapproved proposals, task lists, or general implementation notes; those belong in RFCs and issues.

## File naming

Use `NNNN-short-title.md`, with a four-digit sequence allocated in ascending order.

## Status

- `proposed`: decision is awaiting explicit approval.
- `accepted`: decision is active.
- `deprecated`: still historically relevant but no longer recommended.
- `superseded`: replaced; link the replacement ADR.

## Template

```markdown
# ADR NNNN: Title

- Status: proposed
- Date: YYYY-MM-DD
- Related RFC: ../rfcs/NNNN-title.md

## Context

## Decision

## Consequences

### Positive

### Negative

## Alternatives considered

## Supersession
```

Create an ADR only after explicit approval. Update its status rather than rewriting history; a materially different decision should supersede the old ADR.
