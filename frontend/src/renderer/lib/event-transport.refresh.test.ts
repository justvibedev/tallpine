import { cdcSources, fakeQueryClient, refreshSessionMock } from "./event-transport-test-helpers";
import { afterEach, describe, expect, it, vi } from "vitest";
import { InfiniteQueryObserver, QueryClient, QueryObserver } from "@tanstack/react-query";
import { createEventTransport } from "./event-transport";

describe("bounded live refresh", () => {
	const emit = (sessionId = "chat-1") => cdcSources()[0].emit("session_updated", JSON.stringify({ sessionId, payload: { conversationId: "conv-1" } }));
	afterEach(() => vi.useRealTimers());

	it("refreshes throughout continuous 100ms events rather than waiting for silence", async () => {
		vi.useFakeTimers();
		const client = fakeQueryClient();
		const disconnect = createEventTransport(client).connect();
		// The first event flushes immediately (leading edge); the rest are paced
		// to one flush per window, so a busy stream keeps updating throughout.
		emit();
		expect(client.invalidateQueries).toHaveBeenCalledTimes(1);
		for (let elapsed = 100; elapsed < 2_000; elapsed += 100) {
			emit();
			await vi.advanceTimersByTimeAsync(100);
			expect(client.invalidateQueries).toHaveBeenCalled();
		}
		await vi.advanceTimersByTimeAsync(100);
		expect(client.invalidateQueries).toHaveBeenCalledTimes(14);
		disconnect();
	});

	it("deduplicates sessions within a window and discards pending work on disposal", async () => {
		vi.useFakeTimers();
		const client = fakeQueryClient();
		const disconnect = createEventTransport(client).connect();
		emit("a"); // leading edge flushes immediately
		expect(client.invalidateQueries).toHaveBeenCalledTimes(1);
		emit("a"); emit("b"); // coalesced into the trailing window
		await vi.advanceTimersByTimeAsync(150);
		// Within the window the repeated "a" and the new "b" flush once each.
		expect(client.invalidateQueries).toHaveBeenCalledTimes(3);
		emit("c");
		disconnect();
		emit("late");
		await vi.advanceTimersByTimeAsync(500);
		expect(client.invalidateQueries).toHaveBeenCalledTimes(3);
	});

	it("lets slow fetches finish and catches up once for events during the fetch", async () => {
		vi.useFakeTimers();
		const client = fakeQueryClient();
		let finish!: () => void;
		vi.mocked(client.invalidateQueries).mockReturnValueOnce(new Promise<void>((resolve) => { finish = resolve; }));
		const disconnect = createEventTransport(client).connect();
		emit();
		await vi.advanceTimersByTimeAsync(150);
		for (let i = 0; i < 5; i++) { emit(); await vi.advanceTimersByTimeAsync(150); }
		expect(client.invalidateQueries).toHaveBeenCalledTimes(1);
		expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["conversation", "chat-1"] }, { cancelRefetch: false });
		finish();
		await vi.advanceTimersByTimeAsync(0);
		expect(client.invalidateQueries).toHaveBeenCalledTimes(2);
		disconnect();
	});

	it("catches up after a fetch started outside the transport without cancelling it", async () => {
		vi.useFakeTimers();
		const client = fakeQueryClient();
		vi.mocked(client.isFetching).mockReturnValueOnce(1);
		const disconnect = createEventTransport(client).connect();
		emit();
		await vi.advanceTimersByTimeAsync(150);
		expect(client.invalidateQueries).toHaveBeenCalledTimes(2);
		disconnect();
	});

	it("drops a queued catch-up when disposed during a fetch", async () => {
		vi.useFakeTimers();
		const client = fakeQueryClient();
		let finish!: () => void;
		vi.mocked(client.invalidateQueries).mockReturnValueOnce(new Promise<void>((resolve) => { finish = resolve; }));
		const disconnect = createEventTransport(client).connect();
		emit(); await vi.advanceTimersByTimeAsync(150);
		emit(); await vi.advanceTimersByTimeAsync(150);
		disconnect(); finish(); await vi.advanceTimersByTimeAsync(0);
		expect(client.invalidateQueries).toHaveBeenCalledTimes(1);
	});
});

