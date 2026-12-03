import {
	cloudMocks,
	terminalFocusRequested,
	terminalStateCallback,
	catalogWithInstalled,
	catalog,
	plans,
	findAgentRow,
	renderSection,
} from "./HarnessSettingsSection.test.setup";
import { act, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, vi } from "vitest";
import { apiClient } from "../../lib/api-client";
import { appI18n } from "../../i18n";

beforeEach(async () => {
	await appI18n.changeLanguage("en");
	terminalFocusRequested.value = false;
	terminalStateCallback.value = undefined;
	cloudMocks.cloudEnabled = false;
	cloudMocks.org = undefined;
	cloudMocks.connections = [];
	window.tallpine!.clipboard.writeText = vi.fn().mockResolvedValue(undefined);
	vi.spyOn(apiClient, "GET").mockImplementation(async (path) => {
		if (path === "/api/v1/agents/readiness") return { data: catalog } as never;
		if (path === "/api/v1/agents/installers") return { data: plans } as never;
		if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
		return { data: undefined } as never;
	});
	vi.spyOn(apiClient, "POST").mockImplementation(async (path) => {
		if (path === "/api/v1/agents/readiness/ensure") return { data: catalog } as never;
		if (path === "/api/v1/agents/refresh") return { data: catalog } as never;
		if (path === "/api/v1/agents/{agent}/install") {
			return { data: { target: "codex", status: "failed", error: "npm failed" } } as never;
		}
		return { data: undefined } as never;
	});
});

afterEach(() => {
	vi.useRealTimers();
	vi.restoreAllMocks();
});

export function mockClaudeLogin({ probeStatus = "authorized" }: { probeStatus?: string } = {}) {
	const authorized = catalogWithInstalled("claude-code");
	authorized.agents[0].authentication.state = "authorized";
	const calls = { auth: 0, probe: 0 };
	vi.mocked(apiClient.GET).mockImplementation(async (path) => {
		if (path === "/api/v1/agents/readiness") return { data: catalog } as never;
		if (path === "/api/v1/agents/installers") return { data: plans } as never;
		if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
		if (path === "/api/v1/agents/auth-plans") return { data: { plans: [
			{ agentId: "claude-code", action: "login", launchMode: "terminal", available: true },
		] } } as never;
		return { data: undefined } as never;
	});
	vi.mocked(apiClient.POST).mockImplementation(async (path) => {
		if (path === "/api/v1/agents/{agent}/probe") {
			calls.probe += 1;
			return { data: { agent: { id: "claude-code", label: "Claude Code", authStatus: probeStatus }, supported: true, installed: true } } as never;
		}
		if (path === "/api/v1/agents/readiness/ensure") return { data: calls.probe > 0 ? authorized : catalog } as never;
		if (path === "/api/v1/agents/refresh") return { data: catalog } as never;
		if (path === "/api/v1/agents/{agent}/auth") {
			calls.auth += 1;
			return { data: {
				agentId: "claude-code", action: "login", guidance: "",
				terminal: { handleId: "auth-terminal-1", title: "Claude Code login", workingDir: "/tmp", createdAt: "2026-09-15T00:00:00Z" },
			} } as never;
		}
		return { data: undefined } as never;
	});
	vi.spyOn(apiClient, "DELETE").mockResolvedValue({ data: undefined } as never);
	return calls;
}

// The first check right after a login terminal exits can fail transiently;
// the panel must not report a completed login as signed out.
export async function loginWithProbeResults(statuses: string[], readinessAfterProbes: number, terminalInput?: string) {
	const authorized = catalogWithInstalled("claude-code");
	authorized.agents[0].authentication.state = "authorized";
	let probeCalls = 0;
	vi.mocked(apiClient.GET).mockImplementation(async (path) => {
		if (path === "/api/v1/agents/readiness") return { data: catalog } as never;
		if (path === "/api/v1/agents/installers") return { data: plans } as never;
		if (path === "/api/v1/agents/install-jobs") return { data: { jobs: [] } } as never;
		if (path === "/api/v1/agents/auth-plans") return { data: { plans: [
			{ agentId: "claude-code", action: "login", launchMode: "terminal", available: true },
		] } } as never;
		return { data: undefined } as never;
	});
	vi.mocked(apiClient.POST).mockImplementation(async (path) => {
		if (path === "/api/v1/agents/{agent}/probe") {
			const authStatus = statuses[Math.min(probeCalls, statuses.length - 1)];
			probeCalls += 1;
			return { data: { agent: { id: "claude-code", label: "Claude Code", authStatus }, supported: true, installed: true } } as never;
		}
		if (path === "/api/v1/agents/readiness/ensure") return { data: probeCalls >= readinessAfterProbes ? authorized : catalog } as never;
		if (path === "/api/v1/agents/{agent}/auth") return { data: {
			agentId: "claude-code", action: "login", guidance: "Complete login in the terminal.", terminalInput,
			terminal: { handleId: "auth-terminal-1", title: "Claude Code login", workingDir: "/tmp", createdAt: "2026-09-15T00:00:00Z" },
		} } as never;
		return { data: undefined } as never;
	});
	const close = vi.spyOn(apiClient, "DELETE").mockResolvedValue({ data: undefined } as never);
	const user = userEvent.setup();
	renderSection();
	const row = await findAgentRow("claude-code");
	await user.click(await within(row).findByRole("button", { name: "Login" }));
	await within(row).findByTestId("inline-terminal-body");
	return { row, close, probeCalls: () => probeCalls, exit: () => act(() => terminalStateCallback.value?.("exited")) };
}
