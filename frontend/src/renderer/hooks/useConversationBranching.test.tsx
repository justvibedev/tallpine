import { apiErrorCodeMock, apiErrorMessageMock, deferred, postMock, wrapper } from "./useConversation.test.setup";
import { renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { ProviderSwitchFailed, useConversationCommands } from "./conversation";
import { workspaceQueryKey } from "./useWorkspaceQuery";

describe("conversation branching commands", () => {
	it("marks only attachment-bearing conversation writes as uploads", async () => {
		postMock.mockResolvedValue({ data: {}, error: undefined });
		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });
		const image = { mimeType: "image/png", data: "YQ==" };

		await act(async () => {
			await result.current.send({ text: "plain" });
			await result.current.send({ text: "image", attachments: [image] });
			await result.current.steer("image", [image]);
			await result.current.editQueuedTurn("turn-1", "image", { attachments: [image] });
		});

		expect(postMock.mock.calls[0][1].headers).toBeUndefined();
		for (const [, options] of postMock.mock.calls.slice(1)) {
			expect(options.headers).toEqual({ "X-AO-Attachment-Upload": "1" });
		}
	});

	it("sends a message with its agent switch in one request", async () => {
		const switched = new Headers({ "X-AO-Provider-Switched": "1" });
		postMock
			.mockResolvedValueOnce({ data: { status: "ok", message: { turnId: "turn-9", state: "running", duplicate: false } }, error: undefined, response: new Response() })
			.mockResolvedValueOnce({ data: undefined, error: { code: "PROVIDER_SWITCH_busy" }, response: new Response(null, { status: 409 }) })
			.mockResolvedValueOnce({ data: undefined, error: { code: "SESSION_NOT_FOUND" }, response: new Response(null, { status: 404, headers: switched }) });
		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });
		const providerSwitch = { targetHarness: "codex", model: "gpt-6" };

		await act(async () => {
			await expect(result.current.send({ text: "first turn", clientMessageId: "m1", providerSwitch })).resolves
				.toMatchObject({ turnId: "turn-9" });
		});
		expect(postMock).toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/provider-switch", expect.objectContaining({
			body: expect.objectContaining({ ...providerSwitch, message: { text: "first turn", clientMessageId: "m1" } }),
		}));

		// Refused: the message never left.
		await act(async () => {
			await expect(result.current.send({ text: "again", clientMessageId: "m2", providerSwitch })).rejects
				.toBeInstanceOf(ProviderSwitchFailed);
		});
		// The switch notice reports it; the composer does not show it twice.
		expect(result.current.error).toBeUndefined();
		// Switched, then the send failed: an ordinary send failure.
		await act(async () => {
			const failure = await result.current.send({ text: "later", clientMessageId: "m3", providerSwitch }).catch((error) => error);
			expect(failure).not.toBeInstanceOf(ProviderSwitchFailed);
			expect(failure).toMatchObject({ code: "SESSION_NOT_FOUND" });
		});
	});

	it("does not call a switch refused when no clear answer came back", async () => {
		postMock
			.mockResolvedValueOnce({ data: undefined, error: { code: "UPSTREAM_UNAVAILABLE" }, response: new Response(null, { status: 502 }) })
			.mockRejectedValueOnce(new TypeError("Failed to fetch"));
		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });
		const providerSwitch = { targetHarness: "codex" };
		// A remote daemon's gateway gave up, but the daemon may still switch and send.
		await act(async () => {
			const failure = await result.current.send({ text: "a", clientMessageId: "m1", providerSwitch }).catch((error) => error);
			expect(failure).not.toBeInstanceOf(ProviderSwitchFailed);
		});
		// The request never got an answer.
		await act(async () => {
			const failure = await result.current.send({ text: "b", clientMessageId: "m2", providerSwitch }).catch((error) => error);
			expect(failure).toBeInstanceOf(TypeError);
		});
	});

	it("threads caller-owned idempotency ids through send, steer, and inline edit", async () => {
		postMock.mockResolvedValue({ data: {}, error: undefined });
		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });

		await act(async () => {
			await result.current.send({ text: "send once", clientMessageId: "send-stable-1" });
			await result.current.steer("steer once", undefined, "steer-stable-1");
			await result.current.editMessage("turn-2", "edit once", "edit-stable-1");
		});

		expect(postMock).toHaveBeenCalledWith(
			"/api/v1/sessions/{sessionId}/conversation/messages",
			expect.objectContaining({ body: expect.objectContaining({ clientMessageId: "send-stable-1" }) }),
		);
		expect(postMock).toHaveBeenCalledWith(
			"/api/v1/sessions/{sessionId}/conversation/steer",
			expect.objectContaining({ body: { text: "steer once", clientMessageId: "steer-stable-1" } }),
		);
		expect(postMock).toHaveBeenCalledWith(
			"/api/v1/sessions/{sessionId}/conversation/turns/{turnId}/edit",
			expect.objectContaining({ body: { text: "edit once", clientMessageId: "edit-stable-1" } }),
		);
	});

	it("edits through the dedicated endpoint without rolling back", async () => {
		postMock.mockResolvedValue({ data: {}, error: undefined });
		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });

		await act(async () => {
			await result.current.editMessage("turn-2", "edited prompt");
		});

		expect(postMock).toHaveBeenCalledWith(
			"/api/v1/sessions/{sessionId}/conversation/turns/{turnId}/edit",
			expect.objectContaining({
				params: { path: { sessionId: "tallpine-1", turnId: "turn-2" } },
				body: expect.objectContaining({ text: "edited prompt" }),
			}),
		);
		expect(
			postMock.mock.calls.some(([path]) => String(path).endsWith("/rollback")),
		).toBe(false);
	});

	it("returns a typed non-acceptance for a durably rejected inline edit", async () => {
		apiErrorCodeMock.mockReturnValue("CHAT_EDIT_REJECTED");
		apiErrorMessageMock.mockReturnValue("provider rejected edited prompt");
		postMock.mockResolvedValue({ data: undefined, error: { code: "CHAT_EDIT_REJECTED" } });
		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });

		await expect(
			result.current.editMessage("turn-2", "keep this edit", "edit-rejected-1"),
		).resolves.toEqual({
			status: "not-accepted",
			reason: "provider rejected edited prompt",
		});
	});

	it("keeps an uncertain inline edit rejected for same-id recovery", async () => {
		apiErrorCodeMock.mockReturnValue("CHAT_EDIT_UNCERTAIN");
		const failure = { code: "CHAT_EDIT_UNCERTAIN" };
		postMock.mockResolvedValue({ data: undefined, error: failure });
		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });

		await expect(
			result.current.editMessage("turn-2", "do not redispatch", "edit-uncertain-1"),
		).rejects.toMatchObject(failure);
	});

	it("keeps an idempotency-conflicted inline edit locked for same-id recovery", async () => {
		apiErrorCodeMock.mockReturnValue("CHAT_EDIT_IDEMPOTENCY_CONFLICT");
		const failure = { code: "CHAT_EDIT_IDEMPOTENCY_CONFLICT" };
		postMock.mockResolvedValue({ data: undefined, error: failure });
		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });

		await expect(
			result.current.editMessage("turn-2", "do not unlock this edit", "edit-conflict-1"),
		).rejects.toMatchObject(failure);
	});

	it("activates an existing branch", async () => {
		postMock.mockResolvedValue({ data: {}, error: undefined });
		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });

		await act(async () => {
			await result.current.activateBranch("branch-previous");
		});

		expect(postMock).toHaveBeenCalledWith(
			"/api/v1/sessions/{sessionId}/conversation/branches/{branchId}/activate",
			{ params: { path: { sessionId: "tallpine-1", branchId: "branch-previous" } } },
		);
	});
});

