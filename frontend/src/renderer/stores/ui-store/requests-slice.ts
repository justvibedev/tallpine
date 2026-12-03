import type { StateCreator } from "zustand";
import { sessionUiKey } from "../../lib/hosts";
import type { UiState } from "../ui-store";

/** One-shot requests one component raises for another (new task, file open, new terminal) and terminal focus. */
export type RequestsSlice = Pick<
	UiState,
	| "newTaskRequest"
	| "backlogCaptureRequest"
	| "laneOrchestratorRequest"
	| "workspaceFileOpenRequest"
	| "createProjectNonce"
	| "folderDropRequest"
	| "newShellTerminalNonce"
	| "activeShellTerminalHandleId"
	| "visibleTerminalKindBySession"
	| "requestLaneOrchestrator"
	| "requestBacklogCapture"
	| "requestNewTask"
	| "requestWorkspaceFileOpen"
	| "clearWorkspaceFileOpenRequest"
	| "requestCreateProject"
	| "requestCreateProjectFromPath"
	| "requestNewShellTerminal"
	| "setActiveShellTerminal"
	| "setVisibleTerminalKind"
	| "clearVisibleTerminalKind"
>;

export const createRequestsSlice: StateCreator<UiState, [], [], RequestsSlice> = (set, get) => ({
	newTaskRequest: null,
	backlogCaptureRequest: null,
	laneOrchestratorRequest: null,
	workspaceFileOpenRequest: null,
	createProjectNonce: 0,
	folderDropRequest: null,
	newShellTerminalNonce: 0,
	activeShellTerminalHandleId: null,
	visibleTerminalKindBySession: {},
	requestLaneOrchestrator: (projectId) =>
		set((state) => ({ laneOrchestratorRequest: { projectId, nonce: (state.laneOrchestratorRequest?.nonce ?? 0) + 1 } })),
	requestBacklogCapture: (title = "") =>
		set((state) => ({ backlogCaptureRequest: { title, nonce: (state.backlogCaptureRequest?.nonce ?? 0) + 1 } })),
	requestNewTask: (projectId, hostId, backlog) => {
		// Central gate: every New Task entry point (buttons, sidebar menus,
		// shortcuts) funnels through here, so a project whose orchestrator is
		// still provisioning cannot start tasks before it exists.
		if (get().provisioningProjectIds.has(sessionUiKey(projectId, hostId))) {
			get().showGlobalToast(
				"Project is still being set up",
				"The orchestrator is starting. Try again in a moment.",
				"info",
			);
			return;
		}
		set((state) => ({ newTaskRequest: { projectId, hostId, ...(backlog ? { backlog } : {}), nonce: (state.newTaskRequest?.nonce ?? 0) + 1 } }));
	},
	requestWorkspaceFileOpen: (sessionId, path, hostId, source) =>
		set((state) => ({
			workspaceFileOpenRequest: {
				sessionId,
				path,
				...(hostId ? { hostId } : {}),
				...(source ? { source } : {}),
				nonce: (state.workspaceFileOpenRequest?.nonce ?? 0) + 1,
			},
		})),
	clearWorkspaceFileOpenRequest: (nonce) =>
		set((state) => state.workspaceFileOpenRequest?.nonce === nonce
			? { workspaceFileOpenRequest: null }
			: state),
	requestCreateProject: () => set((state) => ({ createProjectNonce: state.createProjectNonce + 1 })),
	requestCreateProjectFromPath: (path) =>
		set((state) => ({ folderDropRequest: { path, nonce: (state.folderDropRequest?.nonce ?? 0) + 1 } })),
	requestNewShellTerminal: () => set((state) => ({ newShellTerminalNonce: state.newShellTerminalNonce + 1 })),
	setActiveShellTerminal: (activeShellTerminalHandleId) => set({ activeShellTerminalHandleId }),
	setVisibleTerminalKind: (sessionId, kind) =>
		set((state) =>
			state.visibleTerminalKindBySession[sessionId] === kind
				? state
				: { visibleTerminalKindBySession: { ...state.visibleTerminalKindBySession, [sessionId]: kind } },
		),
	clearVisibleTerminalKind: (sessionId) =>
		set((state) => {
			if (!(sessionId in state.visibleTerminalKindBySession)) return state;
			const visibleTerminalKindBySession = { ...state.visibleTerminalKindBySession };
			delete visibleTerminalKindBySession[sessionId];
			return { visibleTerminalKindBySession };
		}),
});
