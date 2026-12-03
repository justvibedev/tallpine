import { useState } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, expect, vi } from "vitest";
import { agentReadiness } from "../test/agent-readiness-fixtures";
import { ProjectSettingsForm, type ProjectSettingsSaveState, type ProjectSettingsSection } from "./ProjectSettingsForm";
import { workspaceQueryKey } from "../hooks/useWorkspaceQuery";
import type { WorkspaceSummary } from "../types/workspace";
import { renderWithTooltip as render } from "../test/render-with-tooltip";

const { getMock, putMock, postMock, navigateMock, closeSettingsMock, openGlobalSettingsMock, setOrchestratorReplacementErrorMock, ensureAgentReadinessMock, trackerIntakeGate } = vi.hoisted(() => ({
	getMock: vi.fn(),
	putMock: vi.fn(),
	postMock: vi.fn(),
	navigateMock: vi.fn(),
	closeSettingsMock: vi.fn(),
	openGlobalSettingsMock: vi.fn(),
	setOrchestratorReplacementErrorMock: vi.fn(),
	ensureAgentReadinessMock: vi.fn(),
	trackerIntakeGate: { enabled: true },
}));

vi.mock("../hooks/useAgentReadinessQuery", async (importOriginal) => {
	const actual = await importOriginal<typeof import("../hooks/useAgentReadinessQuery")>();
	return { ...actual, useEnsureAgentReadiness: ensureAgentReadinessMock };
});

vi.mock("@tanstack/react-router", async (importOriginal) => {
	const actual = await importOriginal<typeof import("@tanstack/react-router")>();
	return {
		...actual,
		useNavigate: () => navigateMock,
	};
});

vi.mock("../stores/ui-store", () => ({
	useUiStore: (selector: (state: Record<string, unknown>) => unknown) =>
		selector({
			closeSettings: closeSettingsMock,
			openGlobalSettings: openGlobalSettingsMock,
			setOrchestratorReplacementError: setOrchestratorReplacementErrorMock,
		}),
}));

vi.mock("../hooks/useSettings", () => ({
	useSettings: () => ({ settings: { trackerIntakeEnabled: trackerIntakeGate.enabled, workflowDefaults: { autoReview: false, planningMode: "auto", planAutoApprove: false } }, isLoading: false, error: undefined }),
}));

vi.mock("../lib/api-client", () => ({
	apiClient: {
		GET: getMock,
		PUT: putMock,
		POST: postMock,
	},
	apiErrorCode: (error: unknown) =>
		typeof error === "object" && error !== null && "code" in error
			? String((error as { code: unknown }).code)
			: undefined,
	apiErrorRequestId: (error: unknown) =>
		typeof error === "object" && error !== null && "requestId" in error
			? String((error as { requestId: unknown }).requestId)
			: undefined,
	apiErrorDetails: (error: unknown) =>
		typeof error === "object" && error !== null && "details" in error
			? (error as { details: Record<string, unknown> }).details
			: undefined,
	apiErrorMessage: (error: unknown) => {
		if (error instanceof Error) return error.message;
		if (typeof error === "object" && error !== null && "message" in error) {
			return String((error as { message: unknown }).message);
		}
		return "Request failed";
	},
}));

export async function beginEdit(label: string) {
	await userEvent.click(await screen.findByRole("button", { name: `Edit ${label}` }));
	return screen.getByLabelText(label);
}

export function TestProjectSettings({
	projectId,
	section,
}: {
	projectId: string;
	section?: ProjectSettingsSection;
}) {
	const [saveState, setSaveState] = useState<ProjectSettingsSaveState>({
		phase: "idle",
	});
	return (
		<>
			<ProjectSettingsForm projectId={projectId} section={section} onSaveState={setSaveState} />
			{saveState.error && <span>{saveState.error}</span>}
			{saveState.phase === "saved" && <span>{"Saved"}</span>}
			{saveState.replacementError && <span>{`Orchestrator restart failed: ${saveState.replacementError}`}</span>}
		</>
	);
}

export function renderSettings(projectId = "proj-1", workspaces?: WorkspaceSummary[], section?: ProjectSettingsSection) {
	const queryClient = new QueryClient({
		defaultOptions: {
			queries: { retry: false },
			mutations: { retry: false },
		},
	});
	if (workspaces) {
		queryClient.setQueryData(workspaceQueryKey, workspaces);
	}
	render(
		<QueryClientProvider client={queryClient}>
			<TestProjectSettings projectId={projectId} section={section} />
		</QueryClientProvider>,
	);
	return queryClient;
}

export async function chooseOption(trigger: HTMLElement, optionName: string) {
	await userEvent.click(trigger);
	const escaped = optionName.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
	await userEvent.click(await screen.findByRole("menuitem", { name: new RegExp(`^${escaped}$`, "i") }));
}

export async function chooseCustomModel(label: string, model: string) {
	await userEvent.click(screen.getByRole("button", { name: label }));
	await userEvent.type(screen.getByRole("searchbox", { name: `Search ${label.toLowerCase()}` }), model);
	await userEvent.click(screen.getByRole("menuitem", { name: `Use “${model}” as a custom model` }));
}

export function submitSettings() {
	fireEvent.submit(document.getElementById("project-settings-form")!);
}

export async function expectReplacementWithoutNavigation() {
	await waitFor(() => expect(postMock).toHaveBeenCalledTimes(1));
	expect(navigateMock).not.toHaveBeenCalled();
	expect(closeSettingsMock).not.toHaveBeenCalled();
}

export const agentCatalogResponse = {
	data: {
		agents: [
			agentReadiness("claude-code", "Claude Code"),
			agentReadiness("codex", "Codex"),
			agentReadiness("copilot", "GitHub Copilot"),
			agentReadiness("cursor", "Cursor"),
			agentReadiness("goose", "Goose"),
			agentReadiness("kilocode", "Kilo Code"),
			agentReadiness("kiro", "Kiro"),
			agentReadiness("opencode", "OpenCode"),
			agentReadiness("pi", "Pi"),
		],
	},
	error: undefined,
};

export function mockProject(project: Record<string, unknown>, agentResponse = agentCatalogResponse) {
	getMock.mockImplementation(async (path: string) => {
		if (path === "/api/v1/agents/readiness") return agentResponse;
		if (path === "/api/v1/agents/{agent}/models") {
			return {
				data: {
					agentId: "test-agent",
					selectionMode: "text",
					models: [],
					allowCustom: true,
					source: "manual",
					fetchedAt: "2026-07-31T00:00:00Z",
					stale: false,
				},
				error: undefined,
			};
		}
		return {
			data: {
				status: "ok",
				project,
			},
			error: undefined,
		};
	});
}

beforeEach(() => {
	getMock.mockReset();
	putMock.mockReset();
	postMock.mockReset();
	navigateMock.mockReset();
	closeSettingsMock.mockReset();
	openGlobalSettingsMock.mockReset();
	setOrchestratorReplacementErrorMock.mockReset();
	ensureAgentReadinessMock.mockReset();
	trackerIntakeGate.enabled = true;
	putMock.mockResolvedValue({ data: { project: {} }, error: undefined });
	postMock.mockResolvedValue({
		data: { orchestrator: { id: "proj-1-orch-2" } },
		error: undefined,
		response: { status: 200 },
	});
});

export { getMock, putMock, postMock, navigateMock, closeSettingsMock, openGlobalSettingsMock, setOrchestratorReplacementErrorMock, ensureAgentReadinessMock, trackerIntakeGate };
