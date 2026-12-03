import { hasAttached, orchestrator, prepareForActivationMock, renderCachedPane, renderPane, replaySettled, sendUserInputMock, terminalSessionOptions, terminalState, visibleContentCallback, worker } from "./TerminalPane.test.setup";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { type ShellTerminal } from "../hooks/useShellTerminals";
import { TerminalPane } from "./TerminalPane";
import { TooltipProvider } from "./ui/tooltip";

describe("TerminalPane empty states", () => {
	it("reports terminal attachment state changes to an optional observer", async () => {
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		const previousTallpine = window.tallpine;
		window.tallpine = {} as typeof window.tallpine;
		const onTerminalStateChange = vi.fn();
		const target = {
			kind: "shell" as const,
			handleId: "shellterm-login-1",
			generation: "2026-08-29T12:00:00Z",
			title: "Codex login",
		};
		const view = render(
			<QueryClientProvider client={queryClient}>
				<TerminalPane daemonReady fontSize={12} onTerminalStateChange={onTerminalStateChange} terminalTarget={target} theme="dark" />
			</QueryClientProvider>,
		);
		try {
			await waitFor(() => expect(onTerminalStateChange).toHaveBeenLastCalledWith("idle"));
			terminalState.value = "exited";
			view.rerender(
				<QueryClientProvider client={queryClient}>
					<TerminalPane daemonReady fontSize={12} onTerminalStateChange={onTerminalStateChange} terminalTarget={target} theme="dark" />
				</QueryClientProvider>,
			);
			await waitFor(() => expect(onTerminalStateChange).toHaveBeenLastCalledWith("exited"));
		} finally {
			window.tallpine = previousTallpine;
		}
	});

	it("shows a delivered reviewer as completed instead of terminal ended", () => {
		const previousTallpine = window.tallpine;
		window.tallpine = {} as typeof window.tallpine;
		terminalState.value = "exited";
		try {
			render(
				<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
					<TerminalPane
						daemonReady
						fontSize={12}
						session={worker}
						terminalTarget={{
							handleId: "reviewer-1",
							harness: "codex",
							kind: "reviewer",
							reviewStatus: "delivered",
							sessionId: worker.id,
						}}
						theme="dark"
					/>
				</QueryClientProvider>,
			);
			expect(screen.getByText("Review completed")).toBeInTheDocument();
			expect(screen.getByText("Review completed and posted to the pull request.")).toBeInTheDocument();
			expect(terminalSessionOptions.at(-1)?.exitNotice).toContain("reviewer terminal finished");
		} finally {
			window.tallpine = previousTallpine;
		}
	});

	it("shows the boot spinner instead of the ended strip while an interface switch starts the terminal", () => {
		const previousTallpine = window.tallpine;
		window.tallpine = {} as typeof window.tallpine;
		terminalState.value = "exited";
		try {
			render(
				<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
					<TerminalPane
						booting
						daemonReady
						fontSize={12}
						session={worker}
						terminalTarget={{ kind: "worker" }}
						theme="dark"
					/>
				</QueryClientProvider>,
			);
			expect(screen.getByRole("status")).toHaveTextContent("Preparing the agent");
			expect(screen.queryByText("Terminal ended")).not.toBeInTheDocument();
		} finally {
			window.tallpine = previousTallpine;
		}
	});

	it("covers a terminal an account move restarts until the agent draws", () => {
		const previousTallpine = window.tallpine;
		window.tallpine = {} as typeof window.tallpine;
		terminalState.value = "attached";
		const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		const pane = (switchingLabel?: string) => (
			<QueryClientProvider client={client}>
				<TerminalPane
					daemonReady
					fontSize={12}
					session={{ ...worker, terminalHandleId: "term-2" }}
					switchingLabel={switchingLabel}
					terminalTarget={{ kind: "worker" }}
					theme="dark"
				/>
			</QueryClientProvider>
		);
		try {
			const { rerender } = render(pane("Switching to b@example.com…"));
			expect(screen.getByRole("status")).toHaveTextContent("Switching to b@example.com…");
			// The move commits before the restarted agent has drawn: still covered.
			rerender(pane());
			expect(screen.getByRole("status")).toHaveTextContent("Switching to b@example.com…");
			act(() => visibleContentCallback.value?.());
			expect(screen.queryByRole("status")).not.toBeInTheDocument();
		} finally {
			window.tallpine = previousTallpine;
		}
	});


	it("uses the full top, right, and bottom extent for the terminal grid", () => {
		const view = renderPane({ ...worker, terminalHandleId: "term-1" });
		try {
			expect(screen.getByTestId("xterm").parentElement).toHaveClass("pl-2");
			expect(screen.getByTestId("xterm").parentElement).not.toHaveClass("pt-2", "pr-2", "pb-2", "p-2");
		} finally {
			view.restore();
		}
	});

	it("forwards an explicit input request after the terminal is attached", async () => {
		terminalState.value = "attached";
		const onInputRequestResult = vi.fn();
		const view = renderPane(
			{ ...worker, terminalHandleId: "term-1" },
			{ id: 1, data: "/login\r" },
			onInputRequestResult,
		);
		try {
			await waitFor(() => expect(sendUserInputMock).toHaveBeenCalledWith("/login\r"));
			expect(onInputRequestResult).toHaveBeenCalledWith(1, true);
		} finally {
			view.restore();
		}
	});

	it("reports rejected input requests without consuming them", async () => {
		terminalState.value = "attached";
		sendUserInputMock.mockReturnValue(false);
		const onInputRequestResult = vi.fn();
		const view = renderPane(
			{ ...worker, terminalHandleId: "term-1" },
			{ id: 1, data: "/login\r" },
			onInputRequestResult,
		);
		try {
			await waitFor(() => expect(onInputRequestResult).toHaveBeenCalledWith(1, false));
		} finally {
			view.restore();
		}
	});

	it("shows a no-selection message when no session is selected", () => {
		const view = renderPane();
		try {
			expect(screen.getByText("Tallpine")).toBeInTheDocument();
			expect(screen.getByText("No session selected. Pick a worker to attach its terminal.")).toBeInTheDocument();
		} finally {
			view.restore();
		}
	});

	it("shows a startup message when a selected session has no terminal handle yet", () => {
		const view = renderPane(worker);
		try {
			expect(screen.getByRole("status")).toHaveTextContent("Preparing the agent");
			expect(screen.queryByText("No session selected. Pick a worker to attach its terminal.")).not.toBeInTheDocument();
		} finally {
			view.restore();
		}
	});

	it("shows orchestrator-specific startup copy for a pending orchestrator terminal", () => {
		const view = renderPane(orchestrator);
		try {
			expect(screen.getByRole("status")).toHaveTextContent("Preparing the orchestrator");
			expect(screen.queryByText(/worker terminal/i)).not.toBeInTheDocument();
		} finally {
			view.restore();
		}
	});

	it("selects a temporary shell without attaching xterm to its temporary handle", () => {
		const shell = {
			handleId: "pending-shell:test",
			sessionId: worker.id,
			workingDir: "",
			title: "Terminal 1",
			createdAt: "2026-08-31T00:00:00Z",
			optimistic: true,
		} satisfies ShellTerminal;
		const view = renderCachedPane({
			session: worker,
			sessions: [worker],
			// The authoritative shell can replace the optimistic cache row before
			// the selected target changes. A pending handle itself is the contract.
			shellTerminals: [],
			terminalTarget: {
				generation: shell.createdAt,
				kind: "shell",
				handleId: shell.handleId,
				sessionId: worker.id,
				title: shell.title,
			},
		});
		try {
			expect(screen.getByTestId("optimistic-terminal")).toBeInTheDocument();
			expect(screen.queryByTestId("xterm")).not.toBeInTheDocument();
			expect(terminalSessionOptions.at(-1)?.shellTerminalHandleId).toBeUndefined();
		} finally {
			view.restore();
		}
	});
});

