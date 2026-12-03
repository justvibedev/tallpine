import { previewRequest, proxyFixture, startUpstream, trustPreview } from "./remote-proxy-test-helpers";
import { describe, expect, it, vi } from "vitest";
import { createServer, request as httpRequest, type IncomingMessage } from "node:http";
import { connect as netConnect, type AddressInfo } from "node:net";
import { connect as tlsConnect } from "node:tls";
import * as agentViewer from "./agent-viewer";
import { startRemoteProxy } from "./remote-proxy/proxy";

describe("startRemoteProxy", () => {
	it("allows only no-Origin GET/HEAD render documents through the control proxy", async () => {
		const { port, seen } = await startUpstream(() => ({ status: 200, body: "<p>render</p>" }));
		proxyFixture.proxy = await startRemoteProxy({ label: "box", url: `http://127.0.0.1:${port}`, password: "pw" });
		for (const method of ["GET", "HEAD"]) {
			const response = await fetch(`${proxyFixture.proxy.base}/api/v1/sessions/s1/renders/r1?source=1`, { method, headers: { "sec-fetch-site": "cross-site" } });
			expect(response.status).toBe(200);
		}
		for (const [method, route, origin] of [
			["POST", "renders/r1", ""], ["GET", "renders/check", ""], ["GET", "renders/r1/artifact", ""],
			["GET", "workspace/file/blob", ""], ["GET", "renders/r1", "null"], ["GET", "renders/r1", "http://evil.localhost"],
		]) {
			const response = await fetch(`${proxyFixture.proxy.base}/api/v1/sessions/s1/${route}`, { method, headers: { "sec-fetch-site": "cross-site", ...(origin ? { Origin: origin } : {}) } });
			expect(response.status).toBe(403);
		}
		expect(seen).toHaveLength(2);
	});

	it("rejects hostile browser REST and preflights before injecting upstream credentials", async () => {
		const { port, seen } = await startUpstream(() => ({ status: 200, body: "{}" }));
		proxyFixture.proxy = await startRemoteProxy({ label: "box", url: `http://127.0.0.1:${port}`, password: "pw" });
		for (const origin of ["http://ao-preview-attacker.localhost:3101", "http://localhost", "null", "http://evil.example"]) {
			for (const method of ["POST", "OPTIONS"]) {
				const response = await fetch(`${proxyFixture.proxy.base}/api/v1/shell-terminals`, { method, headers: { Origin: origin, "content-type": "text/plain" } });
				expect(response.status).toBe(403);
			}
		}
		const noOrigin = await fetch(`${proxyFixture.proxy.base}/api/v1/shell-terminals`, { method: "POST", headers: { "sec-fetch-site": "cross-site" } });
		expect(noOrigin.status).toBe(403);
		expect(seen).toHaveLength(0);
		const trusted = await fetch(`${proxyFixture.proxy.base}/api/v1/shell-terminals`, { method: "POST", headers: { Origin: "app://renderer", "sec-fetch-site": "cross-site" } });
		expect(trusted.status).toBe(200);
		expect(seen).toHaveLength(1);
		expect(seen[0].auth).toBe("Bearer pw");
		expect(seen[0].origin).toBeUndefined();
	});

	it("refuses hostile mux upgrades without opening an upstream socket", async () => {
		const { port, seen } = await startUpstream(() => ({ status: 200, body: "{}" }));
		const upgrades = vi.fn();
		proxyFixture.upstream!.on("upgrade", (req, socket) => { upgrades(req.url); socket.destroy(); });
		proxyFixture.proxy = await startRemoteProxy({ label: "box", url: `http://127.0.0.1:${port}`, password: "pw" });
		const target = new URL(proxyFixture.proxy.base);
		const staticPreview = new URL(proxyFixture.proxy.previewUrl("tallpine-1", `http://ao-preview.orqwy3dqnfxgkljr.localhost:${port}/index.html`));
		for (const [destination, origin] of [[target, "http://ao-preview-attacker.localhost:3101"], [target, "null"], [staticPreview, staticPreview.origin]] as const) {
			await new Promise<void>((resolve, reject) => {
				const onConnect = () => {
					socket.write(`GET ${target.pathname}/mux HTTP/1.1\r\nHost: ${destination.host}\r\nOrigin: ${origin}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGVzdA==\r\nSec-WebSocket-Version: 13\r\n\r\n`);
				};
				const socket = destination.protocol === "https:"
					? tlsConnect({ host: "127.0.0.1", port: Number(destination.port), ...trustPreview(destination) }, onConnect)
					: netConnect(Number(destination.port), "127.0.0.1", onConnect);
				socket.setTimeout(2000, () => { socket.destroy(); reject(new Error("upgrade did not close")); });
				socket.on("error", reject);
				socket.on("close", () => resolve());
			});
		}
		expect(upgrades).not.toHaveBeenCalled();
		expect(seen).toHaveLength(0);
	});

	it("removes only the host's final API sandbox on isolated preview origins", async () => {
		const sandbox = "sandbox allow-scripts allow-forms";
		const appPolicy = "default-src 'self'; sandbox allow-scripts";
		const { port } = await startUpstream(() => ({ status: 200, body: "<main>preview</main>", headers: {
			"content-type": "text/html", "content-security-policy": `${appPolicy}, ${sandbox}`, "x-ao-preview-api-sandbox": "1",
		} }));
		proxyFixture.proxy = await startRemoteProxy({ label: "box", url: `http://127.0.0.1:${port}`, password: "pw" });
		const preview = new URL(proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5173/"));
		const headers = await new Promise<IncomingMessage["headers"]>((resolve, reject) => {
			previewRequest(preview, { path: "/", method: "GET" }, (res) => { res.resume(); resolve(res.headers); }).on("error", reject).end();
		});
		expect(headers["content-security-policy"]).toBe(appPolicy);
		expect(headers["x-ao-preview-api-sandbox"]).toBeUndefined();
		const legacy = await fetch(`${proxyFixture.proxy.base}/api/v1/sessions/tallpine-1/preview/files/index.html`);
		expect(legacy.headers.get("content-security-policy")).toBe(`${appPolicy}, ${sandbox}`);
	});

	it("recognizes the daemon's capability-bearing preview hosts as the session's own", async () => {
		const { port } = await startUpstream(() => ({ status: 200, body: "artifact" }));
		proxyFixture.proxy = await startRemoteProxy({ label: "box", url: `http://127.0.0.1:${port}/tallpine`, password: "pw" });
		const capability = "k-0123456789abcdef0123456789abcdef";
		const artifact = proxyFixture.proxy.previewUrl("tallpine-1", `http://ao-preview-artifact.orqwy3dqnfxgkljr.${capability}.localhost:${port}/docs/report.md`);
		expect(new URL(artifact).hostname).toMatch(/^ao-preview-[0-9a-f]{32}\.localhost$/);
		const staticPage = proxyFixture.proxy.previewUrl("tallpine-1", `http://ao-preview.orqwy3dqnfxgkljr.${capability}.localhost:${port}/index.html`);
		expect(new URL(staticPage).hostname).toMatch(/^ao-preview-[0-9a-f]{32}\.localhost$/);
		expect(() => proxyFixture.proxy!.previewUrl("tallpine-2", `http://ao-preview.orqwy3dqnfxgkljr.${capability}.localhost:${port}/index.html`)).toThrow("does not belong");
	});

	it("serves authenticated artifact files and sibling assets without replacing an app preview", async () => {
		const { port, seen } = await startUpstream(() => ({ status: 200, body: "artifact", headers: { "set-cookie": "secret=1" } }));
		proxyFixture.proxy = await startRemoteProxy({ label: "box", url: `http://127.0.0.1:${port}/tallpine`, password: "pw" });
		const app = proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5173/");
		const source = `http://ao-preview-artifact.orqwy3dqnfxgkljr.localhost:${port}/docs/report.md?raw=true`;
		const raw = proxyFixture.proxy.previewUrl("tallpine-1", source);
		const html = proxyFixture.proxy.previewUrl("tallpine-1", source.replace("report.md?raw=true", "index.html"));
		expect(new URL(html).host).toBe(new URL(raw).host);
		expect(proxyFixture.proxy.previewUrl("tallpine-1", source)).toBe(raw);
		expect(proxyFixture.proxy.resolvePreviewUrl("tallpine-1", raw)).toBe(source);
		expect(proxyFixture.proxy.resolvePreviewUrl("tallpine-2", raw)).toBe("");
		const request = async (url: string, method = "GET") => {
			const target = new URL(url);
			return new Promise<number>((resolve, reject) => {
				const req = httpRequest({ hostname: "127.0.0.1", port: Number(new URL(proxyFixture.proxy!.base).port), path: target.pathname + target.search, method, headers: { Host: target.host } }, (res) => {
					expect(res.headers["set-cookie"]).toBeUndefined();
					res.resume();
					res.on("end", () => resolve(res.statusCode ?? 0));
				});
				req.on("error", reject);
				req.end();
			});
		};
		expect(await request(raw)).toBe(200);
		expect(await request(html)).toBe(200);
		expect(await request(new URL("chart.png", raw).href)).toBe(200);
		expect(await request(new URL("/assets/chart.png", raw).href)).toBe(200);
		expect(await request(raw, "POST")).toBe(404);
		expect(seen.map((entry) => entry.url)).toEqual([
			"/tallpine/api/v1/sessions/tallpine-1/preview/files/docs/report.md?raw=true&source=artifact",
			"/tallpine/api/v1/sessions/tallpine-1/preview/files/docs/index.html?source=artifact",
			"/tallpine/api/v1/sessions/tallpine-1/preview/files/docs/chart.png?source=artifact",
			"/tallpine/api/v1/sessions/tallpine-1/preview/files/assets/chart.png?source=artifact",
		]);
		expect(seen.every((entry) => entry.auth === "Bearer pw" && !entry.appAuth)).toBe(true);
		// Clearing Browser's app preview does not invalidate raw artifact reads.
		expect(proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5173/")).toBe(app);
		proxyFixture.proxy.previewUrl("tallpine-1", "");
		expect(await request(raw)).toBe(200);
	});

	it("keeps an app preview's origin across restarts with the same preview port", async () => {
		// Port contention permits a different origin; isolate stable-port URL mapping.
		vi.spyOn(agentViewer, "listenOnStablePort").mockResolvedValue(44000);
		const { port } = await startUpstream(() => ({ status: 200, body: "{}" }));
		const entry = { label: "box", url: `http://127.0.0.1:${port}/tallpine`, password: "pw" };
		proxyFixture.proxy = await startRemoteProxy(entry);
		const first = new URL(proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5173/"));
		// A restarted dev server comes back on another port: same origin, so cookies and storage survive.
		expect(new URL(proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5174/")).origin).toBe(first.origin);
		expect(new URL(proxyFixture.proxy.previewUrl("tallpine-2", "http://localhost:5173/")).hostname).not.toBe(first.hostname);
		await proxyFixture.proxy.close();
		proxyFixture.proxy = await startRemoteProxy(entry);
		expect(new URL(proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5173/")).origin).toBe(first.origin);
		await proxyFixture.proxy.close();
		// Without the host's password the origin cannot be guessed.
		proxyFixture.proxy = await startRemoteProxy({ ...entry, password: "other" });
		expect(new URL(proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5173/")).hostname).not.toBe(first.hostname);
	});

	it("scopes a stable static preview origin to one session and serves root assets", async () => {
		const { port, seen } = await startUpstream((request) => ({
			status: request.url === "/api/v1/projects" ? 200 : 200,
			body: request.url === "/api/v1/projects" ? "SECRET API" : "preview file",
		}));
		proxyFixture.proxy = await startRemoteProxy({ label: "workbox", url: `http://127.0.0.1:${port}`, password: "pw" });
		const source = `http://ao-preview.orqwy3dqnfxgkljr.localhost:${port}/dist/index.html`;
		const preview = proxyFixture.proxy.previewUrl("tallpine-1", source);
		expect(proxyFixture.proxy.resolvePreviewUrl("tallpine-1", new URL("/design?x=1#note", preview).href)).toBe(`http://ao-preview.orqwy3dqnfxgkljr.localhost:${port}/design?x=1#note`);
		expect(proxyFixture.proxy.resolvePreviewUrl("tallpine-2", preview)).toBe("");
		expect(proxyFixture.proxy.resolvePreviewUrl("tallpine-1", "https://example.com/design")).toBe("https://example.com/design");
		const shorthand = proxyFixture.proxy.previewUrl("tallpine-3", "localhost:5173/");
		expect(proxyFixture.proxy.resolvePreviewUrl("tallpine-3", new URL("/details", shorthand).href)).toBe("http://localhost:5173/details");
		expect(proxyFixture.proxy.previewUrl("tallpine-1", source)).toBe(preview);
		expect(new URL(preview).hostname).not.toBe(new URL(proxyFixture.proxy.base).hostname);
		expect(preview).not.toContain(new URL(proxyFixture.proxy.base).pathname.slice(1));
		const request = async (url: string): Promise<{ status: number; body: string }> => {
			const target = new URL(url);
			return new Promise((resolve, reject) => {
				const req = httpRequest({ hostname: "127.0.0.1", port: Number(new URL(proxyFixture.proxy!.base).port), path: target.pathname + target.search, headers: { Host: target.host } }, (res) => {
					let body = "";
					res.on("data", (chunk) => { body += chunk.toString(); });
					res.on("end", () => resolve({ status: res.statusCode ?? 0, body }));
				});
				req.on("error", reject);
				req.end();
			});
		};
		const asset = await request(new URL("/assets/app.css", preview).href);
		expect(asset.body).toBe("preview file");
		expect(seen.at(-1)?.url).toBe("/api/v1/sessions/tallpine-1/preview/files/dist/assets/app.css");
		const attemptedAPI = await request(new URL("/api/v1/projects", preview).href);
		expect(attemptedAPI.body).toBe("preview file");
		expect(seen.at(-1)?.url).toBe("/api/v1/sessions/tallpine-1/preview/files/dist/api/v1/projects");
		expect(() => proxyFixture.proxy!.previewUrl("tallpine-2", source)).toThrow(/unsupported|preview/i);
		expect(new URL(proxyFixture.proxy.previewUrl("tallpine-2", "http://127.0.0.2:5173/")).hostname).toMatch(/^ao-preview-[0-9a-f]{32}\.localhost$/);
		expect(new URL(proxyFixture.proxy.previewUrl("tallpine-2", "http://[::ffff:127.0.0.1]:5173/")).hostname).toMatch(/^ao-preview-[0-9a-f]{32}\.localhost$/);
		expect(new URL(proxyFixture.proxy.previewUrl("tallpine-2", "http://localhost.:5173/")).hostname).toMatch(/^ao-preview-[0-9a-f]{32}\.localhost$/);
		const changed = proxyFixture.proxy.previewUrl("tallpine-1", `http://localhost:5173/`);
		expect(changed).not.toBe(preview);
		expect(proxyFixture.proxy.resolvePreviewUrl("tallpine-1", preview)).toBe("");
		expect((await request(preview)).status).toBe(404);
		expect(proxyFixture.proxy.previewUrl("tallpine-1", "https://example.com/")).toBe("https://example.com/");
		expect((await request(changed)).status).toBe(404);
		const clearing = proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5173/");
		expect(proxyFixture.proxy.previewUrl("tallpine-1", "")).toBe("");
		expect((await request(clearing)).status).toBe(404);
	});

	it("relays app Authorization and same-origin intent only on preview requests", async () => {
		const { port, seen } = await startUpstream(() => ({ status: 200, body: "ok" }));
		proxyFixture.proxy = await startRemoteProxy({ label: "workbox", url: `http://127.0.0.1:${port}`, password: "host-password" });
		const preview = new URL(proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5173/"));
		const post = (origin?: string, authorization?: string) => new Promise<number>((resolve, reject) => {
			const req = previewRequest(preview, {
				path: "/submit", method: "POST",
				headers: {
					...(origin ? { Origin: origin } : {}), ...(authorization ? { Authorization: authorization } : {}),
					"X-Tallpine-Preview-App-Authorization": "forged", "X-Tallpine-Preview-App-Origin": "forged",
				},
			}, (res) => { res.resume(); res.on("end", () => resolve(res.statusCode ?? 0)); });
			req.on("error", reject);
			req.end("data");
		});
		expect(await post(preview.origin, "Basic app-token")).toBe(200);
		expect(seen.at(-1)).toMatchObject({
			url: "/api/v1/sessions/tallpine-1/preview/app/submit", auth: "Bearer host-password", origin: undefined,
			appAuth: "Basic app-token", appOrigin: preview.origin, body: "data",
		});
		expect(await post()).toBe(200);
		expect(seen.at(-1)).toMatchObject({ appAuth: undefined, appOrigin: undefined });
		expect(await post("http://evil.example")).toBe(403);
		expect(seen).toHaveLength(2);
	});

	it("does not log preview paths or query secrets on connection failure", async () => {
		const { port } = await startUpstream(() => ({ status: 200, body: '{"hostId":"wrong","apiVersion":1}' }));
		proxyFixture.proxy = await startRemoteProxy({ hostId: "expected", label: "workbox", url: `http://127.0.0.1:${port}`, password: "pw" });
		const preview = new URL(proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5173/reset/path-secret?code=query-secret"));
		const status = await new Promise<number>((resolve, reject) => {
			const req = previewRequest(preview, { path: preview.pathname + preview.search }, (res) => {
				res.resume();
				res.on("end", () => resolve(res.statusCode ?? 0));
			});
			req.on("error", reject);
			req.end();
		});
		expect(status).toBe(502);
		expect(proxyFixture.warned.join("\n")).toContain("preview/app");
		expect(proxyFixture.warned.join("\n")).not.toMatch(/path-secret|query-secret/);
	});

	it("shows managed-server guidance only for Tallpine's own preview conflict", async () => {
		let managed = false;
		const { port } = await startUpstream(() => ({
			status: 409, body: managed ? '{"code":"PREVIEW_MANAGED_REQUIRED"}' : "app conflict",
			headers: managed ? { "x-ao-preview-managed-required": "1" } : undefined,
		}));
		proxyFixture.proxy = await startRemoteProxy({ label: "workbox", url: `http://127.0.0.1:${port}`, password: "pw" });
		const preview = new URL(proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5173/"));
		const request = () => new Promise<string>((resolve, reject) => {
			const req = previewRequest(preview, { path: "/" }, (res) => {
				let body = "";
				res.on("data", (chunk) => { body += chunk.toString(); });
				res.on("end", () => resolve(body));
			});
			req.on("error", reject);
			req.end();
		});
		expect(await request()).toBe("app conflict");
		managed = true;
		expect(await request()).toContain("tallpine preview start");
	});

	it("forwards a managed preview websocket on its preview-only origin", async () => {
		proxyFixture.upstream = createServer((_request, response) => response.end("ok"));
		let upgradePath = "";
		let upgradeAuth = "";
		let upgradeAppAuth = "";
		let upgradeAppOrigin = "";
		proxyFixture.upstream.on("upgrade", (request, socket) => {
			upgradePath = request.url ?? "";
			upgradeAuth = String(request.headers.authorization ?? "");
			upgradeAppAuth = String(request.headers["x-ao-preview-app-authorization"] ?? "");
			upgradeAppOrigin = String(request.headers["x-ao-preview-app-origin"] ?? "");
			socket.write("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n");
			socket.end();
		});
		await new Promise<void>((resolve) => proxyFixture.upstream?.listen(0, "127.0.0.1", resolve));
		const port = (proxyFixture.upstream.address() as AddressInfo).port;
		proxyFixture.proxy = await startRemoteProxy({ label: "workbox", url: `http://127.0.0.1:${port}`, password: "pw" });
		const preview = new URL(proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5173/"));
		const socket = tlsConnect({ host: "127.0.0.1", port: Number(preview.port), ...trustPreview(preview) });
		const reply = await new Promise<string>((resolve, reject) => {
			let data = "";
			socket.on("error", reject);
			socket.on("data", (chunk) => {
				data += chunk.toString();
				if (data.includes("\r\n\r\n")) resolve(data);
			});
			socket.on("secureConnect", () => socket.write(`GET /socket HTTP/1.1\r\nHost: ${preview.host}\r\nOrigin: ${preview.origin}\r\nAuthorization: Basic app-token\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGVzdA==\r\nSec-WebSocket-Version: 13\r\n\r\n`));
		});
		socket.destroy();
		expect(reply).toContain("101 Switching Protocols");
		expect(upgradePath).toBe("/api/v1/sessions/tallpine-1/preview/app/socket");
		expect(upgradeAuth).toBe("Bearer pw");
		expect(upgradeAppAuth).toBe("Basic app-token");
		expect(upgradeAppOrigin).toBe(preview.origin);
	});
	it("serves a session's agent browser on its own origin through the daemon's agent-browser route", async () => {
		const { port, seen } = await startUpstream(() => ({ status: 200, body: "ok" }));
		proxyFixture.proxy = await startRemoteProxy({ label: "workbox", url: `http://127.0.0.1:${port}`, password: "host-password" });
		const agent = new URL(await proxyFixture.proxy.agentBrowserUrl("tallpine-1"));
		expect(agent.hostname).toMatch(/^ao-preview-[0-9a-f]{32}\.localhost$/);
		expect(`${agent.pathname}${agent.search}`).toBe("/v/cdp?embed=1&sq=70&ss=1");
		expect(proxyFixture.proxy.isAgentBrowserUrl(agent.href)).toBe(true);
		expect(proxyFixture.proxy.isAgentBrowserUrl(proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5173/v/cdp"))).toBe(false);
		expect(seen.at(-1)).toMatchObject({ url: "/api/v1/sessions/tallpine-1/agent-browser/stats", auth: "Bearer host-password" });
		// Never the app's origin, and the same one again for the same session.
		expect(agent.origin).not.toBe(new URL(proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5173/")).origin);
		expect(new URL(await proxyFixture.proxy.agentBrowserUrl("tallpine-1")).origin).toBe(agent.origin);
		const send = (method: string, path: string, origin?: string) => new Promise<number>((resolve, reject) => {
			const req = previewRequest(agent, { path, method, headers: origin ? { Origin: origin } : {} }, (res) => { res.resume(); res.on("end", () => resolve(res.statusCode ?? 0)); });
			req.on("error", reject);
			req.end(method === "POST" ? "file-bytes" : undefined);
		});
		expect(await send("GET", "/v/cdp?sq=70")).toBe(200);
		expect(seen.at(-1)).toMatchObject({ url: "/api/v1/sessions/tallpine-1/agent-browser/v/cdp?sq=70", auth: "Bearer host-password" });
		expect(await send("POST", "/upload?dir=abc&name=a.txt", agent.origin)).toBe(200);
		expect(seen.at(-1)).toMatchObject({ url: "/api/v1/sessions/tallpine-1/agent-browser/upload?dir=abc&name=a.txt", body: "file-bytes" });
		const count = seen.length;
		expect(await send("POST", "/upload", "http://evil.example")).toBe(403);
		expect(seen).toHaveLength(count);
	});

	it("opens an app preview outside Tallpine over plain http, but never the agent viewer", async () => {
		const { port, seen } = await startUpstream(() => ({ status: 200, body: "ok" }));
		proxyFixture.proxy = await startRemoteProxy({ label: "workbox", url: `http://127.0.0.1:${port}`, password: "pw" });
		const plainPort = Number(new URL(proxyFixture.proxy.base).port);
		const get = (url: string, to = Number(new URL(url).port)) => new Promise<number>((resolve, reject) => {
			const target = new URL(url);
			const req = httpRequest({ hostname: "127.0.0.1", port: to, path: target.pathname + target.search, headers: { Host: target.host } }, (res) => {
				res.resume();
				res.on("end", () => resolve(res.statusCode ?? 0));
			});
			req.on("error", reject);
			req.end();
		});
		const preview = new URL(proxyFixture.proxy.previewUrl("tallpine-1", "http://localhost:5173/"));
		// Same host, path, query and hash, on the plain server: no certificate for the system browser to refuse.
		const external = proxyFixture.proxy.externalUrl(`${preview.origin}/dash?x=1#top`);
		expect(external).toBe(`http://${preview.hostname}:${plainPort}/dash?x=1#top`);
		expect(proxyFixture.proxy.externalUrl(external)).toBe(external);
		expect(await get(external)).toBe(200);
		expect(seen.at(-1)).toMatchObject({ url: "/api/v1/sessions/tallpine-1/preview/app/dash?x=1", auth: "Bearer pw" });
		expect(proxyFixture.proxy.externalUrl("https://github.com/x")).toBe("https://github.com/x");
		// The agent viewer is the Browser panel's alone, whatever port its Host names.
		const agent = await proxyFixture.proxy.agentBrowserUrl("tallpine-1");
		expect(proxyFixture.proxy.externalUrl(agent)).toBe(agent);
		const count = seen.length;
		expect(await get(agent, plainPort)).toBe(404);
		expect(await get(`http://${new URL(agent).hostname}:${plainPort}/v/cdp`)).toBe(404);
		expect(seen).toHaveLength(count);
	});

	it("gives no agent browser when the host has none", async () => {
		const { port } = await startUpstream(() => ({ status: 404, body: '{"error":"not found"}' }));
		proxyFixture.proxy = await startRemoteProxy({ label: "workbox", url: `http://127.0.0.1:${port}`, password: "pw" });
		expect(await proxyFixture.proxy.agentBrowserUrl("tallpine-1")).toBe("");
	});

	it("forwards the agent browser's stream socket", async () => {
		proxyFixture.upstream = createServer((_request, response) => response.end("ok"));
		let upgradePath = "";
		let upgradeAuth = "";
		proxyFixture.upstream.on("upgrade", (request, socket) => {
			upgradePath = request.url ?? "";
			upgradeAuth = String(request.headers.authorization ?? "");
			socket.write("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n");
			socket.end();
		});
		await new Promise<void>((resolve) => proxyFixture.upstream?.listen(0, "127.0.0.1", resolve));
		proxyFixture.proxy = await startRemoteProxy({ label: "workbox", url: `http://127.0.0.1:${(proxyFixture.upstream.address() as AddressInfo).port}`, password: "pw" });
		const agent = new URL(await proxyFixture.proxy.agentBrowserUrl("tallpine-1"));
		const socket = tlsConnect({ host: "127.0.0.1", port: Number(agent.port), ...trustPreview(agent) });
		const reply = await new Promise<string>((resolve, reject) => {
			let data = "";
			socket.on("error", reject);
			socket.on("data", (chunk) => {
				data += chunk.toString();
				if (data.includes("\r\n\r\n")) resolve(data);
			});
			socket.on("secureConnect", () => socket.write(`GET /ws/cdp?token=null HTTP/1.1\r\nHost: ${agent.host}\r\nOrigin: ${agent.origin}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGVzdA==\r\nSec-WebSocket-Version: 13\r\n\r\n`));
		});
		socket.destroy();
		expect(reply).toContain("101 Switching Protocols");
		expect(upgradePath).toBe("/api/v1/sessions/tallpine-1/agent-browser/ws/cdp?token=null");
		expect(upgradeAuth).toBe("Bearer pw");
	});

	it("proxies an IPv6 host instead of dialing its URL brackets", async (context) => {
		proxyFixture.upstream = createServer((_request, response) => response.end("ok"));
		try {
			await new Promise<void>((resolve, reject) => {
				proxyFixture.upstream?.once("error", reject);
				proxyFixture.upstream?.listen(0, "::1", resolve);
			});
		} catch (error) {
			if (["EADDRNOTAVAIL", "EAFNOSUPPORT"].includes((error as NodeJS.ErrnoException).code ?? "")) {
				proxyFixture.upstream = undefined;
				context.skip();
			}
			throw error;
		}
		const port = (proxyFixture.upstream.address() as AddressInfo).port;
		proxyFixture.proxy = await startRemoteProxy({ label: "IPv6 box", url: `http://[::1]:${port}`, password: "pw" });
		const response = await fetch(`${proxyFixture.proxy.base}/api/v1/projects`);
		expect(response.status).toBe(200);
		expect(await response.text()).toBe("ok");
	});

	it("allows only the Forge dev renderer origin when configured", async () => {
		const { port } = await startUpstream(() => ({ status: 200, body: "{}" }));
		proxyFixture.proxy = await startRemoteProxy(
			{ label: "workbox", url: `http://127.0.0.1:${port}`, password: "pw" },
			"http://localhost:5173",
		);
		const response = await fetch(`${proxyFixture.proxy.base}/api/v1/projects`, {
			method: "OPTIONS",
			headers: { Origin: "http://localhost:5173" },
		});
		expect(response.headers.get("access-control-allow-origin")).toBe("http://localhost:5173");
		const foreign = await fetch(`${proxyFixture.proxy.base}/api/v1/projects`, {
			method: "OPTIONS",
			headers: { Origin: "http://evil.example" },
		});
		expect(foreign.status).toBe(403);
		expect(foreign.headers.get("access-control-allow-origin")).toBeNull();
	});

	it("serves a verified host with the token stripped", async () => {
		const { port, seen } = await startUpstream((request) => ({
			status: 200,
			body: request.url === "/api/v1/identity"
				? '{"hostId":"h_workbox","apiVersion":1}'
				: '{"ok":true}',
		}));
		proxyFixture.proxy = await startRemoteProxy({ hostId: "h_workbox", label: "workbox", url: `http://127.0.0.1:${port}`, password: "secret" });
		const response = await fetch(`${proxyFixture.proxy.base}/api/v1/projects`, {
			headers: { "X-Tallpine-Expected-Host-ID": "h_spoofed" },
		});
		expect(response.status).toBe(200);
		expect(seen.map(({ url, auth, expectedHost }) => ({ url, auth, expectedHost }))).toEqual([
			{ url: "/api/v1/identity", auth: undefined, expectedHost: undefined },
			{ url: "/api/v1/projects", auth: "Bearer secret", expectedHost: "h_workbox" },
		]);
	});

	it("marks forwarded requests as desktop so the host keeps tallpine:// links", async () => {
		const clients: Array<string | string[] | undefined> = [];
		const { port } = await startUpstream((request) => {
			clients.push(request.headers["x-vo-client"]);
			return { status: 200, body: request.url === "/api/v1/identity" ? '{"hostId":"h_workbox","apiVersion":1}' : '{"ok":true}' };
		});
		proxyFixture.proxy = await startRemoteProxy({ hostId: "h_workbox", label: "workbox", url: `http://127.0.0.1:${port}`, password: "secret" });
		await fetch(`${proxyFixture.proxy.base}/api/v1/projects`, { headers: { "X-VO-Client": "mobile" } });
		expect(clients.at(-1)).toBe("desktop");
	});

	it("rechecks host identity before a later request can send its credential", async () => {
		const { port, seen } = await startUpstream((request) => ({
			status: 200,
			body: request.url === "/api/v1/identity"
				? '{"hostId":"h_replacement","apiVersion":1}'
				: "{}",
		}));
		proxyFixture.proxy = await startRemoteProxy({
			hostId: "h_expected",
			label: "workbox",
			url: `http://127.0.0.1:${port}`,
			password: "secret",
		});
		const response = await fetch(`${proxyFixture.proxy.base}/api/v1/projects?code=secret-code`);
		expect(response.status).toBe(502);
		expect(await response.json()).toEqual({
			error: "remote host identity not verified",
			code: "HOST_IDENTITY_UNVERIFIED",
			message: "remote host identity not verified",
		});
		expect(seen.map((request) => request.url)).toEqual(["/api/v1/identity"]);
		expect(seen[0].auth).toBeUndefined();
		expect(proxyFixture.warned.join("\n")).not.toContain("secret-code");
	});

	it("stops forwarding after a host upgrades to an incompatible API", async () => {
		const { port, seen } = await startUpstream((request) => ({
			status: 200,
			body: request.url === "/api/v1/identity"
				? '{"hostId":"h_workbox","apiVersion":2}'
				: "{}",
		}));
		proxyFixture.proxy = await startRemoteProxy({ hostId: "h_workbox", label: "workbox", url: `http://127.0.0.1:${port}`, password: "secret" });
		const response = await fetch(`${proxyFixture.proxy.base}/api/v1/projects`);
		expect(response.status).toBe(426);
		expect(await response.json()).toMatchObject({ code: "HOST_API_INCOMPATIBLE", message: expect.stringContaining("Update Tallpine") });
		expect(seen.map((request) => request.url)).toEqual(["/api/v1/identity"]);
		expect(seen[0].auth).toBeUndefined();
	});

	it("connects a saved address without an explicit scheme", async () => {
		const { port, seen } = await startUpstream(() => ({ status: 200, body: "{}" }));
		proxyFixture.proxy = await startRemoteProxy({ label: "workbox", url: `127.0.0.1:${port}`, password: "pw" });
		const response = await fetch(`${proxyFixture.proxy.base}/healthz`);
		expect(response.status).toBe(200);
		expect(seen[0].auth).toBe("Bearer pw");
	});

	it("forwards with the token stripped and the credential injected", async () => {
		const { port, seen } = await startUpstream(() => ({
			status: 200,
			body: '{"ok":true}',
		}));
		proxyFixture.proxy = await startRemoteProxy({
			label: "workbox",
			url: `http://127.0.0.1:${port}`,
			password: "pw",
		});

		const res = await fetch(`${proxyFixture.proxy.base}/api/v1/projects`, {
			method: "POST",
			headers: { "content-type": "application/json", origin: "app://renderer" },
			body: '{"path":"/srv/repo"}',
		});

		expect(res.status).toBe(200);
		expect(await res.json()).toEqual({ ok: true });
		expect(seen).toHaveLength(1);
		expect(seen[0].url).toBe("/api/v1/projects"); // token gone
		expect(seen[0].auth).toBe("Bearer pw");
		expect(seen[0].origin).toBeUndefined(); // app://renderer never reaches the daemon
		expect(seen[0].body).toBe('{"path":"/srv/repo"}');
	});

	// The add-host dialog accepts https://, so this is what a Tailscale Serve or
	// reverse-proxy address does today: the upstream is a TLS endpoint and the
	// proxy must not put the connection password on the wire in the clear.
	it("never sends the credential in the clear to an https host", async () => {
		const { port, seen } = await startUpstream(() => ({ status: 200, body: "{}" }));
		proxyFixture.proxy = await startRemoteProxy({
			label: "workbox",
			url: `https://127.0.0.1:${port}`,
			password: "pw",
		});

		// A cleartext listener cannot complete a TLS handshake, so the honest
		// outcome is a failed request — never a plaintext one that succeeds.
		const res = await fetch(`${proxyFixture.proxy.base}/api/v1/projects`);
		expect(res.status).toBe(502);
		expect(await res.json()).toEqual({
			error: "remote daemon unreachable",
			code: "UPSTREAM_UNAVAILABLE",
			message: "remote daemon unreachable",
		});
		expect(seen).toHaveLength(0);
	});

	// A daemon can live behind a reverse proxy at a path. The renderer's base is
	// the loopback proxy's own root, so the upstream prefix is restored here or
	// every credentialled request lands on whatever else that vhost serves.
	it("restores the host's path prefix upstream", async () => {
		const { port, seen } = await startUpstream(() => ({ status: 200, body: "{}" }));
		proxyFixture.proxy = await startRemoteProxy({
			label: "workbox",
			url: `http://127.0.0.1:${port}/tallpine`,
			password: "pw",
		});

		await fetch(`${proxyFixture.proxy.base}/api/v1/projects`);
		expect(seen[0].url).toBe("/tallpine/api/v1/projects");
	});

	it("refuses a request without the token and sends nothing upstream", async () => {
		const { port, seen } = await startUpstream(() => ({
			status: 200,
			body: "{}",
		}));
		proxyFixture.proxy = await startRemoteProxy({
			label: "workbox",
			url: `http://127.0.0.1:${port}`,
			password: "pw",
		});

		const bare = new URL(proxyFixture.proxy.base);
		const res = await fetch(`${bare.origin}/api/v1/projects`);
		expect(res.status).toBe(404);
		expect(seen).toHaveLength(0);
	});

	it("refuses a near-miss token prefix", async () => {
		const { port, seen } = await startUpstream(() => ({
			status: 200,
			body: "{}",
		}));
		proxyFixture.proxy = await startRemoteProxy({
			label: "workbox",
			url: `http://127.0.0.1:${port}`,
			password: "pw",
		});

		// A path that merely starts with the token's characters is not the token:
		// /<token>x/... must not authorize, or the token stops being a boundary.
		const bare = new URL(proxyFixture.proxy.base);
		const res = await fetch(`${bare.origin}${bare.pathname}x/api/v1/projects`);
		expect(res.status).toBe(404);
		expect(seen).toHaveLength(0);
	});

	it("answers CORS preflight itself for the renderer origin", async () => {
		const { port, seen } = await startUpstream(() => ({
			status: 200,
			body: "{}",
		}));
		proxyFixture.proxy = await startRemoteProxy({
			label: "workbox",
			url: `http://127.0.0.1:${port}`,
			password: "pw",
		});

		const res = await fetch(`${proxyFixture.proxy.base}/api/v1/projects`, {
			method: "OPTIONS",
			headers: {
				origin: "app://renderer",
				"access-control-request-method": "POST",
				"access-control-request-headers": "content-type",
				"access-control-request-private-network": "true",
			},
		});
		expect(res.status).toBe(204);
		expect(res.headers.get("access-control-allow-origin")).toBe("app://renderer");
		expect(res.headers.get("access-control-allow-headers")).toMatch(/content-type/i);
		expect(res.headers.get("access-control-allow-private-network")).toBe("true");
		expect(seen).toHaveLength(0); // preflight never leaves the machine
	});

	it("adds the renderer origin to real responses so cross-origin fetch succeeds", async () => {
		const { port } = await startUpstream(() => ({
			status: 400,
			body: '{"error":"bad"}',
		}));
		proxyFixture.proxy = await startRemoteProxy({
			label: "workbox",
			url: `http://127.0.0.1:${port}`,
			password: "pw",
		});

		const res = await fetch(`${proxyFixture.proxy.base}/api/v1/projects`, {
			headers: { origin: "app://renderer" },
		});
		expect(res.status).toBe(400); // errors pass through untouched…
		expect(res.headers.get("access-control-allow-origin")).toBe("app://renderer"); // …but stay readable
	});

	// "The app can't reach my host" had no answer anywhere before this, and the
	// only thing that could make these lines unshippable is a secret in one.
	it("logs its own lifecycle without the token or the password", async () => {
		const { port } = await startUpstream(() => ({ status: 200, body: "{}" }));
		proxyFixture.proxy = await startRemoteProxy({ label: "workbox", url: `http://127.0.0.1:${port}`, password: "hunter2secret" });
		const token = new URL(proxyFixture.proxy.base).pathname.slice(1);

		expect(proxyFixture.logged.some((line) => line.includes("[remote-proxy] started on 127.0.0.1:"))).toBe(true);
		await proxyFixture.proxy.close();
		proxyFixture.proxy = undefined;
		expect(proxyFixture.logged.some((line) => line.includes("[remote-proxy] stopped on 127.0.0.1:"))).toBe(true);

		const everything = [...proxyFixture.logged, ...proxyFixture.warned].join("\n");
		expect(everything).not.toContain("hunter2secret");
		expect(everything).not.toContain(token);
	});

	it("warns which upstream failed when it answers 502, naming no secret", async () => {
		const { port } = await startUpstream(() => ({ status: 200, body: "{}" }));
		await new Promise<void>((resolve) => (proxyFixture.upstream ? proxyFixture.upstream.close(() => resolve()) : resolve()));
		proxyFixture.upstream = undefined;
		proxyFixture.proxy = await startRemoteProxy({ label: "workbox", url: `http://127.0.0.1:${port}`, password: "hunter2secret" });
		const token = new URL(proxyFixture.proxy.base).pathname.slice(1);

		const res = await fetch(`${proxyFixture.proxy.base}/api/v1/projects`);
		expect(res.status).toBe(502);
		const warning = proxyFixture.warned.find((line) => line.includes("answering 502"));
		expect(warning).toContain(`127.0.0.1:${port}`);
		// The post-strip path, which is the useful half; req.url starts with the token.
		expect(warning).toContain("/api/v1/projects");
		expect(warning).not.toContain("hunter2secret");
		expect(warning).not.toContain(token);
	});

	it("binds only to 127.0.0.1, not every interface", async () => {
		const { port } = await startUpstream(() => ({ status: 200, body: "{}" }));
		proxyFixture.proxy = await startRemoteProxy({
			label: "workbox",
			url: `http://127.0.0.1:${port}`,
			password: "pw",
		});
		expect((await fetch(`${proxyFixture.proxy.base}/healthz`)).status).toBe(200);
		expect(proxyFixture.proxy.listeningAddress).toBe("127.0.0.1");
	});
});
