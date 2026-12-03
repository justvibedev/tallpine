import type { ReviewFeedbackRef } from "@tallpine/shared/client/reviews";
import type { PRReviewCommentLink, PRReviewEntry, ReviewRun } from "./api";

export function reviewRunsForPullRequest(runs: ReviewRun[], prUrl: string): ReviewRun[] {
	const byId = new Map<string, ReviewRun>();
	for (const run of runs) if (run.prUrl === prUrl && !byId.has(run.id)) byId.set(run.id, run);
	return [...byId.values()].sort((a, b) => b.createdAt.localeCompare(a.createdAt));
}

export function reviewRunUrl(run: ReviewRun): string | undefined {
	if (!run.githubReviewId || !run.prUrl) return undefined;
	return `${run.prUrl}#pullrequestreview-${run.githubReviewId}`;
}

/*
 * References for "Send to worker" (sendReviewFeedback in
 * @tallpine/shared/client/reviews): the daemon composes the agent-facing text
 * from the stored review, so the phone never sends the text itself.
 */

export function reviewRunFeedbackRef(run: ReviewRun): ReviewFeedbackRef {
	return { kind: "review_run", reviewRunId: run.id };
}

/** Null when the review has no URL of its own: the daemon finds an external review by it. */
export function externalReviewFeedbackRef(review: PRReviewEntry, prUrl: string): ReviewFeedbackRef | null {
	return review.reviewUrl ? { kind: "external_review", prUrl, reviewUrl: review.reviewUrl } : null;
}

/** The comment's stored id when known: a URL can be its review's, which would not find it. */
export function inlineCommentFeedbackRef(comment: PRReviewCommentLink, prUrl?: string): ReviewFeedbackRef {
	if (comment.id) return { kind: "inline_comment", prUrl, commentId: comment.id };
	return { kind: "inline_comment", prUrl, commentUrl: comment.url };
}
