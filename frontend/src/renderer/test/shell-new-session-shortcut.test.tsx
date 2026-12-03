import { emitShortcut, renderShell, shellMocks } from "./shell-new-session-shortcut.test.setup";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { useUiStore } from "../stores/ui-store";

describe("shell new-shell-terminal shortcut subscription", () => {
	function pressNewShellTerminal() {
		const listener = shellMocks.state.newShellTerminalListener;
		if (!listener) throw new Error("new-shell-terminal listener was not registered");
		act(() => listener());
	}

	// Regression: the shell LAYOUT must own this, not the session view. When the
	// session view owned it, the shortcut did nothing outside a session route —
	// nothing was mounted to hear it.
	it("opens a terminal from the dedicated terminals route", async () => {
		shellMocks.state.matchRouteTarget = "/terminals";
		await renderShell();

		pressNewShellTerminal();

		expect(useUiStore.getState().newShellTerminalNonce).toBe(1);
		expect(shellMocks.openShellTerminal).toHaveBeenCalledTimes(1);
	});

	// Regression (#4772): ⌘T on the project board must not yank users into /terminals.
	it("ignores the shortcut on the project board", async () => {
		shellMocks.state.routeParams = { projectId: "proj-1" };
		await renderShell();

		pressNewShellTerminal();

		expect(useUiStore.getState().newShellTerminalNonce).toBe(0);
		expect(shellMocks.openShellTerminal).not.toHaveBeenCalled();
	});

	// Regression: a terminal opened from a session view must carry the session
	// id, not just its owning project's, so the daemon can resolve the
	// session's own worktree instead of the registered project root.
	it("scopes the terminal to the session in scope", async () => {
		shellMocks.state.routeParams = { sessionId: "sess-1" };
		await renderShell();

		pressNewShellTerminal();

		expect(shellMocks.openShellTerminal).toHaveBeenCalledWith(
			expect.objectContaining({ projectId: "proj-1", sessionId: "sess-1" }),
		);
	});


	// Session terminals always belong to the session on screen — there is no
	// longer an "owner" session whose worktree could be borrowed here (#3208).
	it("scopes the terminal to the session on screen, not the route's project alone", async () => {
		shellMocks.state.routeParams = { projectId: "proj-2", sessionId: "sess-cross" };
		await renderShell();

		pressNewShellTerminal();

		expect(shellMocks.openShellTerminal).toHaveBeenCalledWith(
			expect.objectContaining({ projectId: "proj-2", sessionId: "sess-cross" }),
		);
	});

	it("re-fires on a repeat press so a second terminal can be opened", async () => {
		shellMocks.state.routeParams = { sessionId: "sess-1" };
		await renderShell();

		pressNewShellTerminal();
		pressNewShellTerminal();

		expect(useUiStore.getState().newShellTerminalNonce).toBe(2);
		expect(shellMocks.openShellTerminal).toHaveBeenCalledTimes(2);
	});
});

describe("shell keyboard-shortcuts help subscription", () => {
	it("opens the keyboard-shortcuts dialog", async () => {
		await renderShell();

		const listener = shellMocks.state.keyboardShortcutsListener;
		if (!listener) throw new Error("keyboard-shortcuts listener was not registered");
		act(() => listener());

		expect(screen.getByTestId("keyboard-shortcuts")).toBeInTheDocument();
	});
});

describe("shell quit confirm subscription", () => {
	it("shows the quit confirm over the startup loader and resolves it either way", async () => {
		shellMocks.state.daemonStatus = { state: "starting", port: 4777 };
		await renderShell();
		expect(screen.getByTestId("daemon-startup-loader")).toBeInTheDocument();

		const listener = shellMocks.state.quitConfirmListener;
		if (!listener) throw new Error("quit confirm listener was not registered");
		act(() => listener({ keepsRunning: true }));
		fireEvent.click(await screen.findByRole("button", { name: "Cancel" }));
		expect(shellMocks.resolveQuitConfirm).toHaveBeenLastCalledWith(false);
		await waitFor(() => expect(screen.queryByRole("dialog", { name: "Quit Tallpine?" })).not.toBeInTheDocument());

		act(() => listener({ keepsRunning: true }));
		fireEvent.click(await screen.findByRole("button", { name: "Quit" }));
		expect(shellMocks.resolveQuitConfirm).toHaveBeenLastCalledWith(true);
		expect(shellMocks.resolveQuitConfirm).toHaveBeenCalledTimes(2);
		expect(screen.getByTestId("daemon-startup-loader")).toBeInTheDocument();
	});

	it("opens the Quit Tallpine? dialog on request and reports the answer to the main process", async () => {
		await renderShell();

		const listener = shellMocks.state.quitConfirmListener;
		if (!listener) throw new Error("quit confirm listener was not registered");
		act(() => listener({ keepsRunning: true }));
		expect(
			await screen.findByText("Tallpine will keep running in the background. You can reopen it from the menu bar."),
		).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: "Quit" }));
		expect(shellMocks.resolveQuitConfirm).toHaveBeenCalledExactlyOnceWith(true);
		await waitFor(() => expect(screen.queryByRole("dialog", { name: "Quit Tallpine?" })).not.toBeInTheDocument());

		act(() => listener({ keepsRunning: false }));
		expect(await screen.findByText("Are you sure you want to quit Tallpine?")).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
		expect(shellMocks.resolveQuitConfirm).toHaveBeenLastCalledWith(false);
	});
});

describe("shell new-session shortcut subscription", () => {
	it("opens the new-task flow for the route project", async () => {
		shellMocks.state.routeParams = { projectId: "proj-1" };
		await renderShell();

		emitShortcut();

		expect(screen.getByTestId("new-task-flow")).toHaveAttribute("data-project", "proj-1");
		expect(screen.queryByTestId("create-project-flow")).not.toBeInTheDocument();
	});

	it("opens the new-task flow for the project owning the current session", async () => {
		shellMocks.state.routeParams = { sessionId: "sess-1" };
		await renderShell();

		emitShortcut();

		expect(screen.getByTestId("new-task-flow")).toHaveAttribute("data-project", "proj-1");
	});

	it("opens the standalone new-task flow when no project is in scope", async () => {
		await renderShell();

		emitShortcut();

		expect(screen.getByTestId("new-task-flow")).toHaveAttribute("data-project", "__standalone__");
		expect(screen.queryByTestId("create-project-flow")).not.toBeInTheDocument();
	});
});
