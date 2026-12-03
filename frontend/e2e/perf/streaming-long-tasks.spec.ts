import { expect, test } from "@playwright/test";
import { mkdir, writeFile } from "node:fs/promises";
import path from "node:path";
import { installFakeBridge } from "../support/fake-daemon-bridge";
import type { performanceHarness } from "../performance/harness";

// Renderer long-task time while chat output streams, for the desktop
// performance baseline (docs/performance/desktop-baseline.md). It reuses the
// chat-responsiveness fixture (e2e/performance/harness.tsx): the real
// AssistantMessage and event transport under a fake bridge. A 4 ms timer records
// every event-loop gap over 50 ms (a long task) while the workload runs.
// Run through frontend/scripts/perf-baseline.mjs, or directly:
//   TALLPINE_PERF_BENCH=1 TALLPINE_PERF_DIR=<dir> npx playwright test e2e/perf --workers=1 --repeat-each=5

declare global {
	interface Window {
		performanceHarness: typeof performanceHarness;
	}
}

type Workload = "streaming" | "events";

test.describe("renderer long tasks while streaming", () => {
	test.skip(process.env.TALLPINE_PERF_BENCH !== "1", "Opt-in benchmark; timings are evidence, not CI assertions");
	test.use({ viewport: { width: 1440, height: 1000 } });

	for (const workload of ["streaming", "events"] as const satisfies readonly Workload[]) {
		test(workload, async ({ page, browser }, testInfo) => {
			test.setTimeout(120_000);
			await installFakeBridge(page);
			await page.goto("/e2e/performance/harness.html");
			await page.waitForFunction(() => Boolean(window.performanceHarness));
			const result = await page.evaluate(async (name: Workload) => {
				// Event-loop gap sampler (as in the highlighting workload): a 4 ms timer
				// that fires late by more than 50 ms means a long task held the main thread.
				// The longtask PerformanceObserver is not available in every Chromium build.
				const gaps: { start: number; duration: number }[] = [];
				let previous = performance.now();
				const timer = setInterval(() => {
					const now = performance.now();
					if (now - previous > 50) gaps.push({ start: previous, duration: now - previous });
					previous = now;
				}, 4);
				const pause = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));
				await pause(50);
				// Calibration: an 80 ms busy loop must show up, or the sampler is not working here.
				const spin = performance.now();
				while (performance.now() - spin < 80) {
					// busy wait
				}
				await pause(50);
				const calibrated = gaps.some((gap) => gap.duration >= 75);
				gaps.length = 0;
				const started = performance.now();
				// Five bursts back to back: one 1k-character burst is too short to show steady-state work.
				const runs: Record<string, unknown>[] = [];
				for (let i = 0; i < 5; i++) runs.push(await window.performanceHarness[name]());
				const elapsedMs = performance.now() - started;
				await pause(50);
				clearInterval(timer);
				return {
					calibrated,
					elapsedMs,
					longTaskCount: gaps.length,
					longTaskTotalMs: gaps.reduce((sum, gap) => sum + gap.duration, 0),
					longTaskMaxMs: gaps.reduce((max, gap) => Math.max(max, gap.duration), 0),
					runs,
				};
			}, workload);
			expect(result.calibrated).toBe(true);
			for (const run of result.runs) if ("exact" in run) expect(run.exact).toBe(true);
			const record = { workload, repeat: testInfo.repeatEachIndex, browser: browser.version(), timestamp: new Date().toISOString(), result };
			const output = process.env.TALLPINE_PERF_DIR;
			if (output) {
				await mkdir(output, { recursive: true });
				await writeFile(path.join(output, `longtasks-${workload}-${testInfo.repeatEachIndex}.json`), `${JSON.stringify(record, null, 2)}\n`);
			}
		});
	}
});