describe("workspace list refresh from CDC", () => {
	// Usage bookkeeping (and, rarely, agent switches, cleanup facts and reported
	// PRs) emits session_updated with nothing but the session id.
	const idOnly = (sessionId: string) =>
		cdcSources()[0].emit("session_updated", JSON.stringify({ sessionId, type: "session_updated", payload: { id: sessionId } }));
	// The sessions-row trigger's payload, as backend migration 0191 builds it.
	const sessionRow = (sessionId: string, activity: string) =>
		cdcSources()[0].emit("session_updated", JSON.stringify({
			sessionId,
			type: "session_updated",
			payload: {
				id: sessionId, activity, isTerminated: false, terminateOnPrMerge: false, previewUrl: "", previewRevision: 0,
				isPinned: false, mode: "chat", autoInjectReview: true, autoInjectCI: true, autoReviewEnabled: false, provisionState: "ready",
			},
		}));
	// An event that names no session, so only the whole list can absorb it.
	const unattributed = () => cdcSources()[0].emit("pr_updated", JSON.stringify({ type: "pr_updated", payload: { number: 1 } }));
	const workspaceRefreshes = (client: ReturnType<typeof fakeQueryClient>) =>
		vi.mocked(client.invalidateQueries).mock.calls.filter(([filters]) => JSON.stringify(filters?.queryKey) === '["workspaces"]').length;
	const patchesOf = (sessionId: string) => refreshSessionMock.mock.calls.filter(([, id]) => id === sessionId).length;
	afterEach(() => vi.useRealTimers());

	it("patches the session an event names instead of refetching the list", async () => {
		vi.useFakeTimers();
		const client = fakeQueryClient();
		const disconnect = createEventTransport(client).connect();
		sessionRow("a", "active");
		await vi.advanceTimersByTimeAsync(150);
		expect(refreshSessionMock).toHaveBeenCalledWith(client, "a");
		expect(refreshSessionMock).toHaveBeenCalledTimes(1);
		await vi.advanceTimersByTimeAsync(10_000);
		expect(workspaceRefreshes(client)).toBe(0);
		disconnect();
	});

	it("refetches the whole list for the project-level event an ended lane sends, patching no session", async () => {
		vi.useFakeTimers();
		const client = fakeQueryClient();
		const disconnect = createEventTransport(client).connect();
		cdcSources()[0].emit(
			"session_updated",
			JSON.stringify({ type: "session_updated", projectId: "ao", payload: { removed: "tallpine-9", reason: "lane_ended" } }),
		);
		await vi.advanceTimersByTimeAsync(10_000);
		expect(workspaceRefreshes(client)).toBe(1);
		expect(refreshSessionMock).not.toHaveBeenCalled();
		disconnect();
	});

	it("reads a streaming session at most twice a second and never concurrently", async () => {
		vi.useFakeTimers();
		const client = fakeQueryClient();
		let running = 0;
		let overlapped = false;
		refreshSessionMock.mockImplementation(async () => {
			running += 1;
			overlapped ||= running > 1;
			await new Promise((resolve) => setTimeout(resolve, 100));
			running -= 1;
			return "patched";
		});
		const disconnect = createEventTransport(client).connect();
		// 28 events/s (the post-restart peak) for 5 s, across two sessions.
		for (let elapsed = 0; elapsed < 5_000; elapsed += 70) {
			sessionRow(elapsed % 140 === 0 ? "a" : "b", elapsed % 210 === 0 ? "active" : "idle");
			await vi.advanceTimersByTimeAsync(70);
		}
		await vi.advanceTimersByTimeAsync(1_000);
		expect(overlapped).toBe(false);
		expect(patchesOf("a")).toBeLessThanOrEqual(11);
		expect(patchesOf("b")).toBeLessThanOrEqual(11);
		expect(patchesOf("a")).toBeGreaterThan(1);
		expect(workspaceRefreshes(client)).toBe(0);
		disconnect();
	});

	it("refetches the whole list on a trailing debounce with a max wait", async () => {
		vi.useFakeTimers();
		const client = fakeQueryClient();
		const stamps: number[] = [];
		vi.mocked(client.invalidateQueries).mockImplementation((filters) => {
			if (JSON.stringify(filters?.queryKey) === '["workspaces"]') stamps.push(Date.now());
			return Promise.resolve();
		});
		const disconnect = createEventTransport(client).connect();
		const start = Date.now();
		// Unattributed events every 100 ms for 12 s: the debounce never goes quiet,
		// so only the 5 s max wait releases a refetch.
		for (let elapsed = 0; elapsed < 12_000; elapsed += 100) {
			unattributed();
			await vi.advanceTimersByTimeAsync(100);
		}
		expect(stamps.map((at) => Math.round((at - start) / 1_000))).toEqual([5, 10]);
		// Once the stream goes quiet, one more refetch follows a second later.
		await vi.advanceTimersByTimeAsync(1_100);
		expect(stamps).toHaveLength(3);
		for (let i = 1; i < stamps.length; i += 1) expect(stamps[i] - stamps[i - 1]).toBeGreaterThanOrEqual(1_000);
		expect(refreshSessionMock).not.toHaveBeenCalled();
		disconnect();
	});

	it("refetches the list once, after a quiet second, when a patch cannot place its session", async () => {
		vi.useFakeTimers();
		const client = fakeQueryClient();
		refreshSessionMock.mockResolvedValue("refetch");
		const disconnect = createEventTransport(client).connect();
		sessionRow("a", "active");
		await vi.advanceTimersByTimeAsync(600);
		expect(workspaceRefreshes(client)).toBe(0);
		await vi.advanceTimersByTimeAsync(1_000);
		expect(workspaceRefreshes(client)).toBe(1);
		disconnect();
	});

	it("falls back to the list when a patch fails", async () => {
		vi.useFakeTimers();
		const client = fakeQueryClient();
		refreshSessionMock.mockRejectedValue(new Error("offline"));
		const disconnect = createEventTransport(client).connect();
		sessionRow("a", "active");
		await vi.advanceTimersByTimeAsync(1_700);
		expect(workspaceRefreshes(client)).toBe(1);
		disconnect();
	});

	it("refetches the list at once when status readiness changes, without the debounce", async () => {
		vi.useFakeTimers();
		const client = fakeQueryClient();
		const disconnect = createEventTransport(client).connect();
		cdcSources()[0].handlers.get("status_readiness_changed")?.(new MessageEvent("status_readiness_changed", { data: "{}" }));
		await vi.advanceTimersByTimeAsync(150);
		expect(workspaceRefreshes(client)).toBe(1);
		disconnect();
	});

	it("reads the list at once for an event with no session to patch after a reconnect", async () => {
		const client = fakeQueryClient();
		const disconnect = createEventTransport(client).connect();
		vi.mocked(client.invalidateQueries).mockClear();
		cdcSources()[0].onopen?.();
		await vi.waitFor(() => expect(workspaceRefreshes(client)).toBe(1));
		disconnect();
	});

	it("reads an id-only update's session at most once per interval", async () => {
		vi.useFakeTimers();
		const client = fakeQueryClient();
		const disconnect = createEventTransport(client).connect();
		// Three running agents whose usage is recorded every 100 ms for 12 s.
		for (let elapsed = 0; elapsed < 12_000; elapsed += 100) {
			for (const sessionId of ["a", "b", "c"]) idOnly(sessionId);
			await vi.advanceTimersByTimeAsync(100);
		}
		// The first update reads at once (t=0), then once at 5 s and 10 s.
		for (const sessionId of ["a", "b", "c"]) expect(patchesOf(sessionId)).toBe(3);
		// While the patch waits, the session's own caches still refresh at once.
		idOnly("d");
		await vi.advanceTimersByTimeAsync(150);
		expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["editor-handoff", "d"] }, { cancelRefetch: false });
		expect(client.invalidateQueries).toHaveBeenCalledWith({ queryKey: ["conversation", "d"] }, { cancelRefetch: false });
		expect(workspaceRefreshes(client)).toBe(0);
		disconnect();
	});

	it("keeps status changes prompt while id-only updates wait", async () => {
		vi.useFakeTimers();
		const client = fakeQueryClient();
		const disconnect = createEventTransport(client).connect();
		idOnly("busy");
		await vi.advanceTimersByTimeAsync(1_000);
		idOnly("busy");
		await vi.advanceTimersByTimeAsync(150);
		expect(patchesOf("busy")).toBe(1);

		sessionRow("a", "active");
		await vi.advanceTimersByTimeAsync(150);
		expect(patchesOf("a")).toBe(1);
		cdcSources()[0].emit("session_created", JSON.stringify({ sessionId: "new", type: "session_created", payload: { id: "new" } }));
		await vi.advanceTimersByTimeAsync(150);
		expect(patchesOf("new")).toBe(1);
		// The waiting id-only update still lands once its interval is up.
		await vi.advanceTimersByTimeAsync(5_000);
		expect(patchesOf("busy")).toBe(2);
		disconnect();
	});

	it("drops a waiting id-only read on disconnect", async () => {
		vi.useFakeTimers();
		const client = fakeQueryClient();
		const disconnect = createEventTransport(client).connect();
		idOnly("a");
		await vi.advanceTimersByTimeAsync(1_000);
		idOnly("a");
		disconnect();
		await vi.advanceTimersByTimeAsync(6_000);
		expect(patchesOf("a")).toBe(1);
	});
});

