# Sub2API Model Router Agent Guide

## Project boundary

- Gateway runtime: `gateway/`
- Web console: `gateway/web/index.html`, `gateway/web/styles.css`, `gateway/web/app.js`
- Docker deployment: `deploy/`
- Durable UI contract: `docs/ui-design.md`

Keep the Web console dependency-free unless a real interaction cannot be expressed clearly with native HTML, CSS, and JavaScript. Preserve existing element IDs and management API contracts when changing presentation.

## Design skill workflow

For work under `gateway/web/`, use the installed `emilkowalski` skills as design review tools. The repository does not vendor their source; the durable decisions belong in `docs/ui-design.md`.

1. **New component or visual redesign** — invoke `$emil-design-eng` and `$apple-design` before implementation.
2. **Unsure whether motion belongs** — invoke `$find-animation-opportunities`; implement only the accepted opportunities.
3. **Whole-console motion audit** — invoke `$improve-animations quick`; keep any resulting execution plans under `plans/`.
4. **Review an animation diff before merge** — explicitly invoke `$review-animations`.
5. **Need the precise name of an effect** — invoke `$animation-vocabulary` before specifying it.
6. **Considering a UI dependency** — explicitly invoke `$pick-ui-library`, then first check whether the current dependency-free implementation is already sufficient.

`$review-animations` and `$pick-ui-library` require explicit invocation. Do not expect them to run automatically.

## UI acceptance gate

Every Web console change must be checked against `docs/ui-design.md` and verified in the live Docker page at `http://127.0.0.1:4000/admin`.

Minimum checks:

- light and dark color schemes;
- keyboard focus and semantic labels;
- `prefers-reduced-motion`, `prefers-reduced-transparency`, and increased contrast;
- 320 px narrow layout and the normal desktop layout;
- Group/model toggles, directory refresh, token masking, copy actions, filters, and tables;
- no secret value in source, logs, screenshots, commits, or documentation;
- rebuild the Docker service and validate `/health` after embedded Web assets change.
