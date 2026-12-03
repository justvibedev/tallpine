import "./ChatWorkspaceTimelineScroll.test.setup";
import { act, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { ChatWorkspace } from "./ChatWorkspace";
import {
	chatFixture,
	chatFixtureEmpty,
	chatFixtureMcpFailed,
	chatFixtureSettled,
	chatFixtureThreadError,
} from "../../lib/chat-fixture";
import { renderChat as render } from "../../test/render-chat";
import { idleSnapshot, humanMessage, startingSnapshot, startingSteps, chatSession } from "./ChatWorkspaceTestHelpers";

describe("ChatWorkspace timeline", () => {
	it("shows startup failure and retry for an orchestrator with no messages or turns", async () => {
		const user = userEvent.setup();
		const resume = vi.fn();
		render(
			<ChatWorkspace
				sessionRole="orchestrator"
				snapshot={{ ...chatFixtureEmpty, controller: { state: "stopped" } }}
				session={{ ...chatSession, kind: "orchestrator", provisionState: "failed", provisionError: "branch already checked out in another worktree", provisionSteps: startingSteps("running") }}
				onResumeAgent={resume}
			/>,
		);
		expect(screen.getByRole("alert")).toHaveTextContent("Session setup failed");
		expect(screen.getByTestId("orchestrator-startup-status")).toHaveTextContent("branch already checked out in another worktree");
		expect(screen.getByText("What do you want to work on?")).toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Retry start" }));
		expect(resume).toHaveBeenCalledOnce();
	});

	it("keeps a failed start's checklist with the failed step and Retry", async () => {
		const user = userEvent.setup();
		const resume = vi.fn();
		render(
			<ChatWorkspace
				snapshot={{ ...startingSnapshot("queued"), controller: { state: "stopped" } }}
				session={{
					...chatSession,
					provisionState: "failed",
					provisionError: "spawn mer-1: create workspace: branch already checked out",
					provisionSteps: startingSteps("running").map((step) =>
						step.id === "worktree" ? { ...step, status: "running", endedAt: undefined }
							: step.id === "agent" ? { id: "agent", status: "pending" } : step,
					),
				}}
				onResumeAgent={resume}
			/>,
		);

		const startup = screen.getByTestId("session-startup");
		expect(screen.getByRole("alert")).toHaveTextContent("Session setup failed");
		expect(startup).toHaveTextContent("branch already checked out");
		expect(startup.querySelector('[data-step="worktree"]')).toHaveAttribute("data-status", "failed");
		expect(screen.getByText("Fix clicking attachments")).toBeInTheDocument();
		expect(screen.queryByText("The agent controller stopped")).not.toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Retry start" }));
		expect(resume).toHaveBeenCalledOnce();
	});

	it("shows connecting during the controller gap, then restores the composer when ready", async () => {
		const { rerender } = render(
			<ChatWorkspace
				snapshot={{
					...chatFixtureSettled,
					controller: { state: "stopped" },
				}}
				controllerTransitioning
				onResumeAgent={vi.fn()}
				onOpenShell={vi.fn()}
			/>,
		);

		expect(screen.queryByText("The agent controller stopped")).not.toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Resume agent" })).not.toBeInTheDocument();
		expect(screen.getByTestId("chat-conversation-panel")).toHaveAttribute("inert");
		expect(screen.queryByText("Connecting to the agent…")).not.toBeInTheDocument();
		expect(screen.queryByText("The controller is not connected")).not.toBeInTheDocument();
		expect(screen.getByText("Starting the chat agent")).toBeInTheDocument();
		expect(document.querySelector(".cursor-chat-composer[data-starting]")).not.toBeNull();
		expect(screen.getByRole("combobox", { name: "Message the agent" })).toHaveAttribute("contenteditable", "false");

		rerender(
			<ChatWorkspace
				snapshot={{ ...chatFixtureSettled, controller: { state: "connecting" } }}
				controllerTransitioning
			/>,
		);
		expect(await screen.findByText("Restoring your conversation")).toBeInTheDocument();

		rerender(<ChatWorkspace snapshot={chatFixtureEmpty} />);
		expect(screen.queryByText("Restoring your conversation")).not.toBeInTheDocument();
		expect(document.querySelector(".cursor-chat-composer[data-starting]")).toBeNull();
		expect(screen.getByRole("combobox", { name: "Message the agent" })).toHaveAttribute("contenteditable", "true");
	});

	it("docks the composer at the bottom while arriving in a chat that already has messages", () => {
		render(
			<ChatWorkspace
				snapshot={{ ...chatFixtureEmpty, controller: { state: "connecting" } }}
				session={{ ...chatSession, lastUserMessageAt: "2026-10-09T00:00:00Z" }}
				controllerTransitioning
			/>,
		);
		const placement = document.querySelector("[data-composer-placement]");
		expect(placement).toHaveAttribute("data-composer-placement", "dock");
		expect(placement).toHaveClass("justify-end");
	});

	it("fades the transcript in only when messages load during an interface switch", () => {
		const loaded = { ...chatFixtureEmpty, items: [humanMessage("hello")] };
		const navigation = render(<ChatWorkspace snapshot={chatFixtureEmpty} />);
		navigation.rerender(<ChatWorkspace snapshot={loaded} />);
		expect(document.querySelector(".chat-transcript-reveal")).toBeNull();
		navigation.unmount();
		const arrival = render(<ChatWorkspace snapshot={chatFixtureEmpty} session={chatSession} controllerTransitioning />);
		arrival.rerender(<ChatWorkspace snapshot={loaded} session={chatSession} controllerTransitioning />);
		expect(document.querySelector(".chat-transcript-reveal")).not.toBeNull();
	});

	it("centers the composer while arriving in a chat with no messages yet", () => {
		render(
			<ChatWorkspace
				snapshot={{ ...chatFixtureEmpty, controller: { state: "connecting" } }}
				session={{ ...chatSession, lastUserMessageAt: undefined }}
				controllerTransitioning
			/>,
		);
		expect(document.querySelector("[data-composer-placement]")).toHaveAttribute("data-composer-placement", "center");
	});

	it("keeps the composer quiet while leaving chat for the terminal", () => {
		render(
			<ChatWorkspace
				snapshot={{ ...chatFixtureSettled, controller: { state: "stopped" } }}
				controllerTransitioning
				newWorkDisabled
			/>,
		);
		expect(screen.queryByText("Starting the chat agent")).not.toBeInTheDocument();
		expect(document.querySelector(".cursor-chat-composer[data-starting]")).toBeNull();
	});

	it("keeps history readable while a stopped agent resumes after opening", () => {
		render(
			<ChatWorkspace
				snapshot={{
					...chatFixtureSettled,
					controller: { state: "stopped" },
				}}
				agentResuming
				onResumeAgent={vi.fn()}
				onOpenShell={vi.fn()}
			/>,
		);

		expect(screen.getByTestId("chat-conversation-panel")).not.toHaveAttribute("inert");
		expect(screen.queryByText("The agent controller stopped")).not.toBeInTheDocument();
		expect(screen.getByText("Resuming agent")).toBeInTheDocument();
		expect(screen.getByRole("combobox", { name: "Message the agent" })).toHaveAttribute("contenteditable", "false");
	});

	it("announces thread and tool-server failures", () => {
		const { rerender } = render(<ChatWorkspace snapshot={chatFixtureThreadError} />);
		expect(screen.getByRole("alert")).toHaveTextContent("thread hit an internal error");

		rerender(<ChatWorkspace snapshot={chatFixtureMcpFailed} />);
		// The live turn's Working row is a status too, so pick out the tool-server note.
		expect(
			screen.getAllByRole("status").find((status) => /didn’t start/.test(status.textContent ?? "")),
		).toBeInTheDocument();
	});

	it("fades the welcome heading out in place on the first send instead of popping it off", () => {
		vi.useFakeTimers();
		try {
			const snapshot = idleSnapshot(chatFixtureEmpty);
			const view = render(<ChatWorkspace snapshot={snapshot} />);
			expect(screen.getAllByText("What do you want to work on?")).toHaveLength(1);

			const localEchos = [{ clientMessageId: "first", text: "hello", createdAt: "2026-09-09T00:00:00Z" }];
			view.rerender(<ChatWorkspace snapshot={snapshot} localEchos={localEchos} />);

			// The real heading is gone, a hidden copy fades where it stood, and then it is removed.
			expect(screen.queryByRole("heading", { name: "What do you want to work on?" })).not.toBeInTheDocument();
			const leaving = screen.getByText("What do you want to work on?");
			expect(leaving).toHaveAttribute("aria-hidden", "true");
			expect(leaving).toHaveClass("chat-welcome-leaving");

			act(() => {
				vi.advanceTimersByTime(200);
			});
			expect(screen.queryByText("What do you want to work on?")).not.toBeInTheDocument();
		} finally {
			vi.useRealTimers();
		}
	});

	it("centers an empty-chat welcome heading above a realistic starter prompt", () => {
		const random = vi.spyOn(Math, "random").mockReturnValue(0);
		render(<ChatWorkspace snapshot={chatFixtureEmpty} />);
		expect(screen.queryByRole("log")).not.toBeInTheDocument();
		expect(screen.getByRole("heading", { name: "What do you want to work on?" })).toHaveClass("font-normal");
		expect(screen.getByLabelText("Message the agent")).toHaveAttribute(
			"aria-placeholder",
			"Fix a failing test in this project",
		);
		expect(
			screen
				.getByTestId("chat-conversation-panel")
				.querySelector("[data-composer-placement='center']"),
		).not.toBeNull();
		random.mockRestore();
	});

	it("docks the composer once the conversation has content", () => {
		render(<ChatWorkspace snapshot={chatFixture} />);
		expect(
			screen
				.getByTestId("chat-conversation-panel")
				.querySelector("[data-composer-placement='dock']"),
		).not.toBeNull();
	});
});
