import { describe, expect, it, vi } from "vitest";
import { type BrowserNavState } from "./browser-view-host";
import { setupHost, setupTabHost } from "./browser-view-host-test-helpers";

vi.mock("./render-check-proxy", () => ({ startRenderCheckProxy: vi.fn(async () => 4321) }));

vi.mock("electron", async (importOriginal) => {
	const actual = await importOriginal<typeof import("electron")>();
	return { ...actual, net: { fetch: vi.fn() } };
});
describe("browser:openTab navigation failure", () => {
	// Regression, reported with a real repro against reopening a closed tab
	// pointed at a stopped dev server: openTab used to throw NAVIGATION_FAILED
	// after already creating the tab and telling the renderer about it
	// (pushTabsState), so a dead URL rejected an IPC call for a tab that
	// demonstrably existed. navigateEntry — the same navigation codepath used
	// for an *existing* tab — never throws on a failed load; it just sets
	// `.error` on the nav state and resolves. openTab now matches that.
	it("does not reject when the new tab's initial navigation fails — the tab still exists", async () => {
		const { failNavigationTo, invoke } = setupTabHost();
		const ensure = (await invoke("browser:ensure", "sess-1")) as { viewId: string };
		const viewId = ensure.viewId;

		failNavigationTo.add("http://localhost:5175/");
		const result = (await invoke("browser:openTab", { viewId, url: "http://localhost:5175/" })) as {
			tabs: { id: string }[];
		};

		expect(result.tabs.map((tab) => tab.id)).toEqual(["t1", "t2"]);
	});
});


