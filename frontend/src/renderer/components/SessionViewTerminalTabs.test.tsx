import {
	openShellTerminalMock,
	adoptedShellHandles,
	closeShellTerminalMock,
	reviewGetMock,
	workspaces,
	shellTerminalsState,
	mockShellCreation,
	workerSession,
	render,
} from "./SessionView.test.setup";
import { resetSessionViewState } from "./SessionView.test.reset";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import { SessionView } from "./SessionView";
import { useUiStore } from "../stores/ui-store";

describe("SessionView", () => {
	beforeEach(() => {
		resetSessionViewState();
	});

	// The strip only ever shows the session on screen — pinning another session's
	// terminal as a tab (and the cross-project picker that did it) is gone (#3208).
	it("shows only the session on screen in the tab strip", () => {
		render(<SessionView sessionId="sess-1" />);

		expect(screen.getByTestId("session-tab")).toHaveTextContent("do the thing");
		expect(screen.getByTestId("session-tab")).not.toHaveTextContent("do the other thing");
		expect(screen.queryByRole("button", { name: /^Add / })).not.toBeInTheDocument();
	});

	// The daemon roots a shell in the session's worktree when it is given that
	// session's id, so a new terminal must name the session actually on screen.
	it("opens new terminals in the on-screen session's worktree", () => {
		render(<SessionView sessionId="sess-2" />);

		const newTerminalButton = screen.getByRole("button", { name: "New terminal" });
		fireEvent.click(newTerminalButton);
		expect(openShellTerminalMock).toHaveBeenCalledWith({ projectId: "proj-1", sessionId: "sess-2" });
		expect(useUiStore.getState().activeShellTerminalHandleId).toBe("pending-shell:test");
	});


























	it("activates a new terminal opened while a file tab is selected", async () => {
		const shell = {
			handleId: "sh-after-file",
			projectId: "proj-1",
			sessionId: "sess-1",
			title: "Terminal 1",
			workingDir: "/p",
			createdAt: "2026-08-31T00:00:00Z",
		};
		const finishCreate = mockShellCreation();
		const view = render(<SessionView sessionId="sess-1" />);

		fireEvent.click(screen.getByRole("button", { name: "view review file" }));
		expect(await screen.findByTestId("session-file-workspace")).toHaveTextContent("src/panel.tsx");

		fireEvent.click(screen.getByRole("button", { name: "New terminal" }));
		expect(screen.getByTestId("session-file-workspace").closest("[inert]")).not.toBeNull();
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("pending-shell:1");
		finishCreate(0, shell, view);
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("sh-after-file");
	});

	it("keeps the selection and tab order when shells opened in quick succession are created", () => {
		const finishCreate = mockShellCreation();
		const shell = (n: number) => ({
			handleId: `sh-${n}`,
			projectId: "proj-1",
			sessionId: "sess-1",
			title: `Terminal ${n}`,
			workingDir: "/p",
			createdAt: `2026-08-31T00:00:0${n}Z`,
		});
		const view = render(<SessionView sessionId="sess-1" />);

		fireEvent.click(screen.getByRole("button", { name: "New terminal" }));
		fireEvent.click(screen.getByRole("button", { name: "New terminal" }));
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("pending-shell:2");

		// The first shell arrives while the second tab is selected.
		finishCreate(0, shell(1), view);
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("pending-shell:2");
		expect(screen.getByTestId("auxiliary-tab-order-tui-sess-1")).toHaveTextContent("sh-1|pending-shell:2");

		finishCreate(1, shell(2), view);
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("sh-2");
		expect(screen.getByTestId("auxiliary-tab-order-tui-sess-1")).toHaveTextContent("sh-1|sh-2");
	});

	it("selects the neighbouring shell when the pending tab is closed", () => {
		const finishCreate = mockShellCreation();
		const shell = (n: number) => ({
			handleId: `sh-${n}`,
			projectId: "proj-1",
			sessionId: "sess-1",
			title: `Terminal ${n}`,
			workingDir: "/p",
			createdAt: `2026-08-31T00:00:0${n}Z`,
		});
		const view = render(<SessionView sessionId="sess-1" />);
		for (let i = 0; i < 4; i++) fireEvent.click(screen.getByRole("button", { name: "New terminal" }));
		for (let i = 0; i < 3; i++) finishCreate(i, shell(i + 1), view);
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("pending-shell:4");

		fireEvent.click(screen.getByRole("button", { name: "close Terminal 4" }));
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("sh-3");
	});

	// The close runs against a render that has not seen Terminal 3's shell
	// arrive, so it selects Terminal 3's pending tab; the selection must follow
	// that tab to its shell rather than fall back to the agent.
	it("selects the neighbouring shell when a pending tab is closed before the view sees its neighbour arrive", () => {
		const shell = (n: number) => ({
			handleId: `sh-${n}`,
			projectId: "proj-1",
			sessionId: "sess-1",
			title: `Terminal ${n}`,
			workingDir: "/p",
			createdAt: `2026-08-31T00:00:0${n}Z`,
		});
		const pending = (n: number) => ({ ...shell(n), handleId: `pending-shell:${n}`, workingDir: "", optimistic: true as const });
		const view = render(<SessionView sessionId="sess-1" />);
		// The shell layout opens the tab and makes it active; the view follows.
		for (let n = 1; n <= 4; n++) {
			shellTerminalsState.data = [...shellTerminalsState.data, pending(n)];
			act(() => useUiStore.getState().setActiveShellTerminal(`pending-shell:${n}`));
			view.rerender(<SessionView sessionId="sess-1" />);
		}
		for (let n = 1; n <= 3; n++) {
			shellTerminalsState.data = shellTerminalsState.data.map((row) => (row.handleId === `pending-shell:${n}` ? shell(n) : row));
			adoptedShellHandles.set(`pending-shell:${n}`, `sh-${n}`);
			if (n < 3) view.rerender(<SessionView sessionId="sess-1" />);
		}
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("pending-shell:4");

		fireEvent.click(screen.getByRole("button", { name: "close Terminal 4" }));
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("sh-3");
	});

	it("reveals a command cue terminal over an open file", async () => {
		shellTerminalsState.data = [{ handleId: "cue-shell", projectId: "proj-1", sessionId: "sess-1", title: "Terminal 4", workingDir: "/p", createdAt: "2026-09-26T00:00:00Z" }];
		render(<SessionView sessionId="sess-1" />);
		fireEvent.click(screen.getByRole("button", { name: "view review file" }));
		expect(await screen.findByTestId("session-file-workspace")).toBeInTheDocument();
		act(() => useUiStore.getState().setActiveShellTerminal("cue-shell"));
		await waitFor(() => expect(screen.getByTestId("session-file-workspace").closest("[inert]")).not.toBeNull());
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("cue-shell");
	});

	it("reveals a command cue terminal over reviewer chat", async () => {
		shellTerminalsState.data = [{ handleId: "cue-shell", projectId: "proj-1", sessionId: "sess-1", title: "Terminal 4", workingDir: "/p", createdAt: "2026-09-26T00:00:00Z" }];
		const view = render(<SessionView sessionId="sess-1" />);
		act(() => view.client.setQueryData(["session-reviews", "sess-1"], {
			reviewerHandleId: "review-chat:review-1",
			reviewerSurface: { mode: "chat", reviewId: "review-1", harness: "codex" },
			reviews: [], runs: [],
		}));
		fireEvent.click(screen.getByRole("button", { name: "open reviewer chat" }));
		expect(screen.getByTestId("reviewer-chat-surface")).toBeInTheDocument();
		act(() => useUiStore.getState().setActiveShellTerminal("cue-shell"));
		await waitFor(() => expect(screen.queryByTestId("reviewer-chat-surface")).not.toBeInTheDocument());
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("cue-shell");
	});

	it("does not offer a new terminal for orchestrator sessions", () => {
		render(<SessionView sessionId="sess-orch" />);

		expect(screen.queryByRole("button", { name: "New terminal" })).not.toBeInTheDocument();
	});

	// Regression (#3874 then re-added by #4252): the prime top bar carries session
	// identity, status, and controls — never the worktree branch. A branch badge
	// beside the actions duplicates a fact the inspector, board card, and command
	// palette already own, and its long name crowds the controls it sits next to.
	it.each([
		["a terminal worker", "sess-1", "tui", true],
		["a chat worker", "sess-1", "chat", true],
		["an orchestrator", "sess-orch", "tui", false],
	] as const)("keeps the git branch out of %s session's top bar", (_label, sessionId, mode, offersNewTerminal) => {
		workerSession(sessionId).mode = mode;

		render(<SessionView sessionId={sessionId} />);

		expect(screen.queryByText("ao/sess-1")).not.toBeInTheDocument();
		expect(screen.queryByTitle("ao/sess-1")).not.toBeInTheDocument();
		expect(document.querySelector(".lucide-git-branch")).toBeNull();
		// The session's own actions still ride in the same top-bar slot.
		expect(screen.getByTestId("mock-session-topbar")).toBeInTheDocument();
		expect(Boolean(screen.queryByRole("button", { name: "New terminal" }))).toBe(offersNewTerminal);
	});

	it("shows a shell opened from chat and returns to the chat agent tab", () => {
		const session = workspaces[0]!.sessions.find((candidate) => candidate.id === "sess-1")!;
		session.mode = "chat";
		const shell = {
			handleId: "sh-chat",
			projectId: "proj-1",
			sessionId: "sess-1",
			title: "chat shell",
			workingDir: "/p",
			createdAt: "2026-08-04T00:00:00Z",
		};
		const finishCreate = mockShellCreation();

		const view = render(<SessionView sessionId="sess-1" />);
		expect(screen.getByText("chat surface")).toBeInTheDocument();

		// Opening a shell from chat keeps the chat surface mounted: the shell is
		// a tab in its header and renders as the surface's active pane.
		fireEvent.click(screen.getByRole("button", { name: "open shell from chat" }));
		finishCreate(0, shell, view);
		expect(screen.getByText("chat surface")).toBeInTheDocument();
		expect(screen.getByTestId("shell-tabs")).toHaveTextContent("chat shell");
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("shell");

		fireEvent.click(screen.getByRole("button", { name: "select chat tab" }));
		expect(screen.getByText("chat surface")).toBeInTheDocument();
		expect(screen.queryByTestId("terminal-target")).not.toBeInTheDocument();
	});

	it("does not replay a consumed chat line request after session navigation", async () => {
		workerSession("sess-1").mode = "chat";
		workerSession("sess-2").mode = "chat";
		const view = render(<SessionView sessionId="sess-1" />);

		fireEvent.click(screen.getByRole("button", { name: "open chat basename" }));
		expect(await screen.findByTestId("session-file-workspace")).toHaveAttribute("data-line", "120");
		fireEvent.click(screen.getByRole("button", { name: "consume initial line" }));

		view.rerender(<SessionView sessionId="sess-2" />);
		view.rerender(<SessionView sessionId="sess-1" />);

		expect(await screen.findByTestId("session-file-workspace")).not.toHaveAttribute("data-line");
	});

	// #5984 follow-up from the issue author: a file revealed from a link must
	// not reopen, or take focus back from the agent, on every return.
	it("does not reopen a revealed file the user closed after switching sessions", async () => {
		workerSession("sess-1").mode = "chat";
		workerSession("sess-2").mode = "chat";
		const view = render(<SessionView sessionId="sess-1" />);
		fireEvent.click(screen.getByRole("button", { name: "view review file" }));
		await screen.findByTestId("session-file-workspace");
		fireEvent.click(screen.getByRole("button", { name: "Close panel.tsx" }));
		await waitFor(() => expect(screen.queryByTestId("session-file-workspace")).not.toBeInTheDocument());

		view.rerender(<SessionView sessionId="sess-2" />);
		view.rerender(<SessionView sessionId="sess-1" />);

		await act(async () => {});
		expect(screen.queryByTestId("session-file-workspace")).not.toBeInTheDocument();
	});

	it("keeps the agent tab selected after switching sessions when a revealed file is open", async () => {
		workerSession("sess-1").mode = "tui";
		workerSession("sess-2").mode = "tui";
		const view = render(<SessionView sessionId="sess-1" />);
		fireEvent.click(screen.getByRole("button", { name: "view review file" }));
		await screen.findByTestId("session-file-workspace");
		fireEvent.click(screen.getByRole("button", { name: "select agent tab" }));
		await waitFor(() => expect(screen.getByTestId("session-file-workspace").closest("[inert]")).not.toBeNull());

		view.rerender(<SessionView sessionId="sess-2" />);
		view.rerender(<SessionView sessionId="sess-1" />);

		await act(async () => {});
		expect(screen.getByTestId("session-file-workspace").closest("[inert]")).not.toBeNull();
		expect(screen.getByRole("button", { name: "Close panel.tsx" })).toBeInTheDocument();
	});

	it("preserves mixed tab order across session navigation and interface changes", async () => {
		workerSession("sess-1").mode = "chat";
		workerSession("sess-2").mode = "chat";
		shellTerminalsState.data = [
			{
				handleId: "sh-a",
				projectId: "proj-1",
				sessionId: "sess-1",
				title: "session one shell",
				workingDir: "/p",
				createdAt: "2026-08-31T00:00:00Z",
			},
		];
		const view = render(<SessionView sessionId="sess-1" />);

		fireEvent.click(screen.getByRole("button", { name: "view review file" }));
		await screen.findByTestId("session-file-workspace");
		fireEvent.click(screen.getByRole("button", { name: "reorder auxiliary tabs" }));
		expect(screen.getByTestId("auxiliary-tab-order-sess-1")).toHaveTextContent(
			"sh-a|file:src/panel.tsx",
		);

		view.rerender(<SessionView sessionId="sess-2" />);
		view.rerender(<SessionView sessionId="sess-1" />);

		expect(screen.getByTestId("auxiliary-tab-order-sess-1")).toHaveTextContent(
			"sh-a|file:src/panel.tsx",
		);

		workerSession("sess-1").mode = "tui";
		view.rerender(<SessionView sessionId="sess-1" />);
		expect(screen.getByTestId("auxiliary-tab-order-tui-sess-1")).toHaveTextContent(
			"sh-a|file:src/panel.tsx",
		);
	});

	it("selects the adjacent shell when closing a reordered file tab", async () => {
		workerSession("sess-1").mode = "chat";
		shellTerminalsState.data = [
			{
				handleId: "sh-a",
				projectId: "proj-1",
				sessionId: "sess-1",
				title: "session one shell",
				workingDir: "/p",
				createdAt: "2026-08-31T00:00:00Z",
			},
		];
		render(<SessionView sessionId="sess-1" />);

		fireEvent.click(screen.getByRole("button", { name: "view review file" }));
		await screen.findByTestId("session-file-workspace");
		fireEvent.click(screen.getByRole("button", { name: "reorder auxiliary tabs" }));
		fireEvent.click(screen.getByRole("button", { name: "Close panel.tsx" }));

		expect(screen.queryByTestId("session-file-workspace")).not.toBeInTheDocument();
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("shell");
	});

	it("preserves a reordered reviewer position while the session is inactive", async () => {
		const worker = workerSession("sess-1");
		worker.mode = "chat";
		worker.prs = [
			{
				url: "https://github.com/acme/repo/pull/7",
				number: 7,
				state: "open",
				ci: "passing",
				review: "none",
				mergeability: "mergeable",
				reviewComments: false,
				updatedAt: "2026-06-15T00:00:00Z",
			},
		];
		shellTerminalsState.data = [
			{
				handleId: "sh-a",
				projectId: "proj-1",
				sessionId: "sess-1",
				title: "session one shell",
				workingDir: "/p",
				createdAt: "2026-08-31T00:00:00Z",
			},
		];
		reviewGetMock.mockResolvedValueOnce({
			data: { reviewerHandleId: "review-sess-1", reviewerHarness: "codex", reviews: [] },
			error: undefined,
		});
		const view = render(<SessionView sessionId="sess-1" />);

		await screen.findByRole("button", { name: "Reviewer" });
		fireEvent.click(screen.getByRole("button", { name: "view review file" }));
		await screen.findByTestId("session-file-workspace");
		fireEvent.click(screen.getByRole("button", { name: "reorder reviewer tab" }));
		expect(screen.getByTestId("auxiliary-tab-order-sess-1")).toHaveTextContent(
			"sh-a|reviewer:review-sess-1|file:src/panel.tsx",
		);

		worker.status = "terminated";
		worker.isTerminated = true;
		view.rerender(<SessionView sessionId="sess-1" />);
		fireEvent.click(screen.getByRole("button", { name: "reorder visible tabs" }));
		worker.status = "working";
		worker.isTerminated = false;
		view.rerender(<SessionView sessionId="sess-1" />);

		await screen.findByRole("button", { name: "Reviewer" });
		expect(screen.getByTestId("auxiliary-tab-order-sess-1")).toHaveTextContent(
			"file:src/panel.tsx|reviewer:review-sess-1|sh-a",
		);
	});

	it("keeps a shell's reordered position when closing it fails", async () => {
		workerSession("sess-1").mode = "chat";
		shellTerminalsState.data = [
			{
				handleId: "sh-a",
				projectId: "proj-1",
				sessionId: "sess-1",
				title: "session one shell",
				workingDir: "/p",
				createdAt: "2026-08-31T00:00:00Z",
			},
		];
		closeShellTerminalMock.mockImplementation((_handleId, options) => {
			options?.onError?.({ code: "SHELL_TERMINAL_CLOSE_FAILED" });
		});
		const view = render(<SessionView sessionId="sess-1" />);

		fireEvent.click(screen.getByRole("button", { name: "view review file" }));
		await screen.findByTestId("session-file-workspace");
		fireEvent.click(screen.getByRole("button", { name: "reorder auxiliary tabs" }));
		fireEvent.click(screen.getByRole("button", { name: "session one shell" }));
		fireEvent.click(screen.getByRole("button", { name: "close session one shell" }));
		view.rerender(<SessionView sessionId="sess-1" />);

		expect(screen.getByTestId("auxiliary-tab-order-sess-1")).toHaveTextContent(
			"sh-a|file:src/panel.tsx",
		);
	});
});
