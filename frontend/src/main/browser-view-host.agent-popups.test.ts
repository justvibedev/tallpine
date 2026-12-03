import {
	describe,
	expect,
	it,
	vi,
} from "vitest";
import { type BrowserNavState, type BrowserTabsState } from "./browser-view-host";
import { setupHost, setupTabHost } from "./browser-view-host-test-helpers";

vi.mock("./render-check-proxy", () => ({ startRenderCheckProxy: vi.fn(async () => 4321) }));

vi.mock("electron", async (importOriginal) => {
	const actual = await importOriginal<typeof import("electron")>();
	return { ...actual, net: { fetch: vi.fn() } };
});
describe("agent browser runtime", () => {
	it("creates one hidden target per session and reuses it when the panel mounts", async () => {
		const { debuggerSendCommand, host, invoke } = setupHost();
		await host.execute("sess-1", "open", { url: "http://localhost:4173" });

		const state = await invoke("browser:ensure", "sess-1");

		expect(state.viewId).toBe("0:sess-1");
		expect(debuggerSendCommand).toHaveBeenCalledWith("Page.navigate", { url: "http://localhost:4173/" });
	});

	it("keeps UI-created tabs in the native registry after the daemon has connected", async () => {
		const { host, invoke, runtime, views } = setupTabHost();
		await host.execute("sess-1", "snapshot");
		const state = (await invoke("browser:ensure", "sess-1")) as { viewId: string };

		for (let index = 0; index < 6; index += 1) {
			await invoke("browser:openTab", { viewId: state.viewId });
		}

		const nativeNewTabCalls = vi
			.mocked(runtime.runAction)
			.mock.calls.filter(([, action]) => action === "tab-new");
		expect(nativeNewTabCalls).toHaveLength(6);
		expect(views).toHaveLength(7);

		await invoke("browser:closeTab", { viewId: state.viewId, tabId: "t7" });

		expect(views[6].webContents.close).toHaveBeenCalledTimes(1);
	});

	it("keeps stable logical tab IDs, separate targets, and the selected tab active", async () => {
		const { emit, host, invoke, views } = setupTabHost();
		await host.execute("sess-1", "open", { url: "http://localhost:3000" });
		await host.execute("sess-1", "snapshot");
		const created = (await host.execute("sess-1", "tab-new", {
			url: "http://localhost:4173",
		})) as { id: string; untrustedExternalContent: boolean };
		expect(views[0].setBounds).toHaveBeenCalledWith({
			x: -10_000,
			y: -10_000,
			width: 1280,
			height: 720,
		});

		const listed = (await host.execute("sess-1", "tabs")) as {
			activeTabId: string;
			tabs: Array<{ id: string; url: string; active: boolean }>;
		};
		expect(created.id).toBe("t2");
		expect(created.untrustedExternalContent).toBe(true);
		expect(listed).toMatchObject({ untrustedExternalContent: true });
		expect(listed.activeTabId).toBe("t2");
		expect(listed.tabs).toEqual([
			expect.objectContaining({ id: "t1", url: "http://localhost:3000/", active: false }),
			expect.objectContaining({ id: "t2", url: "http://localhost:4173/", active: true }),
		]);
		expect(views).toHaveLength(2);
		const ensured = (await invoke("browser:ensure", "sess-1")) as BrowserNavState;
		emit("browser:setBounds", {
			viewId: ensured.viewId,
			revision: 1,
			rect: { x: 10, y: 20, width: 320, height: 240 },
			visible: true,
		});

		await host.execute("sess-1", "tab-select", { tabId: "t1" });
		const current = (await host.execute("sess-1", "get", { property: "url" })) as { value: string };
		expect(current.value).toBe("http://localhost:3000/");
		expect(views[1].setVisible).toHaveBeenLastCalledWith(false);
		await host.execute("sess-1", "tab-select", { tabId: "t2" });
		await host.execute("sess-1", "tab-select", { tabId: "t1" });
		await host.execute("sess-1", "tab-select", { tabId: "t2" });
		expect(views[0].setVisible).toHaveBeenLastCalledWith(false);
		expect(views[0].setBounds).toHaveBeenLastCalledWith({
			x: -10_000,
			y: -10_000,
			width: 1280,
			height: 720,
		});
		expect(views[1].setVisible).toHaveBeenLastCalledWith(true);
		expect(views[1].setBounds).toHaveBeenLastCalledWith({
			x: 10,
			y: 20,
			width: 320,
			height: 240,
		});
		await expect(host.execute("sess-1", "click", { ref: "e1" })).rejects.toMatchObject({
			code: "STALE_REFERENCE",
		});
		await host.execute("sess-1", "tab-close", { tabId: "t2" });
		const replacement = (await host.execute("sess-1", "tab-new")) as { id: string };
		expect(replacement.id).toBe("t3");
	});

	it("updates the Tallpine active tab when native selection only brings the page to front", async () => {
		const { activeTargets, host, runtime } = setupTabHost();
		await host.execute("sess-1", "open", { url: "https://first.example.test/" });
		await host.execute("sess-1", "tab-new", { url: "https://second.example.test/" });
		const runAction = vi.mocked(runtime.runAction);
		const originalRunAction = runAction.getMockImplementation()!;
		runAction.mockImplementation(async (sessionId, action, args, provider, signal) => {
			if (action === "tab-select") {
				// Native agent-browser uses Page.bringToFront, not Target.activateTarget.
				activeTargets.set(sessionId, String(args.tabId));
				return {};
			}
			return originalRunAction(sessionId, action, args, provider, signal);
		});

		for (const [tabId, url] of [["t1", "https://first.example.test/"], ["t2", "https://second.example.test/"]]) {
			await host.execute("sess-1", "tab-select", { tabId });
			expect(await host.execute("sess-1", "tabs")).toMatchObject({
				activeTabId: tabId,
				tabs: [
					{ id: "t1", active: tabId === "t1" },
					{ id: "t2", active: tabId === "t2" },
				],
			});
			expect(await host.execute("sess-1", "get", { property: "url" })).toMatchObject({
				value: url,
				target: { tabId },
			});
		}
	});

	it.each([
		{ name: "a different tab", selections: ["t3"], expectedTabId: "t3", expectedURL: "https://third.example.test/" },
		{ name: "away and back", selections: ["t3", "t2"], expectedTabId: "t2", expectedURL: "https://second.example.test/" },
	])("preserves independent activation $name during a native tab selection", async ({ selections, expectedTabId, expectedURL }) => {
		const { activeTargets, host, runtime } = setupTabHost();
		await host.execute("sess-1", "open", { url: "https://first.example.test/" });
		await host.execute("sess-1", "tab-new", { url: "https://second.example.test/" });
		await host.execute("sess-1", "tab-new", { url: "https://third.example.test/" });
		await host.execute("sess-1", "tab-select", { tabId: "t2" });
		let notifyStarted: (provider: import("./agent-browser-cdp-bridge").AgentBrowserTargetProvider) => void = () => undefined;
		const started = new Promise<import("./agent-browser-cdp-bridge").AgentBrowserTargetProvider>((resolve) => { notifyStarted = resolve; });
		let releaseSelect: () => void = () => undefined;
		const pendingSelect = new Promise<void>((resolve) => { releaseSelect = resolve; });
		const runAction = vi.mocked(runtime.runAction);
		const originalRunAction = runAction.getMockImplementation()!;
		let blockNextSelect = true;
		runAction.mockImplementation(async (sessionId, action, args, provider, signal) => {
			if (action === "tab-select") {
				if (blockNextSelect) {
					blockNextSelect = false;
					notifyStarted(provider);
					await pendingSelect;
				}
				activeTargets.set(sessionId, String(args.tabId));
				return {};
			}
			return originalRunAction(sessionId, action, args, provider, signal);
		});

		const selection = host.execute("sess-1", "tab-select", { tabId: "t1" });
		try {
			const provider = await started;
			for (const tabId of selections) await provider.activateTarget(tabId);
		} finally {
			releaseSelect();
		}
		await selection;
		expect(await host.execute("sess-1", "tabs")).toMatchObject({ activeTabId: expectedTabId });
		expect(await host.execute("sess-1", "get", { property: "url" })).toMatchObject({
			value: expectedURL,
			target: { tabId: expectedTabId },
		});
	});

	it("keeps a newer independent activation while background popup synchronization completes", async () => {
		const { activeTargets, host, runtime, views } = setupTabHost();
		await host.execute("sess-1", "open", { url: "https://first.example.test/" });
		let notifyStarted: (provider: import("./agent-browser-cdp-bridge").AgentBrowserTargetProvider) => void = () => undefined;
		const started = new Promise<import("./agent-browser-cdp-bridge").AgentBrowserTargetProvider>((resolve) => { notifyStarted = resolve; });
		let releaseSelect: () => void = () => undefined;
		const pendingSelect = new Promise<void>((resolve) => { releaseSelect = resolve; });
		const runAction = vi.mocked(runtime.runAction);
		const originalRunAction = runAction.getMockImplementation()!;
		runAction.mockImplementation(async (sessionId, action, args, provider, signal) => {
			if (action === "tab-select") {
				if (args.tabId === "t2") {
					notifyStarted(provider);
					await pendingSelect;
				}
				activeTargets.set(sessionId, String(args.tabId));
				return {};
			}
			return originalRunAction(sessionId, action, args, provider, signal);
		});

		views[0].webContents.openWindow("https://popup.example.test/");
		try {
			const provider = await started;
			await provider.activateTarget("t1");
		} finally {
			releaseSelect();
		}
		expect(await host.execute("sess-1", "get", { property: "url" })).toMatchObject({
			value: "https://first.example.test/",
			target: { tabId: "t1" },
		});
		expect(await host.execute("sess-1", "tabs")).toMatchObject({ activeTabId: "t1" });
	});

	it("keeps the current Tallpine tab after an explicit native selection fails", async () => {
		const { host, runtime } = setupTabHost();
		await host.execute("sess-1", "open", { url: "https://first.example.test/" });
		await host.execute("sess-1", "tab-new", { url: "https://second.example.test/" });
		const runAction = vi.mocked(runtime.runAction);
		const originalRunAction = runAction.getMockImplementation()!;
		runAction.mockImplementation(async (sessionId, action, args, provider, signal) => {
			if (action === "tab-select" && args.tabId === "t1") {
				throw Object.assign(new Error("Tab t1 not found"), { code: "AGENT_BROWSER_COMMAND_FAILED" });
			}
			return originalRunAction(sessionId, action, args, provider, signal);
		});

		await expect(host.execute("sess-1", "tab-select", { tabId: "t1" })).rejects.toMatchObject({ code: "BROWSER_TARGET_MISMATCH" });
		expect(await host.execute("sess-1", "tabs")).toMatchObject({ activeTabId: "t2" });
		expect(await host.execute("sess-1", "get", { property: "url" })).toMatchObject({
			value: "https://second.example.test/",
			target: { tabId: "t2" },
		});
	});

	it("keeps popup reads and mutations on the reported tab and returns their Tallpine target identity", async () => {
		const { activeTargets, host, runtime, views } = setupTabHost();
		await host.execute("sess-1", "open", { url: "https://a.example.test/page" });
		views[0].webContents.openWindow("https://b.example.test/popup?token=secret");
		await vi.waitFor(() => expect(activeTargets.get("sess-1")).toBe("t2"));
		await vi.waitFor(async () => {
			const state = (await host.execute("sess-1", "tabs")) as { tabs: Array<{ id: string; url: string }> };
			expect(state.tabs[1]).toMatchObject({
				id: "t2",
				url: "https://b.example.test/popup?token=%5Bredacted%5D",
			});
		});

		const runAction = runtime.runAction as unknown as ReturnType<typeof vi.fn>;
		const originalRunAction = runAction.getMockImplementation()! as (...args: unknown[]) => Promise<unknown>;
		const observedTargets: Array<{ action: string; tabId: string }> = [];
		runAction.mockImplementation(
			async (sessionId: string, action: string, args: Record<string, unknown>, provider: unknown, signal?: AbortSignal) => {
				if (["snapshot", "click", "get"].includes(action)) {
					observedTargets.push({ action, tabId: activeTargets.get(sessionId) ?? "" });
				}
				if (action === "snapshot") return { snapshot: '- button "Popup action" [ref=e2]', refs: {} };
				if (action === "click") return { clicked: String(args.ref) };
				return originalRunAction(sessionId, action, args, provider, signal);
			},
		);
		vi.mocked(runtime.screenshot).mockImplementation(async (sessionId: string) => {
			observedTargets.push({ action: "screenshot", tabId: activeTargets.get(sessionId) ?? "" });
			return { data: "", width: 1, height: 1, untrustedExternalContent: true };
		});

		const snapshot = (await host.execute("sess-1", "snapshot")) as { target: { tabId: string; origin: string } };
		const click = (await host.execute("sess-1", "click", { ref: "e2" })) as {
			target: { tabId: string; url: string; origin: string };
		};
		const get = (await host.execute("sess-1", "get", { property: "url" })) as {
			target: { tabId: string };
		};
		const screenshot = (await host.execute("sess-1", "screenshot")) as { target: { tabId: string } };

		expect(observedTargets).toEqual([
			{ action: "snapshot", tabId: "t2" },
			{ action: "click", tabId: "t2" },
			{ action: "get", tabId: "t2" },
			{ action: "screenshot", tabId: "t2" },
		]);
		expect(snapshot.target).toMatchObject({ tabId: "t2", origin: "https://b.example.test" });
		expect(click.target).toEqual({
			tabId: "t2",
			url: "https://b.example.test/popup?token=%5Bredacted%5D",
			origin: "https://b.example.test",
		});
		expect(get.target.tabId).toBe("t2");
		expect(screenshot.target.tabId).toBe("t2");

		const listed = (await host.execute("sess-1", "tabs")) as { activeTabId: string; tabs: Array<{ id: string }> };
		expect(listed.tabs.map((tab) => tab.id)).toEqual(["t1", "t2"]);
		await host.execute("sess-1", "tab-select", { tabId: listed.tabs[0]!.id });
		const firstTabClick = (await host.execute("sess-1", "click", { ref: "e1" })) as { target: { tabId: string } };
		expect(firstTabClick.target.tabId).toBe("t1");
		await host.execute("sess-1", "tab-close", { tabId: listed.tabs[1]!.id });
		expect((await host.execute("sess-1", "tabs")) as { tabs: Array<{ id: string }> }).toMatchObject({
			tabs: [{ id: "t1" }],
		});
	});

	it("bounds popup target synchronization and lets a queued caller cancel promptly", async () => {
		vi.useFakeTimers();
		let syncStarted!: () => void;
		const started = new Promise<void>((resolve) => {
			syncStarted = resolve;
		});
		let popupSelects = 0;
		let popupSyncSignal: AbortSignal | undefined;
		let releaseFirstSync: (() => void) | undefined;
		const { activeTargets, host, runtime, views } = setupTabHost();
		const runAction = runtime.runAction as unknown as ReturnType<typeof vi.fn>;
		const originalRunAction = runAction.getMockImplementation()! as (...args: unknown[]) => Promise<unknown>;
		runAction.mockImplementation(
			async (sessionId: string, action: string, args: Record<string, unknown>, provider: unknown, signal?: AbortSignal) => {
				if (action === "tab-select" && args.tabId === "t2" && popupSelects++ === 0) {
					syncStarted();
					popupSyncSignal = signal;
					return new Promise((resolve, reject) => {
						releaseFirstSync = () => resolve({});
						signal?.addEventListener(
							"abort",
							() => reject(Object.assign(new Error("cancelled"), { code: "AGENT_BROWSER_CANCELLED" })),
							{ once: true },
						);
					});
				}
				return originalRunAction(sessionId, action, args, provider, signal);
			},
		);

		try {
			await host.execute("sess-1", "tabs");
			views[0].webContents.openWindow("https://popup.example.test/");
			await vi.advanceTimersByTimeAsync(0);
			await started;

			const controller = new AbortController();
			const cancelled = host.execute("sess-1", "get", { property: "url" }, controller.signal);
			controller.abort();
			await expect(cancelled).rejects.toMatchObject({ code: "BROWSER_COMMAND_CANCELED" });

			const laterResult = host.execute("sess-1", "get", { property: "url" });
			await vi.advanceTimersByTimeAsync(4_999);
			expect(popupSyncSignal?.aborted).toBe(false);
			await vi.advanceTimersByTimeAsync(1);
			expect(popupSyncSignal?.aborted).toBe(true);
			await expect(laterResult).resolves.toMatchObject({
				value: "https://popup.example.test/",
				target: { tabId: "t2" },
			});
			expect(activeTargets.get("sess-1")).toBe("t2");
		} finally {
			releaseFirstSync?.();
			await vi.runAllTimersAsync();
			vi.useRealTimers();
		}
	});

	it("shares one ephemeral profile across a worker's tabs and isolates other workers", async () => {
		const { constructorOptions, host } = setupTabHost();
		await host.execute("sess-1", "tabs");
		await host.execute("sess-1", "tab-new");
		await host.execute("sess-2", "tabs");

		const firstPartition = constructorOptions[0].webPreferences.partition;
		expect(firstPartition).toMatch(/^persist:ao-browser-temporary-/);
		expect(constructorOptions[1].webPreferences.partition).toBe(firstPartition);
		expect(constructorOptions[2].webPreferences.partition).not.toBe(firstPartition);

		host.destroy("0:sess-1");
		await host.execute("sess-1", "tabs");
		expect(constructorOptions[3].webPreferences.partition).not.toBe(firstPartition);
	});

	it("drops a popup tab whose page closed itself and keeps applying layout", async () => {
		const { emit, host, invoke, sent, views } = setupTabHost();
		await host.execute("sess-1", "tabs"); // the agent starts the session: its tab, not the person's
		const { viewId } = (await invoke("browser:ensure", "sess-1")) as { viewId: string };
		await host.execute("sess-1", "open", { url: "http://localhost:3000" });
		views[0].webContents.openWindow("http://localhost:3000/__/auth/handler");
		await vi.waitFor(async () => {
			const tabs = (await invoke("browser:getTabs", viewId)) as BrowserTabsState;
			expect(tabs.activeTabId).toBe("t2");
		});

		// window.close() in a single-entry tab: Electron destroys the contents and
		// the view's webContents getter returns undefined from then on.
		const popup = views[1] as unknown as { webContents?: unknown; listeners: Map<string, () => void> };
		const destroyed = popup.listeners.get("destroyed")!;
		popup.webContents = undefined;
		views[1].setBounds.mockImplementation(() => {
			throw new Error("destroyed native views must not be laid out");
		});
		destroyed();

		const tabs = (await invoke("browser:getTabs", viewId)) as BrowserTabsState;
		expect(tabs.activeTabId).toBe("t1");
		expect(tabs.tabs.map((tab) => tab.id)).toEqual(["t1"]);
		expect(sent).toContainEqual({
			channel: "browser:tabsState",
			payload: expect.objectContaining({
				change: expect.objectContaining({ kind: "closed", tabId: "t2" }),
			}),
		});
		expect(() =>
			emit("browser:setBounds", {
				viewId,
				revision: 1,
				rect: { x: 0, y: 0, width: 400, height: 300 },
				visible: true,
			}),
		).not.toThrow();
	});

	it("leaves an empty browser when its only page closes itself", async () => {
		const { emit, host, invoke, views } = setupTabHost();
		await host.execute("sess-1", "tabs"); // the agent starts the session: its tab, not the person's
		const { viewId } = (await invoke("browser:ensure", "sess-1")) as { viewId: string };
		await host.execute("sess-1", "open", { url: "http://localhost:3000" });

		const electronSession = views[0].webContents.session;
		const only = views[0] as unknown as { webContents?: unknown; listeners: Map<string, () => void> };
		const destroyed = only.listeners.get("destroyed")!;
		only.webContents = undefined;
		destroyed();

		const tabs = (await invoke("browser:getTabs", viewId)) as BrowserTabsState;
		expect(tabs.tabs).toEqual([]);
		expect(tabs.activeTabId).toBe("");
		expect(electronSession.webRequest.onCompleted).toHaveBeenLastCalledWith(null);
		expect(electronSession.webRequest.onErrorOccurred).toHaveBeenLastCalledWith(null);
		expect(() =>
			emit("browser:setBounds", {
				viewId,
				revision: 1,
				rect: { x: 0, y: 0, width: 400, height: 300 },
				visible: true,
			}),
		).not.toThrow();
		await expect(host.execute("sess-1", "tab-new")).resolves.toMatchObject({ id: "t2" });
	});

	it("adopts Electron's guest without resetting its OAuth navigation", async () => {
		const { host, views, constructorOptions } = setupTabHost();
		await host.execute("sess-1", "open", { url: "https://example.test/" });
		const popupURL = "https://example.test/__/auth/handler?state=opaque";
		const handle = views[0].webContents.openWindow(popupURL);
		expect(handle).toBe(views[1].webContents);
		expect(constructorOptions[1].webContents).toBe(handle);
		expect(constructorOptions[1].webPreferences).toMatchObject({
			partition: constructorOptions[0].webPreferences.partition,
			contextIsolation: true,
			nodeIntegration: false,
			sandbox: true,
			preload: "/preload.js",
		});
		await vi.waitFor(() => expect(views[1].webContents.loadURL).toHaveBeenCalledExactlyOnceWith(popupURL));
		expect(views[1].webContents.loadURL).not.toHaveBeenCalledWith("about:blank");
	});

	it("allows blank popup bootstrap but blocks unsafe popup destinations", async () => {
		const { host, views } = setupTabHost();
		await host.execute("sess-1", "tabs");
		for (const url of ["file:///etc/passwd", "javascript:alert(1)", "custom://secret", "http://localhost:5173/"]) {
			expect(views[0].webContents.openWindow(url)).toBeNull();
		}
		expect(views).toHaveLength(1);
		expect(views[0].webContents.openWindow("about:blank")).toBe(views[1].webContents);
		await vi.waitFor(() => expect(views[1].webContents.loadURL).toHaveBeenCalledOnce());
	});

	it("navigates a target=_blank popup when Electron supplies no guest", async () => {
		const { host, views, constructorOptions } = setupTabHost();
		await host.execute("sess-1", "tabs");
		const handle = views[0].webContents.openWindow("https://example.test/link", false);
		expect(handle).toBe(views[1].webContents);
		expect(constructorOptions[1].webContents).toBeUndefined();
		await vi.waitFor(() => expect(views[1].webContents.getURL()).toBe("https://example.test/link"));
	});

	it("captures allowed popups as new tabs and closes tabs independently", async () => {
		const { host, views } = setupTabHost();
		await host.execute("sess-1", "open", { url: "http://localhost:3000" });

		views[0].webContents.openWindow("http://localhost:3000/popup");

		// Chromium owns the guest navigation after synchronous tab adoption.
		await vi.waitFor(async () => {
			const listed = (await host.execute("sess-1", "tabs")) as {
				activeTabId: string;
				tabs: Array<{ id: string; url: string }>;
			};
			expect(listed.activeTabId).toBe("t2");
			expect(listed.tabs[1]).toEqual(
				expect.objectContaining({ id: "t2", url: "http://localhost:3000/popup" }),
			);
		});

		await host.execute("sess-1", "tab-close");
		await expect(host.execute("sess-1", "tab-close")).rejects.toMatchObject({
			code: "CANNOT_CLOSE_LAST_TAB",
		});
	});

	it("closes the tab locally when the automation runtime reports its registry does not recognize it", async () => {
		const { invoke, runtime } = setupTabHost();
		const ensured = (await invoke("browser:ensure", "sess-1")) as { viewId: string };
		const viewId = ensured.viewId;
		await invoke("browser:openTab", { viewId });

		const before = (await invoke("browser:getTabs", viewId)) as { tabs: { id: string }[] };
		expect(before.tabs.map((tab) => tab.id)).toEqual(["t1", "t2"]);

		const runAction = runtime.runAction as unknown as ReturnType<typeof vi.fn>;
		const originalRunAction = runAction.getMockImplementation()! as (...args: unknown[]) => Promise<unknown>;
		runAction.mockImplementation(async (sessionId: string, action: string, args: Record<string, unknown>, provider: unknown) => {
			if (action === "tab-close" && String(args.tabId) === "t2") {
				throw Object.assign(new Error("Tab t2 not found; run `agent-browser tab` to list open tabs"), {
					code: "AGENT_BROWSER_COMMAND_FAILED",
				});
			}
			return originalRunAction(sessionId, action, args, provider);
		});

		const result = (await invoke("browser:closeTab", { viewId, tabId: "t2" })) as { tabs: { id: string }[] };
		expect(result.tabs.map((tab) => tab.id)).toEqual(["t1"]);
	});

	it("still surfaces an unrelated automation-runtime failure instead of silently closing the tab", async () => {
		const { invoke, runtime } = setupTabHost();
		const ensured = (await invoke("browser:ensure", "sess-1")) as { viewId: string };
		const viewId = ensured.viewId;
		await invoke("browser:openTab", { viewId });

		const runAction = runtime.runAction as unknown as ReturnType<typeof vi.fn>;
		const originalRunAction = runAction.getMockImplementation()! as (...args: unknown[]) => Promise<unknown>;
		runAction.mockImplementation(async (sessionId: string, action: string, args: Record<string, unknown>, provider: unknown) => {
			if (action === "tab-close" && String(args.tabId) === "t2") {
				throw Object.assign(new Error("agent-browser exited with code 1"), {
					code: "AGENT_BROWSER_START_FAILED",
				});
			}
			return originalRunAction(sessionId, action, args, provider);
		});

		await expect(invoke("browser:closeTab", { viewId, tabId: "t2" })).rejects.toThrow("agent-browser exited with code 1");

		const after = (await invoke("browser:getTabs", viewId)) as { tabs: { id: string }[] };
		expect(after.tabs.map((tab) => tab.id)).toEqual(["t1", "t2"]);
	});
});
