import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";


import { killSessionReviewer, requestSessionRereview, resolveSessionReviewComment, sendReviewFeedback, switchSessionReviewer, triggerSessionReview } from "@tallpine/shared/client/reviews";
import type { ReviewRun } from "./api";
import { inlineCommentFeedbackRef, reviewRunFeedbackRef } from "./reviewFeedback";
import { ApiError, getSessionPR, mergeSessionPR } from "./api";
import { apiClient } from "./api/http";
import type { ServerConfig } from "./config";

const cfg: ServerConfig = { host: "tallpine.test", httpPort: "3011", muxPort: "3011", secure: true, password: "secret12" };

describe("mobile review action API", () => {
	beforeEach(() => vi.stubGlobal("fetch", vi.fn()));
	afterEach(() => vi.unstubAllGlobals());

	it("switches the session reviewer and returns the updated review state", async () => {
		vi.mocked(fetch).mockResolvedValue(response({
			reviewerHandleId: "review-2",
			reviewerHarness: "codex",
			reviews: [{ prNumber: 42, status: "needs_review" }],
			runs: [],
		}));

		const result = await switchSessionReviewer(apiClient(cfg), "worker/1", { harness: "codex", agentConfig: { model: "gpt-5", effort: "high" } });

		expect(result).toMatchObject({ reviewerHandleId: "review-2", reviewerHarness: "codex" });
		expect(requests()).toEqual([[
			"https://tallpine.test:3011/api/v1/sessions/worker%2F1/reviews/switch",
			"POST",
			JSON.stringify({ harness: "codex", agentConfig: { model: "gpt-5", effort: "high" } }),
		]]);
	});

	it("merges a PR fenced to the head commit on screen, like desktop", async () => {
		vi.mocked(fetch).mockResolvedValue(response({ merged: true }));
		const sha = "a".repeat(40);

		await mergeSessionPR(cfg, { number: 12, url: "https://github.com/acme/repo/pull/12", headSha: sha });

		expect(requests()).toEqual([[
			"https://tallpine.test:3011/api/v1/prs/12/merge",
			"POST",
			JSON.stringify({ prUrl: "https://github.com/acme/repo/pull/12", expectedHeadSha: sha }),
		]]);
	});

	it("refuses to merge without a head commit to fence to", async () => {
		await expect(mergeSessionPR(cfg, { number: 12, url: "https://github.com/acme/repo/pull/12" })).rejects.toThrow("no head commit");
		expect(fetch).not.toHaveBeenCalled();
	});

	it("can clear the reviewer override without sending an empty harness", async () => {
		vi.mocked(fetch).mockResolvedValue(response({ reviewerHandleId: "", reviews: [], runs: [] }));

		await switchSessionReviewer(apiClient(cfg), "worker-1", {});

		expect(requests()[0]?.[2]).toBe("{}");
	});

	it("reports when the daemon reused an already-reviewed commit", async () => {
		vi.mocked(fetch).mockResolvedValue(response({ created: false, reviewerHandleId: "review-2", reviews: [], runs: [] }));

		const result = await triggerSessionReview(apiClient(cfg), "worker/1");

		expect(result.data).toMatchObject({ created: false });
	});

	it("kills the persistent reviewer and returns the authoritative state", async () => {
		vi.mocked(fetch).mockResolvedValue(response({ reviewerHandleId: "", reviewerHarness: "codex", reviews: [], runs: [] }));

		const result = await killSessionReviewer(apiClient(cfg), "worker/1");

		expect(result).toMatchObject({ reviewerHandleId: "", reviewerHarness: "codex" });
		expect(requests()).toEqual([[
			"https://tallpine.test:3011/api/v1/sessions/worker%2F1/reviews/kill",
			"POST",
			undefined,
		]]);
	});

	it("requests another external review for the selected pull request", async () => {
		vi.mocked(fetch).mockResolvedValue(response({ ok: true }));

		await requestSessionRereview(apiClient(cfg), "worker/1", { pullRequestUrl: "https://github.com/tallpine/repo/pull/42", reviewerId: "octocat" });

		expect(requests()).toEqual([[
			"https://tallpine.test:3011/api/v1/sessions/worker%2F1/reviews/rerequest",
			"POST",
			JSON.stringify({ pullRequestUrl: "https://github.com/tallpine/repo/pull/42", reviewerId: "octocat" }),
		]]);
	});

	it("resolves one review comment by its provider URL", async () => {
		vi.mocked(fetch).mockResolvedValue(response({ ok: true }));

		await resolveSessionReviewComment(apiClient(cfg), "worker/1", { pullRequestUrl: "https://github.com/tallpine/repo/pull/42", commentUrl: "https://github.com/tallpine/repo/pull/42#discussion_r1" });

		expect(requests()).toEqual([[
			"https://tallpine.test:3011/api/v1/sessions/worker%2F1/reviews/comments/resolve",
			"POST",
			JSON.stringify({ pullRequestUrl: "https://github.com/tallpine/repo/pull/42", commentUrl: "https://github.com/tallpine/repo/pull/42#discussion_r1" }),
		]]);
	});

	it("preserves daemon error details for review actions", async () => {
		vi.mocked(fetch).mockResolvedValue(response({ code: "REVIEWER_NOT_FOUND", message: "Reviewer is no longer eligible", requestId: "req-7" }, 422));

		const error = await requestSessionRereview(apiClient(cfg), "worker-1", { pullRequestUrl: "https://github.com/tallpine/repo/pull/42", reviewerId: "octocat" }).catch((value: unknown) => value);

		expect(error).toBeInstanceOf(ApiError);
		expect(error).toMatchObject({
			status: 422,
			code: "REVIEWER_NOT_FOUND",
			requestId: "req-7",
		});
	});

	it("preserves external review entries and comment links from session PR data", async () => {
		vi.mocked(fetch).mockResolvedValue(response({ prs: [{
			number: 42,
			review: {
				unresolvedBy: [{ reviewerId: "octocat", count: 1, links: [{ url: "https://github.com/tallpine/repo/pull/42#discussion_r1", file: "app.ts", line: 12, body: "Please cover this.", autoInjectReview: false }] }],
				resolvedBy: [{ reviewerId: "hubot", count: 1, links: [] }],
				reviews: [{ reviewerId: "octocat", verdict: "changes_requested", submittedAt: "2026-09-23T00:00:00Z", autoInjectReview: false }],
			},
		}] }));

		const [pr] = await getSessionPR(cfg, "worker-1");

		expect(pr.review.unresolvedBy[0]?.links[0]).toMatchObject({ file: "app.ts", line: 12 });
		expect(pr.review.resolvedBy?.[0]?.reviewerId).toBe("hubot");
		expect(pr.review.reviews?.[0]?.verdict).toBe("changes_requested");
	});
});

