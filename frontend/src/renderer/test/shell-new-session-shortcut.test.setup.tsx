import { act, render, waitFor } from "@testing-library/react";
import { Suspense, type ComponentType, type PropsWithChildren } from "react";
import { beforeEach, expect, vi } from "vitest";
import type { AppShortcutEvent, KeybindingOverrides } from "../../shared/shortcuts";
import { TooltipProvider } from "../components/ui/tooltip";
import { useSidebarOrderStore } from "../stores/sidebar-order-store";
import { useUiStore } from "../stores/ui-store";
import type { WorkspaceSummary } from "../types/workspace";
import { Route } from "../routes/_shell";
import { apiClient } from "../lib/api-client";

const shellMocks = vi.hoisted(() => {
	const state = {
		newSessionListener: undefined as (() => void) | undefined,
		keyboardShortcutsListener: undefined as (() => void) | undefined,
		quitConfirmListener: undefined as ((request: { keepsRunning: boolean }) => void) | undefined,
		newShellTerminalListener: undefined as (() => void) | undefined,
		openSettingsListener: undefined as (() => void) | undefined,
		previousSessionListener: undefined as (() => void) | undefined,
		nextSessionListener: undefined as (() => void) | undefined,
		appShortcutListeners: new Set<(event: AppShortcutEvent) => void>(),
		openFolderPathListener: undefined as ((path: string) => void) | undefined,
		routeParams: {} as { hostId?: string; projectId?: string; sessionId?: string },
		routeSearch: {} as Record<string, unknown>,
		matchRouteTarget: null as string | null,
		workspaces: [] as WorkspaceSummary[],
		remoteWorkspaces: [] as WorkspaceSummary[],
		remoteFailedHostIds: [] as string[],
		removeRemoteProject: undefined as ((hostId: string, projectId: string) => Promise<void>) | undefined,
		configureRemoteProject: undefined as ((hostId: string, projectId: string) => void) | undefined,
		workspaceQuery: {
			data: [] as WorkspaceSummary[],
			dataUpdatedAt: 0,
			isError: false,
			isSuccess: true,
		},
		daemonStatus: { state: "stopped" } as {
			state: "ready" | "starting" | "stopped" | "error";
			port?: number;
			pid?: number;
			code?: "not_ready";
		},
		shellValue: undefined as
				| {
						workspaceStartupState?: string;
						createProject?: (input: {
							path: string;
							defaultBranch?: string;
							workerAgent: string;
							orchestratorAgent: string;
							asWorkspace?: boolean;
							clonePreparationId?: string;
						}) => Promise<void>;
				  }
			| undefined,
	};
	return {
		navigate: vi.fn(),
		onNewSessionShortcut: vi.fn((listener: () => void) => {
			state.newSessionListener = listener;
			return vi.fn();
		}),
		onKeyboardShortcutsHelp: vi.fn((listener: () => void) => {
			state.keyboardShortcutsListener = listener;
			return vi.fn();
		}),
		onQuitConfirmRequest: vi.fn((listener: (request: { keepsRunning: boolean }) => void) => {
			state.quitConfirmListener = listener;
			return vi.fn();
		}),
		resolveQuitConfirm: vi.fn(),
		onNewShellTerminalShortcut: vi.fn((listener: () => void) => {
			state.newShellTerminalListener = listener;
			return vi.fn();
		}),
		openShellTerminal: vi.fn((input: { projectId?: string; sessionId?: string }) => ({
			handleId: "pending-shell:test",
			projectId: input.projectId,
			sessionId: input.sessionId,
			workingDir: "",
			title: "Terminal 1",
			createdAt: new Date().toISOString(),
			optimistic: true as const,
		})),
		onOpenSettingsShortcut: vi.fn((listener: () => void) => {
			state.openSettingsListener = listener;
			return vi.fn();
		}),
		onPreviousSessionShortcut: vi.fn((listener: () => void) => {
			state.previousSessionListener = listener;
			return vi.fn();
		}),
		onNextSessionShortcut: vi.fn((listener: () => void) => {
			state.nextSessionListener = listener;
			return vi.fn();
		}),
		onShortcut: vi.fn((listener: (event: AppShortcutEvent) => void) => {
			state.appShortcutListeners.add(listener);
			return () => state.appShortcutListeners.delete(listener);
		}),
		router: {
			history: { canGoBack: vi.fn(() => true), back: vi.fn(), forward: vi.fn() },
			subscribe: vi.fn(() => () => {}),
		},
		getPathForFile: vi.fn((file: File) => `/dropped/${file.name}`),
		onOpenFolderPath: vi.fn((listener: (path: string) => void) => {
			state.openFolderPathListener = listener;
			return vi.fn();
		}),
		getKeybindings: vi.fn(async () => ({})),
		setKeybindings: vi.fn(async (overrides: KeybindingOverrides) => overrides),
		setKeybindingRecording: vi.fn(async () => undefined),
		queryClient: {
			ensureQueryData: vi.fn(),
			fetchQuery: vi.fn(),
			getQueryData: vi.fn(),
			getQueryState: vi.fn(),
			invalidateQueries: vi.fn(),
			cancelQueries: vi.fn(),
			prefetchQuery: vi.fn(async () => undefined),
			setQueryData: vi.fn(),
		},
		remoteDelete: vi.fn(),
		listRemoteHosts: vi.fn(async () => []),
		state,
	};
});

