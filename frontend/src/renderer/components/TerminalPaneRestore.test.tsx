import { orchestrator, postMock, renderCachedPane, renderPane, terminalError, terminalLinkHandler, terminalState, worker } from "./TerminalPane.test.setup";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { TerminalTarget } from "../types/terminal";
import type { WorkspaceSession } from "../types/workspace";
import { useUiStore } from "../stores/ui-store";
import { providerScrollsByKeyboard } from "./terminal/AttachedTerminal";

describe("terminal restore", () => {

	it.each([
		["exited", undefined],
		["error", "terminal handle missing"],
		["idle", undefined],
	])("posts restore from the terminal-ended strip when mux state is %s", async (state, error) => {
		terminalState.value = state;
		terminalError.value = error;
		const view = renderPane({ ...worker, status: "terminated", terminalHandleId: "term-1" });
		const invalidate = vi.spyOn(view.queryClient, "invalidateQueries").mockResolvedValue(undefined);
		try {
			await userEvent.click(screen.getByRole("button", { name: "Restore session" }));

			await waitFor(() =>
				expect(postMock).toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/restore", {
					params: { path: { sessionId: "sess-1" } },
				}),
			);
			expect(invalidate).toHaveBeenCalledWith({ queryKey: ["workspaces"] });
		} finally {
			view.restore();
		}
	});

	// The agent process died but the session row did not. Recovery here is
	// resume-agent (keeps worktree + native conversation), never restore.
	describe("agent exited while the session row is alive", () => {
		const exited = {
			activity: { state: "exited", lastActivityAt: "2026-06-10T00:00:00Z" },
			isTerminated: false,
			terminalHandleId: "term-1",
		} as const;

		it.each([
			["worker", worker],
			["orchestrator", orchestrator],
		])("posts resume-agent from the strip for a %s", async (_kind, session) => {
			terminalState.value = "exited";
			const view = renderPane({ ...session, ...exited });
			try {
				await userEvent.click(screen.getByRole("button", { name: "Resume agent" }));
				await waitFor(() =>
					expect(postMock).toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/resume-agent", {
						params: { path: { sessionId: session.id } },
					}),
				);
			} finally {
				view.restore();
			}
		});

		// An agent can exit while its pane survives on a keep-alive, so the mux
		// never reports "exited". Without sessionAgentExited in showEndedState the
		// whole strip stays hidden and the only recovery control goes with it.
		it("shows the strip even when the mux never reported an exit", () => {
			terminalState.value = "attached";
			const view = renderPane({ ...orchestrator, ...exited });
			try {
				expect(screen.getByRole("button", { name: "Resume agent" })).toBeInTheDocument();
			} finally {
				view.restore();
			}
		});

		it.each([
			["shell", { kind: "shell", handleId: "shell-1", generation: "2026-06-10T00:00:00Z", sessionId: worker.id, title: "Terminal 1" }],
			["reviewer", { kind: "reviewer", handleId: "reviewer-1", harness: "codex", sessionId: worker.id }],
		] satisfies Array<[string, TerminalTarget]>)(
			"does not show the ended strip over an attached %s terminal",
			(_kind, terminalTarget) => {
				terminalState.value = "attached";
				const view = renderPane({ ...worker, ...exited }, undefined, undefined, terminalTarget);
				try {
					expect(screen.getByTestId("xterm")).toBeInTheDocument();
					expect(screen.queryByText("Terminal ended")).not.toBeInTheDocument();
				} finally {
					view.restore();
				}
			},
		);


		it("offers restore and not resume once the row is terminated", () => {
			terminalState.value = "exited";
			const view = renderPane({
				...worker,
				activity: { state: "exited", lastActivityAt: "2026-06-10T00:00:00Z" },
				isTerminated: true,
				status: "terminated",
				terminalHandleId: "term-1",
			});
			try {
				expect(screen.getByRole("button", { name: "Restore session" })).toBeInTheDocument();
				expect(screen.queryByRole("button", { name: "Resume agent" })).not.toBeInTheDocument();
			} finally {
				view.restore();
			}
		});
	});

	it("offers restore when a merged session is terminated", () => {
		const view = renderPane({
			...worker,
			status: "merged",
			isTerminated: true,
			terminalHandleId: "term-1",
		});
		try {
			expect(screen.getByRole("button", { name: "Restore session" })).toBeInTheDocument();
		} finally {
			view.restore();
		}
	});

	it("preserves Restore controls after a cached attachment reports a fatal pane error", async () => {
		terminalState.value = "error";
		terminalError.value = "terminal handle missing";
		const terminated = {
			...worker,
			status: "terminated",
			terminalHandleId: "term-1",
		} satisfies WorkspaceSession;
		const view = renderCachedPane({ session: terminated, sessions: [terminated] });
		try {
			expect(await screen.findByRole("button", { name: "Restore session" })).toBeInTheDocument();
			expect(screen.getByTestId("xterm")).toBeInTheDocument();
			expect(screen.getByText("Terminal ended")).toBeInTheDocument();
			expect(screen.queryByText("Terminal error: terminal handle missing")).not.toBeInTheDocument();
		} finally {
			view.restore();
		}
	});
});

