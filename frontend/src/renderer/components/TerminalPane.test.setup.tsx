import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within } from "@testing-library/react";
import { useEffect, useRef } from "react";
import { beforeEach, vi } from "vitest";
import { shellTerminalsQueryKey, type ShellTerminal } from "../hooks/useShellTerminals";
import { workspaceQueryKey } from "../hooks/useWorkspaceQuery";
import type { AttachableTerminal } from "../hooks/useTerminalSession";
import type { TerminalMux } from "../lib/terminal-mux";
import type { TerminalTarget } from "../types/terminal";
import type { WorkspaceSession } from "../types/workspace";
import { useUiStore } from "../stores/ui-store";
import { TerminalPane } from "./TerminalPane";
import { TerminalCacheProvider } from "./terminal/TerminalCacheProvider";
import { TooltipProvider } from "./ui/tooltip";

const {
	attachMock,
	getMock,
	postMock,
	prepareForActivationMock,
	requestActivationFocusMock,
	sendUserInputMock,
	terminalError,
	terminalState,
	replaySettled,
	hasAttached,
	terminalSessionOptions,
	xtermMounts,
	xtermUnmounts,
	xtermFocusRequests,
	visibleContentCallback,
} = vi.hoisted(
	() => ({
		attachMock: vi.fn(() => vi.fn()),
		getMock: vi.fn(async (_path: string, _options: unknown) => ({ data: undefined })),
		postMock: vi.fn(),
		prepareForActivationMock: vi.fn(async (): Promise<void> => undefined),
		requestActivationFocusMock: vi.fn(),
		sendUserInputMock: vi.fn(),
		terminalError: { value: undefined as string | undefined },
		terminalState: { value: "idle" },
		replaySettled: { value: true },
		hasAttached: { value: false },
		terminalSessionOptions: [] as Array<{
			coverInitialReplay?: boolean;
			createMux?: () => unknown;
			exitNotice?: string;
			shellTerminalHandleId?: string;
		}>,
		xtermMounts: { value: 0 },
		xtermUnmounts: { value: 0 },
		xtermFocusRequests: { value: 0 },
		visibleContentCallback: { value: undefined as (() => void) | undefined },
	}),
);
export let terminalLinkHandler: ((uri: string) => void) | undefined;



vi.mock("../lib/api-client", () => ({
	apiClient: {
		GET: (
			path: string,
			options: { params?: { path?: { sessionId?: string } } },
		) => getMock(path, options),
		POST: (...args: unknown[]) => postMock(...args),
	},
	hasTrustedApiBaseUrl: () => false,
	apiErrorMessage: (_error: unknown, fallback: string) => fallback,
}));

vi.mock("./XtermTerminal", () => ({
	XtermTerminal: (props: {
		focusRequested?: boolean;
		isVisible?: boolean;
		onVisibleContent?: () => void;
		onLinkOpen?: (uri: string) => void;
		onReady?: (terminal: AttachableTerminal) => void;
		supportsCursorColorScheme?: boolean;
	}) => {
		terminalLinkHandler = props.onLinkOpen;
		visibleContentCallback.value = props.onVisibleContent;
		const instance = useRef(0);
		if (instance.current === 0) {
			xtermMounts.value += 1;
			instance.current = xtermMounts.value;
		}
		useEffect(() => {
			if (props.focusRequested && props.isVisible !== false) xtermFocusRequests.value += 1;
		}, [props.focusRequested, props.isVisible]);
		useEffect(() => {
			const disposable = { dispose: vi.fn() };
			props.onReady?.({
				cols: 80,
				rows: 24,
				write: vi.fn((_data, done) => done?.()),
				writeln: vi.fn(),
				showLatestOutput: vi.fn(),
				hasMeasuredGrid: true,
				prepareForActivation: prepareForActivationMock,
				requestActivationFocus: requestActivationFocusMock,
				notifyCursorColorScheme: vi.fn(),
				sendUserInput: sendUserInputMock,
				onUserInput: vi.fn(() => disposable),
				onResize: vi.fn(() => disposable),
			});
			return () => {
				xtermUnmounts.value += 1;
			};
		}, []);
		return (
			<div
				data-supports-cursor-color-scheme={String(props.supportsCursorColorScheme ?? false)}
				data-testid="xterm"
				data-xterm-instance={instance.current}
				tabIndex={-1}
			/>
		);
	},
}));

vi.mock("../hooks/useTerminalSession", () => ({
	useTerminalSession: (
		_session: WorkspaceSession | undefined,
		options: { coverInitialReplay?: boolean; createMux?: () => unknown; exitNotice?: string; shellTerminalHandleId?: string },
	) => {
		terminalSessionOptions.push(options);
		return {
			attach: attachMock,
			state: terminalState.value,
			error: terminalError.value,
			replaySettled: replaySettled.value,
			hasAttached: hasAttached.value,
		};
	},
}));

