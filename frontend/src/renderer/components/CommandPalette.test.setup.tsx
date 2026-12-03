import { useState, useSyncExternalStore } from "react";
import * as Popover from "@radix-ui/react-popover";
import { act, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, vi } from "vitest";
import { type WorkspaceSummary } from "../types/workspace";
import { useUiStore } from "../stores/ui-store";
import { CommandPalette } from "./CommandPalette";
import { appShortcutBus } from "../test/app-shortcut-bus";

const navigateMock = vi.hoisted(() => vi.fn());
const spawnMock = vi.hoisted(() => vi.fn());
const choosePathMock = vi.hoisted(() => vi.fn());
const getMock = vi.hoisted(() => vi.fn());
const postMock = vi.hoisted(() => vi.fn());
const openExternalMock = vi.hoisted(() => vi.fn());
const writeTextMock = vi.hoisted(() => vi.fn());
const restoreMock = vi.hoisted(() => vi.fn());
const workspaceSubscriptionMock = vi.hoisted(() => vi.fn());
const cloudSearchMock = vi.hoisted(() => vi.fn());
const createProjectFlowMock = vi.hoisted(() => ({
	props: null as null | {
		existingProjectPaths?: readonly string[];
		onCreateStandaloneAgent?: () => void;
		onOpenExistingProject?: (path: string) => void | Promise<void>;
	},
	lastOpenSignal: 0,
}));

const workspaceListeners = vi.hoisted(() => new Set<() => void>());
const ctx = vi.hoisted(() => {
	const workspaces: WorkspaceSummary[] = [
		{
			id: "proj-1",
			name: "app",
			path: "/repos/app",
			type: "main",
			orchestratorAgent: "codex",
			sessions: [
				{
					id: "w-merge",
					workspaceId: "proj-1",
					kanbanColumn: "building",
					workspaceName: "app",
					title: "ship banner",
					provider: "codex",
					kind: "worker",
					branch: "feature/ship",
					status: "mergeable",
					updatedAt: "2026-06-10T00:00:00Z",
					prs: [],
				},
				{
					id: "w-fix",
					workspaceId: "proj-1",
					kanbanColumn: "building",
					workspaceName: "app",
					title: "fix flake",
					provider: "codex",
					kind: "worker",
					branch: "feature/fix",
					status: "working",
					updatedAt: "2026-06-10T00:00:00Z",
					prs: [],
				},
				{
					id: "w-archived",
					workspaceId: "proj-1",
					kanbanColumn: "building",
					workspaceName: "app",
					title: "archived cleanup",
					provider: "codex",
					kind: "worker",
					branch: "feature/archived",
					status: "terminated",
					updatedAt: "2026-06-10T00:00:00Z",
					prs: [],
				},
				{
					id: "orch",
					workspaceId: "proj-1",
					kanbanColumn: "building",
					workspaceName: "app",
					title: "orchestrate",
					provider: "codex",
					kind: "orchestrator",
					branch: "main",
					status: "working",
					updatedAt: "2026-06-10T00:00:00Z",
					prs: [],
				},
			],
		},
		{
			id: "proj-2",
			name: "lib",
			path: "/repos/lib",
			type: "main",
			orchestratorAgent: "codex",
			sessions: [],
		},
	];
	return {
		params: {} as { hostId?: string; projectId?: string; sessionId?: string },
		pathname: "/projects/proj-1",
		enabled: true,
		workspaces,
	};
});

vi.mock("@tanstack/react-router", () => ({
	useNavigate: () => navigateMock,
	useParams: () => ctx.params,
	useLocation: () => ({ pathname: ctx.pathname }),
}));

vi.mock("../hooks/useCommandPaletteEnabled", () => ({
	useCommandPaletteEnabled: () => ctx.enabled,
	useAppVersion: () => "0.0.0-test",
}));


vi.mock("../hooks/useWorkspaceQuery", async (importOriginal) => ({
	toWorkspaceSession: (await importOriginal<typeof import("../hooks/useWorkspaceQuery")>()).toWorkspaceSession,
	workspaceQueryKeyForHost: () => ["workspaces"],
	useWorkspaceQuery: (options: { subscribed?: boolean }) => {
		workspaceSubscriptionMock(options);
		return { data: useSyncExternalStore((l) => (workspaceListeners.add(l), () => void workspaceListeners.delete(l)), () => ctx.workspaces) };
	},
	workspaceQueryKey: ["workspaces"],
}));

vi.mock("../lib/shell-context", () => ({
	useShell: () => ({ cloneProject: vi.fn(), createProject: vi.fn(), initializeProjectRepository: vi.fn(), daemonStatus: {} }),
}));

vi.mock("../lib/spawn-orchestrator", () => ({ spawnOrchestrator: spawnMock }));

vi.mock("../lib/api-client", () => ({
	apiClient: {
		GET: getMock,
		POST: postMock,
	},
	apiErrorMessage: (error: unknown, fallback = "Request failed") => {
		if (error instanceof Error) return error.message;
		if (typeof error === "object" && error !== null && "message" in error) {
			return String((error as { message: unknown }).message);
		}
		return fallback;
	},
}));

