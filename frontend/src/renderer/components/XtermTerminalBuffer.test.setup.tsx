import { state, setNavigatorPlatform } from "./XtermTerminal.test.setup";
import { beforeEach, vi } from "vitest";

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

export function dropTransfer(entry: { isDirectory: boolean }, files: File[]) {
	return { items: [{ webkitGetAsEntry: () => entry }], files, types: ["Files"] };
}