describe("ensureNativeActiveTab automation-runtime resync", () => {
	it("resynchronizes after a failed explicit selection changes the native target", async () => {
		const { activeTargets, host, invoke, runtime } = setupTabHost();
		// Agent-owned tabs: in a temporary session the agent never acts on the person's own tabs.
		await host.execute("sess-1", "tabs");
		await host.execute("sess-1", "tab-new");
		await invoke("browser:ensure", "sess-1");
		const runAction = runtime.runAction as unknown as ReturnType<typeof vi.fn>;
		const originalRunAction = runAction.getMockImplementation()! as (...args: unknown[]) => Promise<unknown>;
		const pageTargets: string[] = [];
		runAction.mockImplementation(async (sessionId: string, action: string, args: Record<string, unknown>, provider: unknown) => {
			if (action === "tab-select" && args.tabId === "t1") {
				activeTargets.set(sessionId, "t1");
				throw Object.assign(new Error("Returned target identity did not match"), { code: "AGENT_BROWSER_COMMAND_FAILED" });
			}
			if (action === "get") pageTargets.push(activeTargets.get(sessionId) ?? "");
			return originalRunAction(sessionId, action, args, provider);
		});

		await expect(host.execute("sess-1", "tab-select", { tabId: "t1" })).rejects.toMatchObject({
			code: "BROWSER_TARGET_MISMATCH",
		});
		expect(activeTargets.get("sess-1")).toBe("t1");
		await host.execute("sess-1", "get", { property: "url" });
		expect(pageTargets).toEqual(["t2"]);
	});

	// Regression, reported against the reopen-closed-tabs PR with a real repro
	// log: the runtime's own tab registry drifted from session.tabs, and
	// ensureNativeActiveTab's convergence loop just retried the identical
	// failing tab-select forever, since re-selecting the same tabId can never
	// succeed once the runtime has forgotten it. Every native browser
	// operation for the session routes through this loop (select, close,
	// click, snapshot, ...), so that permanently wedged the whole session, not
	// just whichever call happened to trigger it first — browser:closeTab's
	// own try/catch never even ran, because the throw came from its unguarded
	// ensureNativeActiveTab call sitting *before* that try block.
	it("recovers browser:selectTab when the runtime rejects tab-select for the newly active tab", async () => {
		const { invoke, runtime } = setupTabHost();
		const ensure = (await invoke("browser:ensure", "sess-1")) as { viewId: string };
		const viewId = ensure.viewId;
		await invoke("browser:openTab", { viewId }); // t1, t2 — t2 active, natively synced

		const runAction = runtime.runAction as unknown as ReturnType<typeof vi.fn>;
		const originalRunAction = runAction.getMockImplementation()! as (...args: unknown[]) => Promise<unknown>;
		const seenActions: string[] = [];
		let failNextSelect = true;
		runAction.mockImplementation(async (sessionId: string, action: string, args: Record<string, unknown>, provider: unknown) => {
			seenActions.push(action);
			if (action === "tab-select" && String(args.tabId) === "t1" && failNextSelect) {
				failNextSelect = false;
				throw Object.assign(new Error("Tab t1 not found; run `agent-browser tab` to list open tabs"), {
					code: "AGENT_BROWSER_COMMAND_FAILED",
				});
			}
			return originalRunAction(sessionId, action, args, provider);
		});

		const result = (await invoke("browser:selectTab", { viewId, tabId: "t1" })) as { activeTabId: string };
		expect(result.activeTabId).toBe("t1");
		// Asked the runtime to refresh its own view (exactly what its error
		// message suggests) before retrying, rather than giving up immediately.
		expect(seenActions).toContain("tabs");
	});

	it("does not wedge the session after a transient tab-select failure — later operations still work", async () => {
		const { invoke, runtime } = setupTabHost();
		const ensure = (await invoke("browser:ensure", "sess-1")) as { viewId: string };
		const viewId = ensure.viewId;
		await invoke("browser:openTab", { viewId }); // t1, t2 — t2 active, natively synced

		const runAction = runtime.runAction as unknown as ReturnType<typeof vi.fn>;
		const originalRunAction = runAction.getMockImplementation()! as (...args: unknown[]) => Promise<unknown>;
		let failNextSelect = true;
		runAction.mockImplementation(async (sessionId: string, action: string, args: Record<string, unknown>, provider: unknown) => {
			if (action === "tab-select" && String(args.tabId) === "t1" && failNextSelect) {
				failNextSelect = false;
				throw Object.assign(new Error("Tab t1 not found; run `agent-browser tab` to list open tabs"), {
					code: "AGENT_BROWSER_COMMAND_FAILED",
				});
			}
			return originalRunAction(sessionId, action, args, provider);
		});

		await invoke("browser:selectTab", { viewId, tabId: "t1" });
		// If the loop were still wedged, this would hang/reject instead of
		// closing — the bug's whole symptom was "works for a while, then every
		// later close/select fails identically forever."
		const result = (await invoke("browser:closeTab", { viewId, tabId: "t2" })) as { tabs: { id: string }[] };
		expect(result.tabs.map((tab) => tab.id)).toEqual(["t1"]);
	});

	// Regression for #4705: after the refresh-and-retry also failed, Tallpine used to
	// mark t1 synchronized anyway. The next click then ran on the runtime's stale
	// t2 target even though Tallpine reported t1 active.
	it("fails closed after a native target resync fails without mutating the stale tab", async () => {
		const { activeTargets, host, invoke, runtime, views } = setupTabHost();
		// Agent-owned tabs: in a temporary session the agent never acts on the person's own tabs.
		await host.execute("sess-1", "tabs");
		await host.execute("sess-1", "tab-new"); // t1, t2 — t2 active, natively synced
		const { viewId } = (await invoke("browser:ensure", "sess-1")) as { viewId: string };

		const runAction = runtime.runAction as unknown as ReturnType<typeof vi.fn>;
		const dispatchedPageActions: string[] = [];
		runAction.mockImplementation(async (_sessionId: string, action: string, args: Record<string, unknown>) => {
			if (action === "tab-select" && String(args.tabId) === "t1") {
				throw Object.assign(new Error("Tab t1 not found; run `agent-browser tab` to list open tabs"), {
					code: "AGENT_BROWSER_COMMAND_FAILED",
				});
			}
			if (action === "click" || action === "get") dispatchedPageActions.push(action);
			return {};
		});

		await expect(invoke("browser:selectTab", { viewId, tabId: "t1" })).rejects.toMatchObject({
			code: "BROWSER_TARGET_MISMATCH",
			message: "Browser automation could not target Tallpine tab t1",
		});
		await expect(host.execute("sess-1", "click", { ref: "e1" })).rejects.toMatchObject({
			code: "BROWSER_TARGET_MISMATCH",
		});
		await expect(host.execute("sess-1", "get", { property: "url" })).rejects.toMatchObject({
			code: "BROWSER_TARGET_MISMATCH",
		});

		expect(dispatchedPageActions).toEqual([]);
		expect(activeTargets.get("sess-1")).toBe("t2");
		const repeated = (await invoke("browser:selectTab", { viewId, tabId: "t1" }).catch((error) => error)) as Error;
		expect(repeated.message).not.toContain("agent-browser");

		const closed = (await invoke("browser:closeTab", { viewId, tabId: "t1" })) as {
			activeTabId: string;
			tabs: Array<{ id: string }>;
		};
		expect(closed.activeTabId).toBe("t2");
		expect(closed.tabs.map((tab) => tab.id)).toEqual(["t2"]);
		expect(views[0].webContents.close).toHaveBeenCalledOnce();
		expect(views[1].webContents.close).not.toHaveBeenCalled();
		expect(runAction.mock.calls.some(([, action]) => action === "tab-close")).toBe(false);
	});

	it("synchronizes screenshots and fails before capture when the popup target cannot be selected", async () => {
		const { host, runtime, views } = setupTabHost();
		const runAction = runtime.runAction as unknown as ReturnType<typeof vi.fn>;
		const originalRunAction = runAction.getMockImplementation()! as (...args: unknown[]) => Promise<unknown>;
		let failedPopupSelects = 0;
		runAction.mockImplementation(
			async (sessionId: string, action: string, args: Record<string, unknown>, provider: unknown, signal?: AbortSignal) => {
				if (action === "tab-select" && args.tabId === "t2") {
					failedPopupSelects += 1;
					throw Object.assign(new Error("Tab t2 not found; run `agent-browser tab` to list open tabs"), {
						code: "AGENT_BROWSER_COMMAND_FAILED",
					});
				}
				return originalRunAction(sessionId, action, args, provider, signal);
			},
		);

		await host.execute("sess-1", "tabs");
		views[0].webContents.openWindow("https://popup.example.test/");
		await vi.waitFor(() => expect(failedPopupSelects).toBeGreaterThanOrEqual(2));

		await expect(host.execute("sess-1", "screenshot")).rejects.toMatchObject({
			code: "BROWSER_TARGET_MISMATCH",
		});
		expect(runtime.screenshot).not.toHaveBeenCalled();
	});
});


