import { setup } from "./useTerminalSession.test.setup";
import { act } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { markTerminalHandleFresh } from "../lib/fresh-terminal-handles";

describe("useTerminalSession", () => {
	// Initial-replay gate (issue #3160). The pane must appear already drawn at
	// the tail; writing the burst frame-by-frame paints every intermediate
	// scroll position on the way down.
	describe("initial replay gate", () => {
		it("never reveals before xterm finishes parsing the buffered replay", () => {
			const { view, terminal, muxes } = setup();
			terminal.autoCompleteWrites = false;
			act(() => muxes[0].emitOpened("handle-1"));
			act(() => muxes[0].emitData("handle-1", "large replay"));
			act(() => void vi.advanceTimersByTime(60 + 750));
			expect(view.result.current.replaySettled).toBe(false);
			expect(terminal.latestOutputRequests).toBe(0);
			act(() => terminal.completeWrites());
			expect(view.result.current.replaySettled).toBe(true);
			expect(terminal.latestOutputRequests).toBe(1);
		});

		it("streams reviewer-style attachments without the replay gate", () => {
			const { view, terminal, muxes } = setup({ coverInitialReplay: false });
			expect(view.result.current.replaySettled).toBe(true);
			act(() => muxes[0].emitData("handle-1", "review output"));
			expect(terminal.lines).toEqual(["review output"]);
			expect(view.result.current.replaySettled).toBe(true);
		});

		it("streams a freshly created terminal's first output without the replay gate", () => {
			// A shell this renderer just created has no history: its first bytes
			// are the prompt, which should appear as soon as it arrives.
			markTerminalHandleFresh("handle-1");
			const { view, terminal, muxes } = setup();
			expect(view.result.current.replaySettled).toBe(true);
			act(() => muxes[0].emitOpened("handle-1"));
			act(() => muxes[0].emitData("handle-1", "user@host ~ % "));
			expect(terminal.lines).toEqual(["user@host ~ % "]);
			expect(view.result.current.replaySettled).toBe(true);
		});


		it("keeps the parsed replay covered through a quiet tail, then reveals at latest", () => {
			const { view, terminal, muxes } = setup();
			expect(view.result.current.replaySettled).toBe(false);

			act(() => muxes[0].emitOpened("handle-1"));
			act(() => muxes[0].emitData("handle-1", "line one\r\n"));
			act(() => void vi.advanceTimersByTime(30));
			act(() => muxes[0].emitData("handle-1", "line two\r\n"));
			act(() => void vi.advanceTimersByTime(30));
			act(() => muxes[0].emitData("handle-1", "line three\r\n"));

			// Still buffered: each frame restarted the quiet window.
			expect(terminal.lines).toEqual([]);
			expect(view.result.current.replaySettled).toBe(false);

			act(() => void vi.advanceTimersByTime(60));
			expect(terminal.lines).toEqual(["line one\r\nline two\r\nline three\r\n"]);
			expect(view.result.current.replaySettled).toBe(false);
			expect(terminal.latestOutputRequests).toBe(0);

			act(() => void vi.advanceTimersByTime(180));
			expect(view.result.current.replaySettled).toBe(true);
			expect(terminal.latestOutputRequests).toBe(1);
		});

		it("restarts the hidden-tail window when a late replay frame arrives", () => {
			const { view, terminal, muxes } = setup();
			act(() => muxes[0].emitOpened("handle-1"));
			act(() => muxes[0].emitData("handle-1", "initial replay"));
			act(() => void vi.advanceTimersByTime(60)); // coalesced write lands

			act(() => void vi.advanceTimersByTime(170));
			act(() => muxes[0].emitData("handle-1", " late tail"));
			act(() => void vi.advanceTimersByTime(10)); // original tail deadline
			expect(view.result.current.replaySettled).toBe(false);
			expect(terminal.lines).toEqual(["initial replay", " late tail"]);

			act(() => void vi.advanceTimersByTime(170));
			expect(view.result.current.replaySettled).toBe(true);
			expect(terminal.latestOutputRequests).toBe(1);
		});

		it("streams live output straight through once the gate has closed", () => {
			const { terminal, muxes } = setup();
			act(() => muxes[0].emitOpened("handle-1"));
			act(() => muxes[0].emitData("handle-1", "replay"));
			act(() => void vi.advanceTimersByTime(60 + 180));

			act(() => muxes[0].emitData("handle-1", "live-1"));
			expect(terminal.lines).toEqual(["replay", "live-1"]);
			act(() => muxes[0].emitData("handle-1", "live-2"));
			expect(terminal.lines).toEqual(["replay", "live-1", "live-2"]);
		});

		// A burst arrives as many messages; output that lands while xterm is still
		// parsing the previous write goes in as one batch, in order, instead of a
		// write (and parse/render cycle) per message.
		it("joins live output that arrives while a write is being parsed", () => {
			const { terminal, muxes } = setup({ coverInitialReplay: false });
			terminal.autoCompleteWrites = false;
			act(() => muxes[0].emitData("handle-1", "a"));
			act(() => muxes[0].emitData("handle-1", "b"));
			act(() => muxes[0].emitData("handle-1", "c"));
			expect(terminal.lines).toEqual(["a"]);

			act(() => terminal.completeWrites());
			expect(terminal.lines).toEqual(["a", "bc"]);
			act(() => muxes[0].emitData("handle-1", "d"));
			expect(terminal.lines).toEqual(["a", "bc"]);
			act(() => terminal.completeWrites());
			expect(terminal.lines).toEqual(["a", "bc", "d"]);
		});

		it("hands held live output to xterm when the attachment is torn down", () => {
			const { terminal, muxes, detach } = setup({ coverInitialReplay: false });
			terminal.autoCompleteWrites = false;
			act(() => muxes[0].emitData("handle-1", "a"));
			act(() => muxes[0].emitData("handle-1", "held"));
			act(() => detach());
			expect(terminal.lines).toEqual(["a", "held"]);
		});

		it("reveals a pane that replays nothing instead of holding the cover to the cap", () => {
			const { view, muxes } = setup();
			act(() => muxes[0].emitOpened("handle-1"));

			// A pane that has produced nothing has no walk to hide, so the cover
			// must come off on the first-byte grace rather than the full cap —
			// otherwise the pane sits blank behind a "Loading latest output…"
			// label with nothing to load.
			act(() => void vi.advanceTimersByTime(250));
			expect(view.result.current.replaySettled).toBe(true);

			act(() => void vi.advanceTimersByTime(500));
			expect(view.result.current.replaySettled).toBe(true);
		});

		it("keeps coalescing after an empty-replay reveal, so a late burst still lands as one write", () => {
			const { terminal, muxes } = setup();
			act(() => muxes[0].emitOpened("handle-1"));

			// Uncovering early must NOT end the gate. Flushing an empty buffer here
			// would clear replayBuffering and leave every later frame to go straight
			// to xterm one at a time — the frame-by-frame walk this gate exists to
			// remove, now with no cover over it either.
			act(() => void vi.advanceTimersByTime(250));

			act(() => muxes[0].emitData("handle-1", "late one "));
			act(() => muxes[0].emitData("handle-1", "late two "));
			act(() => muxes[0].emitData("handle-1", "late three"));
			expect(terminal.lines).toEqual([]);

			act(() => void vi.advanceTimersByTime(60));
			expect(terminal.lines).toEqual(["late one late two late three"]);
		});

		it("flushes at the cap but keeps late replay frames covered until quiet", () => {
			const { view, terminal, muxes } = setup();
			act(() => muxes[0].emitOpened("handle-1"));
			// A stream trickling faster than the first quiet window would keep the
			// coalesced buffer growing. The cap flushes it during chunk-18's gap;
			// chunk-19 streams into xterm but remains behind the same cover.
			for (let i = 0; i < 20; i += 1) {
				act(() => muxes[0].emitData("handle-1", `chunk-${i} `));
				act(() => void vi.advanceTimersByTime(40));
			}
			expect(view.result.current.replaySettled).toBe(false);
			act(() => void vi.advanceTimersByTime(180));
			expect(view.result.current.replaySettled).toBe(true);
			// Everything buffered up to the cap goes out as one write; the late tail
			// is a separate write, but neither intermediate state is exposed.
			expect(terminal.lines).toHaveLength(2);
			expect(terminal.lines[0]).toContain("chunk-0 ");
			expect(terminal.lines[0]).toContain("chunk-18 ");
			expect(terminal.lines[1]).toBe("chunk-19 ");
		});

		it("bounds the hidden tail when the worker is continuously producing output", () => {
			const { view, terminal, muxes } = setup();
			act(() => muxes[0].emitOpened("handle-1"));

			for (let i = 0; i < 40; i += 1) {
				act(() => muxes[0].emitData("handle-1", `chunk-${i} `));
				act(() => void vi.advanceTimersByTime(40));
			}

			// The first cap ends buffering at 750ms; the tail cap reveals at
			// 1500ms even though the worker never produced a quiet window.
			expect(view.result.current.replaySettled).toBe(true);
			expect(terminal.latestOutputRequests).toBe(1);
		});

		it("lands buffered output and lifts the cover when the pane exits mid-replay", () => {
			const { view, terminal, muxes } = setup();
			act(() => muxes[0].emitOpened("handle-1"));
			act(() => muxes[0].emitData("handle-1", "half a replay"));
			act(() => muxes[0].emitExit("handle-1"));
			expect(view.result.current.replaySettled).toBe(true);
			expect(terminal.lines[0]).toBe("half a replay");
			expect(terminal.lines.some((line) => line.includes("[process exited]"))).toBe(true);
		});

		it("lands buffered output and lifts the cover when the pane errors mid-replay", () => {
			const { view, terminal, muxes } = setup();
			act(() => muxes[0].emitOpened("handle-1"));
			act(() => muxes[0].emitData("handle-1", "half a replay"));
			act(() => muxes[0].emitError("handle-1", "pane died"));
			expect(view.result.current.replaySettled).toBe(true);
			expect(terminal.lines[0]).toBe("half a replay");
			expect(terminal.lines.some((line) => line.includes("[terminal error] pane died"))).toBe(true);
		});

		it("re-arms the gate on reattach so the replayed screen is covered again", () => {
			const { view, terminal, muxes } = setup();
			act(() => muxes[0].emitOpened("handle-1"));
			act(() => muxes[0].emitData("handle-1", "first"));
			act(() => void vi.advanceTimersByTime(60 + 180));
			expect(view.result.current.replaySettled).toBe(true);

			act(() => muxes[0].emitConnection("closed"));
			act(() => void vi.advanceTimersByTime(500));
			expect(muxes).toHaveLength(2);
			expect(view.result.current.replaySettled).toBe(false);

			act(() => muxes[1].emitOpened("handle-1"));
			act(() => muxes[1].emitData("handle-1", "second"));
			act(() => void vi.advanceTimersByTime(60 + 180));
			expect(view.result.current.replaySettled).toBe(true);
			expect(terminal.lines).toContain("second");
		});

		it("does not duplicate a settled resize while replay is in flight", () => {
			const { terminal, muxes } = setup();
			const initial = muxes[0].resizes.length;
			act(() => muxes[0].emitOpened("handle-1"));

			// A resize during a long replay publishes once. Flushing the replay must
			// not send that grid again.
			terminal.emitResize(120, 40);
			for (let elapsed = 0; elapsed < 150; elapsed += 30) {
				act(() => muxes[0].emitData("handle-1", "x"));
				act(() => void vi.advanceTimersByTime(30));
			}
			expect(muxes[0].resizes.slice(initial)).toEqual([["handle-1", 120, 40]]);

			act(() => void vi.advanceTimersByTime(30)); // quiet window elapses -> flush
			expect(muxes[0].resizes.slice(initial)).toEqual([["handle-1", 120, 40]]);

			act(() => void vi.advanceTimersByTime(250));
			expect(muxes[0].resizes.slice(initial)).toEqual([["handle-1", 120, 40]]);
		});

		it("keeps the gate armed when the server acks slowly, instead of spending the cap on the handshake", () => {
			const { view, terminal, muxes } = setup();

			// The daemon probes liveness and spawns the runtime client before the
			// first byte — OPEN_TIMEOUT_MS budgets 3s for it. If the cap ran from
			// connect() it would expire here, flush nothing, and leave the gate
			// permanently off, so the replay would land frame-by-frame.
			act(() => void vi.advanceTimersByTime(1200));
			act(() => muxes[0].emitOpened("handle-1"));

			act(() => muxes[0].emitData("handle-1", "one "));
			act(() => muxes[0].emitData("handle-1", "two "));
			act(() => muxes[0].emitData("handle-1", "three"));
			expect(terminal.lines).toEqual([]);

			act(() => void vi.advanceTimersByTime(60 + 180));
			expect(terminal.lines).toEqual(["one two three"]);
			expect(view.result.current.replaySettled).toBe(true);
		});

		it("ends the gate as soon as the user types, so their echo is not held behind the cover", () => {
			const { view, terminal, muxes } = setup();
			act(() => muxes[0].emitOpened("handle-1"));
			act(() => muxes[0].emitData("handle-1", "prompt$ "));
			expect(view.result.current.replaySettled).toBe(false);

			act(() => terminal.typeKeys("l"));

			expect(view.result.current.replaySettled).toBe(true);
			expect(terminal.lines).toEqual(["prompt$ "]);
			expect(muxes[0].inputs).toEqual([["handle-1", "l"]]);
			// Subsequent output is live, so the echo shows up immediately.
			act(() => muxes[0].emitData("handle-1", "l"));
			expect(terminal.lines).toEqual(["prompt$ ", "l"]);
		});

		it("does not resend a stale grid after a newer resize supersedes it", () => {
			const { terminal, muxes } = setup();
			const initial = muxes[0].resizes.length;
			act(() => muxes[0].emitOpened("handle-1"));

			// Resize A settles while a burst is in flight.
			terminal.emitResize(120, 40);
			for (let elapsed = 0; elapsed < 150; elapsed += 30) {
				act(() => muxes[0].emitData("handle-1", "x"));
				act(() => void vi.advanceTimersByTime(30));
			}
			expect(muxes[0].resizes.slice(initial)).toEqual([["handle-1", 120, 40]]);

			// The user keeps dragging: B must supersede A as the final grid.
			terminal.emitResize(100, 30);
			act(() => void vi.advanceTimersByTime(300)); // replay flushes

			// A's stale 120x40 must never be sent again — landing it after B would
			// cost a SIGWINCH repaint at the wrong size just as the cover lifts.
			expect(muxes[0].resizes.slice(initial)).toEqual([
				["handle-1", 120, 40],
				["handle-1", 100, 30],
			]);
		});

		it("flushes early once the buffered burst passes the byte cap", () => {
			const { view, terminal, muxes } = setup();
			act(() => muxes[0].emitOpened("handle-1"));

			// Attaching to a session that is actively spewing output: frames keep
			// restarting the quiet window, so time-based bounds alone would hold
			// everything until the cap and then land it as one multi-MB parse —
			// a visible main-thread freeze, worse than the scroll being fixed.
			const chunk = "x".repeat(64 * 1024);
			for (let i = 0; i < 24; i += 1) {
				act(() => muxes[0].emitData("handle-1", chunk));
				act(() => void vi.advanceTimersByTime(5));
			}

			expect(view.result.current.replaySettled).toBe(false);
			act(() => void vi.advanceTimersByTime(180));
			expect(view.result.current.replaySettled).toBe(true);
			// Never hand xterm one unbounded parser task, even when the replay gate
			// collected a full megabyte before flushing.
			for (const line of terminal.lines) {
				expect(line.length).toBeLessThanOrEqual(256 * 1024);
			}
		});

		it("preserves wire order when output arrives between bounded replay writes", () => {
			const { terminal, muxes } = setup();
			act(() => muxes[0].emitOpened("handle-1"));
			const replay = "a".repeat(300 * 1024);
			act(() => muxes[0].emitData("handle-1", replay));

			// The quiet flush writes the first bounded batch and yields before the
			// remainder. A live PTY frame arriving in that yield must queue behind it.
			act(() => void vi.advanceTimersByTime(60));
			expect(terminal.lines).toEqual(["a".repeat(256 * 1024)]);
			act(() => muxes[0].emitData("handle-1", "TAIL"));
			act(() => void vi.runOnlyPendingTimers());

			expect(terminal.lines.join("")).toBe(`${replay}TAIL`);
		});

		it("queues an unfinished replay before an exit marker and attachment teardown", () => {
			const { terminal, muxes } = setup();
			act(() => muxes[0].emitOpened("handle-1"));
			const replay = "a".repeat(300 * 1024);
			act(() => muxes[0].emitData("handle-1", replay));
			act(() => void vi.advanceTimersByTime(60));

			act(() => muxes[0].emitData("handle-1", "\x1b[6n\x1b[?996n"));

			// Exit lands while the next replay batch is waiting for its event-loop
			// turn. The unwritten remainder must be submitted before the marker and
			// before teardown invalidates this attachment's generation.
			act(() => muxes[0].emitExit("handle-1"));
			const output = terminal.lines.join("");
			expect(output.startsWith(replay)).toBe(true);
			expect(output).toContain("[process exited]");
		});

		it("lifts the cover when the attachment is torn down with no reconnect scheduled", () => {
			const { view, muxes } = setup({ daemonReady: true });
			expect(view.result.current.replaySettled).toBe(false);
			expect(muxes).toHaveLength(1);

			// Daemon goes away before the server ever acks the open.
		view.rerender({ daemonReady: false, isVisible: true });

			// Well past REPLAY_CAP_MS and REPLAY_FIRST_BYTE_MS, and still covered:
			// both are armed from `opened`, so neither is running. This is what
			// fails if either one is ever moved back to connect().
			act(() => void vi.advanceTimersByTime(2_999));
			expect(view.result.current.replaySettled).toBe(false);

			act(() => void vi.advanceTimersByTime(1)); // OPEN_TIMEOUT_MS

			// The cap plays no part here: it is armed from `opened`, which never
			// fired, so no replay timer ever existed. What lifts the cover is
			// teardownMux, which settles unconditionally — and since
			// scheduleReattach bailed out (no daemon ready), nothing re-arms the
			// gate afterwards. That is the whole guarantee for a pane whose server
			// never acks, so pin the timing rather than just the end state.
			expect(view.result.current.state).toBe("reattaching");
			expect(view.result.current.replaySettled).toBe(true);
		});

		it("lifts the cover when the socket dies before the server ever acks", () => {
			const { view, muxes } = setup();
			expect(view.result.current.replaySettled).toBe(false);

			// The cap is armed from `opened`, so it never started. The `closed`
			// handler clears the open timeout and scheduleReattach declines to
			// retry while the daemon is down — leaving no timer to lift the cover.
		view.rerender({ daemonReady: false, isVisible: true });
			act(() => muxes[0].emitConnection("closed"));
			act(() => void vi.advanceTimersByTime(120_000));

			expect(view.result.current.state).toBe("reattaching");
			expect(view.result.current.replaySettled).toBe(true);
		});

		it("does not hold the cover down across a reconnect storm", () => {
			const { view, muxes } = setup();
			for (let cycle = 0; cycle < 6; cycle += 1) {
				const latest = muxes[muxes.length - 1];
				act(() => latest.emitConnection("closed"));
				expect(view.result.current.replaySettled).toBe(true);
				act(() => void vi.advanceTimersByTime(10_000)); // outlast the backoff
			}
			expect(muxes.length).toBeGreaterThan(1);
		});

		it("lands buffered bytes on teardown rather than discarding them", () => {
			const { terminal, muxes } = setup();
			act(() => muxes[0].emitOpened("handle-1"));
			act(() => muxes[0].emitData("handle-1", "https://example.com/pr/1"));

			// Socket drops mid-burst and the backoff reconnects. Bytes already
			// received must still reach the terminal rather than being discarded.
			act(() => muxes[0].emitConnection("closed"));
			act(() => void vi.advanceTimersByTime(500));

			expect(muxes).toHaveLength(2);
			expect(terminal.lines).toContain("https://example.com/pr/1");
		});

		it("drops a superseded connection's frames instead of folding them into the new replay", () => {
			const { view, terminal, muxes } = setup();
			act(() => muxes[0].emitOpened("handle-1"));
			act(() => muxes[0].emitConnection("closed"));
			act(() => void vi.advanceTimersByTime(500));
			expect(muxes).toHaveLength(2);

			// A late frame from the dead socket must not be concatenated into the
			// new attachment's replay, nor uncover it.
			act(() => muxes[0].emitData("handle-1", "stale"));
			act(() => muxes[1].emitData("handle-1", "fresh"));
			act(() => void vi.advanceTimersByTime(60 + 180));

			expect(terminal.lines).toEqual(["fresh"]);
			expect(view.result.current.replaySettled).toBe(true);
		});
	});

});
