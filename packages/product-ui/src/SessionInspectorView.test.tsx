import { ExternalLink, tabs } from "./test/session-inspector-fixtures";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { InspectorActivityTimelineView } from "./session-inspector/InspectorActivityTimeline";
import { InspectorPullRequestCardView } from "./session-inspector/InspectorPullRequestCard";
import { SessionInspectorShellView, SessionInspectorSummaryView } from "./session-inspector/InspectorShellView";

describe("SessionInspectorShellView", () => {
  it("lets side chat own its scrolling and composer padding", () => {
    render(<SessionInspectorShellView
      activeView="sideChat" ariaLabel="Session inspector" browserPoppedOut={false}
      sideChatView={<div data-testid="side-slot" />} tabs={tabs} onViewChange={vi.fn()}
    />);
    const body = screen.getByTestId("side-slot").parentElement;
    expect(body).toHaveClass("p-0", "overflow-hidden");
    expect(body).not.toHaveClass("p-3", "pb-4", "overflow-y-auto");
  });
  it("renders the artifacts view under its own tab", () => {
    const withArtifacts = [...tabs, { id: "artifacts" as const, icon: <svg />, label: "Artifacts" }];
    render(<SessionInspectorShellView
      activeView="artifacts" ariaLabel="Session inspector" browserPoppedOut={false}
      artifactsView={<div data-testid="artifacts-slot" />}
      tabs={withArtifacts} onViewChange={vi.fn()}
    />);
    const body = screen.getByTestId("artifacts-slot").parentElement;
    expect(body).toHaveClass("p-0", "overflow-hidden");
    expect(body).not.toHaveClass("overflow-y-auto");
    expect(screen.getByRole("tab", { name: "Artifacts" })).toHaveAttribute("aria-selected", "true");
  });
  it("preserves the tab semantics, responsive labels, badge, and host slots", () => {
    const onViewChange = vi.fn();
    const { rerender } = render(
      <SessionInspectorShellView
        activeView="summary"
        ariaLabel="Session inspector"
        browserPoppedOut={false}
        browserView={<div role="tabpanel">browser slot</div>}
        filesView={<div role="tabpanel">files slot</div>}
        onViewChange={onViewChange}
        reviewsView={<div role="tabpanel">reviews slot</div>}
        summaryView={<div role="tabpanel">summary slot</div>}
        tabs={tabs}
      />,
    );


		expect(screen.getByRole("complementary", { name: "Session inspector" })).toBeInTheDocument();
		expect(screen.getByRole("tablist")).toHaveClass("session-inspector__tablist", "gap-1");
		expect(screen.getByRole("tablist")).not.toHaveClass("gap-2");
		expect(screen.getByRole("tablist").parentElement).toHaveClass("pl-1");
		expect(screen.getByRole("tablist").parentElement).not.toHaveClass("pl-2", "pl-2.5");
		expect(screen.getByRole("tablist").parentElement?.nextElementSibling).toHaveClass(
			"board-scrollbar",
			"overflow-x-hidden",
		);
		expect(screen.getByRole("tab", { name: "Summary" })).toHaveAttribute("aria-selected", "true");
		expect(screen.getByRole("tab", { name: "Summary" })).toHaveClass("shrink-0", "h-control-md", "px-2");
		expect(screen.getByRole("tab", { name: "Summary" })).not.toHaveClass("size-control-md");
		expect(screen.getByRole("tab", { name: "Browser" })).toHaveClass("shrink-0", "size-control-md", "p-0");
		expect(screen.getByRole("tab", { name: "Summary" })).not.toHaveClass("flex-1");
		expect(screen.getByRole("tab", { name: "Summary" })).not.toHaveClass("min-w-0");
		expect(screen.getByRole("tab", { name: "Summary" })).toHaveAttribute("tabindex", "0");
		expect(screen.getByRole("tab", { name: "Browser" })).toHaveAttribute("tabindex", "-1");
		const filesLabel = within(screen.getByRole("tab", { name: "Files" })).getByText("2 Files");
		expect(filesLabel).toHaveClass("sr-only");
		expect(filesLabel).not.toHaveClass("session-inspector__responsive-label");
		expect(filesLabel).not.toHaveClass("truncate", "min-w-0");
		expect(filesLabel).not.toHaveClass("@max-[350px]/inspector:hidden");
		expect(screen.getByTestId("browser-unseen-indicator")).toBeInTheDocument();
		fireEvent.click(screen.getByRole("tab", { name: "Browser" }));
		expect(onViewChange).toHaveBeenCalledWith("browser");
		fireEvent.keyDown(screen.getByRole("tab", { name: "Summary" }), { key: "ArrowRight" });
		expect(onViewChange).toHaveBeenLastCalledWith("reviews");
		expect(screen.getByRole("tab", { name: "Reviews" })).toHaveFocus();

    rerender(
      <SessionInspectorShellView
        activeView="reviews"
        ariaLabel="Session inspector"
        browserPoppedOut={false}
        onViewChange={onViewChange}
        reviewsView={<div role="tabpanel">reviews slot</div>}
        tabs={tabs}
      />,
    );
    expect(screen.getByText("reviews slot")).toBeInTheDocument();

    rerender(
      <SessionInspectorShellView
        activeView="browser"
        ariaLabel="Session inspector"
        browserPoppedOut={false}
        browserView={<div role="tabpanel">browser slot</div>}
        onViewChange={onViewChange}
        summaryView={<div role="tabpanel">summary slot</div>}
        tabs={tabs}
      />,
    );
    const body = screen.getByRole("tablist").parentElement?.nextElementSibling;
    // No tab owns the browser view here, so the row stays a plain header band.
    expect(screen.getByTestId("session-inspector-topbar")).not.toHaveClass("session-inspector__topbar--browser");
    expect(body).toHaveClass(
      "session-inspector__body--browser",
      "p-0",
      "overflow-hidden",
    );
    expect(body).not.toHaveClass("p-3");
    expect(screen.getByText("browser slot")).toBeInTheDocument();
  });

  it("renders the loading state without tab chrome", () => {
    render(
      <SessionInspectorShellView
        activeView="summary"
        ariaLabel="Session inspector"
        browserPoppedOut={false}
        loadingText="Loading session…"
        onViewChange={vi.fn()}
        tabs={tabs}
      />,
    );
    expect(screen.getByText("Loading session…")).toHaveClass(
      "text-settings-muted",
    );
    expect(screen.queryByRole("tablist")).not.toBeInTheDocument();
  });
});

