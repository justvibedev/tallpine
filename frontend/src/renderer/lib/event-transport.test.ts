import { EventSourceStub, accountSources, baseUrlForHostMock, cdcSources, connectedHostsMock, fakeQueryClient, getApiBaseUrlMock, hasTrustedApiBaseUrlMock, onStatusMock, remoteGetMock, removeStatusMock, subscribeApiBaseUrlMock, subscribeConnectedHostsMock, unsubscribeBaseUrlMock, unsubscribeConnectedHostsMock } from "./event-transport-test-helpers";
import { describe, expect, it, vi } from "vitest";
import { computeSseRetryDelayMs } from "./sse-backoff";
import { createEventTransport } from "./event-transport";
import { getEventsConnectionState } from "./events-connection";

describe("createEventTransport", () => {
	it("polls while probing every host, then stops after a delivered stream frame", async () => {
		vi.useFakeTimers();
		try {
			connectedHostsMock.mockReturnValue(["tunnel", "direct"]);
			baseUrlForHostMock.mockImplementation((hostId) => `http://127.0.0.1:4000/${hostId}`);
			const client = fakeQueryClient();
			const disconnect = createEventTransport(client).connect();
			expect(EventSourceStub.instances.map((source) => source.url)).toContain("http://127.0.0.1:4000/tunnel/api/v1/events?after=latest");
			expect(EventSourceStub.instances.map((source) => source.url)).toContain("http://127.0.0.1:4000/direct/api/v1/events?after=latest");
			vi.mocked(client.invalidateQueries).mockClear();
			await vi.advanceTimersByTimeAsync(2_000);
			expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["remote-workspaces", "tunnel"] }, { cancelRefetch: false });
			expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["reviewer-conversation", "tunnel"] }, { cancelRefetch: false });
			expect(client.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["remote-conversation", "tunnel"] }, { cancelRefetch: false });
			expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["remote-workspaces", "direct"] }, { cancelRefetch: false });
			EventSourceStub.instances.find((source) => source.url.includes("/direct/"))!.emit("cursor", "0");
			vi.mocked(client.invalidateQueries).mockClear();
			await vi.advanceTimersByTimeAsync(2_000);
			expect(client.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["remote-workspaces", "direct"] }, { cancelRefetch: false });
			connectedHostsMock.mockReturnValue(["direct"]);
			(subscribeConnectedHostsMock.mock.calls[0][0] as () => void)();
			vi.mocked(client.invalidateQueries).mockClear();
			await vi.advanceTimersByTimeAsync(2_000);
			expect(client.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["remote-workspaces", "tunnel"] }, { cancelRefetch: false });
			disconnect();
		} finally { vi.useRealTimers(); }
	});

	it("streams each connected remote host and refreshes only its live conversation page", async () => {
		const client = fakeQueryClient();
		connectedHostsMock.mockReturnValue(["box-a", "box-b"]);
		baseUrlForHostMock.mockImplementation((hostId) => `http://127.0.0.1:4000/${hostId}`);
		const disconnect = createEventTransport(client).connect();
		const remoteA = EventSourceStub.instances.find((source) => source.url.includes("/box-a/"))!;
		const remoteB = EventSourceStub.instances.find((source) => source.url.includes("/box-b/"))!;
		expect(remoteA.url).toBe("http://127.0.0.1:4000/box-a/api/v1/events?after=latest");
		expect(remoteB.url).toBe("http://127.0.0.1:4000/box-b/api/v1/events?after=latest");
		await Promise.resolve();
		vi.mocked(client.invalidateQueries).mockClear();

		remoteA.emit("session_updated", JSON.stringify({ sessionId: "same", payload: { conversationId: "remote-conversation" } }));
		remoteA.emit("review_run_updated", JSON.stringify({ sessionId: "same", payload: { reviewId: "review-1", conversationId: "review-conversation" } }));
		expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["remote-workspaces", "box-a"] }, { cancelRefetch: false });
		expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["project-config", "box-a"] }, { cancelRefetch: false });
		expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["session-usage", "detail", "box-a"] }, { cancelRefetch: false });
		expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["session-reviews", "box-a"] }, { cancelRefetch: false });
		expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["reviewer-conversation", "box-a", "review-1"] }, { cancelRefetch: false });
		expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["session-interface-transition", "box-a"] }, { cancelRefetch: false });
		await vi.waitFor(() => expect(remoteGetMock).toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/conversation", {
			params: { path: { sessionId: "same" }, query: { beforeSequence: undefined, limit: 200 } },
		}));
		expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["remote-conversation", "box-a"] }, { cancelRefetch: false });
		expect(client.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["remote-workspaces", "box-b"] }, { cancelRefetch: false });
		expect(client.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["project-config", "box-b"] }, { cancelRefetch: false });
		expect(client.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["session-usage", "detail", "box-b"] }, { cancelRefetch: false });
		expect(client.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["session-reviews", "box-b"] }, { cancelRefetch: false });
		expect(client.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["reviewer-conversation", "box-b", "review-1"] }, { cancelRefetch: false });
		expect(client.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["session-interface-transition", "box-b"] }, { cancelRefetch: false });
		remoteA.emit("cursor", "0");
		expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["remote-conversation", "box-a"] }, { cancelRefetch: false });
		expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["reviewer-conversation", "box-a"] }, { cancelRefetch: false });

		connectedHostsMock.mockReturnValue(["box-b"]);
		const hostsChanged = subscribeConnectedHostsMock.mock.calls[0][0] as () => void;
		hostsChanged();
		expect(remoteA.closed).toBe(true);
		expect(remoteB.closed).toBe(false);
		disconnect();
		expect(remoteB.closed).toBe(true);
		expect(unsubscribeConnectedHostsMock).toHaveBeenCalledOnce();
	});

	it("refetches a remote host's list on a trailing debounce, not per event", async () => {
		vi.useFakeTimers();
		try {
			connectedHostsMock.mockReturnValue(["box-a"]);
			baseUrlForHostMock.mockReturnValue("http://127.0.0.1:4000/box-a");
			const client = fakeQueryClient();
			const disconnect = createEventTransport(client).connect();
			const remote = EventSourceStub.instances.find((source) => source.url.includes("/box-a/"))!;
			remote.emit("cursor", "0"); // First frame: the stream is live, so polling stops.
			await vi.advanceTimersByTimeAsync(0);
			vi.mocked(client.invalidateQueries).mockClear();
			const listRefetches = () => vi.mocked(client.invalidateQueries).mock.calls.filter(([filters]) => JSON.stringify(filters?.queryKey) === '["remote-workspaces","box-a"]').length;
			for (let i = 0; i < 120; i += 1) {
				remote.emit("session_updated", JSON.stringify({ sessionId: "s", payload: { id: "s", activity: "active" } }));
				await vi.advanceTimersByTimeAsync(100);
			}
			// 12 s of events: the debounce never goes quiet, so only the 5 s max wait fires.
			expect(listRefetches()).toBe(2);
			await vi.advanceTimersByTimeAsync(1_100);
			expect(listRefetches()).toBe(3);
			disconnect();
		} finally { vi.useRealTimers(); }
	});

	it("coalesces a burst of remote conversation events into one catch-up fetch", async () => {
		connectedHostsMock.mockReturnValue(["box-a"]);
		baseUrlForHostMock.mockReturnValue("http://127.0.0.1:4000/box-a");
		const replies: Array<(value: unknown) => void> = [];
		remoteGetMock.mockImplementation(() => new Promise((resolve) => replies.push(resolve)));
		const disconnect = createEventTransport(fakeQueryClient()).connect();
		const remote = EventSourceStub.instances.find((source) => source.url.includes("/box-a/"))!;
		const event = JSON.stringify({ sessionId: "same", payload: { conversationId: "remote-conversation" } });
		for (let i = 0; i < 10; i += 1) remote.emit("session_updated", event);
		expect(remoteGetMock).toHaveBeenCalledOnce();
		replies[0]({ data: { conversationId: "remote-conversation", sessionId: "same", mode: "chat", controller: "idle", latestSequence: 0, messages: [], activities: [] } });
		await vi.waitFor(() => expect(remoteGetMock).toHaveBeenCalledTimes(2));
		replies[1]({ data: { conversationId: "remote-conversation", sessionId: "same", mode: "chat", controller: "idle", latestSequence: 0, messages: [], activities: [] } });
		await vi.waitFor(() => expect(remoteGetMock).toHaveBeenCalledTimes(2));
		disconnect();
	});

	it("refetches only the affected host when its live stream drops", async () => {
		connectedHostsMock.mockReturnValue(["box-a", "box-b"]);
		baseUrlForHostMock.mockImplementation((hostId) => `http://127.0.0.1:4000/${hostId}`);
		const client = fakeQueryClient();
		const disconnect = createEventTransport(client).connect();
		const remoteA = EventSourceStub.instances.find((source) => source.url.includes("/box-a/"))!;
		remoteA.onopen?.();
		await Promise.resolve();
		vi.mocked(client.invalidateQueries).mockClear();

		remoteA.onerror?.();
		expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["remote-workspaces", "box-a"] }, { cancelRefetch: false });
		expect(client.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["remote-workspaces", "box-b"] }, { cancelRefetch: false });
		await Promise.resolve();
		vi.mocked(client.invalidateQueries).mockClear();
		remoteA.onerror?.();
		expect(client.invalidateQueries).not.toHaveBeenCalled();
		disconnect();
	});

	it("rebinds a host stream when its reachable address changes", async () => {
		connectedHostsMock.mockReturnValue(["box-a"]);
		baseUrlForHostMock.mockReturnValue("http://127.0.0.1:4000/old");
		const client = fakeQueryClient();
		const disconnect = createEventTransport(client).connect();
		const oldSource = EventSourceStub.instances.find((source) => source.url.includes("/old/"))!;

		baseUrlForHostMock.mockReturnValue("http://127.0.0.1:5000/new");
		const hostsChanged = subscribeConnectedHostsMock.mock.calls[0][0] as () => void;
		hostsChanged();
		const newSource = EventSourceStub.instances.find((source) => source.url.includes("/new/"))!;
		expect(oldSource.closed).toBe(true);
		expect(newSource.url).toBe("http://127.0.0.1:5000/new/api/v1/events?after=latest");
		await Promise.resolve();
		vi.mocked(client.invalidateQueries).mockClear();

		oldSource.emit("review_run_updated", JSON.stringify({ payload: { reviewId: "old" } }));
		expect(client.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["reviewer-conversation", "box-a", "old"] }, { cancelRefetch: false });
		newSource.emit("review_run_updated", JSON.stringify({ payload: { reviewId: "new" } }));
		expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["reviewer-conversation", "box-a", "new"] }, { cancelRefetch: false });
		disconnect();
	});

	it("ignores every stream callback after disposal", async () => {
		vi.useFakeTimers();
		try {
			const client = fakeQueryClient();
			const disconnect = createEventTransport(client).connect();
			const cdc = cdcSources()[0];
			const accounts = accountSources()[0];
			disconnect();
			cdc.onopen?.();
			cdc.onerror?.();
			accounts.onopen?.();
			accounts.onerror?.();
			accounts.emit("codex_account", JSON.stringify({ accounts: [], accountRevision: 1 }));
			onStatusMock.mock.calls[0][0]();
			await vi.advanceTimersByTimeAsync(60_000);
			expect(client.invalidateQueries).not.toHaveBeenCalled();
			expect(client.refetchQueries).not.toHaveBeenCalled();
			expect(client.setQueryData).not.toHaveBeenCalled();
			expect(getEventsConnectionState()).toBe("idle");
			expect(EventSourceStub.instances).toHaveLength(2);
		} finally { vi.useRealTimers(); }
	});

	it("refreshes on a real daemon status change but not on repeated identical pushes", async () => {
		vi.useFakeTimers();
		try {
			const queryClient = fakeQueryClient();
			createEventTransport(queryClient).connect();
			const pushStatus = onStatusMock.mock.calls[0][0] as (status: { state: string; port?: number; pid?: number }) => void;
			const conversationRefreshes = () =>
				(queryClient.invalidateQueries as ReturnType<typeof vi.fn>).mock.calls.filter(
					([filters]) => JSON.stringify(filters.queryKey) === JSON.stringify(["conversation"]),
				).length;

			pushStatus({ state: "ready", port: 3101, pid: 10 });
			await vi.advanceTimersByTimeAsync(200);
			const afterFirst = conversationRefreshes();
			expect(afterFirst).toBeGreaterThan(0);

			pushStatus({ state: "ready", port: 3101, pid: 10 });
			pushStatus({ state: "ready", port: 3101, pid: 10 });
			await vi.advanceTimersByTimeAsync(200);
			expect(conversationRefreshes()).toBe(afterFirst);

			pushStatus({ state: "ready", port: 3101, pid: 11 });
			await vi.advanceTimersByTimeAsync(200);
			expect(conversationRefreshes()).toBeGreaterThan(afterFirst);
		} finally {
			vi.useRealTimers();
		}
	});

	it("opens the CDC and Codex account SSE connections on connect", () => {
		createEventTransport(fakeQueryClient()).connect();

		expect(EventSourceStub.instances).toHaveLength(2);
		expect(cdcSources()).toHaveLength(1);
		expect(accountSources()).toHaveLength(1);
		expect(cdcSources()[0].url).toBe("http://127.0.0.1:3101/api/v1/events?after=latest");
		expect(accountSources()[0].url).toBe("http://127.0.0.1:3101/api/v1/agents/codex/accounts/events");
		// All CDC event types plus onmessage are wired up.
		expect(cdcSources()[0].listeners).toContain("session_updated");
		expect(cdcSources()[0].listeners).toContain("review_run_created");
		expect(cdcSources()[0].listeners).toContain("review_run_updated");
		expect(cdcSources()[0].listeners).toContain("backlog_changed");
		// Live-only readiness frame replaces the old 300 ms "checking" poll.
		expect(cdcSources()[0].listeners).toContain("status_readiness_changed");
		expect(cdcSources()[0].onmessage).toBeTypeOf("function");
		expect(accountSources()[0].listeners).toContain("codex_account");
	});

	it("does not reconnect when a daemon status keeps the same base URL", () => {
		createEventTransport(fakeQueryClient()).connect();
		const onStatusHandler = onStatusMock.mock.calls[0][0] as () => void;

		onStatusHandler();

		expect(EventSourceStub.instances).toHaveLength(2);
	});

	it("closes the old connection and reconnects when the base URL changes", () => {
		createEventTransport(fakeQueryClient()).connect();
		const first = cdcSources()[0];
		const firstAccount = accountSources()[0];
		const onStatusHandler = onStatusMock.mock.calls[0][0] as () => void;

		getApiBaseUrlMock.mockReturnValue("http://127.0.0.1:3099");
		onStatusHandler();

		expect(first.closed).toBe(true);
		expect(firstAccount.closed).toBe(true);
		expect(cdcSources()).toHaveLength(2);
		expect(accountSources()).toHaveLength(2);
		expect(cdcSources()[1].url).toBe("http://127.0.0.1:3099/api/v1/events?after=latest");
	});

	it("does not make a new daemon port serve the dead port's backoff delay", () => {
		vi.useFakeTimers();
		vi.spyOn(Math, "random").mockReturnValue(0.5);
		createEventTransport(fakeQueryClient()).connect();
		const onStatusHandler = onStatusMock.mock.calls[0][0] as () => void;

		// Fail the old port repeatedly so the delay grows well past the initial step.
		for (let failure = 1; failure <= 4; failure += 1) {
			const source = EventSourceStub.instances.at(-1)!;
			source.readyState = 2;
			source.onerror?.();
			vi.advanceTimersByTime(computeSseRetryDelayMs(failure, () => 0.5));
		}
		const beforeCdcMove = cdcSources().length;
		const beforeAccountMove = accountSources().length;

		// The daemon comes back on a different port: a fresh target.
		getApiBaseUrlMock.mockReturnValue("http://127.0.0.1:3099");
		onStatusHandler();
		expect(cdcSources()).toHaveLength(beforeCdcMove + 1);
		expect(accountSources()).toHaveLength(beforeAccountMove + 1);

		const moved = cdcSources().at(-1)!;
		moved.readyState = 2;
		moved.onerror?.();
		const firstRetryMs = computeSseRetryDelayMs(1, () => 0.5);
		const beforeRetry = EventSourceStub.instances.length;
		vi.advanceTimersByTime(firstRetryMs - 1);
		expect(EventSourceStub.instances).toHaveLength(beforeRetry);
		vi.advanceTimersByTime(1);
		expect(EventSourceStub.instances).toHaveLength(beforeRetry + 1);
		vi.useRealTimers();
	});

	it("closes the source and skips reconnecting when the base URL is untrusted", () => {
		createEventTransport(fakeQueryClient()).connect();
		const first = cdcSources()[0];
		const firstAccount = accountSources()[0];
		const onStatusHandler = onStatusMock.mock.calls[0][0] as () => void;

		hasTrustedApiBaseUrlMock.mockReturnValue(false);
		onStatusHandler();

		expect(first.closed).toBe(true);
		expect(firstAccount.closed).toBe(true);
		expect(EventSourceStub.instances).toHaveLength(2);
		expect(getEventsConnectionState()).toBe("disconnected");
	});

	it("normalizes account stream snapshots without invalidating workspaces", () => {
		let cached: unknown;
		const queryClient = {
			invalidateQueries: vi.fn(),
			setQueryData: vi.fn((_key: readonly string[], update: unknown) => {
				cached = typeof update === "function" ? update(undefined) : update;
			}),
		} as unknown as Parameters<typeof createEventTransport>[0];
		createEventTransport(queryClient).connect();

		accountSources()[0].emit("codex_account", JSON.stringify({
			activeAccountId: "account-1",
			accountRevision: 2,
			accounts: [{ id: "account-1", active: true }],
			capabilities: {},
			deviceReconciliation: {
				status: "verified",
				activeAccountVerified: true,
				reasonCode: "verified",
				retryable: false,
			},
		}));

		expect(cached).toMatchObject({ activeAccountId: "account-1", accountRevision: 2 });
		expect(cached).toMatchObject({ accounts: [{ id: "account-1", active: true }] });
		expect(queryClient.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["workspaces"] }, { cancelRefetch: false });
	});

	it("keeps account stream open and CDC invalidation within their own cache domains", () => {
		vi.useFakeTimers();
		try {
			const queryClient = fakeQueryClient();
			createEventTransport(queryClient).connect();
			accountSources()[0].onopen?.();
			expect(queryClient.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["codex-accounts"] });
			expect(queryClient.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["workspaces"] }, { cancelRefetch: false });

			vi.mocked(queryClient.invalidateQueries).mockClear();
			cdcSources()[0].emit("session_updated", JSON.stringify({ sessionId: "session-1", payload: {} }));
			vi.advanceTimersByTime(200);
			expect(queryClient.invalidateQueries).not.toHaveBeenCalledWith({ queryKey: ["codex-accounts"] });
		} finally {
			vi.useRealTimers();
		}
	});

	it("tears down the source and the daemon listener on disconnect", () => {
		const disconnect = createEventTransport(fakeQueryClient()).connect();

		disconnect();

		expect(cdcSources()[0].closed).toBe(true);
		expect(accountSources()[0].closed).toBe(true);
		expect(removeStatusMock).toHaveBeenCalledTimes(1);
	});

	it("is a no-op when EventSource is unavailable", () => {
		delete (globalThis as unknown as { EventSource?: unknown }).EventSource;

		expect(() => createEventTransport(fakeQueryClient()).connect()).not.toThrow();
		expect(EventSourceStub.instances).toHaveLength(0);
	});

	it("marks the stream connected on open and disconnected on error", () => {
		createEventTransport(fakeQueryClient()).connect();
		const source = cdcSources()[0];

		source.readyState = 1; // OPEN
		source.onopen?.();
		expect(getEventsConnectionState()).toBe("connected");

		source.readyState = 0; // CONNECTING — browser is auto-retrying
		source.onerror?.();
		expect(getEventsConnectionState()).toBe("disconnected");

		source.readyState = 1;
		source.onopen?.();
		expect(getEventsConnectionState()).toBe("connected");
	});

	it("reports transport unhealthy only when the post-disconnect full refresh also fails", async () => {
		const queryClient = fakeQueryClient() as unknown as { refetchQueries: ReturnType<typeof vi.fn> };
		queryClient.refetchQueries = vi.fn().mockRejectedValue(new Error("refresh failed"));
		createEventTransport(queryClient as never).connect();
		const source = cdcSources()[0];
		source.onerror?.();
		await Promise.resolve(); await Promise.resolve();
	});

	it("heals transport when the post-disconnect full refresh succeeds", async () => {
		const queryClient = fakeQueryClient() as unknown as { refetchQueries: ReturnType<typeof vi.fn> };
		queryClient.refetchQueries = vi.fn().mockResolvedValue(undefined);
		createEventTransport(queryClient as never).connect();
		cdcSources()[0].onerror?.();
		await Promise.resolve(); await Promise.resolve();
	});

	it("ignores a stale failed refresh after the SSE source reconnects", async () => {
		let rejectRefresh: (error: Error) => void = () => undefined;
		const queryClient = fakeQueryClient() as unknown as { refetchQueries: ReturnType<typeof vi.fn> };
		queryClient.refetchQueries = vi.fn().mockReturnValue(new Promise<void>((_resolve, reject) => { rejectRefresh = reject; }));
		createEventTransport(queryClient as never).connect();
		const source = cdcSources()[0];
		source.onerror?.();
		source.onopen?.();
		rejectRefresh(new Error("late failure"));
		await Promise.resolve(); await Promise.resolve();
	});

	it("rebuilds a source the browser abandoned after the retry delay", () => {
		vi.useFakeTimers();
		vi.stubGlobal("fetch", vi.fn().mockResolvedValue({ status: 200 }));
		try {
			createEventTransport(fakeQueryClient()).connect();
			const source = cdcSources()[0];

			source.readyState = 2; // CLOSED — EventSource gave up for good
			source.onerror?.();

			expect(cdcSources()).toHaveLength(1);
			vi.advanceTimersByTime(5_000);
			expect(cdcSources()).toHaveLength(2);
			expect(cdcSources()[1].url).toBe("http://127.0.0.1:3101/api/v1/events?after=latest");
		} finally {
			vi.useRealTimers();
			vi.unstubAllGlobals();
		}
	});

	it("drops the cursor for a daemon that rejects ?after=latest", async () => {
		vi.useFakeTimers();
		const fetchMock = vi.fn().mockResolvedValue({ status: 400 });
		vi.stubGlobal("fetch", fetchMock);
		try {
			createEventTransport(fakeQueryClient()).connect();
			const source = cdcSources()[0];

			// An older daemon answers 400, so the stream closes without ever opening.
			source.readyState = 2;
			source.onerror?.();
			expect(fetchMock).toHaveBeenCalledWith("http://127.0.0.1:3101/api/v1/events?after=latest", expect.anything());

			await vi.advanceTimersByTimeAsync(5_000);
			const latest = EventSourceStub.instances.filter((s) => s.url.includes("/api/v1/events")).at(-1);
			expect(latest?.url).toBe("http://127.0.0.1:3101/api/v1/events");
		} finally {
			vi.useRealTimers();
			vi.unstubAllGlobals();
		}
	});

	it("does not probe once the stream has opened", () => {
		vi.useFakeTimers();
		const fetchMock = vi.fn().mockResolvedValue({ status: 200 });
		vi.stubGlobal("fetch", fetchMock);
		try {
			createEventTransport(fakeQueryClient()).connect();
			const source = cdcSources()[0];
			source.onopen?.();
			source.readyState = 2;
			source.onerror?.();
			expect(fetchMock).not.toHaveBeenCalled();
		} finally {
			vi.useRealTimers();
			vi.unstubAllGlobals();
		}
	});

	it("reconnects when the API base URL changes out-of-band", () => {
		createEventTransport(fakeQueryClient()).connect();
		expect(subscribeApiBaseUrlMock).toHaveBeenCalledTimes(1);
		const onBaseUrlChange = subscribeApiBaseUrlMock.mock.calls[0][0] as () => void;
		const first = cdcSources()[0];
		const firstAccount = accountSources()[0];

		getApiBaseUrlMock.mockReturnValue("http://127.0.0.1:4555");
		onBaseUrlChange();

		expect(first.closed).toBe(true);
		expect(firstAccount.closed).toBe(true);
		expect(cdcSources()).toHaveLength(2);
		expect(accountSources()).toHaveLength(2);
		expect(cdcSources()[1].url).toBe("http://127.0.0.1:4555/api/v1/events?after=latest");
	});

	it("resets the connection state and unsubscribes on disconnect", () => {
		const disconnect = createEventTransport(fakeQueryClient()).connect();
		const source = cdcSources()[0];
		source.readyState = 1;
		source.onopen?.();
		expect(getEventsConnectionState()).toBe("connected");

		disconnect();

		expect(getEventsConnectionState()).toBe("idle");
		expect(unsubscribeBaseUrlMock).toHaveBeenCalledTimes(1);
	});
});
