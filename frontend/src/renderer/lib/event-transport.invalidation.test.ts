import { cdcSources, fakeQueryClient, onStatusMock } from "./event-transport-test-helpers";
import { describe, expect, it, vi } from "vitest";
import { QueryClient, QueryObserver } from "@tanstack/react-query";
import { createEventTransport } from "./event-transport";

describe("createEventTransport", () => {
	it("flushes workspace and session invalidation immediately on the leading edge after a status change", () => {
		vi.useFakeTimers();
		try {
			const queryClient = fakeQueryClient();
			createEventTransport(queryClient).connect();
			const onStatusHandler = onStatusMock.mock.calls[0][0] as () => void;

			onStatusHandler();
			// The first refresh after a quiet period does not wait out the window:
			// it flushes on the leading edge so a reconnect recovers immediately.
			expect(queryClient.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["workspaces"] }, { cancelRefetch: false });
			expect(queryClient.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["session-scm-summary"] }, { cancelRefetch: false });
			expect(queryClient.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["session-usage"] }, { cancelRefetch: false });
			expect(queryClient.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["editor-handoff"] }, { cancelRefetch: false });
		} finally {
			vi.useRealTimers();
		}
	});

	// A reconnect resumes via Last-Event-ID. When the event log has been truncated
	// or replaced, that cursor is ahead of head and the daemon starts the client at
	// head instead of replaying — correct, but it means no conversation CDC arrives
	// to invalidate an open chat. EventSource cannot read the response header that
	// reports the clamp, so reopening must refresh conversations unconditionally.
	it("refreshes open conversations on reopen, not just workspaces", () => {
		vi.useFakeTimers();
		try {
			const queryClient = fakeQueryClient();
			createEventTransport(queryClient).connect();
			cdcSources()[0].onopen?.();

			vi.advanceTimersByTime(200);

			expect(queryClient.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["conversation"] }, { cancelRefetch: false });
		} finally {
			vi.useRealTimers();
		}
	});

	it("refreshes event-scoped caches on reopen because the stream starts at the newest event", () => {
		vi.useFakeTimers();
		try {
			const queryClient = fakeQueryClient();
			createEventTransport(queryClient).connect();
			cdcSources()[0].onopen?.();

			vi.advanceTimersByTime(200);

			for (const queryKey of [["session-reviews"], ["session-interface-transition"], ["agent-models"]]) {
				expect(queryClient.invalidateQueries).toHaveBeenCalledWith({ queryKey }, { cancelRefetch: false });
			}
		} finally {
			vi.useRealTimers();
		}
	});

	it("invalidates only the named conversation for conversation CDC", () => {
		vi.useFakeTimers();
		try {
			const queryClient = fakeQueryClient();
			createEventTransport(queryClient).connect();
			cdcSources()[0].emit(
				"session_updated",
				JSON.stringify({
					seq: 42,
					projectId: "proj-1",
					sessionId: "chat-1",
					type: "session_updated",
					payload: {
						id: "chat-1",
						sessionId: "chat-1",
						conversationId: "conv-1",
						activity: "active",
						isTerminated: false,
					},
					createdAt: "2026-08-04T15:15:14Z",
				}),
			);

			vi.advanceTimersByTime(200);
			expect(queryClient.invalidateQueries).toHaveBeenCalledWith({
				queryKey: ["conversation", "chat-1"],
			}, { cancelRefetch: false });
			expect(queryClient.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["workspaces"] }, { cancelRefetch: false });
			expect(queryClient.invalidateQueries).not.toHaveBeenCalledWith({
				queryKey: ["session-scm-summary"],
			});
			expect(queryClient.invalidateQueries).not.toHaveBeenCalledWith({
				queryKey: ["editor-handoff", "chat-1"],
			}, { cancelRefetch: false });
		} finally {
			vi.useRealTimers();
		}
	});

	// An agent can start a review with `tallpine review trigger`, and a reviewer can
	// finish one, without this window asking. The session's reviews must refresh
	// or the inspector keeps showing the previous verdict.
	it("refreshes the session's reviews when a review run starts or changes", () => {
		vi.useFakeTimers();
		try {
			for (const type of ["review_run_created", "review_run_updated"]) {
				const queryClient = fakeQueryClient();
				const disconnect = createEventTransport(queryClient).connect();
				cdcSources().at(-1)!.emit(
					type,
					JSON.stringify({
						seq: 7,
						projectId: "proj-1",
						sessionId: "worker-1",
						type,
						payload: { id: "run-1", reviewId: "review-1", sessionId: "worker-1", pr: "https://github.com/o/r/pull/1" },
						createdAt: "2026-10-05T06:10:36Z",
					}),
				);
				vi.advanceTimersByTime(1000);
				expect(queryClient.invalidateQueries).toHaveBeenCalledWith({
					queryKey: ["session-reviews", "worker-1"],
				}, { cancelRefetch: false });
				disconnect();
			}
		} finally {
			vi.useRealTimers();
		}
	});

	it("invalidates editor-handoff readiness for a durable session update", () => {
		vi.useFakeTimers();
		try {
			const queryClient = fakeQueryClient();
			createEventTransport(queryClient).connect();
			cdcSources()[0].emit(
				"session_updated",
				JSON.stringify({
					seq: 44,
					projectId: "proj-1",
					sessionId: "session-1",
					type: "session_updated",
					payload: { id: "session-1", activity: "idle", isTerminated: false },
					createdAt: "2026-08-27T02:31:38Z",
				}),
			);

			vi.advanceTimersByTime(200);
			expect(queryClient.invalidateQueries).toHaveBeenCalledWith({
				queryKey: ["editor-handoff", "session-1"],
			}, { cancelRefetch: false });
		} finally {
			vi.useRealTimers();
		}
	});

	it("refreshes the agent's device-wide catalog views for catalog CDC naming a project", () => {
		vi.useFakeTimers();
		try {
			const queryClient = fakeQueryClient();
			createEventTransport(queryClient).connect();
			cdcSources()[0].emit("session_updated", JSON.stringify({
				seq: 44,
				projectId: "proj-1",
				type: "session_updated",
				payload: { kind: "model_catalog", agentId: "codex", projectId: "proj-1" },
				createdAt: "2026-09-07T08:00:00Z",
			}));
			vi.advanceTimersByTime(200);
			expect(queryClient.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["agent-models", "codex"] }, { cancelRefetch: false });
			expect(queryClient.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["workspaces"] }, { cancelRefetch: false });
		} finally {
			vi.useRealTimers();
		}
	});

	it("refreshes only the named project's backlog for project-level backlog CDC", () => {
		vi.useFakeTimers();
		try {
			const queryClient = fakeQueryClient();
			createEventTransport(queryClient).connect();
			cdcSources()[0].emit("backlog_changed", JSON.stringify({
				seq: 45,
				projectId: "proj-1",
				type: "backlog_changed",
				payload: { id: "item-1", ref: "B1", state: "inbox" },
				createdAt: "2026-10-27T08:00:00Z",
			}));
			vi.advanceTimersByTime(500);
			// The backlog views and the sidebar count refresh; nothing the workspace list renders changed.
			expect(queryClient.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["backlog", "proj-1"] }, { cancelRefetch: false });
			expect(queryClient.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["backlog", "inbox-counts"] }, { cancelRefetch: false });
			expect(queryClient.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["backlog", "proj-2"] }, { cancelRefetch: false });
			expect(queryClient.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["workspaces"] }, { cancelRefetch: false });
			expect(queryClient.refetchQueries).not.toHaveBeenCalled();
		} finally {
			vi.useRealTimers();
		}
	});

	it("refreshes Settings and project pickers when their shared global catalog changes", () => {
		vi.useFakeTimers();
		const queryClient = new QueryClient();
		let disconnect: (() => void) | undefined;
		try {
			const keys = [
				["agent-models", "codex", ""],
				["agent-models", "codex", "", "catalog"],
				["agent-models", "codex", "proj-1"],
				["agent-models", "claude-code", ""],
				["agent-models", "remote-box", "codex", ""],
			];
			for (const key of keys) queryClient.setQueryData(key, { models: [] });
			disconnect = createEventTransport(queryClient).connect();
			cdcSources()[0].emit("session_updated", JSON.stringify({
				seq: 45, projectId: "", type: "session_updated",
				payload: { kind: "model_catalog", agentId: "codex", projectId: "" },
				createdAt: "2026-09-07T08:00:00Z",
			}));
			vi.advanceTimersByTime(200);
			for (const key of keys.slice(0, 3)) expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);
			for (const key of keys.slice(3)) expect(queryClient.getQueryState(key)?.isInvalidated).toBe(false);
		} finally {
			disconnect?.();
			queryClient.clear();
			vi.useRealTimers();
		}
	});

	it("refetches cached unavailable state after the post-spawn session update", async () => {
		vi.useFakeTimers();
		let disconnect: (() => void) | undefined;
		let unsubscribe: (() => void) | undefined;
		try {
			const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
			const queryKey = ["editor-handoff", "session-1"] as const;
			const queryFn = vi
				.fn()
				.mockResolvedValueOnce({ workspaceAvailable: false })
				.mockResolvedValue({ workspaceAvailable: true });
			await queryClient.fetchQuery({ queryKey, queryFn, staleTime: 10_000 });
			const observer = new QueryObserver(queryClient, { queryKey, queryFn, staleTime: 10_000 });
			unsubscribe = observer.subscribe(() => {});
			disconnect = createEventTransport(queryClient).connect();

			expect(queryClient.getQueryData(queryKey)).toEqual({ workspaceAvailable: false });
			cdcSources()[0].emit(
				"session_updated",
				JSON.stringify({
					seq: 667762,
					projectId: "tallpine",
					sessionId: "session-1",
					type: "session_updated",
					payload: { id: "session-1" },
					createdAt: "2026-08-29T07:55:18.913484Z",
				}),
			);

			await vi.advanceTimersByTimeAsync(200);
			expect(queryFn).toHaveBeenCalledTimes(2);
			expect(queryClient.getQueryData(queryKey)).toEqual({ workspaceAvailable: true });
		} finally {
			unsubscribe?.();
			disconnect?.();
			vi.useRealTimers();
		}
	});

	it("invalidates the named interface transition status for transition CDC", () => {
		vi.useFakeTimers();
		try {
			const queryClient = fakeQueryClient();
			createEventTransport(queryClient).connect();
			cdcSources()[0].emit(
				"session_updated",
				JSON.stringify({
					seq: 43,
					projectId: "proj-1",
					sessionId: "session-1",
					type: "session_updated",
					payload: {
						id: "session-1",
						interfaceTransitionId: "transition-1",
						interfaceTransitionPhase: "recovery_required",
					},
					createdAt: "2026-08-13T08:00:00Z",
				}),
			);

			vi.advanceTimersByTime(200);
			expect(queryClient.invalidateQueries).toHaveBeenCalledWith({
				queryKey: ["session-interface-transition", "session-1"],
			}, { cancelRefetch: false });
		} finally {
			vi.useRealTimers();
		}
	});
});
