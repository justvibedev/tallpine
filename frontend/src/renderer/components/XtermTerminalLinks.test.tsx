import { dropTransfer } from "./XtermTerminalBuffer.test.setup";
import { state, asciiCells, testBufferLine } from "./XtermTerminal.test.setup";
import { fireEvent, render, waitFor } from "@testing-library/react";
import { MAX_DROPPED_FILE_BYTES } from "../../shared/dropped-file";
import { describe, expect, it, vi } from "vitest";
import { XtermTerminal } from "./XtermTerminal";

describe("XtermTerminal", () => {
	it("routes web links to the Tallpine browser and does not open the system browser", () => {
		const open = vi.spyOn(window, "open").mockReturnValue(null);
		const onLinkOpen = vi.fn();
		render(<XtermTerminal onLinkOpen={onLinkOpen} theme="dark" />);

		// A left-click on an http(s) link is reported to the parent (which shows it
		// in the Tallpine Browser panel); it must NOT spawn a system-browser window.
		expect(state.linkHandler).toBeTypeOf("function");
		state.linkHandler!({} as MouseEvent, "https://example.com");

		expect(onLinkOpen).toHaveBeenCalledWith("https://example.com");
		expect(open).not.toHaveBeenCalled();
		open.mockRestore();
	});

	it("routes OSC 8 web links to the Tallpine browser without a system-browser window", () => {
		const open = vi.spyOn(window, "open").mockReturnValue(null);
		const onLinkOpen = vi.fn();
		render(<XtermTerminal onLinkOpen={onLinkOpen} theme="dark" />);
		const oscLinkHandler = state.lastTerminal!.options.linkHandler as {
			activate: (event: MouseEvent, uri: string) => void;
		};

		oscLinkHandler.activate({} as MouseEvent, "http://localhost:3000");

		expect(onLinkOpen).toHaveBeenCalledWith("http://localhost:3000");
		expect(open).not.toHaveBeenCalled();
		open.mockRestore();
	});

	it.each(["plain", "OSC 8"])("activates %s session links inside Tallpine", (kind) => {
		const onSessionLinkOpen = vi.fn();
		render(<XtermTerminal onSessionLinkOpen={onSessionLinkOpen} theme="dark" />);
		state.lastTerminal!.modes.mouseTrackingMode = "none";
		const osc = state.lastTerminal!.options.linkHandler as {
			activate: (event: MouseEvent, uri: string) => void;
		};
		if (kind === "OSC 8") {
			osc.activate({} as MouseEvent, "tallpine://sessions/project/session");
		} else {
			state.lastTerminal!.buffer.active.getLine = () =>
				testBufferLine(asciiCells("tallpine://sessions/project/session"));
			state.sessionLinkProvider!.provideLinks(1, (links) =>
				links![0]!.activate({} as MouseEvent),
			);
		}
		expect(onSessionLinkOpen).toHaveBeenCalledWith("tallpine://sessions/project/session");
	});

	it("opens a session link on a plain click while an application captures mouse input", () => {
		const onSessionLinkOpen = vi.fn();
		render(<XtermTerminal onSessionLinkOpen={onSessionLinkOpen} theme="dark" />);
		state.lastTerminal!.modes.mouseTrackingMode = "any";
		const handler = (state.lastTerminal!.options.linkHandler as {
			activate: (event: MouseEvent, uri: string) => void;
		}).activate;
		handler({ ctrlKey: false, metaKey: false } as MouseEvent, "tallpine://sessions/project/session");
		expect(onSessionLinkOpen).toHaveBeenCalledWith("tallpine://sessions/project/session");
	});

	it("opens a tallpine:// session link in the app instead of handing it to the OS", () => {
		const open = vi.spyOn(window, "open").mockReturnValue(null);
		const onSessionLinkOpen = vi.fn();
		render(<XtermTerminal onSessionLinkOpen={onSessionLinkOpen} theme="dark" />);
		const handler = (state.lastTerminal!.options.linkHandler as {
			activate: (event: MouseEvent, uri: string) => void;
		}).activate;
		handler({ ctrlKey: false, metaKey: false } as MouseEvent, "tallpine://sessions/project/session");
		expect(onSessionLinkOpen).toHaveBeenCalledWith("tallpine://sessions/project/session");
		expect(open).not.toHaveBeenCalled();
	});

	it("routes malformed Tallpine OSC links to in-app feedback without external dispatch", () => {
		const open = vi.spyOn(window, "open").mockReturnValue(null);
		const onSessionLinkOpen = vi.fn();
		render(<XtermTerminal onSessionLinkOpen={onSessionLinkOpen} theme="dark" />);
		state.lastTerminal!.modes.mouseTrackingMode = "none";
		const handler = (state.lastTerminal!.options.linkHandler as {
			activate: (event: MouseEvent, uri: string) => void;
		}).activate;
		handler({} as MouseEvent, "tallpine://sessions/project/session/kill");
		expect(onSessionLinkOpen).toHaveBeenCalledWith("tallpine://sessions/project/session/kill");
		expect(open).not.toHaveBeenCalled();
		open.mockRestore();
	});

	it("detects a session URL wrapped across terminal rows without consuming punctuation", () => {
		const onSessionLinkOpen = vi.fn();
		render(<XtermTerminal onSessionLinkOpen={onSessionLinkOpen} theme="dark" />);
		state.lastTerminal!.modes.mouseTrackingMode = "none";
		state.lastTerminal!.cols = 16;
		const rows = ["tallpine://sessions/pr", "oject/session)."];
		state.lastTerminal!.buffer.active.length = rows.length;
		state.lastTerminal!.buffer.active.getLine = (line) =>
			line >= rows.length
				? undefined
				: testBufferLine(asciiCells(rows[line]!), line === 1);
		state.sessionLinkProvider!.provideLinks(2, (links) => {
			expect(links?.[0]?.text).toBe("tallpine://sessions/project/session");
			expect(links?.[0]?.range).toEqual({
				start: { x: 1, y: 1 },
				end: { x: 13, y: 2 },
			});
			links?.[0]?.activate({} as MouseEvent);
		});
		expect(onSessionLinkOpen).toHaveBeenCalledWith("tallpine://sessions/project/session");
	});

	it.each([
		{
			name: "wide",
			prefix: [{ chars: "中", width: 2 }, { chars: "", width: 0 }, { chars: " ", width: 1 }],
			expected: { start: { x: 4, y: 1 }, end: { x: 26, y: 1 } },
		},
		{
			name: "combining",
			prefix: [{ chars: "e\u0301", width: 1 }, { chars: " ", width: 1 }],
			expected: { start: { x: 3, y: 1 }, end: { x: 25, y: 1 } },
		},
	])("maps a session link after $name characters to terminal cells", ({ prefix, expected }) => {
		render(<XtermTerminal onSessionLinkOpen={vi.fn()} theme="dark" />);
		const line = testBufferLine([
			...prefix,
			...asciiCells("tallpine://sessions/p/s"),
			{ chars: "", width: 1 },
		]);
		state.lastTerminal!.buffer.active.length = 1;
		state.lastTerminal!.buffer.active.getLine = (row) => (row === 0 ? line : undefined);

		state.sessionLinkProvider!.provideLinks(1, (links) => {
			expect(links?.[0]?.range).toEqual(expected);
		});
	});

	it("maps a wrapped session link with a wide character prefix to terminal cells", () => {
		render(<XtermTerminal onSessionLinkOpen={vi.fn()} theme="dark" />);
		state.lastTerminal!.cols = 10;
		const rows = [
			testBufferLine([
				{ chars: "中", width: 2 },
				{ chars: "", width: 0 },
				{ chars: " ", width: 1 },
				...asciiCells("tallpine://se"),
			]),
			testBufferLine(asciiCells("ssions/p/s"), true),
		];
		state.lastTerminal!.buffer.active.length = rows.length;
		state.lastTerminal!.buffer.active.getLine = (row) => rows[row];

		state.sessionLinkProvider!.provideLinks(2, (links) => {
			expect(links?.[0]?.range).toEqual({
				start: { x: 4, y: 1 },
				end: { x: 10, y: 2 },
			});
		});
	});

	it.each([
		["plain", "Option/Alt", { altKey: true }],
		["OSC 8", "Option/Alt", { altKey: true }],
		["plain", "Command", { metaKey: true }],
		["OSC 8", "Command", { metaKey: true }],
	])("opens %s web links in the system browser on %s+Click", (kind, _modifier, event) => {
		const openExternal = vi.fn().mockResolvedValue(undefined);
		window.tallpine!.app.openExternal = openExternal;
		const onLinkOpen = vi.fn();
		render(<XtermTerminal onLinkOpen={onLinkOpen} theme="dark" />);
		const oscHandler = state.lastTerminal!.options.linkHandler as { activate: (event: MouseEvent, uri: string) => void };
		const handler = kind === "plain" ? state.linkHandler! : oscHandler.activate;
		handler(event as unknown as MouseEvent, "https://example.com");
		expect(openExternal).toHaveBeenCalledWith("https://example.com");
		expect(onLinkOpen).not.toHaveBeenCalled();
	});

	it("opens non-web links (mailto:) in the system browser, not the Tallpine browser", () => {
		const open = vi.spyOn(window, "open").mockReturnValue(null);
		const onLinkOpen = vi.fn();
		render(<XtermTerminal onLinkOpen={onLinkOpen} theme="dark" />);

		expect(state.linkHandler).toBeTypeOf("function");
		state.linkHandler!({} as MouseEvent, "mailto:dev@example.com");

		expect(open).toHaveBeenCalledWith("mailto:dev@example.com", "_blank", "noopener");
		expect(onLinkOpen).not.toHaveBeenCalled();
		open.mockRestore();
	});

	it("forces plain drag selection without raw xterm data forwarding", () => {
		render(<XtermTerminal theme="dark" />);

		expect(state.lastTerminal!.options.macOptionClickForcesSelection).toBe(true);
		expect(state.lastTerminal!._core._selectionService.enable).toHaveBeenCalled();
		expect(state.lastTerminal!._core.element.classList.remove).toHaveBeenCalledWith("enable-mouse-events");
		expect(state.lastTerminal!._core._selectionService.shouldForceSelection({} as MouseEvent)).toBe(true);
	});

	it("never reads or sends a dropped file over the size cap", async () => {
		const saveDroppedFile = vi.fn();
		window.tallpine!.terminal.saveDroppedFile = saveDroppedFile;
		const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
		const { container } = render(<XtermTerminal theme="dark" />);
		const file = new File(["x"], "huge.bin");
		Object.defineProperty(file, "size", { value: MAX_DROPPED_FILE_BYTES + 1 });
		const arrayBuffer = vi.spyOn(file, "arrayBuffer");

		fireEvent.drop(container.firstElementChild!, { dataTransfer: dropTransfer({ isDirectory: false }, [file]) });
		await waitFor(() => expect(warn).toHaveBeenCalled());
		expect(arrayBuffer).not.toHaveBeenCalled();
		expect(saveDroppedFile).not.toHaveBeenCalled();
		warn.mockRestore();
	});

	it("attaches a real dropped file's saved path, and still lets the drop bubble to the window", async () => {
		const saveDroppedFile = vi.fn().mockResolvedValue("/tmp/tallpine-dropped/notes.txt");
		window.tallpine!.terminal.saveDroppedFile = saveDroppedFile;
		const onInput = vi.fn();
		const { container } = render(
			<XtermTerminal theme="dark" onReady={(terminal) => terminal.onUserInput(onInput)} />,
		);
		const host = container.firstElementChild!;
		const bubbled = vi.fn();
		window.addEventListener("drop", bubbled);
		const file = new File(["hello"], "notes.txt", { type: "text/plain" });

		fireEvent.drop(host, { dataTransfer: dropTransfer({ isDirectory: false }, [file]) });
		await waitFor(() => expect(saveDroppedFile).toHaveBeenCalledWith({ name: "notes.txt", bytes: expect.any(Uint8Array) }));
		await waitFor(() => expect(onInput).toHaveBeenCalledWith("/tmp/tallpine-dropped/notes.txt ", "paste"));

		window.removeEventListener("drop", bubbled);
		// Regression: no stopPropagation here — _shell.tsx's window-level listener
		// still needs this drop to reset the drag-depth counter its preceding
		// dragenter bumped, or the next folder drag inherits a stale depth and
		// never shows the overlay.
		expect(bubbled).toHaveBeenCalledTimes(1);
	});

	// Regression: a dropped folder is the app-wide "open as project" gesture
	// (_shell.tsx's window-level drop handler), not a file to attach — dropping
	// one over an active terminal pane must not be swallowed as a file-attach.
	it("lets a dropped folder bubble to the window instead of attaching it as a file", () => {
		const saveDroppedFile = vi.fn();
		window.tallpine!.terminal.saveDroppedFile = saveDroppedFile;
		const { container } = render(<XtermTerminal theme="dark" />);
		const host = container.firstElementChild!;
		const bubbled = vi.fn();
		window.addEventListener("drop", bubbled);
		const folder = new File([], "my-project");

		fireEvent.drop(host, { dataTransfer: dropTransfer({ isDirectory: true }, [folder]) });

		window.removeEventListener("drop", bubbled);
		expect(bubbled).toHaveBeenCalledTimes(1);
		expect(saveDroppedFile).not.toHaveBeenCalled();
	});

	it("does not extend a drag selection into a neighboring pane or keep auto-scrolling", () => {
		render(<XtermTerminal theme="dark" />);
		const selectionService = state.lastTerminal!._core._selectionService;
		const listener = selectionService._mouseMoveListener!;

		// Simulate xterm's timer having been armed by a previous drag below the
		// terminal before the pointer crosses horizontally into the sidebar.
		selectionService._dragScrollAmount = 1;
		listener(new MouseEvent("mousemove", { clientX: 801 }));
		expect(state.mouseMoveListener).not.toHaveBeenCalled();
		expect(selectionService._dragScrollAmount).toBe(0);

		listener(new MouseEvent("mousemove", { clientX: 800 }));
		expect(state.mouseMoveListener).toHaveBeenCalledTimes(1);
	});
});
