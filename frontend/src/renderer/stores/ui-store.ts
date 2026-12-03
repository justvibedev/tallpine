import { create } from "zustand";
import type { GlobalSettingsSection, HarnessDiagnosticsRequest, ProjectSettingsSection, SettingsModal } from "./settings-modal";
import type { TerminalTarget } from "../types/terminal";
import type { FilesSelection } from "../hooks/workspace-files/workspace-files-types";
import type { Theme, ThemePreference, ThemeStyle } from "../lib/theme";
import { createInspectorSlice } from "./ui-store/inspector-slice";
import { createLayoutSlice } from "./ui-store/layout-slice";
import { createPrefsSlice } from "./ui-store/prefs-slice";
import { createProjectStatusSlice } from "./ui-store/project-status-slice";
import { createRequestsSlice } from "./ui-store/requests-slice";
import { createToastSlice } from "./ui-store/toast-slice";

// The store is composed from one slice per concern under stores/ui-store/
// (docs/frontend-code-structure.md#stores). UiState and the public helpers
// below are its API; add state to the slice that owns the concern.
export { inspectorIsOpen, rememberedFileDisplayMode } from "./ui-store/inspector-slice";
export { sidebarIsVisible, sidebarOccupiesLayout } from "./ui-store/layout-slice";
export { migrateDeveloperModeFlags } from "./ui-store/prefs-slice";
export type { Theme, ThemePreference, ThemeStyle } from "../lib/theme";

export { readStoredThemePreference, readStoredThemeStyle, resolveTheme } from "../lib/theme";

/** Worker detail view toggles — Changes (Git rail) is the default. */
export type WorkbenchTab = "changes" | "files" | "terminal";

export type InspectorView = "summary" | "reviews" | "browser" | "sideChat" | "files" | "artifacts" | "plan";

export type InspectorSessionState = {
	isOpen: boolean;
	view: InspectorView;
	/** The current non-empty browser content lifecycle has already been revealed. */
	browserContentRevealed?: boolean;
	/** Real browser activity occurred while Browser was not visible. */
	browserUnseen?: boolean;
	/** Files tab: review changed files directly. Defaults to true; false shows the full tree. */
	filesChangedOnly?: boolean;
	/** Files tab: the branch and changes under review, shared by the docked and maximized explorers. Unset follows the default. */
	filesSelection?: FilesSelection;
	/** Files: display mode picked per path in a centre tab, restored for the same open request after a remount. */
	fileDisplayModes?: Record<string, RememberedFileDisplayMode>;
	/** The session-entry defaulting (Summary tab, baseline browser reveal) has already run once for this session's lifetime. */
	initialized?: boolean;
};

export type FileDisplayMode = "diff" | "file" | "rendered";

export type RememberedFileDisplayMode = { mode: FileDisplayMode; requestKey: number };

export type GlobalToast = {
	title: string;
	body?: string;
	tone?: "info" | "error";
	placement?: "bottom-right" | "top-center";
	dismissible?: boolean;
	durationMs?: number;
	dedupeKey?: string;
	/** A single follow-up the user can take from the toast, e.g. Undo. Running it dismisses the toast. */
	action?: { label: string; onClick: () => void };
	nonce: number;
};

/** A backlog item a new worker starts on: the New Task dialog prefills its brief and sends the ref. */
export type NewTaskBacklog = { ref: string; title: string; force?: boolean; allowBlocked?: boolean };

export type GlobalToastOptions = Pick<GlobalToast, "tone" | "placement" | "dismissible" | "durationMs" | "dedupeKey" | "action">;

export type WorkspaceFileOpenRequest = {
	sessionId: string;
	hostId?: string;
	path: string;
	/** "artifact" resolves `path` against the session's artifact files instead of its workspace. */
	source?: "artifact";
	nonce: number;
};

