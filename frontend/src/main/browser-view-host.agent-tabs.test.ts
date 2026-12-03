import {
	describe,
	expect,
	it,
	vi,
} from "vitest";
import { type BrowserTabsState } from "./browser-view-host";
import { type BrowserProfile } from "../shared/browser-profiles";
import type { BrowserProfileStore } from "./browser-profile-store";
import { AGENT_VIEWER, setupTabHost } from "./browser-view-host-test-helpers";
import { fakeBrowserProfileStore } from "./browser-view-host-fake-profile-store";

vi.mock("./render-check-proxy", () => ({ startRenderCheckProxy: vi.fn(async () => 4321) }));

vi.mock("electron", async (importOriginal) => {
	const actual = await importOriginal<typeof import("electron")>();
	return { ...actual, net: { fetch: vi.fn() } };
});
describe("agent browser runtime", () => {
	describe("agent browser tabs", () => {
		const report = (over: Record<string, unknown> = {}) => "__tallpine_remote_tab__" + JSON.stringify({
			tabId: "R1", url: "https://en.wikipedia.org/wiki/Starfish", title: "Starfish - Wikipedia", favicon: "", loading: false, back: true, fwd: false,
			tabs: [{ id: "R1", title: "Starfish - Wikipedia", url: "https://en.wikipedia.org/wiki/Starfish" }],
			...over,
		});
		const both = [{ id: "R1", title: "Starfish", url: "" }, { id: "R2", title: "GitHub", url: "https://github.com/" }];
		const viewer = `${AGENT_VIEWER}?embed=1&sq=70&ss=1`;
		// The sync runs off the reporting tab's own event.
		const settle = () => new Promise((resolve) => setTimeout(resolve, 0));
		type Tab = { id: string; url: string; title: string; active: boolean; favicon?: string; remote?: { tabId: string } };
		// A remote session's view: its first tab (t1) and the agent browser (a1, views[1]).
		const openAgent = async (store?: BrowserProfileStore) => {
			const host = setupTabHost(store);
			const { viewId } = (await host.invoke("browser:ensure", "sess-1")) as { viewId: string };
			await host.invoke("browser:openTab", { viewId, url: viewer });
			await settle();
			const tabs = async () => ((await host.invoke("browser:getTabs", viewId)) as { tabs: Tab[] }).tabs;
			return { ...host, viewId, tabs, agent: host.views[1].webContents };
		};
		it("puts the agent tab in front of a panel with no tabs, so the panel always has an active tab", async () => {
			const host = setupTabHost();
			// The panel opened empty (or the person closed every tab) before the agent first browsed.
			const { viewId } = (await host.invoke("browser:ensure", "sess-1", false)) as { viewId: string };
			await host.invoke("browser:openTab", { viewId, url: viewer });
			await settle();
			const state = (await host.invoke("browser:getTabs", viewId)) as { tabs: Tab[]; activeTabId: string };
			expect(state.tabs).toHaveLength(1);
			expect(state.activeTabId).toBe(state.tabs[0].id);
			// Laying the panel out reads the active tab: it must not throw in main.
			expect(() => host.emit("browser:setBounds", { viewId, revision: 1, rect: { x: 0, y: 0, width: 800, height: 600 }, visible: true })).not.toThrow();
		});
		// A viewer page whose script runs: a failed load leaves an error page without __rbHost.
		const running = (contents: { executeJavaScript: ReturnType<typeof vi.fn> }) =>
			contents.executeJavaScript.mockImplementation(async (script: string) => script.startsWith("typeof window.__rbHost") || undefined);
		// agent-browser knows only the targets Tallpine lists, never agent tabs.
		const nativeSeesOnlyListed = (runtime: import("./agent-browser-runtime/runtime").AgentBrowserRuntime) => {
			const native = vi.mocked(runtime.runAction).getMockImplementation()!;
			vi.mocked(runtime.runAction).mockImplementation(async (sessionId, action, args, provider, signal) => {
				if ((action === "tab-select" || action === "tab-close") && !provider.listTargets().some((target) => target.id === args.tabId)) {
					throw Object.assign(new Error(`Tab ${String(args.tabId)} not found`), { code: "AGENT_BROWSER_COMMAND_FAILED" });
				}
				return native(sessionId, action, args, provider, signal);
			});
		};

		it("shows and drives the agent browser page its viewer reports, like any tab", async () => {
			const { invoke, agent, viewId, tabs } = await openAgent();
			agent.emitConsoleMessage(0, report());
			expect(agent.executeJavaScript).not.toHaveBeenCalledWith("window.__rbHost && window.__rbHost.show(true)");
			// Only the tab in front streams: Chrome paints only the agent's front page.
			await invoke("browser:selectTab", { viewId, tabId: "a1" });
			expect(agent.executeJavaScript).toHaveBeenCalledWith("window.__rbHost && window.__rbHost.show(true)");
			agent.emitConsoleMessage(0, report({ shown: true }));
			expect((await tabs())[1]).toMatchObject({ id: "a1", url: "https://en.wikipedia.org/wiki/Starfish", title: "Starfish - Wikipedia", remote: { tabId: "R1" } });
			expect(await invoke("browser:goBack", viewId)).toMatchObject({ url: "https://en.wikipedia.org/wiki/Starfish", canGoBack: true, canGoForward: false });
			expect(agent.executeJavaScript).toHaveBeenCalledWith("window.__rbHost && window.__rbHost.back()");
			await invoke("browser:navigate", { viewId, url: "https://example.com/" });
			expect(agent.executeJavaScript).toHaveBeenCalledWith('window.__rbHost && window.__rbHost.navigate("https://example.com/")');
			expect(agent.loadURL).not.toHaveBeenCalledWith("https://example.com/");
			await invoke("browser:selectTab", { viewId, tabId: "t1" });
			expect(agent.executeJavaScript).toHaveBeenCalledWith("window.__rbHost && window.__rbHost.show(false)");
		});

		it("believes reports only from Tallpine's agent-browser viewer", async () => {
			const { invoke, views } = setupTabHost();
			const { viewId } = (await invoke("browser:ensure", "sess-1")) as { viewId: string };
			await invoke("browser:navigate", { viewId, url: "https://evil.example/v/cdp" });
			views[0].webContents.emitConsoleMessage(0, report({ url: "https://bank.example/", title: "Your bank", tabs: both }));
			await settle();
			const { tabs } = (await invoke("browser:getTabs", viewId)) as { tabs: Tab[] };
			expect(tabs).toHaveLength(1);
			expect(tabs[0]).toMatchObject({ url: "https://evil.example/v/cdp" });
			expect(tabs[0].remote).toBeUndefined();
		});

		it("opens the agent browser once, behind the page in use", async () => {
			const { invoke, views, viewId, tabs } = await openAgent();
			await invoke("browser:openTab", { viewId, url: viewer });
			await settle();
			expect(await tabs()).toMatchObject([{ id: "t1", active: true }, { id: "a1", active: false, remote: { tabId: "" } }]);
			expect(views).toHaveLength(2);
			expect(views[1].webContents.loadURL).toHaveBeenCalledWith(viewer);
		});

		it("gives each agent page exactly one tab, however many viewers report", async () => {
			const { invoke, agent, views, viewId, tabs } = await openAgent();
			agent.emitConsoleMessage(0, report({ tabs: both }));
			agent.emitConsoleMessage(0, report({ tabs: both, loading: true }));
			await settle();
			// Shown, a2 loads its viewer, which reports too.
			await invoke("browser:selectTab", { viewId, tabId: "a2" });
			await settle();
			views[2].webContents.emitConsoleMessage(0, report({ tabId: "R2", tabs: both }));
			await settle();
			expect(await tabs()).toMatchObject([{ id: "t1" }, { id: "a1", remote: { tabId: "R1" } }, { id: "a2", active: true, remote: { tabId: "R2" } }]);
			expect(views[2].webContents.loadURL).toHaveBeenCalledWith(`${viewer}&tab=R2`);
			expect(views).toHaveLength(3);
		});

		it("switches to a tab the agent opened from the tab in use", async () => {
			const { invoke, agent, viewId, tabs } = await openAgent();
			await invoke("browser:selectTab", { viewId, tabId: "a1" });
			agent.emitConsoleMessage(0, report({ tabs: both, follow: "R2" }));
			await settle();
			expect(await tabs()).toMatchObject([{ id: "t1" }, { id: "a1", active: false }, { id: "a2", active: true }]);
		});

		it("closes a tab whose page closed, back to its opener, but keeps the last one", async () => {
			const { invoke, agent, views, viewId, tabs } = await openAgent();
			agent.emitConsoleMessage(0, report({ tabs: both }));
			await settle();
			await invoke("browser:selectTab", { viewId, tabId: "a2" });
			views[2].webContents.emitConsoleMessage(0, report({ tabId: "R2", closed: { next: "R1" }, tabs: both.slice(0, 1) }));
			await settle();
			expect(await tabs()).toMatchObject([{ id: "t1" }, { id: "a1", active: true }]);
			agent.emitConsoleMessage(0, report({ closed: { next: "" }, tabs: [] }));
			await settle();
			expect(await tabs()).toMatchObject([{ id: "t1" }, { id: "a1", remote: { tabId: "R1" } }]);
		});

		it("closes the page in the agent browser when the person closes its tab, and keeps it closed", async () => {
			const { invoke, agent, views, viewId, tabs } = await openAgent();
			agent.emitConsoleMessage(0, report({ tabs: both }));
			await settle();
			views[2].webContents.emitConsoleMessage(0, report({ tabId: "R2", tabs: both }));
			await invoke("browser:closeTab", { viewId, tabId: "a1" });
			expect(agent.executeJavaScript).toHaveBeenCalledWith('window.__rbHost && window.__rbHost.close("R1")');
			// The other viewer has not heard yet that R1 closed.
			views[2].webContents.emitConsoleMessage(0, report({ tabId: "R2", tabs: both }));
			await settle();
			expect(await tabs()).toMatchObject([{ id: "t1" }, { id: "a2", remote: { tabId: "R2" } }]);
		});

		it("keeps agent tabs apart from local browser automation", async () => {
			const { invoke, runtime, agent, viewId, tabs } = await openAgent();
			agent.emitConsoleMessage(0, report({ tabs: both }));
			await settle();
			// agent-browser numbers the tabs it sees t1, t2, ...: Tallpine's must match.
			await invoke("browser:openTab", { viewId, url: "https://example.com/" });
			expect((await tabs()).map((tab) => tab.id)).toEqual(["t1", "a1", "a2", "t2"]);
			await invoke("browser:selectTab", { viewId, tabId: "a1" });
			expect(runtime.runAction).not.toHaveBeenCalledWith(expect.anything(), "tab-select", { tabId: "a1" }, expect.anything());
			const [, , , targets] = vi.mocked(runtime.runAction).mock.calls.at(-1)!;
			expect((targets as { listTargets: () => Array<{ id: string }> }).listTargets().map((target) => target.id)).toEqual(["t1", "t2"]);
		});

		it("moves agent tabs to a reconnected host's new origin", async () => {
			const { invoke, agent, viewId } = await openAgent();
			agent.emitConsoleMessage(0, report());
			await settle();
			const moved = "https://ao-preview-agent.localhost:51000/v/cdp?embed=1&sq=70&ss=1";
			await invoke("browser:openTab", { viewId, url: moved });
			await settle();
			expect(agent.loadURL).toHaveBeenLastCalledWith(`${moved}&tab=R1`);
		});

		it("never loads another page in an agent tab", async () => {
			const { invoke, agent, viewId, tabs } = await openAgent();
			await invoke("browser:selectTab", { viewId, tabId: "a1" });
			// An address typed before its viewer runs has no page to go to yet.
			await invoke("browser:navigate", { viewId, url: "https://example.com/" });
			await invoke("browser:clear", viewId);
			expect(agent.getURL()).toBe(viewer);
			expect(await tabs()).toHaveLength(2);
		});

		// A key pressed in a tab's page (the tab's own before-input-event).
		const press = (view: { listeners: Map<string, (...args: never[]) => void> }, input: Record<string, unknown>) => {
			const listener = view.listeners.get("before-input-event") as unknown as (
				event: { preventDefault: () => void },
				input: Record<string, unknown>,
			) => void;
			const event = { preventDefault: vi.fn() };
			listener(event, { type: "keyDown", control: false, meta: false, shift: false, alt: false, ...input });
			return event;
		};
		const three = [...both, { id: "R3", title: "Docs", url: "https://docs.example/" }];
		// t1, a1 (R1), a2 (R2) and, given three pages, a3 (R3): each viewer has
		// reported. A tab's viewer loads when the tab is first shown; t1 is in
		// front again after.
		const openAgentPages = async (pages = both) => {
			const host = await openAgent();
			host.agent.emitConsoleMessage(0, report({ tabs: pages }));
			await settle();
			for (const [index, page] of pages.slice(1).entries()) {
				await host.invoke("browser:selectTab", { viewId: host.viewId, tabId: `a${index + 2}` });
				await settle();
				host.views[index + 2].webContents.emitConsoleMessage(0, report({ tabId: page.id, tabs: pages }));
			}
			await host.invoke("browser:selectTab", { viewId: host.viewId, tabId: "t1" });
			await settle();
			return host;
		};

		it("closes an agent tab on Cmd+W as its close button does: its page closes and stays closed, without agent-browser", async () => {
			const { invoke, agent, views, viewId, tabs, runtime } = await openAgentPages();
			nativeSeesOnlyListed(runtime);
			await invoke("browser:selectTab", { viewId, tabId: "a2" });
			press(views[2], { key: "w", control: true });
			await settle();
			expect(views[2].webContents.executeJavaScript).toHaveBeenCalledWith('window.__rbHost && window.__rbHost.close("R2")');
			expect((await tabs()).map((tab) => tab.id)).toEqual(["t1", "a1"]);
			expect(vi.mocked(runtime.runAction).mock.calls.filter(([, , args]) => String(args.tabId).startsWith("a"))).toEqual([]);
			// a1's viewer has not heard yet that R2 closed.
			agent.emitConsoleMessage(0, report({ tabs: both, loading: true }));
			await settle();
			expect((await tabs()).map((tab) => tab.id)).toEqual(["t1", "a1"]);
		});

		it("never reopens a page the agent closed from another viewer's late report", async () => {
			const { agent, views, tabs } = await openAgentPages();
			views[2].webContents.emitConsoleMessage(0, report({ tabId: "R2", closed: { next: "R1" }, tabs: both.slice(0, 1) }));
			await settle();
			expect((await tabs()).map((tab) => tab.id)).toEqual(["t1", "a1"]);
			agent.emitConsoleMessage(0, report({ tabs: both, loading: true }));
			await settle();
			expect((await tabs()).map((tab) => tab.id)).toEqual(["t1", "a1"]);
		});

		it("finishes a close, without an error, whatever lands while its page is closing", async () => {
			const { invoke, views, viewId } = await openAgentPages();
			const sent: Array<(value?: unknown) => void> = [];
			views[2].webContents.executeJavaScript.mockImplementation((script: string) =>
				script.includes(".close(") ? new Promise((resolve) => sent.push(resolve)) : Promise.resolve(undefined));
			// A double click on its close button.
			const first = invoke("browser:closeTab", { viewId, tabId: "a2" });
			const second = invoke("browser:closeTab", { viewId, tabId: "a2" });
			// The page closed and its viewer said so before close() came back.
			views[2].webContents.emitConsoleMessage(0, report({ tabId: "R2", closed: { next: "R1" }, tabs: both.slice(0, 1) }));
			await settle();
			sent.forEach((resolve) => resolve());
			expect(await first).toMatchObject({ tabs: [{ id: "t1" }, { id: "a1" }] });
			expect(await second).toMatchObject({ tabs: [{ id: "t1" }, { id: "a1" }] });
		});

		it("leaves the keyboard where it is when a page closes on its own, and moves it only to the tab shown", async () => {
			const focusOf = (view: { webContents: unknown }) => vi.mocked((view.webContents as { focus: () => void }).focus);
			const focused = (host: { views: Array<{ webContents: unknown }> }) =>
				host.views.flatMap((view, index) => (focusOf(view).mock.calls.length ? [index] : []));
			for (const hadFocus of [false, true]) {
				const host = await openAgentPages(three);
				await host.invoke("browser:selectTab", { viewId: host.viewId, tabId: "a2" });
				(host.views[2].webContents as unknown as { isFocused?: () => boolean }).isFocused = () => hadFocus;
				host.views.forEach((view) => focusOf(view).mockClear());
				// R2 (opened from R1) closes by itself; a3 is the last tab.
				host.views[2].webContents.emitConsoleMessage(0, report({ tabId: "R2", closed: { next: "R1" }, tabs: [three[0], three[2]] }));
				await settle();
				const { activeTabId } = (await host.invoke("browser:getTabs", host.viewId)) as { activeTabId: string };
				expect(activeTabId).toBe("a1");
				// a1 is views[1]: never a3 (views[3]), the tab that is not shown.
				expect(focused(host)).toEqual(hadFocus ? [1] : []);
			}
		});

		it("drives the agent page from Reload, Back and Forward keys and the app menu, never the viewer's history", async () => {
			const { host, invoke, agent, views, viewId } = await openAgent();
			agent.emitConsoleMessage(0, report());
			await invoke("browser:selectTab", { viewId, tabId: "a1" });
			agent.emitConsoleMessage(0, report({ shown: true }));
			const viewerPage = agent as unknown as Record<string, unknown>;
			const viewerReload = vi.fn();
			const viewerBack = vi.fn();
			const viewerForward = vi.fn();
			Object.assign(viewerPage, { reload: viewerReload, goBack: viewerBack, goForward: viewerForward, canGoBack: () => true, canGoForward: () => true });
			running(agent);
			agent.executeJavaScript.mockClear();
			press(views[1], { key: "r", control: true });
			press(views[1], { key: "ArrowLeft", alt: true });
			press(views[1], { key: "ArrowRight", alt: true });
			await settle();
			// Reload goes once the viewer is known to run (else it reloads the viewer).
			const scripts = () => agent.executeJavaScript.mock.calls.map(([script]) => script).filter((script) => !script.startsWith("typeof"));
			expect(scripts()).toEqual([
				"window.__rbHost && window.__rbHost.back()",
				"window.__rbHost && window.__rbHost.forward()",
				"window.__rbHost && window.__rbHost.reload()",
			]);
			// The app menu's View › Reload (main.ts).
			expect(host.reloadAgentTab(agent)).toBe(true);
			await settle();
			expect(scripts().at(-1)).toBe("window.__rbHost && window.__rbHost.reload()");
			expect(viewerReload).not.toHaveBeenCalled();
			expect(viewerBack).not.toHaveBeenCalled();
			expect(viewerForward).not.toHaveBeenCalled();
			// Cmd+Shift+R is the way back for a stuck viewer: it reloads the viewer itself.
			expect(press(views[1], { key: "R", control: true, shift: true }).preventDefault).toHaveBeenCalled();
			expect(viewerReload).toHaveBeenCalledTimes(1);
		});

		it("leaves Reload keys and the app menu on a person's own tab as they were", async () => {
			const { host, invoke, views, viewId } = await openAgent();
			await invoke("browser:navigate", { viewId, url: "https://example.com/" });
			const page = views[0].webContents as unknown as Record<string, unknown>;
			const pageReload = vi.fn();
			page.reload = pageReload;
			press(views[0], { key: "r", control: true });
			expect(pageReload).toHaveBeenCalledTimes(1);
			expect(host.reloadAgentTab(views[0].webContents)).toBe(false);
			// Cmd+Shift+R stays the app menu's.
			expect(press(views[0], { key: "R", control: true, shift: true }).preventDefault).not.toHaveBeenCalled();
			expect(pageReload).toHaveBeenCalledTimes(1);
		});

		it("before its viewer reports, gives an agent tab no history to walk and never stops the viewer loading", async () => {
			const { invoke, agent, views, viewId } = await openAgent();
			await invoke("browser:selectTab", { viewId, tabId: "a1" });
			const viewerPage = agent as unknown as Record<string, unknown>;
			const calls = { reload: vi.fn(), goBack: vi.fn(), goForward: vi.fn(), stop: vi.fn() };
			Object.assign(viewerPage, calls, { canGoBack: () => true, canGoForward: () => true });
			expect(await invoke("browser:goBack", viewId)).toMatchObject({ canGoBack: false, canGoForward: false });
			await invoke("browser:goForward", viewId);
			await invoke("browser:stop", viewId);
			press(views[1], { key: "ArrowLeft", alt: true });
			expect(calls.goBack).not.toHaveBeenCalled();
			expect(calls.goForward).not.toHaveBeenCalled();
			expect(calls.stop).not.toHaveBeenCalled();
			// Reload reloads the viewer: how one that failed to load comes back.
			await invoke("browser:reload", viewId);
			expect(calls.reload).toHaveBeenCalledTimes(1);
			expect(agent.executeJavaScript).not.toHaveBeenCalled();
		});

		it("shows the agent page's inline icon, none for a page without one, and never fetches an icon address", async () => {
			const { agent, views, tabs } = await openAgent();
			const icon = "data:image/png;base64,iVBORw0KGgo=";
			agent.emitConsoleMessage(0, report({ favicon: icon }));
			expect((await tabs())[1].favicon).toBe(icon);
			// The viewer page's own icon and loads leave the agent page's icon alone.
			const listen = (event: string) => views[1].listeners.get(event) as unknown as (...args: unknown[]) => void;
			listen("page-favicon-updated")({}, ["https://ao-preview-agent.localhost:47663/favicon.ico"]);
			listen("did-navigate")({}, `${viewer}&tab=R1`);
			await settle();
			expect((await tabs())[1].favicon).toBe(icon);
			// The agent went on to a page without an icon: not the last page's.
			agent.emitConsoleMessage(0, report({ favicon: "" }));
			expect((await tabs())[1].favicon).toBeUndefined();
			// An address (a remote page could name any host, the person's LAN included) is dropped.
			agent.emitConsoleMessage(0, report({ favicon: "http://192.168.1.1/favicon.ico" }));
			expect((await tabs())[1].favicon).toBeUndefined();
			expect(agent.session.fetch).not.toHaveBeenCalled();
		});

		it("keeps agent pages out of the person's Recently Closed", async () => {
			const { invoke, views, viewId, sent } = await openAgentPages();
			const closedChange = () =>
				sent
					.filter(({ channel }) => channel === "browser:tabsState")
					.map(({ payload }) => (payload as BrowserTabsState).change)
					.find((change) => change?.kind === "closed");
			sent.length = 0;
			views[2].webContents.emitConsoleMessage(0, report({ tabId: "R2", closed: { next: "R1" }, tabs: both.slice(0, 1) }));
			await settle();
			expect(closedChange()).toEqual({ kind: "closed", tabId: "a2" });
			// A person's own tab is remembered as before.
			await invoke("browser:openTab", { viewId, url: "https://example.com/" });
			sent.length = 0;
			await invoke("browser:closeTab", { viewId, tabId: "t2" });
			expect(closedChange()).toMatchObject({ kind: "closed", tabId: "t2", tab: { id: "t2", url: "https://example.com/" } });
		});

		it("closes the page of a tab closed before its viewer ran through another viewer, and keeps it closed while reports list it", async () => {
			const { invoke, agent, views, viewId, tabs } = await openAgent();
			agent.emitConsoleMessage(0, report({ tabs: both }));
			await settle();
			// a2 (R2) closes before its viewer first reports: a1's viewer carries the close.
			await invoke("browser:closeTab", { viewId, tabId: "a2" });
			expect(agent.executeJavaScript).toHaveBeenCalledWith('window.__rbHost && window.__rbHost.close("R2")');
			expect((await tabs()).map((tab) => tab.id)).toEqual(["t1", "a1"]);
			// That close never left (a1 was between sockets): however late a report
			// still lists R2, it gets no tab back, and is closed again.
			const now = vi.spyOn(Date, "now").mockReturnValue(Date.now() + 60_000);
			try {
				agent.executeJavaScript.mockClear();
				agent.emitConsoleMessage(0, report({ tabs: both, loading: true }));
				await settle();
				expect((await tabs()).map((tab) => tab.id)).toEqual(["t1", "a1"]);
				expect(views).toHaveLength(3);
				expect(agent.executeJavaScript).toHaveBeenCalledWith('window.__rbHost && window.__rbHost.close("R2")');
			} finally {
				now.mockRestore();
			}
		});

		it("brings back a viewer that failed to load while its host was away, from Reload and once the host is back", async () => {
			const { invoke, agent, viewId } = await openAgent();
			agent.emitConsoleMessage(0, report());
			await invoke("browser:selectTab", { viewId, tabId: "a1" });
			// Reloaded while its host was away, it is an error page on its own
			// (stable) address, without the viewer's script.
			const viewerReload = vi.fn();
			(agent as unknown as Record<string, unknown>).reload = viewerReload;
			await invoke("browser:reload", viewId);
			await settle();
			expect(viewerReload).toHaveBeenCalledTimes(1);
			// The host is back, on the same origin: the viewer loads again.
			agent.loadURL.mockClear();
			await invoke("browser:openTab", { viewId, url: viewer });
			await settle();
			expect(agent.loadURL).toHaveBeenCalledWith(`${viewer}&tab=R1`);
			// A viewer that runs reconnects by itself, and is left alone.
			running(agent);
			agent.loadURL.mockClear();
			await invoke("browser:openTab", { viewId, url: viewer });
			await settle();
			expect(agent.loadURL).not.toHaveBeenCalled();
		});

		it("keeps an agent tab bound to its page through a profile switch while its host is away", async () => {
			const profile: BrowserProfile = { id: "22222222-2222-4222-8222-222222222222", name: "Work", createdAt: "2026-01-01T00:00:00.000Z", updatedAt: "2026-01-01T00:00:00.000Z" };
			const { agentHost, host, invoke, agent, runtime, viewId, tabs } = await openAgent(fakeBrowserProfileStore(profile, { "sess-1": profile.id }));
			agent.emitConsoleMessage(0, report());
			await settle();
			agentHost.registered = false;
			await host.switchProfile(viewId, null);
			expect(await tabs()).toMatchObject([{ id: "t1" }, { id: "a1", remote: { tabId: "R1" } }]);
			// The host is back: no second agent tab, and still none in local automation's sight.
			agentHost.registered = true;
			await invoke("browser:openTab", { viewId, url: viewer });
			await settle();
			await invoke("browser:openTab", { viewId, url: "https://example.com/" });
			expect((await tabs()).map((tab) => tab.id)).toEqual(["t1", "a1", "t2"]);
			const [, , , targets] = vi.mocked(runtime.runAction).mock.calls.at(-1)!;
			expect((targets as { listTargets: () => Array<{ id: string }> }).listTargets().map((target) => target.id)).toEqual(["t1", "t2"]);
		});

		it("never makes a person's tab an agent tab, even on the agent browser's own address", async () => {
			const { invoke, views } = setupTabHost();
			const { viewId } = (await invoke("browser:ensure", "sess-1")) as { viewId: string };
			// Typed or pasted, or reopened from Recently Closed.
			await invoke("browser:navigate", { viewId, url: viewer });
			views[0].webContents.emitConsoleMessage(0, report({ tabs: both }));
			await settle();
			const { tabs } = (await invoke("browser:getTabs", viewId)) as { tabs: Tab[] };
			expect(tabs).toEqual([expect.objectContaining({ id: "t1", url: viewer })]);
			expect(tabs[0].remote).toBeUndefined();
			expect(views).toHaveLength(1);
		});

		it("closes a person's tab behind an agent tab through agent-browser, never asking it for the agent tab", async () => {
			const { host, invoke, agent, runtime, viewId, tabs } = await openAgent();
			agent.emitConsoleMessage(0, report());
			await settle();
			nativeSeesOnlyListed(runtime);
			await invoke("browser:openTab", { viewId, url: "https://example.com/" });
			await invoke("browser:selectTab", { viewId, tabId: "a1" });
			vi.mocked(runtime.runAction).mockClear();
			await invoke("browser:closeTab", { viewId, tabId: "t2" });
			// agent-browser closes it too, so its numbering keeps matching Tallpine's.
			expect(vi.mocked(runtime.runAction).mock.calls.map(([, action, args]) => [action, args])).toEqual([["tab-close", { tabId: "t2" }]]);
			expect((await tabs()).map((tab) => tab.id)).toEqual(["t1", "a1"]);
			// With the agent's page in front, a page action has no page of the person's to act on.
			await expect(host.execute("sess-1", "snapshot")).rejects.toMatchObject({ code: "BROWSER_TARGET_MISMATCH" });
			expect(runtime.runAction).toHaveBeenCalledTimes(1);
		});

		it("clears the person's preview tab behind an agent tab, never the agent's page", async () => {
			const { invoke, agent, views, viewId, tabs } = await openAgent();
			await invoke("browser:navigate", { viewId, url: "https://ao-preview-0123456789abcdef0123456789abcdef.localhost:47663/" });
			await invoke("browser:selectTab", { viewId, tabId: "a1" });
			// `tallpine preview clear`, with the agent's page in front.
			await invoke("browser:clear", viewId);
			expect(views[0].webContents.getURL()).toBe("about:blank");
			expect(agent.getURL()).toBe(viewer);
			expect((await tabs()).find((tab) => tab.active)?.id).toBe("a1");
		});

		it("leaves Cmd+F in an agent tab to its viewer, whose find searches the agent's page", async () => {
			const { invoke, views, viewId, sent } = await openAgent();
			await invoke("browser:selectTab", { viewId, tabId: "a1" });
			sent.length = 0;
			const findOpened = () => sent.some(({ channel }) => channel === "browser:findOpen");
			expect(press(views[1], { key: "f", control: true }).preventDefault).not.toHaveBeenCalled();
			expect(findOpened()).toBe(false);
			// A person's tab opens Tallpine's own find, as before.
			await invoke("browser:selectTab", { viewId, tabId: "t1" });
			expect(press(views[0], { key: "f", control: true }).preventDefault).toHaveBeenCalled();
			expect(findOpened()).toBe(true);
		});

		it("never starts annotating on an agent tab, whose page is its viewer's picture", async () => {
			const { invoke, agent, views, viewId } = await openAgent();
			await invoke("browser:selectTab", { viewId, tabId: "a1" });
			await invoke("browser:annotation:setMode", { viewId, enabled: true });
			expect(agent.send).not.toHaveBeenCalledWith("browser:annotation:setMode", expect.objectContaining({ enabled: true }));
			// A person's tab annotates as before.
			await invoke("browser:selectTab", { viewId, tabId: "t1" });
			await invoke("browser:annotation:setMode", { viewId, enabled: true });
			expect(views[0].webContents.send).toHaveBeenCalledWith("browser:annotation:setMode", expect.objectContaining({ enabled: true }));
		});

		// How many viewers each view has loaded (a tab starts on about:blank).
		const viewerLoads = (views: Array<{ webContents: { loadURL: ReturnType<typeof vi.fn> } }>) =>
			views.map((view) => view.webContents.loadURL.mock.calls.filter(([url]) => url !== "about:blank").length);

		it("loads a viewer only for the tab shown, and shows the other agent pages as the viewer lists them", async () => {
			const { invoke, agent, views, viewId, tabs } = await openAgent();
			const news = { id: "R4", title: "News", url: "https://news.example/" };
			agent.emitConsoleMessage(0, report({ tabs: [...three, news] }));
			await settle();
			// Only a1, the first agent tab, through which the agent's pages arrive.
			expect(viewerLoads(views)).toEqual([0, 1, 0, 0, 0]);
			expect(await tabs()).toMatchObject([
				{ id: "t1", active: true },
				{ id: "a1", remote: { tabId: "R1" } },
				{ id: "a2", url: "https://github.com/", title: "GitHub", remote: { tabId: "R2" } },
				{ id: "a3", url: "https://docs.example/", title: "Docs", remote: { tabId: "R3" } },
				{ id: "a4", url: "https://news.example/", title: "News", remote: { tabId: "R4" } },
			]);
			// A page that moves on in the background shows so in its tab.
			agent.emitConsoleMessage(0, report({ tabs: [...three, { ...news, title: "News 2", url: "https://news.example/2" }] }));
			expect((await tabs())[4]).toMatchObject({ url: "https://news.example/2", title: "News 2" });
			// Shown, a tab loads its viewer, pinned to its page, once.
			await invoke("browser:selectTab", { viewId, tabId: "a3" });
			await settle();
			expect(views[3].webContents.loadURL).toHaveBeenLastCalledWith(`${viewer}&tab=R3`);
			await invoke("browser:selectTab", { viewId, tabId: "t1" });
			await invoke("browser:selectTab", { viewId, tabId: "a3" });
			await settle();
			expect(viewerLoads(views)).toEqual([0, 1, 0, 1, 0]);
		});

		it("closes the page of an agent tab never shown, through a viewer that has one", async () => {
			const { invoke, agent, views, viewId, tabs } = await openAgent();
			agent.emitConsoleMessage(0, report({ tabs: three }));
			await settle();
			await invoke("browser:closeTab", { viewId, tabId: "a3" });
			expect(agent.executeJavaScript).toHaveBeenCalledWith('window.__rbHost && window.__rbHost.close("R3")');
			expect((await tabs()).map((tab) => tab.id)).toEqual(["t1", "a1", "a2"]);
			expect(viewerLoads(views)).toEqual([0, 1, 0, 0]);
		});

		it("closes a tab never shown once no viewer lists its page, never on a viewer's late list", async () => {
			const { invoke, agent, views, viewId, tabs } = await openAgent();
			agent.emitConsoleMessage(0, report({ tabs: both }));
			await settle();
			await invoke("browser:selectTab", { viewId, tabId: "a2" });
			await settle();
			// R3 opens: a1's viewer hears first, while a2's still reports its old list.
			agent.emitConsoleMessage(0, report({ tabs: three }));
			await settle();
			views[2].webContents.emitConsoleMessage(0, report({ tabId: "R2", tabs: both }));
			await settle();
			expect((await tabs()).map((tab) => tab.id)).toEqual(["t1", "a1", "a2", "a3"]);
			// R3 closes: gone from every list, its tab goes too.
			agent.emitConsoleMessage(0, report({ tabs: both, loading: true }));
			await settle();
			expect((await tabs()).map((tab) => tab.id)).toEqual(["t1", "a1", "a2"]);
			expect(viewerLoads(views)).toEqual([0, 1, 1, 0]);
		});

		it("loads another viewer when the last one with a viewer closes, so the agent's pages keep arriving", async () => {
			const { invoke, agent, views, viewId } = await openAgent();
			agent.emitConsoleMessage(0, report({ tabs: three }));
			await settle();
			// Behind the person's own tab, a1 is the only one with a viewer.
			await invoke("browser:closeTab", { viewId, tabId: "a1" });
			await settle();
			expect(agent.executeJavaScript).toHaveBeenCalledWith('window.__rbHost && window.__rbHost.close("R1")');
			expect(views[2].webContents.loadURL).toHaveBeenLastCalledWith(`${viewer}&tab=R2`);
			expect(viewerLoads(views)).toEqual([0, 1, 1, 0]);
		});

		it("brings a page the agent opened from the tab in use to the front with its viewer, listed before or not", async () => {
			const { invoke, agent, views, viewId, tabs } = await openAgent();
			await invoke("browser:selectTab", { viewId, tabId: "a1" });
			// R2 is listed before the viewer hears the agent opened it from R1.
			agent.emitConsoleMessage(0, report({ tabs: both }));
			await settle();
			expect(viewerLoads(views)).toEqual([0, 1, 0]);
			agent.emitConsoleMessage(0, report({ tabs: both, follow: "R2" }));
			await settle();
			expect(await tabs()).toMatchObject([{ id: "t1" }, { id: "a1", active: false }, { id: "a2", active: true }]);
			expect(views[2].webContents.loadURL).toHaveBeenLastCalledWith(`${viewer}&tab=R2`);
			// R3, opened from R2 and followed in one report, opens in front with its viewer.
			views[2].webContents.emitConsoleMessage(0, report({ tabId: "R2", tabs: three, follow: "R3" }));
			await settle();
			expect((await tabs()).find((tab) => tab.active)).toMatchObject({ id: "a3", remote: { tabId: "R3" } });
			expect(viewerLoads(views)).toEqual([0, 1, 1, 1]);
		});

		it("keeps a tab never shown without a viewer through a profile switch and a reconnect", async () => {
			const profile: BrowserProfile = { id: "22222222-2222-4222-8222-222222222222", name: "Work", createdAt: "2026-01-01T00:00:00.000Z", updatedAt: "2026-01-01T00:00:00.000Z" };
			const { host, invoke, agent, views, viewId } = await openAgent(fakeBrowserProfileStore(profile, { "sess-1": profile.id }));
			agent.emitConsoleMessage(0, report({ tabs: both }));
			await settle();
			await host.switchProfile(viewId, null);
			const moved = "https://ao-preview-agent.localhost:51000/v/cdp?embed=1&sq=70&ss=1";
			await invoke("browser:openTab", { viewId, url: moved });
			await settle();
			// t1, a1 and a2 again, as views 3 to 5: a2 still has no viewer.
			expect(viewerLoads(views).slice(3)).toEqual([0, 2, 0]);
			await invoke("browser:selectTab", { viewId, tabId: "a2" });
			await settle();
			expect(views[5].webContents.loadURL).toHaveBeenLastCalledWith(`${moved}&tab=R2`);
		});
	});
});
