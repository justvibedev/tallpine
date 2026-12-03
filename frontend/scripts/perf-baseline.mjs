#!/usr/bin/env node
// Desktop performance baseline (docs/performance/desktop-baseline.md).
//
//   cd frontend && TALLPINE_ALLOW_UNSIGNED=1 npm run package    # once per build
//   node scripts/perf-baseline.mjs [--runs 5] [--idle-minutes 30] [--only bundle,startup,load,longtasks] [--out <dir>]
//
// Measures, with a scratch HOME and TALLPINE_DATA_DIR (never the live app or ~/.tallpine):
//   bundle     startup JS/CSS bytes per chunk from the built renderer (index.html entry,
//              modulepreload and stylesheet links, plus the static import closure of the
//              root layout and index routes that every launch loads), raw and gzip
//   startup    launch to first window, first shell paint, interactive sidebar; RSS per
//              Electron process and the daemon tree; main-process CPU over a 60 s idle window
//   load       RSS after opening 5 chat sessions + 3 terminals + 1 browser view, then after
//              --idle-minutes idle, with main-process CPU over the last 5 idle minutes
//   longtasks  renderer long-task time while streaming (e2e/perf/streaming-long-tasks.spec.ts)
// Each metric runs --runs times and reports median and p90 (linear interpolation).
//
// Packaged builds refuse debugging switches, so the app runs the packaged build's own
// bundle (.vite/, produced by `npm run package`) and daemon binary under the stock
// Electron binary of the same version, which Playwright can attach to. Chat sessions
// use the scripted fake ACP agent (backend/internal/cli/testdata/fakeacp): no
// credentials, no network, no token spend.
import { _electron as electron } from "playwright";
import { execFileSync, spawn } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import zlib from "node:zlib";
import { descendants, guardScratch, killTree, psRss, reapScratch, track } from "./perf-baseline-process.mjs";

const frontend = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const repoRoot = path.resolve(frontend, "..");
const opts = parseArgs(process.argv.slice(2));
const appBundle = path.resolve(opts.app ?? path.join(frontend, "out", `Tallpine-${process.platform}-${process.arch}`, "Tallpine.app"));
const daemonBin = path.join(appBundle, "Contents", "Resources", "daemon", "tallpine");
const electronBin = path.join(frontend, "node_modules", "electron", "dist", "Electron.app", "Contents", "MacOS", "Electron");
const out = path.resolve(opts.out ?? fs.mkdtempSync(path.join(os.tmpdir(), "tallpine-perf-")));
fs.mkdirSync(out, { recursive: true });
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const log = (...args) => console.error(`[perf ${new Date().toISOString().slice(11, 19)}]`, ...args);

function parseArgs(argv) {
	const o = { runs: 5, idleMinutes: 30, only: ["bundle", "startup", "load", "longtasks"] };
	for (let i = 0; i < argv.length; i++) {
		const [k, v] = [argv[i], argv[i + 1]];
		if (k === "--runs") (o.runs = Number(v)), i++;
		else if (k === "--idle-minutes") (o.idleMinutes = Number(v)), i++;
		else if (k === "--only") (o.only = v.split(",")), i++;
		else if (k === "--out") (o.out = v), i++;
		else if (k === "--app") (o.app = v), i++;
		else throw new Error(`unknown argument ${k}`);
	}
	return o;
}

export function stats(values) {
	const v = values.filter((x) => Number.isFinite(x)).sort((a, b) => a - b);
	if (!v.length) return null;
	const at = (q) => {
		const i = q * (v.length - 1);
		const lo = Math.floor(i);
		return v[lo] + (v[Math.min(lo + 1, v.length - 1)] - v[lo]) * (i - lo);
	};
	return { n: v.length, median: at(0.5), p90: at(0.9), min: v[0], max: v[v.length - 1] };
}

function freePort() {
	return new Promise((resolve) => {
		const s = net.createServer();
		s.listen(0, "127.0.0.1", () => {
			const { port } = s.address();
			s.close(() => resolve(port));
		});
	});
}

