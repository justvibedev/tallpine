import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createApiClient } from "./api-client";
import { ApiError } from "./errors";
import { createHttpTransport, TransportUnreachableError, type HttpTransportOptions } from "./transport";

const fetchMock = vi.fn<(url: string, init: RequestInit) => Promise<Response>>();

function client(options: Partial<HttpTransportOptions> = {}) {
	return createApiClient(createHttpTransport({ baseUrl: "https://host.test:3011", fetch: fetchMock, ...options }));
}

function stalledResponse(status = 200) {
	return new Response(new ReadableStream({ start() {} }), { status });
}

const sentHeaders = (call = 0) => new Headers(fetchMock.mock.calls[call][1].headers);

beforeEach(() => {
	vi.useFakeTimers();
	fetchMock.mockReset();
});
afterEach(() => vi.useRealTimers());

describe("createHttpTransport base URL and headers", () => {
	it("builds requests against the configured base URL", async () => {
		fetchMock.mockResolvedValue(Response.json({ notifications: [] }));
		await client().GET("/api/v1/notifications", { params: { query: { status: "unread" } } });
		expect(fetchMock.mock.calls[0][0]).toBe("https://host.test:3011/api/v1/notifications?status=unread");
	});

	// A body-less POST used to go out with an empty-string body; the daemon and
	// mobile's request tests expect none at all.
	it("sends no body for a request without one, and the JSON body for one with it", async () => {
		fetchMock.mockImplementation(async () => Response.json({}));
		await client().POST("/api/v1/agents/refresh");
		await client().POST("/api/v1/notifications/read-all", { body: { ids: ["n1"] } });
		expect(fetchMock.mock.calls.map(([, init]) => init.body)).toEqual([undefined, JSON.stringify({ ids: ["n1"] })]);
	});

	it("reads a moving base URL before every request", async () => {
		let base = "https://a.test";
		fetchMock.mockImplementation(async () => Response.json({}));
		const api = client({ baseUrl: () => base });
		await api.POST("/api/v1/agents/refresh");
		base = "https://b.test";
		await api.POST("/api/v1/agents/refresh");
		expect(fetchMock.mock.calls.map(([url]) => url)).toEqual([
			"https://a.test/api/v1/agents/refresh",
			"https://b.test/api/v1/agents/refresh",
		]);
	});

	it("sends the auth headers, JSON content type and body; a request's own headers win", async () => {
		fetchMock.mockResolvedValue(Response.json({}));
		await client({ headers: () => ({ Authorization: "Bearer secret", "X-AO-Install-Id": "install-1" }) }).PATCH(
			"/api/v1/sessions/{sessionId}",
			{ params: { path: { sessionId: "s 1" } }, body: { displayName: "Name" }, headers: { "X-AO-Install-Id": "override" } },
		);
		const [url, init] = fetchMock.mock.calls[0];
		expect(url).toBe("https://host.test:3011/api/v1/sessions/s%201");
		expect(init.method).toBe("PATCH");
		expect(init.body).toBe(JSON.stringify({ displayName: "Name" }));
		expect(sentHeaders().get("authorization")).toBe("Bearer secret");
		expect(sentHeaders().get("content-type")).toBe("application/json");
		expect(sentHeaders().get("x-ao-install-id")).toBe("override");
	});

	it("refuses locally when beforeRequest throws, without sending", async () => {
		const refused = new Error("insecure");
		await expect(
			client({
				beforeRequest: () => {
					throw refused;
				},
			}).POST("/api/v1/agents/refresh"),
		).rejects.toBe(refused);
		expect(fetchMock).not.toHaveBeenCalled();
	});
});

