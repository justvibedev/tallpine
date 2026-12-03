import {
	describe,
	expect,
	it,
	vi,
} from "vitest";
import { type BrowserNavState } from "./browser-view-host";
import type { BrowserAnnotationSession, BrowserAnnotationSubmitPayload } from "../shared/browser-annotations";
import {
	setupHost,
	enableAnnotation,
	setupTabHost,
} from "./browser-view-host-test-helpers";
import { annotationSession, submittedAnnotationSession } from "./browser-view-host-annotation-fixtures";

vi.mock("./render-check-proxy", () => ({ startRenderCheckProxy: vi.fn(async () => 4321) }));

vi.mock("electron", async (importOriginal) => {
	const actual = await importOriginal<typeof import("electron")>();
	return { ...actual, net: { fetch: vi.fn() } };
});
describe("annotation screenshots", () => {
	it("copies an annotation capture to the system clipboard", async () => {
		const { invoke, invokeFromTab, webContents, writeImage } = setupHost();
		await enableAnnotation(invoke, (await invoke("browser:ensure", "sess-1")) as BrowserNavState);

		const copied = await invokeFromTab("browser:annotation:capture", 99);

		expect(copied).toBe(true);
		expect(webContents.capturePage).toHaveBeenCalledOnce();
		expect(writeImage).toHaveBeenCalledWith(expect.objectContaining({ isEmpty: expect.any(Function) }));
	});

	it("refuses a capture from a page whose annotation mode is off", async () => {
		const { invoke, invokeFromTab, writeImage } = setupHost();
		await invoke("browser:ensure", "sess-1");

		expect(await invokeFromTab("browser:annotation:capture", 99)).toBe(false);
		expect(writeImage).not.toHaveBeenCalled();
	});

	it("resolves false without touching the clipboard when the page cannot be captured", async () => {
		const { invoke, invokeFromTab, webContents, writeImage } = setupHost();
		await enableAnnotation(invoke, (await invoke("browser:ensure", "sess-1")) as BrowserNavState);
		webContents.capturePage.mockResolvedValueOnce({
			isEmpty: () => true,
			toJPEG: () => Buffer.from("snapshot"),
			toPNG: () => Buffer.from("png-snapshot"),
			getSize: () => ({ width: 640, height: 480 }),
			resize: vi.fn(() => ({ toPNG: () => Buffer.from("resized-png") })),
		});

		const copied = await invokeFromTab("browser:annotation:capture", 99);

		expect(copied).toBe(false);
		expect(writeImage).not.toHaveBeenCalled();
	});
});