function machine() {
	const sh = (cmd, args) => {
		try {
			return execFileSync(cmd, args, { encoding: "utf8" }).trim();
		} catch {
			return null;
		}
	};
	return {
		cpuModel: os.cpus()[0]?.model,
		logicalCpus: os.cpus().length,
		memoryGiB: Math.round(os.totalmem() / 2 ** 30),
		os: `${sh("sw_vers", ["-productName"]) ?? os.type()} ${sh("sw_vers", ["-productVersion"]) ?? os.release()} ${os.arch()}`,
		node: process.version,
		electron: JSON.parse(fs.readFileSync(path.join(frontend, "node_modules", "electron", "package.json"), "utf8")).version,
		commit: sh("git", ["-C", repoRoot, "rev-parse", "HEAD"]),
		dirty: Boolean(sh("git", ["-C", repoRoot, "status", "--porcelain", "--untracked-files=no"])),
		timestamp: new Date().toISOString(),
	};
}

// --- bundle -----------------------------------------------------------------

function bundle() {
	const dir = path.join(frontend, ".vite", "renderer", "main_window");
	const html = fs.readFileSync(path.join(dir, "index.html"), "utf8");
	const refs = new Set();
	for (const m of html.matchAll(/<(?:script|link)\b[^>]*?(?:src|href)="([^"]+\.(?:js|css))"/g)) refs.add(m[1].replace(/^\.?\//, ""));
	const size = (rel) => {
		const buf = fs.readFileSync(path.join(dir, rel));
		return { file: rel, bytes: buf.length, gzipBytes: zlib.gzipSync(buf).length };
	};
	const startup = [...refs].map(size).sort((a, b) => b.bytes - a.bytes);
	const all = fs.readdirSync(path.join(dir, "assets")).filter((f) => /\.(js|css)$/.test(f)).map((f) => size(`assets/${f}`));
	const sum = (list, ext) => list.filter((c) => c.file.endsWith(ext)).reduce((s, c) => s + c.bytes, 0);
	// The root layout and index routes are lazy chunks, so index.html does not list them, but
	// every launch loads them: add their static import closure for the real startup JS.
	const imports = (file) => [...fs.readFileSync(path.join(dir, "assets", file), "utf8").matchAll(/(?:from|import)\s*["']\.\/([^"']+\.js)["']/g)].map((m) => m[1]);
	const roots = [...[...refs].filter((r) => r.endsWith(".js")).map((r) => path.basename(r)), ...fs.readdirSync(path.join(dir, "assets")).filter((f) => /^_shell-[^.]*\.js$|^_shell\.index-[^.]*\.js$/.test(f))];
	const closure = new Set();
	for (const stack = [...roots]; stack.length; ) {
		const f = stack.pop();
		if (closure.has(f)) continue;
		closure.add(f);
		stack.push(...imports(f));
	}
	const routeClosure = [...closure].map((f) => size(`assets/${f}`));
	return {
		startupRouteJsChunks: routeClosure.length,
		startupRouteJsBytes: sum(routeClosure, ".js"),
		startupRouteJsGzipBytes: routeClosure.reduce((s, c) => s + c.gzipBytes, 0),
		startupRouteLargest: routeClosure.sort((a, b) => b.bytes - a.bytes).slice(0, 12),
		startupChunks: startup,
		startupJsBytes: sum(startup, ".js"),
		startupCssBytes: sum(startup, ".css"),
		allJsBytes: sum(all, ".js"),
		allCssBytes: sum(all, ".css"),
		largestChunks: all.sort((a, b) => b.bytes - a.bytes).slice(0, 15),
	};
}

// --- scratch install ----------------------------------------------------------