describe("portable inspector presentations", () => {
  it("places execution context before pull request details", () => {
    render(
      <SessionInspectorSummaryView
        activity={<div>activity</div>}
        activityTitle="Activity"
        context={<div data-testid="execution-context">context</div>}
        pullRequestCards={<div>pull request</div>}
        pullRequestTitle="Pull request"
      />,
    );

    const context = screen.getByTestId("execution-context");
    const pullRequest = screen.getByText("pull request");
    expect(Boolean(context.compareDocumentPosition(pullRequest) & Node.DOCUMENT_POSITION_FOLLOWING)).toBe(true);
  });

  it("omits the PR/artifacts section entirely when no title is given", () => {
    render(
      <SessionInspectorSummaryView
        activity={<div>activity</div>}
        activityTitle="Activity"
      />,
    );

    expect(screen.queryAllByTestId("inspector-section")).toHaveLength(1);
  });

  it("renders PR facts and host-owned actions from a neutral view model", () => {
    render(
      <InspectorPullRequestCardView
        countNounLabel={(count, noun) => `${count} ${noun}s`}
        externalLink={ExternalLink}
        mergeAction={<button type="button">Merge</button>}
        openLabel="Open PR #12"
        pr={{
          additions: 4,
          author: "ada",
          card: {
            primary: {
              key: "merge",
              label: "Ready to merge",
              links: [],
              tone: "success",
            },
            supporting: [],
          },
          changedFiles: 2,
          deletions: 1,
          href: "https://example.com/pull/12",
          number: 12,
          provider: "github",
          sourceBranch: "feature",
          state: "open",
          stateLabel: "open",
          targetBranch: "main",
          title: "Portable inspector",
        }}
      />,
    );
    expect(
      screen.getByRole("link", { name: "Portable inspector" }),
    ).toHaveAttribute("href", "https://example.com/pull/12");
    expect(
      screen.getByRole("link", { name: "Open PR #12" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Ready to merge")).toHaveClass("text-success");
    expect(screen.getByRole("button", { name: "Merge" })).toBeInTheDocument();
  });

  it("renders timeline events with current-state marker treatment", () => {
    render(
      <InspectorActivityTimelineView
        events={[
          {
            content: <span>Working</span>,
            markerBreathe: true,
            markerTone: "#60a5fa",
            timestamp: null,
            tone: "now",
          },
          {
            content: <span>Created workspace</span>,
            timestamp: "2h ago",
            tone: "neutral",
          },
        ]}
      />,
    );
    const events = screen.getAllByTestId("inspector-timeline-event");
    expect(events).toHaveLength(2);
    expect(events[0].querySelector(".animate-status-pulse")).toHaveStyle({
      background: "#60a5fa",
    });
    expect(screen.getByText("2h ago")).toHaveClass("font-mono", "text-passive");
  });
});
