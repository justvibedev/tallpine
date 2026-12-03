import { activeXterm, attachMock, prepareForActivationMock, renderCachedPane, requestActivationFocusMock, terminalError, terminalSessionOptions, terminalState, worker, workspaceWithSessions, xtermFocusRequests, xtermMounts, xtermUnmounts } from "./TerminalPane.test.setup";
import { act, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { shellTerminalsQueryKey, type ShellTerminal } from "../hooks/useShellTerminals";
import { workspaceQueryKey } from "../hooks/useWorkspaceQuery";
import type { TerminalMux } from "../lib/terminal-mux";
import type { TerminalTarget } from "../types/terminal";

describe("TerminalCacheProvider", () => {
	const sessionA = { ...worker, id: "sess-a", title: "session A", terminalHandleId: "handle-a" };
	const sessionB = { ...worker, id: "sess-b", title: "session B", terminalHandleId: "handle-b" };

	it("uses a caller-provided mux without retaining a remote shell in the local cache", async () => {
		const shell = { handleId: "auth-a", title: "Log in", workingDir: "/host-a", createdAt: "2026-09-29T00:00:00Z" } satisfies ShellTerminal;
		const createMux = vi.fn(() => ({} as TerminalMux));
		const view = renderCachedPane({
			sessions: [], shellTerminals: [shell], createMux,
			terminalTarget: { kind: "shell", handleId: shell.handleId, generation: `box-a:${shell.createdAt}`, title: shell.title },
		});
		try {
			await waitFor(() => expect(terminalSessionOptions.find((options) => options.shellTerminalHandleId === shell.handleId)?.createMux).toBe(createMux));
			expect(document.querySelector("[data-terminal-cache-key]")).toBeNull();
			const unmounts = xtermUnmounts.value;
			act(() => { view.queryClient.setQueryData(shellTerminalsQueryKey, []); });
			// Transient auth commands may exit before attachment; list pruning must
			// leave the caller-owned pane mounted to receive the mux exit event.
			expect(xtermUnmounts.value).toBe(unmounts);
		} finally {
			view.restore();
		}
	});

	it("removes externally-created terminal hosts when the shell provider unmounts", async () => {
		const view = renderCachedPane({ session: sessionA, sessions: [sessionA, sessionB] });
		try {
			await waitFor(() => activeXterm());
			view.show(sessionB);
			await waitFor(() => expect(screen.getAllByTestId("xterm")).toHaveLength(2));
			view.unmount();
			expect(document.querySelectorAll("[data-terminal-cache-key]")).toHaveLength(0);
			expect(xtermUnmounts.value).toBe(2);
		} finally {
			view.restore();
		}
	});

	it("retains every visited terminal until an authoritative lifecycle cleanup", async () => {
		const sessions = Array.from({ length: 7 }, (_, index) => ({
			...worker,
			id: `sess-retained-${index}`,
			title: `session ${index}`,
			terminalHandleId: `handle-retained-${index}`,
		}));
		const view = renderCachedPane({ session: sessions[0], sessions });
		try {
			const oldest = await waitFor(() => activeXterm());
			for (const session of sessions.slice(1)) {
				view.show(session);
				await waitFor(() =>
					expect(
						document.querySelector(`[data-terminal-cache-key^="session:${session.id}:worker|"]`),
					).not.toBeNull(),
				);
			}
			expect(document.querySelectorAll("[data-terminal-cache-key]")).toHaveLength(7);
			expect(oldest.isConnected).toBe(true);
			expect(xtermUnmounts.value).toBe(0);

			view.show(sessions[0]);
			await waitFor(() => expect(activeXterm()).toBe(oldest));
			expect(xtermMounts.value).toBe(7);
		} finally {
			view.restore();
		}
	});

	it("skips layout for a retained terminal while it is parked", async () => {
		const view = renderCachedPane({ session: sessionA, sessions: [sessionA, sessionB] });
		try {
			await waitFor(() => activeXterm());
			view.show(sessionB);
			await waitFor(() => expect(activeXterm()).not.toBeNull());

			const parked = document.querySelector<HTMLElement>(
				`[data-terminal-cache-key^="session:${sessionA.id}:worker|"]`,
			);
			expect(parked).toHaveAttribute("data-terminal-activation-phase", "parked");
			expect(parked?.style.contentVisibility).toBe("hidden");

			view.show(sessionA);
			await waitFor(() => expect(activeXterm()).toBeInTheDocument());
			expect(parked?.style.contentVisibility).toBe("");
		} finally {
			view.restore();
		}
	});

	it("focuses each retained TUI terminal when switching among TUI sessions", async () => {
		const tuiA = { ...sessionA, mode: "tui" as const };
		const tuiB = { ...sessionB, mode: "tui" as const };
		const view = renderCachedPane({
			focusRequested: true,
			session: tuiA,
			sessions: [tuiA, tuiB],
		});
		try {
			await waitFor(() => expect(xtermFocusRequests.value).toBe(1));

			view.show(tuiB);
			await waitFor(() => expect(xtermFocusRequests.value).toBe(2));

			view.show(tuiA);
			await waitFor(() => expect(xtermFocusRequests.value).toBe(3));
		} finally {
			view.restore();
		}
	});

	it("asks a retained terminal to restore focus on every re-activation", async () => {
		const view = renderCachedPane({ session: sessionA, sessions: [sessionA, sessionB] });
		try {
			await waitFor(() => expect(requestActivationFocusMock).toHaveBeenCalledTimes(1));

			view.show(sessionB);
			await waitFor(() => expect(requestActivationFocusMock).toHaveBeenCalledTimes(2));

			view.show(sessionA);
			await waitFor(() => expect(requestActivationFocusMock).toHaveBeenCalledTimes(3));
		} finally {
			view.restore();
		}
	});

	it("reveals a cached terminal immediately while its activation preparation is still pending", async () => {
		prepareForActivationMock.mockImplementation(() => new Promise<void>(() => undefined));
		const view = renderCachedPane({ session: sessionA, sessions: [sessionA, sessionB] });
		try {
			const terminalA = await waitFor(() => activeXterm());
			view.show(sessionB);
			await waitFor(() => expect(activeXterm()).not.toBe(terminalA));

			view.show(sessionA);
			const host = document.querySelector<HTMLElement>(`[data-terminal-cache-key^="session:${sessionA.id}:worker|"]`);
			expect(host).toHaveAttribute("data-terminal-activation-phase", "visible");
			expect(host?.style.visibility).not.toBe("hidden");
		} finally {
			view.restore();
		}
	});

	it("disposes an old handle generation instead of reusing its terminal state", async () => {
		const replacement = { ...sessionA, terminalHandleId: "handle-a-generation-2" };
		const view = renderCachedPane({ session: sessionA, sessions: [sessionA] });
		try {
			const oldGeneration = await waitFor(() => activeXterm());
			act(() => {
				view.queryClient.setQueryData(workspaceQueryKey, workspaceWithSessions([replacement]));
			});
			view.show(replacement);

			await waitFor(() => expect(oldGeneration.isConnected).toBe(false));
			expect(activeXterm()).not.toBe(oldGeneration);
			expect(xtermMounts.value).toBe(2);
			await waitFor(() => expect(xtermUnmounts.value).toBe(1));
			expect(attachMock).toHaveBeenCalledTimes(2);
		} finally {
			view.restore();
		}
	});

	it("disposes an exited PTY attachment when the controller generation changes on the same handle", async () => {
		const first = { ...sessionA, terminalGeneration: "launch-1" };
		const replacement = { ...first, terminalGeneration: "launch-2" };
		const view = renderCachedPane({ session: first, sessions: [first] });
		try {
			const oldGeneration = await waitFor(() => activeXterm());
			act(() => {
				view.queryClient.setQueryData(workspaceQueryKey, workspaceWithSessions([replacement]));
			});
			view.show(replacement);

			await waitFor(() => expect(oldGeneration.isConnected).toBe(false));
			expect(activeXterm()).not.toBe(oldGeneration);
			expect(xtermMounts.value).toBe(2);
			expect(attachMock).toHaveBeenCalledTimes(2);
		} finally {
			view.restore();
		}
	});


	it("disposes parked entries when their session is removed", async () => {
		const view = renderCachedPane({ session: sessionA, sessions: [sessionA, sessionB] });
		try {
			const terminalA = await waitFor(() => activeXterm());
			view.show(sessionB);
			await waitFor(() => expect(activeXterm()).not.toBe(terminalA));
			act(() => {
				view.queryClient.setQueryData(workspaceQueryKey, workspaceWithSessions([sessionB]));
			});

			await waitFor(() => expect(terminalA.isConnected).toBe(false));
			await waitFor(() => expect(xtermUnmounts.value).toBe(1));
		} finally {
			view.restore();
		}
	});

	it("keeps the terminal on screen for a session the snapshot does not list yet", async () => {
		// A session opened before the snapshot lists it (created through the API,
		// or in a project the list has not fetched yet): its slot activates an
		// entry only when it mounts, so disposing it would leave the pane empty
		// (and the startup loader up) until the user navigated away and back.
		const view = renderCachedPane({ session: sessionA, sessions: [sessionB] });
		try {
			const terminalA = await waitFor(() => activeXterm());
			act(() => {
				view.queryClient.setQueryData(workspaceQueryKey, workspaceWithSessions([{ ...sessionB, title: "renamed" }]));
			});
			await act(async () => {});
			expect(terminalA.isConnected).toBe(true);
			expect(activeXterm()).toBe(terminalA);
			expect(xtermUnmounts.value).toBe(0);

			// Leaving it disposes it, though no later snapshot arrives: parked,
			// it would outlive its session until one did.
			view.show(sessionB);
			await waitFor(() => expect(activeXterm()).not.toBe(terminalA));
			await waitFor(() => expect(terminalA.isConnected).toBe(false));
			expect(xtermUnmounts.value).toBe(1);
		} finally {
			view.restore();
		}
	});

	it("disposes a terminal opened before the snapshot lists its session when it leaves the screen", async () => {
		// No snapshot arrives while it is on screen or after: leaving must not
		// park it for good.
		const view = renderCachedPane({ session: sessionA, sessions: [sessionB] });
		try {
			const terminalA = await waitFor(() => activeXterm());
			view.show(sessionB);
			await waitFor(() => expect(activeXterm()).not.toBe(terminalA));
			await waitFor(() => expect(terminalA.isConnected).toBe(false));
			expect(xtermUnmounts.value).toBe(1);
		} finally {
			view.restore();
		}
	});

	it("parks a terminal opened before the snapshot listed its session once a snapshot lists it", async () => {
		const view = renderCachedPane({ session: sessionA, sessions: [sessionB] });
		try {
			const terminalA = await waitFor(() => activeXterm());
			act(() => {
				view.queryClient.setQueryData(workspaceQueryKey, workspaceWithSessions([sessionA, sessionB]));
			});
			await act(async () => {});
			view.show(sessionB);
			await waitFor(() => expect(activeXterm()).not.toBe(terminalA));
			expect(terminalA.isConnected).toBe(true);
			expect(xtermUnmounts.value).toBe(0);

			view.show(sessionA);
			await waitFor(() => expect(activeXterm()).toBe(terminalA));
		} finally {
			view.restore();
		}
	});

	it("disposes a parked shell when the shell lifecycle removes its handle", async () => {
		const shell: ShellTerminal = {
			handleId: "shell-handle",
			sessionId: sessionA.id,
			workingDir: "/repo/my-app",
			title: "scratch",
			createdAt: "2026-07-30T00:00:00Z",
		};
		const shellTarget: TerminalTarget = {
			generation: shell.createdAt,
			kind: "shell",
			handleId: shell.handleId,
			sessionId: sessionA.id,
			title: shell.title,
		};
		const view = renderCachedPane({
			session: sessionA,
			sessions: [sessionA],
			shellTerminals: [shell],
			terminalTarget: shellTarget,
		});
		try {
			const shellXterm = await waitFor(() => activeXterm());
			view.show(sessionA, { kind: "worker" });
			await waitFor(() => expect(activeXterm()).not.toBe(shellXterm));
			act(() => {
				view.queryClient.setQueryData(shellTerminalsQueryKey, []);
			});

			await waitFor(() => expect(shellXterm.isConnected).toBe(false));
			await waitFor(() => expect(xtermUnmounts.value).toBe(1));
		} finally {
			view.restore();
		}
	});

	it("does not retain reviewer terminals in the worker cache", async () => {
		const reviewer = {
			handleId: "stable-reviewer-handle",
			harness: "codex",
			kind: "reviewer",
			sessionId: sessionA.id,
		} satisfies TerminalTarget;
		const view = renderCachedPane({
			session: sessionA,
			sessions: [sessionA],
			terminalTarget: reviewer,
		});
		try {
			const first = await waitFor(() => screen.getByTestId("xterm"));
			expect(document.querySelector("[data-terminal-cache-key*='reviewer']")).toBeNull();
			expect(terminalSessionOptions.at(-1)?.coverInitialReplay).toBe(false);
			view.show(sessionA, { kind: "worker" });
			await waitFor(() => expect(first.isConnected).toBe(false));
		} finally {
			view.restore();
		}
	});

	it("keeps an attachment error inspectable until the pane leaves", async () => {
		terminalState.value = "error";
		terminalError.value = "attach failed";
		const view = renderCachedPane({ session: sessionA, sessions: [sessionA, sessionB] });
		try {
			await waitFor(() => expect(screen.getByText("Terminal error: attach failed")).toBeInTheDocument());
			expect(activeXterm()).toBeInTheDocument();
			expect(xtermUnmounts.value).toBe(0);
			expect(xtermMounts.value).toBe(1);
			terminalState.value = "attached";
			terminalError.value = undefined;
			view.show(sessionB);

			await waitFor(() => activeXterm());
			expect(xtermMounts.value).toBe(2);
		} finally {
			view.restore();
		}
	});
});
