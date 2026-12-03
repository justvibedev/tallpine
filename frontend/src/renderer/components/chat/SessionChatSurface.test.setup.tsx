import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { afterEach, beforeEach, vi } from "vitest";
import type { ChatConfigOption, ChatModel, ConversationSnapshot } from "@tallpine/shared/chat/conversation-snapshot";
import type { WorkspaceSession } from "../../types/workspace";
import { useUiStore } from "../../stores/ui-store";
import type { AgentSwitchProps } from "./AgentSwitchPicker";

export const LINK = "http://localhost:5173";
export const REPORT_LINK = "reports/new-report.html";

export function snapshotFor(sessionId: string): ConversationSnapshot & { capabilities: string[] } {
	return {
		activeBranchId: "branch-root",
		branchPoints: [],
		capabilities: [],
		conversationId: `conv-${sessionId}`,
		sessionId,
		harness: "codex",
		mode: "chat",
		controller: { state: "ready" },
		items: [],
		turns: [],
		settings: {},
		mcpServers: [],
		oldestSequence: 0,
		latestSequence: 0,
		hasMoreBefore: false,
	};
}

const {
	catalogObserverState,
	clearCatalogsMock,
	getMock,
	invalidateCatalogsMock,
	postMock,
	providerSwitchMock,
	workspacePathsState,
	conversationState,
	conversationCommandState,
} = vi.hoisted(() => ({
	catalogObserverState: { enabled: [] as boolean[] },
	clearCatalogsMock: vi.fn(),
	getMock: vi.fn(),
	invalidateCatalogsMock: vi.fn(),
	postMock: vi.fn(),
	providerSwitchMock: vi.fn(),
	workspacePathsState: { paths: [] as string[] },
	conversationCommandState: {
		busy: false,
		send: vi.fn(),
		chooseSettings: vi.fn(),
		pendingAcceptedTurnId: undefined as string | undefined,
		acknowledgeAcceptedTurn: vi.fn(),
		echoBeforeSend: vi.fn(),
		dropEcho: vi.fn(),
	},
	conversationState: {
		snapshot: { capabilities: [] } as
			| (Partial<ConversationSnapshot> & { capabilities: string[] })
			| undefined,
		isLoading: false,
		unavailable: undefined as { message: string } | undefined,
		error: undefined as string | undefined,
		hasOlder: false,
		isLoadingOlder: false,
		loadOlder: vi.fn(),
	},
}));

const switchFailure = vi.hoisted(() => ({
	ProviderSwitchFailed: class ProviderSwitchFailed extends Error {
		constructor(readonly reason: unknown) {
			super("switch failed");
		}
	},
}));

const configState = vi.hoisted(() => ({
	options: [] as ChatConfigOption[], loaded: false, error: undefined as string | undefined,
}));

const sideMocks = vi.hoisted(() => ({
	create: vi.fn(),
	send: vi.fn(),
	show: vi.fn(),
	addReference: vi.fn(),
	sides: [] as { hasWork: boolean }[],
	agentSwitch: undefined as AgentSwitchProps | undefined,
	workspaceSend: undefined as
		| undefined
		| ((text: string, attachments: undefined, clientMessageId: string) => Promise<void>),
}));
vi.mock("./IndependentSideChats", () => ({
	useIndependentSideChats: () => ({ ...sideMocks, panel: null, activeId: "existing-side" }),
}));

vi.mock("../../lib/api-client", () => ({
	apiClient: { GET: getMock, POST: postMock },
	getApiBaseUrl: () => "",
	hasTrustedApiBaseUrl: () => true,
	subscribeApiBaseUrl: () => () => {},
	apiErrorMessage: (_error: unknown, fallback: string) => fallback,
}));

// Every agent's permission modes are known, as once the daemon has answered, unless a test says not.
const permissionModesState = vi.hoisted(() => ({ known: true }));
vi.mock("../../hooks/useChatPermissionModes", () => ({
	useChatPermissionModes: (_hostId: string | undefined, harness: string | undefined) =>
		harness && permissionModesState.known ? new Map([[harness, ["default", "accept-edits", "bypass-permissions"]]]) : undefined,
}));

vi.mock("../../hooks/conversation", () => ({
	ProviderSwitchFailed: switchFailure.ProviderSwitchFailed,
	clearConversationProviderCatalogs: clearCatalogsMock,
	conversationQueryKey: (sessionId: string) => ["conversation", sessionId],
	invalidateConversationProviderCatalogs: invalidateCatalogsMock,
	useConversation: (sessionId: string) => ({
		...conversationState,
		snapshot: conversationState.snapshot
			? { ...snapshotFor(sessionId), ...conversationState.snapshot }
			: undefined,
	}),
	useConversationCommands: () => conversationCommandState,
	useProviderSwitchCommand: () => ({
		mutateAsync: providerSwitchMock,
		isPending: false,
		error: null,
		reset: vi.fn(),
	}),
	useConversationConfigOptions: vi.fn((_sessionId: string, enabled: boolean) => {
		catalogObserverState.enabled.push(enabled);
		return configState;
	}),
	useConversationModels: vi.fn(() => ({ models: [], loaded: true })),
	useConversationSkills: vi.fn(() => ({ skills: [] })),
	useStageAttachments: () => undefined,
	useWorkspaceFilePaths: () => ({ paths: workspacePathsState.paths, truncated: false }),
}));