// Initial-replay cover (issue #3160): xterm stays mounted and ingesting behind
// a blank cover so the pane is revealed already drawn at the tail.
describe("TerminalPane replay cover", () => {
	beforeEach(() => {
		// The cover is scoped to an attachment that is actually expecting a
		// replay, so these cases have to be in a connecting/attached state.
		terminalState.value = "connecting";
	});

	it("covers the terminal while the attachment is still buffering the replay", () => {
		replaySettled.value = false;
		const view = renderPane({ ...worker, terminalHandleId: "term-1" });
		try {
			const cover = screen.getByTestId("terminal-replay-cover");
			expect(cover).toBeInTheDocument();
			expect(cover).toHaveClass("bg-terminal-opaque", "pointer-events-none");
			expect(cover).not.toHaveClass("terminal-surface");
			// xterm keeps rendering underneath — covered, never unmounted, so the
			// grid it measures stays correct.
			expect(screen.getByTestId("xterm")).toBeInTheDocument();
		} finally {
			view.restore();
		}
	});



	it("uncovers once the replay has settled", () => {
		replaySettled.value = true;
		const view = renderPane({ ...worker, terminalHandleId: "term-1" });
		try {
			expect(screen.queryByTestId("terminal-replay-cover")).not.toBeInTheDocument();
		} finally {
			view.restore();
		}
	});

	it("keeps the cover through the first complete replay paint", async () => {
		let finishPaint: (() => void) | undefined;
		prepareForActivationMock.mockImplementation(
			() => new Promise<void>((resolve) => {
				finishPaint = resolve;
			}),
		);
		replaySettled.value = false;
		const view = renderPane({ ...worker, terminalHandleId: "term-1" });
		try {
			await waitFor(() => expect(screen.getByTestId("terminal-replay-cover")).toBeInTheDocument());
			replaySettled.value = true;
			view.rerender(
				<QueryClientProvider client={view.queryClient}>
					<TooltipProvider>
						<TerminalPane
							daemonReady
							fontSize={12}
							session={{ ...worker, terminalHandleId: "term-1" }}
							theme="dark"
						/>
					</TooltipProvider>
				</QueryClientProvider>,
			);
			expect(screen.getByTestId("terminal-replay-cover")).toBeInTheDocument();
			expect(prepareForActivationMock).toHaveBeenCalled();

			await act(async () => finishPaint?.());
			expect(screen.queryByTestId("terminal-replay-cover")).not.toBeInTheDocument();
		} finally {
			view.restore();
		}
	});

	it("keeps the replay cover silent even when attachment takes longer", () => {
		vi.useFakeTimers();
		try {
			replaySettled.value = false;
			const view = renderPane({ ...worker, terminalHandleId: "term-1" });
			try {
				act(() => vi.advanceTimersByTime(1_000));
				expect(screen.getByTestId("terminal-replay-cover")).toHaveAttribute("aria-hidden", "true");
				expect(screen.queryByText("Loading latest output…")).not.toBeInTheDocument();
			} finally {
				view.restore();
			}
		} finally {
			vi.useRealTimers();
		}
	});

	it("stays out of the way while the pane is visibly reattaching", () => {
		replaySettled.value = false;
		terminalState.value = "reattaching";
		hasAttached.value = true;
		const view = renderPane({ ...worker, terminalHandleId: "term-1" });
		try {
			// An open timeout lifts the cover and the backoff reconnect would pull
			// it straight back down; the banner explains this window better.
			expect(screen.queryByTestId("terminal-replay-cover")).not.toBeInTheDocument();
			expect(screen.getByText("Terminal disconnected — reattaching…")).toBeInTheDocument();
		} finally {
			view.restore();
		}
	});

	it("keeps the startup card, not the blank cover, when there is no terminal handle yet", () => {
		replaySettled.value = false;
		const view = renderPane(worker);
		try {
			expect(screen.getByRole("status")).toBeInTheDocument();
			expect(screen.queryByTestId("terminal-replay-cover")).not.toBeInTheDocument();
		} finally {
			view.restore();
		}
	});
});
