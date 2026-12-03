/**
 * Errors from the daemon API, shared by desktop and mobile.
 *
 * The daemon's error body is the locked envelope `{ error, code, message,
 * requestId, details }` (backend apierr). Domain modules throw `ApiError` for a
 * refused request; the helpers below read the same fields from an `ApiError`,
 * a raw envelope, an `Error` or a string, so callers never care which one they hold.
 */

// The server answered, but with an error status. Distinct from the errors fetch
// itself throws (DNS/refused/timeout), which mean the server was never reached.
export class ApiError extends Error {
	constructor(
		readonly status: number,
		message: string,
		// The daemon's machine-readable error code (e.g. SESSION_AWAITING_DECISION).
		readonly code?: string,
		// Correlates a client-visible failure with daemon logs.
		readonly requestId?: string,
		// The daemon's human-readable message alone, without any prefix.
		readonly detail?: string,
		// Structured recovery metadata (for example details.suggestedFix).
		readonly details?: Record<string, unknown>,
	) {
		super(message);
		this.name = "ApiError";
	}
}

/** The daemon's machine-readable code from an error envelope or ApiError. */
export function apiErrorCode(error: unknown): string | undefined {
	if (typeof error === "object" && error !== null) {
		const body = error as { code?: unknown };
		if (typeof body.code === "string" && body.code !== "") return body.code;
	}
	return undefined;
}

/** Structured recovery metadata from the daemon's stable error envelope. */
export function apiErrorDetails(error: unknown): Record<string, unknown> | undefined {
	if (typeof error !== "object" || error === null) return undefined;
	const details = (error as { details?: unknown }).details;
	return typeof details === "object" && details !== null && !Array.isArray(details)
		? (details as Record<string, unknown>)
		: undefined;
}

/** Correlation id from the daemon's stable error envelope. */
export function apiErrorRequestId(error: unknown): string | undefined {
	if (typeof error === "object" && error !== null) {
		const body = error as { requestId?: unknown };
		if (typeof body.requestId === "string" && body.requestId !== "") return body.requestId;
	}
	return undefined;
}

/**
 * Human-readable message from an error value. The daemon's error body is a
 * plain object, so `String(error)` renders "[object Object]". Falls back
 * through Error instances and strings.
 */
export function apiErrorMessage(error: unknown, fallback = "Request failed"): string {
	if (error instanceof Error) return error.message;
	if (typeof error === "string" && error !== "") return error;
	if (typeof error === "object" && error !== null) {
		const body = error as { code?: unknown; message?: unknown; error?: unknown };
		if (typeof body.error === "object" && body.error !== null) {
			return apiErrorMessage(body.error, fallback);
		}
		if (typeof body.message === "string" && body.message !== "") {
			// The daemon's recovery hint (details.suggestedFix) is part of what the
			// user needs to act on the error, so every surface shows it (B729).
			const fix = apiErrorDetails(error)?.suggestedFix;
			return typeof fix === "string" && fix.trim() !== "" ? `${body.message} ${fix.trim()}` : body.message;
		}
		if (typeof body.error === "string" && body.error !== "") return body.error;
	}
	return fallback;
}

function envelopeDetail(body: unknown): string {
	if (typeof body !== "object" || body === null) return typeof body === "string" ? body : "";
	const env = body as { message?: unknown; error?: unknown };
	if (typeof env.message === "string") return env.message;
	return typeof env.error === "string" ? env.error : "";
}

/**
 * The error a refused response becomes at the transport boundary, as mobile's
 * http.ts has always built it: the message keeps the `${status} ${statusText}`
 * prefix that call sites match on, and `detail` holds the daemon's own words.
 */
export function apiErrorFromResponse(status: number, statusText: string, bodyText: string): ApiError {
	let body: unknown;
	try {
		body = JSON.parse(bodyText);
	} catch {
		body = undefined;
	}
	const detail = envelopeDetail(body);
	return new ApiError(
		status,
		`${status} ${statusText}${detail ? ` - ${detail}` : ""}`,
		apiErrorCode(body),
		apiErrorRequestId(body),
		detail || undefined,
		apiErrorDetails(body),
	);
}

/**
 * The error a domain module throws when openapi-fetch hands back an error body
 * (a transport that answers error statuses instead of throwing, as desktop's
 * does). The message is what every desktop surface has always shown:
 * apiErrorMessage of the envelope.
 */
export function apiErrorFromBody(error: unknown, response: Response | undefined, fallback?: string): ApiError {
	if (error instanceof ApiError) return error;
	return new ApiError(
		response?.status ?? 0,
		apiErrorMessage(error, fallback),
		apiErrorCode(error),
		apiErrorRequestId(error),
		envelopeDetail(error) || undefined,
		apiErrorDetails(error),
	);
}

/** Throws the request's failure; shared by every domain module. */
export function failRequest(error: unknown, response: Response | undefined, fallback?: string): never {
	throw apiErrorFromBody(error, response, fallback);
}

/** An openapi-fetch result, or the ApiError a throwing transport raised for it. */
export type Settled<R> = R | { data?: undefined; error: ApiError; response?: undefined };

/**
 * Awaits a request so a tolerated refusal (a 404, a known code) reads the same
 * over every transport: desktop's answers error statuses as responses, while
 * createHttpTransport throws ApiError for them. Other failures still throw.
 */
export async function settle<R>(request: Promise<R>): Promise<Settled<R>> {
	try {
		return await request;
	} catch (error) {
		if (error instanceof ApiError) return { error };
		throw error;
	}
}

/** The HTTP status of a settled request, from its response or its ApiError. */
export function settledStatus(result: { error?: unknown; response?: Response }): number | undefined {
	return result.response?.status ?? (result.error instanceof ApiError ? result.error.status : undefined);
}
