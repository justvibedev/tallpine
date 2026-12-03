import {
	interfaceTransitionMock,
	interfaceTransitionState,
	chatSurfaceWorkState,
	chooseSessionAction,
	workerSession,
	testInterfaceTransition,
	unsafeChatLeaveDialog,
	confirmUnsafeChatLeave,
	render,
} from "./SessionView.test.setup";
import { resetSessionViewState } from "./SessionView.test.reset";
import {
	act,
	fireEvent,
	renderHook,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import {
	beforeEach,
	describe,
	expect,
	it,
} from "vitest";
import { SessionView } from "./SessionView";
import { setChatDraftBoundary } from "../lib/chat-draft-boundary";
import { chatDraftScopeKey } from "../lib/chat-drafts";
import { useFileAttachments, type FileAttachment } from "../hooks/useFileAttachments";


describe("SessionView", () => {
	beforeEach(() => {
		resetSessionViewState();
	});

	it("preserves attachment work started after the switch confirmation", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const transition = testInterfaceTransition("preserve-after-confirmation", "requested");
		let admitSwitch!: (response: { transition: typeof transition }) => void;
		interfaceTransitionMock.start.mockReturnValueOnce(
			new Promise((resolve) => {
				admitSwitch = resolve;
			}),
		);
		const session = workerSession("sess-1");
		session.mode = "chat";
		act(() => setChatDraftBoundary(session.id, "composer", "persistence-failed"));
		const view = render(<SessionView sessionId={session.id} />);

		await chooseSessionAction("Switch to terminal UI");
		await userEvent.click(screen.getByRole("button", { name: /^Stop now and switch/ }));
		await confirmUnsafeChatLeave();
		await waitFor(() => expect(interfaceTransitionMock.start).toHaveBeenCalledTimes(1));
		await waitFor(() => expect(screen.getByTestId("terminal-center")).toBeInTheDocument());
		expect(screen.queryByTestId("chat-surface")).not.toBeInTheDocument();

		let finishStaging!: (attachments: FileAttachment[]) => void;
		const staging = renderHook(() =>
			useFileAttachments({
				initialKey: chatDraftScopeKey({
					sessionId: session.id,
					incarnation: "2026-08-26T09:30:00.000Z",
				}),
				prepareAttachments: () =>
					new Promise<FileAttachment[]>((resolve) => {
						finishStaging = resolve;
					}),
			}),
		);
		let pending!: Promise<unknown>;
		act(() => {
			pending = staging.result.current.addFiles([
				new File([new Uint8Array(8).fill(1)], "after-confirmation.txt", {
					type: "text/plain",
				}),
			]);
		});
		await waitFor(() => expect(finishStaging).toBeTypeOf("function"));
		await act(async () => admitSwitch({ transition }));

		interfaceTransitionState.status = {
			supported: true,
			targetMode: "tui",
			transition: { ...transition, phase: "completed" },
		};
		view.rerender(<SessionView sessionId={session.id} />);
		expect(staging.result.current.preparing).toBe(true);

		await act(async () => {
			finishStaging([
				{
					id: "after-confirmation",
					mimeType: "text/plain",
					bytes: 8,
					name: "after-confirmation.txt",
					stagedPath: ".tallpine/attachments/after-confirmation.txt",
				},
			]);
			await pending;
		});
		expect(staging.result.current.attachments.map((attachment) => attachment.name)).toEqual([
			"after-confirmation.txt",
		]);
		act(() => setChatDraftBoundary(session.id, "composer", undefined));
	});

	it("unlocks Chat when a pending Chat-to-Terminal request is rejected", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const session = workerSession("sess-1");
		session.mode = "chat";
		let rejectSwitch!: (error: Error) => void;
		interfaceTransitionMock.start.mockReturnValueOnce(
			new Promise((_resolve, reject) => {
				rejectSwitch = reject;
			}),
		);
		render(<SessionView sessionId={session.id} />);

		await chooseSessionAction("Switch to terminal UI");
		await userEvent.click(screen.getByRole("button", { name: /^Stop now and switch/ }));
		await waitFor(() => expect(screen.getByTestId("terminal-center")).toBeInTheDocument());
		expect(screen.queryByTestId("chat-surface")).not.toBeInTheDocument();
		await act(async () => rejectSwitch(new Error("switch rejected")));
		expect(interfaceTransitionMock.refreshStatus).toHaveBeenCalledTimes(1);
		await waitFor(() =>
			expect(screen.getByTestId("chat-surface")).toHaveAttribute("data-transitioning", "false"),
		);
	});

	it("keeps Chat locked when a rejected start reconciles to a durable transition", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const transition = testInterfaceTransition("admitted-before-response-loss", "requested");
		interfaceTransitionMock.start.mockRejectedValueOnce(new TypeError("connection closed"));
		interfaceTransitionMock.refreshStatus.mockResolvedValueOnce({
			supported: true,
			targetMode: "tui",
			transition,
		});
		const session = workerSession("sess-1");
		session.mode = "chat";
		const view = render(<SessionView sessionId={session.id} />);

		await chooseSessionAction("Switch to terminal UI");
		await userEvent.click(screen.getByRole("button", { name: /^Stop now and switch/ }));
		await waitFor(() => expect(interfaceTransitionMock.refreshStatus).toHaveBeenCalledTimes(1));
		expect(screen.getByTestId("chat-surface")).toHaveAttribute("data-transitioning", "true");

		interfaceTransitionState.status = {
			supported: true,
			targetMode: "tui",
			transition: { ...transition, phase: "failed" },
		};
		view.rerender(<SessionView sessionId={session.id} />);
		await waitFor(() =>
			expect(screen.getByTestId("chat-surface")).toHaveAttribute("data-transitioning", "false"),
		);
	});

	it("does not let a stale reconciliation response clear a transition already observed by CDC", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const transition = testInterfaceTransition("cdc-wins-reconciliation-race", "requested");
		interfaceTransitionMock.start.mockRejectedValueOnce(new TypeError("connection closed"));
		let finishRefresh!: (status: { supported: boolean; targetMode: "tui" }) => void;
		interfaceTransitionMock.refreshStatus.mockReturnValueOnce(
			new Promise((resolve) => {
				finishRefresh = resolve;
			}),
		);
		const session = workerSession("sess-1");
		session.mode = "chat";
		const view = render(<SessionView sessionId={session.id} />);

		await chooseSessionAction("Switch to terminal UI");
		await userEvent.click(screen.getByRole("button", { name: /^Stop now and switch/ }));
		await waitFor(() => expect(interfaceTransitionMock.refreshStatus).toHaveBeenCalledTimes(1));
		interfaceTransitionState.status = { supported: true, targetMode: "tui", transition };
		await act(async () => {
			view.rerender(<SessionView sessionId={session.id} />);
			await Promise.resolve();
		});

		await act(async () => finishRefresh({ supported: true, targetMode: "tui" }));
		expect(screen.queryByTestId("chat-surface")).not.toBeInTheDocument();
		expect(screen.getByTestId("terminal-center")).toBeInTheDocument();

		interfaceTransitionState.status = {
			supported: true,
			targetMode: "tui",
			transition: { ...transition, phase: "failed" },
		};
		view.rerender(<SessionView sessionId={session.id} />);
		await waitFor(() =>
			expect(screen.getByTestId("chat-surface")).toHaveAttribute("data-transitioning", "false"),
		);
	});

	it("retains confirmed attachment capture until CDC resolves an unreadable start outcome", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const transition = testInterfaceTransition("admitted-before-status-outage", "requested");
		interfaceTransitionMock.start.mockRejectedValueOnce(new TypeError("connection closed"));
		interfaceTransitionMock.refreshStatus.mockRejectedValueOnce(new TypeError("daemon unavailable"));
		const session = workerSession("sess-1");
		session.mode = "chat";
		let finishStaging!: (attachments: FileAttachment[]) => void;
		const staging = renderHook(() =>
			useFileAttachments({
				initialKey: chatDraftScopeKey({
					sessionId: session.id,
					incarnation: "2026-08-26T10:30:00.000Z",
				}),
				prepareAttachments: () =>
					new Promise<FileAttachment[]>((resolve) => {
						finishStaging = resolve;
					}),
			}),
		);
		let pending!: Promise<unknown>;
		act(() => {
			pending = staging.result.current.addFiles([
				new File([new Uint8Array(8).fill(1)], "captured-through-outage.txt", {
					type: "text/plain",
				}),
			]);
		});
		await waitFor(() => expect(finishStaging).toBeTypeOf("function"));
		act(() => setChatDraftBoundary(session.id, "composer", "pending-attachments"));
		const view = render(<SessionView sessionId={session.id} />);

		await chooseSessionAction("Switch to terminal UI");
		await userEvent.click(screen.getByRole("button", { name: /^Stop now and switch/ }));
		await confirmUnsafeChatLeave();
		await waitFor(() => expect(interfaceTransitionMock.refreshStatus).toHaveBeenCalledTimes(1));
		expect(screen.getByTestId("chat-surface")).toHaveAttribute("data-transitioning", "true");
		expect(staging.result.current.preparing).toBe(true);

		interfaceTransitionState.status = {
			supported: true,
			targetMode: "tui",
			transition,
		};
		view.rerender(<SessionView sessionId={session.id} />);
		expect(screen.queryByTestId("chat-surface")).not.toBeInTheDocument();
		expect(screen.getByTestId("terminal-center")).toBeInTheDocument();

		interfaceTransitionState.status = {
			supported: true,
			targetMode: "tui",
			transition: { ...transition, phase: "completed" },
		};
		view.rerender(<SessionView sessionId={session.id} />);
		await waitFor(() => expect(staging.result.current.preparing).toBe(false));

		await act(async () => {
			finishStaging([
				{
					id: "discarded-after-outage",
					mimeType: "text/plain",
					bytes: 8,
					name: "captured-through-outage.txt",
					stagedPath: ".tallpine/attachments/captured-through-outage.txt",
				},
			]);
			await pending;
		});
		expect(staging.result.current.attachments).toEqual([]);
		act(() => setChatDraftBoundary(session.id, "composer", undefined));
	});

	it("preserves pending attachments when starting the confirmed interface switch rejects", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		interfaceTransitionMock.start.mockRejectedValueOnce(new Error("switch failed"));
		const session = workerSession("sess-1");
		session.mode = "chat";
		let finishStaging!: (attachments: FileAttachment[]) => void;
		const staging = renderHook(() =>
			useFileAttachments({
				initialKey: chatDraftScopeKey({
					sessionId: session.id,
					incarnation: "2026-08-26T10:00:00.000Z",
				}),
				prepareAttachments: () =>
					new Promise<FileAttachment[]>((resolve) => {
						finishStaging = resolve;
					}),
			}),
		);
		let pending!: Promise<unknown>;
		act(() => {
			pending = staging.result.current.addFiles([
				new File([new Uint8Array(8).fill(1)], "preserved-after-rejection.txt", {
					type: "text/plain",
				}),
			]);
		});
		await waitFor(() => expect(finishStaging).toBeTypeOf("function"));
		act(() => setChatDraftBoundary(session.id, "composer", "pending-attachments"));
		render(<SessionView sessionId={session.id} />);

		await chooseSessionAction("Switch to terminal UI");
		await userEvent.click(screen.getByRole("button", { name: /^Stop now and switch/ }));
		await confirmUnsafeChatLeave();
		await waitFor(() => expect(interfaceTransitionMock.start).toHaveBeenCalledTimes(1));
		expect(staging.result.current.preparing).toBe(true);

		await act(async () => {
			finishStaging([
				{
					id: "preserved-after-rejection",
					mimeType: "text/plain",
					bytes: 8,
					name: "preserved-after-rejection.txt",
					stagedPath: ".tallpine/attachments/preserved-after-rejection.txt",
				},
			]);
			await pending;
		});
		expect(staging.result.current.attachments).toHaveLength(1);
		act(() => setChatDraftBoundary(session.id, "composer", undefined));
	});

	it("preserves pending attachments when an admitted switch later fails", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const transition = testInterfaceTransition("preserve-after-late-failure", "requested");
		interfaceTransitionMock.start.mockResolvedValueOnce({ transition });
		const session = workerSession("sess-1");
		session.mode = "chat";
		let finishStaging!: (attachments: FileAttachment[]) => void;
		const staging = renderHook(() =>
			useFileAttachments({
				initialKey: chatDraftScopeKey({
					sessionId: session.id,
					incarnation: "2026-08-26T11:00:00.000Z",
				}),
				prepareAttachments: () =>
					new Promise<FileAttachment[]>((resolve) => {
						finishStaging = resolve;
					}),
			}),
		);
		let pending!: Promise<unknown>;
		act(() => {
			pending = staging.result.current.addFiles([
				new File([new Uint8Array(8).fill(1)], "preserved-after-failure.txt", {
					type: "text/plain",
				}),
			]);
		});
		await waitFor(() => expect(finishStaging).toBeTypeOf("function"));
		act(() => setChatDraftBoundary(session.id, "composer", "pending-attachments"));
		const view = render(<SessionView sessionId={session.id} />);

		await chooseSessionAction("Switch to terminal UI");
		await userEvent.click(screen.getByRole("button", { name: /^Stop now and switch/ }));
		await confirmUnsafeChatLeave();
		await waitFor(() => expect(interfaceTransitionMock.start).toHaveBeenCalledTimes(1));
		session.mode = "tui";
		interfaceTransitionState.status = {
			supported: true,
			targetMode: "chat",
			transition: { ...transition, phase: "failed" },
		};
		view.rerender(<SessionView sessionId={session.id} />);
		expect(staging.result.current.preparing).toBe(true);

		await act(async () => {
			finishStaging([
				{
					id: "preserved-after-failure",
					mimeType: "text/plain",
					bytes: 8,
					name: "preserved-after-failure.txt",
					stagedPath: ".tallpine/attachments/preserved-after-failure.txt",
				},
			]);
			await pending;
		});
		expect(staging.result.current.attachments).toHaveLength(1);
		act(() => setChatDraftBoundary(session.id, "composer", undefined));
	});

	it("cancels hidden attachment work after a confirmed mixed-risk leave without resurrection", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const transition = testInterfaceTransition("mixed-risk-complete", "requested");
		interfaceTransitionMock.start.mockResolvedValueOnce({ transition });
		const session = workerSession("sess-1");
		session.mode = "chat";
		const draftKey = chatDraftScopeKey({
			sessionId: session.id,
			incarnation: "2026-08-27T09:00:00.000Z",
		});
		let finishStaging!: (attachments: FileAttachment[]) => void;
		const staging = renderHook(() =>
			useFileAttachments({
				initialKey: draftKey,
				prepareAttachments: () =>
					new Promise<FileAttachment[]>((resolve) => {
						finishStaging = resolve;
					}),
			}),
		);
		let pending!: Promise<unknown>;
		act(() => {
			pending = staging.result.current.addFiles([
				new File([new Uint8Array(8).fill(1)], "mixed-late.txt", {
					type: "text/plain",
				}),
			]);
		});
		await waitFor(() => expect(finishStaging).toBeTypeOf("function"));
		act(() => {
			// Inline edit registers first, so the legacy single-kind snapshot hides
			// the composer's pending attachment work behind a failed draft save.
			setChatDraftBoundary(session.id, "inline-edit", "persistence-failed");
			setChatDraftBoundary(session.id, "composer", "pending-attachments");
		});
		const view = render(<SessionView sessionId={session.id} />);

		await chooseSessionAction("Switch to terminal UI");
		await userEvent.click(screen.getByRole("button", { name: /^Stop now and switch/ }));
		const dialog = await unsafeChatLeaveDialog();
		const warning = dialog.textContent ?? "";
		expect(warning).toContain("could not be saved locally");
		expect(warning).toContain("Attachments are still being saved");
		fireEvent.click(within(dialog).getByRole("button", { name: "Leave chat" }));
		await waitFor(() => expect(interfaceTransitionMock.start).toHaveBeenCalledTimes(1));
		expect(interfaceTransitionMock.start).toHaveBeenCalledWith({
			targetMode: "tui",
			policy: "interrupt",
			historyPolicy: "strict",
		});
		expect(staging.result.current.preparing).toBe(true);
		interfaceTransitionState.status = {
			supported: true,
			targetMode: "tui",
			transition: { ...transition, phase: "completed" },
		};
		view.rerender(<SessionView sessionId={session.id} />);
		await waitFor(() => expect(staging.result.current.preparing).toBe(false));

		view.unmount();
		staging.unmount();
		await act(async () => {
			finishStaging([
				{
					id: "mixed-discarded-late",
					mimeType: "text/plain",
					bytes: 8,
					name: "mixed-late.txt",
					stagedPath: ".tallpine/attachments/mixed-late.txt",
				},
			]);
			await pending;
		});
		const replacement = renderHook(() => useFileAttachments({ initialKey: draftKey }));
		expect(replacement.result.current.attachments).toEqual([]);
		expect(replacement.result.current.preparing).toBe(false);

		replacement.unmount();
		act(() => {
			setChatDraftBoundary(session.id, "inline-edit", undefined);
			setChatDraftBoundary(session.id, "composer", undefined);
		});
	});

	it.each([
		["a busy controller", { controllerBusy: true, hasRunningTurn: false, queuedTurnCount: 0 }],
		["a running turn", { controllerBusy: false, hasRunningTurn: true, queuedTurnCount: 0 }],
		["accepted queued work", { controllerBusy: false, hasRunningTurn: false, queuedTurnCount: 1 }],
	] as const)("asks for policy when Chat reports %s but the session projection is idle", async (_label, work) => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const session = workerSession("sess-1");
		session.mode = "chat";
		session.status = "idle";
		session.activity = { state: "idle", lastActivityAt: "2026-08-06T00:00:00Z" };
		Object.assign(chatSurfaceWorkState, work);

		render(<SessionView sessionId="sess-1" />);
		fireEvent.click(screen.getByRole("button", { name: "report chat work" }));
		await chooseSessionAction("Switch to terminal UI");

		expect(screen.getByRole("dialog", { name: "Switch to Terminal UI?" })).toBeInTheDocument();
		expect(interfaceTransitionMock.start).not.toHaveBeenCalled();
	});

	it("does not apply one Chat session's reported work to another selected session", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		for (const sessionId of ["sess-1", "sess-2"]) {
			const session = workerSession(sessionId);
			session.mode = "chat";
			session.status = "idle";
			session.activity = { state: "idle", lastActivityAt: "2026-08-06T00:00:00Z" };
		}
		chatSurfaceWorkState.queuedTurnCount = 1;

		const view = render(<SessionView sessionId="sess-1" />);
		fireEvent.click(screen.getByRole("button", { name: "report chat work" }));
		view.rerender(<SessionView sessionId="sess-2" />);
		chatSurfaceWorkState.queuedTurnCount = 0;
		fireEvent.click(screen.getByRole("button", { name: "report chat work" }));
		await chooseSessionAction("Switch to terminal UI");

		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
		expect(interfaceTransitionMock.start).toHaveBeenCalledWith({ targetMode: "tui", policy: "drain", historyPolicy: "strict" });
	});

	it.each([
		["Finish work, then switch", "drain"],
		["Stop now and switch", "interrupt"],
	] as const)("maps explicit busy Chat consent through the %s action", async (buttonName, policy) => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const session = workerSession("sess-1");
		session.mode = "chat";
		session.status = "working";
		session.activity = { state: "active", lastActivityAt: "2026-08-06T00:00:00Z" };

		render(<SessionView sessionId="sess-1" />);

		await chooseSessionAction("Switch to terminal UI");
		expect(interfaceTransitionMock.start).not.toHaveBeenCalled();
		fireEvent.click(screen.getByRole("button", { name: new RegExp(`^${buttonName}`) }));

		expect(interfaceTransitionMock.start).toHaveBeenCalledOnce();
		expect(interfaceTransitionMock.start).toHaveBeenCalledWith({ targetMode: "tui", policy, historyPolicy: "strict" });
	});

	it("disables Chat input while an accepted Chat-to-Terminal drain starts, runs, or settles", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const session = workerSession("sess-1");
		session.mode = "chat";
		session.status = "working";
		session.activity = { state: "active", lastActivityAt: "2026-08-06T00:00:00Z" };

		const view = render(<SessionView sessionId="sess-1" />);
		const chatSurface = () => screen.getByTestId("chat-surface");
		expect(chatSurface()).toHaveAttribute("data-new-work-disabled", "false");

		await chooseSessionAction("Switch to terminal UI");
		fireEvent.click(screen.getByRole("button", { name: /^Finish work, then switch/ }));
		expect(interfaceTransitionMock.start).toHaveBeenCalledWith({ targetMode: "tui", policy: "drain", historyPolicy: "strict" });

		interfaceTransitionState.starting = true;
		view.rerender(<SessionView sessionId="sess-1" />);
		expect(chatSurface()).toHaveAttribute("data-new-work-disabled", "true");

		interfaceTransitionState.starting = false;
		interfaceTransitionState.status = {
			supported: true,
			targetMode: "tui",
			transition: {
				id: "switch-chat-to-tui",
				sessionId: "sess-1",
				sourceMode: "chat",
				targetMode: "tui",
				policy: "drain",
				historyPolicy: "strict",
				phase: "draining",
				createdAt: "2026-08-06T00:00:00Z",
				updatedAt: "2026-08-06T00:00:01Z",
			},
		};
		view.rerender(<SessionView sessionId="sess-1" />);
		expect(chatSurface()).toHaveAttribute("data-new-work-disabled", "true");

		interfaceTransitionState.status.transition!.phase = "completed";
		interfaceTransitionState.settling = true;
		view.rerender(<SessionView sessionId="sess-1" />);
		expect(screen.queryByTestId("chat-surface")).not.toBeInTheDocument();
		expect(screen.getByTestId("terminal-center")).toBeInTheDocument();

		interfaceTransitionState.settling = false;
		view.rerender(<SessionView sessionId="sess-1" />);
		expect(chatSurface()).toHaveAttribute("data-new-work-disabled", "false");
	});
});
