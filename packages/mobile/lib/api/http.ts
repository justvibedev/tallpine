import { createApiClient, type ApiClient } from "@tallpine/shared/client/api-client";
import { ApiError } from "@tallpine/shared/client/errors";
import { createHttpTransport, DEFAULT_REQUEST_TIMEOUT_MS, type Transport } from "@tallpine/shared/client/transport";
import { authHeaders, httpBase, normalizeServerHost, type ServerConfig } from "../config";
import { isPairingRevoked, markPairingRevoked, PAIRING_REMOVED_MESSAGE } from "../revokedPairing";
import { cachedInstallId } from "../installId";
import { UnreachableError } from "../connectionError";
import { revokesPairing } from "../authCodes";
import { InsecureTransportError } from "../secureTransport";

export { ApiError };

export const API = "/api/v1";

export const DISCONNECT_REQUEST_TIMEOUT_MS = 2000;
// The daemon gives attachment uploads 10 minutes; allow time for its response.
// A cold agent resume spawns the chat host and reloads the transcript; the
// daemon allows the driver 60s for that and cancels it if the client gives up.
export const RESUME_REQUEST_TIMEOUT_MS = 70_000;
export const ATTACHMENT_REQUEST_TIMEOUT_MS = 11 * 60_000;

/**
 * The phone's request boundary to its paired computer, on the shared HTTP
 * transport (timeouts, caller cancellation, ApiError). Mobile adds what only a
 * phone has: its pairing credential, install id, the TLS-only rule and the
 * revoked-pairing short circuit.
 */
export function mobileTransport(cfg: ServerConfig, timeoutMs = DEFAULT_REQUEST_TIMEOUT_MS): Transport {
	return createHttpTransport({
		// A plain-http pairing is refused in beforeRequest before anything is sent;
		// its address only has to parse.
		baseUrl: cfg.secure ? httpBase(cfg) : `http://${normalizeServerHost(cfg.host)}:${cfg.httpPort}`,
		timeoutMs,
		headers: () => {
			const installId = cachedInstallId();
			return { ...authHeaders(cfg), ...(installId ? { "X-AO-Install-Id": installId } : {}) };
		},
		beforeRequest: () => {
			// Never plain http. A pairing saved before the desktop required TLS gets the
			// same 426 the desktop would answer, which the app shows as "re-pair".
			if (!cfg.secure) {
				const err = new InsecureTransportError(cfg.host, cfg.httpPort);
				throw new ApiError(err.status, `426 Upgrade Required - ${err.message}`, err.code, undefined, err.message);
			}
			// A machine that rejected this credential will reject it again. Answer
			// locally so no poll, retry or background job keeps sending it.
			if (isPairingRevoked(cfg.password)) {
				throw new ApiError(401, `401 Unauthorized - ${PAIRING_REMOVED_MESSAGE}`, "DEVICE_TOKEN_REVOKED", undefined, PAIRING_REMOVED_MESSAGE);
			}
		},
		// Every request carries X-AO-Expected-Host-ID, so a 401 comes from the
		// paired machine itself (another one answers 421): the pairing is gone.
		// Only for the codes that mean the pairing was dropped: a 401 can also come
		// from a route with an unrelated credential, and revoking on that would
		// disable a healthy token for good.
		onApiError: (error) => {
			if (error.status === 401 && revokesPairing(error.code)) markPairingRevoked(cfg.password);
		},
		unreachable: (kind, cause) => new UnreachableError(kind, { cause }),
	});
}

/** The typed daemon client (`@tallpine/shared/client`) bound to this pairing. */
export function apiClient(cfg: ServerConfig, timeoutMs?: number): ApiClient {
	return createApiClient(mobileTransport(cfg, timeoutMs));
}

/**
 * A raw request through the same transport, for the routes with no shared
 * domain module yet. Error statuses throw ApiError; unreachable hosts throw
 * UnreachableError.
 */
export function req(cfg: ServerConfig, path: string, init?: RequestInit, timeoutMs?: number): Promise<Response> {
	const transport = mobileTransport(cfg, timeoutMs);
	// A string body would otherwise default the request to text/plain, which wins
	// over the transport's JSON default; the daemon's API is JSON. A caller's own
	// Content-Type still wins.
	const headers = new Headers(init?.headers);
	if (!headers.has("Content-Type")) headers.set("Content-Type", "application/json");
	return transport.fetch!(new Request(`${transport.baseUrl}${path}`, { ...init, headers }));
}

/** Shared authenticated JSON request boundary for focused mobile feature modules. */
export function apiRequest(cfg: ServerConfig, path: string, init?: RequestInit, timeoutMs?: number): Promise<Response> {
	return req(cfg, path, init, timeoutMs);
}
