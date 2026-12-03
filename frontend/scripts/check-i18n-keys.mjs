#!/usr/bin/env node
// Fails on an English catalog key that nothing uses, and on a key filed in the
// wrong namespace file. Run from anywhere: `node frontend/scripts/check-i18n-keys.mjs`
// (make lint runs it through scripts/verify.d/lint-extra.sh).
//
// A key is used when its exact text, or its base without a plural suffix
// (_one/_other) or a declared context suffix (CONTEXTS), appears as a quoted
// string in non-test source, or when it
// matches a DYNAMIC_KEYS pattern: code that builds keys at runtime declares the
// shape here, with the file that builds it. Delete a key with the UI that used it.
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import { pathToFileURL } from "node:url";
import { EN_CATALOG_DIR, FRONTEND_DIR, enNamespaceFiles, loadEnCatalog } from "./i18n-catalog.mjs";

/**
 * Keys built at runtime. `*` matches part of one key segment (no dots); `**`
 * matches anything, dots included. Every pattern must match at least one key.
 */
export const DYNAMIC_KEYS = [
	["automations.filter.*", "AutomationsView.tsx"],
	["automations.frequency.*", "AutomationsView.tsx"],
	["automations.weekday.*", "AutomationsView.tsx"],
	["backlog.empty.*", "backlog/BacklogEmptyState.tsx"],
	["backlog.filter.*", "backlog/BacklogToolbar.tsx"],
	["backlog.link.kind.*", "backlog/BacklogLinkRow.tsx, BacklogLinkAdd.tsx"],
	["backlog.origin.*", "backlog/BacklogOrigin.tsx"],
	["backlog.pr.state.*", "backlog/BacklogLinkRow.tsx"],
	["backlog.run.item.*", "backlog/BacklogRunItemStatus.tsx"],
	["backlog.run.planStatus.*", "backlog/BacklogRunItemRow.tsx"],
	["backlog.run.status.*", "backlog/BacklogRunCard.tsx"],
	["backlog.scope.*", "backlog/BacklogScopeSelect.tsx and the run card and dialog"],
	["backlog.state.*", "backlog/BacklogRow.tsx, BacklogDetail.tsx"],
	["backlog.toast.*", "backlog/BacklogActions.tsx"],
	["chat.automation.*", "chat/AutomationMessage.tsx"],
	["chat.startup.status.*", "chat/SessionStartup.tsx"],
	["chat.startup.step.*", "chat/SessionStartup.tsx"],
	["contextMeter.details.compaction.*", "chat/compactionLine.ts"],
	["files.changes.empty.*", "diffs/workspace-review/useReviewPaneActions.tsx"],
	["files.status.*", "workspace-diff/DiffChrome.tsx"],
	["importAo.status.*", "settings/ImportFromOfficialDialog.tsx"],
	["mobile.keepAwake.lidReason.*", "settings/mobile/RemoteAccessSection.tsx"],
	["mobile.reachable.*", "settings/mobile/RemoteAccessSection.tsx"],
	["pageMenu.*", "main/browser-view-host/context-menu.ts"],
	["planCard.commentOutcome.*", "plan/PlanReviewBody.tsx"],
	["planCard.status.*", "plan/PlanCard.tsx, backlog/BacklogPlanSection.tsx"],
	["settings.accountPool.**", "label keys sent by the daemon (backend/internal/agentpolicy/rules/accountpool)"],
	["settings.agentAccounts.adopt.state.*", "settings/AgentAccountAdoptProgress.tsx"],
	["settings.agentPolicy.**", "label keys sent by the daemon (backend/internal/agentpolicy/rules/*)"],
	["settings.browserImport.progress.*", "settings/BrowserImportDialog.tsx"],
	["settings.codexAccounts.switch.*", "settings/CodexAccountsSection.tsx"],
	["settings.instructions.app.rules.*", "settings/InstructionsAndSkillsAppSection.tsx"],
	["settings.instructions.effect.*", "project-settings/SkillRoleRow.tsx"],
	["settings.instructions.role.*", "project-settings/SkillRoleRow.tsx and the instructions sections"],
	["settings.models.*Mode", "settings/ProjectAgentRoleControls.tsx"],
	["settings.models.*Model", "settings/ProjectAgentRoleControls.tsx"],
	["settings.models.*Role", "settings/ProjectAgentRoleControls.tsx, ProjectSettingsEditor.tsx"],
	["settings.project.*Paths", "ProjectScriptsSettings.tsx"],
	["settings.project.*ShellHint", "ProjectScriptsSettings.tsx"],
	["settings.project.*SourcePath", "ProjectScriptsSettings.tsx"],
	["settings.project.*Step", "ProjectScriptsSettings.tsx"],
	["settings.project.*WorktreePath", "ProjectScriptsSettings.tsx"],
	["settings.project.githubAccountCheck.*", "ProjectGitHubAccountCheck.tsx"],
	["settings.project.sessionMode.*", "project-settings/ProjectSessionModeRow.tsx"],
	["settings.project.skills.custom.*", "project-settings/CustomSkillsSection.tsx"],
	["settings.project.skills.offer.*", "ProjectSkillsSettings.tsx, SkillsOfferDialog.tsx"],
	["settings.project.skills.status.*", "ProjectSkillsSettings.tsx"],
	["settings.reviews.defaultRole.*Agent.description", "settings/DefaultRoleRows.tsx"],
	["settings.reviews.defaultRole.*Agent.label", "settings/DefaultRoleRows.tsx"],
	["settings.reviews.defaultRole.*Model.label", "settings/DefaultRoleRows.tsx"],
	["settings.security.mode.*.label", "settings/SecurityModeChoice.tsx"],
	["settings.security.mode.*.line1", "settings/SecurityModeChoice.tsx"],
	["settings.security.mode.*.line2", "settings/SecurityModeChoice.tsx"],
	["settings.storageUsage.age.*", "settings/StorageEntryRow.tsx"],
	["settings.storageUsage.category.*", "settings/StorageSection.tsx"],
	["settings.storageUsage.state.*", "settings/StorageEntryRow.tsx, StorageSection.tsx"],
	["shell.memoryCategory.*", "session-memory/ProcessRows.tsx"],
	["shell.memoryCategoryHint.*", "session-memory/ProcessRows.tsx"],
	["shell.memoryState.*", "session-memory/AppMemoryIndicator.tsx"],
];

