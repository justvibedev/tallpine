# Frontend Code Structure

Where TypeScript code lives in the desktop app, the shared packages and the
mobile app, and the rules that keep it from drifting. The short version of each
rule is in [AGENTS.md "Code health rules"](../AGENTS.md#code-health-rules);
this doc has the detail. Backend layout is in
[backend-code-structure.md](backend-code-structure.md).

## Table of Contents

- [Layout](#layout)
- [One module per file](#one-module-per-file)
- [Shared desktop and mobile logic](#shared-desktop-and-mobile-logic)
- [API calls and wire types](#api-calls-and-wire-types)
- [Import direction](#import-direction)
- [i18n](#i18n)
- [Stores](#stores)
- [CSS](#css)
- [Storage keys](#storage-keys)
- [Startup path](#startup-path)
- [File size](#file-size)
- [Dead code](#dead-code)

## Layout

| Path | Owns | Must not |
| --- | --- | --- |
| `frontend/src/main.ts`, `frontend/src/main/` | Electron main process: windows, daemon supervision, IPC handlers, browser views (`browser-view-host`), tray, updater. | Render UI or import from `src/renderer`. |
| `frontend/src/preload*.ts`, `annotate-preload*.ts` | The bridges exposed to each renderer (`window.tallpineBridge`, browser-page preloads). | Hold business logic; they forward calls. |
| `frontend/src/renderer/` | The React app: `routes/` (TanStack Router, `routeTree.gen.ts` generated), `shell/` (chrome and lazy chunk loaders), `components/<feature>/`, `hooks/`, `stores/` (Zustand), `lib/` (non-React helpers and API wrappers), `i18n/`, `workers/`. | Import from `src/main` (see [Import direction](#import-direction)). |
| `frontend/src/shared/` | Code used by both main and renderer of the desktop app (brand, daemon discovery, shortcuts, path helpers, IPC-facing types). Pure TS, no Electron or React imports. | Import from `main` or `renderer`. |
| `frontend/src/styles/` | Design tokens (`tokens.css`) shared by every renderer surface. | Hold feature styles. |
| `packages/shared/` | Pure TS shared by desktop and mobile: generated wire types (`api/schema.ts`), chat, format, plan, pairing, theme modules. | Import React, Electron, React Native or anything app-specific. |
| `packages/product-ui/` | React components and view models shared by desktop and mobile web views. | Import app stores, routes or Electron APIs. |
| `packages/mobile/` | The Expo phone app (`app/` routes, `lib/` components and clients). | Copy logic that already exists in `packages/shared` or `packages/product-ui`. |

## One module per file

One module, React component (with its private helpers) or type group per file.
A file that grows a second unrelated export set is split by that seam, and each
new file is named after what it holds. Tests sit beside the file they test
(`foo.ts` and `foo.test.ts`).

## Shared desktop and mobile logic

Logic both apps need (wire types, selectors, formatters, API calls, session
titles, capability reads) lives once:

- **Pure TS** goes in `packages/shared/<domain>/`, derived from
  `packages/shared/api/schema.ts` types. Conversation types and selectors
  (`activeTurn`, `can`, `pendingApproval`, `pendingInput`, `brokenMcpServers`)
  live in `@tallpine/shared/chat/{conversation,conversation-activity,conversation-snapshot,selectors}`;
  import the module that defines a name (there is no barrel).
- **React** goes in `packages/product-ui/src/`.

Never write a second copy in `frontend/src/renderer` or `packages/mobile`. When
you find one, move it into the shared package in the PR that touches it, or list
it as deferred in the PR body. Test clones are the exception: tests are not
deduplicated.

## API calls and wire types

- Wire types come from `packages/shared/api/schema.ts`, generated from the
  daemon's `openapi.yaml` by `npm run api:ts`. Never hand-type a response or
  request shape. Import them from `@tallpine/shared/api/schema` only (desktop
  main, preload, renderer and tests alike); there is no re-export path.
- API calls go through `@tallpine/shared/client`:
  - `api-client.ts`: `createApiClient(transport)`, openapi-fetch typed by
    `schema.ts`. Desktop builds its clients in `frontend/src/renderer/lib/`
    (`api-client.ts` for the local daemon, `host-clients.ts` for remote hosts);
    mobile uses `createHttpTransport` from `transport.ts` (timeouts, abort,
    auth headers, `ApiError`), bound to a pairing by `apiClient(cfg)` in
    `packages/mobile/lib/api/http.ts`; its `req()` sends routes with no domain
    module yet through the same transport.
  - Domain modules (`plans`, `asks`, `notifications`, `reviews`,
    `conversation`, `sessions`, `agents`, `shell`, `connect`) take the client as
    their first argument, so one function serves every host. A refused request
    throws `ApiError` (`errors.ts`), which carries the daemon's `code`,
    `requestId` and `details`; classify it with `apiErrorCode`.
  - Add a new call as a domain function there, with a test over
    `fake-transport.ts`; do not add an inline client call or a `lib/*-api.ts`
    wrapper. Desktop-only endpoints may stay inline until a second client needs
    them; `frontend/src/renderer/lib/system-install-api.ts` (install jobs) is
    such a desktop-only wrapper.
- Mobile's `lib/api/**` and `lib/chat/types.ts` alias schema and shared types;
  `lib/api/wireTypes.source.test.ts` fails on a hand-typed object, interface or
  string union there, apart from its shrink-only list of screen view models
  that `normalize.ts` builds. `lib/api/wireTypes.typecheck.ts` keeps a renamed
  field a compile error.
- No old-daemon fallbacks: the daemon is the same age as, or newer than, the
  phone, so clients trust required schema fields (the board renders the
  daemon's `kanbanColumn`, never a lane derived from status).
- The daemon decides capabilities and composes all agent-facing text; clients
  read `capabilities` and send references. See
  [backend-code-structure.md](backend-code-structure.md#code-health-rules).
- Never read the generated files; grep them for a name.

## Import direction

```text
renderer ──> shared (frontend/src/shared) ──> packages/shared
main     ──> shared (frontend/src/shared) ──> packages/shared
renderer ──> packages/product-ui ──> packages/shared
```

The renderer never imports from `src/main`, in source or tests. Types that
cross the IPC boundary live in `frontend/src/shared/ipc-types/` (for example
`browser-view.ts`, `update-settings.ts`); main imports them from there too.
`src/renderer/import-direction.test.ts` fails on a renderer import that
resolves into `src/main`.

## i18n

- The app is English only: no other locale catalogs, no language picker, no
  locale in UI settings (a value stored by an older build is ignored). Keep
  i18next and `t()` keys; do not inline strings.
- Strings live in `frontend/src/renderer/i18n/en/<namespace>.json`. All files
  are merged into one flat `enMessages` object in
  `frontend/src/renderer/i18n/messages.ts`, so keys and `t()` calls never name
  a namespace.
- Pick the file by the key's first segment: `chat.send` goes in `en/chat.json`.
  `settings.<sub>.*` goes in `en/settings-<sub>.json` when that file exists,
  else in `en/settings.json`. A prefix with no file of its own goes in
  `en/common.json`.
- Add a namespace when a prefix in `common.json` (or a `settings.<sub>` in
  `settings.json`) passes about 30 keys, or a file nears 1000 lines: create
  `en/<prefix>.json` (or `en/settings-<sub>.json`), move every key of that
  prefix into it, and import it in `messages.ts`. A key defined in two files
  fails the build tooling and `i18n-catalog.test.ts`.
- Delete keys with the UI that used them. `frontend/scripts/check-i18n-keys.mjs`
  (run by `make lint` and `make lint-changed`) fails on a key that no non-test
  source quotes and no declared pattern covers, and on a key in the wrong file.
- A key built at runtime (``t(`settings.project.${field}Paths`)``) needs a
  `DYNAMIC_KEYS` entry in that script naming the pattern
  (`settings.project.*Paths`) and the file that builds it. Keys the daemon
  sends (agent-policy labels) are declared the same way, and so is an i18next
  `context` value (`CONTEXTS`, for `key_<context>` variants).
- Electron main does not import the catalog: the tray, page-menu and quit
  dialog strings are copied into `src/main/tray-catalog.generated.ts` by
  `node frontend/scripts/sync-tray-catalog.mjs`.

## Stores

- Renderer state lives in Zustand stores under `frontend/src/renderer/stores/`.
  A store with more than one concern is composed from one slice per concern in
  `stores/<store>/<concern>-slice.ts` (for example `stores/ui-store/` has
  layout, prefs, inspector, toast, project-status and requests slices), spread
  together in `stores/<store>.ts`.
- `stores/<store>.ts` holds the state type, the composition and the public
  helpers; add new state and actions to the slice that owns the concern, or add
  a slice, never to the composition file.

## CSS

- New styles go in `frontend/src/renderer/styles/<feature>.css`; `styles.css`
  keeps only the ordered `@import` header; the import order is the cascade
  order, so a new partial goes where its rules belong in it. Tests that assert
  CSS rules read the whole sheet through `renderer/test/renderer-css.ts`.
- Tokens live in `frontend/src/styles/tokens.css`; use them instead of literal
  colors and sizes. Visual rules are in [DESIGN.md](../DESIGN.md).
- No new CSS framework, preprocessor or CSS dependency without owner approval.

## Storage keys

- `localStorage`/`sessionStorage` keys are declared only in
  `frontend/src/renderer/lib/storage-keys.ts`: a constant per key, or a builder
  function for a per-session or per-project key. Storage calls import them;
  `lib/storage-keys.test.ts` fails on a storage call or `storageKey:` prop with
  its own literal, or a copy of a declared key, and pins every key's value.
- New keys use the `tallpine.` prefix. No new keys or other literals with the
  legacy AO prefix: `backend/internal/brand/legacy_ao_literals_test.go` freezes
  the existing ones (desktop and mobile storage keys, preview host labels, link
  schemes) with their values unchanged, so no stored state is lost.

## Startup path

The desktop shell must paint and become interactive quickly, so the modules on
the startup path stay small.

- Heavy modules load lazily, on first use: the chat stack (lexical, the
  react-markdown chain, motion), terminals (`components/terminal/xterm-lazy.ts`),
  mermaid, cmdk palettes, settings panels. Use the loaders in
  `renderer/shell/lazyChunks.tsx` or `React.lazy` with a named preload function.
- Do not import a heavy module from a startup-path file (`renderer/main.tsx`,
  the root route, `shell/`) just for a type or a constant; use `import type`
  or move the constant.
- Measure before and after any performance change with
  `frontend/scripts/perf-baseline.mjs` and cite both numbers in the PR body.
  The method and the current baseline are in
  [performance/desktop-baseline.md](performance/desktop-baseline.md).

## File size

Every hand-written file, tests, CSS and i18n JSON included, aims for 500 lines
and may not exceed 1000. `scripts/size-ratchet` enforces it, rejects numbered
file names (`Foo-2.tsx`, `part1`), and has no exemptions. Test files are split
by scenario into seam-named files (`CommandPaletteActions.test.tsx`), with shared
`vi.mock` setup in a `*.test.setup.tsx` module and helpers in a helpers file.

## Dead code

- Delete an export, flag, storage key or i18n key in the PR that removes its
  last user, including the test mocks that only stub it.
- `make lint-changed` runs `frontend/scripts/check-unused-exports.mjs`: knip
  (`frontend/knip.json`, exports only) over the frontend, failing on an export
  nothing imports in a file the branch changed. Drop the `export` keyword when
  the file still uses the name; delete the code when nothing does. shadcn kit
  re-exports under `src/renderer/components/ui/` are exempt.
- Removing a component can drop Tailwind utilities from the built CSS; check
  the renderer CSS build when a PR deletes markup.
