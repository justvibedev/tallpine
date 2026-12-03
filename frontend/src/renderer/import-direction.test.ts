import { readdirSync, readFileSync } from "node:fs";
import { dirname, join, relative, resolve } from "node:path";
import { describe, expect, it } from "vitest";

// The renderer never imports Electron-main code; types that cross the IPC
// boundary live in src/shared/ipc-types (docs/frontend-code-structure.md#import-direction).
const RENDERER = resolve(__dirname);
const MAIN = resolve(__dirname, "../main");

function sources(dir: string): string[] {
	return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
		const path = join(dir, entry.name);
		if (entry.isDirectory()) return sources(path);
		return /\.tsx?$/.test(entry.name) ? [path] : [];
	});
}

describe("renderer import direction", () => {
	it("has no import or vi.mock of src/main, in source or tests", () => {
		const offenders: string[] = [];
		const files = sources(RENDERER);
		for (const file of files) {
			const text = readFileSync(file, "utf8");
			// `from "..."`, `import("...")`, side-effect `import "..."`, and `vi.mock("...")`.
			for (const match of text.matchAll(/(?:from\s+|import\s*\(\s*|^import\s+|vi\.mock\(\s*)["'](\.[^"']*)["']/gm)) {
				const target = resolve(dirname(file), match[1]!);
				if (target === MAIN || target.startsWith(MAIN + "/")) offenders.push(`${relative(RENDERER, file)}: ${match[1]}`);
			}
		}
		expect(files.length).toBeGreaterThan(500);
		expect(offenders).toEqual([]);
	});
});
