import "./XtermTerminalBuffer.test.setup";
import { state } from "./XtermTerminal.test.setup";
import { act, render, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { TerminalMux } from "../lib/terminal-mux";
import { markTerminalHandleFresh } from "../lib/fresh-terminal-handles";
import { useTerminalSession, type AttachableTerminal } from "../hooks/useTerminalSession";
import { useUiStore } from "../stores/ui-store";
import { XtermTerminal } from "./XtermTerminal";

describe("XtermTerminal", () => {
	it("forwards validated OSC replies for generic terminals without forwarding raw control bytes", () => {
		const onInput = vi.fn();
		render(
			<XtermTerminal
				theme="dark"
				paneScrollsByKeyboard
				onReady={(terminal) => terminal.onUserInput(onInput)}
			/>,
		);

		state.lastTerminal!.dataListeners.forEach((listener) => listener("\x1b[?997;1n"));
		expect(onInput).not.toHaveBeenCalled();
		state.lastTerminal!.dataListeners.forEach((listener) =>
			listener("\x1b]4;196;rgb:ffff/0000/8000\x07"),
		);
		expect(onInput).toHaveBeenCalledWith("\x1b]4;196;rgb:ffff/0000/8000\x07", "protocol");
	});

	it("forwards the cursor-position reply generated for a PTY request", () => {
		const onInput = vi.fn();
		let terminal: AttachableTerminal | undefined;
		render(<XtermTerminal theme="dark" onReady={(ready) => {
			terminal = ready;
			return ready.onUserInput(onInput);
		}} />);

		terminal!.write(new TextEncoder().encode("prompt\x1b"));
		terminal!.write(new TextEncoder().encode("[6n"));

		expect(onInput).toHaveBeenCalledWith("\x1b[7;21R", "protocol");
	});

	it("keeps pending cursor credits when more output is queued before parsing", () => {
		const onInput = vi.fn();
		let terminal: AttachableTerminal | undefined;
		render(<XtermTerminal theme="dark" onReady={(ready) => {
			terminal = ready;
			return ready.onUserInput(onInput);
		}} />);
		vi.spyOn(state.lastTerminal!, "write").mockImplementation(() => {});
		terminal!.write(new TextEncoder().encode("\x1b[6n"));
		terminal!.write(new TextEncoder().encode("tail"));
		state.lastTerminal!.dataListeners.forEach((listener) => listener("\x1b[7;21R"));
		expect(onInput).toHaveBeenCalledWith("\x1b[7;21R", "protocol");
	});

	it("answers Cursor color-scheme output queries", () => {
		const onInput = vi.fn();
		let terminal: AttachableTerminal | undefined;
		render(<XtermTerminal theme="light" supportsCursorColorScheme onReady={(ready) => {
			terminal = ready;
			return ready.onUserInput(onInput);
		}} />);
		onInput.mockClear();
		terminal!.write(new TextEncoder().encode("\x1b[?2031h"));
		expect(onInput).toHaveBeenCalledWith(expect.stringContaining("\x1b[?997;2n"), "protocol");
	});

	it("returns a CPR to a fresh shell PTY through coverInitialReplay", async () => {
		markTerminalHandleFresh("fresh-login");
		let output: (data: Uint8Array) => void = () => {};
		let opened: () => void = () => {};
		const sendInput = vi.fn();
		const mux: TerminalMux = {
			open: vi.fn(), close: vi.fn(), resize: vi.fn(), dispose: vi.fn(), sendInput,
			onData: (_id, listener) => { output = listener; return () => {}; },
			onOpened: (_id, listener) => { opened = listener; return () => {}; },
			onExit: () => () => {}, onError: () => () => {}, onConnectionChange: () => () => {},
		};
		function Shell() {
			const session = useTerminalSession(undefined, { daemonReady: true, coverInitialReplay: true, shellTerminalHandleId: "fresh-login", createMux: () => mux });
			return <XtermTerminal theme="dark" onReady={session.attach} />;
		}
		render(<QueryClientProvider client={new QueryClient()}><Shell /></QueryClientProvider>);
		act(() => {
			opened();
			output(new TextEncoder().encode("prompt\x1b"));
			output(new TextEncoder().encode("[6n"));
		});
		await waitFor(() => expect(sendInput).toHaveBeenCalledWith("fresh-login", "\x1b[7;21R"));
	});

	it("stops treating covered output as live after a fresh handle reconnects", async () => {
		markTerminalHandleFresh("fresh-then-reconnected");
		const outputs: Array<(data: Uint8Array) => void> = [];
		const opened: Array<() => void> = [];
		const connectionChanges: Array<(state: "open" | "closed") => void> = [];
		const sendInputs = [vi.fn(), vi.fn()];
		const createMux = vi.fn((): TerminalMux => {
			const index = outputs.length;
			return {
				open: vi.fn(), close: vi.fn(), resize: vi.fn(), dispose: vi.fn(), sendInput: sendInputs[index],
				onData: (_id, listener) => { outputs[index] = listener; return () => {}; },
				onOpened: (_id, listener) => { opened[index] = listener; return () => {}; },
				onExit: () => () => {}, onError: () => () => {},
				onConnectionChange: (listener) => { connectionChanges[index] = listener; return () => {}; },
			};
		});
		function Shell() {
			const session = useTerminalSession(undefined, { daemonReady: true, coverInitialReplay: true, shellTerminalHandleId: "fresh-then-reconnected", createMux });
			return <XtermTerminal theme="dark" onReady={session.attach} />;
		}
		render(<QueryClientProvider client={new QueryClient()}><Shell /></QueryClientProvider>);
		act(() => {
			opened[0]();
			connectionChanges[0]("closed");
		});
		await waitFor(() => expect(createMux).toHaveBeenCalledTimes(2), { timeout: 2_000 });
		const xtermWrite = vi.spyOn(state.lastTerminal!, "write");
		act(() => {
			opened[1]();
			outputs[1](new TextEncoder().encode("history\x1b[6n"));
		});
		await waitFor(() => expect(xtermWrite).toHaveBeenCalled());
		expect(sendInputs[1]).not.toHaveBeenCalled();
	});

	it.each(["remount", "existing"])("discards historical CPRs on %s pane mount", async (scenario) => {
		const outputs: Array<(data: Uint8Array) => void> = [];
		const opened: Array<() => void> = [];
		const sendInputs = [vi.fn(), vi.fn()];
		const createMux = vi.fn((): TerminalMux => {
			const index = outputs.length;
			return {
				open: vi.fn(), close: vi.fn(), resize: vi.fn(), dispose: vi.fn(), sendInput: sendInputs[index],
				onData: (_id, listener) => { outputs[index] = listener; return () => {}; },
				onOpened: (_id, listener) => { opened[index] = listener; return () => {}; },
				onExit: () => () => {}, onError: () => () => {},
				onConnectionChange: () => () => {},
			};
		});
		function Shell() {
			const session = useTerminalSession(undefined, { daemonReady: true, coverInitialReplay: true, shellTerminalHandleId: "mounted-existing", createMux });
			return <XtermTerminal theme="dark" onReady={session.attach} />;
		}
		if (scenario === "remount") {
			markTerminalHandleFresh("mounted-existing");
			const first = render(<QueryClientProvider client={new QueryClient()}><Shell /></QueryClientProvider>);
			act(() => opened[0]());
			first.unmount();
		}
		render(<QueryClientProvider client={new QueryClient()}><Shell /></QueryClientProvider>);
		const index = outputs.length - 1;
		const xtermWrite = vi.spyOn(state.lastTerminal!, "write");
		act(() => {
			opened[index]();
			outputs[index](new TextEncoder().encode("history\x1b[6n"));
		});
		await waitFor(() => expect(xtermWrite).toHaveBeenCalled());
		expect(sendInputs[index]).not.toHaveBeenCalled();
	});

	it("does not forward colour replies xterm makes while parsing a replayed scrollback", () => {
		const onInput = vi.fn();
		let terminal: AttachableTerminal | undefined;
		render(<XtermTerminal theme="dark" onReady={(handle) => { terminal = handle; handle.onUserInput(onInput); }} />);
		// The replay is still being parsed: its write has not called back yet.
		vi.spyOn(state.lastTerminal!, "write").mockImplementation(() => {});
		terminal!.write(new TextEncoder().encode("old output\x1b]11;?\x07"), undefined, "replay");
		state.lastTerminal!.dataListeners.forEach((listener) => listener("\x1b]11;rgb:f5f5/f5f5/f4f4\x07"));
		expect(onInput).not.toHaveBeenCalled();
	});

	it("does not forward an unsolicited cursor-position-shaped input", () => {
		const onInput = vi.fn();
		render(<XtermTerminal theme="dark" onReady={(terminal) => terminal.onUserInput(onInput)} />);

		state.lastTerminal!.dataListeners.forEach((listener) => listener("\x1b[7;21R"));

		expect(onInput).not.toHaveBeenCalled();
	});

	it("updates protocol handling when a retained terminal becomes a Cursor terminal", () => {
		const onInput = vi.fn();
		const { rerender } = render(
			<XtermTerminal theme="dark" onReady={(terminal) => terminal.onUserInput(onInput)} />,
		);
		onInput.mockClear();
		rerender(
			<XtermTerminal
				theme="dark"
				supportsCursorColorScheme
				onReady={(terminal) => terminal.onUserInput(onInput)}
			/>,
		);
		onInput.mockClear();
		state.lastTerminal!.dataListeners.forEach((listener) =>
			listener("\x1b]11;rgb:f5f5/f5f5/f4f4\x07"),
		);

		expect(onInput).toHaveBeenCalledWith("\x1b]11;rgb:f5f5/f5f5/f4f4\x07", "protocol");
	});

	it("reports live light and dark changes to mode 2031 subscribers", () => {
		const onInput = vi.fn();
		const view = render(
			<XtermTerminal theme="light" onReady={(terminal) => terminal.onUserInput(onInput)} />,
		);
		const setMode = state.lastTerminal!.csiHandlers.find(
			({ id }) => id.prefix === "?" && id.final === "h",
		);
		const resetMode = state.lastTerminal!.csiHandlers.find(
			({ id }) => id.prefix === "?" && id.final === "l",
		);

		expect(setMode?.callback([2031])).toBe(true);
		view.rerender(
			<XtermTerminal theme="dark" onReady={(terminal) => terminal.onUserInput(onInput)} />,
		);
		expect(onInput).toHaveBeenLastCalledWith("\x1b[?997;1n", "protocol");

		view.rerender(
			<XtermTerminal theme="light" onReady={(terminal) => terminal.onUserInput(onInput)} />,
		);
		expect(onInput).toHaveBeenLastCalledWith("\x1b[?997;2n", "protocol");

		expect(resetMode?.callback([2031])).toBe(true);
		onInput.mockClear();
		view.rerender(
			<XtermTerminal theme="dark" onReady={(terminal) => terminal.onUserInput(onInput)} />,
		);
		expect(onInput).not.toHaveBeenCalled();
	});

	it("reports named palette changes to mode 2031 subscribers", () => {
		const onInput = vi.fn();
		useUiStore.setState({ themeStyle: "orchestrate" });

		try {
			render(<XtermTerminal theme="dark" onReady={(terminal) => terminal.onUserInput(onInput)} />);
			const setMode = state.lastTerminal!.csiHandlers.find(
				({ id }) => id.prefix === "?" && id.final === "h",
			);

			expect(setMode?.callback([2031])).toBe(true);
			onInput.mockClear();
			act(() => useUiStore.getState().setThemeStyle("github"));

			expect(onInput).toHaveBeenLastCalledWith("\x1b[?997;1n", "protocol");
		} finally {
			act(() => useUiStore.setState({ themeStyle: "orchestrate" }));
		}
	});

	it("leaves unrelated private modes for xterm to handle", () => {
		render(<XtermTerminal theme="light" />);
		const setMode = state.lastTerminal!.csiHandlers.find(
			({ id }) => id.prefix === "?" && id.final === "h",
		);

		expect(setMode?.callback([25])).toBe(false);
	});

	it("enables color-scheme updates from mixed private mode sets without consuming them", () => {
		const onInput = vi.fn();
		const view = render(
			<XtermTerminal theme="light" onReady={(terminal) => terminal.onUserInput(onInput)} />,
		);
		const setMode = state.lastTerminal!.csiHandlers.find(
			({ id }) => id.prefix === "?" && id.final === "h",
		);

		expect(setMode?.callback([2031, 25])).toBe(false);
		view.rerender(
			<XtermTerminal theme="dark" onReady={(terminal) => terminal.onUserInput(onInput)} />,
		);
		expect(onInput).toHaveBeenLastCalledWith("\x1b[?997;1n", "protocol");
	});

	it("disables color-scheme updates from mixed private mode resets without consuming them", () => {
		const onInput = vi.fn();
		const view = render(
			<XtermTerminal theme="light" onReady={(terminal) => terminal.onUserInput(onInput)} />,
		);
		const setMode = state.lastTerminal!.csiHandlers.find(
			({ id }) => id.prefix === "?" && id.final === "h",
		);
		const resetMode = state.lastTerminal!.csiHandlers.find(
			({ id }) => id.prefix === "?" && id.final === "l",
		);

		expect(setMode?.callback([2031])).toBe(true);
		expect(resetMode?.callback([2031, 25])).toBe(false);
		view.rerender(
			<XtermTerminal theme="dark" onReady={(terminal) => terminal.onUserInput(onInput)} />,
		);
		expect(onInput).not.toHaveBeenCalled();
	});

	it("answers mixed color-scheme capability queries without consuming them", () => {
		const onInput = vi.fn();
		render(<XtermTerminal theme="light" onReady={(terminal) => terminal.onUserInput(onInput)} />);
		const capabilityQuery = state.lastTerminal!.csiHandlers.find(
			({ id }) => id.prefix === "?" && id.intermediates === "$" && id.final === "p",
		);

		expect(capabilityQuery?.callback([2031, 25])).toBe(false);
		expect(onInput).toHaveBeenCalledWith("\x1b[?2031;2$y", "protocol");
	});

	it("answers mixed color-scheme mode queries without consuming them", () => {
		const onInput = vi.fn();
		render(<XtermTerminal theme="light" onReady={(terminal) => terminal.onUserInput(onInput)} />);
		const modeQuery = state.lastTerminal!.csiHandlers.find(
			({ id }) => id.prefix === "?" && id.final === "n",
		);

		expect(modeQuery?.callback([996, 25])).toBe(false);
		expect(onInput).toHaveBeenCalledWith("\x1b[?997;2n", "protocol");
	});

	it("answers color-scheme capability and current-mode queries", () => {
		const onInput = vi.fn();
		render(<XtermTerminal theme="light" onReady={(terminal) => terminal.onUserInput(onInput)} />);
		const capabilityQuery = state.lastTerminal!.csiHandlers.find(
			({ id }) => id.prefix === "?" && id.intermediates === "$" && id.final === "p",
		);
		const modeQuery = state.lastTerminal!.csiHandlers.find(
			({ id }) => id.prefix === "?" && id.final === "n",
		);

		expect(capabilityQuery?.callback([2031])).toBe(true);
		expect(modeQuery?.callback([996])).toBe(true);
		expect(onInput.mock.calls).toEqual([
			["\x1b[?2031;2$y", "protocol"],
			["\x1b[?997;2n", "protocol"],
		]);
	});
});
