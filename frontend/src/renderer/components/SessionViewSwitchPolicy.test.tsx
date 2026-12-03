import {
	interfaceTransitionMock,
	interfaceTransitionState,
	chooseSessionAction,
	routeBlockerState,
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
	vi,
} from "vitest";
import { SessionView } from "./SessionView";
import { setChatDraftBoundary } from "../lib/chat-draft-boundary";
import { chatDraftScopeKey } from "../lib/chat-drafts";
import { useFileAttachments, type FileAttachment } from "../hooks/useFileAttachments";

describe("SessionView", () => {
	beforeEach(() => {
		resetSessionViewState();
	});

	it.each([
		["Terminal UI worker", "sess-1", "tui", "chat", "Switch to chat UI"],
		["Terminal UI orchestrator", "sess-orch", "tui", "chat", "Switch to chat UI"],
	] as const)("switches an idle %s directly with drain", async (_label, sessionId, mode, targetMode, buttonName) => {
		interfaceTransitionState.status = { supported: true, targetMode };
		const session = workerSession(sessionId);
		session.mode = mode;
		session.status = "idle";
		session.activity = { state: "idle", lastActivityAt: "2026-08-06T00:00:00Z" };

		render(<SessionView sessionId={sessionId} />);

		await chooseSessionAction(buttonName);

		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
		expect(interfaceTransitionMock.start).toHaveBeenCalledWith({ targetMode, policy: "drain", historyPolicy: "strict" });
	});















	it.each([
		["worker", "sess-1"],
		["orchestrator", "sess-orch"],
	] as const)("switches an idle Chat %s directly to Terminal UI with drain", async (_label, sessionId) => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const session = workerSession(sessionId);
		session.mode = "chat";
		session.status = "idle";
		session.activity = { state: "idle", lastActivityAt: "2026-08-06T00:00:00Z" };

		render(<SessionView sessionId={sessionId} />);
		fireEvent.click(screen.getByRole("button", { name: "report chat work" }));

		await chooseSessionAction("Switch to terminal UI");

		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
		await waitFor(() =>
			expect(interfaceTransitionMock.start).toHaveBeenCalledWith({
				targetMode: "tui",
				policy: "drain",
				historyPolicy: "strict",
			}),
		);
	});

	it("keeps the policy dialog closed when an idle direct switch fails", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "chat" };
		const session = workerSession("sess-1");
		session.status = "idle";
		session.activity = { state: "idle", lastActivityAt: "2026-08-06T00:00:00Z" };
		interfaceTransitionMock.start.mockRejectedValueOnce(new Error("switch failed"));

		render(<SessionView sessionId="sess-1" />);

		await chooseSessionAction("Switch to chat UI");

		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
	});

	it("shows and dismisses a refused idle switch outside the policy dialog", () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		interfaceTransitionState.startError = "The agent has not exposed a native conversation (NATIVE_SESSION_MISSING)";
		const session = workerSession("sess-1");
		session.mode = "chat";
		session.status = "idle";
		render(<SessionView sessionId="sess-1" />);
		expect(screen.getByRole("alert")).toHaveTextContent("NATIVE_SESSION_MISSING");
		expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: "Dismiss interface switch error" }));
		expect(interfaceTransitionMock.resetStartError).toHaveBeenCalled();
	});

	it("prioritizes a new refusal over an older transition notice until dismissed", () => {
		workerSession("sess-1");
		interfaceTransitionState.status = { supported: true, targetMode: "chat", transition: {
			id: "old-transition", sessionId: "sess-1", sourceMode: "tui", targetMode: "chat", policy: "drain", historyPolicy: "strict", phase: "failed",
			errorDetail: "Previous switch failed", createdAt: "2026-09-05T00:00:00Z", updatedAt: "2026-09-05T00:00:00Z",
		} };
		interfaceTransitionState.startError = "Current request refused";
		const view = render(<SessionView sessionId="sess-1" />);
		expect(screen.getByRole("alert")).toHaveTextContent("Current request refused");
		expect(screen.queryByText("Previous switch failed")).not.toBeInTheDocument();
		interfaceTransitionState.startError = undefined;
		view.rerender(<SessionView sessionId="sess-1" />);
		expect(screen.getByText("Previous switch failed")).toBeInTheDocument();
	});



	it("keeps the policy dialog open when an explicit busy Chat choice fails", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const session = workerSession("sess-1");
		session.mode = "chat";
		session.status = "working";
		session.activity = { state: "active", lastActivityAt: "2026-08-06T00:00:00Z" };
		interfaceTransitionMock.start.mockRejectedValueOnce(new Error("switch failed"));

		render(<SessionView sessionId="sess-1" />);

		await chooseSessionAction("Switch to terminal UI");
		expect(screen.getByRole("dialog", { name: "Switch to Terminal UI?" })).toBeInTheDocument();
		await act(async () => {
			fireEvent.click(screen.getByRole("button", { name: /^Stop now and switch/ }));
		});

		expect(screen.getByRole("dialog", { name: "Switch to Terminal UI?" })).toBeInTheDocument();
		expect(interfaceTransitionMock.start).toHaveBeenCalledWith({ targetMode: "tui", policy: "interrupt", historyPolicy: "strict" });
	});

	it.each([
		["working status", "sess-1", "tui", "chat", "Switch to chat UI", "working", "idle"],
		["needs-input status", "sess-orch", "tui", "chat", "Switch to chat UI", "needs_input", "idle"],
		["blocked activity", "sess-1", "tui", "chat", "Switch to chat UI", "idle", "blocked"],
	] as const)("opens the switch policy dialog for %s", async (_label, sessionId, mode, targetMode, buttonName, status, activityState) => {
		interfaceTransitionState.status = { supported: true, targetMode };
		const session = workerSession(sessionId);
		session.mode = mode;
		session.status = status;
		session.activity = { state: activityState, lastActivityAt: "2026-08-06T00:00:00Z" };

		render(<SessionView sessionId={sessionId} />);

		await chooseSessionAction(buttonName);

		expect(screen.getByRole("dialog")).toBeInTheDocument();
		expect(interfaceTransitionMock.start).not.toHaveBeenCalled();
	});

	it("requires an explicit policy while current Chat work is not yet known", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const session = workerSession("sess-1");
		session.mode = "chat";
		session.status = "idle";
		session.activity = { state: "idle", lastActivityAt: "2026-08-06T00:00:00Z" };

		render(<SessionView sessionId="sess-1" />);
		await chooseSessionAction("Switch to terminal UI");

		expect(screen.getByRole("dialog", { name: "Switch to Terminal UI?" })).toBeInTheDocument();
		expect(interfaceTransitionMock.start).not.toHaveBeenCalled();
	});

	it.each([
		["working status", "sess-1", "working", "idle"],
		["needs-input status", "sess-orch", "needs_input", "idle"],
		["active activity", "sess-1", "idle", "active"],
		["waiting-input activity", "sess-orch", "idle", "waiting_input"],
		["blocked activity", "sess-1", "idle", "blocked"],
	] as const)("asks for policy before a busy Chat session switches for %s", async (_label, sessionId, status, activityState) => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const session = workerSession(sessionId);
		session.mode = "chat";
		session.status = status;
		session.activity = { state: activityState, lastActivityAt: "2026-08-06T00:00:00Z" };

			render(<SessionView sessionId={sessionId} />);

			await chooseSessionAction("Switch to terminal UI");

			expect(screen.getByRole("dialog", { name: "Switch to Terminal UI?" })).toBeInTheDocument();
			expect(interfaceTransitionMock.start).not.toHaveBeenCalled();
		},
	);

	it("blocks route unload while a Chat draft is unsafe and uses explicit discard copy", async () => {
		let finishStaging!: (attachments: FileAttachment[]) => void;
		const staging = renderHook(() =>
			useFileAttachments({
				initialKey: chatDraftScopeKey({
					sessionId: "sess-1",
					incarnation: "2026-08-26T08:00:00.000Z",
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
				new File([new Uint8Array(8).fill(1)], "route-late.txt", { type: "text/plain" }),
			]);
		});
		await waitFor(() => expect(finishStaging).toBeTypeOf("function"));
		setChatDraftBoundary("sess-1", "composer", "persistence-failed");
		render(<SessionView sessionId="sess-1" />);

		expect(routeBlockerState.options).toMatchObject({
			disabled: false,
			enableBeforeUnload: true,
		});
		let blocked!: Promise<boolean>;
		act(() => {
			blocked = Promise.resolve(routeBlockerState.options!.shouldBlockFn());
		});
		const cancelled = await unsafeChatLeaveDialog();
		expect(cancelled).toHaveTextContent("discard the unsaved changes");
		fireEvent.click(within(cancelled).getByRole("button", { name: "Cancel" }));
		expect(await blocked).toBe(true);

		let allowed!: Promise<boolean>;
		act(() => {
			allowed = Promise.resolve(routeBlockerState.options!.shouldBlockFn());
		});
		await confirmUnsafeChatLeave();
		expect(await allowed).toBe(false);
		await waitFor(() => expect(staging.result.current.preparing).toBe(false));
		await act(async () => {
			finishStaging([
				{
					id: "route-discarded-late",
					mimeType: "text/plain",
					bytes: 8,
					name: "route-late.txt",
					stagedPath: ".tallpine/attachments/route-late.txt",
				},
			]);
			await pending;
		});
		expect(staging.result.current.attachments).toEqual([]);
		act(() => setChatDraftBoundary("sess-1", "composer", undefined));
		expect(routeBlockerState.options).toMatchObject({
			disabled: true,
			enableBeforeUnload: false,
		});
	});

	it("publishes the full stable native risk set and clears it only on unmount", async () => {
		const publishRisk = vi.spyOn(window.tallpine!.app, "setChatDraftRisk");
		const view = render(<SessionView sessionId="sess-1" />);
		await waitFor(() => expect(publishRisk).toHaveBeenLastCalledWith([], expect.objectContaining({ stay: "Stay" })));

		act(() => setChatDraftBoundary("sess-1", "composer", "persistence-failed"));
		await waitFor(() =>
			expect(publishRisk).toHaveBeenLastCalledWith(["persistence-failed"], expect.objectContaining({ detail: expect.stringContaining("could not be saved locally") })),
		);
		publishRisk.mockClear();

		act(() =>
			setChatDraftBoundary("sess-1", "composer", [
				"persistence-failed",
				"pending-attachments",
			]),
		);
		await waitFor(() =>
			expect(publishRisk).toHaveBeenCalledWith([
				"persistence-failed",
				"pending-attachments",
			], expect.objectContaining({ detail: expect.stringContaining("Attachments are still being saved") })),
		);
		expect(publishRisk).not.toHaveBeenCalledWith([]);

		view.unmount();
		expect(publishRisk).toHaveBeenLastCalledWith([]);
		publishRisk.mockRestore();
	});

	it("uses an app-rendered confirmation before leaving unsafe Chat for Terminal", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const session = workerSession("sess-1");
		session.mode = "chat";
		setChatDraftBoundary("sess-1", "composer", "pending-attachments");
		const nativeConfirm = vi.spyOn(window, "confirm");
		render(<SessionView sessionId="sess-1" />);

		await chooseSessionAction("Switch to terminal UI");
		await userEvent.click(screen.getByRole("button", { name: /^Stop now and switch/ }));
		expect(interfaceTransitionMock.start).not.toHaveBeenCalled();
		const cancelled = await screen.findByRole("dialog", { name: "Discard unsafe Chat draft state?" });
		expect(cancelled).toHaveTextContent("Attachments are still being saved");
		fireEvent.click(within(cancelled).getByRole("button", { name: "Cancel" }));
		expect(interfaceTransitionMock.start).not.toHaveBeenCalled();

		await userEvent.click(screen.getByRole("button", { name: /^Stop now and switch/ }));
		const confirmed = await screen.findByRole("dialog", { name: "Discard unsafe Chat draft state?" });
		fireEvent.click(within(confirmed).getByRole("button", { name: "Leave chat" }));
		await waitFor(() =>
			expect(interfaceTransitionMock.start).toHaveBeenCalledWith({
				targetMode: "tui",
				policy: "interrupt",
				historyPolicy: "strict",
			}),
		);
		expect(nativeConfirm).not.toHaveBeenCalled();
		setChatDraftBoundary("sess-1", "composer", undefined);
		nativeConfirm.mockRestore();
	});

	it("cancels pending attachments only after the exact interface transition completes", async () => {
		interfaceTransitionState.status = { supported: true, targetMode: "tui" };
		const transition = testInterfaceTransition("discard-after-complete", "requested");
		interfaceTransitionMock.start.mockResolvedValueOnce({ transition });
		const session = workerSession("sess-1");
		session.mode = "chat";
		let finishStaging!: (attachments: FileAttachment[]) => void;
		const staging = renderHook(() =>
			useFileAttachments({
				initialKey: chatDraftScopeKey({
					sessionId: session.id,
					incarnation: "2026-08-26T09:00:00.000Z",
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
				new File([new Uint8Array(8).fill(1)], "discard-late.txt", {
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
		expect(interfaceTransitionMock.start).toHaveBeenCalledWith({
			targetMode: "tui",
			policy: "interrupt",
			historyPolicy: "strict",
		});
		await waitFor(() => expect(interfaceTransitionMock.start).toHaveBeenCalledTimes(1));
		expect(staging.result.current.preparing).toBe(true);
		await act(async () => undefined);

		interfaceTransitionState.status = {
			supported: true,
			targetMode: "tui",
			transition: testInterfaceTransition("older-completed-transition", "completed"),
		};
		view.rerender(<SessionView sessionId={session.id} />);
		expect(staging.result.current.preparing).toBe(true);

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
					id: "discarded-late",
					mimeType: "text/plain",
					bytes: 8,
					name: "discard-late.txt",
					stagedPath: ".tallpine/attachments/discard-late.txt",
				},
			]);
			await pending;
		});
		expect(staging.result.current.attachments).toEqual([]);
		act(() => setChatDraftBoundary(session.id, "composer", undefined));
	});
});
