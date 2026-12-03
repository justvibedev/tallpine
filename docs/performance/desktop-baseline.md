# Desktop performance baseline

Measure before changing (B883 decision o2). This doc records what the desktop app
costs today and ranks the candidate fixes against the gate. A candidate becomes a
PR only when its measurement clears the gate (decision n5):

- at least 10% cold-start time, or
- at least 50 MB steady RSS, or
- at least 20% renderer long-task time on the measured scenario.

**Status: complete for startup; load and idle measured to 3 runs.** The bundle,
long-task and startup metrics have 5 runs each. The launch runs ran hidden with
`TALLPINE_TEST_BACKGROUND=1` (B896): the launched app was an accessory app (`lsappinfo`
type `UIElement`, no Dock icon) and never the frontmost app in any 2 s sample, and
every run ended by kill, with no dialog.

**Owner decision (2026-11-26, relayed by the project orchestrator):** use the 5 startup
runs as the baseline and stop the load runs after 3 (each takes about 31 minutes); no
further perf runs for this baseline. The load and idle numbers below have n = 3.

## Machine and build

| Field | Value |
| --- | --- |
| Machine | Apple M5 Max, 18 logical CPUs, 48 GiB RAM |
| OS | macOS 27.0.1 arm64 |
| Node / Electron | 22.22.0 / 44.10.0 |
| Build | `npm run package` (unsigned local build). Bundle and long tasks: `c41be6855c` (product code identical to `main` at `3d0d4cca3b`). Launch metrics: `main` at `efb91eded5` plus the B896 background flag |
| Date | 2026-11-26 |

## Method

`frontend/scripts/perf-baseline.mjs` (re-runnable; see its header for flags):

```sh
cd frontend
TALLPINE_ALLOW_UNSIGNED=1 npm run package       # once per build: .vite/ bundle and the daemon
node node_modules/electron/install.js           # if node_modules/electron/dist is missing
node scripts/perf-baseline.mjs --runs 5 --idle-minutes 30 --out "$TMPDIR/perf"
```

- **Isolation.** Every launch uses a scratch `HOME`, `TALLPINE_DATA_DIR`,
  `TALLPINE_RUN_FILE`, port and Electron profile under the output dir; it never
  touches the live app or `~/.tallpine`. Chat sessions use the scripted fake ACP agent
  (`backend/internal/cli/testdata/fakeacp`) and stub `claude`/`gh`/`glab` binaries
  first on PATH (written into the scratch shell rc files the daemon's login-shell
  probe reads), so nothing logs in and no tokens are spent.
- **Packaged bundle, stock binary.** Packaged builds refuse debugging switches
  (`src/main/debug-switch-guard.ts`), so the script runs the packaged build's own
  `.vite/` bundle and bundled daemon binary under the stock Electron binary of the same
  version, which Playwright can attach to. ASAR reads and code signing are not part of
  the measurement.
- **Background only.** The script sets `TALLPINE_TEST_BACKGROUND=1`, which the app's
  main process honours (`src/main/test-background.ts`, B896): an accessory app with no
  Dock icon, windows shown with `showInactive()`, focus calls ignored and quits that
  never ask. The windows are visible but never key. Chromium can throttle occluded
  windows, so each launch records `document.visibilityState`. Compare numbers only
  between runs made the same way.
- **Teardown by kill.** Runs end by SIGKILL of the launched process tree and of the
  scratch install's detached hosts, never by quitting the app.
- **Cold start** is measured from the launch call to the first window, first
  contentful paint, the shell nav and the project row in the sidebar (interactive
  sidebar). The data dir is initialised by an unmeasured warm-up launch first, so the
  runs measure a normal start, not first-run migrations.
- **RSS** is `app.getAppMetrics()` working set per Electron process, plus `ps` RSS of
  the daemon and its process tree.
- **Main-process idle CPU** is the Browser process's cumulative CPU over a 60 s idle
  window after startup, and over the last 5 minutes of the 30 min idle.
- **Startup bytes** come from the built renderer: the `index.html` entry,
  modulepreload and stylesheet links, plus the static import closure of the root
  layout and index routes (`_shell`, `_shell.index`), which are lazy chunks that every
  launch loads. Sizes are deterministic per build, so they are measured once.
- **Long tasks while streaming** reuse the chat-responsiveness fixture
  (`e2e/perf/streaming-long-tasks.spec.ts` on `e2e/performance/harness.tsx`) in
  headless Chromium: five back-to-back `streaming` (and `events`) workloads, with a
  4 ms timer recording every event-loop gap over 50 ms. An 80 ms calibration loop must
  be detected first, or the run fails.
- **Statistics.** Median and p90 by linear interpolation over the runs; with 5 runs
  p90 sits between the 4th and 5th values.

## Results

### Startup bytes (renderer build)

| Measure | Raw | Gzip |
| --- | ---: | ---: |
| `index.html` entry and modulepreloads (41 JS chunks) | 920 KB | 287 KB |
| Real startup JS: entry plus root and index route closure (126 chunks) | 2,750 KB | 851 KB |
| Startup CSS (one sheet, `index-*.css`) | 360 KB | 55 KB |
| All renderer JS / CSS in the build | 22.9 MB / 390 KB | |