describe("browser annotation IPC", () => {
	it("routes renderer mode changes to the matching preview webContents", async () => {
		const { invoke, webContents } = setupHost();
		await invoke("browser:ensure", "sess-1");

		await invoke("browser:annotation:setMode", { viewId: "1:sess-1", enabled: true });

		expect(webContents.send).toHaveBeenCalledWith("browser:annotation:setMode", { enabled: true });
	});

	it("ignores annotation mode changes for views owned by a different renderer", async () => {
		const { invoke, webContents } = setupHost();
		await invoke("browser:ensure", "sess-1");

		await invoke("browser:annotation:setMode", { viewId: "2:sess-1", enabled: true });

		expect(webContents.send).not.toHaveBeenCalledWith("browser:annotation:setMode", { enabled: true });
	});

	it("focuses the preview webContents when annotation mode is enabled, so a keypress reaches it without a prior click", async () => {
		const { invoke, webContents } = setupHost();
		await invoke("browser:ensure", "sess-1");

		await invoke("browser:annotation:setMode", { viewId: "1:sess-1", enabled: true });

		expect(webContents.focus).toHaveBeenCalledTimes(1);
	});

	it("does not steal focus when annotation mode is turned off", async () => {
		const { invoke, webContents } = setupHost();
		await invoke("browser:ensure", "sess-1");
		await invoke("browser:annotation:setMode", { viewId: "1:sess-1", enabled: true });
		webContents.focus.mockClear();

		await invoke("browser:annotation:setMode", { viewId: "1:sess-1", enabled: false });

		expect(webContents.focus).not.toHaveBeenCalled();
	});

	it("drops an open draft when annotation mode is turned off, but keeps saved batch annotations", async () => {
		const { invoke, send, sent, webContents } = setupHost();
		await invoke("browser:ensure", "sess-1");
		await invoke("browser:navigate", { viewId: "1:sess-1", url: "http://localhost:4173/" });
		await invoke("browser:annotation:setMode", { viewId: "1:sess-1", enabled: true });
		const session = {
			...annotationSession(),
			annotations: submittedAnnotationSession().annotations,
		};
		send("browser:annotation:state", 99, session);
		webContents.send.mockClear();

		await invoke("browser:annotation:setMode", { viewId: "1:sess-1", enabled: false });

		expect(sent).toContainEqual({
			channel: "browser:annotation:state",
			payload: { viewId: "1:sess-1", count: 1, screenshotCount: 0, hasDraft: false },
		});
		const disablePayload = webContents.send.mock.calls.findLast(
			([channel, payload]) => channel === "browser:annotation:setMode" && payload?.enabled === false,
		)?.[1] as { enabled: boolean; session?: BrowserAnnotationSession } | undefined;
		expect(disablePayload?.session?.draft).toBeUndefined();
		expect(disablePayload?.session?.annotations).toEqual(session.annotations);

		webContents.send.mockClear();
		await invoke("browser:annotation:setMode", { viewId: "1:sess-1", enabled: true });

		const enablePayload = webContents.send.mock.calls.find(
			([channel, payload]) => channel === "browser:annotation:setMode" && payload?.enabled === true,
		)?.[1] as { enabled: boolean; session?: BrowserAnnotationSession } | undefined;
		expect(enablePayload?.session?.draft).toBeUndefined();
		expect(enablePayload?.session?.annotations).toHaveLength(1);
	});

	it("preserves and restores an unfinished annotation when the toolbar reloads the page", async () => {
		const { invoke, send, sent, webContents, webContentsListeners } = setupHost();
		await invoke("browser:ensure", "sess-1");
		await invoke("browser:navigate", { viewId: "1:sess-1", url: "http://localhost:4173/" });
		await invoke("browser:annotation:setMode", { viewId: "1:sess-1", enabled: true });
		const session = annotationSession();
		send("browser:annotation:state", 99, session);
		webContents.send.mockClear();
		webContents.focus.mockClear();

		await invoke("browser:reload", "1:sess-1");
		webContentsListeners.get("did-start-loading")?.();
		webContentsListeners.get("did-stop-loading")?.();

		expect(webContents.reload).toHaveBeenCalledOnce();
		expect(sent).not.toContainEqual({
			channel: "browser:annotation:canceled",
			payload: expect.anything(),
		});
		expect(webContents.send).toHaveBeenCalledWith("browser:annotation:setMode", { enabled: true, session });
		expect(webContents.focus).toHaveBeenCalledOnce();
	});

	it("re-enables annotation picking after a reload before any element is selected", async () => {
		const { invoke, sent, webContents, webContentsListeners } = setupHost();
		await invoke("browser:ensure", "sess-1");
		await invoke("browser:navigate", { viewId: "1:sess-1", url: "http://localhost:4173/" });
		await invoke("browser:annotation:setMode", { viewId: "1:sess-1", enabled: true });
		webContents.send.mockClear();
		webContents.focus.mockClear();

		await invoke("browser:reload", "1:sess-1");
		webContentsListeners.get("did-stop-loading")?.();

		expect(sent).not.toContainEqual({ channel: "browser:annotation:canceled", payload: expect.anything() });
		expect(webContents.send).toHaveBeenCalledWith("browser:annotation:setMode", { enabled: true });
		expect(webContents.focus).toHaveBeenCalledOnce();
	});

	it("preserves a draft when the same URL is submitted again by preview revision or the address bar", async () => {
		const { invoke, send, sent, webContents, webContentsListeners } = setupHost();
		await invoke("browser:ensure", "sess-1");
		await invoke("browser:navigate", { viewId: "1:sess-1", url: "http://localhost:4173/" });
		await invoke("browser:annotation:setMode", { viewId: "1:sess-1", enabled: true });
		const session = annotationSession();
		send("browser:annotation:state", 99, session);
		webContents.send.mockClear();

		await invoke("browser:navigate", { viewId: "1:sess-1", url: "http://localhost:4173/" });
		webContentsListeners.get("did-stop-loading")?.();

		expect(sent).not.toContainEqual({ channel: "browser:annotation:canceled", payload: expect.anything() });
		expect(webContents.send).toHaveBeenCalledWith("browser:annotation:setMode", { enabled: true, session });
	});

	it("cancels a draft when a page-driven main-frame navigation targets another document", async () => {
		const { invoke, send, sent, webContents, webContentsListeners } = setupHost();
		await invoke("browser:ensure", "sess-1");
		await invoke("browser:navigate", { viewId: "1:sess-1", url: "http://localhost:4173/" });
		await invoke("browser:annotation:setMode", { viewId: "1:sess-1", enabled: true });
		send("browser:annotation:state", 99, annotationSession());
		webContents.send.mockClear();

		webContentsListeners.get("will-navigate")?.(
			{ preventDefault: vi.fn() } as never,
			"http://localhost:4173/another-page" as never,
		);
		webContentsListeners.get("did-stop-loading")?.();

		expect(sent).toContainEqual({
			channel: "browser:annotation:canceled",
			payload: { viewId: "1:sess-1", reason: "navigation" },
		});
		expect(webContents.send).not.toHaveBeenCalledWith(
			"browser:annotation:setMode",
			expect.objectContaining({ enabled: true }),
		);
	});

	it("clears a draft when a reload is stopped or fails", async () => {
		const { invoke, send, sent, webContentsListeners } = setupHost();
		await invoke("browser:ensure", "sess-1");
		await invoke("browser:navigate", { viewId: "1:sess-1", url: "http://localhost:4173/" });
		await invoke("browser:annotation:setMode", { viewId: "1:sess-1", enabled: true });
		send("browser:annotation:state", 99, annotationSession());

		await invoke("browser:stop", "1:sess-1");

		expect(sent).toContainEqual({
			channel: "browser:annotation:canceled",
			payload: { viewId: "1:sess-1", reason: "navigation" },
		});

		await invoke("browser:annotation:setMode", { viewId: "1:sess-1", enabled: true });
		send("browser:annotation:state", 99, annotationSession());
		webContentsListeners.get("did-fail-load")?.(
			{} as never,
			-105 as never,
			"Name not resolved" as never,
			"http://localhost:4173/" as never,
			true as never,
		);

		expect(sent.filter(({ channel }) => channel === "browser:annotation:canceled")).toHaveLength(2);
	});

	it("keeps a top-level draft when a subframe load fails", async () => {
		const { invoke, send, sent, webContents, webContentsListeners } = setupHost();
		await invoke("browser:ensure", "sess-1");
		await invoke("browser:navigate", { viewId: "1:sess-1", url: "http://localhost:4173/" });
		await invoke("browser:annotation:setMode", { viewId: "1:sess-1", enabled: true });
		const session = annotationSession();
		send("browser:annotation:state", 99, session);
		webContents.send.mockClear();

		webContentsListeners.get("did-fail-load")?.(
			{} as never,
			-105 as never,
			"Iframe name not resolved" as never,
			"http://invalid.test/frame" as never,
			false as never,
		);
		webContentsListeners.get("did-stop-loading")?.();

		expect(sent).not.toContainEqual({ channel: "browser:annotation:canceled", payload: expect.anything() });
		expect(webContents.send).toHaveBeenCalledWith("browser:annotation:setMode", { enabled: true, session });
	});

	it("forwards a single-element preview annotation submission to the renderer-owned view", async () => {
		const { invoke, invokeFromTab, sent } = setupHost();
		await enableAnnotation(invoke, (await invoke("browser:ensure", "sess-1")) as BrowserNavState);
		const session = submittedAnnotationSession();

		await invokeFromTab("browser:annotation:submit", 99, { session });

		expect(sent).toContainEqual({
			channel: "browser:annotation:submitted",
			payload: expect.objectContaining({
				viewId: "1:sess-1",
				session,
				snapshot: {
					mimeType: "image/png",
					data: Buffer.from("png-snapshot").toString("base64"),
				},
			}),
		});
	});

	it("completes only the submitted tab and page session when another annotated tab becomes active", async () => {
		const { invoke, invokeFromTab, sendFromTab, sent, views } = setupTabHost();
		const ensured = (await invoke("browser:ensure", "sess-1")) as BrowserNavState;
		await invoke("browser:navigate", { viewId: ensured.viewId, url: "https://a.example.test/" });
		await enableAnnotation(invoke, ensured);
		const sessionA = submittedAnnotationSession("https://a.example.test/");
		sendFromTab("browser:annotation:state", views[0]!.webContents.id, sessionA);

		await invokeFromTab("browser:annotation:submit", views[0]!.webContents.id, { session: sessionA });
		const submitted = sent.find(({ channel }) => channel === "browser:annotation:submitted")
			?.payload as BrowserAnnotationSubmitPayload;
		expect(submitted).toMatchObject({
			viewId: ensured.viewId,
			tabId: "t1",
			pageKey: "https://a.example.test/",
			session: sessionA,
		});
		expect(submitted.sessionToken).toEqual(expect.any(String));

		await invoke("browser:openTab", { viewId: ensured.viewId, url: "https://b.example.test/" });
		const sessionB = submittedAnnotationSession("https://b.example.test/");
		sendFromTab("browser:annotation:state", views[1]!.webContents.id, sessionB);
		await invoke("browser:annotation:setMode", { viewId: ensured.viewId, enabled: true });
		views[1]!.webContents.send.mockClear();
		sent.length = 0;

		await invoke("browser:annotation:complete", {
			viewId: submitted.viewId,
			tabId: submitted.tabId,
			pageKey: submitted.pageKey,
			sessionToken: submitted.sessionToken,
			success: true,
		});

		expect(views[1]!.webContents.send).not.toHaveBeenCalled();
		views[1]!.listeners.get("did-stop-loading")?.();
		expect(sent).toContainEqual({
			channel: "browser:annotation:state",
			payload: { viewId: ensured.viewId, count: 1, screenshotCount: 0, hasDraft: false },
		});

		sent.length = 0;
		await invoke("browser:selectTab", { viewId: ensured.viewId, tabId: "t1" });
		views[0]!.listeners.get("did-stop-loading")?.();
		expect(sent).toContainEqual({
			channel: "browser:annotation:state",
			payload: { viewId: ensured.viewId, count: 0, screenshotCount: 0, hasDraft: false },
		});
	});

	it("resizes a captured snapshot that exceeds the longest-edge cap", async () => {
		const { invoke, invokeFromTab, sent, webContents } = setupHost();
		await enableAnnotation(invoke, (await invoke("browser:ensure", "sess-1")) as BrowserNavState);
		const resize = vi.fn(() => ({ toPNG: () => Buffer.from("resized-png") }));
		webContents.capturePage.mockResolvedValueOnce({
			isEmpty: () => false,
			toJPEG: () => Buffer.from("snapshot"),
			toPNG: () => Buffer.from("full-size-png"),
			getSize: () => ({ width: 2000, height: 1000 }),
			resize,
		});

		await invokeFromTab("browser:annotation:submit", 99, { session: submittedAnnotationSession() });

		expect(resize).toHaveBeenCalledWith({ width: 1568 });
		expect(sent).toContainEqual({
			channel: "browser:annotation:submitted",
			payload: expect.objectContaining({
				snapshot: { mimeType: "image/png", data: Buffer.from("resized-png").toString("base64") },
			}),
		});
	});

	it("forwards without a snapshot when capture exceeds the timeout budget", async () => {
		const { invoke, invokeFromTab, sent, webContents } = setupHost();
		await enableAnnotation(invoke, (await invoke("browser:ensure", "sess-1")) as BrowserNavState);
		// Never resolves: forces the capture-vs-timeout race to resolve via the
		// timeout branch, proving a hung capturePage() cannot block the send.
		webContents.capturePage.mockReturnValueOnce(new Promise(() => undefined));

		await invokeFromTab("browser:annotation:submit", 99, { session: submittedAnnotationSession() });

		const forwarded = sent.find((entry) => entry.channel === "browser:annotation:submitted");
		expect(forwarded).toBeDefined();
		expect((forwarded?.payload as { snapshot?: unknown }).snapshot).toBeUndefined();
	});

	it("drops an in-flight annotation submission after its browser view is destroyed", async () => {
		const { host, invoke, invokeFromTab, sent, webContents } = setupHost();
		await enableAnnotation(invoke, (await invoke("browser:ensure", "sess-1")) as BrowserNavState);
		let releaseCapture!: (image: Awaited<ReturnType<typeof webContents.capturePage>>) => void;
		const capture = new Promise<Awaited<ReturnType<typeof webContents.capturePage>>>((resolve) => {
			releaseCapture = resolve;
		});
		webContents.capturePage.mockReturnValueOnce(capture);

		const submit = invokeFromTab("browser:annotation:submit", 99, {
			session: submittedAnnotationSession(),
		}) as Promise<void>;
		await new Promise<void>((resolve) => setImmediate(resolve));
		host.destroy("1:sess-1");
		releaseCapture({
			isEmpty: () => false,
			toJPEG: () => Buffer.from("snapshot"),
			toPNG: () => Buffer.from("png-snapshot"),
			getSize: () => ({ width: 640, height: 480 }),
			resize: vi.fn(),
		});
		await submit;

		expect(sent.some((entry) => entry.channel === "browser:annotation:submitted")).toBe(false);
	});

	it("forwards a multi-comment annotation session to the renderer-owned view", async () => {
		const { invoke, invokeFromTab, sent } = setupHost();
		await enableAnnotation(invoke, (await invoke("browser:ensure", "sess-1")) as BrowserNavState);
		const session = submittedAnnotationSession("http://localhost:5173/", [
			{ body: "Align this with the next button.", selector: "button#a" },
			{ body: "Use this button as the alignment reference.", selector: "button#b" },
		]);

		await invokeFromTab("browser:annotation:submit", 99, { session });

		expect(sent).toContainEqual({
			channel: "browser:annotation:submitted",
			payload: expect.objectContaining({
				viewId: "1:sess-1",
				session,
			}),
		});
	});

	it("drops a submission from a page the shell never put in annotation mode", async () => {
		const { invoke, invokeFromTab, sent } = setupHost();
		await invoke("browser:ensure", "sess-1");

		await invokeFromTab("browser:annotation:submit", 99, { session: submittedAnnotationSession() });

		expect(sent.find(({ channel }) => channel === "browser:annotation:submitted")).toBeUndefined();
	});

	it("ignores a malformed annotation session instead of forwarding it", async () => {
		const { invoke, invokeFromTab, sent } = setupHost();
		await enableAnnotation(invoke, (await invoke("browser:ensure", "sess-1")) as BrowserNavState);

		await invokeFromTab("browser:annotation:submit", 99, {
			session: { version: 1, page: { url: "http://localhost:5173/" }, annotations: "invalid", screenshots: [] },
		});

		expect(sent.some((entry) => entry.channel === "browser:annotation:submitted")).toBe(false);
	});

	it("ignores an annotation whose context is missing required fields", async () => {
		const { invoke, invokeFromTab, sent } = setupHost();
		await enableAnnotation(invoke, (await invoke("browser:ensure", "sess-1")) as BrowserNavState);
		const session = submittedAnnotationSession();
		(session.annotations[0]!.target.context as { url?: string }).url = undefined;

		await invokeFromTab("browser:annotation:submit", 99, { session });

		expect(sent.some((entry) => entry.channel === "browser:annotation:submitted")).toBe(false);
	});

	it("ignores a multi-comment session containing a malformed annotation", async () => {
		const { invoke, invokeFromTab, sent } = setupHost();
		await enableAnnotation(invoke, (await invoke("browser:ensure", "sess-1")) as BrowserNavState);
		const session = submittedAnnotationSession("http://localhost:5173/", [
			{ body: "First", selector: "button#a" },
			{ body: "Second", selector: "button#b" },
		]);
		(session.annotations as unknown[])[1] = null;

		await invokeFromTab("browser:annotation:submit", 99, { session });

		expect(sent.some((entry) => entry.channel === "browser:annotation:submitted")).toBe(false);
	});

	it("ignores preview annotation events after the view is destroyed", async () => {
		const { host, invoke, send, sent } = setupHost();
		await enableAnnotation(invoke, (await invoke("browser:ensure", "sess-1")) as BrowserNavState);

		host.destroy("1:sess-1");
		send("browser:annotation:cancel", 99, { reason: "escape" });

		expect(sent.some((entry) => entry.channel === "browser:annotation:canceled")).toBe(false);
	});
});


