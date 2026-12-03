import type { StateCreator } from "zustand";
import { sessionUiKey } from "../../lib/hosts";
import type { UiState } from "../ui-store";

/** Transient per-project status: restarts, provisioning, creation and orchestrator errors. */
export type ProjectStatusSlice = Pick<
	UiState,
	| "restartingProjectIds"
	| "provisioningProjectIds"
	| "projectCreationPending"
	| "orchestratorReplacementErrors"
	| "orchestratorStartupErrors"
	| "setProjectRestarting"
	| "setProjectCreationPending"
	| "setProjectProvisioning"
	| "setOrchestratorReplacementError"
	| "setOrchestratorStartupError"
>;

export const createProjectStatusSlice: StateCreator<UiState, [], [], ProjectStatusSlice> = (set) => ({
	restartingProjectIds: new Set<string>(),
	provisioningProjectIds: new Set<string>(),
	projectCreationPending: false,
	orchestratorReplacementErrors: {},
	orchestratorStartupErrors: {},
	setProjectRestarting: (projectId, restarting, hostId) =>
		set((state) => {
			const restartingProjectIds = new Set(state.restartingProjectIds);
			const key = sessionUiKey(projectId, hostId);
			if (restarting) {
				restartingProjectIds.add(key);
			} else {
				restartingProjectIds.delete(key);
			}
			return { restartingProjectIds };
		}),
	setProjectCreationPending: (pending) => set({ projectCreationPending: pending }),
	setProjectProvisioning: (projectId, provisioning, hostId) =>
		set((state) => {
			const provisioningProjectIds = new Set(state.provisioningProjectIds);
			const key = sessionUiKey(projectId, hostId);
			if (provisioning) {
				provisioningProjectIds.add(key);
			} else {
				provisioningProjectIds.delete(key);
			}
			return { provisioningProjectIds };
		}),
	setOrchestratorReplacementError: (projectId, failure) =>
		set((state) => {
			const orchestratorReplacementErrors = { ...state.orchestratorReplacementErrors };
			if (failure) {
				orchestratorReplacementErrors[projectId] = failure;
			} else {
				delete orchestratorReplacementErrors[projectId];
			}
			return { orchestratorReplacementErrors };
		}),
	setOrchestratorStartupError: (projectId, message, hostId) =>
		set((state) => {
			const orchestratorStartupErrors = { ...state.orchestratorStartupErrors };
			const key = sessionUiKey(projectId, hostId);
			if (message) {
				orchestratorStartupErrors[key] = message;
			} else {
				delete orchestratorStartupErrors[key];
			}
			return { orchestratorStartupErrors };
		}),
});
