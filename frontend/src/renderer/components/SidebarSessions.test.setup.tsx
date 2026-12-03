import {
	cloudGateState,
	cloudSessionState,
	dragEnds,
	dragOvers,
	dragStarts,
	getMock,
	navigateMock,
	mockLocation,
	mockParams,
	postMock,
	renameSessionMock,
	spawnMock,
	resumeOrchestratorMock,
	commandPaletteEnabled,
	importValidation,
} from "./Sidebar.test.setup";
import { afterEach, beforeEach, vi } from "vitest";
import { agentReadiness } from "../test/agent-readiness-fixtures";
import { useUiStore } from "../stores/ui-store";
import { useSidebarOrderStore } from "../stores/sidebar-order-store";

beforeEach(() => {
	window.localStorage.clear();
	useSidebarOrderStore.setState({ projectOrder: [], pendingCreatedProjectIds: [], sessionOrders: {} });
	dragEnds.clear();
	dragOvers.clear();
	dragStarts.clear();
	document.documentElement.style.removeProperty("--tallpine-sidebar-w");
	commandPaletteEnabled.current = true;
	cloudGateState.cloudEnabled = true;
	cloudGateState.localEnabled = true;
	cloudGateState.client = "";
	cloudSessionState.configured = false;
	cloudSessionState.session = null;
	cloudSessionState.status = "unauthenticated";
	cloudSessionState.signIn.mockReset();
	cloudSessionState.signOut.mockReset().mockResolvedValue(undefined);
	useUiStore.setState({
		isCommandPaletteOpen: false,
		newTaskRequest: null,
		settingsModal: null,
		provisioningProjectIds: new Set(),
		restartingProjectIds: new Set(),
	});
	getMock.mockReset();
	getMock.mockResolvedValue({
		data: {
			agents: [agentReadiness("claude-code", "Claude Code"), agentReadiness("codex", "Codex")],
		},
		error: undefined,
	});
	postMock.mockReset();
	postMock.mockImplementation(async (path: string, options?: { body?: { importKind?: string; path?: string; remoteUrl?: string } }) => {
		if (path === "/api/v1/projects/clone/check") {
			return { data: { remoteUrl: options?.body?.remoteUrl ?? "", path: "/repo/web-app", exists: false, canUseExisting: false } };
		}
		if (path === "/api/v1/projects/clone/prepare") {
			return {
				data: { path: "/repo/web-app", remoteUrl: "git@github.com:acme/web-app.git", preparationId: "prep-web-app" },
				error: undefined,
			};
		}
		if (path === "/api/v1/imports/validate") {
			const selectedPath = options?.body?.path ?? "/repo/workspace";
			const importKind = options?.body?.importKind ?? "workspace";
			return {
				data: importValidation(selectedPath, { importKind }),
				error: undefined,
			};
		}
		if (path === "/api/v1/imports/prepare-git") {
			const selectedPath = options?.body?.path ?? "/repo/workspace";
			return {
				data: {
					events: [],
					validation: importValidation(selectedPath),
				},
				error: undefined,
			};
		}
		return { data: undefined, error: undefined };
	});
	window.tallpine!.app.scanImportFolder = vi.fn().mockImplementation(async ({ path }: { path: string }) => ({
		path,
		repos: [],
	}));
	window.tallpine!.app.getGitHubLogin = vi.fn().mockResolvedValue("test-user");
	window.tallpine!.app.getRepositoryBranch = vi.fn().mockResolvedValue(undefined);
	navigateMock.mockReset();
	renameSessionMock.mockReset().mockResolvedValue(undefined);
	spawnMock.mockReset();
	resumeOrchestratorMock.mockReset().mockResolvedValue(undefined);
	mockParams.projectId = undefined;
	mockParams.sessionId = undefined;
	mockParams.hostId = undefined;
	mockLocation.pathname = "/";
});

afterEach(() => {
	vi.restoreAllMocks();
});