async function prepare() {
	const s = Object.fromEntries(["home", "bin", "ctl", "repo", "data", "electron"].map((d) => [d, path.join(out, "install", d)]));
	for (const d of Object.values(s)) fs.mkdirSync(d, { recursive: true });
	s.runFile = path.join(out, "install", "running.json");
	s.fakeACP = path.join(s.bin, "fakeacp");
	if (!fs.existsSync(s.fakeACP)) {
		log("building fakeacp");
		execFileSync(path.join(repoRoot, "scripts", "go"), ["build", "-o", s.fakeACP, "./internal/cli/testdata/fakeacp"], { cwd: path.join(repoRoot, "backend"), stdio: "inherit" });
	}
	// Stand-ins so binary resolution succeeds without touching real CLIs or logging in
	// anywhere. The daemon takes PATH from an interactive login shell, which reads the
	// scratch HOME's rc files, so those put the stub bin first.
	for (const tool of ["claude", "gh", "glab"]) fs.writeFileSync(path.join(s.bin, tool), "#!/bin/sh\nexit 1\n", { mode: 0o755 });
	const rc = `export PATH="${s.bin}:$PATH"\n`;
	for (const f of [".zshrc", ".zprofile", ".bash_profile", ".bashrc"]) fs.writeFileSync(path.join(s.home, f), rc);
	if (!fs.existsSync(path.join(s.repo, ".git"))) {
		const git = (...a) => execFileSync("git", ["-C", s.repo, "-c", "user.name=perf", "-c", "user.email=perf@example.invalid", ...a]);
		git("init", "-q", "-b", "main");
		fs.writeFileSync(path.join(s.repo, "README.md"), "# perf baseline fixture\n");
		git("add", "-A");
		git("commit", "-qm", "init");
	}
	s.port = await freePort();
	const page = "<!doctype html><title>perf page</title><h1>Perf baseline page</h1><p>" + "Lorem ipsum dolor sit amet. ".repeat(200) + "</p>";
	s.server = http.createServer((_, res) => res.end(page)).listen(0, "127.0.0.1");
	await new Promise((r) => s.server.once("listening", r));
	s.pageURL = `http://127.0.0.1:${s.server.address().port}/`;
	s.env = {
		PATH: `${s.bin}:/usr/bin:/bin:/usr/sbin:/sbin`,
		HOME: s.home,
		TMPDIR: os.tmpdir(),
		LANG: "en_US.UTF-8",
		TALLPINE_DATA_DIR: s.data,
		TALLPINE_RUN_FILE: s.runFile,
		TALLPINE_PORT: String(s.port),
		TALLPINE_DEV_ELECTRON_DIR: s.electron,
		TALLPINE_DISABLE_RELOCATION: "1",
		TALLPINE_ALLOWED_ORIGINS: "app://renderer",
		TALLPINE_DEV_DAEMON_BINARY: daemonBin,
		TALLPINE_CLAUDE_ACP_COMMAND: s.fakeACP,
		TALLPINE_FAKEACP_DIR: s.ctl,
		// Never steal focus or ask on quit: the app runs as an accessory app with no Dock
		// icon and inactive windows (src/main/test-background.ts, B896).
		TALLPINE_TEST_BACKGROUND: "1",
	};
	return s;
}

const cli = (s, ...args) => execFileSync(daemonBin, args, { env: s.env, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });

// --- app driving ---------------------------------------------------------------

async function launch(s) {
	const t0 = performance.now();
	const wall0 = Date.now();
	const app = await electron.launch({ executablePath: electronBin, args: [frontend], env: s.env, timeout: 120_000 });
	track(app.process().pid);
	try {
		return await measureLaunch(app, t0, wall0);
	} catch (e) {
		await close(s, app);
		throw e;
	}
}

async function measureLaunch(app, t0, wall0) {
	const page = await app.firstWindow();
	const window = performance.now() - t0;
	await page.locator('nav[aria-label="Main navigation"]').waitFor({ timeout: 60_000 });
	const shell = performance.now() - t0;
	await page.getByText("perf-repo", { exact: false }).first().waitFor({ timeout: 90_000 });
	const sidebar = performance.now() - t0;
	const { fcp, visibility } = await page.evaluate(() => {
		const e = performance.getEntriesByName("first-contentful-paint")[0];
		return { fcp: e ? performance.timeOrigin + e.startTime : null, visibility: document.visibilityState };
	});
	return { app, page, times: { windowMs: window, firstContentfulPaintMs: fcp ? fcp - wall0 : null, shellMs: shell, sidebarMs: sidebar, visibility } };
}

async function dismissNotices(page) {
	// The first-run notice can mount a few seconds after the shell; give it time.
	const notice = page.getByRole("button", { name: "I understand" });
	await notice.first().waitFor({ timeout: 4000 }).catch(() => undefined);
	if (await notice.count()) await notice.first().click().catch(() => undefined);
	const dialog = page.getByRole("button", { name: "Close new project dialog" });
	if (await dialog.count()) await dialog.first().click().catch(() => undefined);
}