describe("native Chromium DevTools host", () => {
	it("uses Chromium's native DevTools surface without embedding a second preview", async () => {
		const { emit, invoke, mainContentView, openDevTools, closeDevTools, view } = setupHost();
		const nav = await invoke("browser:ensure", "sess-1");
		const viewId = (nav as BrowserNavState).viewId;
		await invoke("browser:navigate", { viewId, url: "http://localhost:3000/" });
		emit("browser:setBounds", 1, { viewId, revision: 1, rect: { x: 20, y: 30, width: 700, height: 500 }, visible: true });

		const opened = await invoke("browser:devtools", { viewId, operation: "open" });
		expect(opened).toMatchObject({ open: true, placement: "right" });
		expect(openDevTools).toHaveBeenCalledWith({ mode: "right", activate: true });
		expect(mainContentView.addChildView).toHaveBeenCalledTimes(1);
		expect(mainContentView.addChildView).toHaveBeenCalledWith(view);

		const bottom = await invoke("browser:devtools", {
			viewId,
			operation: "setPlacement",
			placement: "bottom",
		});
		expect(bottom).toMatchObject({ placement: "bottom" });
		expect(closeDevTools).toHaveBeenCalledOnce();
		expect(openDevTools).toHaveBeenLastCalledWith({ mode: "bottom", activate: false });

		await invoke("browser:devtools", { viewId, operation: "setPlacement", placement: "undocked" });
		expect(openDevTools).toHaveBeenLastCalledWith({ mode: "undocked", activate: true });
	});

	it("does not open DevTools for a blank browser target", async () => {
		const { invoke, openDevTools } = setupHost();
		const nav = await invoke("browser:ensure", "sess-1");
		const viewId = (nav as BrowserNavState).viewId;

		const state = await invoke("browser:devtools", { viewId, operation: "open" });

		expect(state).toMatchObject({ open: false, placement: "right" });
		expect(openDevTools).not.toHaveBeenCalled();
	});

	it("reflects a manual native DevTools close in the browser toolbar state", async () => {
		const { invoke, sent, webContentsListeners } = setupHost();
		const nav = await invoke("browser:ensure", "sess-1");
		const viewId = (nav as BrowserNavState).viewId;
		await invoke("browser:navigate", { viewId, url: "http://localhost:3000/" });

		await invoke("browser:devtools", { viewId, operation: "open" });
		expect(sent.filter((entry) => entry.channel === "browser:devtoolsState").at(-1)?.payload).toMatchObject({
			viewId,
			open: true,
		});

		// The first close event after a placement change belongs to our own
		// close/reopen cycle, not to a user clicking the DevTools window's X.
		await invoke("browser:devtools", { viewId, operation: "setPlacement", placement: "bottom" });
		webContentsListeners.get("devtools-closed")?.();
		expect(sent.filter((entry) => entry.channel === "browser:devtoolsState").at(-1)?.payload).toMatchObject({
			viewId,
			open: true,
		});

		// A subsequent close is the user's actual close and must immediately
		// switch the renderer button back to "Open DevTools".
		webContentsListeners.get("devtools-closed")?.();
		expect(sent.filter((entry) => entry.channel === "browser:devtoolsState").at(-1)?.payload).toMatchObject({
			viewId,
			open: false,
		});
	});

	it("closes DevTools when the active page is cleared", async () => {
		const { closeDevTools, invoke } = setupHost();
		const nav = await invoke("browser:ensure", "sess-1");
		const viewId = (nav as BrowserNavState).viewId;
		await invoke("browser:navigate", { viewId, url: "http://localhost:3000/" });
		await invoke("browser:devtools", { viewId, operation: "open" });

		await invoke("browser:clear", viewId);

		expect(closeDevTools).toHaveBeenCalledOnce();
		expect(await invoke("browser:devtools", { viewId, operation: "open" })).toMatchObject({ open: false });
	});

	it("closes DevTools when switching to a blank tab", async () => {
		const { invoke, views } = setupTabHost();
		const nav = (await invoke("browser:ensure", "sess-1")) as BrowserNavState;
		await invoke("browser:navigate", { viewId: nav.viewId, url: "http://localhost:3000/" });
		await invoke("browser:devtools", { viewId: nav.viewId, operation: "open" });

		await invoke("browser:openTab", { viewId: nav.viewId });

		expect(views[0].webContents.closeDevTools).toHaveBeenCalledOnce();
		expect(views[1].webContents.openDevTools).not.toHaveBeenCalled();
		expect(await invoke("browser:devtools", { viewId: nav.viewId, operation: "open" })).toMatchObject({ open: false });
	});

});