/**
 * i18next context values the code passes (`t(key, { context })` resolves
 * `key_<context>`), with the file that passes them.
 */
export const CONTEXTS = [["mac", "renderer/lib/this-computer.ts"]];

/** Source trees whose quoted strings count as key references (tests excluded). */
export const SOURCE_ROOTS = ["frontend/src", "packages/product-ui/src", "packages/shared"];
const SKIPPED_DIRS = new Set(["node_modules", "dist", "out"]);
const SKIPPED_PATHS = [/^frontend\/src\/docs\//, /^frontend\/src\/renderer\/i18n\/en\//];
const TEST_FILE = /(\.test\.|\.spec\.|\.integration\.|\/test\/|\/test-fixtures\/|\/__tests__\/)/;
const SOURCE_FILE = /\.(ts|tsx|mts|cts|js|mjs|cjs)$/;
const PLURAL_SUFFIX = /_(zero|one|two|few|many|other)$/;

/** The key itself and the bases it may be looked up by (plural and context suffixes removed). */
function lookupForms(key, contexts) {
	const forms = [key];
	const base = key.replace(PLURAL_SUFFIX, "");
	if (base !== key) forms.push(base);
	for (const form of [...forms]) {
		for (const [context] of contexts) if (form.endsWith(`_${context}`)) forms.push(form.slice(0, -context.length - 1));
	}
	return forms;
}

function patternRegExp(pattern) {
	const body = pattern
		.split(/(\*\*|\*)/)
		.map((part) => (part === "**" ? ".+" : part === "*" ? "[\\w-]+" : part.replace(/[.+?^${}()|[\]\\]/g, "\\$&")))
		.join("");
	return new RegExp(`^${body}$`);
}

function sourceFiles(repoRoot) {
	const files = [];
	const walk = (dir) => {
		for (const name of readdirSync(dir)) {
			if (SKIPPED_DIRS.has(name)) continue;
			const path = join(dir, name);
			const rel = relative(repoRoot, path).split("\\").join("/");
			if (SKIPPED_PATHS.some((re) => re.test(`${rel}/`))) continue;
			if (statSync(path).isDirectory()) walk(path);
			else if (SOURCE_FILE.test(name) && !name.endsWith(".d.ts") && !TEST_FILE.test(rel)) files.push(path);
		}
	};
	for (const root of SOURCE_ROOTS) walk(join(repoRoot, root));
	return files;
}

/** Every quoted string in the repository's non-test source (SOURCE_ROOTS). */
export function repoTokens(repoRoot = join(FRONTEND_DIR, "..")) {
	return quotedTokens(sourceFiles(repoRoot).map((file) => readFileSync(file, "utf8")));
}

/** Every quoted string that could be a key, from the given source texts. */
export function quotedTokens(texts) {
	const tokens = new Set();
	for (const text of texts) for (const match of text.matchAll(/["'`]([A-Za-z][\w.-]*)["'`]/g)) tokens.add(match[1]);
	return tokens;
}

/**
 * Keys with no static reference and no matching dynamic pattern, and patterns
 * that match no key (stale declarations).
 */
export function findUnusedKeys(catalog, tokens, dynamicKeys = DYNAMIC_KEYS, contexts = CONTEXTS) {
	const patterns = dynamicKeys.map(([pattern]) => ({ pattern, re: patternRegExp(pattern) }));
	const keys = Object.keys(catalog).map((key) => ({ key, forms: lookupForms(key, contexts) }));
	const unused = keys
		.filter(({ forms }) => !forms.some((form) => tokens.has(form) || patterns.some(({ re }) => re.test(form))))
		.map(({ key }) => key);
	const stalePatterns = patterns
		.filter(({ re }) => !keys.some(({ forms }) => forms.some((form) => re.test(form))))
		.map(({ pattern }) => pattern);
	return { unused, stalePatterns };
}

/**
 * The namespace a key belongs in: `settings-<sub>.json` when that file exists
 * for its `settings.<sub>.` prefix, else `<prefix>.json` when that file exists,
 * else `common.json` (prefixes too small for their own file).
 */
export function expectedNamespace(key, files) {
	const [top, sub] = key.split(".");
	if (top === "settings" && sub && files.has(`settings-${sub}.json`) && key.startsWith(`settings.${sub}.`)) return `settings-${sub}.json`;
	if (files.has(`${top}.json`) && top !== "common") return `${top}.json`;
	return "common.json";
}

/** Keys filed in a namespace file other than the one expectedNamespace names. */
export function misplacedKeys(dir = EN_CATALOG_DIR) {
	const names = enNamespaceFiles(dir);
	const files = new Set(names);
	const wrong = [];
	for (const file of names) {
		const messages = JSON.parse(readFileSync(join(dir, file), "utf8"));
		for (const key of Object.keys(messages)) {
			const want = expectedNamespace(key, files);
			if (want !== file) wrong.push(`${key} is in en/${file}, belongs in en/${want}`);
		}
	}
	return wrong;
}

function main() {
	const catalog = loadEnCatalog();
	const { unused, stalePatterns } = findUnusedKeys(catalog, repoTokens());
	const misplaced = misplacedKeys();
	for (const key of unused) console.error(`unused i18n key: ${key}`);
	for (const pattern of stalePatterns) console.error(`DYNAMIC_KEYS pattern matches no key: ${pattern}`);
	for (const line of misplaced) console.error(`misplaced i18n key: ${line}`);
	if (unused.length || stalePatterns.length || misplaced.length) {
		console.error(
			"check-i18n-keys: delete keys nothing uses (and their UI), declare runtime-built keys in DYNAMIC_KEYS " +
				"in frontend/scripts/check-i18n-keys.mjs, and file keys by namespace (AGENTS.md, i18n).",
		);
		process.exit(1);
	}
	console.log(`check-i18n-keys: ${Object.keys(catalog).length} keys, all referenced and filed by namespace`);
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) main();