Largest startup chunks: `_shell` 662 KB (root layout; includes cmdk),
`api-client` 349 KB, `dropClassify` 262 KB, `index` 197 KB, `lib` 154 KB (the
react-markdown / micromark chain), `react` 125 KB (motion), `plan-api` 87 KB,
`CreateProjectFlow` 62 KB, `button` 61 KB, `useWorkspaceQuery` 60 KB.
Lexical, xterm, mermaid and syntax highlighting are already lazy (not in the
closure).

### Renderer long tasks while streaming (5 runs)

| Metric | Median | p90 | Min | Max |
| --- | ---: | ---: | ---: | ---: |
| Long-task total, 5 streaming bursts (ms) | 0 | 0 | 0 | 0 |
| Longest task, streaming (ms) | 0 | 0 | 0 | 0 |
| Long-task total, 5 event-delivery runs (ms) | 0 | 0 | 0 | 0 |
| Longest task, event delivery (ms) | 0 | 0 | 0 | 0 |

The calibration loop was detected in every run, so the zero is real for this fixture.
It covers the message renderer and event transport, not the full app shell.

### Cold start, RSS and idle CPU after startup (5 runs)

| Metric | Median | p90 | Min | Max |
| --- | ---: | ---: | ---: | ---: |
| Launch to first window (ms) | 399 | 989 | 321 | 1262 |
| Launch to first contentful paint (ms) | 483 | 951 | 395 | 1146 |
| Launch to shell visible (ms) | 735 | 2303 | 594 | 3312 |
| Launch to interactive sidebar (ms) | 739 | 2310 | 602 | 3318 |
| RSS after startup: Electron total (MB) | 588 | 593 | 586 | 596 |
| RSS after startup: Browser (main) (MB) | 216 | 217 | 213 | 217 |
| RSS after startup: Tab (renderer) (MB) | 217 | 223 | 215 | 227 |
| RSS after startup: GPU (MB) | 108 | 109 | 105 | 109 |
| RSS after startup: Utility (MB) | 46.8 | 46.8 | 46.7 | 46.8 |
| RSS after startup: daemon tree (MB) | 82.8 | 86.3 | 82.5 | 87.9 |
| Main-process CPU, 60 s idle after startup (%) | 0.2 | 0.2 | 0.18 | 0.24 |

Per run, launch to interactive sidebar was 3318, 648, 602, 739 and 799 ms. The first
run after the unmeasured warm-up is the slow one (first window at 1262 ms against
321 to 581 ms for the others), so the p90 reflects a colder file cache; the warm
median is about 700 ms. Every run had 4 Electron processes after startup, and the
window reported `document.visibilityState` `visible` in all 5.

### Under load and after 30 min idle (3 runs)

5 fake-agent chat sessions, 3 shell terminals and 1 Browser tab, then 30 min idle.

| Metric | Median | p90 | Min | Max | n |
| --- | ---: | ---: | ---: | ---: | ---: |
| RSS after 5 chats + 3 terminals + 1 browser: Electron total (MB) | 728 | 738 | 725 | 741 | 3 |
| RSS after 5 chats + 3 terminals + 1 browser: Browser (MB) | 216 | 218 | 215 | 218 | 3 |
| RSS after 5 chats + 3 terminals + 1 browser: Tab (MB) | 344 | 349 | 343 | 350 | 3 |
| RSS after 5 chats + 3 terminals + 1 browser: GPU (MB) | 117 | 120 | 115 | 121 | 3 |
| RSS after 5 chats + 3 terminals + 1 browser: Utility (MB) | 52 | 52 | 52 | 52 | 3 |
| RSS after 5 chats + 3 terminals + 1 browser: daemon tree (MB) | 355 | 356 | 346 | 356 | 3 |
| Electron processes after 5 chats + 3 terminals + 1 browser | 5.00 | 5.00 | 5.00 | 5.00 | 3 |
| RSS after 30 min idle: Electron total (MB) | 549 | 611 | 523 | 627 | 3 |
| RSS after 30 min idle: Browser (MB) | 186 | 207 | 181 | 212 | 3 |
| RSS after 30 min idle: Tab (MB) | 227 | 255 | 216 | 262 | 3 |
| RSS after 30 min idle: GPU (MB) | 91 | 101 | 80 | 103 | 3 |
| RSS after 30 min idle: Utility (MB) | 46 | 49 | 45 | 50 | 3 |
| RSS after 30 min idle: daemon tree (MB) | 308 | 334 | 307 | 341 | 3 |
| Electron processes after 30 min idle | 4.00 | 4.00 | 4.00 | 4.00 | 3 |
| Main-process CPU, last 5 min of 30 min idle (%) | 0.37 | 0.39 | 0.35 | 0.40 | 3 |

The daemon tree includes the fake chat agents, the shell terminals and the Browser
runtime. After 30 minutes idle the Electron total fell by about 180 MB (the renderer
and GPU shrink most) and one Electron process exited.

## Candidate measurements (B893)