describe("browser:clear", () => {
	it("loads about:blank and reports it as an empty url (cleared state)", async () => {
		const { invoke, webContents } = setupHost();
		await invoke("browser:ensure", "sess-1");
		await invoke("browser:navigate", { viewId: "1:sess-1", url: "http://localhost:3000/" });

		const state = await invoke("browser:clear", "1:sess-1");

		expect(webContents.loadURL).toHaveBeenLastCalledWith("about:blank");
		expect(state.url).toBe("");
	});
});


describe("native browser visibility", () => {
	it("shows Tallpine's empty state while keeping an initialized blank target alive", async () => {
		const { emit, invoke, view } = setupHost();
		await invoke("browser:ensure", "sess-1");

		emit("browser:setBounds", 1, {
			viewId: "1:sess-1",
			revision: 1,
			rect: { x: 10, y: 20, width: 320, height: 240 },
			visible: true,
		});
		expect(view.setBounds).toHaveBeenLastCalledWith({ x: 10, y: 20, width: 320, height: 240 });
		expect(view.setVisible).toHaveBeenLastCalledWith(false);

		await invoke("browser:navigate", { viewId: "1:sess-1", url: "http://localhost:3000" });
		expect(view.setVisible).toHaveBeenLastCalledWith(true);
	});

	// Regression, reported live (macOS, maximized/popped-out panel): opening a
	// toolbar dropdown over the browser blanked the live page to black.
	// window-composition.ts documents the same class of bug for its own shell
	// view — re-adding a view to reorder it can leave its *previous*
	// compositor surface on screen until a real geometry change rebuilds it.
	// Visibility must restore on the next tick with the bounds nudge: a
	// same-turn hide/show can coalesce into a no-op and leave the page blank
	// for the whole overlay lifetime.
	it("hides immediately, then restores visibility with bounds on the next tick", async () => {
		const { emit, host, invoke, view } = setupHost();
		await invoke("browser:ensure", "sess-1");
		emit("browser:setBounds", 1, {
			viewId: "1:sess-1",
			revision: 1,
			rect: { x: 10, y: 20, width: 320, height: 240 },
			visible: true,
		});
		await invoke("browser:navigate", { viewId: "1:sess-1", url: "http://localhost:3000" });
		view.setBounds.mockClear();
		view.setVisible.mockClear();

		host.refreshLastFocusedPanelSurface();
		expect(view.setBounds).toHaveBeenLastCalledWith({ x: 10, y: 20, width: 320, height: 239 });
		expect(view.setVisible.mock.calls).toEqual([[false]]);

		await new Promise((resolve) => setTimeout(resolve, 0));
		expect(view.setBounds).toHaveBeenLastCalledWith({ x: 10, y: 20, width: 320, height: 240 });
		expect(view.setVisible.mock.calls).toEqual([[false], [true]]);
	});

	it("does nothing when nothing has been focused yet, or the panel is hidden", async () => {
		const { host, view } = setupHost();
		host.refreshLastFocusedPanelSurface();
		expect(view.setBounds).not.toHaveBeenCalled();
	});

	it("keeps rounded native geometry across page zoom", async () => {
		const { emit, invoke, view } = setupHost();
		await invoke("browser:ensure", "sess-1");

		emit("browser:setBounds", 1.25, {
			viewId: "1:sess-1",
			revision: 1,
			rect: { x: 100.25, y: 20.25, width: 319.5, height: 239.5 },
			visible: true,
		});

		expect(view.setBounds).toHaveBeenLastCalledWith({ x: 125, y: 25, width: 399, height: 299 });
	});
});


