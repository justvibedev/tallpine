import { createApiClient, type ApiClient } from "@tallpine/shared/client/api-client";

/** A test double for the old `apiRequest(cfg, path, init)` boundary; answers need only `json()`. */
export type RequestMock = (cfg: unknown, path: string, init?: RequestInit) => Promise<{ json(): Promise<unknown> }>;

/**
 * Stands in for lib/api/http's apiClient in tests that mock the request boundary:
 * a real shared client whose every request is handed to `request` with the same
 * (cfg, path, init) arguments the mobile modules pass, so one mock and its
 * assertions cover both the shared-client and the raw-request routes.
 */
export function requestBackedClient(request: RequestMock): (cfg: unknown) => ApiClient {
	return (cfg) => createApiClient({
		baseUrl: "https://test.invalid",
		fetch: async (sent) => {
			const url = new URL(sent.url);
			const body = sent.method === "GET" ? undefined : (await sent.text()) || undefined;
			const answer = await request(cfg, `${url.pathname}${url.search}`, { method: sent.method, headers: sent.headers, body });
			return Response.json(await answer.json());
		},
	});
}
