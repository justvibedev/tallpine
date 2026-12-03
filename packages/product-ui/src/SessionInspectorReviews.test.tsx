import { ExternalLink, expandFirstReviewGroup, reviewLabels, setRenderedOverflow } from "./test/session-inspector-fixtures";
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { InspectorReviewsView } from "./session-inspector/InspectorReviewsView";

describe("portable inspector presentations", () => {
  it("owns grouped review disclosure while the host supplies markdown and assets", () => {
    const renderAvatar = vi.fn((harness: string) => (
      <span data-testid="avatar">{harness}</span>
    ));
    const renderMarkdown = vi.fn((body: string) => <p>{body}</p>);
    render(
      <InspectorReviewsView
        externalLink={ExternalLink}
        groups={[
          {
            tallpineState: {
              notInjected: true,
              runs: [
                {
                  body: "Looks good.",
                  createdAtLabel: "5m ago",
                  harness: "codex",
                  id: "run-1",
                  status: "delivered",
                  url: "https://example.com/review",
                  verdict: { label: "Approved", tone: "success" },
                },
              ],
            },
            github: {
              entries: [
                {
                  body: "Ship it.",
                  id: "github-review-1",
                  isBot: true,
                  reviewerId: "review-bot",
                  submittedAt: "2026-08-09T10:00:00Z",
                  submittedAtLabel: "5m ago",
                  verdict: { label: "Approved", tone: "success" },
                },
              ],
              unresolved: 0,
              unresolvedBy: [],
            },
            meta: "#12 · 5m ago",
            number: 12,
            title: "Portable inspector",
            verdict: { label: "Approved", tone: "success" },
          },
        ]}
        isLoading={false}
        labels={reviewLabels}
        renderAvatar={renderAvatar}
        renderMarkdown={renderMarkdown}
      />,
    );

    const row = screen.getByTestId("review-pr-row");
    expect(row).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("Looks good.")).not.toBeInTheDocument();
    expect(screen.queryByText("Ship it.")).not.toBeInTheDocument();
    fireEvent.click(row);
    expect(row).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("Looks good.")).toBeInTheDocument();
    expect(screen.getByText("Ship it.")).toBeInTheDocument();
    expect(screen.queryByRole("button", {
      name: /review-bot.*Approved/,
    })).not.toBeInTheDocument();
    const githubSummary = screen
      .getByText("Ship it.")
      .closest('[data-testid="github-review-summary"]');
    expect(githubSummary).toBeInTheDocument();
    expect(githubSummary).toHaveClass("select-text");
    expect(screen.queryByText("Not injected")).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "View on PR" })).not.toBeInTheDocument();
    expect(renderAvatar).toHaveBeenCalledWith("codex");
    expect(renderMarkdown).toHaveBeenCalledTimes(2);
  });

  it("shows the newest GitHub review when history prepends", () => {
    const olderBody = "Older review";
    const newerBody = "Newer review";
    const olderReview = {
      body: olderBody,
      id: "github-review-old",
      reviewerId: "ada",
      submittedAt: "2026-08-09T10:00:00Z",
      submittedAtLabel: "10m ago",
      verdict: { label: "Changes requested", tone: "danger" as const },
    };
    const group = (entries: (typeof olderReview)[]) => [
      {
        github: { entries, unresolved: 0, unresolvedBy: [] },
        meta: "#12",
        number: 12,
        title: "Portable inspector",
      },
    ];
    const view = (entries: (typeof olderReview)[]) => (
      <InspectorReviewsView
        externalLink={ExternalLink}
        groups={group(entries)}
        isLoading={false}
        labels={reviewLabels}
        renderAvatar={() => null}
        renderMarkdown={(body) => <p>{body}</p>}
      />
    );
    const { rerender } = render(view([olderReview]));
    expandFirstReviewGroup();
    expect(screen.getByText(olderBody)).toBeInTheDocument();

    rerender(
      view([
        {
          ...olderReview,
          body: newerBody,
          id: "github-review-new",
          reviewerId: "grace",
          submittedAt: "2026-08-09T11:00:00Z",
          submittedAtLabel: "Now",
        },
        olderReview,
      ]),
    );

    const cards = screen.getAllByTestId("github-review-card");
    expect(within(cards[0]).getByText("grace")).toBeInTheDocument();
    expect(within(cards[0]).getByText(newerBody)).toBeInTheDocument();
  });

  it("keeps external review actions in the header without toggling nested comments", () => {
    const onRequestRereview = vi.fn();
    render(
      <InspectorReviewsView
        externalLink={ExternalLink}
        groups={[
          {
            github: {
              entries: [
                {
                  body: "Please take another pass after fixes land.",
                  canRequestRereview: true,
                  id: "github-review-1",
                  pullRequestUrl: "https://example.com/pull/12",
                  reviewerId: "maya",
                  resolvedComments: [{ body: "Already addressed.", resolved: true }],
                  reviewUrl: "https://example.com/review",
                  submittedAt: "2026-08-09T10:00:00Z",
                  submittedAtLabel: "1h ago",
                  verdict: { label: "Changes requested", tone: "danger" },
                },
              ],
              unresolved: 0,
              unresolvedBy: [],
            },
            meta: "#12",
            number: 12,
            title: "Portable inspector",
          },
        ]}
        isLoading={false}
        labels={reviewLabels}
        onRequestRereview={onRequestRereview}
        renderAvatar={() => null}
        renderMarkdown={(body) => <p>{body}</p>}
      />,
    );

    expandFirstReviewGroup();
    expect(screen.getByText("Please take another pass after fixes land.")).toBeInTheDocument();
    const reviewToggle = screen.getByRole("button", { name: /maya.*Changes requested/i });
    const actionMenu = screen.getByRole("button", { name: "Review actions" });
    const externalReview = screen.getByTestId("github-review-card");
    expect(screen.getByTestId("external-review-header")).toContainElement(actionMenu);
    expect(reviewToggle).not.toContainElement(actionMenu);
    expect(within(externalReview).queryByRole("button", { name: "Show more" })).not.toBeInTheDocument();
    expect(reviewToggle).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(actionMenu);
    expect(screen.getByRole("link", { name: "Open in System Browser" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Request to re-review PR" }));
    expect(onRequestRereview).toHaveBeenCalledWith(
      expect.objectContaining({ id: "github-review-1", reviewerId: "maya" }),
    );
    expect(reviewToggle).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("Resolved comments · 1")).not.toBeInTheDocument();
    fireEvent.click(reviewToggle);
    expect(reviewToggle).toHaveAttribute("aria-expanded", "true");
    expect(within(externalReview).queryByRole("button", { name: "Show less" })).not.toBeInTheDocument();
    expect(screen.getByText("Resolved comments · 1")).toBeInTheDocument();
  });

  it("does not offer re-review for an approved external review", () => {
    render(
      <InspectorReviewsView
        externalLink={ExternalLink}
        groups={[
          {
            github: {
              entries: [
                {
                  body: "Looks good.",
                  id: "github-review-approved",
                  reviewerId: "maya",
                  reviewUrl: "https://example.com/review",
                  submittedAt: "2026-08-09T10:00:00Z",
                  submittedAtLabel: "1h ago",
                  verdict: { label: "Approved", tone: "success" },
                },
              ],
              unresolved: 0,
              unresolvedBy: [],
            },
            meta: "#12",
            number: 12,
            title: "Portable inspector",
          },
        ]}
        isLoading={false}
        labels={reviewLabels}
        onRequestRereview={vi.fn()}
        renderAvatar={() => null}
        renderMarkdown={(body) => <p>{body}</p>}
      />,
    );

    expect(
      screen.queryByRole("button", { name: "Request to re-review PR" }),
    ).not.toBeInTheDocument();
  });

  it("shows unresolved inline review comments inside each reviewer dropdown", async () => {
    const onResolveInlineComment = vi.fn().mockResolvedValue(undefined);
    const onSendInlineComment = vi.fn().mockResolvedValue(undefined);
    const onViewInlineCommentInFile = vi.fn();
    render(
      <InspectorReviewsView
        externalLink={ExternalLink}
        groups={[
          {
            github: {
              entries: [
                {
                  body: "Please address the inline notes before merge.",
                  id: "github-review-1",
                  reviewerId: "maya",
                  reviewUrl: "https://example.com/review",
                  submittedAt: "2026-08-09T10:00:00Z",
                  submittedAtLabel: "1h ago",
                  verdict: { label: "Commented", tone: "neutral" },
                  inlineComments: [
                    {
                      body: "This branch leaks the resize listener on unmount.",
                      autoInjectReview: false,
                      file: "src/panel.tsx",
                      line: 42,
                      url: "https://example.com/comment",
                    },
                    {
                      body: "This was sent to the worker already.",
                      autoInjectReview: true,
                      url: "https://example.com/comment-sent",
                    },
                  ],
                },
              ],
              unresolved: 2,
              unresolvedBy: [
                {
                  count: 2,
                  links: [
                    {
                      body: "This branch leaks the resize listener on unmount.",
                      autoInjectReview: false,
                      file: "src/panel.tsx",
                      line: 42,
                      url: "https://example.com/comment",
                    },
                    {
                      body: "This was sent to the worker already.",
                      autoInjectReview: true,
                      url: "https://example.com/comment-sent",
                    },
                  ],
                  reviewerId: "maya",
                  reviewUrl: "https://example.com/review",
                },
              ],
            },
            meta: "#12 · 2 unresolved",
            number: 12,
            title: "Portable inspector",
          },
        ]}
        isLoading={false}
        labels={reviewLabels}
        onResolveInlineComment={onResolveInlineComment}
        onSendInlineComment={onSendInlineComment}
        onViewInlineCommentInFile={onViewInlineCommentInFile}
        renderAvatar={() => null}
        renderMarkdown={(body) => <p>{body}</p>}
      />,
    );

    expect(
      screen.queryByTestId("github-inline-comments"),
    ).not.toBeInTheDocument();
    expandFirstReviewGroup();
    expect(
      screen.getByRole("button", { name: /maya.*Commented/i }),
    ).toHaveAttribute("aria-expanded", "false");
    expect(
      screen.queryByText("This branch leaks the resize listener on unmount."),
    ).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /maya.*Commented/i }));
    expect(screen.getByTestId("github-inline-comments")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Open comments · 2" })).toBeInTheDocument();
    expect(screen.getByText("#12 · 2 unresolved")).toBeInTheDocument();
    expect(screen.getByText("src/panel.tsx:42")).toBeInTheDocument();
    expect(
      screen.getByText("This branch leaks the resize listener on unmount."),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Send to worker agent" }),
    ).not.toBeInTheDocument();
    fireEvent.click(screen.getAllByRole("button", { name: "Comment actions" })[0]!);
    fireEvent.click(
      screen.getByRole("button", { name: "Send to worker agent" }),
    );
    expect(onSendInlineComment).toHaveBeenCalledWith(
      expect.objectContaining({
        body: "This branch leaks the resize listener on unmount.",
        file: "src/panel.tsx",
        line: 42,
        reviewerId: "maya",
        url: "https://example.com/comment",
      }),
    );
    await waitFor(() => {
      const sentStatuses = screen.getAllByRole("status", {
        name: "Sent to worker agent",
      });
      expect(sentStatuses).toHaveLength(2);
      expect(sentStatuses[0]).toHaveClass("text-success");
      expect(sentStatuses[0]).toHaveAttribute("title", "Sent to worker agent");
    });
    fireEvent.click(screen.getAllByRole("button", { name: "Comment actions" })[0]!);
    fireEvent.click(screen.getByRole("button", { name: "Resolve comment" }));
    expect(onResolveInlineComment).toHaveBeenCalledWith(
      expect.objectContaining({
        body: "This branch leaks the resize listener on unmount.",
        file: "src/panel.tsx",
        line: 42,
        reviewerId: "maya",
        url: "https://example.com/comment",
      }),
    );
    await waitFor(() => expect(screen.getByText("Resolved")).toBeInTheDocument());
    fireEvent.click(screen.getByRole("button", { name: "View in file" }));
    expect(onViewInlineCommentInFile).toHaveBeenCalledWith(
      expect.objectContaining({ file: "src/panel.tsx", line: 42 }),
    );
    expect(screen.getByRole("link", { name: "Open on GitHub" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Copy comment link" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Copy file path" })).not.toBeInTheDocument();
  });

  it("surfaces inline review comment send failures", async () => {
    const onSendInlineComment = vi
      .fn()
      .mockRejectedValue(new Error("send failed"));
    render(
      <InspectorReviewsView
        externalLink={ExternalLink}
        groups={[
          {
            github: {
              entries: [
                {
                  body: undefined,
                  id: "unresolved-maya",
                  inlineComments: [
                    {
                      body: "Please tighten this spacing.",
                      autoInjectReview: false,
                      url: "https://example.com/comment",
                    },
                  ],
                  reviewerId: "maya",
                  reviewUrl: "https://example.com/review",
                  submittedAt: "",
                  submittedAtLabel: "",
                  verdict: { label: "Commented", tone: "neutral" },
                },
              ],
              unresolved: 1,
              unresolvedBy: [
                {
                  count: 1,
                  links: [
                    {
                      body: "Please tighten this spacing.",
                      autoInjectReview: false,
                      url: "https://example.com/comment",
                    },
                  ],
                  reviewerId: "maya",
                },
              ],
            },
            meta: "#12 · 1 unresolved",
            number: 12,
            title: "Portable inspector",
          },
        ]}
        isLoading={false}
        labels={reviewLabels}
        onSendInlineComment={onSendInlineComment}
        renderAvatar={() => null}
        renderMarkdown={(body) => <p>{body}</p>}
      />,
    );

    expandFirstReviewGroup();
    fireEvent.click(screen.getByRole("button", { name: /maya.*Commented/i }));
    fireEvent.click(screen.getByRole("button", { name: "Comment actions" }));
    fireEvent.click(
      screen.getByRole("button", { name: "Send to worker agent" }),
    );

    await waitFor(() =>
      expect(screen.getByText("Unable to send. Retry.")).toHaveClass(
        "text-error",
      ),
    );
    fireEvent.click(screen.getByRole("button", { name: "Comment actions" }));
    expect(
      screen.getByRole("button", { name: "Send to worker agent" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("status", { name: "Sent to worker agent" }),
    ).not.toBeInTheDocument();
  });

  it("keeps resolved comments collapsed until requested", () => {
    render(
      <InspectorReviewsView
        externalLink={ExternalLink}
        groups={[
          {
            github: {
              entries: [
                {
                  body: undefined,
                  id: "review-maya",
                  inlineComments: [],
                  resolvedComments: [
                    {
                      body: "This resolved note stays hidden by default.",
                      file: "src/panel.tsx",
                      line: 8,
                      resolved: true,
                      url: "https://example.com/comment",
                    },
                  ],
                  reviewerId: "maya",
                  reviewUrl: "https://example.com/review",
                  submittedAt: "",
                  submittedAtLabel: "",
                  verdict: { label: "Commented", tone: "neutral" },
                },
              ],
              unresolved: 0,
              unresolvedBy: [],
            },
            meta: "#12",
            number: 12,
            title: "Portable inspector",
          },
        ]}
        isLoading={false}
        labels={reviewLabels}
        renderAvatar={() => null}
        renderMarkdown={(body) => <p>{body}</p>}
      />,
    );

    expandFirstReviewGroup();
    fireEvent.click(screen.getByRole("button", { name: /maya.*Commented/i }));
    expect(screen.getByText("Resolved comments · 1")).toBeInTheDocument();
    expect(
      screen.queryByText("This resolved note stays hidden by default."),
    ).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Resolved comments · 1" }));
    expect(
      screen.getByText("This resolved note stays hidden by default."),
    ).toBeInTheDocument();
  });

  it("tracks URL-less inline comments independently when they share a review URL", async () => {
    const onSendInlineComment = vi.fn().mockResolvedValue(undefined);
    render(
      <InspectorReviewsView
        externalLink={ExternalLink}
        groups={[
          {
            github: {
              entries: [
                {
                  body: undefined,
                  id: "unresolved-maya",
                  inlineComments: [
                    {
                      body: "Fix the first comment.",
                      autoInjectReview: false,
                      file: "src/panel.tsx",
                      line: 10,
                    },
                    {
                      body: "Fix the second comment.",
                      autoInjectReview: false,
                      file: "src/panel.tsx",
                      line: 20,
                    },
                  ],
                  reviewerId: "maya",
                  reviewUrl: "https://example.com/review",
                  submittedAt: "",
                  submittedAtLabel: "",
                  verdict: { label: "Commented", tone: "neutral" },
                },
              ],
              unresolved: 2,
              unresolvedBy: [
                {
                  count: 2,
                  links: [
                    {
                      body: "Fix the first comment.",
                      autoInjectReview: false,
                      file: "src/panel.tsx",
                      line: 10,
                    },
                    {
                      body: "Fix the second comment.",
                      autoInjectReview: false,
                      file: "src/panel.tsx",
                      line: 20,
                    },
                  ],
                  reviewerId: "maya",
                  reviewUrl: "https://example.com/review",
                },
              ],
            },
            meta: "#12 · 2 unresolved",
            number: 12,
            title: "Portable inspector",
          },
        ]}
        isLoading={false}
        labels={reviewLabels}
        onSendInlineComment={onSendInlineComment}
        renderAvatar={() => null}
        renderMarkdown={(body) => <p>{body}</p>}
      />,
    );

    expandFirstReviewGroup();
    fireEvent.click(screen.getByRole("button", { name: /maya.*Commented/i }));
    const actionButtons = screen.getAllByRole("button", { name: "Comment actions" });
    fireEvent.click(actionButtons[0]!);
    fireEvent.click(screen.getByRole("button", { name: "Send to worker agent" }));

    await waitFor(() =>
      expect(
        screen.getByRole("status", { name: "Sent to worker agent" }),
      ).toBeInTheDocument(),
    );
    fireEvent.click(actionButtons[1]!);
    expect(
      screen.getAllByRole("button", { name: "Send to worker agent" }),
    ).toHaveLength(1);
    expect(onSendInlineComment).toHaveBeenCalledTimes(1);
    expect(onSendInlineComment).toHaveBeenCalledWith(
      expect.objectContaining({
        body: "Fix the first comment.",
        file: "src/panel.tsx",
        line: 10,
        reviewerId: "maya",
        url: "https://example.com/review",
      }),
    );
  });

  it("shows summary expansion only when the rendered four-line clamp overflows", async () => {
    render(
      <InspectorReviewsView
        externalLink={ExternalLink}
        groups={[{
          tallpineState: {
            runs: [{
              body: "A rendered Markdown summary whose fit depends on the inspector width.",
              createdAtLabel: "Now",
              harness: "codex",
              id: "run-overflow",
              status: "complete",
              verdict: { label: "Approved", tone: "success" },
            }],
          },
          meta: "#12",
          number: 12,
          title: "Measured overflow",
        }]}
        isLoading={false}
        labels={reviewLabels}
        renderAvatar={() => null}
        renderMarkdown={(body) => <p>{body}</p>}
      />,
    );

    expandFirstReviewGroup();
    const summary = screen.getByTestId("review-run-summary");
    setRenderedOverflow(summary, "vertical", false);
    expect(screen.queryByRole("button", { name: "Show more" })).not.toBeInTheDocument();

    setRenderedOverflow(summary, "vertical", true);
    expect(await screen.findByRole("button", { name: "Show more" })).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Show more" }));
    expect(summary).not.toHaveClass("line-clamp-4");
    fireEvent.click(screen.getByRole("button", { name: "Show less" }));
    expect(summary).toHaveClass("line-clamp-4");

    setRenderedOverflow(summary, "vertical", false);
    await waitFor(() => expect(screen.queryByRole("button", { name: "Show more" })).not.toBeInTheDocument());
  });

  it("makes an inline comment expandable only when its preview is multiline or rendered-truncated", async () => {
    render(
      <InspectorReviewsView
        externalLink={ExternalLink}
        groups={[{
          github: {
            entries: [{
              id: "review-comments",
              inlineComments: [{ body: "A short comment", file: "src/panel.tsx", line: 42 }],
              reviewerId: "maya",
              submittedAt: "2026-08-09T10:00:00Z",
              submittedAtLabel: "Now",
              verdict: { label: "Commented", tone: "neutral" },
            }],
            unresolved: 1,
            unresolvedBy: [],
          },
          meta: "#12",
          number: 12,
          title: "Measured comment overflow",
        }]}
        isLoading={false}
        labels={reviewLabels}
        renderAvatar={() => null}
        renderMarkdown={(body) => <p>{body}</p>}
      />,
    );

    expandFirstReviewGroup();
    fireEvent.click(screen.getByRole("button", { name: /maya.*Commented/i }));
    const preview = screen.getByText("A short comment");
    setRenderedOverflow(preview, "horizontal", false);
    expect(preview.closest('[role="button"]')).toBeNull();

    setRenderedOverflow(preview, "horizontal", true);
    await waitFor(() => expect(preview.closest('[role="button"]')).toHaveAttribute("aria-expanded", "false"));
    fireEvent.click(preview);
    expect(preview.closest('[role="button"]')).toHaveAttribute("aria-expanded", "true");
  });

  it("offers Tallpine browser, system browser, and worker-send actions for summaries", async () => {
    const onOpenInTallpineBrowser = vi.fn();
    const onSendReviewSummary = vi.fn().mockResolvedValue(undefined);
    render(
      <InspectorReviewsView
        externalLink={ExternalLink}
        groups={[{
          tallpineState: {
            runs: [{
              body: "Please update the validation and tests.",
              createdAtLabel: "Now",
              harness: "codex",
              id: "run-actions",
              status: "complete",
              url: "https://github.com/example/repo/pull/12#pullrequestreview-1",
              verdict: { label: "Changes requested", tone: "danger" },
            }],
          },
          meta: "#12",
          number: 12,
          title: "Summary actions",
        }]}
        isLoading={false}
        labels={reviewLabels}
        onOpenInTallpineBrowser={onOpenInTallpineBrowser}
        onSendReviewSummary={onSendReviewSummary}
        renderAvatar={() => null}
        renderMarkdown={(body) => <p>{body}</p>}
      />,
    );

    expandFirstReviewGroup();
    const reviewActions = screen.getByRole("button", { name: "Review actions" });
    expect(reviewActions).toHaveClass("border");
    fireEvent.click(reviewActions);
    const sendAction = screen.getByRole("button", { name: "Send to worker agent" });
    expect(sendAction.parentElement?.firstElementChild).toBe(sendAction);
    expect(screen.getByRole("link", { name: "Open in System Browser" })).toBeInTheDocument();
    fireEvent.pointerDown(document.body);
    expect(screen.queryByRole("link", { name: "Open in System Browser" })).not.toBeInTheDocument();
    fireEvent.click(reviewActions);
    fireEvent.click(screen.getByRole("button", { name: "Open in Tallpine Browser" }));
    expect(onOpenInTallpineBrowser).toHaveBeenCalledWith("https://github.com/example/repo/pull/12#pullrequestreview-1");
    expect(screen.getByRole("link", { name: "Open in System Browser" })).toHaveAttribute(
      "href",
      "https://github.com/example/repo/pull/12#pullrequestreview-1",
    );
    fireEvent.click(screen.getByRole("button", { name: "Send to worker agent" }));
    await waitFor(() => expect(onSendReviewSummary).toHaveBeenCalledWith(expect.objectContaining({
      body: "Please update the validation and tests.",
      reviewRunId: "run-actions",
      source: "agent",
    })));
    expect(await screen.findByRole("button", { name: "Sent to worker agent" })).toBeDisabled();
  });
});