// The health badge polls the daemon through React Query; it is covered in HealthBadge.test.tsx.
vi.mock("../components/HealthBadge", () => ({ HealthBadge: () => null }));

vi.mock("@tanstack/react-query", async (importOriginal) => ({
	...(await importOriginal<typeof import("@tanstack/react-query")>()),
	useQueryClient: () => shellMocks.queryClient,
	// TerminalCacheProvider owns reviewer queries in production. This shell-only
	// harness has no routed terminal children and intentionally omits a provider.
	useQueries: () => [],
}));

vi.mock("@tanstack/react-router", async (importOriginal) => ({
	...(await importOriginal<typeof import("@tanstack/react-router")>()),
	createFileRoute: () => (options: unknown) => ({ options }),
	Outlet: () => null,
	useMatch: () => undefined,
	useMatchRoute: () => (options: { to: string }) => shellMocks.state.matchRouteTarget === options.to,
	useNavigate: () => shellMocks.navigate,
	useRouter: () => shellMocks.router,
	useRouterState: ({ select }: { select: (state: { location: { pathname: string } }) => unknown }) => select({ location: { pathname: "/" } }),
	useParams: () => shellMocks.state.routeParams,
	useSearch: () => shellMocks.state.routeSearch,
}));

vi.mock("../lib/bridge", () => ({
	tallpineBridge: {
		app: {
			onCloseShellTerminalShortcut: () => () => {},
			onPreviousTabShortcut: () => () => {},
			onNextTabShortcut: () => () => {},
			setCloseShellTerminalShortcutEnabled: () => {},
			onNewSessionShortcut: shellMocks.onNewSessionShortcut,
			onKeyboardShortcutsHelp: shellMocks.onKeyboardShortcutsHelp,
			onQuitConfirmRequest: shellMocks.onQuitConfirmRequest,
			resolveQuitConfirm: shellMocks.resolveQuitConfirm,
			onNewShellTerminalShortcut: shellMocks.onNewShellTerminalShortcut,
			onOpenSettingsShortcut: shellMocks.onOpenSettingsShortcut,
			onPreviousSessionShortcut: shellMocks.onPreviousSessionShortcut,
			onNextSessionShortcut: shellMocks.onNextSessionShortcut,
			onShortcut: shellMocks.onShortcut,
			getPathForFile: shellMocks.getPathForFile,
			onOpenFolderPath: shellMocks.onOpenFolderPath,
		},
		keybindings: {
			get: shellMocks.getKeybindings,
			set: shellMocks.setKeybindings,
			setRecording: shellMocks.setKeybindingRecording,
		},
		window: {},
		tray: {
			setAttentionState: () => undefined,
			onOpenSession: () => () => undefined,
		},
		remotes: { list: shellMocks.listRemoteHosts },
	},
}));

vi.mock("../hooks/useWorkspaceQuery", () => ({
	useWorkspaceQuery: () => shellMocks.state.workspaceQuery,
	useWorkspacePolling: () => undefined,
	useRemoteWorkspaces: () => ({ data: shellMocks.state.remoteWorkspaces, failedHostIds: shellMocks.state.remoteFailedHostIds, loadedProjectHostIds: [] }),
	useWorkspaceTraySessions: () => ({ data: [] }),
	workspaceQueryKey: ["workspaces"],
	remoteWorkspaceQueryKey: (hostId: string) => ["remote-workspaces", hostId],
	workspaceQueryOptions: {},
	toWorkspaceSession: (session: { id: string }, project: { id: string; name: string }) => ({ ...session, workspaceId: project.id, workspaceName: project.name }),
}));

