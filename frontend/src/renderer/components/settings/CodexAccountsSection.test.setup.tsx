import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render } from "@testing-library/react";
import { beforeEach, vi } from "vitest";
import { useUiStore } from "../../stores/ui-store";
import { TooltipProvider } from "../ui/tooltip";
import { CodexAccountsSection } from "./CodexAccountsSection";

const { deleteMock, getMock, postMock, scrollIntoViewMock, terminalFocusRequested, terminalStateCallback, terminalTarget } = vi.hoisted(() => ({
	deleteMock: vi.fn(),
	getMock: vi.fn(),
	postMock: vi.fn(),
	scrollIntoViewMock: vi.fn(),
	terminalFocusRequested: { value: false },
	terminalStateCallback: { value: undefined as ((state: "attached" | "exited" | "error") => void) | undefined },
	terminalTarget: { value: undefined as { handleId: string; generation: string; title: string } | undefined },
}));

vi.mock("../../lib/api-client", () => ({
	apiClient: { DELETE: deleteMock, GET: getMock, POST: postMock },
	apiErrorMessage: (error: unknown) => error instanceof Error ? error.message : "request failed",
	apiErrorCode: (error: unknown) => (error as { code?: string } | null)?.code,
	getApiBaseUrl: () => "http://127.0.0.1:1",
	subscribeApiBaseUrl: () => () => undefined,
}));

vi.mock("../TerminalPane", () => ({
	TerminalPane: ({ focusRequested, onTerminalStateChange, terminalTarget: target }: { focusRequested?: boolean; onTerminalStateChange?: (state: "attached" | "exited" | "error") => void; terminalTarget: { handleId: string; generation: string; title: string } }) => {
		terminalFocusRequested.value = focusRequested === true;
		terminalStateCallback.value = onTerminalStateChange;
		terminalTarget.value = target;
		return <div data-testid="inline-terminal-body" />;
	},
}));

const capability = (state = "supported") => ({ state, reasonCode: state, reason: state === "supported" ? "Available." : "Unavailable." });
export const authentication = { state: "authorized", freshness: "fresh", checkedAt: "2026-08-31T10:00:00Z", attemptedAt: "2026-08-31T10:00:00Z", reasonCode: "authorized", reason: "Codex is signed in." };
export const capacity = { state: "available", freshness: "fresh", plan: "pro", usedPercent: 4, remainingPercent: 96, resetsAt: null, observedAt: "2026-08-31T10:00:00Z", checkedAt: "2026-08-31T10:00:00Z", attemptedAt: "2026-08-31T10:00:00Z", reasonCode: "capacity_available", reason: "Capacity is available.", overall: null, additionalBuckets: [] };
export const activeAccount = { id: "11111111-1111-4111-8111-111111111111", label: "active@example.com", source: "managed", status: "valid", reasonCode: "account_valid", reason: "Available.", active: true, authentication, authMethod: "chatgpt", accountEmail: "active@example.com", capacity, createdAt: "2026-08-31T09:00:00Z" };
export const inactiveAccount = { ...activeAccount, id: "22222222-2222-4222-8222-222222222222", label: "other@example.com", accountEmail: "other@example.com", active: false, createdAt: "2026-08-31T09:05:00Z" };
export const accountResponse = {
	activeAccountId: activeAccount.id,
	accountRevision: 3,
	accounts: [activeAccount, inactiveAccount],
	capabilities: {
		nativeLogin: capability(), resetCreditConsume: capability(), globalSwitch: capability(),
	},
	deviceReconciliation: { status: "verified", activeAccountVerified: true, reasonCode: "verified", retryable: false },
};
export const pendingLogin = {
	operation: { operationId: "login-1", status: "pending", reasonCode: "login_pending", reason: "Waiting for Codex sign-in.", expiresAt: "2026-08-31T10:15:00Z" },
	shellTerminal: { handleId: "shellterm-login-1", title: "Add Codex account", createdAt: "2026-08-31T10:00:00Z" },
};

export function renderSection() {
	const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return { queryClient, ...render(<QueryClientProvider client={queryClient}><TooltipProvider><CodexAccountsSection /></TooltipProvider></QueryClientProvider>) };
}

beforeEach(() => {
	Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: scrollIntoViewMock });
	scrollIntoViewMock.mockReset();
	terminalFocusRequested.value = false;
	terminalStateCallback.value = undefined;
	terminalTarget.value = undefined;
	useUiStore.setState({ settingsModal: { scope: "global", section: "agents" } });
	getMock.mockReset().mockResolvedValue({ data: accountResponse });
	deleteMock.mockReset().mockResolvedValue({ data: accountResponse });
	postMock.mockReset().mockImplementation((path: string) => {
		if (path === "/api/v1/agents/codex/accounts/ensure") return Promise.resolve({ data: accountResponse });
		if (path === "/api/v1/agents/codex/accounts/login-terminal") return Promise.resolve({ data: pendingLogin });
		return Promise.resolve({ data: {} });
	});
});

const unauthorizedAuthentication = { ...authentication, state: "unauthorized", reasonCode: "unauthorized", reason: "Codex needs authentication." };
export const launchFailureResponse = {
	...accountResponse,
	accounts: [{ ...activeAccount, authentication: unauthorizedAuthentication }, inactiveAccount],
};

export { deleteMock, getMock, postMock, scrollIntoViewMock, terminalFocusRequested, terminalStateCallback, terminalTarget };
