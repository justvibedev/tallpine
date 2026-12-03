import {
	describe,
	expect,
	it,
	vi,
} from "vitest";
import { type BrowserNavState } from "./browser-view-host";
import { browserProfilePartition, type BrowserProfile } from "../shared/browser-profiles";
import {
	setupTabHost,
} from "./browser-view-host-test-helpers";
import { fakeBrowserProfileStore } from "./browser-view-host-fake-profile-store";

vi.mock("./render-check-proxy", () => ({ startRenderCheckProxy: vi.fn(async () => 4321) }));

vi.mock("electron", async (importOriginal) => {
	const actual = await importOriginal<typeof import("electron")>();
	return { ...actual, net: { fetch: vi.fn() } };
});
describe("browser profile partitions and replacement", () => {
	const profile: BrowserProfile = {
		id: "22222222-2222-4222-8222-222222222222",
		name: "Work",
		createdAt: "2026-01-01T00:00:00.000Z",
		updatedAt: "2026-01-01T00:00:00.000Z",
	};

	it("cleans the old runtime before rebuilding tabs and preserves hardening on new views", async () => {
		const bindings = { "worker-1": profile.id };
		const store = fakeBrowserProfileStore(profile, bindings);
		const { constructorOptions, debuggerCommands, emit, host, invoke, runtime, sent, views } = setupTabHost(store);
		const nav = (await invoke("browser:ensure", "worker-1")) as BrowserNavState;
		await invoke("browser:navigate", { viewId: nav.viewId, url: "http://localhost:3000/" });
		// The agent command moves to its own agent tab; then the person opens another.
		await host.execute("worker-1", "network-start", { durationSeconds: 30 });
		await invoke("browser:openTab", { viewId: nav.viewId, url: "https://example.com/" });
		emit("browser:setBounds", {
			viewId: nav.viewId,
			revision: 1,
			rect: { x: 24, y: 32, width: 640, height: 420 },
			visible: true,
		});
		await invoke("browser:devtools", { viewId: nav.viewId, operation: "open" });
		await invoke("browser:annotation:setMode", { viewId: nav.viewId, enabled: true });

		const before = constructorOptions.length;
		const switched = await host.switchProfile(nav.viewId, null);
		expect(switched).toMatchObject({ profileId: null, temporary: true });
		// An explicit switch to Temporary is a durable choice, not the absence of one.
		expect(bindings["worker-1"]).toBeNull();
		expect(runtime.closeSession).toHaveBeenCalledWith("worker-1");
		expect(views.some((view) => view.webContents.closeDevTools.mock.calls.length > 0)).toBe(true);
		expect(views[0]!.webContents.close).toHaveBeenCalled();
		expect(views[1]!.webContents.close).toHaveBeenCalled();
		expect(views[2]!.webContents.close).toHaveBeenCalled();
		expect(debuggerCommands.some(({ method }) => method === "Network.enable")).toBe(true);
		expect(sent).toContainEqual({
			channel: "browser:annotation:canceled",
			payload: { viewId: nav.viewId, reason: "navigation" },
		});
		expect(constructorOptions.slice(before).every(({ webPreferences }) => webPreferences.partition?.startsWith("persist:ao-browser-temporary-") === true)).toBe(true);
		// The person's two tabs share the profile; the agent's tab (between them) has its own.
		expect(constructorOptions[before]!.webPreferences.partition).toBe(constructorOptions[before + 2]!.webPreferences.partition);
		expect(constructorOptions[before + 1]!.webPreferences.partition).not.toBe(constructorOptions[before]!.webPreferences.partition);
		for (const view of views.slice(before)) {
			expect(view.webContents.session.setPermissionCheckHandler).toHaveBeenCalledWith(expect.any(Function));
			expect(view.webContents.session.setPermissionRequestHandler).toHaveBeenCalledWith(expect.any(Function));
		}
		expect(
			views.slice(before).some((view) =>
				view.setBounds.mock.calls.some(
					([bounds]) => JSON.stringify(bounds) === JSON.stringify({ x: 24, y: 32, width: 640, height: 420 }),
				),
			),
		).toBe(true);

		// The Temporary session's agent works in its own tab (t2), not the person's active t3.
		const activeURL = await host.execute("worker-1", "get", { property: "url" });
		expect(activeURL).toMatchObject({ value: "about:blank" });
		expect(runtime.runAction).toHaveBeenCalledWith(
			"worker-1",
			"tab-select",
			{ tabId: "t2" },
			expect.anything(),
			undefined,
		);

		const sentBeforeStaleEvent = sent.length;
		const oldActiveDidNavigate = views[2]!.listeners.get("did-navigate") as
			| ((event: unknown, url: string) => void)
			| undefined;
		oldActiveDidNavigate?.({}, "https://stale.example/");
		expect(
			sent.slice(sentBeforeStaleEvent).filter(({ channel }) =>
				channel === "browser:navState" || channel === "browser:tabsState",
			),
		).toEqual([]);
	});

	it("defers a bound worker until an in-flight profile data operation finishes", async () => {
		const store = fakeBrowserProfileStore(profile, { "worker-1": profile.id });
		let operationInProgress = true;
		let release!: () => void;
		const held = new Promise<void>((resolve) => {
			release = resolve;
		});
		store.isProfileOperationInProgress = vi.fn(() => operationInProgress);
		store.waitForProfileOperation = vi.fn(async () => {
			await held;
			operationInProgress = false;
		});
		const { constructorOptions, invoke } = setupTabHost(store);

		const ensuring = invoke("browser:ensure", "worker-1");
		await new Promise<void>((resolve) => setImmediate(resolve));
		expect(constructorOptions).toHaveLength(0);
		release();
		await ensuring;
		expect(constructorOptions[0]!.webPreferences.partition).toBe(browserProfilePartition(profile.id));
	});

	it("stops an in-flight page load to switch profiles and reloads it in the new profile", async () => {
		const store = fakeBrowserProfileStore(profile, { "worker-1": profile.id });
		const { host, invoke, views } = setupTabHost(store);
		const nav = (await invoke("browser:ensure", "worker-1")) as BrowserNavState;
		let abort!: () => void;
		views[0]!.webContents.loadURL.mockImplementationOnce(
			() =>
				new Promise<void>((_resolve, reject) => {
					abort = () => reject(Object.assign(new Error("ERR_ABORTED (-3)"), { errorCode: -3 }));
				}),
		);
		const stop = vi.fn(() => abort());
		(views[0]!.webContents as unknown as { stop: () => void }).stop = stop;

		const navigation = invoke("browser:navigate", { viewId: nav.viewId, url: "https://example.com/" });
		await new Promise<void>((resolve) => setImmediate(resolve));
		expect(host.getProfileSwitchInfo(nav.viewId)).toMatchObject({ agentActive: false });

		await expect(host.switchProfile(nav.viewId, null)).resolves.toMatchObject({ profileId: null, temporary: true });
		await navigation;
		expect(stop).toHaveBeenCalled();
		expect(views[1]!.webContents.loadURL).toHaveBeenCalledWith("https://example.com/");
	});

	it("keeps the newest pending navigation when an older load of the same URL aborts", async () => {
		const store = fakeBrowserProfileStore(profile, { "worker-1": profile.id });
		const { host, invoke, views } = setupTabHost(store);
		const nav = (await invoke("browser:ensure", "worker-1")) as BrowserNavState;
		await invoke("browser:navigate", { viewId: nav.viewId, url: "https://first.example/" });
		const aborted = () => Object.assign(new Error("ERR_ABORTED (-3)"), { errorCode: -3 });
		let abortOlder!: () => void;
		let abortNewer!: () => void;
		views[0]!.webContents.loadURL
			.mockImplementationOnce(() => new Promise<void>((_resolve, reject) => {
				abortOlder = () => reject(aborted());
			}))
			.mockImplementationOnce(() => new Promise<void>((_resolve, reject) => {
				abortNewer = () => reject(aborted());
			}));
		(views[0]!.webContents as unknown as { stop: () => void }).stop = () => abortNewer();

		const older = invoke("browser:navigate", { viewId: nav.viewId, url: "https://second.example/" });
		await new Promise<void>((resolve) => setImmediate(resolve));
		const newer = invoke("browser:navigate", { viewId: nav.viewId, url: "https://second.example/" });
		await new Promise<void>((resolve) => setImmediate(resolve));
		abortOlder();
		await older;

		await expect(host.switchProfile(nav.viewId, null)).resolves.toMatchObject({ temporary: true });
		await newer;
		expect(views[1]!.webContents.loadURL).toHaveBeenCalledWith("https://second.example/");
	});

	it("starts an unbound worker in Temporary when no default profile is set, even with saved profiles", async () => {
		const bindings: Record<string, string | null> = {};
		const store = fakeBrowserProfileStore(profile, bindings);
		const { host, invoke } = setupTabHost(store);
		const nav = (await invoke("browser:ensure", "worker-1")) as BrowserNavState;
		expect(host.getProfileState(nav.viewId)).toMatchObject({ profileId: null, temporary: true });
	});

	it("bounds tab readiness so a stuck initial load cannot wedge the session queue", async () => {
		const store = fakeBrowserProfileStore(profile, { "worker-1": profile.id });
		let holdLoads = true;
		const { host, invoke } = setupTabHost(
			store,
			false,
			async () => {
				if (holdLoads) await new Promise(() => {});
			},
			undefined,
			undefined,
			{ entryReadyTimeoutMs: 20 },
		);
		const nav = (await invoke("browser:ensure", "worker-1")) as BrowserNavState;

		// A native command awaiting tab readiness must fail typed instead of
		// hanging forever — and keep failing fast, never wedging the queue.
		await expect(host.execute("worker-1", "snapshot", {})).rejects.toMatchObject({
			code: "BROWSER_DEVTOOLS_UNAVAILABLE",
		});
		await expect(host.execute("worker-1", "snapshot", {})).rejects.toMatchObject({
			code: "BROWSER_DEVTOOLS_UNAVAILABLE",
		});

		// Recovery path: once loads settle again, a fresh tab serves commands.
		holdLoads = false;
		host.destroy(nav.viewId);
		await invoke("browser:ensure", "worker-1");
		await expect(host.execute("worker-1", "snapshot", {})).resolves.toBeTruthy();
	});

	it("restores readiness when a timed-out initial load later succeeds", async () => {
		const store = fakeBrowserProfileStore(profile, { "worker-1": null });
		let release: () => void = () => {};
		const gate = new Promise<void>((r) => {
			release = r;
		});
		let gatedFirstLoad = true;
		const { host } = setupTabHost(
			store,
			false,
			async (_viewIndex, url) => {
				if (gatedFirstLoad && url === "about:blank") {
					gatedFirstLoad = false;
					await gate;
				}
			},
			undefined,
			undefined,
			{ entryReadyTimeoutMs: 20 },
		);
		// The agent's command starts the session, so the stuck load is its own tab's.

		// The initial about:blank load is stuck past the readiness deadline, so a
		// command fails typed instead of hanging.
		await expect(host.execute("worker-1", "snapshot", {})).rejects.toMatchObject({
			code: "BROWSER_DEVTOOLS_UNAVAILABLE",
		});

		// The same load then completes: readiness must be restored so the SAME tab
		// serves commands again, without recreating it.
		release();
		await vi.waitFor(async () => {
			await expect(
				host.execute("worker-1", "snapshot", {}),
			).resolves.toBeTruthy();
		});
	});

	it("releases profile usage when worker tab startup fails", async () => {
		const store = fakeBrowserProfileStore(profile, { "worker-1": profile.id });
		const failing = setupTabHost(store, true);

		await expect(failing.invoke("browser:ensure", "worker-1")).rejects.toThrow(
			"browser view startup failed",
		);
		expect(failing.host.isProfileLive(profile.id)).toBe(false);
		expect(failing.host.getProfileState("1:worker-1")).toBeNull();
	});

	it("releases live usage through destroy, destroyAll, and dispose", async () => {
		const store = fakeBrowserProfileStore(profile, { "worker-1": profile.id });
		const first = setupTabHost(store);
		const nav = (await first.invoke("browser:ensure", "worker-1")) as BrowserNavState;
		expect(first.host.isProfileLive(profile.id)).toBe(true);
		first.host.destroy(nav.viewId);
		expect(first.host.isProfileLive(profile.id)).toBe(false);

		const second = setupTabHost(store);
		await second.invoke("browser:ensure", "worker-1");
		second.host.destroyAll();
		expect(second.host.isProfileLive(profile.id)).toBe(false);

		const third = setupTabHost(store);
		await third.invoke("browser:ensure", "worker-1");
		await third.host.dispose();
		expect(third.host.isProfileLive(profile.id)).toBe(false);
	});

	it("clears an old temporary partition only after a switch to a profile succeeds", async () => {
		const bindings: Record<string, string> = {};
		const store = fakeBrowserProfileStore(profile, bindings);
		const clearBrowserProfileData = vi.fn(async (_partition: string) => undefined);
		const { constructorOptions, host, invoke } = setupTabHost(
			store,
			false,
			undefined,
			undefined,
			clearBrowserProfileData,
		);
		const nav = (await invoke("browser:ensure", "worker-1")) as BrowserNavState;
		await host.switchProfile(nav.viewId, null);
		const temporaryPartition = constructorOptions.at(-1)!.webPreferences.partition!;

		const switched = await host.switchProfile(nav.viewId, profile.id);

		expect(switched).toMatchObject({ profileId: profile.id, temporary: false });
		expect(bindings["worker-1"]).toBe(profile.id);
		expect(clearBrowserProfileData).toHaveBeenCalledWith(temporaryPartition);
		expect(constructorOptions.at(-1)!.webPreferences.partition).toBe(browserProfilePartition(profile.id));
	});

	it("does not clear a temporary partition when a failed profile switch rolls back to it", async () => {
		const bindings: Record<string, string | null> = {};
		const store = fakeBrowserProfileStore(profile, bindings);
		const clearBrowserProfileData = vi.fn(async (_partition: string) => undefined);
		let failReplacementStartup = false;
		const { constructorOptions, host, invoke } = setupTabHost(
			store,
			false,
			async (viewIndex, url) => {
				if (viewIndex > 0 && url === "about:blank" && failReplacementStartup) {
					failReplacementStartup = false;
					throw new Error("replacement startup failed");
				}
			},
			undefined,
			clearBrowserProfileData,
		);
		const nav = (await invoke("browser:ensure", "worker-1")) as BrowserNavState;
		await host.switchProfile(nav.viewId, null);
		const temporaryPartition = constructorOptions.at(-1)!.webPreferences.partition!;
		await invoke("browser:navigate", { viewId: nav.viewId, url: "https://example.com/" });
		failReplacementStartup = true;

		await expect(host.switchProfile(nav.viewId, profile.id)).rejects.toThrow("replacement startup failed");

		// The explicit Temporary choice made before the failed switch is still recorded.
		expect(bindings["worker-1"]).toBeNull();
		expect(host.getProfileState(nav.viewId)).toMatchObject({ profileId: null, temporary: true });
		expect(constructorOptions.at(-1)!.webPreferences.partition).toBe(temporaryPartition);
		expect(clearBrowserProfileData).not.toHaveBeenCalled();
	});

	// Regression, reproduced live: after a profile pick the dropdown returns
	// focus to "Browser controls", whose tooltip raises the overlay while the
	// replacement tabs are still reloading. The macOS surface refresh then hit
	// the empty activeTabId and crashed the main process ("A JavaScript error
	// occurred in the main process: Active browser tab is unavailable").
	it("keeps an active tab for overlay refreshes and renderer calls while a profile switch reloads tabs", async () => {
		const store = fakeBrowserProfileStore(profile, { "worker-1": profile.id });
		let releaseReload!: () => void;
		let replacementReloadStarted!: () => void;
		const reloadHeld = new Promise<void>((resolve) => {
			releaseReload = resolve;
		});
		const replacementStarted = new Promise<void>((resolve) => {
			replacementReloadStarted = resolve;
		});
		const fixture = setupTabHost(store, false, async (viewIndex, url) => {
			if (viewIndex > 0 && url === "https://example.com/") {
				replacementReloadStarted();
				await reloadHeld;
			}
		});
		const nav = (await fixture.invoke("browser:ensure", "worker-1")) as BrowserNavState;
		fixture.emit("browser:setBounds", {
			viewId: nav.viewId,
			revision: 1,
			rect: { x: 24, y: 32, width: 640, height: 420 },
			visible: true,
		});
		await fixture.invoke("browser:navigate", { viewId: nav.viewId, url: "https://example.com/" });

		const switching = fixture.host.switchProfile(nav.viewId, null);
		await replacementStarted;
		expect(() => fixture.host.refreshLastFocusedPanelSurface()).not.toThrow();
		await expect(fixture.invoke("browser:ensure", "worker-1")).resolves.toMatchObject({ viewId: nav.viewId });
		await new Promise((resolve) => setTimeout(resolve, 0));
		releaseReload();

		await expect(switching).resolves.toMatchObject({ profileId: null, temporary: true });
		expect(() => fixture.host.refreshLastFocusedPanelSurface()).not.toThrow();
	});

	it("does not recreate tabs after a worker is destroyed during profile replacement", async () => {
		const bindings = { "worker-1": profile.id };
		const store = fakeBrowserProfileStore(profile, bindings);
		let releaseReload!: () => void;
		let replacementReloadStarted!: () => void;
		const reloadHeld = new Promise<void>((resolve) => {
			releaseReload = resolve;
		});
		const replacementStarted = new Promise<void>((resolve) => {
			replacementReloadStarted = resolve;
		});
		const fixture = setupTabHost(store, false, async (viewIndex, url) => {
			if (viewIndex > 0 && url === "https://example.com/") {
				replacementReloadStarted();
				await reloadHeld;
			}
		});
		const nav = (await fixture.invoke("browser:ensure", "worker-1")) as BrowserNavState;
		await fixture.invoke("browser:navigate", { viewId: nav.viewId, url: "https://example.com/" });

		const switching = fixture.host.switchProfile(nav.viewId, null);
		await replacementStarted;
		expect(fixture.views).toHaveLength(2);
		fixture.host.destroy(nav.viewId);
		releaseReload();

		await expect(switching).rejects.toMatchObject({ code: "BROWSER_TARGET_UNAVAILABLE" });
		expect(fixture.views).toHaveLength(2);
		expect(fixture.views[1]!.webContents.close).toHaveBeenCalled();
		expect(bindings["worker-1"]).toBe(profile.id);
	});

	it("lets agent tab-new and tab-close admitted before a switch finish during the wait", async () => {
		const store = fakeBrowserProfileStore(profile, { "worker-1": profile.id });
		const { host, invoke, runtime } = setupTabHost(store);
		const nav = (await invoke("browser:ensure", "worker-1")) as BrowserNavState;
		const runAction = vi.mocked(runtime.runAction);
		const original = runAction.getMockImplementation()!;
		const holdOnce = (action: string) => {
			let release!: () => void;
			const held = new Promise<void>((resolve) => {
				release = resolve;
			});
			let holding = true;
			runAction.mockImplementation(async (...args: Parameters<typeof original>) => {
				if (holding && args[1] === action) {
					holding = false;
					await held;
				}
				return original(...args);
			});
			return () => release();
		};

		const releaseNew = holdOnce("tab-new");
		const opening = host.execute("worker-1", "tab-new");
		await new Promise<void>((resolve) => setImmediate(resolve));
		const firstSwitch = host.switchProfile(nav.viewId, null);
		await new Promise<void>((resolve) => setImmediate(resolve));
		releaseNew();
		await expect(opening).resolves.toBeDefined();
		await expect(firstSwitch).resolves.toMatchObject({ temporary: true });
		expect(await invoke("browser:getTabs", nav.viewId)).toMatchObject({
			tabs: [expect.anything(), expect.anything()],
		});

		const releaseClose = holdOnce("tab-close");
		const closing = host.execute("worker-1", "tab-close", { tabId: "t2" });
		await new Promise<void>((resolve) => setImmediate(resolve));
		const secondSwitch = host.switchProfile(nav.viewId, profile.id);
		await new Promise<void>((resolve) => setImmediate(resolve));
		releaseClose();
		await expect(closing).resolves.toBeDefined();
		await expect(secondSwitch).resolves.toMatchObject({ profileId: profile.id });
		expect(await invoke("browser:getTabs", nav.viewId)).toMatchObject({ tabs: [expect.anything()] });
	});

	it("gives up on time when an agent-browser command outlasts the switch deadline", async () => {
		const store = fakeBrowserProfileStore(profile, { "worker-1": profile.id });
		const { host, invoke, runtime } = setupTabHost(store);
		const nav = (await invoke("browser:ensure", "worker-1")) as BrowserNavState;
		let release!: () => void;
		const pending = new Promise<void>((resolve) => {
			release = resolve;
		});
		vi.mocked(runtime.runAction).mockImplementationOnce(async () => {
			await pending;
			return {};
		});
		vi.useFakeTimers();
		try {
			const command = host.execute("worker-1", "open", { url: "http://localhost:3000/" });
			await vi.advanceTimersByTimeAsync(0);
			const switching = host.switchProfile(nav.viewId, null);
			const outcome = switching.then(
				() => "switched",
				(error: { code?: string }) => error.code,
			);
			await vi.advanceTimersByTimeAsync(10_000);
			await expect(outcome).resolves.toBe("BROWSER_PROFILE_ACTIVE");
			// profileSwitching is cleared, so the still-running command alone
			// keeps the switch blocked and nothing else is refused as "switching".
			expect(host.getProfileSwitchInfo(nav.viewId)).toMatchObject({ agentActive: true });
			release();
			await command;
			expect(host.getProfileSwitchInfo(nav.viewId)).toMatchObject({ agentActive: false });
			const retry = host.switchProfile(nav.viewId, null);
			await vi.advanceTimersByTimeAsync(0);
			await expect(retry).resolves.toMatchObject({ profileId: null, temporary: true });
		} finally {
			vi.useRealTimers();
		}
	});

	it("waits for an in-flight agent-browser command, refuses new ones, then switches", async () => {
		const store = fakeBrowserProfileStore(profile, { "worker-1": profile.id });
		const { host, invoke, runtime } = setupTabHost(store);
		const nav = (await invoke("browser:ensure", "worker-1")) as BrowserNavState;
		let release!: () => void;
		const pending = new Promise<void>((resolve) => {
			release = resolve;
		});
		vi.mocked(runtime.runAction).mockImplementationOnce(async () => {
			await pending;
			return {};
		});

		const command = host.execute("worker-1", "open", { url: "http://localhost:3000/" });
		await new Promise<void>((resolve) => setImmediate(resolve));
		expect(host.getProfileSwitchInfo(nav.viewId)).toMatchObject({ agentActive: true });
		const switching = host.switchProfile(nav.viewId, null);
		await new Promise<void>((resolve) => setImmediate(resolve));
		await expect(host.execute("worker-1", "get", { property: "url" })).rejects.toMatchObject({
			code: "BROWSER_PROFILE_SWITCHING",
		});
		release();
		await command;
		await expect(switching).resolves.toMatchObject({ profileId: null, temporary: true });
	});
});
