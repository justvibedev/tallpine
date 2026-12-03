# Changelog

All notable user-visible changes to Tallpine. Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Entries reference merged PRs (`#N`).

Tallpine is a hard fork of Agent Orchestrator (Apache-2.0); history before the fork is upstream's and is not listed here.

## [0.13.26]

### Changed
- Tallpine is now English only: the other seven languages and the language picker are removed (#1340).

### Added
- Settings roles have an effort picker for Kiro, and `--effort` works when spawning and reviewing with Kiro (#1333).
- Kiro sessions show context usage and record chat credits (#1330).
- Project add has a reviewer row, and a project agent shows its worker harness (#1335).
- `tallpine send --interrupt` sends to an agent that cannot be steered mid-turn, and a queued message now says clearly how long the running turn has been going (#1332, #1336).

### Fixed
- Sessions spawned from a moved session keep its account, and the account picker rereads moved bindings (#1329).
- Chat tool calls now count as session activity, and a very long tool call raises a watchdog warning instead of looking idle (#1331).
- History lists interrupted and failed turns together with their tool calls (#1334).
- Worker reports for an exited orchestrator are held instead of going to another lane (#1337).
- Old artifact subfolders are no longer mistaken for sessions in Chat (#1338).
- Review feedback is composed by the daemon, and compaction or rollback is withheld while a session is hibernated (#1342).
- A "changes requested" review verdict is delivered even when the branch moved on while the review ran (#1353).

### Internal
- Shared typed API client for desktop and mobile, backend and frontend refactors, test-file splits, CI and performance-baseline work (#1339, #1341, #1343-#1352).

## [0.13.25]

### Fixed
- On release installs, Settings now shows the GitHub updater's status with a Check now button and the last-checked time, instead of the "No CI-passed build found" row. The local CI row is hidden when there is no local checkout, and update checks run on the wall clock so sleep no longer delays them (#1327).

## [0.13.24]

### Added
- Settings has an app-wide default model and effort per role, with an option to apply them to all projects (#1303).
- Real Chrome mode for the Browser: a per-project setting that drives your own Chrome, with network, console, viewport, dialog, frame and devtools commands, upload, back/forward/reload and eval, and a "Sign in to sites" launch (#1312, #1313, #1315, #1318).
- Agents are told when Real Chrome mode is on, and `tallpine browser status` shows the backend in use (#1314).
- Browser tabs send a Chrome user agent and expose `window.chrome`, so Google sign-in proceeds (#1317, #1322).
- Browser site permission prompts, Site settings, panel fullscreen and a mailto/tel confirmation (#1319).
- A right-click menu in your Browser tabs (#1321).
- `tallpine browser handoff` pauses the agent while you take over a page (#1320).

### Fixed
- A chat turn that ends is delivered at once to an idle orchestrator that is waiting on the worker (#1304).
- Owner asks and plan cards reach the phone over LAN and tunnel (#1305).
- Skills offer and commit only what the session base branch lacks (#1306).
- Passkey sign-ins that get stuck are explained, you can pick among passkeys, and the notice opens a standalone URL and offers sign-in import (#1307, #1308).
- The Browser reads the page you have open instead of a blank agent tab (#1309).
- Imported Chrome sign-ins that are device-bound now show a warning (#1311).
- Real Chrome mode no longer offers sign-in after Chrome quits, shows a Google sign-in hint after any command (#1316), keeps Google sign-ins and points you to plain Chrome (#1325), shows "Sign in to sites", and reopens a window you closed (#1324).
- The chat plan dock scrolls on mobile so long plans reach Send and Approve (#1323).

## [0.13.23]

### Added
- Orchestrators are warned when instruction files grow bloated (#1284).
- Context health keeps persisted findings as owner cards, replacing the orchestrator nudge, and adds doc-routing findings, a weekly Haiku analyst that drafts trim and memory-archive patches, and a weekly pointer-gap card with a drafted patch (#1286, #1288, #1290, #1293).
- Approving or replanning a plan now has an owner comment box, and the assumptions section is collapsed by default (#1289).
- Provider-event archive entries are tracked by identity keys instead of tombstones, and the archive default is now 7 days (#1295).

### Fixed
- An owner message batched with a steer keeps its reply in full (#1285).
- Worker Node test runners respect the parallelism budget (#1287) and no longer start watchman (#1296).
- Doc-routing cards appear only for reads that follow a search, and repeated-search cards only for repo searches that led to a doc (#1291, #1292).
- The provider-event archive is repacked so incremental vacuum reclaims freed space (#1294).
- A vanished pty-host socket on Windows is treated as the host being gone (#1298).
- Review start survives Claude's auto-update screen and strips ANSI codes from start errors (#1297).
- Conversation activities store command output and the command only once (#1299).
- The "N new replies" pill counts only replies that are drawn (#1300).
- The browser saves allowed downloads from the original request (#1301).

## [0.13.22]

### Fixed
- Local CI no longer delivers the same failure alert twice when delivery is unconfirmed (#1281).
- Local CI treats network-only job failures as infrastructure problems instead of a red main, and `loop.sh --once <sha>` retests a single commit (#1282).

## [0.13.21]

### Fixed
- `Result:` replies in chat no longer fold into worker-update rows (#1279).

## [0.13.20]

### Added
- AI account switcher in the top bar, and a compact icon-button session bar (#1267).
- A Terminal button in the top bar opens the project's terminals, and the rail entry is gone (#1268).
- Conversation history below settled compaction boundaries is pruned from storage (#1273).

### Changed
- The language-server features added in 0.13.19 are removed: the Code intelligence banner and settings tab, and `spawn --code-intel` (#1271).
- Faster chat and context-window lookups through `turn_id` indexes (#1270).

### Fixed
- Idle chat workers now deliver their turn results, and results are held while the worker runs its own jobs (#1269).
- Chat shows neutral loading copy and makes one first-load request per orchestrator open (#1272).
- Chat reattach after a restart no longer dead-ends a project (#1275).
- Batched prompts, action rows and the minimap card render in true order (#1276).
- The model catalog is wired into the session manager again (#1274).
- GitHub PR-list polls no longer fill the response cache (#1277).
- Docs build no longer fails on a security check (next 16.4.5) (#1266).

## [0.13.19]

### Added
- Project Settings > Instructions and skills page: per-skill master switch, per-role (orchestrator, worker, reviewer) and per-agent-type skill switches, and custom and reviewer-only skills (#1244, #1254).
- Reviewer rules and `review --focus` to point a review at specific concerns.
- Code intelligence tab and a one-time banner recommend the language-server plugin for each project's languages, with Install buttons for the plugin and server, install on enable, and a warning when a server is enabled but missing (#1250, #1253, #1256, #1257, #1262).
- `spawn --code-intel` makes a Claude Code worker navigate code with the LSP tool, with grep turned off (#1264).
- `set-config --claude-plugin` toggles Claude plugins per role (#1260).
- Quitting with agents still running asks to Pause Agents, Stop Agents, Keep Running or Cancel, and the tray gains Stop All Agents (#1238).
- The orchestrator's unanswered question is surfaced to the owner in chat (#1234).
- Spawn warns when the machine is busy, and native reviewers wait on a machine-wide load gate (#1240, #1243).
- Backlog PRs are checked against their backlog item before review (#1263).

### Fixed
- Chat shows finished-result replies and substantial pre-tool answers in full, and the pinned prompt bar is opaque (#1248, #1255).
- Chat waits for a launching chat host, lifts the usage-limit pause when the account is usable again, reports held sends, and ignores sibling turns started before a quota refusal (#1246, #1247, #1251, #1258).
- Review: Codex and DeepSeek reviewers run outside the PR checkout, a queued review keeps its agent/model/effort, review and land follow the worktree's session branch, and an approved reviewer pane is retired after 5 minutes (#1232, #1235, #1236, #1252).
- Resume joins a running resume and outlives its request (#1237).
- Settings dialog and Instructions and skills page layout fixes (#1241, #1242).
- Local release says when a quit was cancelled and nothing installed, and repeats SIGTERM when the app is stuck mid-quit (#1245, #1261).
- Stale installed-plugin entries are pruned on worktree cleanup (#1259).
- Agents reuse an in-flight test run instead of starting a duplicate (#1249).
- Worker reports are no longer truncated and history turns no longer go missing.
- Session branch slugs keep an explicit title's versions (#1231).

## [0.13.18]

### Added
- Orchestrators can schedule timed follow-ups with `intent add --wake-at`. Off by default behind a project switch (#1229).
- Orchestrators can get a one-shot nudge when idle. Off by default behind a project switch (#1228).
- The orchestrator's research window is expandable and persists, and steps up automatically when compaction thrashes (#1220).
- Every auto-compact window has a floor of the baseline plus 100k, and the baseline is shown (#1218).
- Windows x64 beta installer continues to ship.

### Fixed
- Auto-compact percent windows resolve against a fixed 1M reference, and reviewers get a window (#1217).
- Spawning leaves the agent default when a percent auto-compact window is below 100k (#1215).
- The orchestrator is told when a worker stops on autocompact thrash (#1216).
- Chat turn-end notifications wait for the chat quiet delay (#1219).
- Auto-close holds a worker that is waiting on the owner (#1223).
- Backlog plan staleness ignores the plan's own merged child PRs (#1224).
- Worker branches are named from an explicit `--name`, and dotted versions stay whole (#1225).
- Running review passes fail when their reviewer has ended and its handle was cleared (#1222).
- Importing a Codex account folder with no legacy `account.json` is treated as a leftover, not a broken account (#1227).
- Test stability: the PTY close-grace and settings recovery-modal tests tolerate load (#1221, #1226).

## [0.13.17]

### Added
- New projects start with Claude Code defaults for the worker and orchestrator (agent, model, effort), set in Settings (#1203, #1207).
- Release downloads use consistent file names with the CPU architecture in every name (#1202).

### Fixed
- Windows beta: the x64 build no longer depends on the host's architecture (#1201).
- If a built-in default model isn't available, spawning falls back to the agent's own model (#1210).
- Spawning says clearly when the project's configured agent is not ready (#1213).
- "Not a git repository" errors now name dubious git ownership when that is the cause (#1204).
- The CLI fails fast instead of hanging when a confirmation prompt has no terminal (#1205, #1209).
- Codex model errors name the rejected model and point to your account or `config.toml` (#1206, #1208).
- Removing a project now deletes its sessions, even when they share history (#1211).
- API errors show their suggested fix in the CLI and the app (#1212).

## [0.13.16]

### Fixed
- Windows beta: daemon requests go over loopback TCP with Node `http`, so the `Origin` header survives (#1198).
- Windows beta: the daemon callers setting says "this computer" instead of "this Mac" (#1199).

## [0.13.15]

### Added
- Inline `[IMGn]` image placeholders in chat, with attachment system text hidden (#1162).
- A pinned "Waiting on you" strip tracks owner asks in chat (#1180) and on mobile (#1182).
- Runs of worker updates fold in the default chat view (#1181).
- The sidebar shows why an idle worker is idle (#1179).
- Artifact directories are grouped by project (#1177).
- A turn that failed on a transient network error is retried automatically (#1166).

### Changed
- `spawn` and `review --model` accept the aliases haiku, sonnet, opus, and fable (#1169).
- Agent prompts keep plans, specs, and screenshots out of repositories (#1170).

### Fixed
- Old chat attachments of ended sessions are swept (#1161).
- Orphaned agent-browser daemons are reaped (#1164).
- Pending plan questions reach the owner on phone and clear once answered (#1167).
- Lane plans show in the lane chat, and the alert opens it (#1172).
- An agent selecting a person-owned browser tab needs a login grant (#1173).
- A killed worker shows a finished state instead of a crash banner (#1174).
- Artifact retention is enforced and empty directories are dropped (#1175).
- Claude's refusal-fallback prompt no longer fails the turn (#1176).
- Plan events reach only the orchestrator that started the plan (#1178).
- Windows beta: the bundled pricing catalog is pinned to LF line endings, and VM prerequisites are handled (#1193).
- Windows beta: Administrators-owned Codex directories are accepted when Tallpine runs elevated (#1194).
- Windows beta: `doctor` runs the Codex canary against the native executable behind the npm shim (#1195).
- The installer re-quits a relaunched app and retakes the install snapshot before retrying (#1196).

## [0.13.13]

### Added
- Image lightbox with paging, zoom, and thumbnails in tool rows (#1144).
- Inline video and audio players in the chat timeline (#1146).
- Copy Markdown and CSV buttons on chat tables (#1143).
- A pinned banner shows your last prompt (#1145).
- Large composer pastes collapse into chips (#1147).
- Reset orchestrator from the tab menu (#1149).
- Large composer images are downscaled, and a drop overlay covers the whole chat pane (#1151).

### Security
- On signed macOS builds, the daemon refuses local processes Tallpine did not start, including a token read from disk or stolen from another session. A desktop-only setting can turn the check off (#1140).

### Changed
- Live tool rows are capped while a turn runs (#1142).

### Fixed
- No false "Answered by X" banner after a model switch or `/clear` (#1141).
- Model picks save on stopped agents, and refused picks are reported (#1148).
- `/clear` in a Claude chat hands over to a fresh context (#1150), and keeps the brief in Codex chats and Terminal Claude (#1154).
- A successor orchestrator adopts messages queued during a handoff (#1152).
- Research mode survives an agent restart (#1157).
- Reviewer session-end hooks no longer make noise after a review ends (#1156).
- An orchestrator whose saved Claude conversation is gone after a restart no longer gets stuck. Reset starts it fresh from its Tallpine notes, and the project row's ⋮ menu offers Reset orchestrator when it has stopped (#1159).

### Internal
- Clearer handoff 409 text and a stop-pick-start restore test (#1153).

## [0.13.11]

### Added
- Cancel a plan from its card, the daemon route, or the CLI (#1126).
- Projects inherit the app-wide default reviewer (#1129).
- `project set-config` sets reasoning effort per role (#1121).
- On mobile, change a project's agent, model, and effort from the phone (#1127), and tap artifact paths in agent replies (#1123).
- Claude sessions cap oversized shell output (#1132).
- Worker reports that arrive close together are batched and delivered in the order they were written (#1134).
- `claude-fable-5-2` is accepted as a spawn, review, and agent model, with pricing (#1118).

### Security
- Security mode: a report-only check records which daemon callers Tallpine did not start. It is off by default and only reports; it blocks nothing (#1120).

### Changed
- Usage discovery no longer rescans Claude project folders for each binding (#1138).
- An idle reviewer is reminded to submit before its pass is failed (#1137).
- The orchestrator is told when a terminal worker blocks on a permission prompt (#1125).

### Fixed
- A replan's planner reads the plan it supersedes (#1130).
- `session get` reports the model actually served after a `/model` switch (#1128).
- Idle chat compaction no longer waits for workers or reviews (#1133).
- The git shim no longer loops through a wrapper git (#1131).
- Open-items holds expire on finished workers (#1122).
- A research agent that keeps its window reports an accurate outcome (#1119).
- A retried chat wake no longer starts inside its backoff window (#1135).

### Internal
- Harness parity matrix and limits documented (#1124); test-only changes (#1136).

## [0.13.10]

### Changed
- Security mode: a cache directory that is a symlink loses write access, because write grants now resolve only the parent path (#1106).
- Security mode with the hardened policy: an auth home that is itself a symlink loses its re-allow, so that harness's sign-in breaks until the path is a real directory (#1106).
- Codex workspace-write: a project registered from a bare repo, a `--separate-git-dir` repo, or a path that is itself a linked worktree loses git access, because the git writable roots are derived only from a normal layout (#1106).
- An ambient-only token for an unlisted ghe.com tenant is no longer sent. The command now fails with a no-token error (#1109).
- Security mode: `git worktree add` under a name shaped like a Tallpine session (`<prefix>-<n>` or `<prefix>-orchestrator`) is denied (#1113).
- Every session's git refuses remote changes and default or `--local` config writes in its registered project, so a linked worktree cannot change the owner's checkout. Codex and Kiro shells can still reach the real git through their rc files, so this guard is not complete there (#1101, #1115).
- A Security mode launch with no run file fails with `POLICY_REQUIRES_FENCE` on Claude terminal, restore, and chat instead of starting unfenced (#1101).

### Security
- Fenced agents can no longer change a preview server's launch config, reach other panes through the tmux socket, or read launch env files (#1096).
- External opens of daemon URLs are gated on loopback TCP (#1098).
- Cloudflared is bumped, debug switches are refused in packaged builds, and exponential regexes are fixed (#1105).
- Fenced agents can no longer plant a `commondir` in the main git dir or reach unfenced git through their own git pointer routes (#1112, #1113).
- Write and re-allow grants no longer follow a planted symlink (#1106).

### Fixed
- Backlog qualifiers placed before a claim cancel it, and auto-close holds expire (#1092). Auto-close also covers items a merged PR claims without linking them (#1111).
- Restart and resume recover or report workers cut off by a real Force Quit (#1108, #1114), and ping agents whose background job survived or was killed by a restart (#1094, #1102).
- A Claude sign-in made through a project-level `CLAUDE_CONFIG_DIR` shows in `agent ls`, the catalog, and task naming (#1097).
- The desktop shell reloads after a renderer or GPU process loss, and logs it (#1104).
- Daemon logs from `slog.Default` go to `daemon.log` (#1110).
- A failed `release-local` build fails loudly (#1095).
- The workspace watcher polls while FSEvents lags (#1099).

### Internal
- Test, CI, and internal-doc changes only (#1093, #1100, #1103, #1107).

## [0.13.9]

### Fixed
- The closed Sessions panel no longer paints under the rail (#1083).
- Install output no longer shows harmless pkgbuild write noise (#1085).
- Auto-close reports the right cause after `pr land --kill-worker` (#1086).
- A failed install names the process that relaunched and changed `ao.db` during the snapshot (#1087).
- Agents left behind when the chat host is killed with SIGKILL are reaped (#1088).

## [0.13.8]

### Changed
- Restart and resume messages name the background jobs a restart killed (#1076).
- Dev mode audit lines state their real scope instead of always saying cross-project (#1073).
- The reviewer sees the backlog item's current done-when (#1077).

### Fixed
- `pr land` dry-run matches the real land for a rebased head (#1074).
- Merging a PR closes a backlog item that has a done-when only if the PR title claims it (#1078).
- Cleanup no longer repeats a warning on every sweep of archived-project sessions (#1075).
- `release-local` notifies `--notify` sessions when the stale-checkout guard refuses (#1079).
- The workspace watcher keeps draining FSEvents while its filter runs git (#1070). This is one part of an ongoing investigation into macOS UI lag and fseventsd growth, which is not resolved.

### Internal
- Test, CI, and internal-doc changes only (#1069, #1071, #1072, #1080, #1081).

## [0.13.7]

### Added
- Pick a project's GitHub account from your signed-in accounts, with clearer repository settings (#1067).
- A busy reviewer queues a rerun instead of dropping it, and resumes after a restart (#1065).

### Changed
- Cleanup tells you when it keeps a worktree (#1063).
- Spawning a backlog item with an unfinished blocker is refused unless you pass `--force` (#1056).

### Fixed
- Daemon git fetch and land run as the project's GitHub account (#1066).
- Reviewer and local CI accounts are chosen per repository, and failures are surfaced (#1050).
- Squash commits keep the PR-body trailers (#1054).
- A project can use a canonical repo URL on a different host, and tracks it (#1060).
- Orchestrators no longer change git remotes or publish to new hosts (#1061).
- Cleanup stops retrying teardown of sessions in archived projects (#1064).
- Workers get branch names Git can create (#1042).
- Plans hold auto-approve for owner-flagged decisions and retire abandoned child tasks on replan (#1041).
- Finished workers with no merged PR are closed (#1039).
- Auto-review follows the project setting for live workers, and test-only paths no longer escalate (#1043).
- Owner messages sent with "last" always resolve to the newest owner message (#1049).
- Sending to a session that needs re-authentication reports unconfirmed delivery (#1048).
- A mid-turn orchestrator is no longer reported as a failed delivery (#1047).
- The rebase warning is skipped when the PR head already contains the merge commit (#1046).
- A worker's undelivered turn result is carried in the close notice (#1045).
- Stale tool-server status clears when a project conversation is rebound (#1044).
- `review ls` shows the branch for no-PR reviews, and land notes local-ahead commits on non-hosted repos (#1059).
- The CLI falls back to loopback TCP when the daemon socket is unreachable (#1057).

### Internal
- Test and CI only: regenerated sqlc models, stabilized flaky tests, and a desktop-dev skill update (#1040, #1051, #1052, #1053, #1055, #1058, #1062).

## [0.13.6]

### Changed
- Updater errors are written to `~/.tallpine/logs/updater.log` (#1037).

### Fixed
- The in-app updater no longer fails with "Cannot read properties of null (reading request)" on every update check (#1037). This affected 0.13.4 and 0.13.5. Installs on those versions must update to 0.13.6 manually once; after that, automatic updates work.

## [0.13.5]

### Added
- Kiro chats detect a failed turn from the session log and report it instead of showing it as complete (#1031).
- A Kiro terminal session shows context usage as a percentage, read from the session directory next to credits (#1033).
- `/compact` is delivered to a Kiro terminal as a raw slash command (#1035).

### Changed
- The sidebar shows a yellow icon for an unanswered orchestrator Needs-you reply (#1025).
- Kiro chats send no effort setting, because kiro-cli 3.0.0 advertises no effort option (#1021).

### Fixed
- Kiro chats can select auto and bypass modes again (#1023).
- A started Kiro chat switches to the terminal UI (#1027).
- The Kiro context meter shows a percentage, not a token count (#1029).
- Manage agents in the agent picker opens Settings > Harnesses (#1022).
- Scrolling the mouse wheel over a long harness model list scrolls that list instead of the page (#1024).
- The desktop app explains a daemon that waits for or is refused the data-dir lock (#1020).
- The local release installer no longer aborts when the app relaunches during the database snapshot, and its undo no longer waits minutes when the daemon is already back (#1034).

## [0.13.4]

### Fixed
- Orchestrators no longer deny a worker's own deletes and writes in its $TMPDIR as outside the workspace; the path is checked and approved (#1013).
- The release .dmg is signed and notarized when published, so Gatekeeper accepts it (#1014).
- The queued-messages dock starts collapsed, so it no longer covers chat text when several messages are queued (#1015).
- The daemon force-exits when shutdown hangs, and a replacement daemon reclaims the data-dir lock from a hung predecessor instead of refusing to start (#1016).
- When the daemon cannot start, for example because the previous daemon still holds the data dir, the desktop app shows what happened, which process it is waiting for, the daemon's error and a Retry button instead of an empty window, and starts again on its own once that process exits (#1020).

## [0.13.3]

### Fixed
- The daemon no longer freezes the first time a session starts a background task (all saves stopped, chats stuck running, Stop and paste dead, restart to an empty window). Regression from 0.13.2 (#1007); fixed in #1011. Upgrading from 0.13.2 is recommended.

## [0.13.2]

### Fixed
- No false "ended on its own" notice when a session's close was caused by Tallpine itself (#1003).
- Right-clicking a path in the chat shows the full context menu again, not only the floating Add to chat action (#1004).
- Orchestrator chats no longer auto-open the Browser from links in their own replies (#1005).
- Running background subagents are shown in the chat (#1007).

### Changed
- Local image paths in chat replies render as inline thumbnails, and a plain click on any other local file path opens it (#1006).

### Internal
- Test-only: reap stale chat-host orphans from hard-killed e2e runs and regenerate a wire-tag golden (#1008, #1009).

## [0.13.1]

### Added
- Pin projects to the top of the sidebar (#985).
- Settings > Reviews holds app-wide defaults that projects inherit: automatic review, planning mode and plan auto-approve; a project can still override each (#958, #959).
- `tallpine project set-config --plan-auto-approve-inherit` clears a project's own plan auto-approve value so it follows the app default (#959).
- Claude Code: per-role plugins and auto-memory settings for orchestrator, worker and reviewer sessions; models the installed Claude Code is too old for are gated (#994, #982); Chat sessions get the same per-role settings, including after a provider switch, and rarely used skills are listed by name only (#1001).
- Update the Codex and Claude Code casks while sessions are running (#984).
- An open local artifact refreshes live when its file changes (#988).
- Mobile: browse, comment on and restore a session's artifacts; paste images into the chat and reviewer composers (#987, #986).
- `tallpine send --relay-owner-message last` passes an owner message between sessions, verified by the daemon (#972).
- `tallpine session land` squashes an approved branch onto its target; a native review also works on a session branch that has no PR (#965, #961).
- Adding a project no longer requires a Git remote (#963).

### Changed
- Auto planning mode plans only work that splits into several PRs; single-PR work goes straight to a worker (#966).
- Local-only projects get prompts that name the local base and never push to a local-folder remote (#960).
- Local builds never self-update (#978).
- Bypass permissions is marked as a risk in the chat composer, and only the selected composer submenu closes (#992).

### Fixed
- The desktop app respawns the daemon after an unexpected exit (#977).
- Stay Awake responds faster and recovers after charging (#993).
- Session cleanup is idempotent, with a reconcile pass and session delete (#983).
- Killing a session waits behind automatic recovery and names the holder (#967); salvaged worktrees are removed (#962).
- Claude Code: tasks start on a renewable expired login and the banner clears once login works; a refused login is shown instead of a silent wait; the "Teach auto mode" dialog is dismissed before launch (#981, #954, #950).
- No "ended on its own" notice for sessions already killed, and no stale app-restart notice for sessions already working again (#998, #997).
- Long conversations load and render within bounds (#980).
- A failed manual review shows its stored reason (#979).
- `tallpine project set-config --config-json` no longer drops fields the CLI does not know (#996).
- A fresh project inherits the daemon default agent (#968).
- Mobile: the closed iOS drawer no longer eats header taps and the app launches on Projects; bubble images open in a viewer that does not freeze iOS taps; the orchestrator composer placeholder names the orchestrator (#973, #991, #990).
- Chat agents load `html_render` and show requested screenshots in chat (#1002).
- Stuck reports no longer press Ctrl-C in terminal orchestrators (#976); chat screenshot requests are routed to render (#975); the orchestrator does owner git chores (#957).

## [0.13.0]

### Added
- Settings shows which GitHub login a project's token really is and warns when it is another account or cannot see the repo (#889).
- Security mode switch (off by default): Settings > Agent policy toggle, per-project inherit/on/off, and a "Not fenced" line in the session inspector for harnesses that cannot be fenced (#886).
- First-run notice that agents act with your permissions (#408).
- `tallpine browser viewport` command (#403).
- "Restart when idle" for a staged update (#400).
- Mobile: new, end and hand off lanes; lane switcher; every orchestrator lane kept per project (#394, #398, #399).
- Click copies links and paths in chat, Cmd+click opens them (#393).
- Salvage and remove dirty worktrees of ended sessions (#392).
- Auto-update from signed GitHub Releases (#385); local releases are notarized and stapled (#383).
- Product renamed to Tallpine: CLI `tallpine` (`tp`), state in `~/.tallpine`, `TALLPINE_*` environment variables, port 3101, `tallpine://` links, runs side by side with the official app (#356, #363, #365, #368). `tallpine migrate-from-vo` migrates earlier data.
- Orchestrator lanes with per-lane report routing, lane picker, End lane, and a cross-lane merge digest (`tallpine merges`) (#329, #330, #331, #333, #361).
- Account pool with placement policy and auto-failover on usage limits, off by default (#282, #291, #296, #298).
- Opt-in orchestrator answers to worker permission prompts; permission-request reports carry the exact command (#302, #304).
- Inbox replaces the bell popover; labelled navigation rail; Backlog lives in the rail; panel switcher in the top bar (#292, #295, #300, #283, #225).
- Backlog run mode and hard delete/purge for closed items (#184, #185, #199).
- Per-project GitHub account selection (#198, #286) and default-branch sanity notice (#287).
- Skills: Settings > Skills, choose which skills to bridge, commit created agent files (#246, #271, #276).
- Chat: context details popover with auto-compaction percent, compaction lifecycle, report cards for automation messages, stop a background task, batched pending messages (#249, #250, #320, #324, #260, #264).
- Per-model token usage per session in API, CLI and popover (#288).
- `tallpine orchestrator handoff` to a fresh orchestrator; `tallpine review wait` (#255, #305).
- Bundled tmux 3.8 (#259).

### Changed
- Upgrade note: a `GH_TOKEN` or `GITHUB_TOKEN` in the daemon environment no longer pins every project to one GitHub account; only `TALLPINE_GITHUB_TOKEN` does. Install and relaunch also strip these variables (#889).
- Projects follow GitHub repository renames; the canonical repo URL is editable (#396).
- `review trigger` refreshes the PR head and refuses a stale `--head` (#397).

### Fixed
- A project's GitHub account no longer gets another account's token when the daemon environment holds `GH_TOKEN` (#889).
- Orphan processes are reaped when a session ends; Go build cache is capped (#391).
- Mobile builds launch on iOS 27 (Expo SDK 58) (#389).
- Migration state stays under `~/.tallpine` (#395).
- Orchestrator-to-orchestrator sends and steers are framed as untrusted (#401).
- Tallpine branding in dialogs, tray, macOS display name, Privacy & Security and mobile pairing (#369, #376, #379, #380).
- `node_modules` symlinks no longer make a worktree dirty (#378).
- Claude family aliases (`sonnet`, `haiku`) accepted at spawn (#371).
- Stale worker reports dropped at delivery (#370).
- Workers interrupted by a daemon restart are resumed; idle workers woken on `changes_requested` (#237, #234).
- Session status dot is red only for failure or blocked (#236).
- Reliable auto-close of backlog items for merged PRs (#228).

### Security
- Bundled helper code signatures are verified before spawn (#406).
- Enterprise agent policy (off by default): permission cap, per-harness environment allowlist, GitHub credentials without env vars, managed policy via MDM, fail-closed on invalid policy (#214, #238, #242, #243, #244, #327, #357).
- Daemon token rotated on every start; data root permissions locked down; Unix sockets owner-checked (#208, #209, #217, #351).
- Remote API routes allowlisted; plain-LAN HTTP refused for agent-driving routes; per-device mobile tokens (#235, #347, #360).
- Electron hardening: fuses, IPC sender checks, CSP, deny-by-default permissions, signed-build checks (#215, #220, #353).
- Reviewers never load repository agent config and never APPROVE on GitHub (#354, #358).
- Worker text reaching orchestrators is framed as untrusted data (#318).
- Agent browsing goes through a resolver proxy with isolated tabs (#223, #227).
