import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, vi } from "vitest";
import type { ReactNode } from "react";

const { getMock, patchMock, postMock, apiErrorCodeMock, apiErrorMessageMock } = vi.hoisted(() => ({
	getMock: vi.fn(),
	patchMock: vi.fn(),
	postMock: vi.fn(),
	apiErrorCodeMock: vi.fn(),
	apiErrorMessageMock: vi.fn(),
}));

vi.mock("../lib/api-client", async (importOriginal) => ({
	...await importOriginal<typeof import("../lib/api-client")>(),
	apiClient: { GET: getMock, POST: postMock, PATCH: patchMock },
	apiErrorCode: apiErrorCodeMock,
	apiErrorMessage: apiErrorMessageMock,
}));

export function wrapper({ children }: { children: ReactNode }) {
	const queryClient = new QueryClient({
		defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
	});
	return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
}

export function deferred<T>() {
	let resolve!: (value: T) => void;
	const promise = new Promise<T>((resolvePromise) => {
		resolve = resolvePromise;
	});
	return { promise, resolve };
}

/** The provider state the daemon now serves, in wire shape. */
export const WIRE = {
	conversationId: "conv-1",
	sessionId: "tallpine-1",
	harness: "codex",
	mode: "chat",
	controller: "ready",
	latestSequence: 3,
	settings: { model: "gpt-5.6-terra" },
	turns: [
		{
			id: "turn-1",
			state: "running",
			requestedAt: "2026-08-03T00:00:00Z",
			plan: {
				explanation: "why",
				steps: [
					{ text: "one", status: "completed" },
					{ text: "two", status: "in_progress" },
				],
				spansTurns: true,
			},
		},
	],
	messages: [],
	activities: [],
	modelReroute: {
		fromModel: "gpt-5.6-terra",
		toModel: "gpt-5.6-terra-mini",
		reason: "at capacity",
		providerTurnId: "prov-1",
		at: "2026-08-03T00:00:01Z",
	},
	account: {
		authenticationState: "required",
		authFailureId: "auth-failure-1",
		lastAuthFailureReason: "expired",
		authMode: "chatgpt",
		planLabel: "Pro",
		reauthRequiredAt: "2026-08-03T00:00:02Z",
		reauthReason: "expired",
	},
	threadState: { status: "system_error", waitingOn: ["user_input"] },
	mcpServers: [
		{ name: "github", status: "ready" },
		{ name: "playwright", status: "failed", error: "boom", failureReason: "startup_timeout" },
	],
};

beforeEach(() => {
	getMock.mockReset();
	patchMock.mockReset();
	postMock.mockReset();
	apiErrorCodeMock.mockReset().mockReturnValue(undefined);
	apiErrorMessageMock.mockReset().mockReturnValue("failed");
});

export { getMock, patchMock, postMock, apiErrorCodeMock, apiErrorMessageMock };
