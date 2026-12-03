/**
 * The typed daemon API client both apps use: openapi-fetch typed by the
 * generated schema, sending through a Transport. Domain modules in this folder
 * take an ApiClient, so the same call works against any daemon a client is
 * bound to (desktop's local and remote hosts, the phone's paired host).
 */

import createClient, { type Client } from "openapi-fetch";
import type { paths } from "../api/schema";
import type { Transport } from "./transport";

export type ApiClient = Client<paths>;

type JsonContent<T> = T extends { content: { "application/json": infer B } } ? B : never;

/** The JSON request body of one operation, straight from the generated schema. */
export type JsonBody<P extends keyof paths, M extends keyof paths[P]> = paths[P][M] extends { requestBody?: infer R }
	? JsonContent<NonNullable<R>>
	: never;

/** The JSON body of one operation's success response (200, 201 or 202). */
export type JsonResult<P extends keyof paths, M extends keyof paths[P]> = paths[P][M] extends { responses: infer R }
	? R extends { 200: infer OK }
		? JsonContent<OK>
		: R extends { 201: infer Created }
			? JsonContent<Created>
			: R extends { 202: infer Accepted }
				? JsonContent<Accepted>
				: never
	: never;

const HTTP_METHODS = ["GET", "PUT", "POST", "DELETE", "OPTIONS", "HEAD", "PATCH", "TRACE"] as const;
type Init = { baseUrl?: string } | undefined;

export function createApiClient(transport: Transport): ApiClient {
	const client = createClient<paths>({ baseUrl: transport.baseUrl, fetch: transport.fetch });
	const resolve = transport.resolveBaseUrl;
	if (!resolve) return client;
	// Build each request against the daemon's current address, so the transport
	// gets a request it can send as is. A caller's explicit baseUrl wins.
	const withBase = (init: Init): Init => {
		const current = init?.baseUrl ? null : resolve();
		return current ? { ...init, baseUrl: current } : init;
	};
	// The client's methods are generic over every path; this untyped view only
	// forwards their arguments, so callers keep the client's own signatures.
	const methods = client as unknown as Record<(typeof HTTP_METHODS)[number], (url: unknown, init?: Init) => unknown> & {
		request: (method: unknown, url: unknown, init?: Init) => unknown;
	};
	for (const method of HTTP_METHODS) {
		const send = methods[method];
		methods[method] = (url, init) => send(url, withBase(init));
	}
	const request = methods.request;
	methods.request = (method, url, init) => request(method, url, withBase(init));
	return client;
}
