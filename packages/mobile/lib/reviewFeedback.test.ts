import { describe, expect, it } from "vitest";
import type { ReviewRun } from "./api";
import { externalReviewFeedbackRef, inlineCommentFeedbackRef, reviewRunFeedbackRef, reviewRunsForPullRequest, reviewRunUrl } from "./reviewFeedback";

const run = (id: string, createdAt: string, prUrl = "https://github.com/tallpine/repo/pull/42"): ReviewRun => ({
	id, reviewId: "review", sessionId: "session", batchId: "batch", harness: "codex", triggerSource: "auto", prUrl,
	targetSha: "abcdef123456", status: "delivered", verdict: "approved", body: "Looks good.", githubReviewId: "99", createdAt,
	autoInjectReview: true,
});

describe("mobile review feedback", () => {
	it("returns every run for the selected PR in newest-first order", () => {
		expect(reviewRunsForPullRequest([run("old", "2026-01-01"), run("other", "2026-03-01", "https://example.com/2"), run("new", "2026-02-01")], "https://github.com/tallpine/repo/pull/42").map((item) => item.id)).toEqual(["new", "old"]);
	});

	it("builds the exact GitHub review URL", () => {
		expect(reviewRunUrl(run("one", "2026-01-01"))).toBe("https://github.com/tallpine/repo/pull/42#pullrequestreview-99");
	});

	// The daemon composes the worker text; the phone only names what to send.
	it("references a review run, an external review and an inline comment instead of sending text", () => {
		const pr = "https://github.com/tallpine/repo/pull/42";
		expect(reviewRunFeedbackRef(run("one", "2026-01-01"))).toEqual({ kind: "review_run", reviewRunId: "one" });
		const review = { reviewerId: "maya", verdict: "changes_requested", body: "Fix this.", submittedAt: "now", autoInjectReview: false } as const;
		expect(externalReviewFeedbackRef({ ...review, reviewUrl: `${pr}#pullrequestreview-7` }, pr)).toEqual({ kind: "external_review", prUrl: pr, reviewUrl: `${pr}#pullrequestreview-7` });
		expect(externalReviewFeedbackRef(review, pr)).toBeNull();
		const comment = { file: "app.ts", line: 12, body: "Cover this.", url: "https://example.com/c", autoInjectReview: false };
		expect(inlineCommentFeedbackRef({ ...comment, id: "c-9" }, pr)).toEqual({ kind: "inline_comment", prUrl: pr, commentId: "c-9" });
		expect(inlineCommentFeedbackRef(comment, pr)).toEqual({ kind: "inline_comment", prUrl: pr, commentUrl: "https://example.com/c" });
	});
});