describe("createHttpTransport timeout and abort", () => {
	it("bounds a successful response whose body stalls as an unreachable timeout", async () => {
		fetchMock.mockResolvedValue(stalledResponse());
		let failure: unknown;
		void client({ timeoutMs: 100 })
			.GET("/api/v1/agents")
			.catch((error: unknown) => {
				failure = error;
			});
		await vi.advanceTimersByTimeAsync(100);
		expect(failure).toBeInstanceOf(TransportUnreachableError);
		expect(failure).toMatchObject({ kind: "timeout" });
	});

	it("picks the timeout per request and builds the unreachable error with the given factory", async () => {
		fetchMock.mockResolvedValue(stalledResponse());
		const unreachable = vi.fn((kind: string) => Object.assign(new Error(kind), { reason: kind }));
		let failure: unknown;
		void client({ timeoutMs: (request) => (request.url.endsWith("/refresh") ? 500 : 50), unreachable })
			.POST("/api/v1/agents/refresh")
			.catch((error: unknown) => {
				failure = error;
			});
		await vi.advanceTimersByTimeAsync(100);
		expect(failure).toBeUndefined();
		await vi.advanceTimersByTimeAsync(400);
		expect(failure).toMatchObject({ reason: "timeout" });
	});

	it("maps a network failure to unreachable offline", async () => {
		fetchMock.mockRejectedValue(new TypeError("Network request failed"));
		await expect(client().GET("/api/v1/agents")).rejects.toMatchObject({ kind: "offline" });
	});

	it("retains a known auth status even when its error body stalls", async () => {
		fetchMock.mockResolvedValue(stalledResponse(401));
		let failure: unknown;
		void client({ timeoutMs: 100 })
			.GET("/api/v1/agents")
			.catch((error: unknown) => {
				failure = error;
			});
		await vi.advanceTimersByTimeAsync(100);
		expect(failure).toBeInstanceOf(ApiError);
		expect(failure).toMatchObject({ status: 401 });
	});

	it("cancels a pending body read when the caller aborts, as AbortError not unreachable", async () => {
		fetchMock.mockResolvedValue(stalledResponse());
		const controller = new AbortController();
		let failure: unknown;
		void client()
			.GET("/api/v1/agents", { signal: controller.signal })
			.catch((error: unknown) => {
				failure = error;
			});
		await vi.advanceTimersByTimeAsync(1);
		controller.abort();
		await vi.advanceTimersByTimeAsync(1);
		expect(failure).toMatchObject({ name: "AbortError" });
		expect(failure).not.toBeInstanceOf(TransportUnreachableError);
	});

	it("does not send when the caller has already cancelled", async () => {
		const controller = new AbortController();
		controller.abort();
		await expect(client().GET("/api/v1/agents", { signal: controller.signal })).rejects.toMatchObject({ name: "AbortError" });
		expect(fetchMock).not.toHaveBeenCalled();
	});
});

describe("createHttpTransport ApiError mapping (as mobile http.ts)", () => {
	it("keeps the daemon envelope, the status-prefixed message, and clears timers", async () => {
		fetchMock.mockResolvedValue(
			new Response(JSON.stringify({ message: "Denied", code: "unauthorized", requestId: "req-1" }), {
				status: 401,
				statusText: "Unauthorized",
			}),
		);
		const onApiError = vi.fn();
		const failure = await client({ onApiError })
			.GET("/api/v1/agents")
			.catch((error: unknown) => error);
		expect(failure).toBeInstanceOf(ApiError);
		expect(failure).toMatchObject({
			status: 401,
			message: "401 Unauthorized - Denied",
			detail: "Denied",
			code: "unauthorized",
			requestId: "req-1",
		});
		expect(onApiError).toHaveBeenCalledWith(failure);
		expect(vi.getTimerCount()).toBe(0);
	});

	it("falls back to the envelope's error field, and to the bare status without a body", async () => {
		fetchMock.mockResolvedValueOnce(new Response(JSON.stringify({ error: "not_found" }), { status: 404, statusText: "Not Found" }));
		await expect(client().GET("/api/v1/agents")).rejects.toMatchObject({ message: "404 Not Found - not_found", detail: "not_found" });
		fetchMock.mockResolvedValueOnce(new Response("<html>", { status: 502, statusText: "Bad Gateway" }));
		await expect(client().GET("/api/v1/agents")).rejects.toMatchObject({ message: "502 Bad Gateway", detail: undefined, code: undefined });
	});

	it("answers an empty-body success status without a body", async () => {
		fetchMock.mockResolvedValue(new Response(null, { status: 204 }));
		const { data, response } = await client().DELETE("/api/v1/notifications");
		expect(response.status).toBe(204);
		expect(data).toBeUndefined();
	});
});
