#!/usr/bin/env node
// Fails when a changed frontend file exports something nothing imports (dead-code
// rule, AGENTS.md "Code health rules"). Runs knip --include exports over the whole
// frontend project (frontend/knip.json) and reports only issues in the files given
// on the command line, so a branch is judged by what it touched.
//
//   node frontend/scripts/check-unused-exports.mjs <file>...   (repo- or frontend-relative)
//   node frontend/scripts/check-unused-exports.mjs --all       (every file)
//
// make lint-changed (scripts/verify.d/lint-extra.sh) passes the changed frontend files.
// shadcn kit re-exports under src/renderer/components/ui/ are ignored in knip.json.
import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const frontend = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const args = process.argv.slice(2);
const all = args.includes("--all");
const wanted = new Set(
	args
		.filter((arg) => arg !== "--all")
		.map((arg) => path.relative(frontend, path.resolve(arg.startsWith("frontend/") ? path.dirname(frontend) : process.cwd(), arg))),
);
if (!all && wanted.size === 0) process.exit(0);

const knip = path.join(frontend, "node_modules", ".bin", "knip");
if (!existsSync(knip)) {
	console.error("check-unused-exports: knip is not installed; run npm ci in frontend/");
	process.exit(1);
}

// --no-gitignore: knip run from frontend/ applies the root .gitignore's frontend/daemon/
// as daemon/ at any depth, which hides src/main/daemon/ and reports false positives.
let raw;
try {
	raw = execFileSync(knip, ["--no-gitignore", "--include", "exports", "--reporter", "json", "--no-progress"], {
		cwd: frontend,
		encoding: "utf8",
		maxBuffer: 64 << 20,
	});
} catch (error) {
	// knip exits 1 when it found issues; the JSON report is still on stdout.
	raw = error.stdout;
	if (!raw) throw error;
}

const found = [];
for (const issue of JSON.parse(raw).issues ?? []) {
	if (!all && !wanted.has(issue.file)) continue;
	for (const item of issue.exports ?? []) found.push(`frontend/${issue.file}:${item.line}: ${item.name}`);
}
if (found.length > 0) {
	console.error(found.join("\n"));
	console.error(
		`check-unused-exports: ${found.length} export(s) nothing imports. Delete the dead code, or drop the export keyword if the file still uses it (AGENTS.md, dead code).`,
	);
	process.exit(1);
}
console.log(`check-unused-exports: no unused exports in ${all ? "the frontend" : `${wanted.size} changed file(s)`}`);