vi.mock("../lib/host-clients", () => ({
	clientForHost: () => ({ DELETE: shellMocks.remoteDelete }),
	connectHost: vi.fn(),
	connectedHosts: () => [],
	disconnectHost: vi.fn(),
	subscribeConnectedHosts: () => () => undefined,
}));

vi.mock("../hooks/useSettings", () => ({ useSettings: () => ({ settings: { cloudControlPlaneUrl: "" } }) }));
vi.mock("../shell/useRetentionDefaultNotice", () => ({ useRetentionDefaultNotice: () => undefined }));
vi.mock("../hooks/useUnreadNotificationCount", () => ({ useUnreadNotificationCount: () => 0 }));

vi.mock("../hooks/useDaemonStatus", () => ({
	useDaemonStatus: () => shellMocks.state.daemonStatus,
}));

vi.mock("../lib/api-client", async (importOriginal) => ({
	...(await importOriginal<typeof import("../lib/api-client")>()),
	apiClient: { POST: vi.fn(), DELETE: vi.fn(), PATCH: vi.fn() },
	apiErrorCode: (error: { code?: string } | undefined) => error?.code,
	apiErrorMessage: (error: { message?: string } | undefined) => error?.message ?? "request failed",
	hasTrustedApiBaseUrl: () => true,
}));

vi.mock("../lib/daemon-status", () => ({
	refreshDaemonStatus: vi.fn(async () => shellMocks.state.daemonStatus),
}));

// TerminalCacheProvider resolves the cloud terminal transport in production.
// These shell shortcut tests never mount a terminal, so keep that unrelated
// settings/query path out of the provider-free harness.


// The shell layout opens standalone terminals; this suite only covers the
// shortcut subscriptions, so the mutation is stubbed rather than driven.
vi.mock("../hooks/useShellTerminals", async (importOriginal) => ({
	...(await importOriginal<typeof import("../hooks/useShellTerminals")>()),
	useShellTerminals: () => ({ data: [], isSuccess: true }),
	useOpenShellTerminal: () => ({
		open: shellMocks.openShellTerminal,
	}),
}));

vi.mock("../hooks/useAgentReadinessQuery", () => ({
	agentReadinessQueryKey: ["agent-readiness"],
	// The shell reports the install's agent inventory once per launch, so the
	// mock has to answer this too. Undefined data means the hook reports nothing,
	// which keeps these shortcut tests free of telemetry side effects.
	useAgentReadinessQuery: () => ({ data: undefined }),
	useEnsureAgentReadiness: vi.fn(),
}));

vi.mock("../components/NotificationCenter", () => ({ NotificationRuntime: () => null }));
vi.mock("../components/HarnessUpdateNotice", () => ({ HarnessUpdateNotice: () => null }));
vi.mock("../components/DaemonStartupLoader", () => ({
	DaemonStartupLoader: () => <div data-testid="daemon-startup-loader" />,
}));
vi.mock("../components/CommandPalette", () => ({ CommandPalette: () => null }));
vi.mock("../components/OrchestratorReplacementDialog", () => ({ OrchestratorReplacementDialog: () => null }));
vi.mock("../components/ShellTopbar", () => ({ ShellTopbar: () => null }));
vi.mock("../components/TitlebarNav", async () => {
	const { sidebarIsVisible, useUiStore: useStore } = await vi.importActual<
		typeof import("../stores/ui-store")
	>("../stores/ui-store");
	return {
		TitlebarNav: () => {
			const isSidebarOpen = useStore(sidebarIsVisible);
			const toggleSidebar = useStore((state) => state.toggleSidebar);
			return (
				<button
					aria-label={isSidebarOpen ? "Collapse sidebar" : "Expand sidebar"}
					onClick={toggleSidebar}
					type="button"
				/>
			);
		},
	};
});
vi.mock("../components/WindowTitlebar", () => ({ WindowTitlebar: () => null }));
vi.mock("../components/SettingsDialog", () => ({
	SettingsProvider: ({ children }: { children: React.ReactNode }) => <>{children}</>,
	SettingsPane: () => null,
	useSettingsPage: () => null,
}));
vi.mock("../components/KeyboardShortcutsDialog", () => ({
	KeyboardShortcutsDialog: ({ open }: { open: boolean }) => (open ? <div data-testid="keyboard-shortcuts" /> : null),
}));
vi.mock("../lib/shell-context", () => ({
	ShellProvider: ({ children, value }: PropsWithChildren<{ value?: { workspaceStartupState?: string } }>) => {
		shellMocks.state.shellValue = value;
		return children;
	},
}));
vi.mock("../components/ui/sidebar", () => ({
	SidebarProvider: ({ children, open, className }: PropsWithChildren<{ open?: boolean; className?: string }>) => (
		<div className={className} data-open={open ? "true" : "false"} data-testid="sidebar-provider">
			{children}
		</div>
	),
}));

