import { readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { createAppI18n } from "./instance";
import { enMessages } from "./messages";
import { PRODUCT_NAME } from "../../shared/brand";

const LEGACY_NAME = /\bAO\b|Agent Orchestrator/;
// Importing from the official Agent Orchestrator install names that product on purpose.
const INTENTIONAL_UPSTREAM_KEY = /(^|\.)importAo\./;
const QUIT_CLOSE_PREFIXES = ["quitConfirm.", "tray."];

// Lowercase `ao` naming the CLI or the state folder: a command word next to it, or a leading dot.
const LEGACY_CLI_OR_FOLDER = /(?:\bcommand\s+ao\b|\bao\s+command\b|(?<![\w/])\.ao\b)/;

const catalog = enMessages as Record<string, string | string[]>;

describe("product naming in the English catalog", () => {
	it("no value names the CLI or state folder as ao", () => {
		const offenders = Object.entries(catalog)
			.filter(([k, v]) => !INTENTIONAL_UPSTREAM_KEY.test(k) && [v].flat().some((s) => LEGACY_CLI_OR_FOLDER.test(s)))
			.map(([k]) => k);
		expect(offenders).toEqual([]);
	});

	it("no catalog string carries the legacy AO / Agent Orchestrator name", () => {
		const offenders = Object.entries(catalog)
			.filter(([k, v]) => !INTENTIONAL_UPSTREAM_KEY.test(k) && [v].flat().some((s) => LEGACY_NAME.test(s)))
			.map(([k]) => k);
		expect(offenders).toEqual([]);
	});

	it("quit and tray copy renders the brand constant", () => {
		const i18n = createAppI18n();
		for (const key of Object.keys(catalog).filter((k) => QUIT_CLOSE_PREFIXES.some((p) => k.startsWith(p)))) {
			expect((i18n.t as (k: string, o: object) => string)(key, { count: 2 })).not.toMatch(LEGACY_NAME);
		}
		expect(i18n.t("quitConfirm.title")).toContain(PRODUCT_NAME);
	});
});

// Files whose "AO" is deliberate: wire/protocol text matched against backend or agent
// output, agent-facing prompts and errors, the official install's bundle paths, a demo
// fixture.
const INTENTIONAL_SOURCE_FILES = [
	"main/stale-app-copies.ts",
	"main/agent-browser-",
	"main/browser-view-host/",
	"main/browser-view-host-test-helpers.ts",
	"components/TerminalPane.tsx",
	"components/chat/AutomationMessage.tsx",
	"components/chat/ComposerSuggestMenu.tsx",
	"components/chat/WorkerUpdates.tsx",
	"components/chat/ChatComposer.tsx",
	"components/chat/IndependentSideChats.tsx",
	"components/chat/SessionChatSurface.tsx",
	"components/SessionInspector/reviewHelpers.tsx",
	"lib/session-reviews.ts",
	"lib/chat-fixture.ts",
	"shared/browser-annotations.ts",
];

function sourceFiles(dir: string): string[] {
	return readdirSync(dir).flatMap((name) => {
		const full = join(dir, name);
		if (statSync(full).isDirectory()) return name === "docs" ? [] : sourceFiles(full);
		return /\.tsx?$/.test(name) && !/\.(test|integration|generated)\./.test(name) && !name.includes("generated") ? [full] : [];
	});
}

describe("product naming in user-visible source strings", () => {
	it("has no hardcoded AO / Agent Orchestrator outside comments, logs and the intentional files", () => {
		const root = join(__dirname, "..", "..");
		const offenders: string[] = [];
		for (const file of sourceFiles(root)) {
			const rel = file.slice(root.length + 1);
			if (INTENTIONAL_SOURCE_FILES.some((f) => rel.includes(f))) continue;
			readFileSync(file, "utf8").split("\n").forEach((line, i) => {
				if (!LEGACY_NAME.test(line) || /^\s*(\/\/|\*|\/\*)/.test(line)) return;
				if (/console\.|\blog\b|X-AO-|importAo/.test(line)) return;
				offenders.push(`${rel}:${i + 1} ${line.trim().slice(0, 100)}`);
			});
		}
		expect(offenders).toEqual([]);
	});
});
