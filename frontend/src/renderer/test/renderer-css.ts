import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";

const ENTRY = resolve(__dirname, "../styles.css");
const LOCAL_IMPORT = /^@import\s+"(\.\/styles\/[^"]+\.css)";$/gm;

/**
 * The renderer stylesheet as source text, in cascade order: styles.css with
 * each local `@import "./styles/<feature>.css"` replaced by that file. Tests
 * that assert CSS rules read this instead of styles.css, which is import-only.
 */
export function readRendererCss(): string {
	const entry = readFileSync(ENTRY, "utf8");
	return entry.replace(LOCAL_IMPORT, (_line, rel: string) =>
		readFileSync(resolve(dirname(ENTRY), rel), "utf8"),
	);
}
