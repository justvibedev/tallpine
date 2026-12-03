import "./XtermTerminalCore.test.setup";
import { state } from "./XtermTerminal.test.setup";
import { act, render, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { type AttachableTerminal } from "../hooks/useTerminalSession";
import { XtermTerminal } from "./XtermTerminal";

describe("XtermTerminal", () => {
	it("focuses the terminal when human input is requested", async () => {
		const { rerender } = render(<XtermTerminal theme="dark" />);

		rerender(<XtermTerminal focusRequested theme="dark" />);

		await waitFor(() => expect(state.lastTerminal!.focus).toHaveBeenCalled());
	});

	it("defers an already-permitted focus outside the discrete render update", () => {
		vi.useFakeTimers();
		try {
			const { rerender } = render(<XtermTerminal theme="dark" />);
			state.lastTerminal!.focus.mockClear();

			rerender(<XtermTerminal focusRequested theme="dark" />);
			expect(state.lastTerminal!.focus).not.toHaveBeenCalled();

			act(() => vi.runOnlyPendingTimers());
			expect(state.lastTerminal!.focus).toHaveBeenCalledOnce();
		} finally {
			vi.useRealTimers();
		}
	});

	it("does not steal focus from an open dialog or another control", () => {
		const { rerender } = render(<XtermTerminal theme="dark" />);
		const dialog = document.createElement("div");
		dialog.setAttribute("role", "dialog");
		dialog.dataset.state = "open";
		const dialogInput = document.createElement("input");
		dialog.appendChild(dialogInput);
		document.body.appendChild(dialog);
		dialogInput.focus();
		state.lastTerminal!.focus.mockClear();

		rerender(<XtermTerminal focusRequested theme="dark" />);

		expect(state.lastTerminal!.focus).not.toHaveBeenCalled();

		dialog.remove();
		const control = document.createElement("button");
		document.body.appendChild(control);
		control.focus();
		rerender(<XtermTerminal theme="dark" />);
		state.lastTerminal!.focus.mockClear();
		rerender(<XtermTerminal focusRequested theme="dark" />);

		expect(state.lastTerminal!.focus).not.toHaveBeenCalled();
		control.remove();
	});

	it("allows the session navigation button to hand focus to the destination TUI", async () => {
		const { rerender } = render(<XtermTerminal theme="dark" />);
		const sessionButton = document.createElement("button");
		sessionButton.setAttribute("aria-current", "page");
		document.body.appendChild(sessionButton);
		sessionButton.focus();
		state.lastTerminal!.focus.mockClear();

		rerender(<XtermTerminal focusRequested theme="dark" />);

		await waitFor(() => expect(state.lastTerminal!.focus).toHaveBeenCalled());
		sessionButton.remove();
	});

	it("allows a PTY-launching button to hand focus to the opened terminal", async () => {
		const { rerender } = render(<XtermTerminal theme="dark" />);
		const loginButton = document.createElement("button");
		loginButton.dataset.terminalFocusHandoff = "true";
		document.body.appendChild(loginButton);
		loginButton.focus();
		state.lastTerminal!.focus.mockClear();

		rerender(<XtermTerminal focusRequested theme="dark" />);

		await waitFor(() => expect(state.lastTerminal!.focus).toHaveBeenCalled());
		loginButton.remove();
	});

	it("allows an in-pane terminal tab to hand focus to the destination TUI", async () => {
		const { rerender } = render(<XtermTerminal theme="dark" />);
		const topbar = document.createElement("div");
		topbar.dataset.testid = "session-workspace-topbar";
		const tab = document.createElement("button");
		tab.setAttribute("aria-current", "true");
		tab.setAttribute("role", "tab");
		topbar.appendChild(tab);
		document.body.appendChild(topbar);
		tab.focus();
		state.lastTerminal!.focus.mockClear();

		rerender(<XtermTerminal focusRequested theme="dark" />);

		await waitFor(() => expect(state.lastTerminal!.focus).toHaveBeenCalled());
		topbar.remove();
	});

	it("retries terminal focus after a closing dialog releases focus", async () => {
		const frames: FrameRequestCallback[] = [];
		const requestAnimationFrameSpy = vi.spyOn(window, "requestAnimationFrame").mockImplementation((callback) => {
			frames.push(callback);
			return frames.length;
		});
		const { rerender } = render(<XtermTerminal theme="dark" />);
		frames.length = 0;
		const dialog = document.createElement("div");
		dialog.setAttribute("role", "dialog");
		dialog.dataset.state = "open";
		const dialogInput = document.createElement("input");
		dialog.appendChild(dialogInput);
		document.body.appendChild(dialog);
		dialogInput.focus();
		state.lastTerminal!.focus.mockClear();

		rerender(<XtermTerminal focusRequested theme="dark" />);
		dialogInput.blur();
		dialog.remove();
		expect(frames).toHaveLength(1);
		act(() => frames.shift()?.(performance.now()));

		expect(state.lastTerminal!.focus).toHaveBeenCalled();
		requestAnimationFrameSpy.mockRestore();
	});

	it("focuses a retained terminal when it becomes visible", async () => {
		const { rerender } = render(<XtermTerminal focusRequested isVisible={false} theme="dark" />);
		state.lastTerminal!.focus.mockClear();

		rerender(<XtermTerminal focusRequested isVisible theme="dark" />);

		await waitFor(() => expect(state.lastTerminal!.focus).toHaveBeenCalled());
	});

	it("restores focus when the cache requests activation focus", async () => {
		let terminal: AttachableTerminal | undefined;
		render(<XtermTerminal theme="dark" onReady={(ready) => { terminal = ready; }} />);
		state.lastTerminal!.focus.mockClear();

		act(() => terminal!.requestActivationFocus());

		await waitFor(() => expect(state.lastTerminal!.focus).toHaveBeenCalled());
	});

	it("respects an explicit focus opt-out when the cache requests activation focus", () => {
		vi.useFakeTimers();
		try {
			let terminal: AttachableTerminal | undefined;
			render(<XtermTerminal focusRequested={false} theme="dark" onReady={(ready) => { terminal = ready; }} />);
			state.lastTerminal!.focus.mockClear();

			act(() => terminal!.requestActivationFocus());
			act(() => vi.runOnlyPendingTimers());

			expect(state.lastTerminal!.focus).not.toHaveBeenCalled();
		} finally {
			vi.useRealTimers();
		}
	});

	it("rechecks the focus opt-out before a queued activation focus runs", () => {
		vi.useFakeTimers();
		try {
			let terminal: AttachableTerminal | undefined;
			const onReady = (ready: AttachableTerminal) => { terminal = ready; };
			const { rerender } = render(<XtermTerminal focusRequested theme="dark" onReady={onReady} />);
			act(() => vi.runOnlyPendingTimers());
			state.lastTerminal!.focus.mockClear();

			act(() => terminal!.requestActivationFocus());
			rerender(<XtermTerminal focusRequested={false} theme="dark" onReady={onReady} />);
			act(() => vi.runOnlyPendingTimers());

			expect(state.lastTerminal!.focus).not.toHaveBeenCalled();
		} finally {
			vi.useRealTimers();
		}
	});

	it("does not steal focus from a dialog when the cache requests activation focus", () => {
		vi.useFakeTimers();
		try {
			let terminal: AttachableTerminal | undefined;
			render(<XtermTerminal theme="dark" onReady={(ready) => { terminal = ready; }} />);
			state.lastTerminal!.focus.mockClear();
			const dialog = document.createElement("div");
			dialog.setAttribute("role", "dialog");
			dialog.dataset.state = "open";
			const dialogInput = document.createElement("input");
			dialog.appendChild(dialogInput);
			document.body.appendChild(dialog);
			dialogInput.focus();

			act(() => terminal!.requestActivationFocus());
			act(() => vi.runAllTimers());

			expect(state.lastTerminal!.focus).not.toHaveBeenCalled();
			dialog.remove();
		} finally {
			vi.useRealTimers();
		}
	});

	it("allows a tab close button marked as a tab action to hand focus to the terminal", async () => {
		const { rerender } = render(<XtermTerminal theme="dark" />);
		const topbar = document.createElement("div");
		topbar.dataset.testid = "session-workspace-topbar";
		const close = document.createElement("button");
		close.setAttribute("data-terminal-tab-action", "true");
		topbar.appendChild(close);
		document.body.appendChild(topbar);
		close.focus();
		state.lastTerminal!.focus.mockClear();

		rerender(<XtermTerminal focusRequested theme="dark" />);

		await waitFor(() => expect(state.lastTerminal!.focus).toHaveBeenCalled());
		topbar.remove();
	});

	it("does not steal focus from other topbar buttons like the session-actions trigger", async () => {
		const frames: FrameRequestCallback[] = [];
		const requestAnimationFrameSpy = vi.spyOn(window, "requestAnimationFrame").mockImplementation((callback) => {
			frames.push(callback);
			return frames.length;
		});
		try {
			const { rerender } = render(<XtermTerminal theme="dark" />);
			const topbar = document.createElement("div");
			topbar.dataset.testid = "session-workspace-topbar";
			// ⋮ trigger and embedded shell chrome are plain buttons in the
			// topbar with no opt-in marker — they must keep focus.
			const actionsTrigger = document.createElement("button");
			actionsTrigger.setAttribute("data-session-actions-trigger", "");
			topbar.appendChild(actionsTrigger);
			document.body.appendChild(topbar);
			actionsTrigger.focus();
			state.lastTerminal!.focus.mockClear();

			rerender(<XtermTerminal focusRequested theme="dark" />);
			act(() => frames.splice(0).forEach((callback) => callback(performance.now())));

			expect(state.lastTerminal!.focus).not.toHaveBeenCalled();
			topbar.remove();
		} finally {
			requestAnimationFrameSpy.mockRestore();
		}
	});
});