function daemonTree(s) {
	let pid;
	try {
		pid = JSON.parse(fs.readFileSync(s.runFile, "utf8")).pid;
	} catch {
		return null;
	}
	const rss = psRss();
	const tree = descendants(pid);
	const at = (p) => rss.get(p) ?? 0;
	return { pid, daemonMB: at(pid) / 1024, treeMB: tree.reduce((sum, p) => sum + at(p), 0) / 1024, processes: tree.length };
}

async function memory(s, app) {
	const metrics = await app.evaluate(({ app: a }) => a.getAppMetrics().map((m) => ({ type: m.type, pid: m.pid, kb: m.memory.workingSetSize })));
	const byType = {};
	for (const m of metrics) byType[m.type] = (byType[m.type] ?? 0) + m.kb / 1024;
	const electronMB = metrics.reduce((sum, m) => sum + m.kb / 1024, 0);
	return { electronMB, processCount: metrics.length, byTypeMB: byType, processes: metrics, daemon: daemonTree(s) };
}

async function mainCpuPercent(app, ms) {
	const read = () => app.evaluate(({ app: a }) => a.getAppMetrics().find((m) => m.type === "Browser")?.cpu.cumulativeCPUUsage ?? null);
	const a = await read();
	await sleep(ms);
	const b = await read();
	return a == null || b == null ? null : ((b - a) / (ms / 1000)) * 100;
}

// Ends a launched app by killing its process tree by PID, never by quitting (see
// perf-baseline-process.mjs), then the detached hosts started from this scratch install.
async function close(s, app) {
	const pid = app.process().pid;
	if (pid) killTree(pid);
	for (let i = 0; i < 3; i++) {
		reapScratch(path.join(out, "install"));
		await sleep(500);
	}
}

async function warmup(s) {
	log("warm-up launch (first run initialises the scratch data dir)");
	const app = await electron.launch({ executablePath: electronBin, args: [frontend], env: s.env, timeout: 120_000 });
	track(app.process().pid);
	try {
		const page = await app.firstWindow();
		await page.locator('nav[aria-label="Main navigation"]').waitFor({ timeout: 90_000 });
		for (let i = 0; i < 60; i++) {
			try {
				if (cli(s, "status", "--json").includes('"ready"')) break;
			} catch {}
			await sleep(1000);
		}
		try {
			cli(s, "project", "add", "--path", s.repo, "--id", "perf-repo", "--name", "perf-repo");
		} catch (e) {
			if (!/exists|ALREADY_REGISTERED/.test(String(e.stderr))) throw e;
		}
		await sleep(3000);
		await dismissNotices(page);
		await sleep(2000);
		await page.screenshot({ path: path.join(out, "warmup.png") });
	} finally {
		await close(s, app);
	}
}

async function startupRun(s, i) {
	const { app, page, times } = await launch(s);
	try {
		await dismissNotices(page);
		await sleep(10_000);
		const mem = await memory(s, app);
		const cpu = await mainCpuPercent(app, 60_000);
		log(`startup run ${i}: sidebar ${times.sidebarMs.toFixed(0)} ms, electron ${mem.electronMB.toFixed(0)} MB, main cpu ${cpu?.toFixed(2)}%`);
		return { ...times, memory: mem, mainIdleCpuPercent: cpu };
	} finally {
		await close(s, app);
	}
}