it("does not cancel an unrelated inactive workspace fetch on CDC", async () => {
	const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	const key = ["workspaces"];
	let finish!: (value: number) => void;
	const disconnect = createEventTransport(client).connect();
	const pending = client.fetchQuery({
		queryKey: key,
		queryFn: () => new Promise<number>((resolve) => { finish = resolve; }),
	});
	const result = pending.then((value) => ({ value }), (error: unknown) => ({ error }));
	try {
		cdcSources()[0].emit("session_updated", JSON.stringify({ sessionId: "another-session", payload: {} }));
		finish(1);
		expect(await result).toEqual({ value: 1 });
	} finally { disconnect(); client.clear(); }
});

it("keeps a prefetched conversation stale when CDC arrives before its response", async () => {
	const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 10_000 } } });
	const key = ["conversation", "prefetched-chat"];
	let finishFirst!: (value: number) => void;
	let requests = 0;
	const options = {
		queryKey: key,
		initialPageParam: undefined,
		getNextPageParam: () => undefined,
		queryFn: () => {
			requests++;
			return requests === 1 ? new Promise<number>((resolve) => { finishFirst = resolve; }) : Promise.resolve(2);
		},
	};
	const disconnect = createEventTransport(client).connect();
	const pending = client.prefetchInfiniteQuery(options);
	try {
		cdcSources()[0].emit("session_updated", JSON.stringify({ sessionId: "prefetched-chat", payload: { conversationId: "conv-1" } }));
		finishFirst(1);
		await pending;
		await vi.waitFor(() => expect(client.getQueryState(key)?.isInvalidated).toBe(true));
		const observer = new InfiniteQueryObserver(client, options);
		const unsubscribe = observer.subscribe(() => undefined);
		try {
			await vi.waitFor(() => expect(client.getQueryData<{ pages: number[] }>(key)?.pages).toEqual([2]));
			expect(requests).toBe(2);
		} finally { unsubscribe(); }
	} finally { disconnect(); client.clear(); }
});