### Candidates 1 and 2: shrink the startup route closure (does not clear; not shipped)

**Change tried:** the settings page body and every settings form, the command
palette dialog (cmdk, task composer) and the app-level New Task dialog loaded on
first use (idle-preloaded); the sidebar's needs-you check stopped importing the chat
timeline module, which took the react-markdown chain off startup. `CreateProjectFlow`
stayed (the sidebar "+" button renders through it) and so did motion (the sidebar
animates at launch).

**Method:** one `npm run package` build of the change; the same build with the
renderer bundle swapped for `main`'s (`3fe74689d7`, built with the same Vite config)
for the before runs. Both ran `perf-baseline.mjs --runs 5 --only bundle,startup`
hidden (`TALLPINE_TEST_BACKGROUND=1`) back to back on the same machine, after a
warm-up launch, ending by kill.

| Metric (median of 5, p90 in brackets) | Before (`main`) | After | Change |
| --- | ---: | ---: | ---: |
| Startup JS closure, raw / gzip | 2,688 KB / 835 KB | 1,844 KB / 594 KB | -31% / -29% |
| Launch to first window (ms) | 323 (329) | 314 (327) | -3% |
| Launch to first contentful paint (ms) | 397 (404) | 390 (400) | -2% |
| Launch to shell visible (ms) | 599 (605) | 598 (608) | 0% |
| Launch to interactive sidebar (ms) | 606 (613) | 608 (618) | +0.3% |
| RSS after startup: Electron total (MB) | 585 (587) | 591 (594) | +6 MB |
| RSS after startup: renderer (MB) | 217 (221) | 221 (224) | +4 MB |

Per run, launch to interactive sidebar was 574, 609, 599, 606 and 616 ms before and
593, 587, 622, 612 and 608 ms after. A third less startup JS left cold start
unchanged: with the V8 code cache on and the chunks read from local disk, the bytes
are not what the shell waits on. The gate needs 10% cold start (about 60 ms here), so
the change was reverted. The earlier 739 ms median (above) was measured on a slower
machine state; compare only runs made back to back.

The B896 baseline above stays the reference for RSS and load; the before column
here is the reference for cold start on this machine.

## Ranked candidates

Expected gains are estimates from the data above. Candidates waiting on launch
metrics stay **pending** and cannot become a PR until measured.

| Rank | Candidate | Evidence | Expected gain | Effort | Gate (n5) |
| --- | --- | --- | --- | --- | --- |
| 1 | Shrink the startup route closure: lazy-load what `_shell` pulls in only on demand (cmdk palette, `CreateProjectFlow`, `plan-api`, `dropClassify`, notification center), and split `api-client` (349 KB) so the shell loads only the calls it makes at startup | 2.75 MB raw / 851 KB gzip of JS on every launch, against a 920 KB entry | Plausibly over 10% of the 739 ms median sidebar time, but parse cost under the V8 code cache is unmeasured | M | Measured (B893): startup JS -31%, interactive sidebar 606 -> 608 ms. **Does not clear**; not shipped |
| 2 | Keep motion and the react-markdown chain off the startup path (they load with the shell today; only chat views use them) | `react` 125 KB (motion), `lib` 154 KB (markdown) in the closure | Part of candidate 1; about 280 KB raw | S | Measured with 1 (markdown chain only; motion stays for the sidebar). **Does not clear** |
| 3 | TanStack Router `autoCodeSplitting` | Routes are already lazy chunks; the cost is inside `_shell` itself, not route granularity | Low on its own | S | Does not clear: already on (`vite.renderer.config.ts`), and a smaller closure did not move cold start |
| 4 | Hidden terminal (WebGL pool) and hidden browser-view memory | The load adds 140 MB Electron RSS over startup (median 728 against 588 MB), mostly renderer (+127 MB); the share of hidden terminals and the browser view is not split out | Up to the 140 MB load delta | M | Not measured in B893: needs before/after load runs, outside the startup-only scope the owner set. File as its own item if wanted |
| 5 | WebContentsView and process count, background throttling of hidden views | 4 Electron processes at startup, 5 under load, 4 after 30 min idle | Unknown | M | Not measured in B893: needs before/after load runs, outside the startup-only scope the owner set. File as its own item if wanted |
| 6 | CSS bytes parsed at startup | One 360 KB (55 KB gzip) sheet. Splitting it (B883 PR 3) changes file layout, not bytes parsed | Small | M | Unlikely to clear; needs lazy CSS to matter |
| 7 | Move Electron-main hot spots to the Go daemon | Main idle CPU 0.2% after startup and 0.4% after load (medians) | None at idle | L | Does not clear: no hot spot at idle |
| 8 | Renderer long tasks while streaming | 0 ms across 5 runs of both workloads | None | n/a | Does not clear |

B893 (PR 9 of the B883 plan) measured candidates 1 and 2 with startup runs only:
neither clears the gate, so no product change shipped. Candidates 4 and 5 need load
runs and were not measured. Next step for cold start, if it matters: profile the
~600 ms to interactive sidebar (main-process start, daemon readiness, first
workspace query) before shrinking bytes again.