describe("browser:setBounds", () => {
	it("keeps the newest geometry across 200 rapid updates and acknowledges only applied revisions", async () => {
		const { emit, invoke, shellSend, view } = setupHost();
		await invoke("browser:ensure", "sess-1");
		view.setBounds.mockClear();
		shellSend.mockClear();

		for (let revision = 1; revision <= 200; revision += 1) {
			emit("browser:setBounds", 1, {
				viewId: "1:sess-1",
				revision,
				rect: { x: revision, y: 20, width: 320, height: 240 },
				visible: true,
			});
		}
		emit("browser:setBounds", 1, {
			viewId: "1:sess-1",
			revision: 100,
			rect: { x: 999, y: 20, width: 320, height: 240 },
			visible: true,
		});

		expect(view.setBounds).toHaveBeenLastCalledWith({ x: 200, y: 20, width: 320, height: 240 });
		const acknowledgements = shellSend.mock.calls.filter(([channel]) => channel === "browser:boundsApplied");
		expect(acknowledgements).toHaveLength(200);
		expect(acknowledgements.at(-1)?.[1]).toEqual({
			viewId: "1:sess-1",
			revision: 200,
			rect: { x: 200, y: 20, width: 320, height: 240 },
			visible: true,
		});
	});

	it("converts page-zoomed renderer slot bounds before positioning the native view", async () => {
		const { emit, invoke, view } = setupHost();
		await invoke("browser:ensure", "sess-1");
		view.setBorderRadius.mockClear();

		emit("browser:setBounds", 1.25, {
			viewId: "1:sess-1",
			revision: 1,
			rect: { x: 100, y: 20, width: 320, height: 240 },
			visible: true,
		});

		expect(view.setBounds).toHaveBeenLastCalledWith({ x: 125, y: 25, width: 400, height: 300 });
		expect(view.setBorderRadius).toHaveBeenLastCalledWith(10);
		expect(view.setBounds.mock.invocationCallOrder.at(-1)).toBeLessThan(
			view.setBorderRadius.mock.invocationCallOrder.at(-1)!,
		);
		expect(view.setVisible).toHaveBeenLastCalledWith(false);
	});

	it("does not let a hidden page navigation grant native visibility", async () => {
		const { emit, invoke, view, webContentsListeners } = setupHost();
		await invoke("browser:ensure", "sess-1");

		emit("browser:setBounds", 1, {
			viewId: "1:sess-1",
			revision: 1,
			rect: { x: 100, y: 20, width: 320, height: 240 },
			visible: true,
		});
		expect(view.setVisible).toHaveBeenLastCalledWith(false);
		emit("browser:setBounds", 1, {
			viewId: "1:sess-1",
			revision: 2,
			rect: { x: 0, y: 0, width: 0, height: 0 },
			visible: false,
		});

		view.setBounds.mockClear();
		view.setVisible.mockClear();
		webContentsListeners.get("did-navigate")?.();

		expect(view.setVisible).not.toHaveBeenCalledWith(true);
		expect(view.setVisible).toHaveBeenLastCalledWith(false);
	});

	it("restores renderer-owned bounds when reloading after a failed load", async () => {
		const { emit, invoke, view, webContents, webContentsListeners } = setupHost();
		await invoke("browser:ensure", "sess-1");
		emit("browser:setBounds", 1, {
			viewId: "1:sess-1",
			revision: 1,
			rect: { x: 100, y: 20, width: 320, height: 240 },
			visible: true,
		});

		webContentsListeners.get("did-fail-load")?.(
			{} as never,
			-105 as never,
			"Name not resolved" as never,
			"http://localhost:4173/" as never,
			true as never,
		);
		expect(view.setVisible).toHaveBeenLastCalledWith(false);

		view.setBounds.mockClear();
		view.setVisible.mockClear();
		await invoke("browser:reload", "1:sess-1");

		expect(webContents.reload).toHaveBeenCalled();
		expect(view.setBounds).toHaveBeenLastCalledWith({ x: 100, y: 20, width: 320, height: 240 });
		expect(view.setVisible).toHaveBeenLastCalledWith(false);
	});

	it("does not hide the page when a subresource fails to load", async () => {
		const { invoke, sent, view, webContentsListeners } = setupHost();
		await invoke("browser:ensure", "sess-1");
		view.setVisible.mockClear();
		sent.length = 0;

		webContentsListeners.get("did-fail-load")?.(
			{} as never,
			-118 as never,
			"Connection timed out" as never,
			"https://third-party.example/script.js" as never,
			false as never,
		);

		expect(view.setVisible).not.toHaveBeenCalled();
		expect(sent).not.toContainEqual(expect.objectContaining({ channel: "browser:navState" }));
	});
});