async function openLoad(s, page) {
	const sessions = [];
	for (let k = 0; k < 5; k++) {
		const outText = cli(s, "spawn", "--project", "perf-repo", "--kind", "worker", "--mode", "chat", "--harness", "claude-code", "--skip-agent-check", "--name", `perf-${Date.now()}-${k}`, "--prompt", "perf baseline hello");
		const id = outText.split("\n").map((l) => l.trim().split(/\s+/)).find((f) => f[0] === "spawned")?.[2];
		if (!id) throw new Error(`spawn output: ${outText}`);
		sessions.push(id);
	}
	for (const id of sessions) {
		await page.evaluate((h) => (location.hash = h), `#/projects/perf-repo/sessions/${id}`);
		await page.locator('[contenteditable="true"]').first().waitFor({ timeout: 60_000 });
		await sleep(1500);
	}
	// Three standalone shell terminals from the terminals view's New terminal button (a
	// click, not the app menu accelerator, which would need OS focus these runs never
	// take). Terminals opened through the daemon API alone are not listed in the view.
	await dismissNotices(page);
	await page.evaluate(() => (location.hash = "#/terminals"));
	for (let k = 0; k < 3; k++) {
		await page.getByRole("button", { name: "New terminal" }).first().click({ timeout: 30_000 });
		await page.locator(".xterm:visible").first().waitFor({ timeout: 30_000 });
		await sleep(1000);
	}
	await sleep(3000);
	const last = sessions[sessions.length - 1];
	await page.evaluate((h) => (location.hash = h), `#/projects/perf-repo/sessions/${last}`);
	// Opening a session leaves the inspector closed; Browser is a tab in it (e2e/support/open-inspector.ts).
	const toggle = page.getByTestId("sidebar-toggle");
	await toggle.waitFor({ timeout: 30_000 });
	if ((await toggle.getAttribute("aria-pressed")) !== "true") await toggle.click();
	await page.locator("#inspector").getByRole("tab", { name: "Browser" }).click({ timeout: 30_000 });
	const bar = page.getByTestId("browser-address-bar").locator("input").first();
	await bar.click();
	await bar.fill(s.pageURL);
	await bar.press("Enter");
	await sleep(5000);
	// Leave the browser and terminals hidden behind a chat view, as in normal use.
	await page.evaluate((h) => (location.hash = h), `#/projects/perf-repo/sessions/${sessions[0]}`);
	return sessions;
}

async function loadRun(s, i) {
	const { app, page } = await launch(s);
	let sessions = [];
	try {
		await dismissNotices(page);
		sessions = await openLoad(s, page).catch(async (e) => {
			await page.screenshot({ path: path.join(out, `load-error-${i}.png`) }).catch(() => undefined);
			throw e;
		});
		await sleep(10_000);
		const loaded = await memory(s, app);
		await page.screenshot({ path: path.join(out, `load-${i}.png`) });
		log(`load run ${i}: electron ${loaded.electronMB.toFixed(0)} MB, ${loaded.processCount} processes, daemon tree ${loaded.daemon?.treeMB.toFixed(0)} MB`);
		const result = { loaded };
		if (opts.idleMinutes > 0) {
			const idleMs = opts.idleMinutes * 60_000;
			const window = Math.min(5 * 60_000, idleMs);
			await sleep(idleMs - window);
			result.mainIdleCpuPercent = await mainCpuPercent(app, window);
			result.idle = await memory(s, app);
			log(`idle run ${i}: electron ${result.idle.electronMB.toFixed(0)} MB, main cpu ${result.mainIdleCpuPercent?.toFixed(2)}%`);
		}
		return result;
	} finally {
		for (const id of sessions) {
			try {
				cli(s, "session", "kill", id);
			} catch (e) {
				log(`kill ${id}: ${String(e.stderr ?? e).trim()}`);
			}
		}
		await close(s, app);
	}
}

function longtasks() {
	const dir = path.join(out, "longtasks");
	fs.rmSync(dir, { recursive: true, force: true });
	return freePort().then(
		(port) =>
			new Promise((resolve, reject) => {
				const child = spawn("npx", ["playwright", "test", "e2e/perf", "--workers=1", `--repeat-each=${opts.runs}`], {
					cwd: frontend,
					stdio: ["ignore", "inherit", "inherit"],
					env: { ...process.env, TALLPINE_PERF_BENCH: "1", TALLPINE_PERF_DIR: dir, TALLPINE_E2E_PORT: String(port), CI: "true" },
				});
				child.on("exit", (code) => {
					if (code !== 0) return reject(new Error(`playwright exited ${code}`));
					resolve(fs.readdirSync(dir).map((f) => JSON.parse(fs.readFileSync(path.join(dir, f), "utf8"))));
				});
			}),
	);
}

