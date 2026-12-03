/**
 * How a typed API client reaches a daemon.
 *
 * Desktop supplies its own transport (the renderer's runtime-port fetch, which
 * answers error statuses as responses). Mobile uses createHttpTransport, the
 * request boundary its http.ts has always had: a timeout on every request,
 * caller cancellation kept apart from "host unreachable", auth headers, and
 * error statuses thrown as ApiError.
 */

import { apiErrorFromResponse, type ApiError } from "./errors";

export type FetchLike = (request: Request) => Promise<Response>;

export interface Transport {
	/** Base URL requests are built against (no trailing slash). */
	baseUrl?: string;
	/**
	 * Read before every request: the daemon's current address, when it can move
	 * (desktop's daemon restarts on another port). Undefined or null keeps `baseUrl`.
	 */
	resolveBaseUrl?: () => string | null | undefined;
	/** Sends one built request. Defaults to the global fetch. */
	fetch?: FetchLike;
}

export type UnreachableKind = "timeout" | "offline";

/** The host was never reached: it timed out or the network refused. */
export class TransportUnreachableError extends Error {
	constructor(
		readonly kind: UnreachableKind,
		options?: { cause?: unknown },
	) {
		super(kind === "timeout" ? "The host did not answer in time" : "The host could not be reached", options);
		this.name = "TransportUnreachableError";
	}
}

export const DEFAULT_REQUEST_TIMEOUT_MS = 12_000;

export interface HttpTransportOptions {
	baseUrl: string | (() => string);
	/** Auth and identity headers; a request's own headers win over these. */
	headers?: () => Record<string, string>;
	/** Per-request timeout. A number, or chosen from the request (uploads, resumes). */
	timeoutMs?: number | ((request: Request) => number);
	/** Runs first and may throw to refuse locally (insecure config, revoked pairing). */
	beforeRequest?: () => void;
	/** Sees every ApiError before it is thrown (for example to mark a pairing revoked). */
	onApiError?: (error: ApiError) => void;
	/** Builds the error for a host that was never reached. */
	unreachable?: (kind: UnreachableKind, cause: unknown) => Error;
	fetch?: (url: string, init: RequestInit) => Promise<Response>;
}

const abortError = () => Object.assign(new Error("Request cancelled"), { name: "AbortError" });

const EMPTY_BODY_STATUSES = new Set([204, 205, 304]);

/**
 * A transport for finite JSON requests (not SSE or downloads): the body is read
 * in full before the timer is released, so a stalled body still times out.
 */
export function createHttpTransport(options: HttpTransportOptions): Transport {
	const base = options.baseUrl;
	const timeoutFor = (request: Request) =>
		typeof options.timeoutMs === "function" ? options.timeoutMs(request) : (options.timeoutMs ?? DEFAULT_REQUEST_TIMEOUT_MS);
	const unreachable = options.unreachable ?? ((kind, cause) => new TransportUnreachableError(kind, { cause }));
	return {
		baseUrl: typeof base === "string" ? base : undefined,
		resolveBaseUrl: typeof base === "function" ? base : undefined,
		fetch: (request) => send(request),
	};

	async function send(request: Request): Promise<Response> {
		options.beforeRequest?.();
		const signal = request.signal;
		if (signal?.aborted) throw abortError();
		const headers = new Headers({ "Content-Type": "application/json", ...options.headers?.() });
		request.headers.forEach((value, key) => headers.set(key, value));
		// A request without a body sends none (not an empty string), as before.
		const body = request.method === "GET" || request.method === "HEAD" ? undefined : (await request.text()) || undefined;
		// Without a timeout a sleeping/unreachable host hangs the call for the OS
		// TCP timeout (~75-120s), freezing every command and poll.
		const controller = new AbortController();
		const cancel = () => controller.abort();
		signal?.addEventListener("abort", cancel);
		let rejectAbort!: () => void;
		const aborted = new Promise<never>((_resolve, reject) => {
			rejectAbort = () => reject(abortError());
			controller.signal.addEventListener("abort", rejectAbort);
		});
		const timer = setTimeout(cancel, timeoutFor(request));
		let received: Response | undefined;
		let bodyText = "";
		try {
			await Promise.race([
				aborted,
				(async () => {
					received = await (options.fetch ?? fetch)(request.url, { method: request.method, headers, body, signal: controller.signal });
					bodyText = await received.text();
				})(),
			]);
		} catch (e) {
			// Leaving a screen or host is not a connectivity failure.
			if (signal?.aborted) throw abortError();
			if (received && !received.ok) {
				// Headers already prove an auth/contract failure even if its optional
				// error envelope stalls. Never turn a 401 into a retryable timeout.
			} else if ((e as { name?: string })?.name === "AbortError") {
				throw unreachable("timeout", e);
			} else {
				throw unreachable("offline", e);
			}
		} finally {
			clearTimeout(timer);
			signal?.removeEventListener("abort", cancel);
			controller.signal.removeEventListener("abort", rejectAbort);
		}
		const res = received!;
		if (!res.ok) {
			const error = apiErrorFromResponse(res.status, res.statusText, bodyText);
			options.onApiError?.(error);
			throw error;
		}
		return new Response(EMPTY_BODY_STATUSES.has(res.status) ? null : bodyText, {
			status: res.status,
			statusText: res.statusText,
			headers: res.headers,
		});
	}
}
