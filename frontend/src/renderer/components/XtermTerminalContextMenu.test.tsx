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
import { safeTerminalFind } from "./TerminalSearch";
import { XtermTerminal } from "./XtermTerminal";

describe("XtermTerminal", () => {
	it("copies selected terminal text on the terminal copy shortcut", () => {
		render(<XtermTerminal theme="dark" />);
		state.lastTerminal!.selection = "copied selection";

		const event = {
			key: "c",
			metaKey: true,
			ctrlKey: false,
			shiftKey: false,
			preventDefault: vi.fn(),
			stopPropagation: vi.fn(),
		} as unknown as KeyboardEvent;
		const allowed = state.lastTerminal!.keyHandler!(event);

		expect(allowed).toBe(false);
		expect(event.preventDefault).toHaveBeenCalled();
		expect(window.tallpine!.clipboard.writeText).toHaveBeenCalledWith("copied selection");
	});

	it.each([
		["Command", "MacIntel", false, true],
		["Ctrl", "Linux x86_64", true, false],
	])("uses %s plus/minus for terminal font size on %s", (_label, platform, ctrlKey, metaKey) => {
		setNavigatorPlatform(platform);
		const onChangeFontSize = vi.fn();
		render(<XtermTerminal onChangeFontSize={onChangeFontSize} theme="dark" />);

		const increase = {
			altKey: false,
			code: "Equal",
			ctrlKey,
			key: "=",
			metaKey,
			preventDefault: vi.fn(),
			shiftKey: false,
			stopPropagation: vi.fn(),
			type: "keydown",
		} as unknown as KeyboardEvent;
		const decrease = {
			...increase,
			code: "Minus",
			key: "-",
			preventDefault: vi.fn(),
			stopPropagation: vi.fn(),
		} as unknown as KeyboardEvent;
		const otherPlatformModifier = { ...increase, ctrlKey: !ctrlKey, metaKey: !metaKey };

		expect(state.lastTerminal!.keyHandler!(increase)).toBe(false);
		expect(state.lastTerminal!.keyHandler!(decrease)).toBe(false);
		expect(state.lastTerminal!.keyHandler!(otherPlatformModifier)).toBe(true);
		expect(onChangeFontSize).toHaveBeenNthCalledWith(1, 1);
		expect(onChangeFontSize).toHaveBeenNthCalledWith(2, -1);
		expect(increase.preventDefault).toHaveBeenCalledOnce();
		expect(decrease.preventDefault).toHaveBeenCalledOnce();
	});

	it("reports terminal focus and applies main-process font-size shortcuts only there", () => {
		let fontSizeShortcut: ((delta: -1 | 1) => void) | undefined;
		window.tallpine!.terminal.onFontSizeShortcut = (listener) => {
			fontSizeShortcut = listener;
			return () => undefined;
		};
		const onChangeFontSize = vi.fn();
		const { container } = render(<XtermTerminal onChangeFontSize={onChangeFontSize} theme="dark" />);
		const textarea = container.querySelector("textarea")!;

		textarea.focus();
		expect(window.tallpine!.terminal.setFocused).toHaveBeenLastCalledWith(true, true);
		fontSizeShortcut?.(1);
		expect(onChangeFontSize).toHaveBeenCalledWith(1);

		const outside = document.createElement("button");
		document.body.appendChild(outside);
		outside.focus();
		expect(window.tallpine!.terminal.setFocused).toHaveBeenLastCalledWith(false, false);
		fontSizeShortcut?.(-1);
		expect(onChangeFontSize).toHaveBeenCalledTimes(1);
		outside.remove();
	});

	it("reports focus for a terminal that does not resize its font, without claiming the zoom chords", () => {
		const { container } = render(<XtermTerminal theme="dark" />);
		container.querySelector("textarea")!.focus();
		expect(window.tallpine!.terminal.setFocused).toHaveBeenLastCalledWith(true, false);
	});

	it("handles native copy events from inside the terminal", () => {
		const { container } = render(<XtermTerminal theme="dark" />);
		state.lastTerminal!.selection = "native copied selection";
		const setData = vi.fn();
		const event = new Event("copy", { bubbles: true, cancelable: true }) as ClipboardEvent;
		Object.defineProperty(event, "clipboardData", {
			value: { setData },
		});

		container.firstElementChild!.dispatchEvent(event);

		expect(event.defaultPrevented).toBe(true);
		expect(setData).toHaveBeenCalledWith("text/plain", "native copied selection");
		expect(window.tallpine!.clipboard.writeText).toHaveBeenCalledWith("native copied selection");
	});

	it("copies from the focused xterm textarea when the window receives the copy shortcut", () => {
		const { container } = render(<XtermTerminal theme="dark" />);
		state.lastTerminal!.selection = "focused copied selection";
		container.querySelector("textarea")!.focus();

		const event = new KeyboardEvent("keydown", {
			bubbles: true,
			cancelable: true,
			key: "c",
			metaKey: true,
		});
		window.dispatchEvent(event);

		expect(event.defaultPrevented).toBe(true);
		expect(window.tallpine!.clipboard.writeText).toHaveBeenCalledWith("focused copied selection");
	});

	it("opens a themed context menu on right-click and disables Copy without a selection", async () => {
		const { container } = render(<XtermTerminal theme="dark" />);
		const host = container.firstElementChild!;

		expect(fireEvent.contextMenu(host, { clientX: 120, clientY: 88 })).toBe(false);

		expect(await screen.findByText("Paste")).toBeInTheDocument();
		expect(screen.getByText("Copy")).toHaveAttribute("data-disabled");
		const trigger = container.querySelector("button[aria-hidden='true']") as HTMLButtonElement;
		expect(trigger.style.left).toBe("120px");
		expect(trigger.style.top).toBe("88px");
	});

	it("opens terminal search from the context menu with readable light-theme query text", async () => {
		const { container } = render(<XtermTerminal theme="light" />);

		fireEvent.contextMenu(container.firstElementChild!);
		fireEvent.click(await screen.findByText("Search terminal"));

		const input = await screen.findByRole("searchbox", { name: "Search terminal" });
		expect(input).toHaveFocus();
		expect(input).toHaveClass("text-foreground");
		expect(input).not.toHaveClass("text-terminal");
	});

	it.each([
		["Command+F", "MacIntel", false, true],
		["Ctrl+F", "Linux x86_64", true, false],
	])("opens search with %s and consumes the terminal shortcut", async (_label, platform, ctrlKey, metaKey) => {
		setNavigatorPlatform(platform);
		render(<XtermTerminal theme="dark" />);
		const event = {
			altKey: false,
			ctrlKey,
			key: "f",
			metaKey,
			preventDefault: vi.fn(),
			shiftKey: false,
			stopPropagation: vi.fn(),
			type: "keydown",
		} as unknown as KeyboardEvent;

		let allowed = true;
		act(() => {
			allowed = state.lastTerminal!.keyHandler!(event);
		});

		expect(allowed).toBe(false);
		expect(event.preventDefault).toHaveBeenCalledOnce();
		expect(event.stopPropagation).toHaveBeenCalledOnce();
		expect(await screen.findByRole("searchbox", { name: "Search terminal" })).toHaveFocus();
	});

	it("searches incrementally, reports matches, and navigates in both directions", async () => {
		setNavigatorPlatform("MacIntel");
		render(<XtermTerminal theme="dark" />);
		const frames = new Map<number, FrameRequestCallback>();
		let nextFrame = 0;
		const requestAnimationFrameSpy = vi.spyOn(window, "requestAnimationFrame").mockImplementation((callback) => {
			const id = ++nextFrame;
			frames.set(id, callback);
			return id;
		});
		const cancelAnimationFrameSpy = vi.spyOn(window, "cancelAnimationFrame").mockImplementation((id) => {
			frames.delete(id);
		});
		const flushSearchFrame = () => {
			const frame = frames.entries().next().value as [number, FrameRequestCallback] | undefined;
			expect(frame).toBeDefined();
			if (!frame) return;
			frames.delete(frame[0]);
			act(() => frame[1](performance.now()));
		};
		try {
		const shortcut = {
			altKey: false,
			ctrlKey: false,
			key: "f",
			metaKey: true,
			preventDefault: vi.fn(),
			shiftKey: false,
			stopPropagation: vi.fn(),
			type: "keydown",
		} as unknown as KeyboardEvent;
		act(() => state.lastTerminal!.keyHandler!(shortcut));
		const input = await screen.findByRole("searchbox", { name: "Search terminal" });
		state.searchAddon!.findNext.mockClear();

		fireEvent.change(input, { target: { value: "needle" } });
		flushSearchFrame();
		expect(state.searchAddon!.findNext).toHaveBeenLastCalledWith(
			"needle",
			expect.objectContaining({ incremental: true, caseSensitive: false, regex: false }),
		);

		fireEvent.click(screen.getByRole("button", { name: "Match case" }));
		fireEvent.click(screen.getByRole("button", { name: "Use regular expression" }));
		flushSearchFrame();
		expect(state.searchAddon!.findNext).toHaveBeenLastCalledWith(
			"needle",
			expect.objectContaining({ incremental: true, caseSensitive: true, regex: true }),
		);

		act(() =>
			state.searchAddon!.resultListeners.forEach((listener) => listener({ resultCount: 3, resultIndex: 1 })),
		);
		expect(screen.getByText("2/3")).toHaveAccessibleName("Match 2 of 3");

		state.searchAddon!.findNext.mockClear();
		fireEvent.keyDown(input, { key: "Enter" });
		expect(state.searchAddon!.findNext).toHaveBeenCalledWith(
			"needle",
			expect.objectContaining({ incremental: false, caseSensitive: true, regex: true }),
		);
		state.lastTerminal!.selection = "needle";
		state.lastTerminal!.selectionListeners.forEach((listener) => listener());
		await new Promise((resolve) => window.setTimeout(resolve, 0));
		expect(window.tallpine!.clipboard.writeText).not.toHaveBeenCalled();
		expect(screen.queryByRole("status")).not.toBeInTheDocument();

		fireEvent.keyDown(input, { key: "Enter", shiftKey: true });
		expect(state.searchAddon!.findPrevious).toHaveBeenCalledWith(
			"needle",
			expect.objectContaining({ incremental: false, caseSensitive: true, regex: true }),
		);

		state.searchAddon!.findNext.mockClear();
		fireEvent.keyDown(input, { key: "g", metaKey: true });
		expect(state.searchAddon!.findNext).toHaveBeenCalledWith("needle", expect.anything());
		state.searchAddon!.findPrevious.mockClear();
		fireEvent.keyDown(input, { key: "g", metaKey: true, shiftKey: true });
		expect(state.searchAddon!.findPrevious).toHaveBeenCalledWith("needle", expect.anything());
		} finally {
			requestAnimationFrameSpy.mockRestore();
			cancelAnimationFrameSpy.mockRestore();
		}
	});

	it("coalesces rapid terminal-search input into the latest per-frame xterm scan", async () => {
		setNavigatorPlatform("MacIntel");
		render(<XtermTerminal theme="dark" />);
		const frames = new Map<number, FrameRequestCallback>();
		let nextFrame = 0;
		const requestAnimationFrameSpy = vi.spyOn(window, "requestAnimationFrame").mockImplementation((callback) => {
			const id = ++nextFrame;
			frames.set(id, callback);
			return id;
		});
		const cancelAnimationFrameSpy = vi.spyOn(window, "cancelAnimationFrame").mockImplementation((id) => {
			frames.delete(id);
		});
		try {
		act(() =>
			state.lastTerminal!.keyHandler!({
				altKey: false,
				ctrlKey: false,
				key: "f",
				metaKey: true,
				preventDefault: vi.fn(),
				shiftKey: false,
				stopPropagation: vi.fn(),
				type: "keydown",
			} as unknown as KeyboardEvent),
		);
		const input = await screen.findByRole("searchbox", { name: "Search terminal" });
		state.searchAddon!.findNext.mockClear();

		fireEvent.change(input, { target: { value: "n" } });
		fireEvent.change(input, { target: { value: "ne" } });
		fireEvent.change(input, { target: { value: "needle" } });

		expect(frames.size).toBe(1);
		const frame = frames.entries().next().value as [number, FrameRequestCallback];
		frames.delete(frame[0]);
		act(() => frame[1](performance.now()));
		expect(state.searchAddon!.findNext).toHaveBeenCalledTimes(1);
		expect(state.searchAddon!.findNext).toHaveBeenCalledWith(
			"needle",
			expect.objectContaining({ incremental: true }),
		);
		} finally {
			requestAnimationFrameSpy.mockRestore();
			cancelAnimationFrameSpy.mockRestore();
		}
	});

	it("marks an invalid regular expression without calling xterm search", async () => {
		setNavigatorPlatform("MacIntel");
		render(<XtermTerminal theme="dark" />);
		act(() =>
			state.lastTerminal!.keyHandler!({
				altKey: false,
				ctrlKey: false,
				key: "f",
				metaKey: true,
				preventDefault: vi.fn(),
				shiftKey: false,
				stopPropagation: vi.fn(),
				type: "keydown",
			} as unknown as KeyboardEvent),
		);
		const input = await screen.findByRole("searchbox", { name: "Search terminal" });
		fireEvent.click(screen.getByRole("button", { name: "Use regular expression" }));
		state.searchAddon!.findNext.mockClear();

		fireEvent.change(input, { target: { value: "[" } });

		expect(input).toHaveAttribute("aria-invalid", "true");
		expect(screen.getByText("—")).toHaveAccessibleName("Invalid regular expression");
		expect(state.searchAddon!.findNext).not.toHaveBeenCalledWith("[", expect.anything());
	});

	it("clears search highlights and returns focus to xterm on Escape", async () => {
		setNavigatorPlatform("MacIntel");
		render(<XtermTerminal theme="dark" />);
		act(() =>
			state.lastTerminal!.keyHandler!({
				altKey: false,
				ctrlKey: false,
				key: "f",
				metaKey: true,
				preventDefault: vi.fn(),
				shiftKey: false,
				stopPropagation: vi.fn(),
				type: "keydown",
			} as unknown as KeyboardEvent),
		);
		const input = await screen.findByRole("searchbox", { name: "Search terminal" });

		fireEvent.keyDown(input, { key: "Escape" });

		expect(screen.queryByRole("searchbox", { name: "Search terminal" })).not.toBeInTheDocument();
		expect(state.searchAddon!.clearDecorations).toHaveBeenCalled();
		await waitFor(() => expect(state.lastTerminal!.focus).toHaveBeenCalled());
	});

	it("contains xterm's known decoration failure without hiding other search failures", () => {
		expect(
			safeTerminalFind(() => {
				throw new Error("This API only accepts positive integers");
			}, "needle"),
		).toBe(false);
		expect(() =>
			safeTerminalFind(() => {
				throw new Error("unexpected search failure");
			}, "needle"),
		).toThrow("unexpected search failure");
	});

	it("toggles terminal fullscreen from the right-click menu", async () => {
		const onToggleFullscreen = vi.fn();
		const { container, rerender } = render(
			<div className="terminal-pane-frame">
				<XtermTerminal isFullscreen={false} onToggleFullscreen={onToggleFullscreen} theme="dark" />
			</div>,
		);

		fireEvent.contextMenu(container.querySelector(".terminal-pane-frame")!.firstElementChild!);
		fireEvent.click(await screen.findByText("Fullscreen terminal"));
		expect(onToggleFullscreen).toHaveBeenCalledOnce();

		const pane = container.querySelector(".terminal-pane-frame") as HTMLElement;
		Object.defineProperty(document, "fullscreenElement", { configurable: true, value: pane });
		rerender(
			<div className="terminal-pane-frame">
				<XtermTerminal isFullscreen onToggleFullscreen={onToggleFullscreen} theme="dark" />
			</div>,
		);
		fireEvent.contextMenu(pane.firstElementChild!);
		const exitFullscreenItem = await screen.findByText("Exit fullscreen");
		expect(pane.contains(exitFullscreenItem.closest<HTMLElement>("[role='menu']"))).toBe(true);
		Object.defineProperty(document, "fullscreenElement", { configurable: true, value: null });
	});


	it.each([true, false])("preserves newer focus after deferred fullscreen completion when visible=%s", async (isVisible) => {
		let complete!: () => void;
		const onToggleFullscreen = vi.fn(() => new Promise<void>((resolve) => { complete = resolve; }));
		const frames: FrameRequestCallback[] = [];
		const frameSpy = vi.spyOn(window, "requestAnimationFrame").mockImplementation((callback) => {
			frames.push(callback);
			return frames.length;
		});
		const { container, rerender } = render(<XtermTerminal onToggleFullscreen={onToggleFullscreen} theme="dark" />);
		const control = document.createElement("button");
		document.body.appendChild(control);
		try {
			fireEvent.contextMenu(container.firstElementChild!);
			fireEvent.click(await screen.findByText("Fullscreen terminal"));
			rerender(<XtermTerminal isVisible={isVisible} onToggleFullscreen={onToggleFullscreen} theme="dark" />);
			control.focus();
			state.lastTerminal!.focus.mockClear();
			frames.length = 0;
			await act(async () => complete());
			expect(control).toHaveFocus();
			act(() => { while (frames.length) frames.shift()!(performance.now()); });
			expect(control).toHaveFocus();
			expect(state.lastTerminal!.focus).not.toHaveBeenCalled();
		} finally {
			control.remove();
			frameSpy.mockRestore();
		}
	});
	it("returns focus to xterm after entering and exiting fullscreen from the menu", async () => {
		const onToggleFullscreen = vi.fn(async () => undefined);
		const frames: FrameRequestCallback[] = [];
		const requestAnimationFrameSpy = vi.spyOn(window, "requestAnimationFrame").mockImplementation((callback) => {
			frames.push(callback);
			return frames.length;
		});
		const { container, rerender } = render(
			<div className="terminal-pane-frame">
				<XtermTerminal onToggleFullscreen={onToggleFullscreen} theme="dark" />
			</div>,
		);
		const trigger = document.createElement("button");
		document.body.appendChild(trigger);
		state.lastTerminal!.focus.mockClear();
		frames.length = 0;

		try {
			fireEvent.contextMenu(container.querySelector(".terminal-pane-frame")!.firstElementChild!);
			fireEvent.click(await screen.findByText("Fullscreen terminal"));
			await act(async () => undefined);

			expect(onToggleFullscreen).toHaveBeenCalledOnce();
			expect(frames).toHaveLength(1);
			act(() => frames.shift()?.(performance.now()));
			expect(frames).toHaveLength(1);
			act(() => frames.shift()?.(performance.now()));
			expect(state.lastTerminal!.focus).toHaveBeenCalledOnce();

			const pane = container.querySelector(".terminal-pane-frame")!;
			Object.defineProperty(document, "fullscreenElement", { configurable: true, value: pane });
			rerender(
				<div className="terminal-pane-frame">
					<XtermTerminal isFullscreen onToggleFullscreen={onToggleFullscreen} theme="dark" />
				</div>,
			);
			frames.length = 0;
			state.lastTerminal!.focus.mockClear();

			fireEvent.contextMenu(pane.querySelector("div")!);
			fireEvent.click(await screen.findByText("Exit fullscreen"));
			await act(async () => undefined);
			expect(onToggleFullscreen).toHaveBeenCalledTimes(2);
			expect(frames).toHaveLength(1);
			act(() => frames.shift()?.(performance.now()));
			act(() => frames.shift()?.(performance.now()));
			expect(state.lastTerminal!.focus).toHaveBeenCalledOnce();
		} finally {
			Object.defineProperty(document, "fullscreenElement", { configurable: true, value: null });
			requestAnimationFrameSpy.mockRestore();
			trigger.remove();
		}
	});

	it("runs context menu copy and select all against the xterm instance", async () => {
		const { container } = render(<XtermTerminal theme="dark" />);
		const host = container.firstElementChild!;
		state.lastTerminal!.selection = "menu copy";

		fireEvent.contextMenu(host);
		fireEvent.click(await screen.findByText("Copy"));
		await waitFor(() => expect(window.tallpine!.clipboard.writeText).toHaveBeenCalledWith("menu copy"));
		expect(state.lastTerminal!.focus).toHaveBeenCalled();

		fireEvent.contextMenu(host);
		fireEvent.click(await screen.findByText("Select All"));
		expect(state.lastTerminal!.selectAll).toHaveBeenCalled();
	});

	it("pastes from the context menu through the terminal paste path", async () => {
		const onInput = vi.fn();
		window.tallpine!.clipboard.readText = vi.fn().mockResolvedValue("menu\npaste");
		const { container } = render(<XtermTerminal theme="dark" onReady={(terminal) => terminal.onUserInput(onInput)} />);

		fireEvent.contextMenu(container.firstElementChild!);
		fireEvent.click(await screen.findByText("Paste"));

		await waitFor(() => expect(onInput).toHaveBeenCalledWith("menu\rpaste", "paste"));
		expect(window.tallpine!.clipboard.readText).toHaveBeenCalledTimes(1);
	});

	it("honors bracketed paste mode from the context menu", async () => {
		const onInput = vi.fn();
		window.tallpine!.clipboard.readText = vi.fn().mockResolvedValue("bracketed\npaste");
		const { container } = render(<XtermTerminal theme="dark" onReady={(terminal) => terminal.onUserInput(onInput)} />);
		state.lastTerminal!.modes.bracketedPasteMode = true;

		fireEvent.contextMenu(container.firstElementChild!);
		fireEvent.click(await screen.findByText("Paste"));

		await waitFor(() => expect(onInput).toHaveBeenCalledWith("\x1b[200~bracketed\rpaste\x1b[201~", "paste"));
	});
});