function summarize(results) {
	const rows = [];
	const add = (metric, values, unit) => rows.push({ metric, unit, ...stats(values) });
	const st = results.startup ?? [];
	add("launch to first window", st.map((r) => r.windowMs), "ms");
	add("launch to first contentful paint", st.map((r) => r.firstContentfulPaintMs), "ms");
	add("launch to shell visible", st.map((r) => r.shellMs), "ms");
	add("launch to interactive sidebar", st.map((r) => r.sidebarMs), "ms");
	add("RSS after startup: Electron total", st.map((r) => r.memory.electronMB), "MB");
	for (const type of ["Browser", "Tab", "GPU", "Utility"]) add(`RSS after startup: ${type}`, st.map((r) => r.memory.byTypeMB[type]), "MB");
	add("RSS after startup: daemon tree", st.map((r) => r.memory.daemon?.treeMB), "MB");
	add("main-process CPU, 60 s idle after startup", st.map((r) => r.mainIdleCpuPercent), "%");
	const ld = results.load ?? [];
	for (const [phase, label] of [["loaded", "after 5 chats + 3 terminals + 1 browser"], ["idle", `after ${opts.idleMinutes} min idle`]]) {
		const runs = ld.filter((r) => r[phase]);
		add(`RSS ${label}: Electron total`, runs.map((r) => r[phase].electronMB), "MB");
		for (const type of ["Browser", "Tab", "GPU", "Utility"]) add(`RSS ${label}: ${type}`, runs.map((r) => r[phase].byTypeMB[type]), "MB");
		add(`RSS ${label}: daemon tree`, runs.map((r) => r[phase].daemon?.treeMB), "MB");
		add(`Electron processes ${label}`, runs.map((r) => r[phase].processCount), "count");
	}
	add(`main-process CPU, last 5 min of ${opts.idleMinutes} min idle`, ld.map((r) => r.mainIdleCpuPercent), "%");
	for (const w of ["streaming", "events"]) {
		const lt = (results.longtasks ?? []).filter((r) => r.workload === w).map((r) => r.result);
		add(`long-task total while ${w} (5 bursts)`, lt.map((r) => r.longTaskTotalMs), "ms");
		add(`long-task max while ${w}`, lt.map((r) => r.longTaskMaxMs), "ms");
	}
	return rows.filter((r) => r.n);
}

async function main() {
	log(`output ${out}`);
	const results = { machine: machine(), options: opts };
	if (opts.only.includes("bundle")) results.bundle = bundle();
	if (opts.only.includes("startup") || opts.only.includes("load")) {
		for (const f of [electronBin, daemonBin]) if (!fs.existsSync(f)) throw new Error(`missing ${f}: run 'TALLPINE_ALLOW_UNSIGNED=1 npm run package' and 'node node_modules/electron/install.js'`);
		guardScratch(path.join(out, "install"));
		const s = await prepare();
		try {
			await warmup(s);
			if (opts.only.includes("startup")) {
				results.startup = [];
				for (let i = 0; i < opts.runs; i++) results.startup.push(await startupRun(s, i));
			}
			if (opts.only.includes("load")) {
				results.load = [];
				for (let i = 0; i < opts.runs; i++) results.load.push(await loadRun(s, i));
			}
		} finally {
			s.server.close();
		}
	}
	if (opts.only.includes("longtasks")) results.longtasks = await longtasks();
	results.summary = summarize(results);
	fs.writeFileSync(path.join(out, "results.json"), `${JSON.stringify(results, null, 2)}\n`);
	const f = (x) => (x == null ? "" : x >= 100 ? x.toFixed(0) : x.toFixed(1));
	console.log("| Metric | Unit | Median | p90 | Min | Max | n |\n| --- | --- | ---: | ---: | ---: | ---: | ---: |");
	for (const r of results.summary) console.log(`| ${r.metric} | ${r.unit} | ${f(r.median)} | ${f(r.p90)} | ${f(r.min)} | ${f(r.max)} | ${r.n} |`);
	if (results.bundle) {
		console.log("\n| Startup chunk | Bytes | Gzip |\n| --- | ---: | ---: |");
		for (const c of results.bundle.startupChunks) console.log(`| ${c.file} | ${c.bytes} | ${c.gzipBytes} |`);
	}
	log(`wrote ${path.join(out, "results.json")}`);
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
	main().catch((e) => {
		console.error(e);
		process.exit(1);
	});
}
