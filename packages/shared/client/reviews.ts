/**
 * A worker session's reviews: read them, run, cancel or switch its reviewer,
 * act on PR reviews, and send review feedback to the agent by reference (the
 * daemon composes the agent-facing text; clients never send it).
 */

import type { components } from "../api/schema";
import type { ApiClient, JsonBody, JsonResult } from "./api-client";
import { failRequest } from "./errors";

export type ReviewsResponse = components["schemas"]["ListReviewsResponse"];
/** A reference to stored review feedback; the daemon composes the text from it. */
export type ReviewFeedbackRef = components["schemas"]["ControllersSendReviewFeedbackRequest"];
export type TriggerReviewBody = JsonBody<"/api/v1/sessions/{sessionId}/reviews/trigger", "post">;
export type SwitchReviewerBody = JsonBody<"/api/v1/sessions/{sessionId}/reviews/switch", "post">;
export type RerequestReviewBody = JsonBody<"/api/v1/sessions/{sessionId}/reviews/rerequest", "post">;
export type ResolveReviewCommentBody = JsonBody<"/api/v1/sessions/{sessionId}/reviews/comments/resolve", "post">;
export type TriggerReviewResult = JsonResult<"/api/v1/sessions/{sessionId}/reviews/trigger", "post">;
export type KillReviewerResult = JsonResult<"/api/v1/sessions/{sessionId}/reviews/kill", "post">;
export type SwitchReviewerResult = JsonResult<"/api/v1/sessions/{sessionId}/reviews/switch", "post">;

const EMPTY_REVIEWS: ReviewsResponse = { reviewerHandleId: "", reviews: [], runs: [], activeReviewers: [], queuedReviews: [] };
const session = (sessionId: string) => ({ params: { path: { sessionId } } });

export async function getSessionReviews(client: ApiClient, sessionId: string, fallback = "Unable to load reviews"): Promise<ReviewsResponse> {
	const { data, error, response } = await client.GET("/api/v1/sessions/{sessionId}/reviews", session(sessionId));
	if (error || response?.ok === false) failRequest(error, response, fallback);
	return data ?? { ...EMPTY_REVIEWS };
}

/** Starts a review pass. `reused`: the daemon answered with a pass it already had (200, not 201). */
export async function triggerSessionReview(
	client: ApiClient,
	sessionId: string,
	body?: TriggerReviewBody,
	fallback = "Unable to start review",
): Promise<{ data: TriggerReviewResult | undefined; reused: boolean }> {
	const { data, error, response } = await client.POST("/api/v1/sessions/{sessionId}/reviews/trigger", {
		...session(sessionId),
		...(body ? { body } : {}),
	});
	if (error || response?.ok === false) failRequest(error, response, fallback);
	return { data, reused: response?.status === 200 };
}

export async function cancelSessionReview(client: ApiClient, sessionId: string, fallback?: string): Promise<void> {
	const { error, response } = await client.POST("/api/v1/sessions/{sessionId}/reviews/cancel", session(sessionId));
	if (error || response?.ok === false) failRequest(error, response, fallback);
}

export async function killSessionReviewer(client: ApiClient, sessionId: string, fallback?: string): Promise<KillReviewerResult | undefined> {
	const { data, error, response } = await client.POST("/api/v1/sessions/{sessionId}/reviews/kill", session(sessionId));
	if (error || response?.ok === false) failRequest(error, response, fallback);
	return data;
}

export async function switchSessionReviewer(
	client: ApiClient,
	sessionId: string,
	body: SwitchReviewerBody,
	fallback = "Unable to save reviewer",
): Promise<SwitchReviewerResult | undefined> {
	const { data, error, response } = await client.POST("/api/v1/sessions/{sessionId}/reviews/switch", { ...session(sessionId), body });
	if (error || response?.ok === false) failRequest(error, response, fallback);
	return data;
}

/** Brings the session's reviewer back after it stopped. */
export async function restoreSessionReviewer(client: ApiClient, sessionId: string): Promise<void> {
	const { error, response } = await client.POST("/api/v1/sessions/{sessionId}/reviews/restore", session(sessionId));
	if (error || response?.ok === false) failRequest(error, response);
}

export async function requestSessionRereview(client: ApiClient, sessionId: string, body: RerequestReviewBody): Promise<void> {
	const { error, response } = await client.POST("/api/v1/sessions/{sessionId}/reviews/rerequest", { ...session(sessionId), body });
	if (error || response?.ok === false) failRequest(error, response, "Unable to request re-review");
}

export async function resolveSessionReviewComment(client: ApiClient, sessionId: string, body: ResolveReviewCommentBody): Promise<void> {
	const { error, response } = await client.POST("/api/v1/sessions/{sessionId}/reviews/comments/resolve", { ...session(sessionId), body });
	if (error || response?.ok === false) failRequest(error, response, "Unable to resolve review comment");
}

export async function sendReviewFeedback(client: ApiClient, sessionId: string, ref: ReviewFeedbackRef, fallback?: string): Promise<void> {
	const { error, response } = await client.POST("/api/v1/sessions/{sessionId}/review-feedback", { ...session(sessionId), body: ref });
	if (error || response?.ok === false) failRequest(error, response, fallback);
}
