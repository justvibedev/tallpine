// Process control for scripts/perf-baseline.mjs: launches that never take focus and
// teardown that never quits.
//
// Owner rule: a measured app must stay fully in the background (no activation, no Dock
// icon, no focus) and must end by being killed, never quit: app.close/Cmd-Q with sessions
// running opens a confirmation dialog on the user's screen.
import { execFileSync } from "node:child_process";

function psRows(fields) {
	return execFileSync("ps", ["-axo", fields], { encoding: "utf8" })
		.trim()
		.split("\n")
		.map((l) => l.trim().split(/\s+/).map(Number));
}

/** Resident set size in KB by pid. */
export function psRss() {
	return new Map(psRows("pid=,rss=").map(([pid, rss]) => [pid, rss]));
}

/** root and every process below it. */
export function descendants(root) {
	const rows = psRows("pid=,ppid=");
	const tree = new Set([root]);
	for (let grew = true; grew; ) {
		grew = false;
		for (const [p, pp] of rows) if (tree.has(pp) && !tree.has(p)) tree.add(p), (grew = true);
	}
	return [...tree];
}

const launched = new Set();

/** Registers a launched app so it is killed even if the script dies. */
export function track(pid) {
	if (pid) launched.add(pid);
}

/** SIGKILLs pid and its descendants, leaves first. */
export function killTree(pid) {
	for (const p of descendants(pid).reverse()) {
		try {
			process.kill(p, "SIGKILL");
		} catch {}
	}
	launched.delete(pid);
}

const scratchDirs = new Set();

/** SIGKILLs every process whose command line carries dir (detached daemon, chat and pty hosts). */
export function reapScratch(dir) {
	for (let i = 0; i < 2; i++) {
		try {
			execFileSync("pkill", ["-9", "-f", dir]);
		} catch {}
	}
}

/** Makes the exit handler reap dir too, so a failed run never leaves a scratch daemon behind. */
export function guardScratch(dir) {
	scratchDirs.add(dir);
}

process.on("exit", () => {
	for (const pid of launched) killTree(pid);
	for (const dir of scratchDirs) reapScratch(dir);
});
for (const signal of ["SIGINT", "SIGTERM", "SIGHUP"]) process.on(signal, () => process.exit(130));
