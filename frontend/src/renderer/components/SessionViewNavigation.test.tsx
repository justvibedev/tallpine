import {
	navigateMock,
	openShellTerminalMock,
	artifactFeedbackConsumes,
	chatSurfaceTransitionRenders,
	resumeAgentPostMock,
	workspaces,
	workspaceQueryState,
	shellTerminalsState,
	workerSession,
	inspectorOpen,
	render,
} from "./SessionView.test.setup";
import { resetSessionViewState } from "./SessionView.test.reset";
import { StrictMode } from "react";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import {
	beforeEach,
	describe,
	expect,
	it,
	vi,
} from "vitest";
import { SessionView } from "./SessionView";
import { appShortcutBus } from "../test/app-shortcut-bus";
import { useUiStore } from "../stores/ui-store";


describe("SessionView", () => {
	beforeEach(() => {
		resetSessionViewState();
	});

	it("opens the Artifacts view for an artifact and consumes its feedback request once", async () => {
		render(<SessionView sessionId="sess-1" />);

		fireEvent.click(screen.getByRole("button", { name: "open artifact feedback" }));

		await waitFor(() => expect(artifactFeedbackConsumes).toEqual([1]));
		await waitFor(() => expect(screen.queryByText("feedback request 1")).not.toBeInTheDocument());
		expect(screen.getByText("artifacts view")).toBeInTheDocument();
		expect(screen.getByText("selected report.html")).toBeInTheDocument();
		expect(useUiStore.getState().inspectorSessions["sess-1"]?.view).toBe("artifacts");
		expect(inspectorOpen("sess-1")).toBe(true);

		fireEvent.click(screen.getByRole("tab", { name: "Summary" }));
		expect(screen.queryByText("artifacts view")).not.toBeInTheDocument();
		expect(artifactFeedbackConsumes).toEqual([1]);
	});

	it("resumes only the opened stopped session once, including in StrictMode", async () => {
		for (const session of workspaces[0].sessions) {
			session.status = "exited";
			session.activity = { state: "exited", lastActivityAt: "" };
		}
		const view = render(<StrictMode><SessionView sessionId="sess-1" /></StrictMode>);
		await waitFor(() => expect(resumeAgentPostMock).toHaveBeenCalledTimes(1));
		expect(resumeAgentPostMock).toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/resume-agent", {
			params: { path: { sessionId: "sess-1" } },
		});
		view.rerender(<StrictMode><SessionView sessionId="sess-1" /></StrictMode>);
		await act(async () => {});
		expect(resumeAgentPostMock).toHaveBeenCalledTimes(1);
	});

	it("hides the stopped Chat banner from the first render until automatic resume settles", async () => {
		const session = workerSession("sess-1");
		session.mode = "chat";
		session.status = "exited";
		session.activity = { state: "exited", lastActivityAt: "" };
		let finishResume!: (value: { data: object; error: undefined }) => void;
		resumeAgentPostMock.mockImplementation(() => new Promise((resolve) => { finishResume = resolve; }));
		render(<SessionView sessionId="sess-1" />);
		expect(chatSurfaceTransitionRenders[0]).toBe(true);
		await waitFor(() => expect(resumeAgentPostMock).toHaveBeenCalledTimes(1));
		expect(chatSurfaceTransitionRenders.every(Boolean)).toBe(true);
		await act(async () => {
			session.activity = { state: "idle", lastActivityAt: "" };
			session.status = "working";
			finishResume({ data: {}, error: undefined });
		});
		await waitFor(() => expect(screen.getByTestId("chat-surface")).toHaveAttribute("data-transitioning", "false"));
	});

	it("does not restart an agent that exits while its session is already open", async () => {
		const session = workerSession("sess-1");
		session.activity = { state: "idle", lastActivityAt: "" };
		const view = render(<SessionView sessionId="sess-1" />);
		session.status = "exited";
		session.activity = { state: "exited", lastActivityAt: "" };
		view.rerender(<SessionView sessionId="sess-1" />);
		await act(async () => {});
		expect(resumeAgentPostMock).not.toHaveBeenCalled();
	});

	it("keeps terminated sessions stopped when opened", async () => {
		const session = workerSession("sess-1");
		session.isTerminated = true;
		session.status = "terminated";
		session.activity = { state: "exited", lastActivityAt: "" };
		render(<SessionView sessionId="sess-1" />);
		await act(async () => {});
		expect(resumeAgentPostMock).not.toHaveBeenCalled();
	});

	it("leaves a failed automatic resume stopped for manual retry", async () => {
		const session = workerSession("sess-1");
		session.mode = "chat";
		session.status = "exited";
		session.activity = { state: "exited", lastActivityAt: "" };
		resumeAgentPostMock.mockRejectedValue(new Error("provider unavailable"));
		const view = render(<SessionView sessionId="sess-1" />);
		await waitFor(() => expect(resumeAgentPostMock).toHaveBeenCalledTimes(1));
		await waitFor(() => expect(view.client.isMutating()).toBe(0));
		expect(chatSurfaceTransitionRenders[0]).toBe(true);
		expect(screen.getByTestId("chat-surface")).toHaveAttribute("data-transitioning", "false");
		view.rerender(<SessionView sessionId="sess-1" />);
		await act(async () => {});
		expect(resumeAgentPostMock).toHaveBeenCalledTimes(1);
	});





	it("waits for the direct session lookup after the workspace list has loaded", () => {
		workspaceQueryState.data = [];
		workspaceQueryState.directLoading = true;
		const view = render(<SessionView projectId="proj-1" sessionId="starting-orchestrator" />);
		expect(screen.queryByText(/Session not found/)).not.toBeInTheDocument();
		workspaceQueryState.directLoading = false;
		view.rerender(<SessionView projectId="proj-1" sessionId="starting-orchestrator" />);
		expect(screen.getByText(/Session not found/)).toBeInTheDocument();
	});

	it("does not use another project's cached session as a local route fallback", () => {
		render(<SessionView projectId="proj-1" sessionId="sess-cross-project" />);
		expect(screen.getByText(/Session not found/)).toBeInTheDocument();
		expect(screen.queryByTestId("terminal-center")).not.toBeInTheDocument();
	});
	// Regression: shell terminals are an app-wide list, so without a per-session
	// filter a shell opened in another session would show up as a tab in this
	// session's strip. Only this session's shells (not another session's, and no
	// session-less ones) should reach the terminal pane.
	it("shows only the current session's shell terminals as tabs", () => {
		shellTerminalsState.data = [
			{
				handleId: "sh-a",
				sessionId: "sess-1",
				title: "sess-1-shell",
				workingDir: "/p",
				createdAt: "2026-07-24T00:00:00Z",
			},
			{
				handleId: "sh-b",
				sessionId: "sess-2",
				title: "sess-2-shell",
				workingDir: "/q",
				createdAt: "2026-07-24T00:00:00Z",
			},
			{ handleId: "sh-c", title: "loose-shell", workingDir: "/r", createdAt: "2026-07-24T00:00:00Z" },
		];
		render(<SessionView sessionId="sess-1" />);
		const tabs = screen.getByTestId("shell-tabs");
		expect(tabs).toHaveTextContent("sess-1-shell");
		expect(tabs).not.toHaveTextContent("sess-2-shell");
		expect(tabs).not.toHaveTextContent("loose-shell");
	});

	it("toggles between the session pane and its latest shell terminal from the terminal shortcut", () => {
		shellTerminalsState.data = [
			{ handleId: "sh-a", sessionId: "sess-1", title: "sess-1-shell", workingDir: "/p", createdAt: "2026-07-24T00:00:00Z" },
		];
		render(<SessionView sessionId="sess-1" />);
		expect(useUiStore.getState().visibleTerminalKindBySession["sess-1"]).toBe("worker");

		act(() => appShortcutBus.emit({ id: "toggle-terminal" }));
		expect(useUiStore.getState().visibleTerminalKindBySession["sess-1"]).toBe("shell");
		expect(openShellTerminalMock).not.toHaveBeenCalled();

		act(() => appShortcutBus.emit({ id: "toggle-terminal" }));
		expect(useUiStore.getState().visibleTerminalKindBySession["sess-1"]).toBe("worker");
	});

	it("opens a shell from the terminal shortcut when the session has none", () => {
		shellTerminalsState.data = [];
		render(<SessionView sessionId="sess-1" />);

		act(() => appShortcutBus.emit({ id: "toggle-terminal" }));

		expect(openShellTerminalMock).toHaveBeenCalledWith({ projectId: "proj-1", sessionId: "sess-1" });
	});

	it("opens the model picker from its shortcut, and leaves a disabled picker alone", () => {
		render(<SessionView sessionId="sess-1" />);
		const picker = document.createElement("button");
		picker.dataset.shortcutTarget = "model-picker";
		const onClick = vi.fn();
		picker.addEventListener("keydown", onClick);
		document.body.append(picker);

		act(() => appShortcutBus.emit({ id: "model-picker" }));
		expect(onClick).toHaveBeenCalledTimes(1);

		picker.disabled = true;
		act(() => appShortcutBus.emit({ id: "model-picker" }));
		expect(onClick).toHaveBeenCalledTimes(1);
		picker.remove();
	});

	it("ignores session shortcuts while the global Settings page covers the session", async () => {
		const copy = vi.spyOn(window.tallpine!.editorHandoff, "copyWorkspacePath").mockResolvedValue(undefined);
		act(() => useUiStore.getState().setInspectorOpen("sess-1", false));
		render(<SessionView sessionId="sess-1" />);
		act(() => useUiStore.setState({ settingsModal: { scope: "global", section: "general" } as never }));

		act(() => appShortcutBus.emit({ id: "toggle-inspector" }));
		act(() => appShortcutBus.emit({ id: "copy-session-path" }));

		expect(inspectorOpen("sess-1")).toBe(false);
		expect(copy).not.toHaveBeenCalled();
		act(() => useUiStore.setState({ settingsModal: null }));
	});

	it("opens the Backlog page from the backlog shortcut", () => {
		navigateMock.mockClear();
		render(<SessionView sessionId="sess-1" />);
		act(() => appShortcutBus.emit({ id: "open-backlog-panel" }));
		expect(navigateMock).toHaveBeenCalledWith({ to: "/backlog" });
	});

	it("copies the session path from its shortcut and says so", async () => {
		const copy = vi.spyOn(window.tallpine!.editorHandoff, "copyWorkspacePath").mockResolvedValue(undefined);
		render(<SessionView sessionId="sess-1" />);

		act(() => appShortcutBus.emit({ id: "copy-session-path" }));

		expect(copy).toHaveBeenCalledWith("sess-1");
		await waitFor(() => expect(useUiStore.getState().globalToast?.title).toBe("Session path copied"));
		copy.mockRestore();
	});

	it("reports a failed path copy instead of failing silently", async () => {
		const copy = vi.spyOn(window.tallpine!.editorHandoff, "copyWorkspacePath").mockRejectedValue(new Error("Workspace removed"));
		render(<SessionView sessionId="sess-1" />);

		act(() => appShortcutBus.emit({ id: "copy-session-path" }));

		await waitFor(() => expect(useUiStore.getState().globalToast?.title).toBe("Could not copy session path"));
		expect(useUiStore.getState().globalToast?.body).toBe("Workspace removed");
		copy.mockRestore();
	});

	// The pane shows one terminal at a time, so selecting a shell takes the
	// agent's terminal off screen while the route still points at this session.
	// The notification runtime lives outside this subtree and reads the published
	// kind to decide whether the user can actually see a needs_input prompt.
	it("publishes which terminal the session pane is showing", () => {
		shellTerminalsState.data = [
			{
				handleId: "sh-a",
				sessionId: "sess-1",
				title: "sess-1-shell",
				workingDir: "/p",
				createdAt: "2026-07-24T00:00:00Z",
			},
		];
		const view = render(<SessionView sessionId="sess-1" />);
		expect(useUiStore.getState().visibleTerminalKindBySession["sess-1"]).toBe("worker");

		fireEvent.click(screen.getByRole("button", { name: "select sess-1-shell" }));
		expect(useUiStore.getState().visibleTerminalKindBySession["sess-1"]).toBe("shell");

		fireEvent.click(screen.getByRole("button", { name: "select agent tab" }));
		expect(useUiStore.getState().visibleTerminalKindBySession["sess-1"]).toBe("worker");

		// Leaving the session drops the entry rather than leaving a stale "worker"
		// behind for a pane that is no longer mounted.
		view.unmount();
		expect(useUiStore.getState().visibleTerminalKindBySession["sess-1"]).toBeUndefined();
	});
});
