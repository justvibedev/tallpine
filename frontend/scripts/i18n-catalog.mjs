// Reads the English catalog from its namespace files (src/renderer/i18n/en/*.json)
// for build and lint tooling. The renderer merges the same files in
// src/renderer/i18n/messages.ts; i18n-catalog.test.ts keeps the two in step.
import { readdirSync, readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

export const FRONTEND_DIR = join(dirname(fileURLToPath(import.meta.url)), "..");
export const EN_CATALOG_DIR = join(FRONTEND_DIR, "src/renderer/i18n/en");

/** The namespace files of the English catalog, sorted by name. */
export function enNamespaceFiles(dir = EN_CATALOG_DIR) {
	return readdirSync(dir)
		.filter((name) => name.endsWith(".json"))
		.sort();
}

/**
 * Merge every namespace file into one catalog. A key defined in two files is an
 * error: the merge would silently keep only one of the values.
 */
export function loadEnCatalog(dir = EN_CATALOG_DIR) {
	const catalog = {};
	const owner = {};
	for (const file of enNamespaceFiles(dir)) {
		const messages = JSON.parse(readFileSync(join(dir, file), "utf8"));
		for (const [key, value] of Object.entries(messages)) {
			if (key in owner) throw new Error(`i18n key "${key}" is defined in both en/${owner[key]} and en/${file}`);
			owner[key] = file;
			catalog[key] = value;
		}
	}
	return catalog;
}
