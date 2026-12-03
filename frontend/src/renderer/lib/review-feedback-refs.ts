import type { InspectorInlineComment, InspectorReviewSummaryAction } from "@tallpine/product-ui";
import type { ReviewFeedbackRef } from "@tallpine/shared/client/reviews";

/* Builds the reference the daemon composes review feedback from (sent with
 * sendReviewFeedback in @tallpine/shared/client/reviews). */

export function reviewSummaryFeedbackRef(summary: InspectorReviewSummaryAction): ReviewFeedbackRef {
	if (summary.source === "agent") return { kind: "review_run", reviewRunId: summary.reviewRunId };
	return { kind: "external_review", prUrl: summary.pullRequestUrl, reviewUrl: summary.reviewUrl };
}

/**
 * The comment's stored id when the summary carries it: a comment without a URL of
 * its own shows its review's URL, which would not find it.
 */
export function inlineCommentFeedbackRef(comment: InspectorInlineComment): ReviewFeedbackRef {
	if (comment.commentId) return { kind: "inline_comment", prUrl: comment.pullRequestUrl, commentId: comment.commentId };
	return { kind: "inline_comment", prUrl: comment.pullRequestUrl, commentUrl: comment.url };
}
