import { afterEach, beforeEach, vi } from "vitest";
import { createServer, type ClientRequest, type IncomingMessage, type RequestOptions, type Server } from "node:http";
import { request as httpsRequest } from "node:https";
import { type AddressInfo } from "node:net";
import { type ConnectionOptions } from "node:tls";
import { previewCertificate } from "./preview-certificate";
import { type ActiveProxy } from "./remote-proxy/common";

// App previews are HTTPS. Trust exactly the proxy's preview certificate; its
// "*.localhost" name is a TLD wildcard Node won't match, which Electron's
// verify proc accepts by certificate instead (preview-certificate.ts).
export const trustPreview = (preview: URL): ConnectionOptions => ({
	servername: preview.hostname,
	ca: previewCertificate().cert,
	checkServerIdentity: () => undefined,
});

export function previewRequest(preview: URL, options: RequestOptions, onResponse: (res: IncomingMessage) => void): ClientRequest {
	return httpsRequest({
		hostname: "127.0.0.1",
		port: Number(preview.port),
		...trustPreview(preview),
		...options,
		headers: { Host: preview.host, ...options.headers },
	}, onResponse);
}

export type Seen = {
	url: string;
	auth: string | undefined;
	expectedHost: string | undefined;
	origin: string | undefined;
	appAuth: string | undefined;
	appOrigin: string | undefined;
	body: string;
};

// One shared holder so every remote-proxy.*.test.ts file can assign the
// per-test upstream and proxy that the hooks below reset.
export const proxyFixture: {
	upstream: Server | undefined;
	proxy: ActiveProxy | undefined;
	// Lifecycle logging is the point of these spies, not a side effect to silence:
	// every assertion below reads them, and swallowing the output keeps the suite
	// readable while the proxy narrates itself.
	logged: string[];
	warned: string[];
} = { upstream: undefined, proxy: undefined, logged: [], warned: [] };

beforeEach(() => {
	proxyFixture.logged = [];
	proxyFixture.warned = [];
	vi.spyOn(console, "log").mockImplementation((message: unknown) => {
		proxyFixture.logged.push(String(message));
	});
	vi.spyOn(console, "warn").mockImplementation((message: unknown) => {
		proxyFixture.warned.push(String(message));
	});
});

afterEach(async () => {
	vi.restoreAllMocks();
	await proxyFixture.proxy?.close();
	proxyFixture.upstream?.closeAllConnections();
	await new Promise<void>((resolve) => (proxyFixture.upstream ? proxyFixture.upstream.close(() => resolve()) : resolve()));
	proxyFixture.upstream = undefined;
	proxyFixture.proxy = undefined;
});

export async function startUpstream(
	handler: (req: IncomingMessage, seen: Seen[]) => { status: number; body: string; headers?: Record<string, string> },
): Promise<{ port: number; seen: Seen[] }> {
	const seen: Seen[] = [];
	proxyFixture.upstream = createServer((req, res) => {
		let body = "";
		req.on("data", (chunk) => (body += chunk));
		req.on("end", () => {
			seen.push({
				url: req.url ?? "",
				auth: req.headers.authorization,
				expectedHost: req.headers["x-ao-expected-host-id"] as string | undefined,
				origin: req.headers.origin,
				appAuth: req.headers["x-ao-preview-app-authorization"] as string | undefined,
				appOrigin: req.headers["x-ao-preview-app-origin"] as string | undefined,
				body,
			});
			const out = handler(req, seen);
			res.writeHead(out.status, { "content-type": "application/json", ...out.headers });
			res.end(out.body);
		});
	});
	await new Promise<void>((resolve) => proxyFixture.upstream?.listen(0, "127.0.0.1", resolve));
	return { port: (proxyFixture.upstream.address() as AddressInfo).port, seen };
}
