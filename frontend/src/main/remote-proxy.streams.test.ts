import { Seen, proxyFixture, startUpstream, trustPreview } from "./remote-proxy-test-helpers";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createServer, type IncomingMessage } from "node:http";
import { connect as netConnect, type AddressInfo } from "node:net";
import {
	connect as http2Connect,
	createSecureServer,
	createServer as createHttp2Server,
	type Http2SecureServer,
	type Http2Server,
	type ServerHttp2Session,
} from "node:http2";
import { WebSocketServer, createWebSocketStream } from "ws";
import { previewCertificate } from "./preview-certificate";
import { startRemoteProxy } from "./remote-proxy/proxy";

describe("startRemoteProxy streams", () => {
	it("closes a stream when the remote daemon drops it after headers", async () => {
		proxyFixture.upstream = createServer((_req, res) => {
			res.writeHead(200, { "content-type": "text/event-stream" });
			res.write("data: first\n\n");
			setTimeout(() => res.destroy(), 20);
		});
		await new Promise<void>((resolve) => proxyFixture.upstream?.listen(0, "127.0.0.1", resolve));
		const port = (proxyFixture.upstream.address() as AddressInfo).port;
		proxyFixture.proxy = await startRemoteProxy({ label: "workbox", url: `http://127.0.0.1:${port}`, password: "pw" });

		const response = await fetch(`${proxyFixture.proxy.base}/api/v1/events`);
		expect(response.status).toBe(200);
		await expect(response.text()).rejects.toThrow();
		expect(proxyFixture.warned.some((line) => line.includes("stream ended"))).toBe(true);
	});

	it("refuses a WebSocket when the host identity changed", async () => {
		let sawUpgrade = false;
		proxyFixture.upstream = createServer((request, response) => {
			response.setHeader("content-type", "application/json");
			response.end(request.url === "/api/v1/identity" ? '{"hostId":"h_other","apiVersion":1}' : "{}");
		});
		proxyFixture.upstream.on("upgrade", (_request, socket) => {
			sawUpgrade = true;
			socket.destroy();
		});
		await new Promise<void>((resolve) => proxyFixture.upstream?.listen(0, "127.0.0.1", resolve));
		const port = (proxyFixture.upstream.address() as AddressInfo).port;
		proxyFixture.proxy = await startRemoteProxy({ hostId: "h_expected", label: "workbox", url: `http://127.0.0.1:${port}`, password: "secret" });
		const proxyUrl = new URL(proxyFixture.proxy.base);
		const socket = netConnect(Number(proxyUrl.port), "127.0.0.1");
		await new Promise<void>((resolve) => socket.once("connect", resolve));
		const closed = new Promise<void>((resolve) => socket.once("close", () => resolve()));
		socket.write(`GET ${proxyUrl.pathname}/mux HTTP/1.1\r\nHost: 127.0.0.1\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGVzdA==\r\nSec-WebSocket-Version: 13\r\n\r\n`);
		await closed;
		expect(sawUpgrade).toBe(false);
	});

	it("closes while a WebSocket is waiting for the identity probe", async () => {
		let started!: () => void;
		const identityStarted = new Promise<void>((resolve) => { started = resolve; });
		proxyFixture.upstream = createServer((request, response) => {
			if (request.url !== "/api/v1/identity") return;
			started();
			setTimeout(() => {
				response.setHeader("content-type", "application/json");
				response.end('{"hostId":"h_workbox","apiVersion":1}');
			}, 500);
		});
		await new Promise<void>((resolve) => proxyFixture.upstream?.listen(0, "127.0.0.1", resolve));
		const port = (proxyFixture.upstream.address() as AddressInfo).port;
		proxyFixture.proxy = await startRemoteProxy({ hostId: "h_workbox", label: "workbox", url: `http://127.0.0.1:${port}`, password: "pw" });
		const proxyUrl = new URL(proxyFixture.proxy.base);
		const socket = netConnect(Number(proxyUrl.port), "127.0.0.1");
		await new Promise<void>((resolve) => socket.once("connect", resolve));
		socket.write(`GET ${proxyUrl.pathname}/mux HTTP/1.1\r\nHost: 127.0.0.1\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGVzdA==\r\nSec-WebSocket-Version: 13\r\n\r\n`);
		await identityStarted;
		const closing = proxyFixture.proxy.close();
		const outcome = await Promise.race([
			closing.then(() => "closed"),
			new Promise<string>((resolve) => setTimeout(() => resolve("pending"), 200)),
		]);
		socket.destroy();
		await closing;
		expect(outcome).toBe("closed");
	});

	it("closes while an upgraded socket is still open", async () => {
		proxyFixture.upstream = createServer();
		const upgraded = new Promise<void>((resolve) => {
			proxyFixture.upstream?.on("upgrade", (_req, socket) => {
				socket.on("error", () => undefined);
				socket.write("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n");
				socket.on("end", () => socket.destroy());
				resolve();
			});
		});
		await new Promise<void>((resolve) => proxyFixture.upstream?.listen(0, "127.0.0.1", resolve));
		const port = (proxyFixture.upstream.address() as AddressInfo).port;
		proxyFixture.proxy = await startRemoteProxy({
			label: "workbox",
			url: `http://127.0.0.1:${port}`,
			password: "pw",
		});

		const proxyUrl = new URL(proxyFixture.proxy.base);
		const socket = netConnect(Number(proxyUrl.port), "127.0.0.1");
		socket.on("error", () => undefined);
		socket.write(
			`GET ${proxyUrl.pathname}/mux HTTP/1.1\r\nHost: 127.0.0.1\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGVzdA==\r\nSec-WebSocket-Version: 13\r\n\r\n`,
		);
		await upgraded;

		const closing = proxyFixture.proxy.close();
		const result = await Promise.race([
			closing.then(() => "closed"),
			new Promise<string>((resolve) => setTimeout(() => resolve("timed out"), 500)),
		]);
		socket.destroy();
		await closing;
		proxyFixture.proxy = undefined;

		expect(result).toBe("closed");
	});

	// Regression for the connection-status hang: the previous test's upstream
	// writes its first chunk synchronously, so headers and that chunk reach the
	// client together even without an explicit flush — it never exercised the
	// gap. A real SSE upstream (GET /api/v1/events) can hold its first byte
	// indefinitely; a client's EventSource must still see the response headers
	// right away; otherwise it reports CONNECTING forever, which is exactly what
	// "not receiving live updates" looked like before this was found.
	it("flushes response headers before the first SSE byte arrives", async () => {
		let upstreamClosed = false;
		proxyFixture.upstream = createServer((_req, res) => {
			res.once("close", () => { upstreamClosed = true; });
			res.writeHead(200, { "content-type": "text/event-stream" });
			// The real daemon flushes its own headers immediately (confirmed by a
			// direct curl against it) — this upstream must too, or the test would
			// measure the fake upstream's header delay instead of the proxy's.
			res.flushHeaders();
			// The body is what's withheld for 500ms, like a daemon with nothing to
			// say yet.
			setTimeout(() => {
				res.write("data: first\n\n");
				res.end();
			}, 500);
		});
		await new Promise<void>((resolve) => proxyFixture.upstream?.listen(0, "127.0.0.1", resolve));
		const port = (proxyFixture.upstream.address() as AddressInfo).port;
		proxyFixture.proxy = await startRemoteProxy({
			label: "workbox",
			url: `http://127.0.0.1:${port}`,
			password: "pw",
		});

		const proxyUrl = new URL(proxyFixture.proxy.base);
		const started = Date.now();
		const head = await new Promise<string>((resolve) => {
			const socket = netConnect(Number(proxyUrl.port), "127.0.0.1", () => {
				socket.write(`GET ${proxyUrl.pathname}/api/v1/events HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n`);
			});
			socket.on("error", () => undefined);
			let buf = "";
			socket.on("data", (chunk: Buffer) => {
				buf += chunk.toString();
				if (buf.includes("\r\n\r\n")) {
					socket.destroy();
					resolve(buf);
				}
			});
		});
		const headersArrivedAfterMs = Date.now() - started;

		expect(head).toContain("200");
		expect(head.toLowerCase()).toContain("content-type: text/event-stream");
		// The upstream withholds its first byte for 500ms; seeing the header
		// block well before that proves the proxy flushes headers on their own
		// rather than only when they can piggyback on the first body write.
		expect(headersArrivedAfterMs).toBeLessThan(300);
		await vi.waitFor(() => expect(upstreamClosed).toBe(true), { timeout: 1_000 });
	});

	it("delivers SSE chunks as they are written, not on close", async () => {
		proxyFixture.upstream = createServer((_req, res) => {
			res.writeHead(200, { "content-type": "text/event-stream" });
			res.write("data: first\n\n");
			setTimeout(() => {
				res.write("data: second\n\n");
				res.end();
			}, 500);
		});
		await new Promise<void>((resolve) => proxyFixture.upstream?.listen(0, "127.0.0.1", resolve));
		const port = (proxyFixture.upstream.address() as AddressInfo).port;
		proxyFixture.proxy = await startRemoteProxy({
			label: "workbox",
			url: `http://127.0.0.1:${port}`,
			password: "pw",
		});

		const res = await fetch(`${proxyFixture.proxy.base}/api/v1/events`);
		const reader = res.body!.getReader();
		const started = Date.now();
		const first = new TextDecoder().decode((await reader.read()).value);
		const firstArrivedAfterMs = Date.now() - started;

		expect(first).toContain("data: first");
		// The second chunk is written 500ms later; receiving the first well before
		// that proves streaming rather than buffer-until-close.
		expect(firstArrivedAfterMs).toBeLessThan(300);
		let rest = "";
		for (;;) {
			const { done, value } = await reader.read();
			if (done) break;
			rest += new TextDecoder().decode(value);
		}
		expect(rest).toContain("data: second");
	});

	it("tunnels a WebSocket upgrade with the credential injected", async () => {
		const sawAuth: Array<string | undefined> = [];
		const sawFetchSite: unknown[] = [];
		proxyFixture.upstream = createServer();
		proxyFixture.upstream.on("upgrade", (req, socket) => {
			sawAuth.push(req.headers.authorization);
			sawFetchSite.push(req.headers["sec-fetch-site"]);
			socket.write("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n");
			socket.on("data", (d) => socket.write(d)); // echo frames back verbatim
			// Upgraded sockets are half-open by default and would hold close() open.
			socket.on("end", () => socket.destroy());
		});
		await new Promise<void>((resolve) => proxyFixture.upstream?.listen(0, "127.0.0.1", resolve));
		const port = (proxyFixture.upstream.address() as AddressInfo).port;
		proxyFixture.proxy = await startRemoteProxy({
			label: "workbox",
			url: `http://127.0.0.1:${port}`,
			password: "pw",
		});

		const proxyUrl = new URL(proxyFixture.proxy.base);
		const received: Buffer[] = [];
		const socket = netConnect(Number(proxyUrl.port), "127.0.0.1");
		await new Promise<void>((resolve) => socket.on("connect", () => resolve()));
		socket.on("data", (d) => received.push(d));
		socket.write(
			`GET ${proxyUrl.pathname}/mux HTTP/1.1\r\nHost: 127.0.0.1\r\nOrigin: app://renderer\r\nSec-Fetch-Site: cross-site\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGVzdA==\r\nSec-WebSocket-Version: 13\r\n\r\n`,
		);
		await new Promise((resolve) => setTimeout(resolve, 200));
		socket.write("payload-bytes");
		await new Promise((resolve) => setTimeout(resolve, 200));
		socket.destroy();

		const all = Buffer.concat(received).toString();
		expect(all).toContain("101 Switching Protocols");
		expect(all).toContain("payload-bytes"); // echoed through both pipes
		expect(sawAuth).toEqual(["Bearer pw"]);
		expect(sawFetchSite).toEqual([undefined]);
	});

	it("destroys an upgrade that carries no token", async () => {
		const sawUpgrade: string[] = [];
		proxyFixture.upstream = createServer();
		proxyFixture.upstream.on("upgrade", (upgraded) => sawUpgrade.push(upgraded.url ?? ""));
		await new Promise<void>((resolve) => proxyFixture.upstream?.listen(0, "127.0.0.1", resolve));
		const port = (proxyFixture.upstream.address() as AddressInfo).port;
		proxyFixture.proxy = await startRemoteProxy({
			label: "workbox",
			url: `http://127.0.0.1:${port}`,
			password: "pw",
		});

		const proxyUrl = new URL(proxyFixture.proxy.base);
		const socket = netConnect(Number(proxyUrl.port), "127.0.0.1");
		await new Promise<void>((resolve) => socket.on("connect", () => resolve()));
		const closed = new Promise<void>((resolve) => socket.on("close", () => resolve()));
		socket.on("error", () => undefined);
		socket.write(
			"GET /mux HTTP/1.1\r\nHost: 127.0.0.1\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGVzdA==\r\nSec-WebSocket-Version: 13\r\n\r\n",
		);
		await closed;
		expect(sawUpgrade).toEqual([]);
	});
});