// Selection (which project/session is open) now lives in the URL — the router
// is the single source of truth, read via route params. This store holds only
// ephemeral UI: theme, sidebar collapse, command palette, per-session inspector
// state, and the active workbench tab within a session.
export type UiState = {
	workbenchTab: WorkbenchTab;
	/** The user's durable sidebar preference. */
	isSidebarOpen: boolean;
	/** The shell rail shows a text label beside each icon; the choice persists. */
	isRailExpanded: boolean;
	/** Last Sessions-section page (session chat, board); where leaving a full-screen view returns. */
	lastSessionsPath: string;
	setLastSessionsPath: (path: string) => void;
	/** Narrow window: the Sessions panel overlays the page instead of taking layout. */
	isNarrowShell: boolean;
	/** Transient open state of the narrow-window overlay; never persisted. */
	isNarrowPanelOpen: boolean;
	inspectorSessions: Record<string, InspectorSessionState>;
	isCommandPaletteOpen: boolean;
	settingsModal: SettingsModal | null;
	themePreference: ThemePreference;
	/** Resolved light/dark for React consumers; may track OS while preference is system. */
	resolvedTheme: Theme;
	/** Named color style theme (e.g. "catppuccin", "nord") — independent of light/dark mode. */
	themeStyle: ThemeStyle;
	/** When true, developer-only release controls are available. Default off. */
	/** Experimental: connect to Tallpine daemons on other machines. Default off. */
	remoteHosts: boolean;
	/** Memory and CPU monitoring (card chips, memory light, Diagnostics page). Default off. */
	diagnostics: boolean;
	/** Experimental side chats in the inspector. Default off. */
	sideChats: boolean;
	/** Developer Mode, macOS only: blur the desktop behind a translucent window. */
	windowTranslucency: boolean;
	/** Copy the terminal selection to the clipboard on mouse-up, like native terminals. Default on. */
	terminalCopyOnSelect: boolean;
	restartingProjectIds: ReadonlySet<string>;
	// Projects whose initial orchestrator spawn (after import/clone) is still
	// running in the background. The board renders a progress banner and gates
	// session actions until the spawn settles, instead of blocking navigation.
	provisioningProjectIds: ReadonlySet<string>;
	projectCreationPending: boolean;
	orchestratorReplacementErrors: Record<string, OrchestratorReplacementFailure>;
	orchestratorStartupErrors: Record<string, string>;
	globalToasts: GlobalToast[];
	globalToast: GlobalToast | null;
	globalToastSequence: number;
	// Transient "open the New Task dialog for this project" signal. The nonce
	// bumps on every request so a repeat press (even for the same project) still
	// re-fires; the always-mounted GlobalNewTaskDialog consumes it. Selection
	// still lives in the URL — this is a one-shot action, not persisted state.
	newTaskRequest: { projectId: string; hostId?: string; backlog?: NewTaskBacklog; nonce: number } | null;
	/** One-shot request to open the lane orchestrator dialog for a project. */
	laneOrchestratorRequest: { projectId: string; nonce: number } | null;
	/** One-shot request to open the Add to backlog popover, optionally with a title already typed. */
	backlogCaptureRequest: { title: string; nonce: number } | null;
	/** Transient one-shot request to reveal a path in a session's existing Files UI. */
	workspaceFileOpenRequest: WorkspaceFileOpenRequest | null;
	// Bumps to ask the sidebar's create-project flow to open (the ⌘N fallback
	// when no project is in scope).
	createProjectNonce: number;
	// Transient "a folder was dropped onto the app window — open the
	// create-project flow for this path" signal, mirroring newTaskRequest: the
	// nonce always bumps so dropping the same folder twice in a row still
	// re-fires. Consumed by the same CreateProjectFlow instance that owns
	// openSignal for ⌘N (Sidebar's CreateProjectButton).
	folderDropRequest: { path: string; nonce: number } | null;
	// Bumps to ask for a new standalone shell terminal. Like newTaskRequest this
	// is a one-shot signal, not state: the tab-strip + button and Ctrl+Shift+` both
	// raise it so they cannot drift apart, and a repeat press re-fires because
	// the nonce always changes. The shell layout is its single consumer — it is
	// mounted on every route, so the request is honoured from anywhere in the app.
	newShellTerminalNonce: number;
	// The shell terminal the user most recently opened or selected. Both the
	// session view (tabs beside the session's pane) and the standalone terminals
	// view read it, so whichever one is on screen shows the same shell.
	activeShellTerminalHandleId: string | null;
	// Which terminal each mounted session is actually showing. The session pane
	// renders one terminal at a time, so opening a shell or the reviewer swaps
	// the agent's terminal off screen even though the route still points at that
	// session. Surfaces outside the session subtree (the notification runtime)
	// need that distinction, and SessionView's own target is local state.
	visibleTerminalKindBySession: Record<string, TerminalTarget["kind"]>;
	setWorkbenchTab: (tab: WorkbenchTab) => void;
	setThemePreference: (theme: ThemePreference) => void;
	setThemeStyle: (style: ThemeStyle) => void;
	setRemoteHosts: (enabled: boolean) => void;
	setDiagnostics: (enabled: boolean) => void;
	setSideChats: (enabled: boolean) => void;
	setWindowTranslucency: (enabled: boolean) => void;
	setTerminalCopyOnSelect: (enabled: boolean) => void;
	/** True while the restart-to-update confirmation is open. */
	openGlobalSettings: (section?: GlobalSettingsSection, options?: { focusAgentId?: string; hostId?: string; startLogin?: boolean; showDiagnostics?: HarnessDiagnosticsRequest; preserveProject?: boolean }) => void;
	/** `options` as a string is the owning daemon's host ID (remote projects). */
	openProjectSettings: (projectId: string, options?: string | { section?: ProjectSettingsSection }) => void;
	closeSettings: () => void;
	/** Refresh resolvedTheme from OS without writing light/dark to storage. */
	syncSystemTheme: () => void;
	toggleSidebar: () => void;
	toggleRailExpanded: () => void;
	setNarrowShell: (narrow: boolean) => void;
	closeNarrowPanel: () => void;
	setInspectorOpen: (sessionId: string, isOpen: boolean) => void;
	toggleInspector: (sessionId: string) => void;
	setInspectorView: (sessionId: string, view: InspectorView, remember?: boolean) => void;
	/**
	 * Runs the "entering this session" defaults — Summary tab, baseline browser
	 * reveal — exactly once per session's lifetime. Backed by persisted store
	 * state (not a component-local ref) so it stays a no-op across unmount and
	 * remount of the session view, not just across re-renders of one mounted
	 * instance.
	 */
	initializeInspectorSession: (sessionId: string, hasBrowserContent: boolean, hasInspector: boolean) => void;
	setBrowserContentRevealed: (sessionId: string, revealed: boolean) => void;
	setBrowserUnseen: (sessionId: string, unseen: boolean) => void;
	setFilesChangedOnly: (sessionId: string, changedOnly: boolean) => void;
	setFilesSelection: (sessionId: string, selection: FilesSelection) => void;
	/** Back to the checked-out branch and the default changes. */
	resetFilesSelection: (sessionId: string) => void;
	setFileDisplayMode: (sessionId: string, path: string, mode: FileDisplayMode, requestKey: number) => void;
	setCommandPaletteOpen: (open: boolean) => void;
	setProjectRestarting: (projectId: string, restarting: boolean, hostId?: string) => void;
	setProjectProvisioning: (projectId: string, provisioning: boolean, hostId?: string) => void;
	setProjectCreationPending: (pending: boolean) => void;
	setOrchestratorReplacementError: (projectId: string, failure: OrchestratorReplacementFailure | null) => void;
	setOrchestratorStartupError: (projectId: string, message: string | null, hostId?: string) => void;
	showGlobalToast: (title: string, body?: string, style?: GlobalToast["tone"] | GlobalToast["placement"] | GlobalToastOptions) => void;
	dismissGlobalToast: (nonce: number) => void;
	clearGlobalToast: () => void;
	requestNewTask: (projectId: string, hostId?: string, backlog?: NewTaskBacklog) => void;
	requestBacklogCapture: (title?: string) => void;
	requestLaneOrchestrator: (projectId: string) => void;
	requestWorkspaceFileOpen: (sessionId: string, path: string, hostId?: string, source?: "artifact") => void;
	clearWorkspaceFileOpenRequest: (nonce: number) => void;
	requestCreateProject: () => void;
	requestCreateProjectFromPath: (path: string) => void;
	requestNewShellTerminal: () => void;
	setActiveShellTerminal: (handleId: string | null) => void;
	setVisibleTerminalKind: (sessionId: string, kind: TerminalTarget["kind"]) => void;
	clearVisibleTerminalKind: (sessionId: string) => void;
};

export type OrchestratorReplacementFailure = {
	message: string;
	code?: string;
	requestId?: string;
	details?: Record<string, unknown>;
};

export const useUiStore = create<UiState>((...args) => ({
	...createLayoutSlice(...args),
	...createPrefsSlice(...args),
	...createInspectorSlice(...args),
	...createToastSlice(...args),
	...createProjectStatusSlice(...args),
	...createRequestsSlice(...args),
}));

// Hydration synchronizes legacy renderer-only Developer Mode state into the
// main-process updater mirror. Until this completes, the updater is fail-closed.
export function useResolvedTheme(): Theme {
	return useUiStore((state) => state.resolvedTheme);
}
