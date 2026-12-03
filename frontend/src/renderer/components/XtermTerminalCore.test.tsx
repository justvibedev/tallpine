import { renderScrollableMacTerminal } from "./XtermTerminalCore.test.setup";
import {
	state,
	setNavigatorPlatform,
} from "./XtermTerminal.test.setup";
import { act, render, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { type AttachableTerminal } from "../hooks/useTerminalSession";
import { useUiStore } from "../stores/ui-store";
import { XtermTerminal } from "./XtermTerminal";

describe("XtermTerminal", () => {
	it("reports visible text only after xterm renders nonblank cells", () => {
		const onVisibleContent = vi.fn();
		render(<XtermTerminal onVisibleContent={onVisibleContent} theme="dark" />);
		const terminal = state.lastTerminal!;
		terminal.bufferLines = [{ translateToString: () => "   ", isWrapped: false }];
		act(() => terminal.renderListeners.forEach((listener) => listener()));
		expect(onVisibleContent).not.toHaveBeenCalled();
		terminal.bufferLines = [{ translateToString: () => "Codex", isWrapped: false }];
		act(() => terminal.renderListeners.forEach((listener) => listener()));
		expect(onVisibleContent).toHaveBeenCalledTimes(1);
		act(() => terminal.renderListeners.forEach((listener) => listener()));
		expect(onVisibleContent).toHaveBeenCalledTimes(1);
	});
	// FitAddon proposes its 2-column minimum for a host with no layout box (a
	// tab parked before it was laid out). Adopting it would start the shell at
	// 2 columns.
	it("never adopts a fitted grid from a host with no layout box", async () => {
		state.fit.mockReturnValue({ cols: 2, rows: 5 });
		let terminal!: AttachableTerminal;
		render(<XtermTerminal theme="dark" onReady={(ready) => { terminal = ready; }} />);

		act(() => { window.dispatchEvent(new Event("resize")); });
		await act(async () => { await new Promise((resolve) => setTimeout(resolve, 60)); });

		expect(state.lastTerminal!.resize).not.toHaveBeenCalledWith(2, 5);
		expect(terminal.hasMeasuredGrid).toBe(false);
	});

	it("publishes its first measured grid even when it equals xterm's default", async () => {
		const width = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(800);
		const height = vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(600);
		try {
			let terminal!: AttachableTerminal;
			const onVisibleSize = vi.fn();
			render(<XtermTerminal theme="dark" onVisibleSize={onVisibleSize} onReady={(ready) => { terminal = ready; }} />);
			const { cols, rows } = state.lastTerminal!;
			state.fit.mockReturnValue({ cols, rows });

			await waitFor(() => expect(onVisibleSize).toHaveBeenCalledWith(cols, rows));
			expect(terminal.hasMeasuredGrid).toBe(true);
			expect(state.lastTerminal!.resize).not.toHaveBeenCalled();
		} finally {
			width.mockRestore();
			height.mockRestore();
		}
	});

	it("coalesces live terminal resize observer deliveries into the next frame", () => {
		const callbacks: ResizeObserverCallback[] = [];
		const frames: FrameRequestCallback[] = [];
		const originalResizeObserver = window.ResizeObserver;
		const requestAnimationFrameSpy = vi.spyOn(window, "requestAnimationFrame").mockImplementation((callback) => {
			frames.push(callback);
			return frames.length;
		});
		class CapturingResizeObserver implements ResizeObserver {
			constructor(callback: ResizeObserverCallback) {
				callbacks.push(callback);
			}
			disconnect() {}
			observe() {}
			unobserve() {}
		}
		Object.defineProperty(window, "ResizeObserver", {
			configurable: true,
			writable: true,
			value: CapturingResizeObserver,
		});
		const width = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(800);
		const height = vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(600);
		try {
			render(
				<div data-terminal-live-resize="true">
					<XtermTerminal theme="dark" />
				</div>,
			);
			state.fit.mockClear();
			frames.length = 0;

			act(() => callbacks.at(-1)?.([], {} as ResizeObserver));
			act(() => callbacks.at(-1)?.([], {} as ResizeObserver));

			expect(state.fit).not.toHaveBeenCalled();
			expect(frames).toHaveLength(1);
			act(() => frames.shift()?.(performance.now()));
			expect(state.fit).toHaveBeenCalledTimes(1);
		} finally {
			width.mockRestore();
			height.mockRestore();
			requestAnimationFrameSpy.mockRestore();
			Object.defineProperty(window, "ResizeObserver", {
				configurable: true,
				writable: true,
				value: originalResizeObserver,
			});
		}
	});

	it.each([
		["Linux x86_64", 100],
		["MacIntel", 99],
	])("resizes before paint from the observer box on %s without reading layout", (platform, cols) => {
		setNavigatorPlatform(platform);
		const callbacks: ResizeObserverCallback[] = [];
		const original = window.ResizeObserver;
		class CapturingResizeObserver implements ResizeObserver {
			constructor(callback: ResizeObserverCallback) { callbacks.push(callback); }
			disconnect() {}
			observe() {}
			unobserve() {}
		}
		window.ResizeObserver = CapturingResizeObserver;
		try {
			const { container, rerender } = render(<XtermTerminal theme="dark" />);
			const host = container.querySelector(".terminal-xterm-host")!;
			const terminal = state.lastTerminal!;
			terminal.dimensions = { css: { cell: { width: 8, height: 16 } } };
			const entry = (width: number, height = 640) => [{ target: host, contentRect: { width, height } }] as ResizeObserverEntry[];
			const styleSpy = vi.spyOn(window, "getComputedStyle");
			const rectSpy = vi.spyOn(host, "getBoundingClientRect");
			state.fit.mockClear();
			try {
				act(() => callbacks.at(-1)?.(entry(800.9), {} as ResizeObserver));
				expect(terminal.resize).toHaveBeenLastCalledWith(cols, 40);
				act(() => callbacks.at(-1)?.(entry(801), {} as ResizeObserver));
				act(() => callbacks.at(-1)?.(entry(0, 0), {} as ResizeObserver));
				expect(terminal.resize).toHaveBeenCalledTimes(1);
				expect(state.fit).not.toHaveBeenCalled();
				expect(styleSpy).not.toHaveBeenCalled();
				expect(rectSpy).not.toHaveBeenCalled();
			} finally { styleSpy.mockRestore(); rectSpy.mockRestore(); }
			rerender(<XtermTerminal theme="dark" isVisible={false} />);
			act(() => callbacks.at(-1)?.(entry(1000), {} as ResizeObserver));
			expect(terminal.resize).toHaveBeenCalledTimes(1);
		} finally { window.ResizeObserver = original; }
	});

	it("finishes retained activation when xterm emits no render event", async () => {
		vi.useFakeTimers();
		vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) =>
			window.setTimeout(() => callback(performance.now()), 0),
		);
		vi.stubGlobal("cancelAnimationFrame", (id: number) => window.clearTimeout(id));
		try {
			let terminal: AttachableTerminal | undefined;
			render(<XtermTerminal theme="dark" onReady={(ready) => { terminal = ready; }} />);
			state.lastTerminal!.buffer.active.baseY = 1;
			const preparation = terminal!.prepareForActivation();
			await act(async () => {
				vi.advanceTimersByTime(250);
				vi.runAllTimers();
				await preparation;
			});
			expect(state.lastTerminal!.scrollToBottom).toHaveBeenCalled();
			expect(state.lastTerminal!.refresh).not.toHaveBeenCalled();
		} finally {
			vi.useRealTimers();
			vi.unstubAllGlobals();
		}
	});

	it.each([true, false])("lets xterm drain viewport initialization before disposal (DEV=%s)", (development) => {
		vi.stubEnv("DEV", development);
		vi.useFakeTimers();
		state.queueViewportSyncOnOpen = true;
		try {
			const view = render(<XtermTerminal theme="dark" />);
			const terminal = state.lastTerminal!;
			view.unmount();

			expect(terminal.dispose).not.toHaveBeenCalled();
			expect(state.lifecycle).toEqual([]);
			act(() => vi.runOnlyPendingTimers());
			expect(state.lifecycle).toEqual(["viewport-sync", "dispose"]);
			expect(terminal.dispose).toHaveBeenCalledOnce();
		} finally {
			vi.useRealTimers();
			vi.unstubAllEnvs();
		}
	});

	it("preserves the agent TUI palette without contrast remapping", () => {
		render(<XtermTerminal theme="dark" />);

		expect(state.lastTerminal!.options.drawBoldTextInBrightColors).toBe(true);
		expect(state.lastTerminal!.options.minimumContrastRatio).toBe(1);
	});

	it("updates the live terminal palette when the named color theme changes", () => {
		const style = document.createElement("style");
		style.textContent = `
			:root {
				--color-bg-terminal-opaque: #101317;
				--color-text-terminal: #d7d7d2;
				--color-working: #60a5fa;
			}
		`;
		document.head.appendChild(style);
		delete document.documentElement.dataset.styleTheme;
		useUiStore.setState({ themeStyle: "orchestrate" });

		try {
			render(<XtermTerminal theme="dark" />);
			expect(state.lastTerminal!.options.theme).toMatchObject({ background: "#101317" });

			act(() => useUiStore.getState().setThemeStyle("github"));

			// Named palettes come from the injected theme catalog stylesheet.
			expect(state.lastTerminal!.options.theme).toMatchObject({
				background: "#0d1117",
				cursor: "#4493f8",
				foreground: "#e6edf3",
				red: "#f85149",
			});
		} finally {
			style.remove();
			delete document.documentElement.dataset.styleTheme;
			act(() => useUiStore.setState({ themeStyle: "orchestrate" }));
		}
	});

	it.each(["dark", "light"] as const)("toggles transparency on a retained %s terminal", (theme) => {
		setNavigatorPlatform("MacIntel");
		useUiStore.setState({ windowTranslucency: true, themeStyle: "github" });
		const view = render(<XtermTerminal theme={theme} />);
		const terminal = state.lastTerminal!;
		const background = theme === "dark" ? "#0d1117" : "#ffffff";
		try {
			expect(terminal.options.allowTransparency).toBe(true);
			expect(terminal.options.theme).toMatchObject({
				background: "#00000000",
				black: background,
				cursorAccent: background,
			});

			act(() => useUiStore.getState().setWindowTranslucency(false));
			expect(terminal.options.theme).toMatchObject({ background });
			act(() => useUiStore.getState().setWindowTranslucency(true));
			expect(terminal.options.theme).toMatchObject({ background: "#00000000" });
			act(() => useUiStore.getState().setThemeStyle("orchestrate"));
			expect(terminal.options.theme).toMatchObject({ background: "#00000000" });
			expect(state.lastTerminal).toBe(terminal);
			expect(terminal.dispose).not.toHaveBeenCalled();
			expect(terminal.clear).not.toHaveBeenCalled();
		} finally {
			view.unmount();
			act(() => useUiStore.setState({ windowTranslucency: false, themeStyle: "orchestrate" }));
		}
	});

	it("keeps terminals opaque outside macOS even with a saved transparency preference", () => {
		useUiStore.setState({ windowTranslucency: true, themeStyle: "github" });
		const view = render(<XtermTerminal theme="dark" />);
		try {
			expect(state.lastTerminal!.options.allowTransparency).toBe(false);
			expect(state.lastTerminal!.options.theme).toMatchObject({ background: "#0d1117" });
		} finally {
			view.unmount();
			act(() => useUiStore.setState({ windowTranslucency: false, themeStyle: "orchestrate" }));
		}
	});

	it("uses the terminal foreground for the light-mode block cursor", () => {
		const style = document.createElement("style");
		style.textContent = `
			:root {
				--color-bg-terminal-opaque: #f5f5f4;
				--color-text-terminal: #24292f;
				--color-working: #2563eb;
			}
		`;
		document.head.appendChild(style);
		delete document.documentElement.dataset.styleTheme;
		useUiStore.setState({ themeStyle: "orchestrate" });

		try {
			render(<XtermTerminal theme="light" />);
			expect(state.lastTerminal!.options.theme).toMatchObject({
				background: "#f5f5f4",
				foreground: "#24292f",
				cursor: "#24292f",
				cursorAccent: "#f5f5f4",
			});
		} finally {
			style.remove();
			delete document.documentElement.dataset.styleTheme;
			act(() => useUiStore.setState({ themeStyle: "orchestrate" }));
		}
	});

	it("does not reserve width for the hidden terminal scrollbar outside macOS", () => {
		const { container } = render(<XtermTerminal theme="dark" />);

		expect(state.lastTerminal!.options.scrollbar).toEqual({ showScrollbar: false, width: 7 });
		expect(container.querySelector(".terminal-scrollbar")).toBeNull();
	});

	it("reserves a slim draggable scrollbar gutter on macOS", () => {
		setNavigatorPlatform("MacIntel");
		const { container } = render(<XtermTerminal theme="dark" />);

		expect(state.lastTerminal!.options.scrollbar).toEqual({ showScrollbar: true, width: 7 });
		expect(container.querySelector(".terminal-xterm-host--mac")).not.toBeNull();
		expect(container.querySelector(".terminal-scrollbar")).not.toBeNull();
	});

	it("fades the macOS scrollbar after scrolling goes idle", () => {
		const { scrollbar, scroll, nextFrame } = renderScrollableMacTerminal();

		scroll();
		nextFrame();
		expect(scrollbar.dataset.active).toBe("true");

		act(() => vi.advanceTimersByTime(699));
		expect(scrollbar.dataset.active).toBe("true");
		act(() => vi.advanceTimersByTime(1));
		expect(scrollbar.dataset.active).toBe("false");

		vi.useRealTimers();
	});

	// Streaming output scrolls continuously; the scrollbar stays up until the
	// last scroll goes idle, and per-scroll work stays cheap (one frame, then
	// one pending timer).
	it("keeps the macOS scrollbar up through continuous scrolling with one pending timer", () => {
		const { scrollbar, scroll, nextFrame } = renderScrollableMacTerminal();

		const idleTimers = vi.getTimerCount();
		for (let i = 0; i < 50; i++) scroll();
		expect(vi.getTimerCount()).toBe(idleTimers + 1);
		nextFrame();
		expect(scrollbar.dataset.active).toBe("true");
		for (let i = 0; i < 50; i++) scroll();
		nextFrame();
		expect(vi.getTimerCount()).toBe(idleTimers + 1);
		act(() => vi.advanceTimersByTime(400));
		scroll();
		nextFrame();
		act(() => vi.advanceTimersByTime(400));
		scroll();
		nextFrame();
		act(() => vi.advanceTimersByTime(699));
		expect(scrollbar.dataset.active).toBe("true");
		act(() => vi.advanceTimersByTime(1));
		expect(scrollbar.dataset.active).toBe("false");

		vi.useRealTimers();
	});
});
