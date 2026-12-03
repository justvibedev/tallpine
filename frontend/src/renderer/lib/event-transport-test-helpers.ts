import { afterEach, beforeEach, vi } from "vitest";
import { createEventTransport } from "./event-transport";
import { setEventsConnectionState } from "./events-connection";

const {
	onStatusMock,
	removeStatusMock,
	getApiBaseUrlMock,
	hasTrustedApiBaseUrlMock,
	subscribeApiBaseUrlMock,
	unsubscribeBaseUrlMock,
	connectedHostsMock,
	baseUrlForHostMock,
	subscribeConnectedHostsMock,
	unsubscribeConnectedHostsMock,
	remoteGetMock,
} = vi.hoisted(() => ({
	onStatusMock: vi.fn(),
	removeStatusMock: vi.fn(),
	getApiBaseUrlMock: vi.fn(() => "http://127.0.0.1:3101"),
	hasTrustedApiBaseUrlMock: vi.fn(() => true),
	subscribeApiBaseUrlMock: vi.fn(),
	unsubscribeBaseUrlMock: vi.fn(),
	connectedHostsMock: vi.fn(() => [] as string[]),
	baseUrlForHostMock: vi.fn((_hostId: string): string | undefined => undefined),
	subscribeConnectedHostsMock: vi.fn(),
	unsubscribeConnectedHostsMock: vi.fn(),
	remoteGetMock: vi.fn(),
}));

vi.mock("./bridge", () => ({
	tallpineBridge: {
		daemon: { onStatus: onStatusMock },
	},
}));

vi.mock("./api-client", () => ({
	getApiBaseUrl: getApiBaseUrlMock,
	hasTrustedApiBaseUrl: hasTrustedApiBaseUrlMock,
	subscribeApiBaseUrl: subscribeApiBaseUrlMock,
}));
vi.mock("./host-clients", () => ({
	connectedHosts: connectedHostsMock,
	baseUrlForHost: baseUrlForHostMock,
	subscribeConnectedHosts: subscribeConnectedHostsMock,
	clientForSessionHost: () => ({ GET: remoteGetMock }),
}));

const { refreshSessionMock } = vi.hoisted(() => ({ refreshSessionMock: vi.fn() }));
vi.mock("../hooks/useWorkspaceQuery", async (importOriginal) => ({
	...(await importOriginal<typeof import("../hooks/useWorkspaceQuery")>()),
	refreshWorkspaceSession: refreshSessionMock,
}));

export class EventSourceStub {
	static instances: EventSourceStub[] = [];
	url: string;
	closed = false;
	readyState = 0; // CONNECTING
	onopen: (() => void) | null = null;
	onerror: (() => void) | null = null;
	onmessage: (() => void) | null = null;
	listeners: string[] = [];
	handlers = new Map<string, (event: Event) => void>();
	constructor(url: string) {
		this.url = url;
		EventSourceStub.instances.push(this);
	}
	addEventListener(type: string, listener: (event: Event) => void) {
		this.listeners.push(type);
		this.handlers.set(type, listener);
	}
	emit(type: string, data: string) {
		this.handlers.get(type)?.({ data } as unknown as Event);
	}
	close() {
		this.closed = true;
		this.readyState = 2; // CLOSED
	}
}

export function fakeQueryClient() {
	return {
		invalidateQueries: vi.fn().mockResolvedValue(undefined),
		isFetching: vi.fn().mockReturnValue(0),
		refetchQueries: vi.fn().mockResolvedValue(undefined),
		setQueryData: vi.fn(),
	} as unknown as Parameters<typeof createEventTransport>[0];
}

export function cdcSources() {
	// The local stream has no path prefix; remote hosts are mounted under /<host>/.
	return EventSourceStub.instances.filter((source) => /^http:\/\/127\.0\.0\.1:\d+\/api\/v1\/events\?after=latest$/.test(source.url));
}

export function accountSources() {
	return EventSourceStub.instances.filter((source) => source.url.endsWith("/agents/codex/accounts/events"));
}

beforeEach(() => {
	refreshSessionMock.mockReset().mockResolvedValue("patched");
	EventSourceStub.instances = [];
	onStatusMock.mockReset().mockReturnValue(removeStatusMock);
	removeStatusMock.mockReset();
	getApiBaseUrlMock.mockReset().mockReturnValue("http://127.0.0.1:3101");
	hasTrustedApiBaseUrlMock.mockReset().mockReturnValue(true);
	subscribeApiBaseUrlMock.mockReset().mockReturnValue(unsubscribeBaseUrlMock);
	unsubscribeBaseUrlMock.mockReset();
	connectedHostsMock.mockReset().mockReturnValue([]);
	baseUrlForHostMock.mockReset().mockReturnValue(undefined);
	subscribeConnectedHostsMock.mockReset().mockReturnValue(unsubscribeConnectedHostsMock);
	unsubscribeConnectedHostsMock.mockReset();
	remoteGetMock.mockReset().mockResolvedValue({ data: {
		conversationId: "remote-conversation", sessionId: "same", mode: "chat", controller: "idle",
		latestSequence: 0, messages: [], activities: [],
	} });
	setEventsConnectionState("idle");
	(globalThis as unknown as { EventSource: unknown }).EventSource = EventSourceStub;
});

afterEach(() => {
	delete (globalThis as unknown as { EventSource?: unknown }).EventSource;
});

export { onStatusMock, removeStatusMock, getApiBaseUrlMock, hasTrustedApiBaseUrlMock, subscribeApiBaseUrlMock, unsubscribeBaseUrlMock, connectedHostsMock, baseUrlForHostMock, subscribeConnectedHostsMock, unsubscribeConnectedHostsMock, remoteGetMock, refreshSessionMock };