describe("startRemoteProxy over HTTP/2", () => {
	let h2upstream: Http2Server | undefined;

	afterEach(async () => {
		// Close the proxy first: this hook runs before the file-level one, and the
		// upstream's close() waits for the proxy's pooled session to it. Node 24
		// closes that session itself; Node 22 waits until the hook times out.
		await proxyFixture.proxy?.close();
		proxyFixture.proxy = undefined;
		await new Promise<void>((resolve) => (h2upstream ? h2upstream.close(() => resolve()) : resolve()));
		h2upstream = undefined;
	});

	// A daemon whose listener speaks HTTP/2 without TLS, as Tallpine's remote listener does.
	async function startHttp2Upstream(hostId: string): Promise<{ port: number; seen: Seen[]; sessions: ServerHttp2Session[] }> {
		const seen: Seen[] = [];
		const sessions: ServerHttp2Session[] = [];
		h2upstream = createHttp2Server();
		h2upstream.on("session", (session) => sessions.push(session));
		h2upstream.on("request", (req, res) => {
			seen.push({
				url: req.url,
				auth: req.headers.authorization,
				expectedHost: req.headers["x-ao-expected-host-id"] as string | undefined,
				origin: req.headers.origin,
				appAuth: req.headers["x-ao-preview-app-authorization"] as string | undefined,
				appOrigin: req.headers["x-ao-preview-app-origin"] as string | undefined,
				body: "",
			});
			res.writeHead(200, { "content-type": "application/json" });
			res.end(req.url === "/api/v1/identity" ? JSON.stringify({ hostId, apiVersion: 1 }) : JSON.stringify({ url: req.url, proto: req.httpVersion }));
		});
		await new Promise<void>((resolve) => h2upstream?.listen(0, "127.0.0.1", resolve));
		return { port: (h2upstream.address() as AddressInfo).port, seen, sessions };
	}

	it("serves an app preview to the browser over HTTP/2", async () => {
		const { port, seen } = await startUpstream(() => ({ status: 200, body: "module" }));
		proxyFixture.proxy = await startRemoteProxy({ label: "workbox", url: `http://127.0.0.1:${port}`, password: "pw" });
		const preview = new URL(proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5173/src/main.ts"));
		expect(preview.protocol).toBe("https:");
		const client = http2Connect(`https://127.0.0.1:${preview.port}`, trustPreview(preview));
		const get = (path: string) => new Promise<string>((resolve, reject) => {
			const stream = client.request({ ":path": path, ":authority": preview.host });
			let body = "";
			stream.on("data", (chunk) => (body += chunk));
			stream.on("end", () => resolve(body));
			stream.on("error", reject);
		});
		// Many module requests at once, on one connection.
		const bodies = await Promise.all(Array.from({ length: 20 }, (_, i) => get(`/src/m${i}.ts`)));
		client.close();
		expect(client.alpnProtocol).toBe("h2");
		expect(bodies.every((body) => body === "module")).toBe(true);
		expect(seen).toHaveLength(20);
		expect(seen.every((entry) => entry.auth === "Bearer pw" && entry.url.startsWith("/api/v1/sessions/tallpine-1/preview/app/src/m"))).toBe(true);
	});

	it("reads a request target starting with two slashes as a path, not a host", async () => {
		const { port, seen } = await startUpstream(() => ({ status: 200, body: "ok" }));
		proxyFixture.proxy = await startRemoteProxy({ label: "workbox", url: `http://127.0.0.1:${port}`, password: "pw" });
		const preview = new URL(proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5173/"));
		const client = http2Connect(`https://127.0.0.1:${preview.port}`, trustPreview(preview));
		const status = (path: string) => new Promise<number>((resolve, reject) => {
			const stream = client.request({ ":path": path, ":authority": preview.host });
			stream.on("response", (headers) => resolve(Number(headers[":status"])));
			stream.on("error", reject);
			stream.resume();
		});
		expect(await status("//")).toBe(200);
		expect(await status("//:x")).toBe(200);
		client.close();
		expect(seen.map((entry) => entry.url)).toEqual(["/api/v1/sessions/tallpine-1/preview/app/", "/api/v1/sessions/tallpine-1/preview/app/:x"]);
		// An upgrade it cannot serve is dropped, not thrown on.
		const artifact = new URL(proxyFixture.proxy.previewUrl("tallpine-1", `http://ao-preview-artifact.orqwy3dqnfxgkljr.localhost:${port}/index.html`));
		const socket = netConnect(Number(new URL(proxyFixture.proxy.base).port), "127.0.0.1");
		socket.on("error", () => undefined);
		const closed = new Promise<void>((resolve) => socket.once("close", () => resolve()));
		socket.write(`GET // HTTP/1.1\r\nHost: ${artifact.host}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGVzdA==\r\nSec-WebSocket-Version: 13\r\n\r\n`);
		await closed;
		expect(seen).toHaveLength(2);
	});

	it("verifies the host once per upstream session, before the credential", async () => {
		const { port, seen, sessions } = await startHttp2Upstream("h_workbox");
		proxyFixture.proxy = await startRemoteProxy({ hostId: "h_workbox", label: "workbox", url: `http://127.0.0.1:${port}`, password: "pw" });
		const responses = await Promise.all(Array.from({ length: 20 }, (_, i) => fetch(`${proxyFixture.proxy!.base}/api/v1/projects?i=${i}`).then((res) => res.json())));
		expect(responses.every((body) => body.proto === "2.0")).toBe(true);
		expect(sessions).toHaveLength(1);
		expect(seen[0]).toMatchObject({ url: "/api/v1/identity", auth: undefined });
		expect(seen.filter((entry) => entry.url === "/api/v1/identity")).toHaveLength(1);
		expect(seen.slice(1).every((entry) => entry.auth === "Bearer pw" && entry.expectedHost === "h_workbox")).toBe(true);
		expect(seen).toHaveLength(21);
	});

	it("never sends the credential over a session that reached another host", async () => {
		const { port, seen } = await startHttp2Upstream("h_replacement");
		proxyFixture.proxy = await startRemoteProxy({ hostId: "h_expected", label: "workbox", url: `http://127.0.0.1:${port}`, password: "secret" });
		const response = await fetch(`${proxyFixture.proxy.base}/api/v1/projects`);
		expect(response.status).toBe(502);
		expect(await response.json()).toMatchObject({ code: "HOST_IDENTITY_UNVERIFIED" });
		expect(seen.map((entry) => entry.url)).toEqual(["/api/v1/identity"]);
		expect(seen[0].auth).toBeUndefined();
	});
});

describe("startRemoteProxy through an HTTPS host's tunnel", () => {
	let secureUpstream: Http2SecureServer | undefined;
	let rejectUnauthorized: string | undefined;

	beforeEach(() => {
		// The test host's certificate is self-signed.
		rejectUnauthorized = process.env.NODE_TLS_REJECT_UNAUTHORIZED;
		process.env.NODE_TLS_REJECT_UNAUTHORIZED = "0";
	});

	afterEach(async () => {
		if (rejectUnauthorized === undefined) delete process.env.NODE_TLS_REJECT_UNAUTHORIZED;
		else process.env.NODE_TLS_REJECT_UNAUTHORIZED = rejectUnauthorized;
		await proxyFixture.proxy?.close();
		proxyFixture.proxy = undefined;
		await new Promise<void>((resolve) => (secureUpstream ? secureUpstream.close(() => resolve()) : resolve()));
		secureUpstream = undefined;
	});

	// An HTTPS daemon (as behind a Cloudflare tunnel). With tunnel=true it serves
	// HTTP/2 inside a WebSocket at /api/v1/tunnel, as the Tallpine daemon does. With a
	// prefix it sits behind a reverse proxy that serves it there, stripped; the
	// tunnel still ends at the daemon itself.
	async function startSecureUpstream(tunnel: boolean, prefix = ""): Promise<{ port: number; direct: string[]; tunneled: Seen[]; tunnels: number }> {
		const state = { port: 0, direct: [] as string[], tunneled: [] as Seen[], tunnels: 0 };
		const identity = JSON.stringify({ hostId: "h_workbox", apiVersion: 1 });
		const inner = createHttp2Server((req, res) => {
			state.tunneled.push({ url: req.url, auth: req.headers.authorization, expectedHost: undefined, origin: undefined, appAuth: undefined, appOrigin: undefined, body: req.httpVersion });
			res.end(req.url === "/api/v1/identity" ? identity : JSON.stringify({ proto: req.httpVersion }));
		});
		const sockets = new WebSocketServer({ noServer: true });
		const { cert, key } = previewCertificate();
		const unprefixed = (url = "") => (url.startsWith(`${prefix}/`) ? url.slice(prefix.length) : "");
		secureUpstream = createSecureServer({ cert, key, allowHTTP1: true }, (req, res) => {
			state.direct.push(`${req.httpVersion} ${req.url}`);
			res.end(unprefixed(req.url) === "/api/v1/identity" ? identity : JSON.stringify({ proto: req.httpVersion }));
		});
		secureUpstream.on("upgrade", (req: IncomingMessage, socket, head) => {
			if (!tunnel || unprefixed(req.url) !== "/api/v1/tunnel" || req.headers.authorization !== "Bearer pw") {
				socket.end("HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n");
				return;
			}
			state.tunnels++;
			sockets.handleUpgrade(req, socket, head, (ws) => inner.emit("connection", createWebSocketStream(ws)));
		});
		await new Promise<void>((resolve) => secureUpstream?.listen(0, "127.0.0.1", resolve));
		state.port = (secureUpstream.address() as AddressInfo).port;
		return state;
	}

	it("carries requests inside one WebSocket, proving the host before the credential", async () => {
		const host = await startSecureUpstream(true);
		proxyFixture.proxy = await startRemoteProxy({ hostId: "h_workbox", label: "workbox", url: `https://127.0.0.1:${host.port}`, password: "pw" });
		const responses = await Promise.all(Array.from({ length: 20 }, (_, i) => fetch(`${proxyFixture.proxy!.base}/api/v1/projects?i=${i}`).then((res) => res.json())));
		expect(responses.every((body) => body.proto === "2.0")).toBe(true);
		expect(host.tunnels).toBe(1);
		// The only direct request is the unauthenticated identity probe that precedes the upgrade.
		expect(host.direct.map((line) => line.split(" ")[1])).toEqual(["/api/v1/identity"]);
		expect(host.tunneled[0]).toMatchObject({ url: "/api/v1/identity", auth: undefined });
		expect(host.tunneled.slice(1).every((entry) => entry.auth === "Bearer pw")).toBe(true);
		expect(host.tunneled).toHaveLength(21);
	});

	it("falls back to plain HTTP/2 when the host has no tunnel", async () => {
		const host = await startSecureUpstream(false);
		proxyFixture.proxy = await startRemoteProxy({ hostId: "h_workbox", label: "workbox", url: `https://127.0.0.1:${host.port}`, password: "pw" });
		const body = await (await fetch(`${proxyFixture.proxy.base}/api/v1/projects`)).json();
		expect(body.proto).toBe("2.0");
		expect(host.tunnels).toBe(0);
		expect(host.direct.at(-1)).toBe("2.0 /api/v1/projects");
	});

	it("keeps a host's path prefix to its reverse proxy and drops it inside the tunnel", async () => {
		const host = await startSecureUpstream(true, "/tallpine");
		proxyFixture.proxy = await startRemoteProxy({ hostId: "h_workbox", label: "workbox", url: `https://127.0.0.1:${host.port}/tallpine`, password: "pw" });
		expect(await (await fetch(`${proxyFixture.proxy.base}/api/v1/projects`)).json()).toEqual({ proto: "2.0" });
		expect(host.tunnels).toBe(1);
		expect(host.direct.map((line) => line.split(" ")[1])).toEqual(["/tallpine/api/v1/identity"]);
		expect(host.tunneled.map((entry) => entry.url)).toEqual(["/api/v1/identity", "/api/v1/projects"]);
	});

	it("keeps a host's path prefix over plain HTTP/2 to its reverse proxy", async () => {
		const host = await startSecureUpstream(false, "/tallpine");
		proxyFixture.proxy = await startRemoteProxy({ hostId: "h_workbox", label: "workbox", url: `https://127.0.0.1:${host.port}/tallpine`, password: "pw" });
		expect(await (await fetch(`${proxyFixture.proxy.base}/api/v1/projects`)).json()).toEqual({ proto: "2.0" });
		expect(host.direct.at(-1)).toBe("2.0 /tallpine/api/v1/projects");
	});
});
