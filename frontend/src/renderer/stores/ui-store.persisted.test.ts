import { beforeEach, describe, expect, it, vi } from "vitest";

// The ui-store is composed from slices (stores/ui-store/*-slice.ts). These tests
// pin what the composition must keep: the exact local storage keys and values
// it writes and reads (so no stored state is lost), and the public state shape.

async function freshStore() {
	vi.resetModules();
	return (await import("./ui-store")).useUiStore;
}

function storedEntries(): Record<string, string> {
	const out: Record<string, string> = {};
	for (let i = 0; i < window.localStorage.length; i += 1) {
		const key = window.localStorage.key(i)!;
		out[key] = window.localStorage.getItem(key)!;
	}
	return out;
}

describe("ui-store persisted shape", () => {
	beforeEach(() => window.localStorage.clear());

	it("writes every persisted preference under its existing key", async () => {
		const store = await freshStore();
		const ui = store.getState();
		ui.toggleSidebar();
		ui.toggleRailExpanded();
		ui.setRemoteHosts(true);
		ui.setDiagnostics(true);
		ui.setSideChats(true);
		ui.setWindowTranslucency(true);
		ui.setTerminalCopyOnSelect(false);
		ui.setThemePreference("light");
		ui.setThemeStyle("nord");
		ui.initializeInspectorSession("s1", false, true);
		ui.setInspectorView("s1", "files", true);

		expect(storedEntries()).toEqual({
			"ao.sidebar.open": "false",
			"ao.rail.expanded": "true",
			"ao.remoteHosts": "true",
			"ao.diagnostics": "true",
			"ao.sideChats": "true",
			"ao.windowTranslucency": "true",
			"ao.terminalCopyOnSelect": "false",
			"ao.theme": "light",
			"ao.theme-style": "nord",
			"tallpine.inspectorViews": JSON.stringify({ s1: "files" }),
		});
	});

	it("reads the same keys back on start", async () => {
		window.localStorage.setItem("ao.sidebar.open", "false");
		window.localStorage.setItem("ao.rail.expanded", "true");
		window.localStorage.setItem("ao.remoteHosts", "true");
		window.localStorage.setItem("ao.diagnostics", "true");
		window.localStorage.setItem("ao.sideChats", "true");
		window.localStorage.setItem("ao.windowTranslucency", "true");
		window.localStorage.setItem("ao.terminalCopyOnSelect", "false");
		window.localStorage.setItem("ao.theme", "light");
		window.localStorage.setItem("ao.theme-style", "nord");
		window.localStorage.setItem("tallpine.inspectorViews", JSON.stringify({ s1: "reviews" }));

		const store = await freshStore();
		store.getState().initializeInspectorSession("s1", false, true);
		expect(store.getState()).toMatchObject({
			isSidebarOpen: false,
			isRailExpanded: true,
			remoteHosts: true,
			diagnostics: true,
			sideChats: true,
			windowTranslucency: true,
			terminalCopyOnSelect: false,
			themePreference: "light",
			resolvedTheme: "light",
			themeStyle: "nord",
		});
		expect(store.getState().inspectorSessions.s1?.view).toBe("reviews");
	});

	it("keeps the public state shape", async () => {
		const store = await freshStore();
		expect(Object.keys(store.getState()).sort()).toEqual([
			"activeShellTerminalHandleId", "backlogCaptureRequest", "clearGlobalToast", "clearVisibleTerminalKind",
			"clearWorkspaceFileOpenRequest", "closeNarrowPanel", "closeSettings", "createProjectNonce", "diagnostics",
			"dismissGlobalToast", "folderDropRequest", "globalToast", "globalToastSequence", "globalToasts",
			"initializeInspectorSession", "inspectorSessions", "isCommandPaletteOpen", "isNarrowPanelOpen", "isNarrowShell",
			"isRailExpanded", "isSidebarOpen", "laneOrchestratorRequest", "lastSessionsPath", "newShellTerminalNonce",
			"newTaskRequest", "openGlobalSettings", "openProjectSettings", "orchestratorReplacementErrors",
			"orchestratorStartupErrors", "projectCreationPending", "provisioningProjectIds", "remoteHosts",
			"requestBacklogCapture", "requestCreateProject", "requestCreateProjectFromPath", "requestLaneOrchestrator",
			"requestNewShellTerminal", "requestNewTask", "requestWorkspaceFileOpen", "resetFilesSelection", "resolvedTheme",
			"restartingProjectIds", "setActiveShellTerminal", "setBrowserContentRevealed", "setBrowserUnseen",
			"setCommandPaletteOpen", "setDiagnostics", "setFileDisplayMode", "setFilesChangedOnly", "setFilesSelection",
			"setInspectorOpen", "setInspectorView", "setLastSessionsPath", "setNarrowShell", "setOrchestratorReplacementError",
			"setOrchestratorStartupError", "setProjectCreationPending", "setProjectProvisioning", "setProjectRestarting",
			"setRemoteHosts", "setSideChats", "setTerminalCopyOnSelect", "setThemePreference", "setThemeStyle",
			"setVisibleTerminalKind", "setWindowTranslucency", "setWorkbenchTab", "settingsModal", "showGlobalToast", "sideChats",
			"syncSystemTheme", "terminalCopyOnSelect", "themePreference", "themeStyle", "toggleInspector",
			"toggleRailExpanded", "toggleSidebar", "visibleTerminalKindBySession", "windowTranslucency", "workbenchTab", "workspaceFileOpenRequest",
		]);
	});
});