describe("steering refusals", () => {
	it("posts native image attachments with steer guidance", async () => {
		postMock.mockResolvedValue({
			data: { providerTurnId: "provider-1", activityId: "activity-1" },
			error: undefined,
		});
		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });

		await act(async () => {
			await result.current.steer("inspect this", [
				{ mimeType: "image/png", data: "aW1hZ2U=" },
			]);
		});

		expect(postMock).toHaveBeenCalledWith(
			"/api/v1/sessions/{sessionId}/conversation/steer",
			{
				params: { path: { sessionId: "tallpine-1" } },
				headers: { "X-AO-Attachment-Upload": "1" },
				body: {
					text: "inspect this",
					attachments: [{ mimeType: "image/png", data: "aW1hZ2U=" }],
					clientMessageId: expect.any(String),
				},
			},
		);
	});

	it("clears steer pending before a slow conversation refresh finishes", async () => {
		const refresh = deferred<void>();
		const steerResponse = deferred<{
			data: { sourceTurnId: string; providerTurnId: string; activityId: string };
			error: undefined;
		}>();
		postMock.mockImplementationOnce(() => steerResponse.promise);
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		vi.spyOn(queryClient, "invalidateQueries").mockImplementation(() => refresh.promise);
		const HookWrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper: HookWrapper });

		let steerDone!: Promise<unknown>;
		act(() => {
			steerDone = result.current.steer("go left");
		});
		await waitFor(() => expect(result.current.steerPending).toBe(true));

		steerResponse.resolve({
			data: { sourceTurnId: "turn-1", providerTurnId: "provider-1", activityId: "activity-1" },
			error: undefined,
		});
		await act(async () => {
			await steerDone;
		});

		await waitFor(() => expect(result.current.steerPending).toBe(false));
		refresh.resolve();
	});

	it("promotes the selected durable queued turn through the turn-scoped route", async () => {
		postMock.mockResolvedValue({
			data: { sourceTurnId: "queued-2", providerTurnId: "provider-1", activityId: "activity-1" },
			error: undefined,
		});
		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });
		await act(async () => {
			await result.current.promoteQueuedTurn("queued-2");
		});
		expect(postMock).toHaveBeenCalledWith(
			"/api/v1/sessions/{sessionId}/conversation/turns/{turnId}/steer",
			{ params: { path: { sessionId: "tallpine-1", turnId: "queued-2" } } },
		);
	});

	async function steerFailingWith(code: string) {
		apiErrorCodeMock.mockReturnValue(code);
		apiErrorMessageMock.mockReturnValue("a compaction turn is running.");
		postMock.mockResolvedValue({ data: undefined, error: { code } });

		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });
		await act(async () => {
			await result.current.steer("go left").catch(() => {});
		});
		return result;
	}

	it("tells the user to send it as a message when nothing is in flight", async () => {
		const result = await steerFailingWith("CHAT_NO_ACTIVE_TURN");
		await waitFor(() =>
			expect(result.current.steerRefusal).toMatch(/Send it as a message instead/),
		);
	});

	it("returns a typed non-acceptance for a steer the daemon definitively refused", async () => {
		apiErrorCodeMock.mockReturnValue("CHAT_NO_ACTIVE_TURN");
		apiErrorMessageMock.mockReturnValue("there is no turn in flight");
		postMock.mockResolvedValue({
			data: undefined,
			error: { code: "CHAT_NO_ACTIVE_TURN" },
		});
		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });
		let outcome: Awaited<ReturnType<typeof result.current.steer>> | undefined;

		await act(async () => {
			outcome = await result.current.steer("send this normally", undefined, "steer-refused-1");
		});

		expect(outcome).toEqual({
			status: "not-accepted",
			reason: "The turn finished before this landed. Send it as a message instead.",
		});
	});

	it("treats a durable interface-transition refusal as definitive non-acceptance", async () => {
		apiErrorCodeMock.mockReturnValue("CHAT_INTERFACE_TRANSITION");
		apiErrorMessageMock.mockReturnValue("the session is switching interfaces");
		const failure = { code: "CHAT_INTERFACE_TRANSITION" };
		postMock.mockResolvedValue({ data: undefined, error: failure });
		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });

		await expect(result.current.steer("wait for the switch", undefined, "transition-steer-1")).resolves.toEqual({
			status: "not-accepted",
			reason: "The session is switching interfaces. This guidance was not delivered; send it after the switch finishes.",
		});
	});

	it("keeps an uncertain steer rejected so the composer remains fail-closed", async () => {
		apiErrorCodeMock.mockReturnValue("CHAT_STEER_UNCERTAIN");
		apiErrorMessageMock.mockReturnValue("the provider may have received this guidance");
		const failure = { code: "CHAT_STEER_UNCERTAIN" };
		postMock.mockResolvedValue({ data: undefined, error: failure });
		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });

		await expect(
			act(async () => result.current.steer("do not redispatch", undefined, "steer-unknown-1")),
		).rejects.toMatchObject(failure);
	});

	// The daemon's own message names which kind of turn refused, which is the part the
	// user needs; "cannot be steered" alone leaves them nothing to do.
	it("keeps the daemon's wording for a turn that cannot absorb guidance", async () => {
		const result = await steerFailingWith("CHAT_TURN_NOT_STEERABLE");
		await waitFor(() => {
			expect(result.current.steerRefusal).toMatch(/a compaction turn is running/);
			expect(result.current.steerRefusal).toMatch(/Try again once it finishes/);
		});
	});

	// The control is withdrawn instead, so there is nothing to say.
	it("says nothing when the harness cannot steer at all", async () => {
		const result = await steerFailingWith("CHAT_STEER_UNSUPPORTED");
		await waitFor(() => {
			expect(result.current.steerUnsupported).toBe(true);
			expect(result.current.steerRefusal).toBeUndefined();
		});
	});
});

