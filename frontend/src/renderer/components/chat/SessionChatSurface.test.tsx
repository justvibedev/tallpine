import { Wrapper, clearCatalogsMock, configState, conversationCommandState, conversationState, permissionModesState, postMock, providerSwitchMock, session, sideMocks, snapshotFor, switchFailure } from "./SessionChatSurface.test.setup";
import { QueryClient } from "@tanstack/react-query";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useUiStore } from "../../stores/ui-store";
import { useConversationConfigOptions, useConversationModels, useConversationSkills } from "../../hooks/conversation";
import { SessionChatSurface } from "./SessionChatSurface";

describe("SessionChatSurface pending switch effort", () => {
	it.each([
		{ harness: "codex", effort: undefined, shownEffort: "low", expected: "low" },
		{ harness: "codex", effort: "high", shownEffort: "low", expected: "high" },
		{ harness: "cursor", effort: undefined, shownEffort: "high", expected: undefined },
	])("sends $harness effort $expected from the pending picker", async ({ harness, effort, shownEffort, expected }) => {
		conversationState.snapshot = { ...snapshotFor(session.id), harness: "claude-code" };
		render(<Wrapper client={new QueryClient()}><SessionChatSurface session={session} /></Wrapper>);
		await act(async () => {
			sideMocks.agentSwitch?.onPendingChange({ harness, model: "chosen-model", effort, shownEffort });
		});
		await act(async () => {
			await sideMocks.workspaceSend?.("Recall the code word.", undefined, "switch-message");
		});
		// The switch and the message go out in one request.
		expect(conversationCommandState.send).toHaveBeenCalledWith(expect.objectContaining({
			text: "Recall the code word.",
			clientMessageId: "switch-message",
			providerSwitch: expect.objectContaining({ targetHarness: harness, effort: expected }),
		}));
		expect(providerSwitchMock).not.toHaveBeenCalled();
	});

	it("drops a picked agent when another tab of the session comes to the front", async () => {
		conversationState.snapshot = { ...snapshotFor(session.id), harness: "claude-code" };
		const client = new QueryClient();
		const view = render(<Wrapper client={client}><SessionChatSurface session={session} /></Wrapper>);
		await act(async () => {
			sideMocks.agentSwitch?.onPendingChange({ harness: "codex" });
		});
		expect(sideMocks.agentSwitch?.pending).toEqual({ harness: "codex" });
		view.rerender(<Wrapper client={client}><SessionChatSurface session={session} shellTarget={{ kind: "shell", handleId: "shell-1", generation: "generation-1", title: "Shell" }} /></Wrapper>);
		view.rerender(<Wrapper client={client}><SessionChatSurface session={session} /></Wrapper>);
		expect(sideMocks.agentSwitch?.pending).toBeUndefined();
	});

	it("sends nothing with a switch until the agent's permission modes are known", async () => {
		permissionModesState.known = false;
		conversationState.snapshot = { ...snapshotFor(session.id), harness: "codex" };
		conversationCommandState.send = vi.fn().mockResolvedValue({});
		render(<Wrapper client={new QueryClient()}><SessionChatSurface session={session} /></Wrapper>);
		await act(async () => {
			sideMocks.agentSwitch?.onPendingChange({ harness: "pi" });
		});
		let failure: unknown;
		await act(async () => {
			await sideMocks.workspaceSend?.("Only edit after approval", undefined, "permission-race").catch((error) => { failure = error; });
		});
		// The bar may still show the chat's mode, which Pi does not run in.
		expect(conversationCommandState.send).not.toHaveBeenCalled();
		expect(failure).toMatchObject({ code: "AGENT_SWITCH_FAILED" });
		expect(sideMocks.agentSwitch?.pending).toEqual({ harness: "pi" });
	});

	it("reports a refused switch as a switch failure, so the draft stays editable", async () => {
		conversationState.snapshot = { ...snapshotFor(session.id), harness: "claude-code" };
		conversationCommandState.send = vi.fn().mockRejectedValue(new switchFailure.ProviderSwitchFailed({ code: "PROVIDER_SWITCH_busy" }));
		render(<Wrapper client={new QueryClient()}><SessionChatSurface session={session} /></Wrapper>);
		await act(async () => {
			sideMocks.agentSwitch?.onPendingChange({ harness: "codex", model: "chosen-model" });
		});
		let failure: unknown;
		await act(async () => {
			await sideMocks.workspaceSend?.("Recall the code word.", undefined, "switch-message").catch((error) => { failure = error; });
		});
		expect(failure).toMatchObject({ code: "AGENT_SWITCH_FAILED" });
		expect(await screen.findByText("Couldn't switch agent")).toBeInTheDocument();
		// The previous agent keeps the chat, so the composer shows it again.
		expect(sideMocks.agentSwitch?.pending).toBeUndefined();
	});

	it("drops the outgoing agent's cached models when the chat's agent changes elsewhere", () => {
		conversationState.snapshot = { ...snapshotFor(session.id), harness: "claude-code" };
		const client = new QueryClient();
		const view = render(<Wrapper client={client}><SessionChatSurface session={session} /></Wrapper>);
		expect(clearCatalogsMock).not.toHaveBeenCalled();
		// Switched from another window: this one only sees the new agent.
		conversationState.snapshot = { ...snapshotFor(session.id), harness: "codex" };
		view.rerender(<Wrapper client={client}><SessionChatSurface session={{ ...session }} /></Wrapper>);
		expect(clearCatalogsMock).toHaveBeenCalledWith(client, session.id, undefined);
	});

	it("keeps the pick when a switch got no clear answer, until the chat shows its agent", async () => {
		conversationState.snapshot = { ...snapshotFor(session.id), harness: "claude-code" };
		conversationCommandState.send = vi.fn().mockRejectedValue(new TypeError("Failed to fetch"));
		const client = new QueryClient();
		const view = render(<Wrapper client={client}><SessionChatSurface session={session} /></Wrapper>);
		await act(async () => {
			sideMocks.agentSwitch?.onPendingChange({ harness: "codex" });
		});
		await act(async () => {
			await sideMocks.workspaceSend?.("Recall the code word.", undefined, "switch-message").catch(() => undefined);
		});
		// The daemon may not have switched, so a retry still asks for Codex.
		expect(sideMocks.agentSwitch?.pending).toEqual({ harness: "codex" });
		// It had: the chat now runs Codex, and the pick is done.
		// A new session object re-renders the memoized surface with the new snapshot.
		conversationState.snapshot = { ...snapshotFor(session.id), harness: "codex" };
		view.rerender(<Wrapper client={client}><SessionChatSurface session={{ ...session }} /></Wrapper>);
		conversationState.snapshot = { ...snapshotFor(session.id), harness: "claude-code" };
		view.rerender(<Wrapper client={client}><SessionChatSurface session={{ ...session }} /></Wrapper>);
		expect(sideMocks.agentSwitch?.pending).toBeUndefined();
	});

	it("sends a message with attachments and its switch in one request", async () => {
		conversationState.snapshot = { ...snapshotFor(session.id), harness: "claude-code" };
		render(<Wrapper client={new QueryClient()}><SessionChatSurface session={session} /></Wrapper>);
		await act(async () => {
			sideMocks.agentSwitch?.onPendingChange({ harness: "codex", model: "chosen-model" });
		});
		const attachments = [{ mimeType: "image/png", data: "AA==" }];
		await act(async () => {
			await (sideMocks.workspaceSend as unknown as (text: string, attachments: unknown[], id: string) => Promise<void>)?.(
				"Inspect this image.", attachments, "switch-message");
		});
		// No other switch can come between them and take the image.
		expect(conversationCommandState.send).toHaveBeenCalledWith(expect.objectContaining({
			text: "Inspect this image.",
			attachments,
			clientMessageId: "switch-message",
			providerSwitch: expect.objectContaining({ targetHarness: "codex" }),
		}));
		expect(providerSwitchMock).not.toHaveBeenCalled();
		expect(conversationCommandState.echoBeforeSend).not.toHaveBeenCalled();
	});
});

