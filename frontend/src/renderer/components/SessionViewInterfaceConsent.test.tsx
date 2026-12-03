import {
	interfaceTransitionMock,
	interfaceTransitionState,
	chooseSessionAction,
	workerSession,
	render,
} from "./SessionView.test.setup";
import { resetSessionViewState } from "./SessionView.test.reset";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
	beforeEach,
	describe,
	expect,
	it,
} from "vitest";
import { SessionView } from "./SessionView";

describe("SessionView", () => {
	beforeEach(() => {
		resetSessionViewState();
	});

	it("discards one session's switch consent dialog when navigating to another session", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		for (const sessionId of ["sess-1", "sess-2"]) {
			const session = workerSession(sessionId);
			session.mode = "chat";
			session.status = "working";
			session.activity = { state: "active", lastActivityAt: "2026-08-06T00:00:00Z" };
		}
		const view = render(<SessionView sessionId="sess-1" />);

		await chooseSessionAction("Switch to terminal UI");
		expect(screen.getByRole("dialog", { name: "Switch to Terminal UI?" })).toBeInTheDocument();

		view.rerender(<SessionView sessionId="sess-2" />);
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
		expect(interfaceTransitionMock.start).not.toHaveBeenCalled();

		view.rerender(<SessionView sessionId="sess-1" />);
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
	});

	it("does not let a completed switch close another session's newer consent dialog", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		for (const sessionId of ["sess-1", "sess-2"]) {
			const session = workerSession(sessionId);
			session.mode = "chat";
			session.status = "working";
			session.activity = { state: "active", lastActivityAt: "2026-08-06T00:00:00Z" };
		}
		let finishFirstSwitch!: () => void;
		interfaceTransitionMock.start.mockImplementationOnce(
			() => new Promise<void>((resolve) => {
				finishFirstSwitch = resolve;
			}),
		);
		const view = render(<SessionView sessionId="sess-1" />);

		await chooseSessionAction("Switch to terminal UI");
		fireEvent.click(screen.getByRole("button", { name: /^Stop now and switch/ }));
		expect(interfaceTransitionMock.start).toHaveBeenCalledWith({
			targetMode: "tui",
			policy: "interrupt",
			historyPolicy: "strict",
		});

		view.rerender(<SessionView sessionId="sess-2" />);
		await chooseSessionAction("Switch to terminal UI");
		expect(screen.getByRole("dialog", { name: "Switch to Terminal UI?" })).toBeInTheDocument();

		await act(async () => finishFirstSwitch());

		expect(screen.getByRole("dialog", { name: "Switch to Terminal UI?" })).toBeInTheDocument();
	});

	it("discards switch consent when the requested target changes", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const session = workerSession("sess-1");
		session.mode = "chat";
		session.status = "working";
		session.activity = { state: "active", lastActivityAt: "2026-08-06T00:00:00Z" };
		const view = render(<SessionView sessionId="sess-1" />);

		await chooseSessionAction("Switch to terminal UI");
		expect(screen.getByRole("dialog", { name: "Switch to Terminal UI?" })).toBeInTheDocument();

		interfaceTransitionState.status = { supported: true, targetMode: "chat" };
		view.rerender(<SessionView sessionId="sess-1" />);
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
		expect(interfaceTransitionMock.start).not.toHaveBeenCalled();

		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		view.rerender(<SessionView sessionId="sess-1" />);
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
	});

	it("checks only the selected session when deciding whether to show the policy dialog", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "chat" };
		const selected = workerSession("sess-1");
		selected.status = "idle";
		selected.activity = { state: "idle", lastActivityAt: "2026-08-06T00:00:00Z" };
		const other = workerSession("sess-2");
		other.status = "working";
		other.activity = { state: "active", lastActivityAt: "2026-08-06T00:00:00Z" };

		render(<SessionView sessionId="sess-1" />);

		await chooseSessionAction("Switch to chat UI");

		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
		expect(interfaceTransitionMock.start).toHaveBeenCalledWith({ targetMode: "chat", policy: "drain", historyPolicy: "strict" });
	});

	it("does not resurrect an acknowledged recovery notice after the session view remounts", async () => {
		const transition = {
			id: "transition-recovered",
			sessionId: "sess-1",
			sourceMode: "chat" as const,
			targetMode: "tui" as const,
			policy: "drain" as const,
			historyPolicy: "strict" as const,
			phase: "recovery_required" as const,
			errorCode: "DAEMON_RESTARTED",
			errorDetail: "Tallpine recovered the session in its last committed mode.",
			createdAt: "2026-08-12T10:00:00Z",
			updatedAt: "2026-08-12T10:01:00Z",
			completedAt: "2026-08-12T10:01:00Z",
		};
		interfaceTransitionState.status = { supported: true, targetMode: "chat", transition };
		interfaceTransitionMock.acknowledgeNotice.mockImplementation(async () => {
			Object.assign(transition, { noticeAcknowledgedAt: "2026-08-13T08:00:00Z" });
		});

		const view = render(<SessionView sessionId="sess-1" />);
		expect(screen.getByText(transition.errorDetail)).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: "Dismiss interface switch message" }));
		await waitFor(() =>
			expect(interfaceTransitionMock.acknowledgeNotice).toHaveBeenCalledWith("transition-recovered"),
		);

		view.unmount();
		render(<SessionView sessionId="sess-1" />);
		expect(screen.queryByText(transition.errorDetail)).not.toBeInTheDocument();
	});

	it.each([
		["Retry switch to Chat UI", "TARGET_HISTORY_UNSETTLED", "strict"],
		["Use provider history and switch", "TARGET_HISTORY_UNTRUSTED_TEXT_MISMATCH", "provider_history"],
	] as const)("requires fresh busy-work consent for %s", (action, errorCode, historyPolicy) => {
		const transition = {
			id: "transition-history-unsettled",
			sessionId: "sess-1",
			sourceMode: "tui" as const,
			targetMode: "chat" as const,
			policy: "interrupt" as const,
			historyPolicy: "strict" as const,
			phase: "failed" as const,
			errorCode,
			errorDetail: "Interface switch failed (Tallpine-2L): target history is not settled.",
			createdAt: "2026-08-25T09:00:00Z",
			updatedAt: "2026-08-25T09:00:01Z",
			completedAt: "2026-08-25T09:00:01Z",
		};
		interfaceTransitionState.status = { supported: true, targetMode: "chat", transition };

		render(<SessionView sessionId="sess-1" />);
		fireEvent.click(screen.getByRole("button", { name: action }));
		expect(interfaceTransitionMock.start).not.toHaveBeenCalled();
		const dialog = screen.getByRole("dialog", { name: "Switch to Chat UI?" });
		fireEvent.click(within(dialog).getByRole("button", { name: /^Finish work, then switch/ }));

		expect(interfaceTransitionMock.start).toHaveBeenCalledWith({
			targetMode: "chat",
			policy: "drain",
			historyPolicy,
		});
	});

	it("does not carry provider-history consent to another session after navigation", async () => {
		interfaceTransitionState.status = {
			supported: true,
			targetMode: "chat",
			transition: {
				id: "legacy-session-one",
				sessionId: "sess-1",
				sourceMode: "tui",
				targetMode: "chat",
				policy: "interrupt",
				historyPolicy: "strict",
				phase: "failed",
				errorCode: "TARGET_HISTORY_UNTRUSTED_TEXT_MISMATCH",
				createdAt: "2026-09-12T00:00:00Z",
				updatedAt: "2026-09-12T00:00:00Z",
			},
		};
		const view = render(<SessionView sessionId="sess-1" />);
		await userEvent.click(screen.getByRole("button", { name: "Use provider history and switch" }));
		expect(screen.getByRole("dialog", { name: "Switch to Chat UI?" })).toBeInTheDocument();
		expect(interfaceTransitionMock.start).not.toHaveBeenCalled();

		interfaceTransitionState.status = { supported: true, targetMode: "chat" };
		view.rerender(<SessionView sessionId="sess-2" />);
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
		await chooseSessionAction("Switch to chat UI");
		await userEvent.click(screen.getByRole("button", { name: /^Finish work, then switch/ }));
		expect(interfaceTransitionMock.start).toHaveBeenCalledWith({
			targetMode: "chat",
			policy: "drain",
			historyPolicy: "strict",
		});
	});

	it("uses explicit provider-history recovery with the safe drain default", () => {
		const session = workerSession("sess-1");
		session.status = "idle";
		delete session.activity;
		const transition = {
			id: "transition-legacy-history",
			sessionId: "sess-1",
			sourceMode: "tui" as const,
			targetMode: "chat" as const,
			policy: "interrupt" as const,
			historyPolicy: "strict" as const,
			phase: "failed" as const,
			errorCode: "TARGET_HISTORY_UNTRUSTED_TEXT_MISMATCH",
			errorDetail: "Interface switch failed (Tallpine-2L): legacy text mismatch.",
			createdAt: "2026-08-25T09:00:00Z",
			updatedAt: "2026-08-25T09:00:01Z",
			completedAt: "2026-08-25T09:00:01Z",
		};
		interfaceTransitionState.status = { supported: true, targetMode: "chat", transition };

		render(<SessionView sessionId="sess-1" />);
		fireEvent.click(screen.getByRole("button", { name: "Use provider history and switch" }));

		expect(interfaceTransitionMock.start).toHaveBeenCalledWith({
			targetMode: "chat",
			policy: "drain",
			historyPolicy: "provider_history",
		});
	});

	it("retries persisted provider-history consent after daemon recovery", () => {
		const session = workerSession("sess-1");
		session.status = "idle";
		delete session.activity;
		interfaceTransitionState.status = {
			supported: true,
			targetMode: "chat",
			transition: {
				id: "transition-provider-restart",
				sessionId: "sess-1",
				sourceMode: "tui",
				targetMode: "chat",
				policy: "drain",
				historyPolicy: "provider_history",
				phase: "recovery_required",
				errorCode: "DAEMON_RESTARTED",
				errorDetail: "Tallpine restored Terminal after the daemon restarted.",
				createdAt: "2026-08-25T09:00:00Z",
				updatedAt: "2026-08-25T09:00:01Z",
				completedAt: "2026-08-25T09:00:01Z",
			},
		};

		render(<SessionView sessionId="sess-1" />);
		fireEvent.click(screen.getByRole("button", { name: "Use provider history and switch" }));

		expect(interfaceTransitionMock.start).toHaveBeenCalledWith({
			targetMode: "chat",
			policy: "drain",
			historyPolicy: "provider_history",
		});
	});

	it("announces a rejected recovery attempt in the persistent Tallpine-2L notice", () => {
		interfaceTransitionState.startError = "Provider history recovery is no longer available.";
		interfaceTransitionState.status = {
			supported: true,
			targetMode: "chat",
			transition: {
				id: "transition-legacy-history",
				sessionId: "sess-1",
				sourceMode: "tui",
				targetMode: "chat",
				policy: "drain",
				historyPolicy: "strict",
				phase: "failed",
				errorCode: "TARGET_HISTORY_UNTRUSTED_TEXT_MISMATCH",
				errorDetail: "Interface switch failed (Tallpine-2L).",
				createdAt: "2026-08-25T09:00:00Z",
				updatedAt: "2026-08-25T09:00:01Z",
			},
		};

		render(<SessionView sessionId="sess-1" />);
		const [announcement] = screen.getAllByRole("alert");
		expect(screen.getAllByRole("alert")).toHaveLength(1);
		expect(announcement).toHaveTextContent("Interface switch failed (Tallpine-2L).");
		expect(announcement).toHaveTextContent(
			"Recovery attempt failed: Provider history recovery is no longer available.",
		);
	});

	it.each([undefined, "A newer start request was refused."])(
		"shows unconfirmed target shutdown through SessionView while keeping Terminal input fenced (%s)",
		(startError) => {
			workerSession("sess-1").mode = "tui";
			interfaceTransitionState.startError = startError;
			const errorDetail =
				"Tallpine could not confirm the target controller stopped. Restart Tallpine to retry shutdown before restoring the original interface. target still running";
			interfaceTransitionState.status = {
				supported: true,
				targetMode: "chat",
				transition: {
					id: "transition-target-stop-unconfirmed",
					sessionId: "sess-1",
					sourceMode: "tui",
					targetMode: "chat",
					policy: "drain",
					historyPolicy: "strict",
					phase: "target_starting",
					errorCode: "TARGET_STOP_UNCONFIRMED",
					errorDetail,
					createdAt: "2026-08-23T17:00:00Z",
					updatedAt: "2026-08-23T17:01:00Z",
				},
			};

			render(<SessionView sessionId="sess-1" />);

			const alert = screen.getByRole("status", { name: /^Interface switch needs attention/ });
			expect(alert).toHaveAttribute("aria-label", expect.stringContaining("Interface switch needs attention"));
			expect(alert).toHaveAttribute("aria-label", expect.stringContaining(errorDetail));
			expect(alert).toHaveAttribute("aria-live", "polite");
			expect(within(alert).queryByRole("button")).not.toBeInTheDocument();
			expect(screen.getByTestId("terminal-center")).toHaveAttribute("data-agent-input-disabled", "true");
			expect(screen.getByRole("status", { name: /^Interface switch needs attention/ }).querySelector(".animate-spin")).toBeNull();
			expect(screen.queryByRole("button", { name: "Cancel switch to Chat UI" })).not.toBeInTheDocument();
			expect(screen.queryByRole("button", { name: "Retry switch to Chat UI" })).not.toBeInTheDocument();
			expect(screen.queryByRole("button", { name: "Stay in Terminal" })).not.toBeInTheDocument();
			expect(screen.queryByRole("button", { name: "Use provider history and switch" })).not.toBeInTheDocument();
			expect(interfaceTransitionMock.start).not.toHaveBeenCalled();
			expect(interfaceTransitionMock.acknowledgeNotice).not.toHaveBeenCalled();
		},
	);

	it("returns to the source terminal while a failed Chat switch mode refetch settles", () => {
		const session = workerSession("sess-1");
		// The workspace cache observed the transition's intermediate mode commit,
		// but the durable transition already says the target failed and rolled back.
		session.mode = "chat";
		const transition = {
			id: "transition-failed",
			sessionId: "sess-1",
			sourceMode: "tui" as const,
			targetMode: "chat" as const,
			policy: "drain" as const,
			historyPolicy: "strict" as const,
			phase: "failed" as const,
			errorCode: "TARGET_HISTORY_UNSETTLED",
			errorDetail: "The native conversation history did not settle.",
			createdAt: "2026-08-23T17:00:00Z",
			updatedAt: "2026-08-23T17:01:00Z",
			completedAt: "2026-08-23T17:01:00Z",
		};
		interfaceTransitionState.status = { supported: true, targetMode: "chat", transition };

		render(<SessionView sessionId="sess-1" />);

		expect(screen.getByText("terminal center")).toBeInTheDocument();
		expect(screen.queryByTestId("chat-surface")).not.toBeInTheDocument();
		expect(screen.getByText(transition.errorDetail)).toBeInTheDocument();
	});
});
