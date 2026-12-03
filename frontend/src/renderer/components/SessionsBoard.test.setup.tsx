import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, vi } from "vitest";
import {
	type WorkspaceSession,
	type WorkspaceSummary,
} from "../types/workspace";
import { fixtureLane } from "../test/fixture-lane";
import { useUiStore } from "../stores/ui-store";
import { SessionsBoard } from "./SessionsBoard";
import { TooltipProvider } from "./ui/tooltip";

// Instant motion updates so height tweens do not leave tests waiting on timers.
vi.mock("motion/react", async (importOriginal) => {
	const actual = await importOriginal<typeof import("motion/react")>();
	return {
		...actual,
		AnimatePresence: ({ children }: { children: React.ReactNode }) => children,
	};
});

const {
	appMemoryMock,
	sessionMemoryMock,
	navigateMock,
	notificationShowMock,
	postMock,
	workspaceQueryMock,
	boardActionsInPanelMock,
	archivedSessionsMock,
} = vi.hoisted(() => ({
	appMemoryMock: vi.fn(),
	sessionMemoryMock: vi.fn(),
	navigateMock: vi.fn(),
	notificationShowMock: vi.fn(),
	postMock: vi.fn(),
	workspaceQueryMock: vi.fn(),
	boardActionsInPanelMock: vi.fn(() => false),
	archivedSessionsMock: vi.fn(),
}));

vi.mock("../hooks/useArchivedSessions", () => ({
	useArchivedSessions: (...args: unknown[]) => archivedSessionsMock(...args),
	invalidateArchivedSessions: vi.fn(),
}));

vi.mock("./ShellTopbar", async (importOriginal) => ({ ...(await importOriginal<typeof import("./ShellTopbar")>()), ShellTopbar: () => null }));

vi.mock("@tanstack/react-router", () => ({
	useNavigate: () => navigateMock,
}));

vi.mock("../hooks/useWorkspaceQuery", () => ({
	workspaceQueryKey: ["workspaces"],
	remoteWorkspaceQueryKey: (hostId: string) => ["remote-workspaces", hostId],
	workspaceQueryKeyForHost: (hostId?: string) => hostId ? ["remote-workspaces", hostId] : ["workspaces"],
	cloudSessionsQueryKey: ["cloud-sessions"],
	useWorkspaceQuery: workspaceQueryMock,
	useRemoteProjectQuery: () => ({ data: undefined, isError: false, isSuccess: false }),
	useWorkspaceScope: (projectId?: string) => {
		const query = workspaceQueryMock();
		return {
			...query,
			data: { project: query.data?.find((workspace: WorkspaceSummary) => workspace.id === projectId) },
		};
	},
}));


vi.mock("../hooks/useSessionMemory", async (importOriginal) => {
	const { pressureState } = await import("@tallpine/product-ui");
	return {
		...(await importOriginal<typeof import("../hooks/useSessionMemory")>()),
		useAppMemory: appMemoryMock,
		useSessionMemory: sessionMemoryMock,
		// The light's own poll, fed from the same mocked reading.
		usePressureState: () => {
			const system = appMemoryMock()?.data?.system;
			return system ? pressureState(system) : undefined;
		},
	};
});

vi.mock("../lib/api-client", () => ({
	apiClient: { POST: (...args: unknown[]) => postMock(...args) },
	apiErrorCode: (error: unknown) => (error as { code?: string } | null)?.code,
	apiErrorMessage: (_error: unknown, fallback: string) => fallback,
	getApiBaseUrl: () => "http://127.0.0.1:3101",
	subscribeApiBaseUrl: () => () => undefined,
}));

