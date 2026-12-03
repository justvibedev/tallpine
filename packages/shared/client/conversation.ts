/**
 * Conversation commands both apps send: a new message, a steer into the running
 * turn, promoting a queued turn into a steer, and editing a sent turn. Errors are
 * ApiError, so callers classify refusals by `code` (see apiErrorCode).
 */

import type { ApiClient, JsonBody, JsonResult } from "./api-client";
import { failRequest } from "./errors";

const MESSAGES = "/api/v1/sessions/{sessionId}/conversation/messages" as const;
const STEER = "/api/v1/sessions/{sessionId}/conversation/steer" as const;
const TURN_STEER = "/api/v1/sessions/{sessionId}/conversation/turns/{turnId}/steer" as const;
const TURN_EDIT = "/api/v1/sessions/{sessionId}/conversation/turns/{turnId}/edit" as const;

export type SendMessageBody = JsonBody<typeof MESSAGES, "post">;
export type SendMessageResult = JsonResult<typeof MESSAGES, "post">;
export type SteerBody = JsonBody<typeof STEER, "post">;
export type SteerResult = JsonResult<typeof STEER, "post">;
export type EditTurnBody = JsonBody<typeof TURN_EDIT, "post">;
export type EditTurnResult = JsonResult<typeof TURN_EDIT, "post">;

/**
 * Marks a request that carries image attachments. The daemon gives such uploads
 * a longer budget, and a transport can pick a longer timeout from it.
 */
export const ATTACHMENT_UPLOAD_HEADER = "X-AO-Attachment-Upload";
const uploadHeaders = (hasAttachments: boolean | undefined) => (hasAttachments ? { [ATTACHMENT_UPLOAD_HEADER]: "1" } : undefined);

/** A stable clientMessageId per attempt makes a retry idempotent: the daemon answers `duplicate`. */
export async function sendConversationMessage(
	client: ApiClient,
	sessionId: string,
	body: SendMessageBody,
	options: { hasAttachments?: boolean } = {},
): Promise<SendMessageResult | undefined> {
	const { data, error, response } = await client.POST(MESSAGES, {
		params: { path: { sessionId } },
		headers: uploadHeaders(options.hasAttachments),
		body,
	});
	if (error || response?.ok === false) failRequest(error, response);
	return data;
}

/** Guidance into the running turn; the turn keeps its id, context and in-flight work. */
export async function steerConversation(
	client: ApiClient,
	sessionId: string,
	body: SteerBody,
	options: { hasAttachments?: boolean } = {},
): Promise<SteerResult | undefined> {
	const { data, error, response } = await client.POST(STEER, {
		params: { path: { sessionId } },
		headers: uploadHeaders(options.hasAttachments),
		body,
	});
	if (error || response?.ok === false) failRequest(error, response);
	return data;
}

/** Sends a queued turn now, as a steer into the running turn. */
export async function steerQueuedTurn(client: ApiClient, sessionId: string, turnId: string) {
	const { data, error, response } = await client.POST(TURN_STEER, { params: { path: { sessionId, turnId } } });
	if (error || response?.ok === false) failRequest(error, response);
	return data;
}

/** Replaces a sent turn's text; the daemon reruns from there. */
export async function editConversationTurn(
	client: ApiClient,
	sessionId: string,
	turnId: string,
	body: EditTurnBody,
): Promise<EditTurnResult | undefined> {
	const { data, error, response } = await client.POST(TURN_EDIT, { params: { path: { sessionId, turnId } }, body });
	if (error || response?.ok === false) failRequest(error, response);
	return data;
}
