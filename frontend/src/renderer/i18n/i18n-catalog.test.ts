// @vitest-environment node
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import { EN_CATALOG_DIR, enNamespaceFiles, loadEnCatalog } from "../../../scripts/i18n-catalog.mjs";
import { expectedNamespace, findUnusedKeys, misplacedKeys, repoTokens } from "../../../scripts/check-i18n-keys.mjs";
import { enMessages } from "./messages";

const scratch: string[] = [];
function catalogDir(files: Record<string, Record<string, string>>): string {
	const dir = mkdtempSync(join(tmpdir(), "tallpine-i18n-"));
	scratch.push(dir);
	for (const [name, messages] of Object.entries(files)) writeFileSync(join(dir, name), JSON.stringify(messages));
	return dir;
}
afterEach(() => {
	for (const dir of scratch.splice(0)) rmSync(dir, { recursive: true, force: true });
});

describe("English catalog namespace files", () => {
	it("merges every en/<namespace>.json file into enMessages, each key once", () => {
		const merged = loadEnCatalog();
		expect(enMessages).toEqual(merged);
		const perFile = enNamespaceFiles().reduce(
			(sum, file) => sum + Object.keys(JSON.parse(readFileSync(join(EN_CATALOG_DIR, file), "utf8"))).length,
			0,
		);
		expect(Object.keys(enMessages)).toHaveLength(perFile);
	});

	it("fails on a key defined in two namespace files", () => {
		const dir = catalogDir({ "chat.json": { "chat.send": "Send" }, "common.json": { "chat.send": "Send it" } });
		expect(() => loadEnCatalog(dir)).toThrow(/"chat\.send" is defined in both en\/chat\.json and en\/common\.json/);
	});

	it("files each key by its prefix", () => {
		const files = new Set(["chat.json", "settings.json", "settings-project.json", "common.json"]);
		expect(expectedNamespace("chat.send", files)).toBe("chat.json");
		expect(expectedNamespace("settings.project.name", files)).toBe("settings-project.json");
		expect(expectedNamespace("settings.project", files)).toBe("settings.json");
		expect(expectedNamespace("settings.theme", files)).toBe("settings.json");
		expect(expectedNamespace("tray.quit", files)).toBe("common.json");
		expect(misplacedKeys(catalogDir({ "chat.json": { "tray.quit": "Quit" }, "common.json": {} }))).toEqual([
			"tray.quit is in en/chat.json, belongs in en/common.json",
		]);
		expect(misplacedKeys()).toEqual([]);
	});

	it("keeps every namespace file under the 1000-line ceiling", () => {
		for (const file of enNamespaceFiles()) {
			expect(readFileSync(join(EN_CATALOG_DIR, file), "utf8").split("\n").length, file).toBeLessThan(1000);
		}
	});
});

describe("unused-key check", () => {
	const tokens = repoTokens();

	it("finds no unused key and no stale dynamic pattern in the real catalog", () => {
		expect(findUnusedKeys(enMessages, tokens)).toEqual({ unused: [], stalePatterns: [] });
	});

	it("fails on a re-added dead key that nothing references", () => {
		const catalog = { ...enMessages, "settings.billing.title": "Billing" };
		expect(findUnusedKeys(catalog, tokens).unused).toEqual(["settings.billing.title"]);
	});

	it("counts plural bases, context variants, quoted keys and declared dynamic patterns as references", () => {
		const catalog = {
			"a.used": "",
			"a.count_one": "",
			"a.count_other": "",
			"a.kind.x": "",
			"a.deep.x.y": "",
			"a.used_mac": "",
			"a.count_mac_other": "",
			"a.used_win": "",
			"a.unused": "",
		};
		const patterns = [
			["a.kind.*", "test"],
			["a.deep.**", "test"],
			["a.never.*", "test"],
		] as const;
		expect(findUnusedKeys(catalog, new Set(["a.used", "a.count"]), patterns, [["mac", "test"]])).toEqual({
			unused: ["a.used_win", "a.unused"],
			stalePatterns: ["a.never.*"],
		});
	});
});
