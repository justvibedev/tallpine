import "./XtermTerminalBuffer.test.setup";
import { state, setNavigatorPlatform } from "./XtermTerminal.test.setup";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { XtermTerminal } from "./XtermTerminal";

describe("XtermTerminal", () => {
	it.each([
		["Linux x86_64", "bc\nhi"],
		["Win32", "bc\r\nhi"],
	])("preserves one row per buffer line for Alt-drag column selections on %s", async (platform, selection) => {
		setNavigatorPlatform(platform);
		const { container } = render(<XtermTerminal theme="dark" />);
		const terminal = state.lastTerminal!;
		terminal.cols = 5;
		terminal.bufferLines = [
			{ isWrapped: false, translateToString: (t) => (t ? "hello" : "hello") },
			{ isWrapped: false, translateToString: (t) => (t ? "thing" : "thing") },
		];
		terminal.selectionRange = { start: { x: 1, y: 0 }, end: { x: 3, y: 1 } };
		terminal.selection = selection;

		const host = container.querySelector(".terminal-xterm-host")!;
		fireEvent.pointerDown(host, { altKey: true, button: 0 });
		fireEvent.pointerUp(document, { altKey: true, button: 0 });

		await waitFor(() => expect(window.tallpine!.clipboard.writeText).toHaveBeenCalledWith(selection));
	});

	it("joins full-width rows of wide characters by cell coverage, not string length", () => {
		render(<XtermTerminal theme="dark" />);
		const terminal = state.lastTerminal!;
		// "你好你" occupies all 6 grid cells (3 wide chars) but is only 3 UTF-16
		// code units long — fullness must not compare string length to cols.
		terminal.cols = 6;
		terminal.bufferLines = [
			{ isWrapped: false, translateToString: (t) => (t ? "你好你" : "你好你") },
			{ isWrapped: false, translateToString: (t) => (t ? "ab" : "ab    ") },
		];
		terminal.selectionRange = { start: { x: 0, y: 0 }, end: { x: 0, y: 1 } };
		terminal.selection = "你好你\nab";

		terminal.keyHandler!({
			key: "c",
			metaKey: true,
			ctrlKey: false,
			shiftKey: false,
			preventDefault: vi.fn(),
			stopPropagation: vi.fn(),
		} as unknown as KeyboardEvent);

		expect(window.tallpine!.clipboard.writeText).toHaveBeenCalledWith("你好你ab");
	});

	it("keeps xterm-wrapped rows merged instead of re-splitting them", () => {
		render(<XtermTerminal theme="dark" />);
		const terminal = state.lastTerminal!;
		terminal.cols = 5;
		terminal.bufferLines = [
			{ isWrapped: false, translateToString: () => "hello" },
			{ isWrapped: true, translateToString: () => "world" },
			{ isWrapped: false, translateToString: () => "tail" },
		];
		terminal.selectionRange = { start: { x: 0, y: 0 }, end: { x: 4, y: 2 } };
		terminal.selection = "helloworld\ntail";

		terminal.keyHandler!({
			key: "c",
			metaKey: true,
			ctrlKey: false,
			shiftKey: false,
			preventDefault: vi.fn(),
			stopPropagation: vi.fn(),
		} as unknown as KeyboardEvent);

		expect(window.tallpine!.clipboard.writeText).toHaveBeenCalledWith("helloworldtail");
	});

	it("shows a copied toast after an explicit copy", async () => {
		render(<XtermTerminal theme="dark" />);
		state.lastTerminal!.selection = "toast selection";
		state.lastTerminal!.keyHandler!({
			key: "c",
			metaKey: true,
			ctrlKey: false,
			shiftKey: false,
			preventDefault: vi.fn(),
			stopPropagation: vi.fn(),
		} as unknown as KeyboardEvent);

		expect(await screen.findByRole("status")).toHaveTextContent("Copied to clipboard");
	});

	it("does not show a copied toast when clipboard write fails", async () => {
		window.tallpine!.clipboard.writeText = vi.fn().mockRejectedValue(new Error("clipboard failed"));
		render(<XtermTerminal theme="dark" />);
		state.lastTerminal!.selection = "failed selection";
		state.lastTerminal!.keyHandler!({
			key: "c",
			metaKey: true,
			ctrlKey: false,
			shiftKey: false,
			preventDefault: vi.fn(),
			stopPropagation: vi.fn(),
		} as unknown as KeyboardEvent);
		await Promise.resolve();

		expect(screen.queryByRole("status")).not.toBeInTheDocument();
	});

	it("hides the copied toast after a short delay", async () => {
		vi.useFakeTimers();
		try {
			render(<XtermTerminal theme="dark" />);
			state.lastTerminal!.selection = "timed selection";
			await act(async () => {
				state.lastTerminal!.keyHandler!({
					key: "c",
					metaKey: true,
					ctrlKey: false,
					shiftKey: false,
					preventDefault: vi.fn(),
					stopPropagation: vi.fn(),
				} as unknown as KeyboardEvent);
				await Promise.resolve();
			});

			expect(screen.getByRole("status")).toHaveTextContent("Copied to clipboard");

			await act(async () => {
				await vi.advanceTimersByTimeAsync(1600);
			});
			expect(screen.queryByRole("status")).not.toBeInTheDocument();
		} finally {
			vi.useRealTimers();
		}
	});

	it("leaves plain Ctrl+C as terminal input on non-Windows even when text is selected", () => {
		render(<XtermTerminal theme="dark" />);
		state.lastTerminal!.selection = "selected text";

		const event = {
			key: "c",
			metaKey: false,
			ctrlKey: true,
			shiftKey: false,
			altKey: false,
			preventDefault: vi.fn(),
			stopPropagation: vi.fn(),
		} as unknown as KeyboardEvent;
		const allowed = state.lastTerminal!.keyHandler!(event);

		expect(allowed).toBe(true);
		expect(event.preventDefault).not.toHaveBeenCalled();
		expect(event.stopPropagation).not.toHaveBeenCalled();
		expect(window.tallpine!.clipboard.writeText).not.toHaveBeenCalled();
	});

	it("copies selected text with plain Ctrl+C on Windows", () => {
		setNavigatorPlatform("Win32");
		render(<XtermTerminal theme="dark" />);
		state.lastTerminal!.selection = "windows copy";

		const event = {
			key: "c",
			metaKey: false,
			ctrlKey: true,
			shiftKey: false,
			altKey: false,
			preventDefault: vi.fn(),
			stopPropagation: vi.fn(),
		} as unknown as KeyboardEvent;
		const allowed = state.lastTerminal!.keyHandler!(event);

		expect(allowed).toBe(false);
		expect(event.preventDefault).toHaveBeenCalled();
		expect(event.stopPropagation).toHaveBeenCalled();
		expect(window.tallpine!.clipboard.writeText).toHaveBeenCalledWith("windows copy");
	});

	it("leaves plain Ctrl+C as terminal input on Windows when nothing is selected", () => {
		setNavigatorPlatform("Win32");
		render(<XtermTerminal theme="dark" />);
		state.lastTerminal!.selection = "";

		const event = {
			key: "c",
			metaKey: false,
			ctrlKey: true,
			shiftKey: false,
			altKey: false,
			preventDefault: vi.fn(),
			stopPropagation: vi.fn(),
		} as unknown as KeyboardEvent;
		const allowed = state.lastTerminal!.keyHandler!(event);

		expect(allowed).toBe(true);
		expect(event.preventDefault).not.toHaveBeenCalled();
		expect(event.stopPropagation).not.toHaveBeenCalled();
		expect(window.tallpine!.clipboard.writeText).not.toHaveBeenCalled();
	});

	it.each(["Linux x86_64", "Win32"])(
		"pastes once from the Electron clipboard on Ctrl+Shift+V for %s",
		async (platform) => {
			setNavigatorPlatform(platform);
			const onInput = vi.fn();
			window.tallpine!.clipboard.readText = vi.fn().mockResolvedValue("hello\nworld");
			const { container } = render(
				<XtermTerminal theme="dark" onReady={(terminal) => terminal.onUserInput(onInput)} />,
			);

			const event = {
				key: "v",
				metaKey: false,
				ctrlKey: true,
				shiftKey: true,
				altKey: false,
				preventDefault: vi.fn(),
				stopPropagation: vi.fn(),
			} as unknown as KeyboardEvent;
			const allowed = state.lastTerminal!.keyHandler!(event);
			const pasteEvent = new Event("paste", { bubbles: true, cancelable: true }) as ClipboardEvent;
			Object.defineProperty(pasteEvent, "clipboardData", {
				value: { getData: vi.fn().mockReturnValue("native paste") },
			});
			container.firstElementChild!.dispatchEvent(pasteEvent);
			await Promise.resolve();

			expect(allowed).toBe(false);
			expect(event.preventDefault).toHaveBeenCalled();
			expect(event.stopPropagation).toHaveBeenCalled();
			expect(window.tallpine!.clipboard.readText).toHaveBeenCalledTimes(1);
			expect(pasteEvent.defaultPrevented).toBe(true);
			expect(onInput).toHaveBeenCalledTimes(1);
			expect(onInput).toHaveBeenCalledWith("hello\rworld", "paste");
		},
	);

	it("supports plain Ctrl+V paste on Windows", async () => {
		setNavigatorPlatform("Win32");
		const onInput = vi.fn();
		window.tallpine!.clipboard.readText = vi.fn().mockResolvedValue("windows paste");
		render(<XtermTerminal theme="dark" onReady={(terminal) => terminal.onUserInput(onInput)} />);

		const event = {
			key: "v",
			metaKey: false,
			ctrlKey: true,
			shiftKey: false,
			altKey: false,
			preventDefault: vi.fn(),
			stopPropagation: vi.fn(),
		} as unknown as KeyboardEvent;
		const allowed = state.lastTerminal!.keyHandler!(event);
		await Promise.resolve();

		expect(allowed).toBe(false);
		expect(event.preventDefault).toHaveBeenCalled();
		expect(event.stopPropagation).toHaveBeenCalled();
		expect(window.tallpine!.clipboard.readText).toHaveBeenCalled();
		expect(onInput).toHaveBeenCalledWith("windows paste", "paste");
	});

	it("suppresses a queued native paste event after a handled paste shortcut", async () => {
		const onInput = vi.fn();
		window.tallpine!.clipboard.readText = vi.fn().mockResolvedValue("shortcut paste");
		const { container } = render(<XtermTerminal theme="dark" onReady={(terminal) => terminal.onUserInput(onInput)} />);

		const event = {
			key: "v",
			metaKey: false,
			ctrlKey: true,
			shiftKey: true,
			altKey: false,
			preventDefault: vi.fn(),
			stopPropagation: vi.fn(),
		} as unknown as KeyboardEvent;
		expect(state.lastTerminal!.keyHandler!(event)).toBe(false);
		await new Promise((resolve) => window.setTimeout(resolve, 0));

		const pasteEvent = new Event("paste", { bubbles: true, cancelable: true }) as ClipboardEvent;
		Object.defineProperty(pasteEvent, "clipboardData", {
			value: { getData: vi.fn().mockReturnValue("native paste") },
		});
		container.firstElementChild!.dispatchEvent(pasteEvent);
		await Promise.resolve();

		expect(pasteEvent.defaultPrevented).toBe(true);
		expect(onInput).toHaveBeenCalledTimes(1);
		expect(onInput).toHaveBeenCalledWith("shortcut paste", "paste");
	});

	it("supports classic Windows terminal copy and paste shortcuts", async () => {
		const onInput = vi.fn();
		window.tallpine!.clipboard.readText = vi.fn().mockResolvedValue("insert paste");
		render(<XtermTerminal theme="dark" onReady={(terminal) => terminal.onUserInput(onInput)} />);
		state.lastTerminal!.selection = "insert copy";

		const copyEvent = {
			key: "Insert",
			metaKey: false,
			ctrlKey: true,
			shiftKey: false,
			altKey: false,
			preventDefault: vi.fn(),
			stopPropagation: vi.fn(),
		} as unknown as KeyboardEvent;
		expect(state.lastTerminal!.keyHandler!(copyEvent)).toBe(false);
		expect(window.tallpine!.clipboard.writeText).toHaveBeenCalledWith("insert copy");

		const pasteEvent = {
			key: "Insert",
			metaKey: false,
			ctrlKey: false,
			shiftKey: true,
			altKey: false,
			preventDefault: vi.fn(),
			stopPropagation: vi.fn(),
		} as unknown as KeyboardEvent;
		expect(state.lastTerminal!.keyHandler!(pasteEvent)).toBe(false);
		await Promise.resolve();

		expect(window.tallpine!.clipboard.readText).toHaveBeenCalled();
		expect(onInput).toHaveBeenCalledWith("insert paste", "paste");
	});
});