describe("SessionChatSurface prompt suggestions", () => {
	function settleConversation() {
		conversationState.snapshot = {
			...snapshotFor(session.id),
			turns: [{ id: "turn-1", state: "completed", requestedAt: "2026-10-12T00:00:00Z" }],
		};
		postMock.mockResolvedValue({ data: { turnId: "turn-1", prompt: "Explain the fix." } });
	}

	it("forwards a settled conversation suggestion and hides it while new work is fenced", async () => {
		settleConversation();
		const client = new QueryClient();
		const tree = (newWorkDisabled = false) =>
			<Wrapper client={client}><SessionChatSurface session={session} newWorkDisabled={newWorkDisabled} /></Wrapper>;
		const view = render(tree());
		await waitFor(() => expect(screen.getByTestId("prompt-suggestion")).toHaveTextContent("Explain the fix."));
		view.rerender(tree(true));
		expect(screen.getByTestId("prompt-suggestion")).toBeEmptyDOMElement();
		view.rerender(tree());
		expect(screen.getByTestId("prompt-suggestion")).toHaveTextContent("Explain the fix.");
		expect(postMock).toHaveBeenCalledOnce();
	});

	it("keeps an in-flight suggestion while a file pane temporarily hides the composer", async () => {
		settleConversation();
		let signal: AbortSignal | undefined;
		let resolve!: (value: unknown) => void;
		postMock.mockImplementation((_path, options: { signal: AbortSignal }) => {
			signal = options.signal;
			return new Promise((complete) => { resolve = complete; });
		});
		const client = new QueryClient();
		const tree = (workspaceFileActive = false) => <Wrapper client={client}><SessionChatSurface session={session} workspaceFileActive={workspaceFileActive} /></Wrapper>;
		const view = render(tree());
		await waitFor(() => expect(postMock).toHaveBeenCalledOnce());
		view.rerender(tree(true));
		expect(signal?.aborted).toBe(false);
		expect(screen.getByTestId("prompt-suggestion")).toBeEmptyDOMElement();
		await act(async () => resolve({ data: { turnId: "turn-1", prompt: "Explain the fix." } }));
		view.rerender(tree());
		await waitFor(() => expect(screen.getByTestId("prompt-suggestion")).toHaveTextContent("Explain the fix."));
		expect(postMock).toHaveBeenCalledOnce();
	});

	it.each([
		{ workspaceFileActive: true },
		{ workspaceActiveTabKey: "file:README.md" },
		{ reviewerChatSelected: true },
		{ reviewerTarget: { kind: "reviewer" as const, handleId: "review-1", harness: "codex", sessionId: session.id } },
		{ shellTarget: { kind: "shell" as const, handleId: "shell-1", generation: "generation-1", title: "Shell" } },
		{ controllerTransitioning: true },
		{ agentResuming: true },
	])("does not generate while the primary chat is inactive or blocked %#", (props) => {
		settleConversation();
		render(<Wrapper client={new QueryClient()}><SessionChatSurface session={session} {...props} /></Wrapper>);
		expect(postMock).not.toHaveBeenCalled();
		expect(screen.getByTestId("prompt-suggestion")).toBeEmptyDOMElement();
	});
});


