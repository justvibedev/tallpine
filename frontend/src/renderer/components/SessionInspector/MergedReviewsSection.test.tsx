import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { SessionPRSummary } from "../../hooks/useSessionScmSummary";
import { reviewSummaryFeedbackRef } from "../../lib/review-feedback-refs";
import type { WorkspaceSession } from "../../types/workspace";
import { MergedReviewsSection } from "./MergedReviewsSection";

const { getMock, postMock } = vi.hoisted(() => ({ getMock: vi.fn(), postMock: vi.fn() }));

vi.mock("../../lib/host-clients", () => ({
	clientForSessionHost: () => ({ GET: getMock, POST: postMock }),
}));

const prUrl = "https://github.com/o/r/pull/12";
const reviewUrl = `${prUrl}#pullrequestreview-5`;
const commentUrl = `${prUrl}#discussion_r1`;
const session = { id: "sess-1", mode: "chat", status: "working", prs: [] } as unknown as WorkspaceSession;

const githubPR = {
	number: 12,
	url: prUrl,
	htmlUrl: prUrl,
	title: "Panel fix",
	author: "worker",
	review: {
		reviews: [{ reviewerId: "maya", verdict: "changes_requested", body: "Please fix the listener.", reviewUrl, submittedAt: "2026-11-26T10:00:00Z", autoInjectReview: false }],
		unresolvedBy: [{ reviewerId: "maya", count: 2, reviewUrl, links: [
			{ id: "c-1", url: commentUrl, file: "src/panel.tsx", line: 42, body: "Leaks on unmount.", autoInjectReview: false },
			{ id: "c-2", file: "src/panel.tsx", line: 50, body: "No link of its own.", autoInjectReview: false },
		] }],
		resolvedBy: [],
	},
} as unknown as SessionPRSummary;

function renderSection() {
	render(
		<QueryClientProvider client={new QueryClient()}>
			<MergedReviewsSection githubPRs={[githubPR]} isLoading={false} reviewStates={[]} runs={[]} session={session} />
		</QueryClientProvider>,
	);
	const row = screen.getAllByTestId("review-pr-row")[0]!;
	if (row.getAttribute("aria-expanded") === "false") fireEvent.click(row);
	fireEvent.click(screen.getByRole("button", { name: /maya/i }));
}

function feedbackPosts() {
	return postMock.mock.calls.filter(([path]) => path === "/api/v1/sessions/{sessionId}/review-feedback");
}

describe("MergedReviewsSection send to worker", () => {
	beforeEach(() => {
		getMock.mockReset().mockResolvedValue({ data: undefined, error: undefined });
		postMock.mockReset().mockResolvedValue({ data: { ok: true }, error: undefined });
	});

	it("sends an inline comment as a reference, never as composed text", async () => {
		renderSection();
		fireEvent.click(screen.getAllByRole("button", { name: "Comment actions" })[0]!);
		fireEvent.click(screen.getByRole("button", { name: "Send to worker agent" }));
		await waitFor(() => expect(feedbackPosts()).toHaveLength(1));
		expect(feedbackPosts()[0]![1]).toEqual({
			params: { path: { sessionId: "sess-1" } },
			body: { kind: "inline_comment", prUrl, commentId: "c-1" },
		});
		expect(postMock.mock.calls.map(([path]) => path)).not.toContain("/api/v1/sessions/{sessionId}/conversation/messages");
		expect(postMock.mock.calls.map(([path]) => path)).not.toContain("/api/v1/sessions/{sessionId}/send");
	});

	// The card shows the review's URL for a comment without its own; the stored
	// id still names the comment, so sending it does not 404.
	it("sends a comment without its own URL by its stored id", async () => {
		renderSection();
		fireEvent.click(screen.getAllByRole("button", { name: "Comment actions" })[1]!);
		fireEvent.click(screen.getByRole("button", { name: "Send to worker agent" }));
		await waitFor(() => expect(feedbackPosts()).toHaveLength(1));
		expect(feedbackPosts()[0]![1]).toMatchObject({ body: { kind: "inline_comment", prUrl, commentId: "c-2" } });
	});

	it("sends an external review summary as a reference", async () => {
		renderSection();
		fireEvent.click(screen.getAllByRole("button", { name: "Review actions" })[0]!);
		fireEvent.click(screen.getByRole("button", { name: "Send to worker agent" }));
		await waitFor(() => expect(feedbackPosts()).toHaveLength(1));
		expect(feedbackPosts()[0]![1]).toEqual({
			params: { path: { sessionId: "sess-1" } },
			body: { kind: "external_review", prUrl, reviewUrl },
		});
	});

	it("maps a Tallpine review run summary to its run id", () => {
		expect(reviewSummaryFeedbackRef({ body: "Fix it.", reviewerId: "codex", reviewRunId: "run-1", source: "agent", url: reviewUrl }))
			.toEqual({ kind: "review_run", reviewRunId: "run-1" });
	});
});
