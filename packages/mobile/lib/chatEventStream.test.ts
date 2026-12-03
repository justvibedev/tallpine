import { afterEach, describe, expect, it, vi } from "vitest";
import { fetch as expoFetch } from "expo/fetch";
import * as chatApi from "./chat/api";
import type { ServerConfig } from "./config";

const cfg: ServerConfig = { host: "tallpine.test", httpPort: "3011", muxPort: "3011", secure: true, password: "secret12" };

describe("mobile global conversation event stream", () => {
	afterEach(() => vi.unstubAllGlobals());

	it("delivers the global event stream without filtering out other sessions", async () => {
		vi.mocked(expoFetch).mockResolvedValue(new Response([
			'id: 1\ndata: {"seq":1,"projectId":"p-1","sessionId":"w-1","type":"session_updated","payload":{"conversationId":"c-1"},"createdAt":"2026-08-11"}\n\n',
			'id: 2\ndata: {"seq":2,"projectId":"p-1","sessionId":"w-2","type":"session_updated","payload":{"conversationId":"c-2"},"createdAt":"2026-08-11"}\n\n',
		].join("")) as unknown as Awaited<ReturnType<typeof expoFetch>>);
		const sessions: string[] = [];

		const cursor = await chatApi.streamGlobalConversationEvents(cfg, 0, new AbortController().signal, (event) => {
			if (event.sessionId) sessions.push(event.sessionId);
		});

		expect(sessions).toEqual(["w-1", "w-2"]);
		expect(cursor).toBe(2);
	});

	it("never opens the event stream through expo/fetch for a pinned gateway", async () => {
		vi.mocked(expoFetch).mockClear();
		class FakeXhr {
			readyState = 4; status = 200; statusText = "OK"; responseText = 'id: 1\ndata: {"seq":1,"projectId":"p","sessionId":"w-1","type":"session_updated","payload":{},"createdAt":"x"}\n\n';
			onreadystatechange: (() => void) | null = null; onprogress: (() => void) | null = null; onload: (() => void) | null = null;
			onerror: (() => void) | null = null; onabort: (() => void) | null = null; ontimeout: (() => void) | null = null;
			open() {} setRequestHeader() {} abort() {} getResponseHeader() { return null; }
			send() { queueMicrotask(() => { this.onprogress?.(); this.onload?.(); }); }
		}
		vi.stubGlobal("XMLHttpRequest", FakeXhr);
		try {
			const seen: string[] = [];
			await chatApi.streamGlobalConversationEvents(
				{ ...cfg, secure: true, pin: "a".repeat(64) }, 0, new AbortController().signal, (e) => { if (e.sessionId) seen.push(e.sessionId); },
			);
			expect(seen).toEqual(["w-1"]);
			expect(expoFetch).not.toHaveBeenCalled();
		} finally {
			vi.unstubAllGlobals();
		}
	});

	// A cold-start replay against a busy daemon is ~200k events. Draining it in one
	// unbroken run starves the JS thread, which is also what services touches — the
	// board renders but ignores taps until the OS or the renderer gives up. The reader
	// must therefore hand the event loop back periodically, no matter how much is queued.
	it("yields to the event loop while draining a large replay", async () => {
		vi.mocked(expoFetch).mockResolvedValue(new Response(
			replayFrames(300),
		) as unknown as Awaited<ReturnType<typeof expoFetch>>);

		const streaming = chatApi.streamGlobalConversationEvents(
			cfg, 0, new AbortController().signal, () => {}, undefined, { yieldEvery: 50 },
		);
		// Queued after the read loop starts. It can only run if the loop yields a
		// macrotask mid-drain; a loop that only awaits already-resolved promises stays
		// entirely in the microtask queue and starves this.
		let eventLoopGotATurn = false;
		setTimeout(() => { eventLoopGotATurn = true; }, 0);

		await streaming;

		expect(eventLoopGotATurn).toBe(true);
	});

	it("advances the cursor without parsing payloads when nothing is subscribed", async () => {
		vi.mocked(expoFetch).mockResolvedValue(new Response(
			replayFrames(3),
		) as unknown as Awaited<ReturnType<typeof expoFetch>>);
		const parsed: number[] = [];
		const advanced: number[] = [];

		const cursor = await chatApi.streamGlobalConversationEvents(
			cfg, 0, new AbortController().signal, (event) => parsed.push(event.seq), undefined,
			{ wantsPayload: () => false, onCursorAdvance: (seq) => advanced.push(seq) },
		);

		expect(parsed).toEqual([]);
		expect(advanced).toEqual([1, 2, 3]);
		expect(cursor).toBe(3);
	});

	it("accepts the daemon's reset cursor after its event database is replaced", async () => {
		vi.mocked(expoFetch).mockResolvedValue(new Response(
			'id: 1\ndata: {"seq":1,"projectId":"p-1","sessionId":"w-1","type":"session_updated","createdAt":"2026-08-11"}\n\n',
			{ headers: { "X-AO-Event-After": "0" } },
		) as unknown as Awaited<ReturnType<typeof expoFetch>>);
		const received: number[] = [];

		const cursor = await chatApi.streamGlobalConversationEvents(
			cfg,
			100,
			new AbortController().signal,
			(event) => received.push(event.seq),
		);

		expect(received).toEqual([1]);
		expect(cursor).toBe(1);
	});
});

/** `count` well-formed SSE frames with sequences 1..count. */
function replayFrames(count: number): string {
	let out = "";
	for (let seq = 1; seq <= count; seq++) {
		out += `id: ${seq}\ndata: {"seq":${seq},"projectId":"p-1","sessionId":"w-1","type":"session_updated","payload":{"conversationId":"c-1"},"createdAt":"2026-08-11"}\n\n`;
	}
	return out;
}
