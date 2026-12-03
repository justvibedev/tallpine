import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

// Lint: wire shapes come from the generated schema (@tallpine/shared/api/schema)
// or the shared client and chat modules, never from a hand-typed copy. A
// hand-typed copy drifts silently when the daemon renames a field; a schema
// alias fails to compile instead.
//
// Scope: the phone's daemon client (lib/api/**) and its conversation types
// (lib/chat/types.ts). A declaration counts as hand-typed when it spells an
// object shape, an interface or a string-literal union itself.
//
// VIEW_MODELS lists the phone's own screen models that normalize.ts builds from
// the wire (they rename, merge and default fields for screens), plus shapes
// whose route is not in the OpenAPI spec yet. The list only shrinks: a name
// that no longer exists fails, so delete its entry with it. Never add one for a
// shape the schema already has; alias the schema type instead.
const VIEW_MODELS: Record<string, string> = {
	"lib/api/agents.ts:TallpineSettings": "normalized settings: defaults the session mode and filters harnesses",
	"lib/api/agents.ts:DesktopUpdateStatus": "the update card's normalized status",
	"lib/api/roleSettings.ts:RoleKey": "role-settings route is not in the OpenAPI spec",
	"lib/api/roleSettings.ts:RoleSettingsPatch": "role-settings route is not in the OpenAPI spec",
	"lib/api/sessions.ts:DashboardPR": "board view model built by normalize.ts",
	"lib/api/sessions.ts:DashboardSession": "board view model built by normalize.ts",
	"lib/api/sessions.ts:OrchestratorLink": "board view model built by normalize.ts",
	"lib/api/sessions.ts:ProjectInfo": "board view model built by normalize.ts",
	"lib/api/sessions.ts:DashboardStats": "board view model built by normalize.ts",
	"lib/api/sessions.ts:SessionsResponse": "getSessions' merged board result (sessions, projects, archive)",
	"lib/api/sessions.ts:ArchivePage": "one page of DashboardSession view models",
};

const mobileRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");

function sourceFiles(): string[] {
	const apiDir = path.join(mobileRoot, "lib/api");
	const walk = (dir: string): string[] => readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
		const full = path.join(dir, entry.name);
		if (entry.isDirectory()) return walk(full);
		return entry.name.endsWith(".ts") && !entry.name.endsWith(".test.ts") ? [full] : [];
	});
	return [...walk(apiDir), path.join(mobileRoot, "lib/chat/types.ts")].map((file) => path.relative(mobileRoot, file));
}

// `type X = {`, `type X<T> = {`, `type X = "a" | ...`, `type X =\n | "a"`, `interface X`.
const HAND_TYPED = /^(?:export\s+)?(?:type\s+([A-Za-z0-9_]+)(?:<[^=]*>)?\s*=\s*(?:\{|"|'|`|\|)|interface\s+([A-Za-z0-9_]+))/gm;

export function handTypedDeclarations(source: string): string[] {
	return [...source.matchAll(HAND_TYPED)].map((match) => match[1] ?? match[2]);
}

describe("mobile wire types", () => {
	const found = sourceFiles().flatMap((file) =>
		handTypedDeclarations(readFileSync(path.join(mobileRoot, file), "utf8")).map((name) => `${file}:${name}`));

	it("never hand-types a wire shape in lib/api or chat/types.ts", () => {
		expect(found.filter((key) => !(key in VIEW_MODELS))).toEqual([]);
	});

	it("drops an allow-list entry together with its view model", () => {
		expect(Object.keys(VIEW_MODELS).filter((key) => !found.includes(key))).toEqual([]);
	});

	it("recognizes every hand-typed form it forbids", () => {
		const sample = [
			"export type A = { id: string };",
			"type B = { id: string };",
			"export type C<T> = { item: T };",
			'export type D = "chat" | "tui";',
			"export type E =\n\t| \"x\"\n\t| \"y\";",
			"export interface F { id: string }",
			'export type Ok = components["schemas"]["SessionView"];',
			"export type { G } from \"@tallpine/shared/chat/conversation\";",
		].join("\n");
		expect(handTypedDeclarations(sample)).toEqual(["A", "B", "C", "D", "E", "F"]);
	});
});
