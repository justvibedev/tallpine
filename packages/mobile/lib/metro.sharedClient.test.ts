import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, expect, it } from "vitest";

const mobileRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
let outDir: string | undefined;
afterEach(() => {
	if (outDir) rmSync(outDir, { recursive: true, force: true });
});

// The shared client lives in packages/shared, which has no install of its own,
// so its openapi-fetch import must resolve through this app's Metro config. A
// real Metro build of that entry proves it; a missing dependency or resolver
// rule fails the build here instead of on a phone.
it("bundles the shared API client with openapi-fetch through Metro", () => {
	outDir = mkdtempSync(path.join(tmpdir(), "metro-shared-client-"));
	const out = path.join(outDir, "bundle.js");
	const script = `
		const Metro = require(require.resolve("metro", { paths: [process.cwd()] }));
		(async () => {
			const config = await Metro.loadConfig({ config: "metro.config.js" }, {});
			await Metro.runBuild(config, { entry: ${JSON.stringify(path.resolve(mobileRoot, "../shared/client/api-client.ts"))}, platform: "ios", minify: false, dev: true, out: ${JSON.stringify(out)} });
			process.exit(0);
		})().catch((e) => { console.error(e && e.message); process.exit(1); });`;
	execFileSync(process.execPath, ["-e", script], { cwd: mobileRoot, env: { ...process.env, CI: "1" }, stdio: "pipe", timeout: 120_000 });
	const bundle = readFileSync(out, "utf8");
	expect(bundle).toContain("node_modules/openapi-fetch/");
	expect(bundle).toContain("createClient");
}, 150_000);