it("preserves real TanStack requests and fetches the newest snapshot after queued CDC", async () => {
	vi.useFakeTimers();
	const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	const finishes: Array<(value: number) => void> = [];
	let aborts = 0;
	const observer = new QueryObserver(client, {
		queryKey: ["conversation", "slow-chat"],
		initialData: 0,
		staleTime: Infinity,
		queryFn: ({ signal }) => {
			signal.addEventListener("abort", () => { aborts++; });
			return new Promise<number>((resolve) => finishes.push(resolve));
		},
	});
	const unsubscribe = observer.subscribe(() => undefined);
	const disconnect = createEventTransport(client).connect();
	const emit = () => cdcSources()[0].emit("session_updated", JSON.stringify({ sessionId: "slow-chat", payload: { conversationId: "conv-1" } }));
	try {
		emit(); await vi.advanceTimersByTimeAsync(150);
		expect(finishes).toHaveLength(1);
		for (let i = 0; i < 5; i++) { emit(); await vi.advanceTimersByTimeAsync(150); }
		expect(finishes).toHaveLength(1);
		expect(aborts).toBe(0);
		finishes[0](1); await vi.advanceTimersByTimeAsync(0);
		expect(client.getQueryData(["conversation", "slow-chat"])).toBe(1);
		expect(finishes).toHaveLength(2);
		finishes[1](2); await vi.advanceTimersByTimeAsync(0);
		expect(client.getQueryData(["conversation", "slow-chat"])).toBe(2);
		expect(aborts).toBe(0);
	} finally {
		disconnect(); unsubscribe(); client.clear(); vi.useRealTimers();
	}
});