export const worker = {
	id: "sess-1",
	workspaceId: "proj-1",
	kanbanColumn: "building",
	workspaceName: "my-app",
	title: "do the thing",
	provider: "claude-code",
	kind: "worker",
	branch: "ao/sess-1",
	status: "working",
	updatedAt: "2026-06-10T00:00:00Z",
	prs: [],
} satisfies WorkspaceSession;

export const orchestrator = {
	...worker,
	id: "sess-orch",
	title: "orchestrate",
	kind: "orchestrator",
} satisfies WorkspaceSession;

beforeEach(() => {
	getMock.mockClear();
	postMock.mockReset();
	postMock.mockResolvedValue({ data: {} });
	terminalError.value = undefined;
	terminalState.value = "idle";
	replaySettled.value = true;
	hasAttached.value = false;
	terminalLinkHandler = undefined;
	terminalSessionOptions.length = 0;
	attachMock.mockClear();
	prepareForActivationMock.mockReset();
	prepareForActivationMock.mockResolvedValue(undefined);
	requestActivationFocusMock.mockReset();
	sendUserInputMock.mockReset();
	sendUserInputMock.mockReturnValue(true);
	xtermMounts.value = 0;
	xtermUnmounts.value = 0;
	xtermFocusRequests.value = 0;
	visibleContentCallback.value = undefined;
	useUiStore.setState({ inspectorSessions: {} });
});



export function renderPane(
	session?: WorkspaceSession,
	inputRequest?: { id: number; data: string },
	onInputRequestResult?: (id: number, accepted: boolean) => void,
	terminalTarget?: TerminalTarget,
) {
	const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	const previousTallpine = window.tallpine;
	window.tallpine = {} as typeof window.tallpine;
	const result = render(
		<QueryClientProvider client={queryClient}>
			<TooltipProvider>
				<TerminalPane
					daemonReady
					fontSize={12}
					inputRequest={inputRequest}
					onInputRequestResult={onInputRequestResult}
					session={session}
					terminalTarget={terminalTarget}
					theme="dark"
				/>
			</TooltipProvider>
		</QueryClientProvider>,
	);
	return {
		...result,
		queryClient,
		restore: () => {
			window.tallpine = previousTallpine;
		},
	};
}

export function workspaceWithSessions(sessions: WorkspaceSession[]) {
	return [
		{
			id: "proj-1",
			name: "my-app",
			kind: "single_repo" as const,
			path: "/repo/my-app",
			type: "main" as const,
			sessions,
		},
	];
}

export function renderCachedPane({
	session,
	sessions,
	shellTerminals = [],
	terminalTarget,
	focusRequested = false,
	createMux,
}: {
	session?: WorkspaceSession;
	sessions: WorkspaceSession[];
	shellTerminals?: ShellTerminal[];
	terminalTarget?: TerminalTarget;
	focusRequested?: boolean;
	createMux?: () => TerminalMux;
}) {
	const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	queryClient.setQueryData(workspaceQueryKey, workspaceWithSessions(sessions));
	queryClient.setQueryData(shellTerminalsQueryKey, shellTerminals);
	const previousTallpine = window.tallpine;
	window.tallpine = {} as typeof window.tallpine;

	const tree = (nextSession?: WorkspaceSession, nextTarget?: TerminalTarget, showPane = true) => (
		<QueryClientProvider client={queryClient}>
			<TooltipProvider>
				<TerminalCacheProvider daemonReady theme="dark">
					{showPane ? (
						<TerminalPane
							daemonReady
							fontSize={12}
							session={nextSession}
							terminalTarget={nextTarget}
							theme="dark"
							focusRequested={focusRequested}
							createMux={createMux}
						/>
					) : (
						<div data-testid="away" />
					)}
				</TerminalCacheProvider>
			</TooltipProvider>
		</QueryClientProvider>
	);
	const result = render(tree(session, terminalTarget));
	return {
		...result,
		queryClient,
		show: (nextSession?: WorkspaceSession, nextTarget?: TerminalTarget) =>
			result.rerender(tree(nextSession, nextTarget)),
		restore: () => {
			window.tallpine = previousTallpine;
		},
	};
}

export function activeXterm(): HTMLElement {
	return within(screen.getByTestId("session-terminal-slot")).getByTestId("xterm");
}

export { attachMock, postMock, prepareForActivationMock, requestActivationFocusMock, sendUserInputMock, terminalError, terminalState, replaySettled, hasAttached, terminalSessionOptions, xtermMounts, xtermUnmounts, xtermFocusRequests, visibleContentCallback };