describe("controller catalogs during an interface handoff", () => {
	it("hides a stale catalog error while a hibernated controller is offline", () => {
		configState.error = "the agent controller for this session is not running";
		conversationState.snapshot = { capabilities: ["config_options"], controller: { state: "hibernated" } };
		render(<Wrapper client={new QueryClient()}><SessionChatSurface session={session} /></Wrapper>);
		expect(screen.getByTestId("config-option-error")).toBeEmptyDOMElement();
	});

	it.each(["stopped", "connecting", "ready"] as const)("waits through handoff with a %s snapshot, then loads catalogs", (state) => {
		conversationState.snapshot = { capabilities: ["config_options"], controller: { state } };
		const client = new QueryClient();
		const { rerender } = render(<Wrapper client={client}><SessionChatSurface session={session} controllerTransitioning /></Wrapper>);
		for (const hook of [useConversationConfigOptions, useConversationModels, useConversationSkills]) {
			expect(hook).toHaveBeenLastCalledWith(session.id, false, undefined);
		}

		conversationState.snapshot = { capabilities: ["config_options"], controller: { state: "ready" } };
		rerender(<Wrapper client={client}><SessionChatSurface session={session} /></Wrapper>);
		for (const hook of [useConversationConfigOptions, useConversationModels, useConversationSkills]) {
			expect(hook).toHaveBeenLastCalledWith(session.id, true, undefined);
		}
	});

	it("does not poll an unavailable controller after a failed handoff", () => {
		conversationState.snapshot = { capabilities: ["config_options"], controller: { state: "stopped" } };
		render(<Wrapper client={new QueryClient()}><SessionChatSurface session={session} /></Wrapper>);
		for (const hook of [useConversationConfigOptions, useConversationModels, useConversationSkills]) {
			expect(hook).toHaveBeenLastCalledWith(session.id, false, undefined);
		}
	});
});