vi.mock("./ChatWorkspace", async () => {
	const { useState } = await vi.importActual<typeof import("react")>("react");
	const { TurnSettingsBar } = await vi.importActual<typeof import("./TurnSettingsBar")>("./TurnSettingsBar");
	return {
		CONTINUE_STOPPED_TURN_PROMPT: "Continue from where you stopped.",
		continuableTurnId: (snapshot: ConversationSnapshot) => snapshot.continueTurnId ?? "",
		ChatWorkspace: ({
			agentSwitch,
			agentInputDisabled,
			headerActions,
			sessionTabAction,
			newWorkDisabled,
			onLinkOpen,
			onRememberPermissions,
			onChooseSettings,
			onContinueTurn,
			configOptionError,
			configOptions,
			models,
			promptSuggestion,
			snapshot,
			shellTarget,
			onSend,
			composerNotice,
		}: {
			onSend: typeof sideMocks.workspaceSend;
			composerNotice?: ReactNode;
			agentSwitch?: AgentSwitchProps;
			agentInputDisabled?: boolean;
			headerActions?: ReactNode;
			sessionTabAction?: ReactNode;
			newWorkDisabled?: boolean;
			onLinkOpen?: (url: string) => void;
			onRememberPermissions?: unknown;
			onChooseSettings?: unknown;
			onContinueTurn?: () => Promise<unknown> | void;
			configOptionError?: string;
			configOptions?: ChatConfigOption[];
			models: ChatModel[];
			promptSuggestion?: { id: string; text: string };
			snapshot: Pick<ConversationSnapshot, "sessionId" | "harness" | "settings">;
			shellTarget?: { handleId: string };
		}) => {
			sideMocks.workspaceSend = onSend;
			sideMocks.agentSwitch = agentSwitch;
			const [mountedSessionId] = useState(snapshot.sessionId);
			return (
				<div>
					<div
						data-testid="chat-agent-input"
						data-disabled={agentInputDisabled ? "true" : "false"}
					/>
					<div
						data-testid="chat-new-work"
						data-disabled={newWorkDisabled ? "true" : "false"}
					/>
					{snapshot.sessionId ? <div>Mounted {mountedSessionId}</div> : null}
					{snapshot.sessionId ? <div>Rendered {snapshot.sessionId}</div> : null}
					{composerNotice}
					<div data-testid="remember-available">{String(Boolean(onRememberPermissions))}</div>
					<div data-testid="turn-settings-available">{String(Boolean(onChooseSettings))}</div>
					<div data-testid="config-option-error">{configOptionError}</div>
					{configOptions?.map((option) => (
						<div key={option.id} data-testid={`config-option-${option.id}`}>
							{option.choices.map((choice) => choice.value).join(",")}
						</div>
					))}
					{snapshot.harness === "claude-code" && <TurnSettingsBar models={models} settings={snapshot.settings} harness={snapshot.harness} configOptions={configOptions} onChangeConfigOption={() => {}} />}
					<div data-testid="prompt-suggestion">{promptSuggestion?.text}</div>
					<button type="button" onClick={() => { void Promise.resolve(onContinueTurn?.()).catch(() => {}); }}>Continue test turn</button>
					{headerActions}
					{sessionTabAction}
					<button type="button" onClick={() => onLinkOpen?.(LINK)}>
						Open chat link
					</button>
					<button type="button" onClick={() => onLinkOpen?.(REPORT_LINK)}>
						Open report link
					</button>
					{shellTarget ? <div data-testid="shell-target">{shellTarget.handleId}</div> : null}
				</div>
			);
		},
	};
});

export const session = {
	id: "sess-1",
	workspaceId: "proj-1",
	kanbanColumn: "building",
	workspaceName: "my-app",
	title: "chat worker",
	provider: "codex",
	kind: "worker",
	mode: "chat",
	status: "working",
	updatedAt: "2026-08-08T00:00:00Z",
	prs: [],
} satisfies WorkspaceSession;

export function Wrapper({ client, children }: { client: QueryClient; children: ReactNode }) {
	return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
}

beforeEach(() => {
	workspacePathsState.paths = [];
	configState.options = [];
	configState.loaded = false;
	configState.error = undefined;
	permissionModesState.known = true;
	getMock.mockReset().mockImplementation(async () => ({
		data: {},
		error: undefined,
		response: { status: 200 },
	}));
	postMock.mockReset().mockResolvedValue({ data: {}, error: undefined });
	providerSwitchMock.mockReset().mockResolvedValue({});
	sideMocks.agentSwitch = undefined;
	clearCatalogsMock.mockReset();
	invalidateCatalogsMock.mockReset();
	conversationState.snapshot = { capabilities: [] };
	conversationState.isLoading = false;
	conversationState.unavailable = undefined;
	conversationState.error = undefined;
	conversationState.hasOlder = false;
	conversationState.isLoadingOlder = false;
	conversationState.loadOlder = vi.fn();
	conversationCommandState.send = vi.fn().mockResolvedValue({});
	conversationCommandState.busy = false;
	conversationCommandState.pendingAcceptedTurnId = undefined;
	conversationCommandState.acknowledgeAcceptedTurn.mockReset();
	conversationCommandState.echoBeforeSend.mockReset();
	conversationCommandState.dropEcho.mockReset();
	catalogObserverState.enabled = [];
	useUiStore.setState({ inspectorSessions: {} });
});

afterEach(() => {
	vi.useRealTimers();
});

export { clearCatalogsMock, getMock, postMock, providerSwitchMock, workspacePathsState, conversationState, conversationCommandState, switchFailure, configState, sideMocks, permissionModesState };