describe("controller recovery", () => {
	it("shares an automatic resume's pending state only with the same session", async () => {
		const queryClient = new QueryClient();
		const completion = deferred<void>();
		const mutation = queryClient.getMutationCache().build(queryClient, {
			mutationKey: ["resume-agent", "local", "tallpine-1"],
			mutationFn: () => completion.promise,
		});
		const pending = mutation.execute(undefined);
		const { result } = renderHook(() => ({
			opened: useConversationCommands("tallpine-1"),
			other: useConversationCommands("tallpine-2"),
		}), { wrapper: ({ children }) => <QueryClientProvider client={queryClient}>{children}</QueryClientProvider> });
		await waitFor(() => expect(result.current.opened.resumingAgent).toBe(true));
		expect(result.current.other.resumingAgent).toBe(false);
		await act(async () => {
			completion.resolve();
			await pending;
		});
		await waitFor(() => expect(result.current.opened.resumingAgent).toBe(false));
	});

	it("refreshes the conversation after Stop reports stale turn state", async () => {
		postMock.mockResolvedValue({
			data: undefined,
			error: { code: "CHAT_NO_ACTIVE_TURN" },
			response: { status: 409 },
		});
		const invalidateSpy = vi.spyOn(QueryClient.prototype, "invalidateQueries");

		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });
		act(() => {
			result.current.interrupt();
		});

		await waitFor(() => {
			expect(postMock).toHaveBeenCalledWith(
				"/api/v1/sessions/{sessionId}/conversation/interrupt",
				{ params: { path: { sessionId: "tallpine-1" } } },
			);
			expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ["conversation", "tallpine-1"] });
		});
		invalidateSpy.mockRestore();
	});

	it("resumes the agent and refreshes both chat and task state", async () => {
		postMock.mockResolvedValue({ data: {}, error: undefined, response: { status: 200 } });
		const invalidateSpy = vi.spyOn(QueryClient.prototype, "invalidateQueries");

		const { result } = renderHook(() => useConversationCommands("tallpine-1"), { wrapper });
		await act(async () => {
			await result.current.resumeAgent();
		});

		expect(postMock).toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/resume-agent", {
			params: { path: { sessionId: "tallpine-1" } },
		});
		expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ["conversation", "tallpine-1"] });
		expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: workspaceQueryKey });
		invalidateSpy.mockRestore();
	});
});
