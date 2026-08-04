---
name: tanstack-router
description: Project-aware TanStack Router guidance for new-api frontend routing. Use when editing `web/src/routes`, `createFileRoute`, route trees, loaders, search params, navigation, redirects, authenticated routes, or route-level error/loading behavior.
---

# TanStack Router Workflow for new-api

Use this skill for frontend route and navigation changes.

## Project Context

- Frontend root: `web/`
- Router: `@tanstack/react-router`
- Route files: `web/src/routes/`
- Data fetching commonly uses `@tanstack/react-query` and project API helpers.

## Rules

1. Use `createFileRoute` route modules; keep route paths and generated route tree type-safe.
2. Treat the URL as typed state. Validate search params with Zod where user input, filters, pagination, tabs, or deep links are involved.
3. Use `Link` or `useNavigate`; avoid direct `window.location` except for true external navigation.
4. Keep auth/redirect checks in route boundaries such as `beforeLoad` when that is the existing pattern.
5. Keep route loaders and React Query caches aligned: stable query keys, explicit invalidation after mutations, no hidden waterfall fetches.
6. Provide route-level loading and error behavior when introducing async route work.
7. All user-facing route labels, titles, breadcrumbs, empty states, and errors must use project i18n rules.

## Verification

After route changes, run from `web/`:

```bash
bun run typecheck
bun run lint
```

Run focused route/component tests when behavior changes.