vi.mock("../lib/bridge", () => ({
	tallpineBridge: {
		app: {
			onCloseShellTerminalShortcut: () => () => {},
			onPreviousTabShortcut: () => () => {},
			onNextTabShortcut: () => () => {},
			setCloseShellTerminalShortcutEnabled: () => {},
		},
		cloud: {
			getSession: vi.fn().mockResolvedValue(null),
			onSessionChanged: vi.fn(() => () => {}),
			signIn: vi.fn().mockResolvedValue(undefined),
			signOut: vi.fn().mockResolvedValue(undefined),
		},
		clipboard: {
			writeText: vi.fn(),
		},
		notifications: {
			show: (...args: unknown[]) => notificationShowMock(...args),
		},
	},
}));

vi.mock("../lib/platform", async (importOriginal) => {
	const actual = await importOriginal<typeof import("../lib/platform")>();
	return {
		...actual,
		usesBoardActionsInPanel: () => boardActionsInPanelMock(),
		isLinuxPlatform: () => false,
	};
});

export function renderBoard(projectId?: string) {
	const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	renderBoardWithClient(queryClient, projectId);
	return queryClient;
}

export function renderBoardWithClient(queryClient: QueryClient, projectId?: string) {
	return render(
		<QueryClientProvider client={queryClient}>
			<TooltipProvider>
				<SessionsBoard projectId={projectId} />
			</TooltipProvider>
		</QueryClientProvider>,
	);
}

/** Archive cards mount on the next frame via startTransition — wait for the list. */
export async function expandArchive() {
	await userEvent.click(screen.getByRole("button", { name: /^Archive, \d+ sessions?$/ }));
	return screen.findByRole("list", { name: "Archived sessions" });
}

beforeEach(() => {
	// The memory light and card chips are tools behind the Diagnostics toggle.
	useUiStore.setState({ diagnostics: true });
	navigateMock.mockReset();
	notificationShowMock.mockReset().mockResolvedValue(undefined);
	postMock.mockReset().mockResolvedValue({ data: {} });
	workspaceQueryMock.mockReset().mockReturnValue({ data: [], isError: false });
	archivedSessionsMock.mockReset().mockReturnValue({ sessions: [], hasNextPage: false, isFetching: false, fetchNextPage: vi.fn() });
	appMemoryMock.mockReset().mockReturnValue({ data: undefined, isError: false });
	sessionMemoryMock.mockReset().mockReturnValue({ data: undefined, isError: false });
	window.localStorage.removeItem("ao.board.archive.layout");
	boardActionsInPanelMock.mockReset().mockReturnValue(false);
});

export function workspaceWithSessions(sessions: WorkspaceSession[]): WorkspaceSummary {
	return {
		id: "p1",
		name: "radic",
		path: "/tmp/radic",
		kind: "single_repo",
		sessions,
	};
}

export function boardSession(
	overrides: Pick<WorkspaceSession, "id" | "title" | "status"> & Partial<WorkspaceSession>,
): WorkspaceSession {
	return {
		workspaceId: "p1",
		workspaceName: "radic",
		provider: "claude-code",
		branch: `ao/${overrides.id}`,
		kanbanColumn: fixtureLane(overrides.status),
		updatedAt: "2026-01-01T00:00:00Z",
		prs: [],
		...overrides,
	};
}

export function terminatedSession(overrides: Partial<WorkspaceSession> = {}): WorkspaceSession {
	return {
		id: "s-dead",
		workspaceId: "p1",
		workspaceName: "radic",
		title: "dead worker",
		issueId: "github:INT-17",
		provider: "claude-code",
		kind: "worker",
		branch: "ao/dead-worker",
		status: "terminated",
		kanbanColumn: "archive",
		isTerminated: true,
		updatedAt: "2026-01-01T00:00:00Z",
		prs: [
			{
				url: "https://github.com/example/radic/pull/42",
				number: 42,
				state: "merged",
				ci: "passing",
				review: "approved",
				mergeability: "mergeable",
				reviewComments: false,
				updatedAt: "2026-01-01T00:00:00Z",
			},
		],
		...overrides,
	};
}

export { appMemoryMock, sessionMemoryMock, navigateMock, notificationShowMock, postMock, workspaceQueryMock, boardActionsInPanelMock, archivedSessionsMock };