describe("providerScrollsByKeyboard", () => {
	// opencode, its derivatives kilocode and MiMo Code, and grok use TUIs that scroll their own transcripts
	// by keyboard and ignore SGR wheel reports, so they must opt into the
	// PageUp/PageDown wheel routing (see XtermTerminal's paneScrollsByKeyboard).
	it("is false for mouse-report/native-scroll providers", () => {
		expect(providerScrollsByKeyboard("codex")).toBe(false);
		expect(providerScrollsByKeyboard("claude-code")).toBe(false);
		// Muse writes its transcript to the normal buffer. PageUp is ignored by
		// Muse, so wheel input must stay on the SGR -> tmux copy-mode path.
		expect(providerScrollsByKeyboard("muse")).toBe(false);
	});

	it("is false when the provider is unknown", () => {
		expect(providerScrollsByKeyboard(undefined)).toBe(false);
	});
});

describe("terminal link preview", () => {
	it.each(["http://localhost:3000/simple", "https://app.localhost:5173", "http://127.0.0.1:8080", "http://[::1]:4173"])(
		"mirrors worker loopback link %s into the session Browser preview",
		async (url) => {
			const view = renderPane(worker);
			try {
				expect(terminalLinkHandler).toBeTypeOf("function");
				act(() => terminalLinkHandler?.(url));

				await waitFor(() =>
					expect(postMock).toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/preview", {
						params: { path: { sessionId: "sess-1" } },
						body: { url },
					}),
				);
			} finally {
				view.restore();
			}
		},
	);

	it("mirrors an external (non-loopback) terminal link into the Browser preview", async () => {
		const view = renderPane(worker);
		try {
			act(() => terminalLinkHandler?.("https://example.com/pull/42"));
			expect(useUiStore.getState().inspectorSessions[worker.id]).toMatchObject({
				isOpen: true,
				view: "browser",
			});
			await waitFor(() =>
				expect(postMock).toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/preview", {
					params: { path: { sessionId: "sess-1" } },
					body: { url: "https://example.com/pull/42" },
				}),
			);
		} finally {
			view.restore();
		}
	});

	it("does not mirror a non-web (mailto:) link", () => {
		const view = renderPane(worker);
		try {
			act(() => terminalLinkHandler?.("mailto:dev@example.com"));
			expect(postMock).not.toHaveBeenCalled();
		} finally {
			view.restore();
		}
	});

	it("does not POST without a selected session", () => {
		const view = renderPane();
		try {
			act(() => terminalLinkHandler?.("http://localhost:3000"));
			expect(postMock).not.toHaveBeenCalled();
		} finally {
			view.restore();
		}
	});

	it("opens orchestrator links in its Browser inspector", () => {
		const view = renderPane(orchestrator);
		try {
			act(() => terminalLinkHandler?.("http://localhost:3000"));
			expect(postMock).toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/preview", {
				params: { path: { sessionId: orchestrator.id } }, body: { url: "http://localhost:3000" },
			});
		} finally {
			view.restore();
		}
	});

	it("does not mirror links for terminated workers because their Browser inspector is cleared", () => {
		const view = renderPane({ ...worker, status: "terminated" });
		try {
			act(() => terminalLinkHandler?.("http://localhost:3000"));
			expect(postMock).not.toHaveBeenCalled();
		} finally {
			view.restore();
		}
	});

	it("does not mirror links for merged workers whose session is terminated", () => {
		const view = renderPane({ ...worker, status: "merged", isTerminated: true });
		try {
			act(() => terminalLinkHandler?.("http://localhost:3000"));
			expect(postMock).not.toHaveBeenCalled();
		} finally {
			view.restore();
		}
	});

	it("does not invalidate workspace data when the preview endpoint returns an error", async () => {
		postMock.mockResolvedValueOnce({ error: { code: "INVALID_PREVIEW_URL" } });
		const warning = vi.spyOn(console, "warn").mockImplementation(() => undefined);
		const view = renderPane(worker);
		const invalidate = vi.spyOn(view.queryClient, "invalidateQueries");
		try {
			act(() => terminalLinkHandler?.("http://localhost:3000"));
			await waitFor(() => expect(warning).toHaveBeenCalled());
			expect(invalidate).not.toHaveBeenCalled();
		} finally {
			warning.mockRestore();
			view.restore();
		}
	});

	it("handles a rejected preview request without an unhandled rejection", async () => {
		const error = new Error("daemon unavailable");
		postMock.mockRejectedValueOnce(error);
		const warning = vi.spyOn(console, "warn").mockImplementation(() => undefined);
		const view = renderPane(worker);
		const invalidate = vi.spyOn(view.queryClient, "invalidateQueries");
		try {
			act(() => terminalLinkHandler?.("http://localhost:3000"));
			await waitFor(() =>
				expect(warning).toHaveBeenCalledWith("Unable to open link in Browser preview", error),
			);
			expect(invalidate).not.toHaveBeenCalled();
		} finally {
			warning.mockRestore();
			view.restore();
		}
	});
});
