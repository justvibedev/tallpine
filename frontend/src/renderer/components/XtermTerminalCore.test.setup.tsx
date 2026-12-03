import {
	state,
	setNavigatorPlatform,
} from "./XtermTerminal.test.setup";
import { act, render } from "@testing-library/react";
import { beforeEach, vi } from "vitest";
import { XtermTerminal } from "./XtermTerminal";

beforeEach(() => {
	state.fit.mockReset();
	state.lifecycle.length = 0;
	state.lastTerminal = null;
	state.linkHandler = null;
	state.queueViewportSyncOnOpen = false;
	state.sessionLinkProvider = null;
	state.searchAddon = null;
	state.mouseMoveListener.mockClear();
	setNavigatorPlatform("Linux x86_64");
	window.tallpine!.clipboard.writeText = vi.fn().mockResolvedValue(undefined);
	window.tallpine!.clipboard.readText = vi.fn().mockResolvedValue("");
	window.tallpine!.terminal.setFocused = vi.fn();
	window.tallpine!.terminal.onFontSizeShortcut = () => () => undefined;
});

export function renderScrollableMacTerminal() {
	setNavigatorPlatform("MacIntel");
	vi.useFakeTimers();
	const { container } = render(<XtermTerminal theme="dark" />);
	const scrollbar = container.querySelector<HTMLElement>(".terminal-scrollbar")!;
	Object.defineProperty(scrollbar, "clientHeight", { configurable: true, value: 400 });
	state.lastTerminal!.buffer.active.baseY = 100;
	// Settle mount-time frames and timers so the test starts idle.
	act(() => vi.runOnlyPendingTimers());
	// The scrollbar follows scrolling once per frame, not once per line feed.
	const scroll = () => act(() => state.lastTerminal!.scrollListeners.forEach((listener) => listener()));
	const nextFrame = () => act(() => vi.advanceTimersToNextFrame());
	return { scrollbar, scroll, nextFrame };
}