describe("browser human pointer and annotated screenshots", () => {
	function setupPointerHost() {
		const runtime = {
			runAction: vi.fn(async () => ({})),
			screenshot: vi.fn(async () => ({
				data: "",
				width: 1,
				height: 1,
				annotations: [{ number: 1, ref: "e1", role: "button", name: "Save" }],
				untrustedExternalContent: true as const,
			})),
			closeSession: vi.fn(async () => undefined),
			dispose: vi.fn(async () => undefined),
		} as unknown as import("./agent-browser-runtime/runtime").AgentBrowserRuntime;
		return { ...setupHost(runtime), runtime };
	}

	it("forwards the human pointer option for clicks and drags only when asked", async () => {
		const { host, runtime, invoke, emit } = setupPointerHost();
		const ensure = (await invoke("browser:ensure", "sess-1")) as { viewId: string };
		emit("browser:setBounds", 1, {
			viewId: ensure.viewId,
			revision: 1,
			rect: { x: 0, y: 0, width: 10, height: 10 },
			visible: true,
		});
		const nativeArgs = () =>
			(runtime.runAction as unknown as ReturnType<typeof vi.fn>).mock.calls.map((call: unknown[]) => call[2]);

		// The first command moves the agent onto its own tab; settle that before counting.
		await host.execute("sess-1", "click", { ref: "e1" });
		const settled = nativeArgs().length;
		await host.execute("sess-1", "click", { ref: "e1" });
		await host.execute("sess-1", "click", { ref: "e1", human: true });
		await host.execute("sess-1", "drag", { ref: "e1", targetRef: "e2", human: true });
		await host.execute("sess-1", "dblclick", { ref: "e1", human: true });

		expect(nativeArgs().slice(settled)).toEqual([
			{ ref: "e1" },
			{ ref: "e1", human: true },
			{ ref: "e1", targetRef: "e2", human: true },
			{ ref: "e1" },
		]);
	});

	it("fails fast for a human pointer action while the Browser panel is hidden", async () => {
		const { host, invoke, emit } = setupPointerHost();
		const ensure = (await invoke("browser:ensure", "sess-1")) as { viewId: string };
		emit("browser:setBounds", 1, {
			viewId: ensure.viewId,
			revision: 1,
			rect: { x: 0, y: 0, width: 10, height: 10 },
			visible: false,
		});

		await expect(host.execute("sess-1", "click", { ref: "e1", human: true })).rejects.toMatchObject({
			code: "BROWSER_PANEL_HIDDEN",
		});
		await expect(host.execute("sess-1", "click", { ref: "e1" })).resolves.toBeDefined();
	});

	it("passes the annotate option to the screenshot runtime and returns its annotations", async () => {
		const { host, runtime } = setupPointerHost();

		const plain = await host.execute("sess-1", "screenshot", {});
		const annotated = await host.execute("sess-1", "screenshot", { annotate: true });

		expect(runtime.screenshot).toHaveBeenNthCalledWith(1, "sess-1", expect.anything(), undefined, { annotate: false });
		expect(runtime.screenshot).toHaveBeenNthCalledWith(2, "sess-1", expect.anything(), undefined, { annotate: true });
		expect(plain).toMatchObject({ width: 1, height: 1 });
		expect(annotated).toMatchObject({ annotations: [{ number: 1, ref: "e1", role: "button", name: "Save" }] });
	});
});
