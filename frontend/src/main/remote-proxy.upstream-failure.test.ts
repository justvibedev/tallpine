import { proxyFixture, startUpstream, trustPreview } from "./remote-proxy-test-helpers";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createServer, request as httpRequest, type IncomingMessage } from "node:http";
import { connect as netConnect, createServer as createNetServer, type AddressInfo, type Socket } from "node:net";
import {
	connect as http2Connect,
	constants as http2Constants,
	createSecureServer,
	createServer as createHttp2Server,
	type Http2ServerRequest,
	type Http2ServerResponse,
	type ServerHttp2Session,
} from "node:http2";
import { WebSocketServer, createWebSocketStream, type WebSocket } from "ws";
import { previewCertificate } from "./preview-certificate";
import { startRemoteProxy } from "./remote-proxy/proxy";
import { type ActiveProxy } from "./remote-proxy/common";

describe("startRemoteProxy when the upstream fails", () => {
	const identity = JSON.stringify({ hostId: "h_workbox", apiVersion: 1 });
	const daemonEntry = (url: string) => ({ hostId: "h_workbox", label: "workbox", url, password: "pw" });
	// Short deadlines so a dead path shows within a test.
	const fast = { openMs: 1_000, pingMs: 200 };
	const cleanups: Array<() => unknown> = [];
	let rejectUnauthorized: string | undefined;

	beforeEach(() => {
		// The HTTPS test hosts' certificate is self-signed.
		rejectUnauthorized = process.env.NODE_TLS_REJECT_UNAUTHORIZED;
		process.env.NODE_TLS_REJECT_UNAUTHORIZED = "0";
	});

	afterEach(async () => {
		await proxyFixture.proxy?.close();
		proxyFixture.proxy = undefined;
		for (const cleanup of cleanups.splice(0).reverse()) await cleanup();
		if (rejectUnauthorized === undefined) delete process.env.NODE_TLS_REJECT_UNAUTHORIZED;
		else process.env.NODE_TLS_REJECT_UNAUTHORIZED = rejectUnauthorized;
	});

	// Settles as the promise does, or with "hung" if it has not settled in time.
	const within = <T>(promise: Promise<T>, ms = 2_000): Promise<T | "hung"> =>
		Promise.race([promise, new Promise<"hung">((resolve) => setTimeout(() => resolve("hung"), ms))]);

	type DaemonHandler = (req: Http2ServerRequest, res: Http2ServerResponse, drop: () => void) => void;

	// Tallpine's remote listener speaks HTTP/2 without TLS. drop() closes every
	// connection to it, as a daemon restart does; onIdentity decides when the
	// identity probe is answered.
	async function startH2Daemon(handler: DaemonHandler, onIdentity = (answer: () => void) => answer()): Promise<number> {
		const sockets = new Set<Socket>();
		const drop = () => { for (const socket of sockets) socket.destroy(); };
		const server = createHttp2Server((req, res) => {
			if (req.url !== "/api/v1/identity") return handler(req, res, drop);
			onIdentity(() => res.end(identity));
		});
		server.on("connection", (socket: Socket) => {
			sockets.add(socket);
			socket.once("close", () => sockets.delete(socket));
		});
		await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
		cleanups.push(() => {
			drop();
			return new Promise<void>((resolve) => server.close(() => resolve()));
		});
		return (server.address() as AddressInfo).port;
	}

	// An HTTPS daemon carrying HTTP/2 inside a WebSocket at /api/v1/tunnel, as
	// Tallpine's does behind a Cloudflare tunnel. drop() closes every tunnel; direct
	// requests answer {direct}.
	// holdMs sends what the daemon wrote within that time as one tunnel
	// message, as the Cloudflare edge passes a small answer on.
	async function startTunnelDaemon(handler: DaemonHandler, options: { failUpgrades?: number; answerUpgrades?: boolean; holdMs?: number } = {}) {
		const tunnels = new Set<WebSocket>();
		const drop = () => { for (const tunnel of tunnels) tunnel.terminate(); };
		const inner = createHttp2Server((req, res) => (req.url === "/api/v1/identity" ? void res.end(identity) : handler(req, res, drop)));
		const sockets = new WebSocketServer({ noServer: true });
		const { cert, key } = previewCertificate();
		const host = createSecureServer({ cert, key, allowHTTP1: true }, (req, res) => {
			res.end(req.url === "/api/v1/identity" ? identity : JSON.stringify({ direct: req.httpVersion }));
		});
		const connections = new Set<Socket>();
		const directSessions = new Set<ServerHttp2Session>();
		host.on("connection", (socket: Socket) => {
			connections.add(socket);
			socket.once("close", () => connections.delete(socket));
		});
		host.on("session", (session) => directSessions.add(session));
		const state = { port: 0, upgrades: 0, dropDirect: () => { for (const session of directSessions) session.destroy(); } };
		host.on("upgrade", (req: IncomingMessage, socket: Socket, head: Buffer) => {
			state.upgrades++;
			if (options.answerUpgrades === false) return;
			if (state.upgrades <= (options.failUpgrades ?? 0)) return void socket.end("HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n");
			sockets.handleUpgrade(req, socket, head, (ws) => {
				tunnels.add(ws);
				ws.once("close", () => tunnels.delete(ws));
				if (options.holdMs) holdSends(ws, options.holdMs);
				const stream = createWebSocketStream(ws);
				stream.on("error", () => undefined);
				inner.emit("connection", stream);
			});
		});
		await new Promise<void>((resolve) => host.listen(0, "127.0.0.1", resolve));
		state.port = (host.address() as AddressInfo).port;
		cleanups.push(() => {
			drop();
			for (const socket of connections) socket.destroy();
			return new Promise<void>((resolve) => host.close(() => resolve()));
		});
		return state;
	}

	function holdSends(ws: WebSocket, holdMs: number): void {
		const send = ws.send.bind(ws);
		let held: Buffer[] = [];
		let timer: ReturnType<typeof setTimeout> | undefined;
		ws.send = ((data: Buffer, callback?: (error?: Error) => void) => {
			held.push(Buffer.from(data));
			callback?.();
			timer ??= setTimeout(() => {
				timer = undefined;
				send(Buffer.concat(held.splice(0)));
			}, holdMs);
		}) as typeof ws.send;
	}

	// A TCP relay to a daemon. silence() makes every connection it carries go
	// quiet with no FIN or RST, as a network change does; the first quietFirst
	// connections are quiet from the start.
	async function startRelay(target: number, quietFirst = 0) {
		const links = new Set<{ quiet: boolean; ends: Socket[] }>();
		let accepted = 0;
		const relay = createNetServer((client) => {
			const daemon = netConnect(target, "127.0.0.1");
			const link = { quiet: accepted++ < quietFirst, ends: [client, daemon] };
			links.add(link);
			client.on("data", (chunk) => { if (!link.quiet) daemon.write(chunk); });
			daemon.on("data", (chunk) => { if (!link.quiet) client.write(chunk); });
			for (const end of link.ends) {
				end.on("error", () => undefined);
				end.once("close", () => {
					links.delete(link);
					for (const other of link.ends) other.destroy();
				});
			}
		});
		await new Promise<void>((resolve) => relay.listen(0, "127.0.0.1", resolve));
		cleanups.push(() => {
			for (const link of links) for (const end of link.ends) end.destroy();
			return new Promise<void>((resolve) => relay.close(() => resolve()));
		});
		return { port: (relay.address() as AddressInfo).port, silence: () => { for (const link of links) link.quiet = true; } };
	}

	// A TCP relay to a daemon that holds the daemon's answers to pings back for
	// holdMs, as a slow uplink does: there a ping waits behind the data queued
	// ahead of it. Every other frame goes straight through.
	async function startPongHoldingRelay(target: number, holdMs: number) {
		const relay = createNetServer((client) => {
			const daemon = netConnect(target, "127.0.0.1");
			let frames = Buffer.alloc(0);
			client.pipe(daemon);
			daemon.on("data", (chunk: Buffer) => {
				frames = Buffer.concat([frames, chunk]);
				while (frames.length >= 9 && frames.length >= 9 + frames.readUIntBE(0, 3)) {
					const frame = frames.subarray(0, 9 + frames.readUIntBE(0, 3));
					frames = frames.subarray(frame.length);
					// A PING frame with its ACK flag set.
					if (frame[3] === 6 && frame[4] & 1) setTimeout(() => client.write(frame), holdMs);
					else client.write(frame);
				}
			});
			for (const end of [client, daemon]) {
				end.on("error", () => undefined);
				end.once("close", () => { client.destroy(); daemon.destroy(); });
			}
		});
		await new Promise<void>((resolve) => relay.listen(0, "127.0.0.1", resolve));
		cleanups.push(() => new Promise<void>((resolve) => relay.close(() => resolve())));
		return (relay.address() as AddressInfo).port;
	}

	// The browser panel's side of a preview: an HTTP/2 connection to the proxy.
	function previewBrowser(active: ActiveProxy) {
		const preview = new URL(active.previewUrl("tallpine-1", "http://localhost:5173/"));
		const browser = http2Connect(`https://127.0.0.1:${preview.port}`, trustPreview(preview));
		browser.on("error", () => undefined);
		cleanups.push(() => browser.destroy());
		return (path: string) => {
			const stream = browser.request({ ":path": path, ":authority": preview.host });
			stream.on("error", () => undefined);
			return stream;
		};
	}

	it("answers 502 when the host's connection closes before a response, then reconnects", async () => {
		const port = await startH2Daemon((req, res, drop) => {
			if (req.url === "/api/v1/slow") return void setTimeout(drop, 50);
			res.end(JSON.stringify({ proto: req.httpVersion }));
		});
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${port}`));
		expect(await (await fetch(`${proxyFixture.proxy.base}/api/v1/projects`)).json()).toEqual({ proto: "2.0" });
		const dropped = await within(fetch(`${proxyFixture.proxy.base}/api/v1/slow`));
		expect(dropped === "hung" ? "hung" : dropped.status).toBe(502);
		expect(await (await fetch(`${proxyFixture.proxy.base}/api/v1/projects`)).json()).toEqual({ proto: "2.0" });
	});

	it("fails a body the host's connection cut off instead of ending it as complete", async () => {
		const port = await startH2Daemon((req, res, drop) => {
			res.writeHead(200, { "content-type": "text/javascript", ...(req.url.endsWith("?sized") ? { "content-length": "20000" } : {}) });
			res.write("x".repeat(5_000));
			setTimeout(drop, 50);
		});
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${port}`));
		for (const path of ["/src/main.js", "/src/main.js?sized"]) {
			const response = await fetch(`${proxyFixture.proxy.base}${path}`);
			expect(response.status).toBe(200);
			await expect(within(response.text())).rejects.toThrow();
		}
	});

	it("relays a small body whose tunnelled stream closed before its end", async () => {
		// Through the tunnel, a small answer's stream closes with NO_ERROR before
		// its body ends. Once the request has gone out, as it has over any real
		// network, Node destroys that stream before "end": the body is complete.
		const host = await startTunnelDaemon((_req, res) => void setTimeout(() => res.end('{"ok":true}'), 30), { holdMs: 10 });
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`https://127.0.0.1:${host.port}`));
		for (let attempt = 0; attempt < 3; attempt++) {
			const response = await fetch(`${proxyFixture.proxy.base}/api/v1/projects`);
			expect(response.status).toBe(200);
			expect(await within(response.json())).toEqual({ ok: true });
		}
		expect(host.upgrades).toBe(1);
	});

	it("fails a body whose host destroyed its session mid-body", async () => {
		// A destroyed session ends its streams with code 0 and no reset: only the
		// destroyed session tells this cut from a finished body.
		const port = await startH2Daemon((_req, res) => {
			res.writeHead(200, { "content-type": "text/javascript" });
			res.write("x".repeat(5_000));
			setTimeout(() => res.stream.session?.destroy(), 50);
		});
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${port}`));
		const response = await fetch(`${proxyFixture.proxy.base}/src/main.js`);
		expect(response.status).toBe(200);
		await expect(within(response.text())).rejects.toThrow();
	});

	it("answers 502 or fails the body when the tunnel closes, then opens a new tunnel", async () => {
		const host = await startTunnelDaemon((req, res, drop) => {
			if (req.url === "/api/v1/slow") return void setTimeout(drop, 50);
			if (req.url === "/api/v1/cut") {
				res.writeHead(200);
				res.write("x".repeat(5_000));
				return void setTimeout(drop, 50);
			}
			res.end(JSON.stringify({ proto: req.httpVersion }));
		});
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`https://127.0.0.1:${host.port}`));
		expect(await (await fetch(`${proxyFixture.proxy.base}/api/v1/projects`)).json()).toEqual({ proto: "2.0" });
		const dropped = await within(fetch(`${proxyFixture.proxy.base}/api/v1/slow`));
		expect(dropped === "hung" ? "hung" : dropped.status).toBe(502);
		const cut = await fetch(`${proxyFixture.proxy.base}/api/v1/cut`);
		await expect(within(cut.text())).rejects.toThrow();
		expect(await (await fetch(`${proxyFixture.proxy.base}/api/v1/projects`)).json()).toEqual({ proto: "2.0" });
		expect(host.upgrades).toBe(3);
	});

	it("cancels the upstream stream when the browser cancels a preview stream", async () => {
		let open = 0;
		const port = await startH2Daemon((_req, res) => {
			open++;
			res.once("close", () => open--);
			res.writeHead(200, { "content-type": "text/event-stream" });
			res.write(": ready\n\n");
		});
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${port}`));
		const events = previewBrowser(proxyFixture.proxy)("/events");
		await new Promise((resolve) => events.once("data", resolve));
		expect(open).toBe(1);
		events.close(http2Constants.NGHTTP2_CANCEL);
		await vi.waitFor(() => expect(open).toBe(0));
	});

	it("cancels the upstream request when the browser cancels a preview stream a HTTP/1.1 host serves", async () => {
		let open = 0;
		proxyFixture.upstream = createServer((req, res) => {
			if (req.url === "/api/v1/identity") return void res.end(identity);
			open++;
			res.once("close", () => open--);
			res.writeHead(200, { "content-type": "text/event-stream" });
			res.write(": ready\n\n");
		});
		await new Promise<void>((resolve) => proxyFixture.upstream?.listen(0, "127.0.0.1", resolve));
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${(proxyFixture.upstream.address() as AddressInfo).port}`));
		const events = previewBrowser(proxyFixture.proxy)("/events");
		await new Promise((resolve) => events.once("data", resolve));
		expect(open).toBe(1);
		events.close(http2Constants.NGHTTP2_CANCEL);
		await vi.waitFor(() => expect(open).toBe(0));
	});

	it("forwards nothing for a browser that left while the host was being verified", async () => {
		const seen: string[] = [];
		let answerIdentity!: () => void;
		let identityAsked!: () => void;
		const verifying = new Promise<void>((resolve) => { identityAsked = resolve; });
		const port = await startH2Daemon((req, res) => {
			seen.push(req.url);
			res.end("{}");
		}, (answer) => {
			answerIdentity = answer;
			identityAsked();
		});
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${port}`));
		const request = previewBrowser(proxyFixture.proxy)("/src/main.ts");
		// The proxy holds the request while it verifies the host...
		await verifying;
		request.close(http2Constants.NGHTTP2_CANCEL);
		// ...and the browser's reset reaches it before the host answers.
		await new Promise((resolve) => setTimeout(resolve, 200));
		answerIdentity();
		await new Promise((resolve) => setTimeout(resolve, 300));
		expect(seen).toEqual([]);
	});

	it("retires a session whose host stopped answering pings", async () => {
		const port = await startH2Daemon((req, res) => res.end(JSON.stringify({ proto: req.httpVersion })));
		const relay = await startRelay(port);
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${relay.port}`), undefined, fast);
		expect((await fetch(`${proxyFixture.proxy.base}/api/v1/projects`)).status).toBe(200);
		relay.silence();
		const stalled = await within(fetch(`${proxyFixture.proxy.base}/api/v1/projects`));
		expect(stalled === "hung" ? "hung" : stalled.status).toBe(502);
		// A fresh session, over a fresh connection.
		expect((await fetch(`${proxyFixture.proxy.base}/api/v1/projects`)).status).toBe(200);
	});

	it("forwards a DELETE request's body over HTTP/2", async () => {
		const seen: Array<{ method: string; body: string; endAfterHeaders: boolean }> = [];
		const port = await startH2Daemon((req, res) => {
			let body = "";
			req.on("data", (chunk) => (body += chunk));
			req.on("end", () => {
				seen.push({ method: req.method, body, endAfterHeaders: req.stream.endAfterHeaders });
				res.end("{}");
			});
		});
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${port}`));
		const items = `${proxyFixture.proxy.base}/api/v1/sessions/tallpine-1/preview/app/api/items`;
		expect((await fetch(items, { method: "DELETE", headers: { "content-type": "application/json" }, body: '{"ids":["a"]}' })).status).toBe(200);
		expect((await fetch(items, { method: "DELETE" })).status).toBe(200);
		expect((await fetch(items)).status).toBe(200);
		expect(seen).toEqual([
			{ method: "DELETE", body: '{"ids":["a"]}', endAfterHeaders: false },
			// Without a body a request still ends with its headers.
			{ method: "DELETE", body: "", endAfterHeaders: true },
			{ method: "GET", body: "", endAfterHeaders: true },
		]);
	});

	it("falls back to HTTP/1.1 within its deadline when an HTTP/2 session cannot open", async () => {
		proxyFixture.upstream = createServer((req, res) => res.end(req.url === "/api/v1/identity" ? identity : '{"proto":"1.1"}'));
		await new Promise<void>((resolve) => proxyFixture.upstream?.listen(0, "127.0.0.1", resolve));
		// The first connection, the HTTP/2 attempt, never hears back.
		const relay = await startRelay((proxyFixture.upstream.address() as AddressInfo).port, 1);
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${relay.port}`), undefined, { openMs: 200, pingMs: 10_000 });
		const response = await within(fetch(`${proxyFixture.proxy.base}/api/v1/projects`));
		expect(response === "hung" ? "hung" : await response.json()).toEqual({ proto: "1.1" });
	});

	it("gives up on a tunnel upgrade nobody answers and goes direct", async () => {
		const host = await startTunnelDaemon(() => undefined, { answerUpgrades: false });
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`https://127.0.0.1:${host.port}`), undefined, { openMs: 200, pingMs: 10_000 });
		const response = await within(fetch(`${proxyFixture.proxy.base}/api/v1/projects`));
		// Direct, over HTTP/2 or (on a slow machine, past the deadline) HTTP/1.1.
		expect(response === "hung" ? "hung" : await response.json()).toEqual({ direct: expect.any(String) });
	});

	it("tries the tunnel again when a later session opens after its retry window", async () => {
		const host = await startTunnelDaemon((req, res) => res.end(JSON.stringify({ proto: req.httpVersion })), { failUpgrades: 1 });
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`https://127.0.0.1:${host.port}`));
		expect(await (await fetch(`${proxyFixture.proxy.base}/api/v1/projects`)).json()).toEqual({ direct: "2.0" });
		host.dropDirect();
		await new Promise((resolve) => setTimeout(resolve, 100));
		const now = Date.now;
		vi.spyOn(Date, "now").mockImplementation(() => now() + 61_000);
		expect(await (await fetch(`${proxyFixture.proxy.base}/api/v1/projects`)).json()).toEqual({ proto: "2.0" });
		expect(host.upgrades).toBe(2);
	});

	// How the browser panel saw a preview stream end: 0 (NO_ERROR) reads as a complete body.
	const rstCodeOf = (stream: ReturnType<ReturnType<typeof previewBrowser>>) => new Promise<number>((resolve) => {
		stream.resume();
		stream.on("close", () => resolve(stream.rstCode));
	});

	it("resets a preview stream whose body the host cut off, so the browser cannot take it as complete", async () => {
		const port = await startH2Daemon((req, res, drop) => {
			res.writeHead(200, { "content-type": "text/javascript", "content-length": "20000" });
			res.write("x".repeat(5_000));
			setTimeout(() => (req.url.endsWith("/reset.js") ? res.stream.close(http2Constants.NGHTTP2_INTERNAL_ERROR) : drop()), 50);
		});
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${port}`));
		const request = previewBrowser(proxyFixture.proxy);
		// Reset by the host, then cut with its connection (that stream just ends, with code 0).
		expect(await rstCodeOf(request("/src/reset.js"))).not.toBe(http2Constants.NGHTTP2_NO_ERROR);
		expect(await rstCodeOf(request("/src/drop.js"))).not.toBe(http2Constants.NGHTTP2_NO_ERROR);
	});

	it("resets a preview stream whose HTTP/1.1 host cut its body off", async () => {
		proxyFixture.upstream = createServer((req, res) => {
			if (req.url === "/api/v1/identity") return void res.end(identity);
			res.writeHead(200, { "content-type": "text/javascript", "content-length": "20000" });
			res.write("x".repeat(5_000));
			setTimeout(() => res.destroy(), 50);
		});
		await new Promise<void>((resolve) => proxyFixture.upstream?.listen(0, "127.0.0.1", resolve));
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${(proxyFixture.upstream.address() as AddressInfo).port}`));
		expect(await rstCodeOf(previewBrowser(proxyFixture.proxy)("/src/main.js"))).not.toBe(http2Constants.NGHTTP2_NO_ERROR);
	});

	it("answers 502 for a status HTTP/2 cannot carry, and drops connection-specific headers", async () => {
		proxyFixture.upstream = createServer((req, res) => {
			if (req.url === "/api/v1/identity") return void res.end(identity);
			if (req.url?.endsWith("/odd")) return void res.writeHead(999).end("odd");
			res.writeHead(200, { te: "gzip", "http2-settings": "AAMAAABk", "x-app": "kept" }).end("ok");
		});
		await new Promise<void>((resolve) => proxyFixture.upstream?.listen(0, "127.0.0.1", resolve));
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${(proxyFixture.upstream.address() as AddressInfo).port}`));
		const request = previewBrowser(proxyFixture.proxy);
		const head = (path: string) => new Promise<Record<string, unknown>>((resolve) => request(path).once("response", resolve));
		expect(await head("/odd")).toMatchObject({ ":status": 502 });
		const ok = await head("/");
		expect(ok).toMatchObject({ ":status": 200, "x-app": "kept" });
		expect(ok).not.toHaveProperty("te");
		expect(ok).not.toHaveProperty("http2-settings");
	});

	it("keeps slots for the renderer's own requests while a preview's requests hang", async () => {
		let hung = 0;
		const port = await startH2Daemon((req, res) => {
			// A dev server that never answers; the daemon sets no deadline on it.
			if (req.url.includes("/preview/app/")) return void hung++;
			res.end("{}");
		});
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${port}`));
		const request = previewBrowser(proxyFixture.proxy);
		for (let i = 0; i < 100; i++) request(`/src/m${i}.ts`);
		await vi.waitFor(() => expect(hung).toBeGreaterThanOrEqual(80));
		const response = await within(fetch(`${proxyFixture.proxy.base}/api/v1/sessions`));
		expect(response === "hung" ? "hung" : response.status).toBe(200);
	});

	it("sends requests that waited past the host's GOAWAY on a new session", async () => {
		const held: Http2ServerResponse[] = [];
		const sessions = new Set<unknown>();
		let closing = false;
		const port = await startH2Daemon((req, res) => {
			sessions.add(req.stream.session);
			if (closing) return void res.end("{}");
			held.push(res);
		});
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${port}`));
		const request = previewBrowser(proxyFixture.proxy);
		const statuses = Array.from({ length: 110 }, (_, i) => new Promise<number>((resolve) => {
			const stream = request(`/src/m${i}.ts`);
			let status = 0;
			stream.on("response", (headers) => { status = Number(headers[":status"]); });
			stream.resume();
			stream.on("close", () => resolve(status));
		}));
		// The host holds every request the proxy lets through; the rest wait for a slot.
		await vi.waitFor(() => expect(held.length).toBeGreaterThanOrEqual(80));
		await new Promise((resolve) => setTimeout(resolve, 100));
		// A graceful GOAWAY: the requests already sent finish, no new ones start.
		closing = true;
		held[0].stream.session?.close();
		for (const res of held) res.end("{}");
		expect(new Set(await Promise.all(statuses))).toEqual(new Set([200]));
		expect(sessions.size).toBe(2);
	});

	it("sends a request without a body again, once, when the host refused its stream", async () => {
		const attempts: string[] = [];
		const port = await startH2Daemon((req, res) => {
			const attempt = `${req.method} ${req.url}`;
			attempts.push(attempt);
			// A refused stream was never acted on (RFC 9113 §8.7).
			if (req.url.endsWith("/busy") || attempts.filter((line) => line === attempt).length === 1)
				return void res.stream.close(http2Constants.NGHTTP2_REFUSED_STREAM);
			res.end("{}");
		});
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${port}`));
		expect((await fetch(`${proxyFixture.proxy.base}/api/v1/projects`)).status).toBe(200);
		expect((await fetch(`${proxyFixture.proxy.base}/api/v1/busy`)).status).toBe(502);
		expect((await fetch(`${proxyFixture.proxy.base}/api/v1/projects`, { method: "POST", body: "{}" })).status).toBe(502);
		expect(attempts).toEqual(["GET /api/v1/projects", "GET /api/v1/projects", "GET /api/v1/busy", "GET /api/v1/busy", "POST /api/v1/projects"]);
	});

	it("keeps a session whose ping waits behind an upload the host is still taking in", async () => {
		const port = await startH2Daemon((req, res) => {
			let size = 0;
			req.on("data", (chunk: Buffer) => (size += chunk.length));
			req.on("end", () => res.end(JSON.stringify({ size })));
		});
		const relay = await startPongHoldingRelay(port, 1_000);
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${relay}`), undefined, fast);
		// The upload arrives over several ping intervals; the host's window
		// updates for it come back long before the ping's answer.
		const answer = await new Promise<{ status: number; body: string }>((resolve, reject) => {
			const upload = httpRequest(`${proxyFixture.proxy!.base}/api/v1/sessions/tallpine-1/attachments`, { method: "POST" }, (res) => {
				let body = "";
				res.on("data", (chunk) => (body += chunk));
				res.on("end", () => resolve({ status: res.statusCode ?? 0, body }));
			});
			upload.on("error", reject);
			let chunks = 0;
			const timer = setInterval(() => {
				upload.write(Buffer.alloc(32 << 10));
				if (++chunks < 16) return;
				clearInterval(timer);
				upload.end();
			}, 50);
		});
		expect(answer).toEqual({ status: 200, body: JSON.stringify({ size: 512 << 10 }) });
	});

	it("gives no agent tab when the host is unreachable or its agent browser fails", async () => {
		// Nothing listens here: the proxy answers its own 502.
		const vacant = createServer();
		await new Promise<void>((resolve) => vacant.listen(0, "127.0.0.1", resolve));
		const { port } = vacant.address() as AddressInfo;
		await new Promise<void>((resolve) => vacant.close(() => resolve()));
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${port}`));
		expect(await proxyFixture.proxy.agentBrowserUrl("tallpine-1")).toBe("");
		await proxyFixture.proxy.close();
		const daemon = await startUpstream((req) => (req.url === "/api/v1/identity" ? { status: 200, body: identity } : { status: 502, body: "Agent browser unavailable" }));
		proxyFixture.proxy = await startRemoteProxy(daemonEntry(`http://127.0.0.1:${daemon.port}`));
		expect(await proxyFixture.proxy.agentBrowserUrl("tallpine-1")).toBe("");
	});
});
