---
name: rsbuild
description: Project-aware Rsbuild/Rspack guidance for new-api frontend build work. Use when editing `web/rsbuild.config.ts`, build scripts, dev server behavior, asset handling, Tailwind plugin setup, bundle output, environment variables, code splitting, or frontend production build failures.
---

# Rsbuild Workflow for new-api

Use this skill for frontend build and tooling changes.

## Project Context

- Frontend root: `web/`
- Build tool: Rsbuild powered by Rspack
- React plugin: `@rsbuild/plugin-react`
- Tailwind plugin: `@rsbuild/plugin-tailwindcss`
- Package manager: Bun

## Rules

1. Use Rsbuild/Rspack concepts, not Vite or Next.js assumptions.
2. Verify scripts in `web/package.json` before running them.
3. Keep environment handling compatible with existing frontend conventions; do not introduce unreviewed secret exposure.
4. Prefer small, explicit Rsbuild plugin/config changes over broad rewrites.
5. For bundle/performance work, inspect the specific import path or asset before changing build-wide defaults.
6. Preserve production build behavior and static asset paths used by the Go backend.

## Verification

For build config or dependency changes, run from `web/`:

```bash
bun run typecheck
bun run build
```

If only lint/format tooling changed, run the focused script instead.
