/**
 * Test support: an ApiClient over an in-memory transport that records each
 * request and answers from a handler. Used by the domain module tests on both
 * apps; never by production code.
 */

import { createApiClient, type ApiClient } from "./api-client";
import { createHttpTransport } from "./transport";

export type FakeCall = { method: string; path: string; query: Record<string, string>; headers: Headers; body: unknown };

export function fakeClient(answer: (call: FakeCall) => Response | Promise<Response> = () => Response.json({})): {
	client: ApiClient;
	calls: FakeCall[];
} {
	const calls: FakeCall[] = [];
	const client = createApiClient({
		baseUrl: "http://daemon.test",
		fetch: async (request) => {
			const url = new URL(request.url);
			const text = request.method === "GET" ? "" : await request.text();
			const call: FakeCall = {
				method: request.method,
				path: url.pathname,
				query: Object.fromEntries(url.searchParams),
				headers: request.headers,
				body: text ? JSON.parse(text) : undefined,
			};
			calls.push(call);
			return answer(call);
		},
	});
	return { client, calls };
}

/** A daemon error envelope as the backend's apierr writes it. */
export function errorResponse(status: number, code: string, message: string): Response {
	return Response.json({ error: code.toLowerCase(), code, message, requestId: "req-1" }, { status });
}

/**
 * The same, over createHttpTransport (the transport mobile uses), which throws
 * ApiError for an error status instead of answering it.
 */
export function fakeHttpClient(answer: (call: FakeCall) => Response | Promise<Response> = () => Response.json({})): {
	client: ApiClient;
	calls: FakeCall[];
} {
	const calls: FakeCall[] = [];
	const client = createApiClient(
		createHttpTransport({
			baseUrl: "https://daemon.test",
			fetch: async (url, init) => {
				const parsed = new URL(url);
				const text = typeof init.body === "string" ? init.body : "";
				const call: FakeCall = {
					method: init.method ?? "GET",
					path: parsed.pathname,
					query: Object.fromEntries(parsed.searchParams),
					headers: new Headers(init.headers),
					body: text ? JSON.parse(text) : undefined,
				};
				calls.push(call);
				return answer(call);
			},
		}),
	);
	return { client, calls };
}
