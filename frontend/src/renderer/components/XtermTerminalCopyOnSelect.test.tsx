import "./XtermTerminalCore.test.setup";
import {
	state,
	setNavigatorPlatform,
} from "./XtermTerminal.test.setup";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { useUiStore } from "../stores/ui-store";
import { XtermTerminal } from "./XtermTerminal";

describe("XtermTerminal", () => {
	it("does not copy terminal selections without an explicit copy action", async () => {
		render(<XtermTerminal theme="dark" />);

		state.lastTerminal!.selection = "selected text";
		state.lastTerminal!.selectionListeners.forEach((listener) => listener());
		await new Promise((resolve) => window.setTimeout(resolve, 0));

		expect(window.tallpine!.clipboard.writeText).not.toHaveBeenCalled();
		expect(screen.queryByRole("status")).not.toBeInTheDocument();
	});

	it("copies the selection to the clipboard when the mouse button is released", async () => {
		const { container } = render(<XtermTerminal theme="dark" />);
		const host = container.querySelector(".terminal-xterm-host")!;
		state.lastTerminal!.selection = "released selection";

		fireEvent.pointerDown(host, { button: 0 });
		fireEvent.pointerUp(document, { button: 0 });

		await waitFor(() => expect(window.tallpine!.clipboard.writeText).toHaveBeenCalledWith("released selection"));
		expect(await screen.findByRole("status")).toHaveTextContent("Copied to clipboard");
	});

	it("does not copy on release when the copy-on-select setting is off", async () => {
		const { container } = render(<XtermTerminal theme="dark" />);
		state.lastTerminal!.selection = "keep out of the clipboard";
		act(() => useUiStore.getState().setTerminalCopyOnSelect(false));

		try {
			fireEvent.pointerDown(container.querySelector(".terminal-xterm-host")!, { button: 0 });
			fireEvent.pointerUp(document, { button: 0 });
			await new Promise((resolve) => window.setTimeout(resolve, 0));

			expect(window.tallpine!.clipboard.writeText).not.toHaveBeenCalled();
			expect(screen.queryByRole("status")).not.toBeInTheDocument();
		} finally {
			act(() => useUiStore.getState().setTerminalCopyOnSelect(true));
		}
	});

	it("ignores releases that did not follow a left-button press inside the terminal", async () => {
		const { container } = render(<XtermTerminal theme="dark" />);
		state.lastTerminal!.selection = "should stay out";
		const host = container.querySelector(".terminal-xterm-host")!;

		fireEvent.pointerUp(document, { button: 0 });
		fireEvent.pointerDown(host, { button: 2 });
		fireEvent.pointerUp(document, { button: 2 });
		fireEvent.pointerDown(host, { button: 2 });
		fireEvent.pointerUp(document, { button: 0 });
		await new Promise((resolve) => window.setTimeout(resolve, 0));

		expect(window.tallpine!.clipboard.writeText).not.toHaveBeenCalled();
	});

	it("copies on the left release even when a right-button release happened mid-drag", async () => {
		const { container } = render(<XtermTerminal theme="dark" />);
		const host = container.querySelector(".terminal-xterm-host")!;
		state.lastTerminal!.selection = "kept armed";

		fireEvent.pointerDown(host, { button: 0 });
		fireEvent.pointerUp(document, { button: 2 });
		fireEvent.pointerUp(document, { button: 0 });

		await waitFor(() => expect(window.tallpine!.clipboard.writeText).toHaveBeenCalledWith("kept armed"));
	});

	it.each([
		["pointercancel", () => fireEvent.pointerCancel(document)],
		["window blur", () => window.dispatchEvent(new Event("blur"))],
	])("disarms the pending selection on %s so a later release does not copy", async (_name, cancel) => {
		const { container } = render(<XtermTerminal theme="dark" />);
		state.lastTerminal!.selection = "stale selection";

		fireEvent.pointerDown(container.querySelector(".terminal-xterm-host")!, { button: 0 });
		cancel();
		fireEvent.pointerUp(document, { button: 0 });
		await new Promise((resolve) => window.setTimeout(resolve, 0));

		expect(window.tallpine!.clipboard.writeText).not.toHaveBeenCalled();
		expect(screen.queryByRole("status")).not.toBeInTheDocument();
	});

	it("joins selected TUI rows that fill the whole grid width when copying", () => {
		render(<XtermTerminal theme="dark" />);
		const terminal = state.lastTerminal!;
		terminal.cols = 5;
		terminal.bufferLines = [
			{ isWrapped: false, translateToString: (t) => (t ? "hello" : "hello") },
			{ isWrapped: false, translateToString: (t) => (t ? "wo" : "wo   ") },
			{ isWrapped: false, translateToString: (t) => (t ? "next" : "next") },
		];
		terminal.selectionRange = { start: { x: 0, y: 0 }, end: { x: 3, y: 2 } };
		terminal.selection = "hello\nwo\nnext";

		terminal.keyHandler!({
			key: "c",
			metaKey: true,
			ctrlKey: false,
			shiftKey: false,
			preventDefault: vi.fn(),
			stopPropagation: vi.fn(),
		} as unknown as KeyboardEvent);

		expect(window.tallpine!.clipboard.writeText).toHaveBeenCalledWith("hellowo\nnext");
	});

	it.each([
		["joins a visibly full row despite stale backing padding", "hello   ", "hello\nwo", "hellowo"],
		["keeps a visibly short row separate despite stale backing text", "hi   stale", "hi\nwo", "hi\nwo"],
	])("%s after a terminal resize", (_name, backingText, selection, expected) => {
		render(<XtermTerminal theme="dark" />);
		const terminal = state.lastTerminal!;
		terminal.cols = 5;
		terminal.bufferLines = [
			{
				isWrapped: false,
				translateToString: (trimRight, startColumn = 0, endColumn = backingText.length) => {
					const text = backingText.slice(startColumn, endColumn);
					return trimRight ? text.trimEnd() : text;
				},
			},
			{ isWrapped: false, translateToString: (trimRight) => (trimRight ? "wo" : "wo   ") },
		];
		terminal.selectionRange = { start: { x: 0, y: 0 }, end: { x: 2, y: 1 } };
		terminal.selection = selection;

		terminal.keyHandler!({
			key: "c",
			metaKey: true,
			ctrlKey: false,
			shiftKey: false,
			altKey: false,
			preventDefault: vi.fn(),
			stopPropagation: vi.fn(),
		} as unknown as KeyboardEvent);

		expect(window.tallpine!.clipboard.writeText).toHaveBeenCalledWith(expected);
	});

	it("joins Windows CRLF rows without changing preserved row breaks", () => {
		setNavigatorPlatform("Win32");
		render(<XtermTerminal theme="dark" />);
		const terminal = state.lastTerminal!;
		terminal.cols = 5;
		terminal.bufferLines = [
			{ isWrapped: false, translateToString: (t) => (t ? "hello" : "hello") },
			{ isWrapped: false, translateToString: (t) => (t ? "wo" : "wo   ") },
			{ isWrapped: false, translateToString: (t) => (t ? "next" : "next") },
		];
		terminal.selectionRange = { start: { x: 0, y: 0 }, end: { x: 3, y: 2 } };
		terminal.selection = "hello\r\nwo\r\nnext";

		terminal.keyHandler!({
			key: "c",
			metaKey: false,
			ctrlKey: true,
			shiftKey: false,
			altKey: false,
			preventDefault: vi.fn(),
			stopPropagation: vi.fn(),
		} as unknown as KeyboardEvent);

		expect(window.tallpine!.clipboard.writeText).toHaveBeenCalledWith("hellowo\r\nnext");
	});
});