vi.mock("../lib/host-clients", () => ({
	clientForSessionHost: () => ({ GET: getMock, POST: postMock }),
}));


vi.mock("../lib/bridge", () => ({
	tallpineBridge: {
		app: {
			openExternal: openExternalMock,
			onShortcut: (listener: Parameters<typeof appShortcutBus.subscribe>[0]) => appShortcutBus.subscribe(listener),
		},
		clipboard: { writeText: writeTextMock },
	},
}));

vi.mock("../hooks/useRestoreSession", () => ({ useRestoreSession: () => restoreMock }));

function StubNestedLayer() {
	const [open, setOpen] = useState(false);
	return (
		<Popover.Root open={open} onOpenChange={setOpen}>
			<Popover.Trigger>stub-open-layer</Popover.Trigger>
			<Popover.Portal>
				<Popover.Content>nested layer</Popover.Content>
			</Popover.Portal>
		</Popover.Root>
	);
}

vi.mock("./TaskComposer", () => ({
	TaskComposer: (props: {
		projectId?: string;
		onCreated: (id: string) => void;
		onDirtyChange?: (dirty: boolean) => void;
		onSubmittingChange?: (submitting: boolean) => void;
	}) => (
		<div data-testid="task-composer">
			<span>composer {props.projectId}</span>
			<StubNestedLayer />
			<input aria-label="stub-composer-input" />
			<button type="button" onClick={() => props.onDirtyChange?.(true)}>
				stub-dirty
			</button>
			<button type="button" onClick={() => props.onSubmittingChange?.(true)}>
				stub-submit-start
			</button>
			<button type="button" onClick={() => props.onCreated("new-session")}>
				stub-create
			</button>
		</div>
	),
}));

vi.mock("./CreateProjectFlow", () => ({
	CreateProjectFlow: (props: {
		openSignal?: number;
		existingProjectPaths?: readonly string[];
		onOpenExistingProject?: (path: string) => void | Promise<void>;
	}) => {
		createProjectFlowMock.props = props;
		if (props.openSignal && props.openSignal !== createProjectFlowMock.lastOpenSignal) {
			createProjectFlowMock.lastOpenSignal = props.openSignal;
			choosePathMock();
		}
		return null;
	},
}));

export function renderPalette() {
	const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	const wrap = () => (
		<QueryClientProvider client={queryClient}>
			<CommandPalette />
		</QueryClientProvider>
	);
	const result = render(wrap());
	return { ...result, rerenderPalette: () => result.rerender(wrap()) };
}

export function pressKey(init: KeyboardEventInit): KeyboardEvent {
	const event = new KeyboardEvent("keydown", { bubbles: true, cancelable: true, ...init });
	act(() => {
		window.dispatchEvent(event);
	});
	return event;
}

export function pressEscape(init: KeyboardEventInit = {}): KeyboardEvent {
	const event = new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true, ...init });
	act(() => {
		document.body.dispatchEvent(event);
	});
	return event;
}

export const paletteInput = () => screen.queryByPlaceholderText(/search projects/i);

beforeEach(() => {
	ctx.params = {};
	ctx.pathname = "/projects/proj-1";
	ctx.enabled = true;
	ctx.workspaces[0].orchestratorAgent = "codex";
	delete ctx.workspaces[0].hostId;
	delete ctx.workspaces[0].kind;
	ctx.workspaces[1].orchestratorAgent = "codex";
	delete ctx.workspaces[1].hostId;
	delete ctx.workspaces[1].kind;
	for (const session of ctx.workspaces.flatMap((workspace) => workspace.sessions)) {
		delete session.hostId;
	}
	ctx.workspaces[0].sessions[0].prs = [];
	navigateMock.mockReset();
	spawnMock.mockReset();
	choosePathMock.mockReset();
	getMock.mockReset();
	postMock.mockReset();
	openExternalMock.mockReset();
	writeTextMock.mockReset();
	restoreMock.mockReset();
	workspaceSubscriptionMock.mockReset();
	cloudSearchMock.mockReset();
	createProjectFlowMock.props = null;
	createProjectFlowMock.lastOpenSignal = 0;
	restoreMock.mockResolvedValue({ status: "success" });
	act(() => {
		useUiStore.setState({
			isCommandPaletteOpen: false,
			themePreference: "dark",
			resolvedTheme: "dark",
			restartingProjectIds: new Set(),
			settingsModal: null,
			workspaceFileOpenRequest: null,
		});
	});
});

afterEach(() => {
	document.querySelectorAll(".xterm, [data-fake-modal]").forEach((node) => node.remove());
});

export { navigateMock, spawnMock, choosePathMock, getMock, postMock, openExternalMock, writeTextMock, restoreMock, workspaceSubscriptionMock, createProjectFlowMock, workspaceListeners, ctx };
