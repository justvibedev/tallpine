import { deferred, postMock } from "./useConversation.test.setup";
import { renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act } from "react";
import { describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import { useConversationCommands } from "./conversation";

describe("accepted conversation sends", () => {
	it("keeps a local echo through acceptance until its durable turn is observed", async () => {
		const response = deferred<{ data: { turnId: string }; error: undefined }>();
		postMock.mockReturnValue(response.promise);
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		const HookWrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const { result } = renderHook(() => useConversationCommands("tallpine-local-echo"), {
			wrapper: HookWrapper,
		});

		let sending!: Promise<unknown>;
		act(() => {
			sending = result.current.send("show my message first");
		});
		await waitFor(() => {
			expect(result.current.localEchos).toHaveLength(1);
		});
		expect(result.current.localEchos[0]).toMatchObject({ text: "show my message first" });
		expect(result.current.localEchos[0]?.turnId).toBeUndefined();

		response.resolve({ data: { turnId: "turn-local-echo" }, error: undefined });
		await act(async () => {
			await sending;
		});
		await waitFor(() =>
			expect(result.current.localEchos).toMatchObject([
				{ text: "show my message first", turnId: "turn-local-echo" },
			]),
		);

		act(() => result.current.acknowledgeLocalEcho("turn-local-echo"));
		await waitFor(() => expect(result.current.localEchos).toEqual([]));
	});

	it("keeps each accepted turn attached to the session that initiated it", async () => {
		const firstResponse = deferred<{
			data: { turnId: string };
			error: undefined;
		}>();
		postMock.mockImplementation(
			(_path: string, request: { params: { path: { sessionId: string } } }) =>
				request.params.path.sessionId === "tallpine-1"
					? firstResponse.promise
					: Promise.resolve({ data: { turnId: "turn-2" }, error: undefined }),
		);
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		const HookWrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const { result, rerender } = renderHook(
			({ sessionId }) => useConversationCommands(sessionId),
			{ initialProps: { sessionId: "tallpine-1" }, wrapper: HookWrapper },
		);

		let firstSend!: Promise<unknown>;
		act(() => {
			firstSend = result.current.send("first session work");
		});
		rerender({ sessionId: "tallpine-2" });
		await act(async () => {
			await result.current.send("second session work");
		});
		firstResponse.resolve({ data: { turnId: "turn-1" }, error: undefined });
		await act(async () => {
			await firstSend;
		});

		await waitFor(() => expect(result.current.pendingAcceptedTurnId).toBe("turn-2"));
		rerender({ sessionId: "tallpine-1" });
		expect(result.current.pendingAcceptedTurnId).toBe("turn-1");
	});

	it("retains an in-flight send when Chat unmounts before the response", async () => {
		const response = deferred<{
			data: { turnId: string };
			error: undefined;
		}>();
		postMock.mockReturnValue(response.promise);
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		const HookWrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const firstMount = renderHook(() => useConversationCommands("tallpine-in-flight-remount"), {
			wrapper: HookWrapper,
		});

		let sendRequest!: Promise<unknown>;
		act(() => {
			sendRequest = firstMount.result.current.send("still posting");
		});
		await waitFor(() => {
			expect(firstMount.result.current.busy).toBe(true);
		});
		firstMount.unmount();

		const secondMount = renderHook(() => useConversationCommands("tallpine-in-flight-remount"), {
			wrapper: HookWrapper,
		});
		expect(secondMount.result.current.busy).toBe(true);
		expect(secondMount.result.current.pendingAcceptedTurnId).toBeUndefined();

		response.resolve({ data: { turnId: "turn-after-deferred-response" }, error: undefined });
		await act(async () => {
			await sendRequest;
		});
		await waitFor(() => {
			expect(secondMount.result.current.pendingAcceptedTurnId).toBe(
				"turn-after-deferred-response",
			);
		});
	});

	it("clears an in-flight send sentinel when the request fails", async () => {
		postMock.mockResolvedValue({
			data: undefined,
			error: { code: "CHAT_SEND_FAILED" },
		});
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		const HookWrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const { result } = renderHook(() => useConversationCommands("tallpine-send-failure"), {
			wrapper: HookWrapper,
		});

		await act(async () => {
			await result.current.send("this will fail").catch(() => {});
		});

		await waitFor(() => {
			expect(result.current.pendingAcceptedTurnId).toBeUndefined();
			expect(result.current.busy).toBe(false);
		});
	});

	it("clears an in-flight sentinel when the daemon confirms a duplicate without a turn id", async () => {
		postMock.mockResolvedValue({
			data: { duplicate: true },
			error: undefined,
		});
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		const HookWrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const firstMount = renderHook(() => useConversationCommands("tallpine-duplicate-send"), {
			wrapper: HookWrapper,
		});

		await act(async () => {
			await firstMount.result.current.send("idempotent retry");
		});
		firstMount.unmount();
		const secondMount = renderHook(() => useConversationCommands("tallpine-duplicate-send"), {
			wrapper: HookWrapper,
		});

		expect(secondMount.result.current.pendingAcceptedTurnId).toBeUndefined();
		expect(secondMount.result.current.busy).toBe(false);
	});

	it("retains an accepted turn when its follow-up conversation refresh fails", async () => {
		postMock.mockResolvedValue({
			data: { duplicate: false, turnId: "turn-refresh-failed" },
			error: undefined,
		});
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		vi.spyOn(queryClient, "invalidateQueries").mockRejectedValue(new Error("refresh failed"));
		const HookWrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const firstMount = renderHook(() => useConversationCommands("tallpine-refresh-failure"), {
			wrapper: HookWrapper,
		});

		let sendError: unknown;
		await act(async () => {
			try {
				await firstMount.result.current.send("accepted before refresh failed");
			} catch (error) {
				sendError = error;
			}
		});
		expect(sendError).toBeUndefined();

		firstMount.unmount();
		const secondMount = renderHook(() => useConversationCommands("tallpine-refresh-failure"), {
			wrapper: HookWrapper,
		});
		expect(secondMount.result.current.pendingAcceptedTurnId).toBe("turn-refresh-failed");
		expect(secondMount.result.current.busy).toBe(false);
	});

	it("releases the dispatch sentinel immediately when the daemon queues mid-turn", async () => {
		postMock
			.mockResolvedValueOnce({
				data: { duplicate: false, turnId: "turn-queued-1", state: "queued" as const },
				error: undefined,
			})
			.mockResolvedValueOnce({
				data: { duplicate: false, turnId: "turn-queued-2", state: "queued" as const },
				error: undefined,
			});
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		const HookWrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const { result } = renderHook(() => useConversationCommands("tallpine-queue-chain"), {
			wrapper: HookWrapper,
		});

		await act(async () => {
			await result.current.send("first queued");
		});
		await waitFor(() => expect(result.current.busy).toBe(false));
		expect(result.current.pendingAcceptedTurnId).toBeUndefined();

		await act(async () => {
			await result.current.send("second queued");
		});

		expect(postMock).toHaveBeenCalledTimes(2);
	});

	it("admits only one same-session send before React can publish busy state", async () => {
		const firstResponse = deferred<{
			data: { duplicate: false; turnId: string };
			error: undefined;
		}>();
		postMock
			.mockImplementationOnce(() => firstResponse.promise)
			.mockResolvedValueOnce({
				data: { duplicate: false, turnId: "turn-overlap-second" },
				error: undefined,
			});
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		const HookWrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const { result } = renderHook(() => useConversationCommands("tallpine-overlap"), {
			wrapper: HookWrapper,
		});

		let firstSend!: Promise<unknown>;
		let secondSend!: Promise<unknown>;
		act(() => {
			firstSend = result.current.send("first");
			secondSend = result.current.send("second").catch((error) => error);
		});
		await waitFor(() => expect(postMock).toHaveBeenCalled());
		firstResponse.resolve({
			data: { duplicate: false, turnId: "turn-overlap-first" },
			error: undefined,
		});
		let secondOutcome: unknown;
		await act(async () => {
			await firstSend;
			secondOutcome = await secondSend;
		});

		expect(postMock).toHaveBeenCalledTimes(1);
		expect(secondOutcome).toBeInstanceOf(Error);
		await waitFor(() => {
			expect(result.current.pendingAcceptedTurnId).toBe("turn-overlap-first");
		});
	});

	it("retains accepted work across a full chat surface unmount and remount", async () => {
		postMock.mockResolvedValue({
			data: { turnId: "turn-after-remount" },
			error: undefined,
		});
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		const HookWrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const firstMount = renderHook(() => useConversationCommands("tallpine-remount"), {
			wrapper: HookWrapper,
		});

		await act(async () => {
			await firstMount.result.current.send("keep this work visible");
		});
		await waitFor(() => {
			expect(firstMount.result.current.pendingAcceptedTurnId).toBe("turn-after-remount");
		});
		firstMount.unmount();

		const secondMount = renderHook(() => useConversationCommands("tallpine-remount"), {
			wrapper: HookWrapper,
		});
		expect(secondMount.result.current.pendingAcceptedTurnId).toBe("turn-after-remount");

		act(() => {
			secondMount.result.current.acknowledgeAcceptedTurn("turn-after-remount");
		});
		await waitFor(() => {
			expect(secondMount.result.current.pendingAcceptedTurnId).toBeUndefined();
		});
	});

});

describe("session-scoped conversation commands", () => {
	it("keeps send mutation state and completion scoped to its initiating session", async () => {
		const response = deferred<{
			data: { turnId: string };
			error: undefined;
		}>();
		postMock.mockReturnValue(response.promise);
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		const invalidate = vi.spyOn(queryClient, "invalidateQueries").mockResolvedValue(undefined);
		const HookWrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const { result, rerender } = renderHook(
			({ sessionId }) => useConversationCommands(sessionId),
			{ initialProps: { sessionId: "tallpine-send-a" }, wrapper: HookWrapper },
		);

		let request!: Promise<unknown>;
		act(() => {
			request = result.current.send("work for A");
		});
		await waitFor(() => expect(result.current.busy).toBe(true));

		rerender({ sessionId: "tallpine-send-b" });
		expect(result.current.busy).toBe(false);
		expect(result.current.error).toBeUndefined();

		response.resolve({ data: { turnId: "turn-send-a" }, error: undefined });
		await act(async () => {
			await request;
		});
		expect(invalidate).toHaveBeenCalledWith({ queryKey: ["conversation", "tallpine-send-a"] });
		expect(invalidate).not.toHaveBeenCalledWith({ queryKey: ["conversation", "tallpine-send-b"] });
		expect(result.current.pendingAcceptedTurnId).toBeUndefined();
	});

	it("does not publish an initiating session's pending state, error, or refresh after navigation", async () => {
		const response = deferred<{
			data: undefined;
			error: { code: string };
		}>();
		postMock.mockReturnValue(response.promise);
		const queryClient = new QueryClient({
			defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
		});
		const invalidate = vi.spyOn(queryClient, "invalidateQueries").mockResolvedValue(undefined);
		const HookWrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const { result, rerender } = renderHook(
			({ sessionId }) => useConversationCommands(sessionId),
			{ initialProps: { sessionId: "tallpine-command-a" }, wrapper: HookWrapper },
		);

		act(() => {
			result.current.interrupt();
		});
		await waitFor(() => expect(result.current.busy).toBe(true));

		rerender({ sessionId: "tallpine-command-b" });
		expect(result.current.busy).toBe(false);
		expect(result.current.error).toBeUndefined();

		response.resolve({ data: undefined, error: { code: "CHAT_NO_ACTIVE_TURN" } });
		await waitFor(() => {
			expect(invalidate).toHaveBeenCalledWith({ queryKey: ["conversation", "tallpine-command-a"] });
		});
		expect(invalidate).not.toHaveBeenCalledWith({ queryKey: ["conversation", "tallpine-command-b"] });
		expect(result.current.busy).toBe(false);
		expect(result.current.error).toBeUndefined();
	});

	it.each(["retry", "edit"] as const)(
		"keeps pending and accepted %s work attached to its initiating session",
		async (operation) => {
			const response = deferred<{
				data: {
					activeBranchId?: string;
					sourceBranchId?: string;
					turnId: string;
				};
				error: undefined;
			}>();
			postMock.mockReturnValue(response.promise);
			const queryClient = new QueryClient({
				defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
			});
			const invalidate = vi.spyOn(queryClient, "invalidateQueries").mockResolvedValue(undefined);
			const HookWrapper = ({ children }: { children: ReactNode }) => (
				<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
			);
			const { result, rerender } = renderHook(
				({ sessionId }) => useConversationCommands(sessionId),
				{ initialProps: { sessionId: "tallpine-turn-a" }, wrapper: HookWrapper },
			);

			let request!: Promise<unknown>;
			act(() => {
				request =
					operation === "retry"
						? result.current.retryControl.retry("turn-source")
						: result.current.editMessage("turn-source", "edited prompt");
			});
			await waitFor(() => {
				expect(result.current.busy).toBe(true);
				expect(result.current.pendingAcceptedTurnId).toBeUndefined();
			});

			rerender({ sessionId: "tallpine-turn-b" });
			expect(result.current.busy).toBe(false);
			expect(result.current.pendingAcceptedTurnId).toBeUndefined();

			const acceptedTurnId = `turn-${operation}-accepted`;
			response.resolve({
				data: {
					...(operation === "edit"
						? { activeBranchId: "branch-edit", sourceBranchId: "branch-root" }
						: {}),
					turnId: acceptedTurnId,
				},
				error: undefined,
			});
			await act(async () => {
				await request;
			});

			expect(invalidate).toHaveBeenCalledWith({ queryKey: ["conversation", "tallpine-turn-a"] });
			expect(invalidate).not.toHaveBeenCalledWith({ queryKey: ["conversation", "tallpine-turn-b"] });
			expect(result.current.busy).toBe(false);
			expect(result.current.pendingAcceptedTurnId).toBeUndefined();

			act(() => result.current.acknowledgeAcceptedTurn(acceptedTurnId));
			expect(result.current.pendingAcceptedTurnId).toBeUndefined();

			rerender({ sessionId: "tallpine-turn-a" });
			expect(result.current.busy).toBe(false);
			expect(result.current.pendingAcceptedTurnId).toBe(acceptedTurnId);

			act(() => result.current.acknowledgeAcceptedTurn("turn-from-another-session"));
			expect(result.current.busy).toBe(false);
			expect(result.current.pendingAcceptedTurnId).toBe(acceptedTurnId);

			act(() => result.current.acknowledgeAcceptedTurn(acceptedTurnId));
			await waitFor(() => {
				expect(result.current.busy).toBe(false);
				expect(result.current.pendingAcceptedTurnId).toBeUndefined();
			});
		},
	);

	it.each(["retry", "edit"] as const)(
		"clears pending %s work after the initiating request fails",
		async (operation) => {
			const response = deferred<{
				data: undefined;
				error: { code: string };
			}>();
			postMock.mockReturnValue(response.promise);
			const queryClient = new QueryClient({
				defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
			});
			const HookWrapper = ({ children }: { children: ReactNode }) => (
				<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
			);
			const { result } = renderHook(() => useConversationCommands("tallpine-turn-failure"), {
				wrapper: HookWrapper,
			});

			let request!: Promise<unknown>;
			act(() => {
				request = (
					operation === "retry"
						? result.current.retryControl.retry("turn-source")
						: result.current.editMessage("turn-source", "edited prompt")
				).catch(() => {});
			});
			await waitFor(() => expect(result.current.busy).toBe(true));

			response.resolve({ data: undefined, error: { code: "CHAT_TURN_FAILED" } });
			await act(async () => {
				await request;
			});
			await waitFor(() => {
				expect(result.current.busy).toBe(false);
				expect(result.current.pendingAcceptedTurnId).toBeUndefined();
			});
		},
	);
});
