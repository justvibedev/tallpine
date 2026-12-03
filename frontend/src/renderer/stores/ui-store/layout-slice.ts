import type { StateCreator } from "zustand";
import { getLocalStorage } from "../../lib/local-storage";
import type { UiState } from "../ui-store";
import { railExpandedStorageKey, sidebarStorageKey } from "../../lib/storage-keys";


function initialSidebarOpen() {
	return getLocalStorage()?.getItem(sidebarStorageKey) !== "false";
}

type SidebarVisibilityState = Pick<UiState, "isSidebarOpen"> & Partial<Pick<UiState, "isNarrowShell" | "isNarrowPanelOpen">>;

export function sidebarIsVisible(state: SidebarVisibilityState): boolean {
	return state.isNarrowShell ? Boolean(state.isNarrowPanelOpen) : state.isSidebarOpen;
}

/** The expanded sidebar occupies shell layout; a user close or a narrow-window overlay does not. */
export function sidebarOccupiesLayout(state: SidebarVisibilityState): boolean {
	return !state.isNarrowShell && state.isSidebarOpen;
}

/** Shell layout: sidebar, rail, narrow-window panel, workbench tab, command palette and the settings modal. */
export type LayoutSlice = Pick<
	UiState,
	| "workbenchTab"
	| "isSidebarOpen"
	| "isRailExpanded"
	| "lastSessionsPath"
	| "setLastSessionsPath"
	| "isNarrowShell"
	| "isNarrowPanelOpen"
	| "isCommandPaletteOpen"
	| "settingsModal"
	| "setWorkbenchTab"
	| "openGlobalSettings"
	| "openProjectSettings"
	| "closeSettings"
	| "setNarrowShell"
	| "closeNarrowPanel"
	| "toggleRailExpanded"
	| "toggleSidebar"
	| "setCommandPaletteOpen"
>;

export const createLayoutSlice: StateCreator<UiState, [], [], LayoutSlice> = (set) => ({
	workbenchTab: "changes",
	isSidebarOpen: initialSidebarOpen(),
	isRailExpanded: getLocalStorage()?.getItem(railExpandedStorageKey) === "true",
	lastSessionsPath: "/sessions",
	setLastSessionsPath: (path) => set((state) => (state.lastSessionsPath === path ? state : { lastSessionsPath: path })),
	isNarrowShell: false,
	isNarrowPanelOpen: false,
	isCommandPaletteOpen: false,
	settingsModal: null,
	setWorkbenchTab: (workbenchTab) => set({ workbenchTab }),
	openGlobalSettings: (section, options) => set((state) => ({
		settingsModal: {
			scope: "global",
			section,
			...(options?.focusAgentId ? { focusAgentId: options.focusAgentId } : {}),
			...(options?.hostId && options.hostId !== "local" ? { hostId: options.hostId } : {}),
			...(options?.startLogin && options.focusAgentId ? { startLogin: true } : {}),
			...(options?.showDiagnostics && options.focusAgentId ? { showDiagnostics: options.showDiagnostics } : {}),
			...(options?.preserveProject && state.settingsModal?.scope === "project"
				? { returnTo: state.settingsModal }
				: options?.preserveProject && state.settingsModal?.scope === "global" && state.settingsModal.returnTo
					? { returnTo: state.settingsModal.returnTo }
					: {}),
		},
	})),
	openProjectSettings: (projectId, options) => set({
		settingsModal: {
			scope: "project",
			projectId,
			...(typeof options === "string" && options !== "local" ? { hostId: options } : {}),
			...(typeof options === "object" && options?.section ? { section: options.section } : {}),
		},
	}),
	closeSettings: () => set((state) => ({
		settingsModal: state.settingsModal?.scope === "global" ? state.settingsModal.returnTo ?? null : null,
	})),
	setNarrowShell: (narrow) =>
		set((state) => (state.isNarrowShell === narrow ? state : { isNarrowShell: narrow, isNarrowPanelOpen: false })),
	closeNarrowPanel: () => set((state) => (state.isNarrowPanelOpen ? { isNarrowPanelOpen: false } : state)),
	toggleRailExpanded: () =>
		set((state) => {
			const isRailExpanded = !state.isRailExpanded;
			getLocalStorage()?.setItem(railExpandedStorageKey, String(isRailExpanded));
			return { isRailExpanded };
		}),
	toggleSidebar: () =>
		set((state) => {
			// The overlay is a transient peek: it must not overwrite the saved preference.
			if (state.isNarrowShell) return { isNarrowPanelOpen: !state.isNarrowPanelOpen };
			const isSidebarOpen = !state.isSidebarOpen;
			getLocalStorage()?.setItem(sidebarStorageKey, String(isSidebarOpen));
			return { isSidebarOpen };
		}),
	setCommandPaletteOpen: (isCommandPaletteOpen) => set({ isCommandPaletteOpen }),
});
