import { WIRE, apiErrorCodeMock, apiErrorMessageMock, getMock, patchMock, postMock, wrapper } from "./useConversation.test.setup";
import { render, renderHook, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import {
	clearConversationProviderCatalogs,
	conversationConfigOptionsQueryKey,
	useConversation,
	useConversationCommands,
	useConversationConfigOptions,
	useConversationSkills,
	toSnapshot,
} from "./conversation";
import { ChatWorkspace } from "../components/chat/ChatWorkspace";
import { TooltipProvider } from "../components/ui/tooltip";

it("preserves queued-edit API error codes for delivery recovery", async () => {
	const refusal = { code: "CHAT_QUEUED_EDIT_CONFLICT", message: "Queued message changed" };
	postMock.mockResolvedValue({ data: undefined, error: refusal });
	const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });
	await expect(result.current.editQueuedTurn("queued-1", "edited")).rejects.toBe(refusal);
});

it("persists and cancels auto-resume for the selected failed turn", async () => {
	patchMock.mockResolvedValue({ error: undefined });
	const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });
	await act(async () => { await result.current.retryControl.setAutoResume("limited-1", true); });
	expect(patchMock).toHaveBeenLastCalledWith(
		"/api/v1/sessions/{sessionId}/conversation/turns/{turnId}/auto-resume",
		{ params: { path: { sessionId: "tallpine-1", turnId: "limited-1" } }, body: { enabled: true } },
	);
	await act(async () => { await result.current.retryControl.setAutoResume("limited-1", false); });
	expect(patchMock).toHaveBeenLastCalledWith(
		"/api/v1/sessions/{sessionId}/conversation/turns/{turnId}/auto-resume",
		{ params: { path: { sessionId: "tallpine-1", turnId: "limited-1" } }, body: { enabled: false } },
	);
	expect(postMock).not.toHaveBeenCalled();
});

it("shows scheduling errors only for the session that requested auto-resume", async () => {
	const refusal = { message: "Reset time is unavailable" };
	patchMock.mockResolvedValue({ error: refusal });
	apiErrorMessageMock.mockReturnValue("Reset time is unavailable");
	const queryClient = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
	const stableWrapper = ({ children }: { children: ReactNode }) =>
		<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
	const { result, rerender } = renderHook(({ sessionId }) => useConversationCommands(sessionId), {
		wrapper: stableWrapper, initialProps: { sessionId: "tallpine-1" },
	});
	await act(async () => {
		await expect(result.current.retryControl.setAutoResume("limited-1", true)).rejects.toBe(refusal);
	});
	await waitFor(() => expect(result.current.retryControl.autoResumeError).toBe("Reset time is unavailable"));
	expect(result.current.retryControl.autoResumeTurnId).toBe("limited-1");
	rerender({ sessionId: "tallpine-2" });
	expect(result.current.retryControl.autoResumeError).toBeUndefined();
	expect(result.current.retryControl.autoResumeTurnId).toBeUndefined();
});

