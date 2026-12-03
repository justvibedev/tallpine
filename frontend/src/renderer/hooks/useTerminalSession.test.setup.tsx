import { act, renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { afterEach, beforeEach, vi } from "vitest";
import type { MuxConnectionState, TerminalMux } from "../lib/terminal-mux";
import type { WorkspaceSession } from "../types/workspace";
import { useTerminalSession, type AttachableTerminal } from "./useTerminalSession";

export const session: WorkspaceSession = {
	id: "sess-1",
	terminalHandleId: "handle-1",
	workspaceId: "ws-1",
	kanbanColumn: "building",
	workspaceName: "demo",
	title: "fix the tests",
	provider: "claude-code",
	branch: "main",
	status: "working",
	updatedAt: "now",
	prs: [],
};

export type FakeMux = {
	mux: TerminalMux;
	opens: Array<[string, number, number]>;
	resizes: Array<[string, number, number]>;
	inputs: Array<[string, string]>;
	closes: string[];
	events: string[];
	disposed: boolean;
	emitData(id: string, text: string): void;
	emitOpened(id: string): void;
	emitExit(id: string): void;
	emitError(id: string, message: string): void;
	emitConnection(state: MuxConnectionState): void;
};

function subscribe<T>(map: Map<string, Set<T>>, id: string, listener: T): () => void {
	const set = map.get(id) ?? new Set<T>();
	set.add(listener);
	map.set(id, set);
	return () => set.delete(listener);
}

export function createFakeMux(): FakeMux {
	const data = new Map<string, Set<(bytes: Uint8Array) => void>>();
	const exit = new Map<string, Set<() => void>>();
	const opened = new Map<string, Set<() => void>>();
	const error = new Map<string, Set<(message: string) => void>>();
	const connection = new Set<(state: MuxConnectionState) => void>();

	const fake: FakeMux = {
		opens: [],
		resizes: [],
		inputs: [],
		closes: [],
		events: [],
		disposed: false,
		mux: {
			open: (id, cols, rows) => fake.opens.push([id, cols, rows]),
			sendInput: (id, input) => fake.inputs.push([id, input]),
			resize: (id, cols, rows) => fake.resizes.push([id, cols, rows]),
			close: (id) => {
				fake.closes.push(id);
				fake.events.push(`close:${id}`);
			},
			onData: (id, listener) => subscribe(data, id, listener),
			onExit: (id, listener) => subscribe(exit, id, listener),
			onOpened: (id, listener) => subscribe(opened, id, listener),
			onError: (id, listener) => subscribe(error, id, listener),
			onConnectionChange: (listener) => {
				connection.add(listener);
				return () => connection.delete(listener);
			},
			dispose: () => {
				fake.disposed = true;
				fake.events.push("dispose");
			},
		},
		emitData: (id, text) => data.get(id)?.forEach((listener) => listener(new TextEncoder().encode(text))),
		emitOpened: (id) => opened.get(id)?.forEach((listener) => listener()),
		emitExit: (id) => exit.get(id)?.forEach((listener) => listener()),
		emitError: (id, message) => error.get(id)?.forEach((listener) => listener(message)),
		emitConnection: (state) => connection.forEach((listener) => listener(state)),
	};
	return fake;
}

type FakeTerminal = AttachableTerminal & {
	activeBufferType: "normal" | "alternate";
	autoCompleteWrites: boolean;
	lines: string[];
	pendingWriteCallbacks: Array<() => void>;
	latestOutputRequests: number;
	typeKeys(data: string): void;
	paste(data: string): void;
	compose(data: string): void;
	shortcut(data: string): void;
	wheel(data: string): void;
	protocol(data: string): void;
	emitResize(cols: number, rows: number): void;
	completeWrites(): void;
};

export function createFakeTerminal(): FakeTerminal {
	const inputListeners = new Set<Parameters<AttachableTerminal["onUserInput"]>[0]>();
	const resizeListeners = new Set<(size: { cols: number; rows: number }) => void>();
	const terminal: FakeTerminal = {
		cols: 80,
		rows: 24,
		activeBufferType: "normal",
		autoCompleteWrites: true,
		lines: [],
		pendingWriteCallbacks: [],
		latestOutputRequests: 0,
		// Mirrors xterm: the callback fires once the chunk has been parsed.
		write: (bytes, done) => {
			terminal.lines.push(new TextDecoder().decode(bytes));
			if (done) {
				if (terminal.autoCompleteWrites) done();
				else terminal.pendingWriteCallbacks.push(done);
			}
		},
		writeln: (line) => terminal.lines.push(line),
		showLatestOutput: () => {
			terminal.latestOutputRequests += 1;
		},
		hasMeasuredGrid: true,
		prepareForActivation: async () => undefined,
		requestActivationFocus: () => undefined,
		notifyCursorColorScheme: () => undefined,
		sendUserInput: (data, source = "shortcut") => {
			let accepted = false;
			for (const listener of inputListeners) {
				if (listener(data, source) === true) accepted = true;
			}
			return accepted;
		},
		onUserInput: (listener) => {
			inputListeners.add(listener);
			return { dispose: () => inputListeners.delete(listener) };
		},
		onResize: (listener) => {
			resizeListeners.add(listener);
			return { dispose: () => resizeListeners.delete(listener) };
		},
		typeKeys: (data) => inputListeners.forEach((listener) => listener(data, "keyboard")),
		paste: (data) => inputListeners.forEach((listener) => listener(data, "paste")),
		compose: (data) => inputListeners.forEach((listener) => listener(data, "composition")),
		shortcut: (data) => inputListeners.forEach((listener) => listener(data, "shortcut")),
		wheel: (data) => inputListeners.forEach((listener) => listener(data, "wheel")),
		protocol: (data) => inputListeners.forEach((listener) => listener(data, "protocol")),
		emitResize: (cols, rows) => resizeListeners.forEach((listener) => listener({ cols, rows })),
		completeWrites: () => {
			for (const callback of terminal.pendingWriteCallbacks.splice(0)) callback();
		},
	};
	return terminal;
}

type SetupOptions = {
	coverInitialReplay?: boolean;
	exitNotice?: string;
	daemonReady?: boolean;
	attachedSession?: WorkspaceSession;
	isVisible?: boolean;
	inputDisabled?: boolean;
	hasMeasuredGrid?: boolean;
};

export function setup({
	coverInitialReplay = true,
	exitNotice,
	daemonReady = true,
	attachedSession = session as WorkspaceSession | undefined,
	isVisible = true,
	inputDisabled = false,
	hasMeasuredGrid = true,
}: SetupOptions = {}) {
	const muxes: FakeMux[] = [];
	const createMux = () => {
		const fake = createFakeMux();
		muxes.push(fake);
		return fake.mux;
	};
	const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");
	const wrapper = ({ children }: { children: ReactNode }) => (
		<QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
	);
	const initialProps: { daemonReady: boolean; isVisible?: boolean; inputDisabled?: boolean } = {
		daemonReady,
		isVisible,
		inputDisabled,
	};
	const view = renderHook(
		({ daemonReady: ready, isVisible: visible = true, inputDisabled: blocked = false }: { daemonReady: boolean; isVisible?: boolean; inputDisabled?: boolean }) =>
			useTerminalSession(attachedSession, {
				coverInitialReplay,
				exitNotice,
				daemonReady: ready,
				createMux,
				inputDisabled: blocked,
				isVisible: visible,
			}),
		{ initialProps, wrapper },
	);
	const terminal = createFakeTerminal();
	terminal.hasMeasuredGrid = hasMeasuredGrid;
	let detach: () => void = () => undefined;
	act(() => {
		detach = view.result.current.attach(terminal);
	});
	return { view, terminal, muxes, invalidateSpy, detach: () => detach() };
}

beforeEach(() => {
	vi.useFakeTimers();
});

afterEach(() => {
	vi.useRealTimers();
	vi.restoreAllMocks();
});
