import { fireEvent, screen } from "@testing-library/react";
import type { InspectorReviewLabels } from "../session-inspector/review-types";
import type { ExternalLinkProps } from "../external-link";

export function ExternalLink({
  ariaLabel,
  children,
  stopPropagation,
  ...props
}: ExternalLinkProps) {
  return (
    <a
      {...props}
      aria-label={ariaLabel}
      onClick={stopPropagation ? (event) => event.stopPropagation() : undefined}
    >
      {children}
    </a>
  );
}

export function setRenderedOverflow(
  element: HTMLElement,
  axis: "horizontal" | "vertical",
  overflowing: boolean,
) {
  if (axis === "vertical") {
    Object.defineProperties(element, {
      clientHeight: { configurable: true, value: 64 },
      scrollHeight: { configurable: true, value: overflowing ? 96 : 64 },
    });
  } else {
    Object.defineProperties(element, {
      clientWidth: { configurable: true, value: 240 },
      scrollWidth: { configurable: true, value: overflowing ? 320 : 240 },
    });
  }
  fireEvent(window, new Event("resize"));
}

export function expandFirstReviewGroup() {
  const row = screen.getAllByTestId("review-pr-row")[0]!;
  if (row.getAttribute("aria-expanded") === "false") fireEvent.click(row);
  return row;
}

export const tabs = [
  { id: "summary" as const, icon: <svg />, label: "Summary" },
  { id: "reviews" as const, icon: <svg />, label: "Reviews" },
  { badge: true, id: "browser" as const, icon: <svg />, label: "Browser" },
  {
    displayLabel: "2 Files",
    id: "files" as const,
    icon: <svg />,
    label: "Files",
  },
];

export const reviewLabels: InspectorReviewLabels = {
  tallpineSource: "Tallpine",
  bot: "Bot",
  earlierPass: "Earlier pass",
  githubSource: "On GitHub",
  loadingReviews: "Loading reviews",
  loadMoreReviews: (count) => `Load ${count} more`,
  noPastReviewSummaries: "No summaries",
  notInjected: "Not injected",
  openComments: "Open comments",
  openInTallpineBrowser: "Open in Tallpine Browser",
  openInSystemBrowser: "Open in System Browser",
  openInlineComments: (count) => `${count} open comments`,
  requestRereviewPR: "Request to re-review PR",
  reviewActions: "Review actions",
  reviews: "Reviews",
  reviewedAt: (time) => `Reviewed ${time}`,
  resolvedComments: (count) => `Resolved comments · ${count}`,
  rereviewRequested: "Asked for re-review",
  rereviewRequestFailed: "Unable to request re-review",
  resolveComment: "Resolve comment",
  resolvedReview: "Resolved",
  resolveReviewFailed: "Unable to resolve. Retry.",
  sendToWorkerAgent: "Send to worker agent",
  sentToWorkerAgent: "Sent to worker agent",
  sendToWorkerAgentError: "Unable to send. Retry.",
  workerAgentWorkingOnFeedback: "Worker agent is working on this feedback.",
  showLatestReviewOnly: "Show latest only",
  showLess: "Show less",
  showMore: "Show more",
  commentNumber: (number) => `Comment ${number}`,
  unresolvedCount: (count) => `${count} unresolved`,
  viewInFile: "View in file",
  viewInFileWorkInProgress: "View in file is coming soon.",
  viewOnPR: "View on PR",
};
