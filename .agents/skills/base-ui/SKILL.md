---
name: base-ui
description: Project-aware Base UI guidance for new-api frontend work. Use when editing or reviewing React components that import `@base-ui/react`, implement accessible primitives, focus management, keyboard interactions, popovers, dialogs, menus, selects, tooltips, or compose unstyled Base UI components with Tailwind CSS.
---

# Base UI Workflow for new-api

Use this skill for frontend UI work involving `@base-ui/react`.

## Project Context

- Frontend root: `web/`
- Package: `@base-ui/react`
- Styling: Tailwind CSS 4 plus project `cn()` helpers and CSS variables
- Project UI stack also includes shadcn-generated composition patterns, Hugeicons, `motion`, and Base UI primitives.

## Rules

1. Read `web/AGENTS.md` before substantial frontend edits.
2. Prefer Base UI primitives for complex interactive controls: dialogs, menus, popovers, selects, tooltips, tabs, accordions, autocomplete, and focus-managed surfaces.
3. Import from `@base-ui/react`; do not use the older `@base-ui-components/react` package name.
4. Preserve accessibility semantics: labels, roles, keyboard navigation, focus trapping/restoration, `aria-expanded`, `aria-selected`, `aria-invalid`, and disabled states.
5. Keep components composable and unstyled at the primitive boundary; apply visual treatment with Tailwind utilities and existing project tokens.
6. Avoid direct DOM event hacks for behavior Base UI already provides.
7. When changing interaction, focus, disabled, selection, empty, loading, error, or responsive behavior, add or update a focused regression test per `web/AGENTS.md`.

## Verification

After TS/TSX changes, run from `web/` as appropriate:

```bash
bun run typecheck
bun run lint
```

For UI behavior changes, run the affected test file or add one if missing.
