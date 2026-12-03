import { emitAppShortcut, renderShell, setWorkspaces, shellMocks, workspaces } from "./shell-new-session-shortcut.test.setup";
import { act, fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { useSidebarOrderStore } from "../stores/sidebar-order-store";
import { useUiStore } from "../stores/ui-store";
import type { WorkspaceSummary } from "../types/workspace";

describe("shell application shortcut subscriptions", () => {
	it("opens settings", async () => {
		await renderShell();

		act(() => shellMocks.state.openSettingsListener?.());

		expect(useUiStore.getState().settingsModal).toEqual({ scope: "global" });
		expect(shellMocks.navigate).not.toHaveBeenCalled();
	});

	// Sidebar order for the fixture: sess-3, sess-1 (newest first; terminated
	// sessions are not listed), then proj-2's sess-cross.
	it("moves to the next session in sidebar order, crossing into the next project", async () => {
		shellMocks.state.routeParams = { sessionId: "sess-1" };
		await renderShell();

		act(() => shellMocks.state.nextSessionListener?.());

		expect(shellMocks.navigate).toHaveBeenCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-2", sessionId: "sess-cross" },
		});
	});

	it("moves to the previous session and skips terminated ones", async () => {
		shellMocks.state.routeParams = { sessionId: "sess-1" };
		await renderShell();

		act(() => shellMocks.state.previousSessionListener?.());

		expect(shellMocks.navigate).toHaveBeenCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-1", sessionId: "sess-3" },
		});
	});

	it("wraps to the last session when moving previous from the first", async () => {
		shellMocks.state.routeParams = { sessionId: "sess-3" };
		await renderShell();

		act(() => shellMocks.state.previousSessionListener?.());

		expect(shellMocks.navigate).toHaveBeenCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-2", sessionId: "sess-cross" },
		});
	});

	it("wraps to the first session when moving next from the last", async () => {
		shellMocks.state.routeParams = { sessionId: "sess-cross" };
		await renderShell();

		act(() => shellMocks.state.nextSessionListener?.());

		expect(shellMocks.navigate).toHaveBeenCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-1", sessionId: "sess-3" },
		});
	});

	it("starts at the first session going forward and the last going backward from a project board", async () => {
		shellMocks.state.routeParams = { projectId: "proj-1" };
		await renderShell();

		act(() => shellMocks.state.nextSessionListener?.());
		expect(shellMocks.navigate).toHaveBeenLastCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-1", sessionId: "sess-3" },
		});

		act(() => shellMocks.state.previousSessionListener?.());
		expect(shellMocks.navigate).toHaveBeenLastCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-2", sessionId: "sess-cross" },
		});
	});

	it("follows the project order the user dragged the sidebar into", async () => {
		useSidebarOrderStore.setState({ projectOrder: ["proj-2", "proj-1"] });
		shellMocks.state.routeParams = { sessionId: "sess-cross" };
		await renderShell();

		act(() => shellMocks.state.nextSessionListener?.());

		expect(shellMocks.navigate).toHaveBeenCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-1", sessionId: "sess-3" },
		});
	});

	it("follows the session order the user dragged within a project", async () => {
		useSidebarOrderStore.setState({ sessionOrders: { "proj-1": ["sess-1", "sess-3"] } });
		shellMocks.state.routeParams = { sessionId: "sess-1" };
		await renderShell();

		act(() => shellMocks.state.nextSessionListener?.());

		expect(shellMocks.navigate).toHaveBeenCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-1", sessionId: "sess-3" },
		});
	});

	it("lists pinned sessions first, once", async () => {
		setWorkspaces([
			{
				...workspaces[0],
				sessions: [
					{ id: "sess-1", workspaceId: "proj-1", status: "working" },
					{ id: "sess-3", workspaceId: "proj-1", status: "idle", isPinned: true, pinnedAt: "2026-10-10T00:00:00Z" },
				],
			},
			workspaces[1],
		] as unknown as WorkspaceSummary[]);
		shellMocks.state.routeParams = { sessionId: "sess-3" };
		await renderShell();

		// Pinned sess-3 is first; its project row would list it again at the end.
		emitAppShortcut({ id: "jump-to-session", index: 0 });
		expect(shellMocks.navigate).toHaveBeenLastCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-1", sessionId: "sess-3" },
		});
		emitAppShortcut({ id: "jump-to-session", index: 1 });
		expect(shellMocks.navigate).toHaveBeenLastCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-1", sessionId: "sess-1" },
		});
		emitAppShortcut({ id: "jump-to-session", index: 2 });
		expect(shellMocks.navigate).toHaveBeenLastCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-2", sessionId: "sess-cross" },
		});
	});

	it("jumps to the Nth session in sidebar order and ignores a digit past the end", async () => {
		await renderShell();

		emitAppShortcut({ id: "jump-to-session", index: 1 });
		expect(shellMocks.navigate).toHaveBeenLastCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-1", sessionId: "sess-1" },
		});

		shellMocks.navigate.mockClear();
		emitAppShortcut({ id: "jump-to-session", index: 8 });
		expect(shellMocks.navigate).not.toHaveBeenCalled();
	});

	it("leaves the digits to the command palette while it is open", async () => {
		await renderShell();
		useUiStore.setState({ isCommandPaletteOpen: true });

		emitAppShortcut({ id: "jump-to-session", index: 0 });

		expect(shellMocks.navigate).not.toHaveBeenCalled();
		useUiStore.setState({ isCommandPaletteOpen: false });
	});

	it("jumps between sessions that need attention, skipping the rest", async () => {
		const working = (id: string) => ({ id, workspaceId: "proj-1", status: "working" });
		const needsInput = (id: string) => ({ id, workspaceId: "proj-1", status: "needs_input" });
		setWorkspaces([
			{ ...workspaces[0], sessions: [working("a"), needsInput("b"), working("c"), needsInput("d")] },
			{ ...workspaces[1], sessions: [working("e")] },
		] as unknown as WorkspaceSummary[]);
		shellMocks.state.routeParams = { sessionId: "d" };
		await renderShell();
		const ids = () => shellMocks.navigate.mock.calls.map(([target]) => target.params.sessionId);

		emitAppShortcut({ id: "next-attention-session" });
		emitAppShortcut({ id: "previous-attention-session" });

		// Sidebar order is d, c, b, a (newest first) then e; the only other
		// attention session from d is b, both ways round.
		expect(ids().every((id) => id === "b")).toBe(true);
		expect(ids().length).toBeGreaterThan(0);
	});

	it("says so when nothing needs attention", async () => {
		shellMocks.state.routeParams = { sessionId: "sess-1" };
		await renderShell();

		emitAppShortcut({ id: "next-attention-session" });

		expect(shellMocks.navigate).not.toHaveBeenCalled();
		expect(useUiStore.getState().globalToast?.title).toBe("No other sessions need attention");
	});

	it("goes back and forward through route history", async () => {
		await renderShell();

		emitAppShortcut({ id: "history-back" });
		emitAppShortcut({ id: "history-forward" });

		expect(shellMocks.router.history.back).toHaveBeenCalledTimes(1);
		expect(shellMocks.router.history.forward).toHaveBeenCalledTimes(1);
	});

	it("does not go back past the first route", async () => {
		shellMocks.router.history.canGoBack.mockReturnValue(false);
		await renderShell();

		emitAppShortcut({ id: "history-back" });

		expect(shellMocks.router.history.back).not.toHaveBeenCalled();
	});

	it("toggles the sidebar from the main-process shortcut", async () => {
		useUiStore.setState({ isSidebarOpen: true });
		await renderShell();

		emitAppShortcut({ id: "toggle-sidebar" });
		expect(useUiStore.getState().isSidebarOpen).toBe(false);
		emitAppShortcut({ id: "toggle-sidebar" });
		expect(useUiStore.getState().isSidebarOpen).toBe(true);
	});

	it("moves between standalone sessions without constructing a project route", async () => {
		const standalone = {
			id: "__standalone__",
			name: "Standalone agents",
			kind: "standalone",
			path: "",
			sessions: [
				{ id: "standalone-1", workspaceId: "", status: "working" },
				{ id: "standalone-2", workspaceId: "", status: "idle" },
			],
		} as unknown as WorkspaceSummary;
		shellMocks.state.routeParams = { sessionId: "standalone-1" };
		shellMocks.state.workspaces = [...workspaces, standalone];
		shellMocks.state.workspaceQuery = {
			data: shellMocks.state.workspaces,
			dataUpdatedAt: 0,
			isError: false,
			isSuccess: true,
		};
		await renderShell();

		// The Scratchpad lists newest first (standalone-2, standalone-1).
		act(() => shellMocks.state.previousSessionListener?.());

		expect(shellMocks.navigate).toHaveBeenCalledWith({
			to: "/sessions/$sessionId",
			params: { sessionId: "standalone-2" },
		});
	});

	it("cycles only sessions on the selected remote host when IDs collide", async () => {
		shellMocks.state.routeParams = { hostId: "box-b", sessionId: "sess-1" };
		shellMocks.state.remoteWorkspaces = [
			{ hostId: "box-a", id: "proj-1", sessions: [
				{ id: "sess-1", status: "working" }, { id: "box-a-next", status: "idle" },
			] },
			{ hostId: "box-b", id: "proj-1", sessions: [
				{ id: "sess-1", status: "working" }, { id: "box-b-next", status: "idle" },
			] },
		] as WorkspaceSummary[];
		await renderShell();

		act(() => shellMocks.state.nextSessionListener?.());

		expect(shellMocks.navigate).toHaveBeenCalledWith({
			to: "/host/$hostId/project/$projectId/session/$sessionId",
			params: { hostId: "box-b", projectId: "proj-1", sessionId: "box-b-next" },
		});
	});

	it("cycles remote standalone sessions on their host", async () => {
		shellMocks.state.routeParams = { hostId: "box-b", sessionId: "standalone-1" };
		shellMocks.state.remoteWorkspaces = [{
			hostId: "box-b", id: "__standalone__", sessions: [
				{ id: "standalone-1", status: "working" },
				{ id: "standalone-2", status: "idle" },
			],
		}] as WorkspaceSummary[];
		await renderShell();

		act(() => shellMocks.state.previousSessionListener?.());

		expect(shellMocks.navigate).toHaveBeenCalledWith({
			to: "/host/$hostId/session/$sessionId",
			params: { hostId: "box-b", sessionId: "standalone-2" },
		});
	});
});

