---
name: oxlint-oxfmt
description: Project-aware frontend lint/format workflow for new-api. Use when configuring or running oxlint, oxfmt, format scripts, lint scripts, pre-commit hooks, lint-staged, or fixing JavaScript/TypeScript formatting and lint failures in `web/`.
---

# Oxlint/Oxfmt Workflow for new-api

Use this skill for frontend linting and formatting work.

## Project Context

- Frontend root: `web/`
- Linter: `oxlint` via `bun run lint` / `bun run lint:fix`
- Formatter: `oxfmt` wrapped by `scripts/format-with-protected-headers.mjs`
- Protected headers/branding must not be removed or rewritten.

## Rules

1. Prefer existing scripts in `web/package.json`; do not assume ESLint or Prettier.
2. For formatting, use `bun run format` or `bun run format:check`, not raw formatter rewrites that bypass protected-header handling.
3. For lint fixes, prefer `bun run lint:fix` only when the affected files are within scope and changes can be reviewed.
4. If adding pre-commit/lint-staged, wire it to Bun and existing scripts; avoid introducing Prettier as a parallel formatter unless explicitly requested.
5. Fix lint errors in touched files before completion; warnings are handled by scope/risk.

## Verification

From `web/` run the relevant command:

```bash
bun run lint
bun run format:check
bun run typecheck
```
