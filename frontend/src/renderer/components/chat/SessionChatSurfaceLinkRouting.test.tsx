import { LINK, REPORT_LINK, Wrapper, configState, conversationCommandState, conversationState, getMock, postMock, session, snapshotFor, workspacePathsState } from "./SessionChatSurface.test.setup";
import { QueryClient } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { WorkspaceSession } from "../../types/workspace";
import { useUiStore } from "../../stores/ui-store";
import { workspaceQueryKey } from "../../hooks/useWorkspaceQuery";
import { SessionChatSurface } from "./SessionChatSurface";

describe("SessionChatSurface link routing", () => {
	it("keeps orchestrator chat mounted until its conversation and provisioning are ready", () => {
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		const orchestrator = { ...session, kind: "orchestrator" as const, provisionState: "provisioning" as const };
		useUiStore.getState().setProjectProvisioning(session.workspaceId, true);
		conversationState.snapshot = undefined;
		conversationState.isLoading = true;
		const tree = (provisionState: "provisioning" | "ready" = "provisioning") =>
			<Wrapper client={queryClient}><SessionChatSurface session={{ ...orchestrator, provisionState }} /></Wrapper>;
		const view = render(tree());
		const mounted = screen.getByText(`Mounted ${session.id}`);
		expect(screen.queryByText("Loading conversation…")).not.toBeInTheDocument();
		view.rerender(tree("ready"));
		expect(useUiStore.getState().provisioningProjectIds.has(session.workspaceId)).toBe(true);
		conversationState.snapshot = snapshotFor(session.id);
		conversationState.isLoading = false;
		view.rerender(tree());
		expect(useUiStore.getState().provisioningProjectIds.has(session.workspaceId)).toBe(true);
		view.rerender(tree("ready"));
		expect(screen.getByText(`Mounted ${session.id}`)).toBe(mounted);
		expect(useUiStore.getState().provisioningProjectIds.has(session.workspaceId)).toBe(false);
	});

	it("releases project loading to show a failed orchestrator's retry UI", () => {
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		useUiStore.getState().setProjectProvisioning(session.workspaceId, true);
		conversationState.snapshot = snapshotFor(session.id);
		render(<Wrapper client={queryClient}><SessionChatSurface session={{ ...session, kind: "orchestrator", provisionState: "failed", provisionError: "branch already checked out" }} /></Wrapper>);
		expect(useUiStore.getState().provisioningProjectIds.has(session.workspaceId)).toBe(false);
	});

	it("keeps OpenCode approvals writable when its provider supplies Build/Plan mode", () => {
		conversationState.snapshot = { capabilities: ["config_options"], harness: "opencode" };
		configState.options = [{
			id: "mode",
			name: "Mode",
			category: "mode",
			type: "select",
			currentValue: "build",
			choices: [{ value: "build", name: "Build" }, { value: "plan", name: "Plan" }],
		}];
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });

		render(<Wrapper client={queryClient}><SessionChatSurface session={{ ...session, provider: "kiro" }} /></Wrapper>);

		expect(screen.getByTestId("turn-settings-available")).toHaveTextContent("true");
	});

	it("leaves switched-off models out of a provider's model option, keeping its current value", async () => {
		conversationState.snapshot = { capabilities: ["config_options"], harness: "opencode" };
		configState.loaded = true;
		configState.options = [
			{
				id: "model", name: "Model", category: "model", type: "select", currentValue: "model-c",
				choices: [{ value: "model-a", name: "A" }, { value: "model-b", name: "B" }, { value: "model-c", name: "C" }],
			},
			{
				id: "mode", name: "Mode", category: "mode", type: "select", currentValue: "build",
				choices: [{ value: "build", name: "Build" }, { value: "plan", name: "Plan" }],
			},
		];
		getMock.mockImplementation(async (path: string) => path === "/api/v1/settings"
			? { data: { defaultSessionMode: "chat", chatHarnesses: [], harnessDefaults: { opencode: { disabledModels: ["model-b", "model-c"] } } }, error: undefined, response: { status: 200 } }
			: { data: {}, error: undefined, response: { status: 200 } });
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });

		render(<Wrapper client={queryClient}><SessionChatSurface session={{ ...session, provider: "kiro" }} /></Wrapper>);

		await waitFor(() => expect(screen.getByTestId("config-option-model")).toHaveTextContent("model-a,model-c"));
		expect(screen.getByTestId("config-option-mode")).toHaveTextContent("build,plan");
	});

	it("matches Claude's family aliases to the catalog models switched off in Settings", async () => {
		conversationState.snapshot = { capabilities: ["config_options"], harness: "claude-code" };
		configState.loaded = true;
		configState.options = [{
			id: "model", name: "Model", category: "model", type: "select", currentValue: "default",
			choices: [{ value: "default", name: "Default" }, { value: "opus", name: "Opus" }, { value: "sonnet", name: "Sonnet" }, { value: "haiku", name: "Haiku" }],
		}];
		getMock.mockImplementation(async (path: string) => path === "/api/v1/settings"
			? { data: { defaultSessionMode: "chat", chatHarnesses: [], harnessDefaults: { "claude-code": { disabledModels: ["claude-opus-5-5"] } } }, error: undefined, response: { status: 200 } }
			: path === "/api/v1/agents/{agent}/models"
				? { data: { agentId: "claude-code", models: [
					{ id: "claude-opus-5-5", label: "Claude Opus 5.5" },
					{ id: "claude-sonnet-5-5", label: "Claude Sonnet 5.5" },
					{ id: "claude-haiku-5-5", label: "Claude Haiku 5.5" },
				] }, error: undefined, response: { status: 200 } }
				: { data: {}, error: undefined, response: { status: 200 } });
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });

		render(<Wrapper client={queryClient}><SessionChatSurface session={{ ...session, provider: "claude-code" }} /></Wrapper>);

		await waitFor(() => expect(screen.getByTestId("config-option-model")).toHaveTextContent("default,sonnet,haiku"));
	});

	it.each(["opus", undefined])("keeps the current Claude alias label when its concrete model is disabled (snapshot model %s)", async (snapshotModel) => {
		conversationState.snapshot = { capabilities: ["config_options"], harness: "claude-code", settings: { model: snapshotModel } };
		configState.loaded = true;
		configState.options = [{
			id: "model", name: "Model", category: "model", type: "select", currentValue: "opus",
			choices: [{ value: "opus", name: "Opus" }, { value: "sonnet", name: "Sonnet" }],
		}];
		getMock.mockImplementation(async (path: string) => path === "/api/v1/settings"
			? { data: { defaultSessionMode: "chat", chatHarnesses: [], harnessDefaults: { "claude-code": { disabledModels: ["claude-opus-5-5"] } } }, error: undefined, response: { status: 200 } }
			: path === "/api/v1/agents/{agent}/models"
				? { data: { agentId: "claude-code", models: [
					{ id: "claude-opus-5-5", label: "Claude Opus 5.5" },
					{ id: "claude-opus-4-9", label: "Claude Opus 4.9" },
					{ id: "claude-sonnet-5-5", label: "Claude Sonnet 5.5" },
				] }, error: undefined, response: { status: 200 } }
				: { data: {}, error: undefined, response: { status: 200 } });
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });

		render(<Wrapper client={queryClient}><SessionChatSurface session={{ ...session, provider: "claude-code" }} /></Wrapper>);

		await waitFor(() => expect(queryClient.isFetching()).toBe(0));
		await waitFor(() => expect(screen.getByRole("button", { name: "Model" })).toHaveTextContent("Opus 5.5"));
		expect(screen.getByTestId("config-option-model")).toHaveTextContent("opus,sonnet");
	});

	it("does not report idle work before the conversation snapshot loads", () => {
		conversationState.snapshot = undefined;
		conversationState.isLoading = true;
		const onConversationWorkChange = vi.fn();
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});

		render(
			<Wrapper client={queryClient}>
				<SessionChatSurface
					session={session}
					onConversationWorkChange={onConversationWorkChange}
				/>
			</Wrapper>,
		);

		expect(onConversationWorkChange).not.toHaveBeenCalled();
	});

	it("does not attribute a previous session snapshot's work to the destination", () => {
		conversationState.snapshot = {
			...snapshotFor("sess-previous"),
			controller: { state: "busy" },
			turns: [
				{
					id: "turn-previous",
					state: "running",
					requestedAt: "2026-08-25T09:00:00Z",
				},
			],
		};
		const onConversationWorkChange = vi.fn();
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});

		render(
			<Wrapper client={queryClient}>
				<SessionChatSurface
					session={session}
					onConversationWorkChange={onConversationWorkChange}
				/>
			</Wrapper>,
		);

		expect(onConversationWorkChange).not.toHaveBeenCalled();
	});

	it("reports live and queued Chat work to the interface-switch owner", async () => {
		conversationState.snapshot = {
			capabilities: [],
			controller: { state: "busy" },
			turns: [
				{ id: "turn-running", state: "running", requestedAt: "2026-08-25T09:00:00Z" },
				{ id: "turn-queued", state: "queued", requestedAt: "2026-08-25T09:00:01Z" },
			],
		};
		const onConversationWorkChange = vi.fn();
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});

		render(
			<Wrapper client={queryClient}>
				<SessionChatSurface
					session={session}
					onConversationWorkChange={onConversationWorkChange}
				/>
			</Wrapper>,
		);

		await waitFor(() => {
			expect(onConversationWorkChange).toHaveBeenLastCalledWith({
				controllerBusy: true,
				hasRunningTurn: true,
				queuedTurnCount: 1,
			});
		});
	});

	it("reports pending local work while the cached conversation snapshot is idle", async () => {
		conversationState.snapshot = {
			capabilities: [],
			controller: { state: "ready" },
			turns: [],
		};
		conversationCommandState.busy = true;
		const onConversationWorkChange = vi.fn();
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});

		render(
			<Wrapper client={queryClient}>
				<SessionChatSurface
					session={session}
					onConversationWorkChange={onConversationWorkChange}
				/>
			</Wrapper>,
		);

		await waitFor(() => {
			expect(onConversationWorkChange).toHaveBeenLastCalledWith({
				controllerBusy: true,
				hasRunningTurn: false,
				queuedTurnCount: 0,
			});
		});
	});

	it("reports an accepted local turn while the conversation snapshot is still stale", async () => {
		conversationState.snapshot = {
			capabilities: [],
			controller: { state: "ready" },
			turns: [],
		};
		conversationCommandState.pendingAcceptedTurnId = "turn-accepted";
		const onConversationWorkChange = vi.fn();
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});

		render(
			<Wrapper client={queryClient}>
				<SessionChatSurface
					session={session}
					onConversationWorkChange={onConversationWorkChange}
				/>
			</Wrapper>,
		);

		await waitFor(() => {
			expect(onConversationWorkChange).toHaveBeenLastCalledWith({
				controllerBusy: true,
				hasRunningTurn: false,
				queuedTurnCount: 0,
			});
		});
	});

	it("returns to idle after the accepted turn appears in the conversation snapshot", async () => {
		conversationState.snapshot = {
			capabilities: [],
			controller: { state: "ready" },
			turns: [
				{
					id: "turn-accepted",
					state: "completed",
					requestedAt: "2026-08-25T09:00:00Z",
				},
			],
		};
		conversationCommandState.pendingAcceptedTurnId = "turn-accepted";
		const onConversationWorkChange = vi.fn();
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});

		render(
			<Wrapper client={queryClient}>
				<SessionChatSurface
					session={session}
					onConversationWorkChange={onConversationWorkChange}
				/>
			</Wrapper>,
		);

		await waitFor(() => {
			expect(conversationCommandState.acknowledgeAcceptedTurn).toHaveBeenCalledWith(
				"turn-accepted",
			);
			expect(onConversationWorkChange).toHaveBeenLastCalledWith({
				controllerBusy: false,
				hasRunningTurn: false,
				queuedTurnCount: 0,
			});
		});
	});

	it("opens a plain Chat link in the active worker Tallpine Browser", async () => {
		const user = userEvent.setup();
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		const invalidate = vi.spyOn(queryClient, "invalidateQueries").mockResolvedValue(undefined);

		render(
			<Wrapper client={queryClient}>
				<SessionChatSurface session={session} />
			</Wrapper>,
		);
		await user.click(screen.getByRole("button", { name: "Open chat link" }));

		expect(useUiStore.getState().inspectorSessions[session.id]).toMatchObject({
			isOpen: true,
			view: "browser",
		});
		expect(postMock).toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/preview", {
			params: { path: { sessionId: session.id } },
			body: { url: LINK },
		});
		await waitFor(() => expect(invalidate).toHaveBeenCalledWith({ queryKey: workspaceQueryKey }));
	});

	it("asks the confined preview resolver to open a report that Files has not indexed yet", async () => {
		const user = userEvent.setup();
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});

		render(
			<Wrapper client={queryClient}>
				<SessionChatSurface session={session} onOpenLinkInBrowser={vi.fn()} />
			</Wrapper>,
		);
		await user.click(screen.getByRole("button", { name: "Open report link" }));

		expect(postMock).toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/preview", {
			params: { path: { sessionId: session.id } },
			body: { url: REPORT_LINK, requireWorkspaceFile: true },
		});
	});

	it("opens a plain Chat link from an active orchestrator in its Browser panel", async () => {
		const user = userEvent.setup();
		const openInNewTab = vi.fn().mockResolvedValue(undefined);
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		const orchestratorSession = {
			...session,
			id: "proj-1-orchestrator",
			title: "orchestrator",
			kind: "orchestrator",
		} satisfies WorkspaceSession;

		try {
			render(
				<Wrapper client={queryClient}>
					<SessionChatSurface session={orchestratorSession} onOpenLinkInBrowser={openInNewTab} />
				</Wrapper>,
			);
			await user.click(screen.getByRole("button", { name: "Open chat link" }));

			expect(useUiStore.getState().inspectorSessions[orchestratorSession.id]).toMatchObject({ isOpen: true, view: "browser" });
			expect(openInNewTab).toHaveBeenCalledWith(LINK);
			expect(postMock).not.toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/preview", expect.anything());
		} finally {
			queryClient.clear();
		}
	});

	it("automatically opens the first link in a newly completed agent response once", async () => {
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		const openInBrowser = vi.fn().mockResolvedValue(undefined);
		const view = render(
			<Wrapper client={queryClient}>
				<SessionChatSurface session={session} onOpenLinkInBrowser={openInBrowser} />
			</Wrapper>,
		);

		conversationState.snapshot = {
			capabilities: [],
			items: [{
				kind: "message",
				id: "assistant-1",
				sequence: 1,
				revision: 1,
				role: "assistant",
				origin: "provider",
				text: "Done — see `https://example.com/result`.",
				streaming: false,
				createdAt: "2026-08-08T00:00:01Z",
			}],
		};
		view.rerender(
			<Wrapper client={queryClient}>
				<SessionChatSurface session={session} onOpenLinkInBrowser={openInBrowser} />
			</Wrapper>,
		);

		await waitFor(() => expect(openInBrowser).toHaveBeenCalledWith("https://example.com/result"));
		expect(openInBrowser).toHaveBeenCalledTimes(1);
		conversationState.snapshot = {
			capabilities: [],
			items: [{
				kind: "message", id: "assistant-2", sequence: 2, revision: 1,
				role: "assistant", origin: "provider", text: "Also see https://example.com/second",
				streaming: false, createdAt: "2026-08-08T00:00:02Z",
			}],
		};
		view.rerender(
			<Wrapper client={queryClient}>
				<SessionChatSurface session={session} onOpenLinkInBrowser={openInBrowser} />
			</Wrapper>,
		);
		expect(openInBrowser).toHaveBeenCalledTimes(1);
	});

	it("does not reopen an old assistant link when an unrelated snapshot field changes", async () => {
		const localSession = { ...session, id: "session-link-baseline" };
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		const openInBrowser = vi.fn().mockResolvedValue(undefined);
		const oldAssistant = {
			kind: "message",
			id: "assistant-old",
			sequence: 1,
			revision: 1,
			role: "assistant",
			origin: "provider",
			text: "Old result: https://example.com/old",
			streaming: false,
			createdAt: "2026-08-08T00:00:01Z",
		} as const;
		const currentUser = {
			kind: "message",
			id: "user-current",
			sequence: 2,
			revision: 1,
			role: "user",
			origin: "human",
			text: "Create a new result",
			streaming: false,
			createdAt: "2026-08-08T00:00:02Z",
		} as const;
		conversationState.snapshot = {
			capabilities: [],
			items: [oldAssistant, currentUser],
			latestSequence: 2,
		};
		const view = render(
			<Wrapper client={queryClient}>
				<SessionChatSurface session={localSession} onOpenLinkInBrowser={openInBrowser} />
			</Wrapper>,
		);

		conversationState.snapshot = {
			capabilities: ["config_options"],
			items: [oldAssistant, currentUser],
			latestSequence: 2,
		};
		view.rerender(
			<Wrapper client={queryClient}>
				<SessionChatSurface session={localSession} onOpenLinkInBrowser={openInBrowser} />
			</Wrapper>,
		);
		expect(openInBrowser).not.toHaveBeenCalled();

		conversationState.snapshot = {
			capabilities: ["config_options"],
			items: [
				oldAssistant,
				currentUser,
				{
					kind: "message",
					id: "assistant-current",
					sequence: 3,
					revision: 1,
					role: "assistant",
					origin: "provider",
					text: "New result: https://example.com/new",
					streaming: false,
					createdAt: "2026-08-08T00:00:03Z",
				},
			],
			latestSequence: 3,
		};
		view.rerender(
			<Wrapper client={queryClient}>
				<SessionChatSurface session={localSession} onOpenLinkInBrowser={openInBrowser} />
			</Wrapper>,
		);

		await waitFor(() => expect(openInBrowser).toHaveBeenCalledWith("https://example.com/new"));
		expect(openInBrowser).toHaveBeenCalledTimes(1);
	});

	it("automatically previews a newly completed workspace HTML link", async () => {
		workspacePathsState.paths = ["test-ui.html"];
		const localSession = { ...session, id: "session-local-html" };
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
		const openInBrowser = vi.fn().mockResolvedValue(undefined);
		const previewUrl = "http://ao-preview-files.c2Vzcw.k-0123456789abcdef0123456789abcdef.localhost:3101/test-ui.html";
		// The link is absolute, so the daemon says which root owns it before the
		// page is previewed.
		getMock.mockImplementation(async (path: string) => path === "/api/v1/sessions/{sessionId}/workspace/resolve"
			? { data: { sessionId: localSession.id, kind: "workspace", path: "test-ui.html" }, error: undefined }
			: path === "/api/v1/sessions/{sessionId}/preview/file-url"
				? { data: { url: previewUrl }, error: undefined }
				: { data: {}, error: undefined, response: { status: 200 } });
		const view = render(<Wrapper client={queryClient}><SessionChatSurface session={localSession} onOpenLinkInBrowser={openInBrowser} /></Wrapper>);
		conversationState.snapshot = {
			capabilities: [],
			items: [{ kind: "message", id: "assistant-html", sequence: 1, revision: 1, role: "assistant", origin: "provider", text: "Done: [`test-ui.html`](/tmp/worktree/test-ui.html)", streaming: false, createdAt: "2026-08-08T00:00:01Z" }],
		};
		view.rerender(<Wrapper client={queryClient}><SessionChatSurface session={localSession} onOpenLinkInBrowser={openInBrowser} /></Wrapper>);
		// The tab loads the capability-bearing origin the daemon resolved, not the
		// token-gated id-keyed /preview/files route.
		await waitFor(() => expect(openInBrowser).toHaveBeenCalledWith(previewUrl));
		expect(postMock).not.toHaveBeenCalled();
	});

	it("does not automatically preview or open an absolute HTML link outside the session", async () => {
		workspacePathsState.paths = ["test-ui.html"];
		const localSession = { ...session, id: "session-outside-html" };
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
		const openInBrowser = vi.fn().mockResolvedValue(undefined);
		const onOpenFile = vi.fn();
		getMock.mockImplementation(async (path: string) => path === "/api/v1/sessions/{sessionId}/workspace/resolve"
			? { data: { sessionId: localSession.id, kind: "outside", path: "" }, error: undefined }
			: { data: {}, error: undefined, response: { status: 200 } });
		const view = render(<Wrapper client={queryClient}><SessionChatSurface session={localSession} onOpenFile={onOpenFile} onOpenLinkInBrowser={openInBrowser} /></Wrapper>);
		conversationState.snapshot = {
			capabilities: [],
			items: [{ kind: "message", id: "assistant-outside-html", sequence: 1, revision: 1, role: "assistant", origin: "provider", text: "Done: [`test-ui.html`](/other-repo/test-ui.html)", streaming: false, createdAt: "2026-08-08T00:00:01Z" }],
		};
		view.rerender(<Wrapper client={queryClient}><SessionChatSurface session={localSession} onOpenFile={onOpenFile} onOpenLinkInBrowser={openInBrowser} /></Wrapper>);
		await waitFor(() => expect(getMock).toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/workspace/resolve", {
			params: { path: { sessionId: localSession.id }, query: { path: "/other-repo/test-ui.html" } },
		}));
		await new Promise((resolve) => setTimeout(resolve, 0));
		expect(openInBrowser).not.toHaveBeenCalled();
		expect(onOpenFile).not.toHaveBeenCalled();
		expect(postMock).not.toHaveBeenCalled();
	});

	it("opens each plain Chat link in a new Tallpine Browser tab", async () => {
		const user = userEvent.setup();
		const openInNewTab = vi.fn().mockResolvedValue(undefined);
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});

		render(
			<Wrapper client={queryClient}>
				<SessionChatSurface session={session} onOpenLinkInBrowser={openInNewTab} />
			</Wrapper>,
		);
		await user.click(screen.getByRole("button", { name: "Open chat link" }));

		expect(openInNewTab).toHaveBeenCalledWith(LINK);
		expect(postMock).not.toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/preview", expect.anything());
	});

	it("forwards session tab actions into the chat workspace", () => {
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		render(
			<Wrapper client={queryClient}>
				<SessionChatSurface
					session={session}
					sessionTabAction={<button type="button">Session actions</button>}
				/>
			</Wrapper>,
		);

		expect(screen.getByRole("button", { name: "Session actions" })).toBeInTheDocument();
	});

	it("fences new work without applying the decision-blocking agent lock", () => {
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		render(
			<Wrapper client={queryClient}>
				<SessionChatSurface session={session} newWorkDisabled />
			</Wrapper>,
		);

		expect(screen.getByTestId("chat-agent-input")).toHaveAttribute("data-disabled", "false");
		expect(screen.getByTestId("chat-new-work")).toHaveAttribute("data-disabled", "true");
	});

	it("keeps a selected shell renderable when the conversation is unavailable", () => {
		conversationState.snapshot = undefined;
		conversationState.unavailable = { message: "Controller is unavailable" };
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});

		render(
			<Wrapper client={queryClient}>
				<SessionChatSurface
					session={session}
					shellTarget={{
						kind: "shell",
						handleId: "shell-1",
						sessionId: session.id,
						title: "shell",
						generation: "2026-08-16T00:00:00Z",
					}}
				/>
			</Wrapper>,
		);

		expect(screen.getByTestId("shell-target")).toHaveTextContent("shell-1");
		expect(screen.queryByText("Conversation unavailable")).not.toBeInTheDocument();
	});

	it("offers the interface switch when the conversation is unavailable", () => {
		conversationState.snapshot = undefined;
		conversationState.unavailable = { message: "Controller is unavailable" };
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		render(
			<Wrapper client={queryClient}>
				<SessionChatSurface session={session} interfaceSwitch={{ control: <button type="button">Switch to terminal UI</button> }} />
			</Wrapper>,
		);
		expect(screen.getByText("Conversation unavailable")).toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Switch to terminal UI" })).toBeInTheDocument();
	});

	it("offers the interface switch when the conversation cannot be loaded", () => {
		conversationState.snapshot = undefined;
		conversationState.error = "Could not load this conversation.";
		render(
			<Wrapper client={new QueryClient()}>
				<SessionChatSurface session={session} interfaceSwitch={{ control: <button type="button">Switch to terminal UI</button> }} />
			</Wrapper>,
		);
		expect(screen.getByText("Could not load this conversation.")).toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Switch to terminal UI" })).toBeInTheDocument();
	});

	it("remounts the chat workspace when switching between chat sessions", () => {
		const first = { ...session, id: "proj-orchestrator-1", kind: "orchestrator" as const };
		const second = { ...session, id: "proj-orchestrator-2", kind: "orchestrator" as const };
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		conversationState.snapshot = snapshotFor(first.id);

		const view = render(
			<Wrapper client={queryClient}>
				<SessionChatSurface session={first} />
			</Wrapper>,
		);

		expect(screen.getByText("Mounted proj-orchestrator-1")).toBeInTheDocument();
		expect(screen.getByText("Rendered proj-orchestrator-1")).toBeInTheDocument();

		conversationState.snapshot = snapshotFor(second.id);
		view.rerender(
			<Wrapper client={queryClient}>
				<SessionChatSurface session={second} />
			</Wrapper>,
		);

		expect(screen.getByText("Mounted proj-orchestrator-2")).toBeInTheDocument();
		expect(screen.getByText("Rendered proj-orchestrator-2")).toBeInTheDocument();
		expect(screen.queryByText("Mounted proj-orchestrator-1")).not.toBeInTheDocument();
	});
});