describe("project remembering waits for provider permissions", () => {
	it.each([undefined, "Catalog unavailable"])("withholds Remember when provider catalog is not known (%s)", (error) => {
		conversationState.snapshot = { capabilities: ["config_options"] };
		configState.error = error;
		render(<Wrapper client={new QueryClient()}><SessionChatSurface session={session} /></Wrapper>);
		expect(screen.getByTestId("remember-available")).toHaveTextContent("false");
	});

	it("allows remembering after a model-only catalog successfully loads", () => {
		conversationState.snapshot = { capabilities: ["config_options"] };
		const client = new QueryClient();
		const { rerender } = render(<Wrapper client={client}><SessionChatSurface session={session} /></Wrapper>);
		expect(screen.getByTestId("remember-available")).toHaveTextContent("false");
		configState.loaded = true;
		configState.options = [{ id: "model", name: "Model", category: "model", type: "select", choices: [] }];
		// The real query observer schedules this component when catalog data lands.
		// The lightweight hook mock has no subscription, so change the parent
		// session identity to model that notification through the memo boundary.
		rerender(<Wrapper client={client}><SessionChatSurface session={{ ...session }} /></Wrapper>);
		expect(screen.getByTestId("remember-available")).toHaveTextContent("true");
	});
});


describe("SessionChatSurface continuation identity", () => {
	it("starts a fresh intent when undo makes a previously continued stop eligible again", async () => {
		const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		conversationState.snapshot = { ...snapshotFor(session.id), continueTurnId: "stopped-1", latestSequence: 1 };
		const view = render(<Wrapper client={client}><SessionChatSurface session={session} /></Wrapper>);
		await userEvent.click(screen.getByRole("button", { name: "Continue test turn" }));
		const originalId = conversationCommandState.send.mock.calls[0]![0].clientMessageId;
		conversationState.snapshot = { ...snapshotFor(session.id), continueTurnId: "", latestSequence: 2 };
		view.rerender(<Wrapper client={client}><SessionChatSurface session={{ ...session }} /></Wrapper>);
		conversationState.snapshot = { ...snapshotFor(session.id), continueTurnId: "stopped-1", latestSequence: 2 };
		view.rerender(<Wrapper client={client}><SessionChatSurface session={{ ...session }} /></Wrapper>);
		await userEvent.click(screen.getByRole("button", { name: "Continue test turn" }));
		expect(conversationCommandState.send.mock.calls[1]![0].clientMessageId).not.toBe(originalId);
	});

	it("reuses an intent id after an ambiguous failure and changes it for a new stopped turn", async () => {
		const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		conversationState.snapshot = { ...snapshotFor(session.id), continueTurnId: "stopped-1" };
		conversationCommandState.send.mockRejectedValueOnce(new Error("response lost"));
		const view = render(<Wrapper client={client}><SessionChatSurface session={session} /></Wrapper>);
		await userEvent.click(screen.getByRole("button", { name: "Continue test turn" }));
		await userEvent.click(screen.getByRole("button", { name: "Continue test turn" }));
		const first = conversationCommandState.send.mock.calls[0]![0];
		const second = conversationCommandState.send.mock.calls[1]![0];
		expect(first.clientMessageId).toBeTruthy();
		expect(second.clientMessageId).toBe(first.clientMessageId);
		expect(first).toMatchObject({ text: "Continue from where you stopped.", continuation: true });
		conversationState.snapshot = { ...snapshotFor(session.id), continueTurnId: "stopped-2" };
		view.rerender(<Wrapper client={client}><SessionChatSurface session={{ ...session }} /></Wrapper>);
		await userEvent.click(screen.getByRole("button", { name: "Continue test turn" }));
		expect(conversationCommandState.send.mock.calls[2]![0].clientMessageId).not.toBe(first.clientMessageId);
	});
});