it("refreshes again when a root catch-up joins an older targeted conversation fetch", async () => {
	vi.useFakeTimers();
	const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	const finishes: Record<string, Array<(value: number) => void>> = { a: [], b: [] };
	let aborts = 0;
	const unsubscribes = ["a", "b"].map((sessionId) => new QueryObserver(client, {
		queryKey: ["conversation", sessionId],
		initialData: 0,
		staleTime: Infinity,
		queryFn: ({ signal }) => {
			signal.addEventListener("abort", () => { aborts++; });
			return new Promise<number>((resolve) => finishes[sessionId].push(resolve));
		},
	}).subscribe(() => undefined));
	const disconnect = createEventTransport(client).connect();
	try {
		cdcSources()[0].onopen?.();
		await vi.advanceTimersByTimeAsync(150);
		finishes.a[0](1);
		await vi.advanceTimersByTimeAsync(0);

		// A targeted fetch starts while B keeps the original root refresh open.
		cdcSources()[0].emit("session_updated", JSON.stringify({ sessionId: "a", payload: { conversationId: "conv-a" } }));
		await vi.advanceTimersByTimeAsync(150);
		expect(finishes.a).toHaveLength(2);
		// A reconnect now requires a snapshot newer than that targeted fetch.
		cdcSources()[0].onopen?.();
		await vi.advanceTimersByTimeAsync(150);
		finishes.b[0](1);
		await vi.advanceTimersByTimeAsync(0);
		expect(finishes.b).toHaveLength(2);

		finishes.a[1](1);
		finishes.b[1](2);
		await vi.advanceTimersByTimeAsync(0);
		expect(finishes.a).toHaveLength(3);
		finishes.a[2](2);
		finishes.b[2](2);
		await vi.advanceTimersByTimeAsync(0);
		expect(client.getQueryData(["conversation", "a"])).toBe(2);
		expect(client.isFetching()).toBe(0);
		expect(finishes.a).toHaveLength(3);
		expect(finishes.b).toHaveLength(3);
		expect(aborts).toBe(0);
	} finally {
		disconnect();
		unsubscribes.forEach((unsubscribe) => unsubscribe());
		client.clear();
		vi.useRealTimers();
	}
});
