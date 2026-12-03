import {
	closeShellTerminalMock,
	interfaceTransitionMock,
	interfaceTransitionState,
	settingsState,
	reviewGetMock,
	chooseSessionAction,
	shellTerminalsState,
	workerSession,
	render,
} from "./SessionView.test.setup";
import { resetSessionViewState } from "./SessionView.test.reset";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import {
	beforeEach,
	describe,
	expect,
	it,
} from "vitest";
import { SessionView } from "./SessionView";
import { useUiStore } from "../stores/ui-store";

describe("SessionView", () => {
	beforeEach(() => {
		resetSessionViewState();
	});

	it("shows the chat surface on the click itself for an idle terminal session, before the daemon answers", async () => {
		const session = workerSession("sess-1");
		session.mode = "tui";
		session.status = "idle";
		session.activity = { state: "idle", lastActivityAt: "2026-08-06T00:00:00Z" };
		interfaceTransitionState.status = { supported: true, targetMode: "chat" };
		interfaceTransitionMock.start.mockReturnValueOnce(new Promise(() => {}));
		render(<SessionView sessionId="sess-1" />);
		expect(screen.queryByTestId("chat-surface")).not.toBeInTheDocument();

		await chooseSessionAction("Switch to chat UI");

		expect(interfaceTransitionMock.start).toHaveBeenCalledWith(expect.objectContaining({ targetMode: "chat", policy: "drain" }));
		expect(screen.getByTestId("chat-surface")).toHaveAttribute("data-transitioning", "true");
		expect(screen.queryByTestId("terminal-center")).not.toBeInTheDocument();
	});

	it("shows the chat surface the moment a terminal-to-chat switch is requested", () => {
		const session = workerSession("sess-1");
		session.mode = "tui";
		interfaceTransitionState.status = { supported: true, targetMode: "chat" };
		interfaceTransitionState.starting = true;
		interfaceTransitionState.startingPolicy = "interrupt";
		interfaceTransitionState.startingTarget = "chat";
		render(<SessionView sessionId="sess-1" />);
		expect(screen.getByTestId("chat-surface")).toHaveAttribute("data-transitioning", "true");
		expect(screen.queryByTestId("terminal-center")).not.toBeInTheDocument();
	});

	it("shows the terminal the moment a chat-to-terminal switch is requested", () => {
		const session = workerSession("sess-1");
		session.mode = "chat";
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		interfaceTransitionState.starting = true;
		interfaceTransitionState.startingPolicy = "interrupt";
		interfaceTransitionState.startingTarget = "tui";
		render(<SessionView sessionId="sess-1" />);
		expect(screen.getByTestId("terminal-center")).toBeInTheDocument();
		expect(screen.queryByTestId("chat-surface")).not.toBeInTheDocument();
	});

	it("keeps the current surface while a switch waits for the running turn to finish", () => {
		const session = workerSession("sess-1");
		session.mode = "chat";
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		interfaceTransitionState.starting = true;
		interfaceTransitionState.startingPolicy = "drain";
		interfaceTransitionState.startingTarget = "tui";
		render(<SessionView sessionId="sess-1" />);
		expect(screen.getByTestId("chat-surface")).toBeInTheDocument();
		expect(screen.queryByTestId("terminal-center")).not.toBeInTheDocument();
	});

	it.each([
		["worker", "sess-1"],
		["orchestrator", "sess-orch"],
	] as const)("offers no interface switch for %s sessions when Chat UI is unsupported", (_label, sessionId) => {
		interfaceTransitionState.status = { supported: false, targetMode: "chat", reasonCode: "CHAT_UNSUPPORTED" };
		const session = workerSession(sessionId);
		session.mode = "tui";
		session.status = "idle";
		session.activity = { state: "idle", lastActivityAt: "2026-08-06T00:00:00Z" };

		render(<SessionView sessionId={sessionId} />);

		expect(screen.queryByRole("button", { name: "Switch to chat UI" })).not.toBeInTheDocument();
	});

	it.each([
		["before its status loads", undefined, false],
		["once terminated", { supported: false, targetMode: "chat", reasonCode: "SESSION_TERMINATED" }, true],
	] as const)("offers no interface switch for a harness outside the Chat list %s", (_label, status, terminated) => {
		settingsState.chatHarnesses = ["claude-code", "codex"];
		interfaceTransitionState.status = status;
		const session = workerSession("sess-1");
		session.provider = "kiro";
		session.mode = "tui";
		if (terminated) session.isTerminated = true;

		render(<SessionView sessionId="sess-1" />);

		expect(screen.queryByRole("button", { name: "Switch to chat UI" })).not.toBeInTheDocument();
	});

	it("offers the interface switch for a harness in the Chat list", async () => {
		settingsState.chatHarnesses = ["claude-code", "codex", "kiro"];
		interfaceTransitionState.status = { supported: true, targetMode: "chat" };
		const session = workerSession("sess-1");
		session.provider = "kiro";
		session.mode = "tui";

		render(<SessionView sessionId="sess-1" />);

		expect(screen.getByRole("button", { name: "Switch to chat UI" })).toBeInTheDocument();
	});

	it("shows the switch button when the adapter only reports a generic unsupported reason", async () => {
		interfaceTransitionState.status = { supported: false, targetMode: "chat", reasonCode: "INTERFACE_HANDOFF_UNSUPPORTED" };
		const session = workerSession("sess-1");
		session.mode = "tui";
		session.status = "idle";
		session.activity = { state: "idle", lastActivityAt: "2026-08-06T00:00:00Z" };

		render(<SessionView sessionId="sess-1" />);

		// An unsupported switch stays visible but disabled, with the reason as its tooltip.
		expect(screen.getByRole("button", { name: "Switch to chat UI" })).toBeDisabled();
	});

	it("walks backward through auxiliary terminals before returning to the permanent terminal", () => {
		shellTerminalsState.data = [
			{
				handleId: "sh-a",
				sessionId: "sess-1",
				title: "first shell",
				workingDir: "/p",
				createdAt: "2026-07-24T00:00:00Z",
			},
			{
				handleId: "sh-b",
				sessionId: "sess-1",
				title: "second shell",
				workingDir: "/p",
				createdAt: "2026-07-24T00:01:00Z",
			},
		];
		const view = render(<SessionView sessionId="sess-1" />);

		fireEvent.click(screen.getByRole("button", { name: "select second shell" }));
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("sh-b");

		fireEvent.click(screen.getByRole("button", { name: "close second shell" }));
		expect(closeShellTerminalMock).toHaveBeenCalledWith("sh-b", expect.any(Object));
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("sh-a");
		expect(useUiStore.getState().activeShellTerminalHandleId).toBe("sh-a");

		shellTerminalsState.data = shellTerminalsState.data.filter((shell) => shell.handleId !== "sh-b");
		view.rerender(<SessionView sessionId="sess-1" />);
		fireEvent.click(screen.getByRole("button", { name: "close first shell" }));
		expect(closeShellTerminalMock).toHaveBeenCalledWith("sh-a", expect.any(Object));
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("worker");
		expect(useUiStore.getState().activeShellTerminalHandleId).toBeNull();
	});

	it("uses the stored reviewer harness for the reviewer tab icon when no latest run is current", async () => {
		const worker = workerSession("sess-1");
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
		reviewGetMock.mockResolvedValueOnce({
			data: { reviewerHandleId: "review-sess-1", reviewerHarness: "codex", reviews: [], runs: [] },
			error: undefined,
		});

		render(<SessionView sessionId="sess-1" />);

		await waitFor(() => expect(screen.getByTestId("reviewer-harness")).toHaveTextContent("codex"));
	});

	it("keeps the reviewer terminal reachable from a Chat session", async () => {
		const worker = workerSession("sess-1");
		worker.mode = "chat";
		worker.prs = [{
			url: "https://github.com/acme/repo/pull/7",
			number: 7,
			state: "open",
			ci: "passing",
			review: "none",
			mergeability: "mergeable",
			reviewComments: false,
			updatedAt: "2026-06-15T00:00:00Z",
		}];
		reviewGetMock.mockResolvedValueOnce({
			data: { reviewerHandleId: "review-sess-1", reviewerHarness: "codex", reviews: [], runs: [] },
			error: undefined,
		});

		render(<SessionView sessionId="sess-1" />);
		await screen.findByRole("button", { name: "Reviewer" });
		fireEvent.click(screen.getByRole("button", { name: "Reviewer" }));
		// The chat surface stays mounted; the reviewer pane renders inside it.
		expect(screen.getByTestId("chat-surface")).toBeInTheDocument();
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("reviewer");
		// Selecting the chat tab returns to the chat timeline.
		fireEvent.click(screen.getByRole("button", { name: "select chat tab" }));
		expect(screen.queryByTestId("terminal-target")).not.toBeInTheDocument();
		expect(screen.getByTestId("chat-surface")).toBeInTheDocument();
	});

	it("returns to worker Chat after review feedback is sent", () => {
		const worker = workerSession("sess-1");
		worker.mode = "chat";
		worker.prs = [{
			url: "https://github.com/acme/repo/pull/7",
			number: 7,
			state: "open",
			ci: "passing",
			review: "none",
			mergeability: "mergeable",
			reviewComments: false,
			updatedAt: "2026-06-15T00:00:00Z",
		}];

		render(<SessionView sessionId="sess-1" />);
		fireEvent.click(screen.getByRole("button", { name: "open reviewer chat" }));
		expect(screen.getByTestId("reviewer-chat-surface")).toHaveTextContent("review-1");

		fireEvent.click(screen.getByRole("button", { name: "send review feedback" }));
		expect(screen.queryByTestId("reviewer-chat-surface")).not.toBeInTheDocument();
		expect(screen.getByTestId("chat-surface")).toBeInTheDocument();
	});
});