vi.mock("../components/GlobalNewTaskDialog", async () => {
	const { useUiStore: useStore } = await vi.importActual<typeof import("../stores/ui-store")>("../stores/ui-store");
	return {
		GlobalNewTaskDialog: () => {
			const request = useStore((state) => state.newTaskRequest);
			return request ? <div data-testid="new-task-flow" data-project={request.projectId} /> : null;
		},
	};
});

const zoomMocks = vi.hoisted(() => ({ useWindowZoomFactor: vi.fn(() => 1) }));
vi.mock("../hooks/useWindowZoomFactor", () => zoomMocks);

vi.mock("../components/GlobalToast", async () => {
	const { useUiStore: useStore } = await vi.importActual<typeof import("../stores/ui-store")>("../stores/ui-store");
	return {
		GlobalToast: () => {
			const toast = useStore((state) => state.globalToast);
			return toast ? <div data-testid="global-toast">{toast.title}</div> : null;
		},
	};
});

vi.mock("../components/Sidebar", async () => {
	const { useUiStore: useStore } = await vi.importActual<typeof import("../stores/ui-store")>("../stores/ui-store");
	return {
		SIDEBAR_DEFAULT_WIDTH: 240,
		Sidebar: ({ topbarOffset, onRemoveRemoteProject, onConfigureRemoteProject }: {
			topbarOffset?: string;
			onRemoveRemoteProject: (hostId: string, projectId: string) => Promise<void>;
			onConfigureRemoteProject: (hostId: string, projectId: string) => void;
		}) => {
			shellMocks.state.removeRemoteProject = onRemoveRemoteProject;
			shellMocks.state.configureRemoteProject = onConfigureRemoteProject;
			const nonce = useStore((state) => state.createProjectNonce);
			const folderDropRequest = useStore((state) => state.folderDropRequest);
			return (
				<div data-testid="sidebar" data-topbar-offset={topbarOffset}>
					{nonce > 0 || folderDropRequest ? (
						<div data-path={folderDropRequest?.path} data-testid="create-project-flow" />
					) : null}
				</div>
			);
		},
	};
});
export const ShellRoute = Route.options.component as ComponentType;

export const workspaces = [
	{
		id: "proj-1",
		name: "Project One",
		path: "/one",
		sessions: [
			{ id: "sess-1", workspaceId: "proj-1", status: "working" },
			{ id: "sess-2", workspaceId: "proj-1", status: "terminated", isTerminated: true },
			{ id: "sess-merged-terminated", workspaceId: "proj-1", status: "merged", isTerminated: true },
			{ id: "sess-3", workspaceId: "proj-1", status: "idle" },
		],
	},
	{
		id: "proj-2",
		name: "Project Two",
		path: "/two",
		sessions: [{ id: "sess-cross", workspaceId: "proj-2", status: "working" }],
	},
] as unknown as WorkspaceSummary[];

export async function renderShell() {
	const view = await act(async () => {
		return render(
			<Suspense fallback={null}>
				<ShellRoute />
			</Suspense>,
			{ wrapper: TooltipProvider },
		);
	});
	await waitFor(() => expect(shellMocks.onNewSessionShortcut).toHaveBeenCalledTimes(1), { timeout: 30_000 });
	await waitFor(() => expect(shellMocks.onKeyboardShortcutsHelp).toHaveBeenCalledTimes(1));
	await waitFor(() => expect(shellMocks.onNewShellTerminalShortcut).toHaveBeenCalledTimes(1));
	await waitFor(() => expect(shellMocks.onOpenSettingsShortcut).toHaveBeenCalledTimes(1));
	await waitFor(() => expect(shellMocks.onPreviousSessionShortcut).toHaveBeenCalledTimes(1));
	await waitFor(() => expect(shellMocks.onNextSessionShortcut).toHaveBeenCalledTimes(1));
	await waitFor(() => expect(shellMocks.onShortcut).toHaveBeenCalled());
	return view;
}

