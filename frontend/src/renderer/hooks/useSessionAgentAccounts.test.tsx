import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const { getMock } = vi.hoisted(() => ({ getMock: vi.fn() }));
vi.mock("../lib/api-client", () => ({
	apiClient: { GET: getMock },
	apiErrorMessage: () => "request failed",
}));

import { useAdoptionBatch } from "./useAgentAccountAdopt";
import { sessionAccountsRefetchMs, useSessionAgentAccounts } from "./useAgentAccounts";

function wrapper(queryClient: QueryClient) {
	return ({ children }: { children: ReactNode }) => <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
}

function newClient() {
	return new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 10_000, refetchOnWindowFocus: false } } });
}

let binding = "acc-mobile";

beforeEach(() => {
	binding = "acc-mobile";
	getMock.mockReset().mockImplementation(async (path: string) => {
		if (path === "/api/v1/agents/accounts/sessions/{sessionId}") return { data: { claude: binding } };
		return { data: undefined };
	});
});

afterEach(() => {
	vi.useRealTimers();
});

describe("useSessionAgentAccounts", () => {
	// "Use for all sessions" (or another window) moves the session with no move
	// this picker saw start: it must not keep showing the account the agent left.
	it("reads a binding changed elsewhere again on its own", async () => {
		vi.useFakeTimers({ shouldAdvanceTime: true });
		const { result } = renderHook(() => useSessionAgentAccounts("orch-1"), { wrapper: wrapper(newClient()) });
		await waitFor(() => expect(result.current.data).toEqual({ claude: "acc-mobile" }));
		binding = "device-claude";
		await act(async () => { await vi.advanceTimersByTimeAsync(sessionAccountsRefetchMs + 100); });
		await waitFor(() => expect(result.current.data).toEqual({ claude: "device-claude" }));
	});
});

describe("useAdoptionBatch", () => {
	it("refreshes every session's account as the batch moves sessions", async () => {
		const client = newClient();
		const session = renderHook(() => useSessionAgentAccounts("orch-1"), { wrapper: wrapper(client) });
		await waitFor(() => expect(session.result.current.data).toEqual({ claude: "acc-mobile" }));

		// The batch already moved the orchestrator when the dialog reads it.
		binding = "device-claude";
		const batch = {
			id: "b1", accountId: "device-claude", policy: "wait", state: "completed", createdAt: "", updatedAt: "",
			items: [{ sessionId: "orch-1", state: "moved" }],
		};
		renderHook(() => useAdoptionBatch("device-claude", "b1", batch as never), { wrapper: wrapper(client) });
		await waitFor(() => expect(session.result.current.data).toEqual({ claude: "device-claude" }));
	});
});