describe("side command routing", () => {
	beforeEach(() => {
		useUiStore.setState({ sideChats: true });
		conversationState.snapshot = { ...conversationState.snapshot, capabilities: ["resume"] };
	});
	afterEach(() => {
		useUiStore.setState({ sideChats: false });
	});

	it.each([
		["side chats are off", { sideChats: false }, "codex"],
	] as const)("sends /btw to the main chat when %s", async (_case, flags, provider) => {
		useUiStore.setState(flags);
		sideMocks.create.mockReset();
		const mainSend = conversationCommandState.send;
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		render(
			<Wrapper client={queryClient}>
				<SessionChatSurface session={{ ...session, provider }} />
			</Wrapper>,
		);
		await act(async () => {
			await sideMocks.workspaceSend!("/btw what is this?", undefined, "submission-main");
		});
		expect(sideMocks.create).not.toHaveBeenCalled();
		expect(mainSend).toHaveBeenCalledWith(expect.objectContaining({ text: "/btw what is this?", clientMessageId: "submission-main" }));
	});

	it.each(["btw", "side"])(
		"/%s creates a new side for every new submission and reuses a retry key",
		async (command) => {
			sideMocks.create.mockReset().mockImplementation(async (_excerpt, _force, key) => ({ id: `side-${key}` }));
			sideMocks.send.mockReset().mockResolvedValue(undefined);
			const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
			render(
				<Wrapper client={queryClient}>
					<SessionChatSurface session={session} />
				</Wrapper>,
			);
			await act(async () => {
				await sideMocks.workspaceSend!(`/${command} first`, undefined, "submission-1");
				await sideMocks.workspaceSend!(`/${command} second`, undefined, "submission-2");
				await sideMocks.workspaceSend!(`/${command} second`, undefined, "submission-2");
			});
			expect(sideMocks.create.mock.calls).toEqual([
				[undefined, true, "submission-1"],
				[undefined, true, "submission-2"],
				[undefined, true, "submission-2"],
			]);
			expect(sideMocks.send).toHaveBeenNthCalledWith(
				1,
				"side-submission-1",
				"first",
				undefined,
				undefined,
				true,
				"submission-1",
			);
			expect(sideMocks.send).toHaveBeenNthCalledWith(
				2,
				"side-submission-2",
				"second",
				undefined,
				undefined,
				true,
				"submission-2",
			);
		},
	);
	it.each(["btw", "side"])("preserves provider /%s when resume is unavailable", async (command) => {
		conversationState.snapshot = { ...conversationState.snapshot, capabilities: [] };
		sideMocks.create.mockReset();
		const mainSend = vi.fn().mockResolvedValue(undefined);
		(conversationCommandState as { send?: unknown }).send = mainSend;
		render(<Wrapper client={new QueryClient()}><SessionChatSurface session={session} /></Wrapper>);
		await act(async () => { await sideMocks.workspaceSend!(`/${command} question`, undefined, "provider-command"); });
		expect(sideMocks.create).not.toHaveBeenCalled();
		expect(mainSend).toHaveBeenCalledWith(expect.objectContaining({ text: `/${command} question` }));
		delete (conversationCommandState as { send?: unknown }).send;
	});
});

describe("SessionChatSurface startup recovery", () => {
	function conversationRefreshes(invalidate: { mock: { calls: unknown[][] } }) {
		return invalidate.mock.calls.filter(([filters]) =>
			JSON.stringify((filters as { queryKey?: unknown }).queryKey) === JSON.stringify(["conversation", session.id])).length;
	}

	it("refreshes the controller state when the daemon's recovery check settles", () => {
		const queryClient = new QueryClient();
		const invalidate = vi.spyOn(queryClient, "invalidateQueries");
		const tree = (statusReadiness: "checking" | "unavailable" | "ready") =>
			<Wrapper client={queryClient}><SessionChatSurface session={{ ...session, statusReadiness }} /></Wrapper>;
		const view = render(tree("unavailable"));
		view.rerender(tree("checking"));
		expect(conversationRefreshes(invalidate)).toBe(0);
		view.rerender(tree("ready"));
		expect(conversationRefreshes(invalidate)).toBe(1);
		view.rerender(tree("ready"));
		expect(conversationRefreshes(invalidate)).toBe(1);
	});

	it("leaves a session that was ready from the start alone", () => {
		const queryClient = new QueryClient();
		const invalidate = vi.spyOn(queryClient, "invalidateQueries");
		const view = render(<Wrapper client={queryClient}><SessionChatSurface session={{ ...session, statusReadiness: "ready" }} /></Wrapper>);
		view.rerender(<Wrapper client={queryClient}><SessionChatSurface session={{ ...session, statusReadiness: "ready" }} /></Wrapper>);
		expect(conversationRefreshes(invalidate)).toBe(0);
	});
});