// "Send to worker" names the review; the daemon composes the agent-facing text.
describe("mobile review feedback send", () => {
	beforeEach(() => vi.stubGlobal("fetch", vi.fn()));
	afterEach(() => vi.unstubAllGlobals());

	it("posts a reference to the review-feedback endpoint, never the text", async () => {
		vi.mocked(fetch).mockImplementation(async () => response({ ok: true, outcome: "delivered" }));
		const run = { id: "run-7" } as ReviewRun;

		await sendReviewFeedback(apiClient(cfg), "worker/1", reviewRunFeedbackRef(run));
		await sendReviewFeedback(apiClient(cfg), "worker/1", inlineCommentFeedbackRef({ id: "c-9", autoInjectReview: false }, "https://github.com/tallpine/repo/pull/42"));

		expect(requests()).toEqual([
			["https://tallpine.test:3011/api/v1/sessions/worker%2F1/review-feedback", "POST", JSON.stringify({ kind: "review_run", reviewRunId: "run-7" })],
			["https://tallpine.test:3011/api/v1/sessions/worker%2F1/review-feedback", "POST", JSON.stringify({ kind: "inline_comment", prUrl: "https://github.com/tallpine/repo/pull/42", commentId: "c-9" })],
		]);
	});
});

function requests(): [unknown, string | undefined, unknown][] {
	return vi.mocked(fetch).mock.calls.map(([url, init]) => [url, init?.method, init?.body]);
}

function response(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });
}
