import { FakeMux, createFakeMux, createFakeTerminal, session, setup } from "./useTerminalSession.test.setup";
import { act, renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import type { WorkspaceSession } from "../types/workspace";
import { useTerminalSession } from "./useTerminalSession";
import { workspaceQueryKey } from "./useWorkspaceQuery";

describe("useTerminalSession", () => {
	it("opens the pane at the terminal's size and reaches attached on the server ack", () => {
		const { view, muxes } = setup();
		expect(view.result.current.state).toBe("connecting");
		expect(muxes).toHaveLength(1);
		expect(muxes[0].opens).toEqual([["handle-1", 80, 24]]);
		act(() => muxes[0].emitOpened("handle-1"));
		expect(view.result.current.state).toBe("attached");
	});

	it("stays idle when the session has no terminal handle", () => {
		const { view, muxes } = setup({ attachedSession: { ...session, terminalHandleId: undefined } });
		expect(view.result.current.state).toBe("idle");
		expect(muxes).toHaveLength(0);
	});

	it("forwards PTY output, keystrokes, and resizes across the attachment", () => {
		const { terminal, muxes } = setup();
		act(() => muxes[0].emitOpened("handle-1"));
		act(() => muxes[0].emitData("handle-1", "hello"));
		// The first burst is held by the replay gate; it lands once the stream
		// goes quiet (see REPLAY_QUIET_MS).
		act(() => void vi.advanceTimersByTime(60));
		expect(terminal.lines).toContain("hello");
		terminal.typeKeys("ls\r");
		expect(muxes[0].inputs).toEqual([["handle-1", "ls\r"]]);
		terminal.paste("echo pasted\r");
		expect(muxes[0].inputs).toEqual([
			["handle-1", "ls\r"],
			["handle-1", "echo pasted\r"],
		]);
		terminal.emitResize(120, 40);
		expect(muxes[0].resizes).toContainEqual(["handle-1", 120, 40]);
	});

	it("forwards every explicit input source after the attachment opens", () => {
		const { terminal, muxes } = setup();
		act(() => muxes[0].emitOpened("handle-1"));

		terminal.typeKeys("a");
		terminal.paste("paste\r");
		terminal.compose("é");
		terminal.shortcut("\x1b[1;5D");
		terminal.wheel("\x1b[<64;1;1M");

		expect(muxes[0].inputs).toEqual([
			["handle-1", "a"],
			["handle-1", "paste\r"],
			["handle-1", "é"],
			["handle-1", "\x1b[1;5D"],
			["handle-1", "\x1b[<64;1;1M"],
		]);
	});

	it("keeps the attachment live but refuses input while a controller handoff owns it", () => {
		const { view, terminal, muxes } = setup({ inputDisabled: true });
		act(() => muxes[0].emitOpened("handle-1"));

		terminal.typeKeys("must not run\r");
		expect(muxes[0].inputs).toEqual([]);
		expect(view.result.current.state).toBe("attached");

		view.rerender({ daemonReady: true, isVisible: true, inputDisabled: false });
		terminal.typeKeys("safe now\r");
		expect(muxes[0].inputs).toEqual([["handle-1", "safe now\r"]]);
	});

	it("forwards protocol bytes while hidden or while a controller owns typing", () => {
		const { view, terminal, muxes } = setup({ inputDisabled: true, isVisible: false });
		act(() => muxes[0].emitOpened("handle-1"));

		terminal.protocol("\x1b[?997;2n");
		expect(muxes[0].inputs).toEqual([["handle-1", "\x1b[?997;2n"]]);

		view.rerender({ daemonReady: true, isVisible: false, inputDisabled: true });
		terminal.typeKeys("blocked");
		expect(muxes[0].inputs).toEqual([["handle-1", "\x1b[?997;2n"]]);
	});

	it("queues protocol bytes until the mux opens, then flushes them", () => {
		const { terminal, muxes } = setup();

		terminal.protocol("\x1b[?997;1n");
		expect(muxes[0].inputs).toEqual([]);

		act(() => muxes[0].emitOpened("handle-1"));
		expect(muxes[0].inputs).toEqual([["handle-1", "\x1b[?997;1n"]]);
	});

	it("keeps receiving output while hidden without accepting input or resizing the PTY", () => {
		const { view, terminal, muxes } = setup();
		act(() => muxes[0].emitOpened("handle-1"));
		const initialResizes = muxes[0].resizes.length;

		// A visible grid change publishes immediately. Parking then ignores later
		// fits, including ones already measured while the pane was on screen.
		terminal.emitResize(120, 40);
		view.rerender({ daemonReady: true, isVisible: false });
		terminal.typeKeys("hidden input");
		terminal.paste("hidden paste");
		terminal.emitResize(140, 50);
		act(() => muxes[0].emitData("handle-1", "output while hidden"));
		act(() => void vi.advanceTimersByTime(500));

		expect(muxes[0].inputs).toEqual([]);
		// The only frame parking sends gives the grid up; it carries no size.
		expect(muxes[0].resizes.slice(initialResizes)).toEqual([
			["handle-1", 120, 40],
			["handle-1", 0, 0],
		]);
		expect(terminal.lines).toContain("output while hidden");
		expect(muxes).toHaveLength(1);
		expect(muxes[0].closes).toEqual([]);

		// The same attachment becomes interactive again on return.
		view.rerender({ daemonReady: true, isVisible: true });
		terminal.typeKeys("visible\r");
		terminal.emitResize(150, 55);
		expect(muxes[0].inputs).toEqual([["handle-1", "visible\r"]]);
		expect(muxes[0].resizes.slice(initialResizes)).toEqual([
			["handle-1", 120, 40],
			["handle-1", 0, 0],
			["handle-1", 150, 55],
		]);
	});

	// The daemon reads a client without a grid as "not showing this terminal".
	it("gives its grid up when hidden and claims the same grid again when shown", () => {
		const { view, terminal, muxes } = setup();
		act(() => muxes[0].emitOpened("handle-1"));

		view.rerender({ daemonReady: true, isVisible: false });
		view.rerender({ daemonReady: true, isVisible: false, inputDisabled: true });
		expect(muxes[0].resizes).toEqual([["handle-1", 0, 0]]);

		view.rerender({ daemonReady: true, isVisible: true });
		act(() => view.result.current.syncVisibleSize(terminal.cols, terminal.rows));
		act(() => view.result.current.syncVisibleSize(terminal.cols, terminal.rows));
		terminal.emitResize(80, 24);
		expect(muxes[0].resizes).toEqual([
			["handle-1", 0, 0],
			["handle-1", 80, 24],
		]);

		// Rapid switching sends one frame per change and nothing else.
		view.rerender({ daemonReady: true, isVisible: false });
		view.rerender({ daemonReady: true, isVisible: true });
		act(() => view.result.current.syncVisibleSize(terminal.cols, terminal.rows));
		expect(muxes[0].resizes.slice(2)).toEqual([
			["handle-1", 0, 0],
			["handle-1", 80, 24],
		]);
		expect(muxes).toHaveLength(1);
	});

	it("gives its grid up while the window is hidden and claims it again on return", () => {
		const { view, muxes } = setup();
		act(() => muxes[0].emitOpened("handle-1"));
		const visibility = vi.spyOn(document, "visibilityState", "get");
		const setWindowShown = (shown: boolean) => {
			visibility.mockReturnValue(shown ? "visible" : "hidden");
			act(() => void document.dispatchEvent(new Event("visibilitychange")));
		};

		setWindowShown(false);
		setWindowShown(false);
		expect(muxes[0].resizes).toEqual([["handle-1", 0, 0]]);
		setWindowShown(true);
		setWindowShown(true);
		expect(muxes[0].resizes).toEqual([
			["handle-1", 0, 0],
			["handle-1", 80, 24],
		]);

		// A pane parked behind another tab stays parked when the window returns.
		view.rerender({ daemonReady: true, isVisible: false });
		setWindowShown(false);
		setWindowShown(true);
		expect(muxes[0].resizes.slice(2)).toEqual([["handle-1", 0, 0]]);
	});


	it("publishes a locally refitted parked grid when the terminal becomes visible", () => {
		const { view, terminal, muxes } = setup();
		act(() => muxes[0].emitOpened("handle-1"));
		const initialResizes = muxes[0].resizes.length;

		view.rerender({ daemonReady: true, isVisible: false });
		// prepareForActivation refits xterm while resize forwarding is suppressed.
		// Model the resulting live getters without emitting onResize.
		terminal.cols = 132;
		terminal.rows = 47;
		view.rerender({ daemonReady: true, isVisible: true });
		act(() => view.result.current.syncVisibleSize(terminal.cols, terminal.rows));

		expect(muxes[0].resizes.slice(initialResizes)).toEqual([
			["handle-1", 0, 0],
			["handle-1", 132, 47],
		]);
	});

	// A tab opened and immediately covered by the next one attaches before it
	// has measured its slot. Claiming xterm's default grid would start the shell
	// at the wrong width; its first measurement sizes it instead.
	it("claims no size until the terminal has measured its slot", () => {
		const { view, muxes } = setup({ hasMeasuredGrid: false });
		expect(muxes[0].opens).toEqual([["handle-1", 0, 0]]);
		act(() => muxes[0].emitOpened("handle-1"));

		act(() => view.result.current.syncVisibleSize(80, 24));
		expect(muxes[0].resizes).toEqual([["handle-1", 80, 24]]);
	});

	it("publishes each grid in a drag as it happens and does not re-send the settled grid", () => {
		const { terminal, muxes } = setup();
		const initialResizes = muxes[0].resizes.length;
		terminal.emitResize(100, 30);
		terminal.emitResize(110, 34);
		terminal.emitResize(120, 40);
		expect(muxes[0].resizes.slice(initialResizes)).toEqual([
			["handle-1", 100, 30],
			["handle-1", 110, 34],
			["handle-1", 120, 40],
		]);
		terminal.emitResize(120, 40);
		expect(muxes[0].resizes.slice(initialResizes)).toEqual([
			["handle-1", 100, 30],
			["handle-1", 110, 34],
			["handle-1", 120, 40],
		]);
	});

	it("deduplicates the same visible grid across independent synchronization paths", () => {
		const { terminal, muxes } = setup();
		const initialResizes = muxes[0].resizes.length;
		terminal.emitResize(120, 40);
		terminal.emitResize(120, 40);

		expect(muxes[0].resizes.slice(initialResizes)).toEqual([["handle-1", 120, 40]]);
	});

	it("does not forward input until the server opens the current attachment", () => {
		const { terminal, muxes } = setup();
		terminal.typeKeys("too early");
		expect(muxes[0].inputs).toEqual([]);
		act(() => muxes[0].emitOpened("handle-1"));
		terminal.typeKeys("ready\r");
		expect(muxes[0].inputs).toEqual([["handle-1", "ready\r"]]);
	});

	it("forwards each distinct settled grid once", () => {
		const { terminal, muxes } = setup();
		const initialResizes = muxes[0].resizes.length;
		terminal.emitResize(100, 30);
		terminal.emitResize(120, 40);
		expect(muxes[0].resizes.slice(initialResizes)).toEqual([
			["handle-1", 100, 30],
			["handle-1", 120, 40],
		]);
	});

	it("marks exit in the terminal and refetches workspace state instead of writing status", () => {
		const { view, terminal, muxes, invalidateSpy } = setup();
		act(() => muxes[0].emitExit("handle-1"));
		expect(view.result.current.state).toBe("exited");
		expect(terminal.lines.some((line) => line.includes("[process exited]"))).toBe(true);
		expect(muxes[0].disposed).toBe(true);
		expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: workspaceQueryKey });
	});

	it("uses a contextual exit notice for intentionally short-lived terminals", () => {
		const { terminal, muxes } = setup({ exitNotice: "[reviewer terminal finished]" });
		act(() => muxes[0].emitExit("handle-1"));
		expect(terminal.lines).toContain("[reviewer terminal finished]");
		expect(terminal.lines.some((line) => line.includes("[process exited]"))).toBe(false);
	});

	it("reconnects when a merged terminated session is restored with the same terminal handle", () => {
		const muxes: FakeMux[] = [];
		const createMux = () => {
			const fake = createFakeMux();
			muxes.push(fake);
			return fake.mux;
		};
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		const wrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const view = renderHook(
			({ attachedSession }) => useTerminalSession(attachedSession, { daemonReady: true, createMux }),
			{ initialProps: { attachedSession: session }, wrapper },
		);
		const terminal = createFakeTerminal();
		act(() => {
			view.result.current.attach(terminal);
		});
		act(() => muxes[0].emitOpened("handle-1"));
		act(() => muxes[0].emitExit("handle-1"));
		expect(view.result.current.state).toBe("exited");

		view.rerender({
			attachedSession: { ...session, status: "merged", isTerminated: true, updatedAt: "terminated" },
		});
		expect(muxes).toHaveLength(1);

		view.rerender({
			attachedSession: { ...session, status: "merged", isTerminated: false, updatedAt: "restored" },
		});
		expect(view.result.current.state).toBe("connecting");
		expect(muxes).toHaveLength(2);
		expect(muxes[0].disposed).toBe(true);
		expect(muxes[1].opens).toEqual([["handle-1", 80, 24]]);
		act(() => muxes[1].emitOpened("handle-1"));
		expect(view.result.current.state).toBe("attached");
		terminal.typeKeys("echo ok\r");
		expect(muxes[1].inputs).toEqual([["handle-1", "echo ok\r"]]);
	});

	it("reconnects when an exited agent is resumed with the same terminal handle", () => {
		const muxes: FakeMux[] = [];
		const createMux = () => {
			const fake = createFakeMux();
			muxes.push(fake);
			return fake.mux;
		};
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		const wrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const exitedSession: WorkspaceSession = {
			...session,
			status: "exited",
			activity: { state: "exited", lastActivityAt: "exited" },
		};
		const resumedSession: WorkspaceSession = {
			...exitedSession,
			status: "review_pending",
			activity: { state: "idle", lastActivityAt: "resumed" },
		};
		const view = renderHook(
			({ attachedSession }) => useTerminalSession(attachedSession, { daemonReady: true, createMux }),
			{ initialProps: { attachedSession: exitedSession }, wrapper },
		);
		const terminal = createFakeTerminal();
		act(() => {
			view.result.current.attach(terminal);
		});
		act(() => muxes[0].emitOpened("handle-1"));
		act(() => muxes[0].emitExit("handle-1"));
		expect(view.result.current.state).toBe("exited");

		view.rerender({ attachedSession: resumedSession });

		expect(view.result.current.state).toBe("connecting");
		expect(muxes).toHaveLength(2);
		expect(muxes[0].disposed).toBe(true);
		expect(muxes[1].opens).toEqual([["handle-1", 80, 24]]);
	});

	it("does not reconnect a broken live pane on ordinary session updates", () => {
		const muxes: FakeMux[] = [];
		const createMux = () => {
			const fake = createFakeMux();
			muxes.push(fake);
			return fake.mux;
		};
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		const wrapper = ({ children }: { children: ReactNode }) => (
			<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
		);
		const view = renderHook(
			({ attachedSession }) => useTerminalSession(attachedSession, { daemonReady: true, createMux }),
			{ initialProps: { attachedSession: session }, wrapper },
		);
		const terminal = createFakeTerminal();
		act(() => {
			view.result.current.attach(terminal);
		});
		act(() => muxes[0].emitError("handle-1", "no such pane"));
		expect(view.result.current.state).toBe("error");

		view.rerender({ attachedSession: { ...session, status: "idle", updatedAt: "tick-1" } });
		view.rerender({ attachedSession: { ...session, status: "working", updatedAt: "tick-2" } });

		expect(view.result.current.state).toBe("error");
		expect(muxes).toHaveLength(1);
	});

	it("surfaces pane errors and refetches, with no automatic retry", () => {
		const { view, muxes, invalidateSpy } = setup();
		act(() => muxes[0].emitError("handle-1", "no such pane"));
		expect(view.result.current.state).toBe("error");
		expect(view.result.current.error).toBe("no such pane");
		expect(muxes[0].disposed).toBe(true);
		expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: workspaceQueryKey });
		act(() => muxes[0].emitConnection("closed"));
		act(() => void vi.advanceTimersByTime(60_000));
		expect(muxes).toHaveLength(1);
	});

	it("reattaches with a fresh mux after a socket drop", () => {
		const { view, muxes } = setup();
		act(() => muxes[0].emitOpened("handle-1"));
		act(() => muxes[0].emitConnection("closed"));
		expect(view.result.current.state).toBe("reattaching");
		act(() => void vi.advanceTimersByTime(500));
		expect(muxes).toHaveLength(2);
		expect(muxes[0].disposed).toBe(true);
		expect(muxes[1].opens).toEqual([["handle-1", 80, 24]]);
		act(() => muxes[1].emitOpened("handle-1"));
		expect(view.result.current.state).toBe("attached");
	});

	it("ignores stale frames after a reconnect starts", () => {
		const { view, terminal, muxes } = setup();
		act(() => muxes[0].emitConnection("closed"));
		act(() => void vi.advanceTimersByTime(500));
		expect(muxes).toHaveLength(2);
		act(() => muxes[0].emitOpened("handle-1"));
		act(() => muxes[0].emitData("handle-1", "stale"));
		expect(view.result.current.state).toBe("reattaching");
		expect(terminal.lines).not.toContain("stale");
		act(() => muxes[1].emitOpened("handle-1"));
		expect(view.result.current.state).toBe("attached");
	});

	it("hard-reconnects when the server never acknowledges open", () => {
		const { view, muxes } = setup();
		act(() => void vi.advanceTimersByTime(2_999));
		expect(muxes).toHaveLength(1);
		act(() => void vi.advanceTimersByTime(1));
		expect(view.result.current.state).toBe("reattaching");
		expect(muxes[0].disposed).toBe(true);
		act(() => void vi.advanceTimersByTime(500));
		expect(muxes).toHaveLength(2);
		expect(muxes[1].opens).toEqual([["handle-1", 80, 24]]);
		act(() => muxes[1].emitOpened("handle-1"));
		expect(view.result.current.state).toBe("attached");
	});



	it("backs off between failed reconnect attempts", () => {
		const { muxes } = setup();
		act(() => muxes[0].emitConnection("closed"));
		act(() => void vi.advanceTimersByTime(500)); // attempt 1 after 500ms
		expect(muxes).toHaveLength(2);
		act(() => muxes[1].emitConnection("closed"));
		act(() => void vi.advanceTimersByTime(500)); // attempt 2 needs 1000ms
		expect(muxes).toHaveLength(2);
		act(() => void vi.advanceTimersByTime(500));
		expect(muxes).toHaveLength(3);
	});

	it("waits for daemon readiness instead of retrying, then reconnects when it flips", () => {
		const { view, muxes } = setup({ daemonReady: false });
		expect(view.result.current.state).toBe("reattaching");
		act(() => void vi.advanceTimersByTime(60_000));
		expect(muxes).toHaveLength(0); // no initial attach or retries against a dead daemon
		view.rerender({ daemonReady: true, isVisible: true });
		expect(muxes).toHaveLength(1); // connects immediately, without backoff debt
		act(() => muxes[0].emitOpened("handle-1"));
		expect(view.result.current.state).toBe("attached");
	});

	it("detach disposes the mux, stops reattach, and returns to idle", () => {
		const { view, muxes, detach } = setup();
		act(() => detach());
		expect(view.result.current.state).toBe("idle");
		expect(muxes[0].disposed).toBe(true);
		expect(muxes[0].closes).toEqual(["handle-1"]);
		expect(muxes[0].events).toEqual(["close:handle-1", "dispose"]);
		act(() => muxes[0].emitConnection("closed"));
		act(() => void vi.advanceTimersByTime(60_000));
		expect(muxes).toHaveLength(1);
	});

});