export function setWorkspaces(list: WorkspaceSummary[]) {
	shellMocks.state.workspaces = list;
	shellMocks.state.workspaceQuery = { data: list, dataUpdatedAt: 0, isError: false, isSuccess: true };
}

/** Delivers an application shortcut the way the main process does. */
export function emitAppShortcut(event: AppShortcutEvent) {
	act(() => {
		for (const listener of [...shellMocks.state.appShortcutListeners]) listener(event);
	});
}

export function emitShortcut() {
	const listener = shellMocks.state.newSessionListener;
	if (!listener) throw new Error("shell shortcut listener was not registered");
	act(() => listener());
}

beforeEach(() => {
	shellMocks.navigate.mockReset();
	shellMocks.onNewSessionShortcut.mockClear();
	shellMocks.onKeyboardShortcutsHelp.mockClear();
	shellMocks.onNewShellTerminalShortcut.mockClear();
	shellMocks.openShellTerminal.mockClear();
	shellMocks.state.newShellTerminalListener = undefined;
	shellMocks.onOpenSettingsShortcut.mockClear();
	shellMocks.onPreviousSessionShortcut.mockClear();
	shellMocks.onNextSessionShortcut.mockClear();
	shellMocks.onShortcut.mockClear();
	shellMocks.state.appShortcutListeners.clear();
	shellMocks.router.history.canGoBack.mockReset().mockReturnValue(true);
	shellMocks.router.history.back.mockClear();
	shellMocks.router.history.forward.mockClear();
	useSidebarOrderStore.setState({ projectOrder: [], pendingCreatedProjectIds: [], sessionOrders: {} });
	shellMocks.getPathForFile.mockClear();
	shellMocks.onOpenFolderPath.mockClear();
	shellMocks.state.newSessionListener = undefined;
	shellMocks.state.keyboardShortcutsListener = undefined;
	shellMocks.state.quitConfirmListener = undefined;
	shellMocks.resolveQuitConfirm.mockClear();
	shellMocks.state.openSettingsListener = undefined;
	shellMocks.state.previousSessionListener = undefined;
	shellMocks.state.nextSessionListener = undefined;
	shellMocks.state.openFolderPathListener = undefined;
	shellMocks.state.routeParams = {};
	shellMocks.state.routeSearch = {};
	shellMocks.state.matchRouteTarget = null;
	shellMocks.state.workspaces = workspaces;
	shellMocks.state.remoteWorkspaces = [];
	shellMocks.state.remoteFailedHostIds = [];
	shellMocks.listRemoteHosts.mockClear();
	shellMocks.state.removeRemoteProject = undefined;
	shellMocks.state.configureRemoteProject = undefined;
	shellMocks.remoteDelete.mockReset().mockResolvedValue({});
	shellMocks.state.workspaceQuery = {
		data: workspaces,
		dataUpdatedAt: 0,
		isError: false,
		isSuccess: true,
	};
	shellMocks.state.daemonStatus = { state: "error", code: "not_ready" };
	shellMocks.state.shellValue = undefined;
	vi.mocked(apiClient.PATCH).mockReset().mockResolvedValue({ error: undefined });
	shellMocks.queryClient.fetchQuery.mockReset().mockResolvedValue(workspaces);
	shellMocks.queryClient.getQueryData.mockReset().mockReturnValue(workspaces);
	shellMocks.queryClient.getQueryState.mockReset().mockReturnValue({ dataUpdatedAt: 0 });
	useUiStore.setState({
		projectCreationPending: false,
		provisioningProjectIds: new Set(),
		createProjectNonce: 0,
		folderDropRequest: null,
		globalToast: null,
		isSidebarOpen: true,
		newTaskRequest: null,
		remoteHosts: false,
		newShellTerminalNonce: 0,
		activeShellTerminalHandleId: null,
		settingsModal: null,
	});
});

export { shellMocks, zoomMocks };