describe("shell folder drag-and-drop", () => {
	function fileDragTransfer(options: { fileName?: string; isDirectory: boolean }) {
		const file = new File([], options.fileName ?? "dropped-folder");
		return {
			dropEffect: "none",
			items: [
				{
					getAsFile: () => file,
					kind: "file",
					webkitGetAsEntry: () => ({ isDirectory: options.isDirectory }),
				},
			],
			types: ["Files"],
		};
	}

	it("does not show the overlay for a plain-file drag", async () => {
		await renderShell();

		fireEvent.dragEnter(window, { dataTransfer: fileDragTransfer({ isDirectory: false }) });
		expect(screen.queryByTestId("folder-drop-overlay")).not.toBeInTheDocument();
	});

	it("shows the drop overlay while a folder is dragged over the window, and hides it on leave", async () => {
		await renderShell();

		fireEvent.dragEnter(window, { dataTransfer: fileDragTransfer({ isDirectory: true }) });
		expect(screen.getByTestId("folder-drop-overlay")).toBeInTheDocument();

		fireEvent.dragLeave(window, { dataTransfer: fileDragTransfer({ isDirectory: true }) });
		expect(screen.queryByTestId("folder-drop-overlay")).not.toBeInTheDocument();
	});

	// Regression: dragenter/dragleave fire again for every child-element boundary
	// the pointer crosses while hovering inside the window, not just at the
	// window's own edge. A relatedTarget-blind counter is what keeps the overlay
	// from flickering off mid-drag.
	it("does not flicker the overlay when the pointer crosses a child element", async () => {
		await renderShell();

		fireEvent.dragEnter(window, { dataTransfer: fileDragTransfer({ isDirectory: true }) });
		fireEvent.dragEnter(window, { dataTransfer: fileDragTransfer({ isDirectory: true }) });
		expect(screen.getByTestId("folder-drop-overlay")).toBeInTheDocument();

		fireEvent.dragLeave(window, { dataTransfer: fileDragTransfer({ isDirectory: true }) });
		expect(screen.getByTestId("folder-drop-overlay")).toBeInTheDocument();

		fireEvent.dragLeave(window, { dataTransfer: fileDragTransfer({ isDirectory: true }) });
		expect(screen.queryByTestId("folder-drop-overlay")).not.toBeInTheDocument();
	});

	it("resolves the dropped folder's real path and opens the create-project flow", async () => {
		await renderShell();

		fireEvent.dragEnter(window, { dataTransfer: fileDragTransfer({ isDirectory: true }) });
		fireEvent.drop(window, { dataTransfer: fileDragTransfer({ fileName: "my-project", isDirectory: true }) });

		expect(shellMocks.getPathForFile).toHaveBeenCalledTimes(1);
		expect(screen.queryByTestId("folder-drop-overlay")).not.toBeInTheDocument();
		expect(screen.getByTestId("create-project-flow")).toHaveAttribute("data-path", "/dropped/my-project");
		expect(useUiStore.getState().folderDropRequest).toEqual({ nonce: 1, path: "/dropped/my-project" });
	});

	it("ignores a drop that is not a folder", async () => {
		await renderShell();

		fireEvent.drop(window, { dataTransfer: fileDragTransfer({ isDirectory: false }) });

		expect(shellMocks.getPathForFile).not.toHaveBeenCalled();
		expect(useUiStore.getState().folderDropRequest).toBeNull();
		expect(screen.queryByTestId("create-project-flow")).not.toBeInTheDocument();
	});

	it("re-fires on a repeated drop so a second folder can be added", async () => {
		await renderShell();

		fireEvent.drop(window, { dataTransfer: fileDragTransfer({ fileName: "first", isDirectory: true }) });
		fireEvent.drop(window, { dataTransfer: fileDragTransfer({ fileName: "second", isDirectory: true }) });

		expect(useUiStore.getState().folderDropRequest).toEqual({ nonce: 2, path: "/dropped/second" });
	});

	// Regression: XtermTerminal used to stopPropagation() on a plain (non-folder)
	// file drop, so this drop event never reached the window and dragDepthRef
	// was never reset. The next folder drag then bumped from a stale nonzero
	// depth, missed the === 1 branch, and never showed the overlay. Xterm no
	// longer stops propagation for a non-directory drop, so this event now
	// always reaches the window; this test locks in that the window's own
	// reset logic correctly recovers once it does.
	it("does not suppress the next folder drag's overlay after a plain file drop resets the counter", async () => {
		await renderShell();

		fireEvent.dragEnter(window, { dataTransfer: fileDragTransfer({ isDirectory: false }) });
		fireEvent.drop(window, { dataTransfer: fileDragTransfer({ isDirectory: false }) });
		expect(screen.queryByTestId("folder-drop-overlay")).not.toBeInTheDocument();

		fireEvent.dragEnter(window, { dataTransfer: fileDragTransfer({ isDirectory: true }) });
		expect(screen.getByTestId("folder-drop-overlay")).toBeInTheDocument();
	});
});

describe("shell taskbar-icon folder drop subscription", () => {
	it("opens the create-project flow for a folder dropped on the app's icon/shortcut", async () => {
		await renderShell();
		expect(shellMocks.onOpenFolderPath).toHaveBeenCalledTimes(1);

		const listener = shellMocks.state.openFolderPathListener;
		if (!listener) throw new Error("open-folder-path listener was not registered");
		act(() => listener("/dropped-on-icon/my-project"));

		expect(useUiStore.getState().folderDropRequest).toEqual({ nonce: 1, path: "/dropped-on-icon/my-project" });
		expect(screen.getByTestId("create-project-flow")).toHaveAttribute("data-path", "/dropped-on-icon/my-project");
	});
});