it("renders a retained-history boundary between exchanges from the daemon snapshot", async () => {
	getMock.mockResolvedValue({ data: {
		...WIRE, controller: "ready", turns: [], modelReroute: undefined, account: undefined,
		latestSequence: 3,
		messages: [
			{ id: "old", sequence: 1, revision: 1, role: "assistant", origin: "provider", text: "Earlier context answer", streaming: false, createdAt: "2026-09-13T00:00:00Z" },
			{ id: "new", sequence: 3, revision: 1, role: "assistant", origin: "provider", text: "Independent context answer", streaming: false, createdAt: "2026-09-13T00:02:00Z" },
		],
		activities: [{ id: "boundary", sequence: 2, revision: 1, kind: "system", status: "completed",
			summary: "Native conversation changed. Earlier messages are retained; continuity with this agent's context is not verified.",
			detail: { event: "context.boundary", reason: "native_terminal_handoff" }, createdAt: "2026-09-13T00:01:00Z" }],
	}, error: undefined });
	function LiveConversation() {
		const { snapshot } = useConversation("tallpine-1");
		return snapshot ? <TooltipProvider><ChatWorkspace snapshot={snapshot} /></TooltipProvider> : null;
	}
	render(<LiveConversation />, { wrapper });
	const boundary = await screen.findByText(/continuity with this agent's context is not verified/);
	const old = screen.getByText("Earlier context answer");
	const current = screen.getByText("Independent context answer");
	expect(old.compareDocumentPosition(boundary) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0);
	expect(boundary.compareDocumentPosition(current) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0);
	expect(screen.getAllByText(/Native conversation changed/)).toHaveLength(1);
});

describe("provider catalog controller epochs", () => {
	it("discards a config mutation response from before switch admission", async () => {
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		const queryKey = conversationConfigOptionsQueryKey("tallpine-1");
		queryClient.setQueryData(queryKey, [{ id: "model", currentValue: "source" }]);
		let resolvePatch!: (value: {
			data: { options: Array<{ id: string; currentValue: string }> };
			error: undefined;
		}) => void;
		patchMock.mockReturnValue(
			new Promise((resolve) => {
				resolvePatch = resolve;
			}),
		);
		const Wrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const { result } = renderHook(() => useConversationConfigOptions("tallpine-1", false), {
			wrapper: Wrapper,
		});

		let mutation!: Promise<unknown>;
		act(() => {
			mutation = result.current.setOption("model", { value: "source-next" });
		});
		await waitFor(() => expect(patchMock).toHaveBeenCalledOnce());
		act(() => clearConversationProviderCatalogs(queryClient, "tallpine-1"));
		expect(queryClient.getQueryData(queryKey)).toBeUndefined();

		resolvePatch({
			data: { options: [{ id: "model", currentValue: "source-next" }] },
			error: undefined,
		});
		await act(async () => mutation);

		expect(queryClient.getQueryData(queryKey)).toBeUndefined();
	});
});

describe("useConversation snapshot mapping", () => {
	it("maps branch metadata and lightweight prompt content", async () => {
		getMock.mockResolvedValue({
			data: {
				...WIRE,
				activeBranchId: "branch-child",
				branchedFromEarlierMessage: true,
				branchMaterialization: {
					strategy: "approximate_context",
					replayTruncated: true,
				},
				branchPoints: [
					{
						turnId: "turn-1",
						position: 2,
						total: 3,
						previousBranchId: "branch-previous",
						nextBranchId: "branch-next",
					},
				],
				messages: [
					{
						id: "message-1",
						turnId: "turn-1",
						sequence: 1,
						revision: 1,
						role: "user",
						origin: "human",
						text: "inspect this",
						streaming: false,
						createdAt: "2026-08-03T00:00:00Z",
						editAvailable: true,
						content: [
							{ type: "image", mimeType: "image/png" },
							{ type: "resource", name: "notes.md", uri: "file:///notes.md" },
						],
					},
				],
			},
			error: undefined,
		});

		const { result } = renderHook(() => useConversation("tallpine-1"), { wrapper });
		await waitFor(() => expect(result.current.snapshot).toBeDefined());

		expect(result.current.snapshot).toMatchObject({
			activeBranchId: "branch-child",
			branchedFromEarlierMessage: true,
			branchMaterialization: {
				strategy: "approximate_context",
				replayTruncated: true,
			},
			branchPoints: [{ turnId: "turn-1", position: 2, total: 3 }],
		});
		expect(result.current.snapshot!.items[0]).toMatchObject({
			editAvailable: true,
			content: [
				{ type: "image", mimeType: "image/png" },
				{ type: "resource", name: "notes.md", uri: "file:///notes.md" },
			],
		});
	});

	it("maps the provider state the timeline cannot express", async () => {
		getMock.mockResolvedValue({ data: WIRE, error: undefined });

		const { result } = renderHook(() => useConversation("tallpine-1"), { wrapper });
		await waitFor(() => expect(result.current.snapshot).toBeDefined());
		const snapshot = result.current.snapshot!;

		expect(snapshot.modelReroute).toEqual({
			fromModel: "gpt-5.6-terra",
			toModel: "gpt-5.6-terra-mini",
			reason: "at capacity",
			providerTurnId: "prov-1",
			at: "2026-08-03T00:00:01Z",
		});
		expect(snapshot.account?.reauthRequiredAt).toBe("2026-08-03T00:00:02Z");
		expect(snapshot.account?.authenticationState).toBe("required");
		expect(snapshot.account?.authFailureId).toBe("auth-failure-1");
		expect(snapshot.account?.lastAuthFailureReason).toBe("expired");
		expect(snapshot.threadState).toEqual({
			status: "system_error",
			waitingOn: ["user_input"],
			archivedAt: undefined,
			closedAt: undefined,
		});
		expect(snapshot.mcpServers).toHaveLength(2);
		expect(snapshot.turns[0]!.plan?.steps).toEqual([
			{ text: "one", status: "completed" },
			{ text: "two", status: "in_progress" },
		]);
		expect(snapshot.turns[0]!.plan?.spansTurns).toBe(true);
	});

	it("maps retry lineage and durable prompt facts from the daemon", async () => {
		getMock.mockResolvedValue({
			data: {
				...WIRE,
				turns: [
					{
						...WIRE.turns[0],
						retryOfTurnId: "turn-source",
						hasRetryAttempt: true,
						hasHumanPrompt: true,
					},
				],
			},
			error: undefined,
		});

		const { result } = renderHook(() => useConversation("tallpine-1"), { wrapper });
		await waitFor(() => expect(result.current.snapshot).toBeDefined());

		expect(result.current.snapshot!.turns[0]).toMatchObject({
			retryOfTurnId: "turn-source",
			hasRetryAttempt: true,
			hasHumanPrompt: true,
		});
	});

	it("maps absolute reset and durable auto-resume state from the daemon", () => {
		const usageLimit = { resetsAt: "2026-10-14T16:50:00Z", autoResume: true, resumeError: "Could not wake the agent" };
		const snapshot = toSnapshot({
			conversationId: "conv-1", sessionId: "tallpine-1", mode: "chat", controller: "ready", latestSequence: 1,
			continueTurnId: "",
			branchedFromEarlierMessage: false, hasMoreBefore: false, nativeForkAvailableAfterSequence: 0,
			settings: {}, messages: [], activities: [],
			turns: [{ id: "limited", requestedAt: "2026-10-14T16:00:00Z", state: "failed", usageLimit }],
		});
		expect(snapshot.turns[0]?.usageLimit).toEqual(usageLimit);
	});

	// Absent must stay absent: a client has to tell "the provider said nothing" from
	// "the provider said everything is fine".
	it("leaves the new fields undefined when the daemon omits them", async () => {
		getMock.mockResolvedValue({
			data: { ...WIRE, modelReroute: undefined, account: undefined, threadState: undefined, mcpServers: [] },
			error: undefined,
		});

		const { result } = renderHook(() => useConversation("tallpine-1"), { wrapper });
		await waitFor(() => expect(result.current.snapshot).toBeDefined());

		expect(result.current.snapshot!.modelReroute).toBeUndefined();
		expect(result.current.snapshot!.account).toBeUndefined();
		expect(result.current.snapshot!.threadState).toBeUndefined();
		expect(result.current.snapshot!.mcpServers).toBeUndefined();
	});
});

describe("useConversationSkills polling", () => {
	function skillsWrapper(queryClient: QueryClient) {
		return function Wrapper({ children }: { children: ReactNode }) {
			return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
		};
	}

	it("stops polling while the controller is not ready", async () => {
		vi.useFakeTimers();
		try {
			// The daemon answers 409 CHAT_CONTROLLER_NOT_READY while no live controller
			// owns the session. A fixed-interval poll would re-request the catalog every
			// minute for as long as the surface stayed mounted, turning one readiness
			// conflict into a steady stream of 409s.
			apiErrorCodeMock.mockReturnValue("CHAT_CONTROLLER_NOT_READY");
			getMock.mockResolvedValue({ error: { code: "CHAT_CONTROLLER_NOT_READY" } });
			const queryClient = new QueryClient({
				defaultOptions: { queries: { retry: false } },
			});

			renderHook(() => useConversationSkills("tallpine-skills", true), {
				wrapper: skillsWrapper(queryClient),
			});

			await act(async () => {
				await vi.advanceTimersByTimeAsync(0);
			});
			expect(getMock).toHaveBeenCalledTimes(1);

			await act(async () => {
				await vi.advanceTimersByTimeAsync(5 * 60_000);
			});
			// No further requests: the readiness conflict backs the poll off entirely.
			expect(getMock).toHaveBeenCalledTimes(1);
		} finally {
			vi.useRealTimers();
		}
	});

	it("keeps polling once the catalog loads", async () => {
		vi.useFakeTimers();
		try {
			// An empty catalog is a real answer, not a failure: polling continues so a
			// skill published later becomes visible without a second event channel.
			getMock.mockResolvedValue({ data: { skills: [] } });
			const queryClient = new QueryClient({
				defaultOptions: { queries: { retry: false } },
			});

			renderHook(() => useConversationSkills("tallpine-skills-ok", true), {
				wrapper: skillsWrapper(queryClient),
			});

			await act(async () => {
				await vi.advanceTimersByTimeAsync(0);
			});
			expect(getMock).toHaveBeenCalledTimes(1);

			await act(async () => {
				await vi.advanceTimersByTimeAsync(60_000);
			});
			expect(getMock).toHaveBeenCalledTimes(2);
		} finally {
			vi.useRealTimers();
		}
	});
});


describe("toSnapshot", () => {
	it.each([
		{ action: "accept", content: { question_0: "keep", question_0_custom: "Tell me the names first" }, expectedAction: "accept" },
		{ action: "decline", content: undefined, expectedAction: "decline" },
		{ action: "cancel", content: undefined, expectedAction: "cancel" },
		{ action: "unknown", content: {}, expectedAction: undefined },
	])("decodes structured input resolution $action from persisted activity details", ({ action, content, expectedAction }) => {
		const snapshot = toSnapshot({
			conversationId: "c1", sessionId: "s1", harness: "claude-code", mode: "chat", controller: "ready",
			latestSequence: 1, oldestSequence: 1, hasMoreBefore: false, turns: [], messages: [], settings: {},
			branchedFromEarlierMessage: false, continueTurnId: "", nativeForkAvailableAfterSequence: 0,
			activities: [{
				kind: "activity", id: "input-1", sequence: 1, revision: 1, activityKind: "user_input",
				status: "resolved", summary: "Choose worktrees", createdAt: "2026-10-19T00:00:00Z",
				detail: { action, content },
			}],
		});
		const item = snapshot.items[0];
		if (item?.kind !== "activity") throw new Error("missing input activity");
		expect(item.inputResponse?.action).toBe(expectedAction);
		if (expectedAction) expect(item.inputResponse?.content).toEqual(content);
	});

	it("keeps the sender's clientMessageId on a user message so its echo can be matched", () => {
		const snapshot = toSnapshot({
			conversationId: "c1",
			sessionId: "s1",
			harness: "claude-code",
			mode: "chat",
			controller: "ready",
			latestSequence: 1,
			turns: [],
			messages: [
				{
					kind: "message",
					id: "m1",
					turnId: "t1",
					sequence: 1,
					revision: 0,
					role: "user",
					origin: "human",
					text: "hi",
					clientMessageId: "client-1",
					editAvailable: true,
					streaming: false,
					createdAt: "2026-10-08T00:00:00Z",
				},
			],
			activities: [],
		} as unknown as Parameters<typeof toSnapshot>[0]);

		const message = snapshot.items.find((item) => item.kind === "message");
		expect(message).toMatchObject({ id: "m1", clientMessageId: "client-1" });
	});
});
