import { boardSession, navigateMock, postMock, renderBoard, renderBoardWithClient, workspaceQueryMock, workspaceWithSessions } from "./SessionsBoard.test.setup";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { SessionsBoard } from "./SessionsBoard";
import { TooltipProvider } from "./ui/tooltip";

describe("SessionsBoard", () => {
	it("labels an idle session as Idle, not Working", () => {
		workspaceQueryMock.mockReturnValue({
			data: [
				{
					id: "p1",
					name: "radic",
					path: "/tmp/radic",
					sessions: [
						{
							id: "s1",
							workspaceId: "p1",
							workspaceName: "radic",
							title: "brand-font-pipeline",
							provider: "claude-code",
							branch: "ao/radic-5",
							status: "idle",
							kanbanColumn: "building",
							activity: { state: "idle", lastActivityAt: "2026-01-01T00:00:00Z" },
							updatedAt: "2026-01-01T00:00:00Z",
							prs: [],
						},
					],
				},
			],
			isError: false,
		});

		renderBoard("p1");

		const idleCard = screen
			.getByText("brand-font-pipeline")
			.closest('[data-testid="board-session-card"]') as HTMLElement;
		expect(within(idleCard).getByText("Idle")).toBeInTheDocument();
		const terminateButton = within(idleCard).getByRole("button", { name: "Archive brand-font-pipeline" });
		expect(terminateButton).toHaveClass("opacity-0", "group-hover:opacity-100", "group-focus-within:opacity-100");
		expect(terminateButton.querySelector("svg")).toHaveClass("lucide-archive");
		expect(within(idleCard).getByText("Idle").parentElement?.parentElement).toHaveClass("flex");
		expect(within(idleCard).getByText("brand-font-pipeline")).toHaveClass("font-semibold", "line-clamp-2");
	});

	it("styles a working card from its building lane without inferring from runtime activity", () => {
		workspaceQueryMock.mockReturnValue({
			data: [
				workspaceWithSessions([
					boardSession({
						id: "s-active",
						title: "active-card-task",
						status: "working",
						kanbanColumn: "building",
						activity: { state: "active", lastActivityAt: "2026-01-01T00:00:00Z" },
					}),
				]),
			],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");
		const card = screen.getByText("active-card-task").closest('[data-testid="board-session-card"]') as HTMLElement;
		const working = within(card).getByText("Working").parentElement as HTMLElement;
		expect(working).toHaveAttribute("data-kanban-column", "building");
		expect(working).toHaveClass("text-status-working");
		expect(working.style.getPropertyValue("--session-status-tone")).toBe("");
		expect(working.querySelector(".animate-spin")).not.toBeNull();
	});

	// A multi-PR session aggregates `status` from its worst open PR while
	// `displayStatus` comes from its best one, so a settled "Mergeable" card can
	// carry status `review_pending`. The loader must follow the label the card
	// actually shows, not the hidden aggregate, or an idle session spins forever.
	it("does not spin a settled Mergeable card whose worst PR aggregates to review_pending", () => {
		workspaceQueryMock.mockReturnValue({
			data: [
				workspaceWithSessions([
					boardSession({
						id: "s-mergeable",
						title: "mergeable-card-task",
						status: "review_pending",
						displayStatus: "Mergeable",
						kanbanColumn: "ready",
						activity: { state: "idle", lastActivityAt: "2026-01-01T00:00:00Z" },
					}),
				]),
			],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");
		const card = screen.getByText("mergeable-card-task").closest('[data-testid="board-session-card"]') as HTMLElement;
		const status = within(card).getByTestId("session-status");
		expect(status).toHaveTextContent("Mergeable");
		expect(status.querySelector(".animate-spin")).toBeNull();
	});

	it("keeps the loader on a Review pending card", () => {
		workspaceQueryMock.mockReturnValue({
			data: [
				workspaceWithSessions([
					boardSession({
						id: "s-review-pending",
						title: "review-pending-card-task",
						status: "review_pending",
						displayStatus: "Review pending",
						kanbanColumn: "needs_review",
						activity: { state: "idle", lastActivityAt: "2026-01-01T00:00:00Z" },
					}),
				]),
			],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");
		const card = screen.getByText("review-pending-card-task").closest('[data-testid="board-session-card"]') as HTMLElement;
		const status = within(card).getByTestId("session-status");
		expect(status).toHaveTextContent("Review pending");
		expect(status.querySelector(".animate-spin")).not.toBeNull();
	});

	it("keeps the loader on a Mergeable card while its agent is actually working", () => {
		workspaceQueryMock.mockReturnValue({
			data: [
				workspaceWithSessions([
					boardSession({
						id: "s-mergeable-active",
						title: "mergeable-active-task",
						status: "working",
						displayStatus: "Mergeable",
						kanbanColumn: "ready",
						activity: { state: "active", lastActivityAt: "2026-01-01T00:00:00Z" },
					}),
				]),
			],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");
		const card = screen.getByText("mergeable-active-task").closest('[data-testid="board-session-card"]') as HTMLElement;
		const status = within(card).getByTestId("session-status");
		expect(status.querySelector(".animate-spin")).not.toBeNull();
	});

	it("paints Closed without merge red while keeping merged status purple", () => {
		workspaceQueryMock.mockReturnValue({
			data: [
				workspaceWithSessions([
					boardSession({
						id: "s-closed-without-merge",
						title: "closed-without-merge-task",
						status: "idle",
						displayStatus: "Closed without merge",
						kanbanColumn: "ready",
					}),
				]),
			],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");
		const card = screen.getByText("closed-without-merge-task").closest('[data-testid="board-session-card"]') as HTMLElement;
		const status = within(card).getByTestId("session-status");
		expect(status).toHaveTextContent("Closed without merge");
		expect(status).toHaveClass("text-status-exited");
		expect(status).not.toHaveClass("text-status-ready", "text-status-merged");
	});

	it("labels a provisioning card with the agent being started", () => {
		workspaceQueryMock.mockReturnValue({
			data: [
				workspaceWithSessions([
					boardSession({
						id: "s-spawning",
						title: "spawning-card-task",
						status: "working",
						kanbanColumn: "building",
						provisionState: "provisioning",
						branch: "ao/s-spawning/root",
						provisionSteps: [{ id: "worktree", status: "running" }],
						activity: { state: "exited", lastActivityAt: "2026-01-01T00:00:00Z" },
					}),
				]),
			],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");
		const card = screen.getByText("spawning-card-task").closest('[data-testid="board-session-card"]') as HTMLElement;
		expect(within(card).getByText("Starting Claude Code…")).toBeInTheDocument();
		expect(within(card).getByRole("status")).toHaveClass("chat-working-shimmer");
		expect(within(card).queryByText("ao/s-spawning/root")).not.toBeInTheDocument();
		expect(within(card).queryByText("Working")).not.toBeInTheDocument();
		expect(within(card).queryByText("Exited")).not.toBeInTheDocument();
	});

	it("shows naming shimmer on a synchronous orchestrator-created worker until its worktree is ready", () => {
		const worker = boardSession({
			id: "s-delegated",
			title: "Review: composer correctness",
			status: "idle",
			kanbanColumn: "building",
			provisionState: "ready",
			branch: undefined,
			provisionSteps: [{ id: "worktree", status: "running" }],
		});
		workspaceQueryMock.mockReturnValue({
			data: [workspaceWithSessions([worker])], isError: false, isSuccess: true,
		});
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		const view = renderBoardWithClient(queryClient, "p1");
		const card = () => screen.getByText(worker.title).closest('[data-testid="board-session-card"]') as HTMLElement;
		expect(within(card()).getByRole("status")).toHaveClass("chat-working-shimmer");
		expect(within(card()).getByRole("status").textContent).not.toMatch(/…|\.\.\./);

		workspaceQueryMock.mockReturnValue({
			data: [workspaceWithSessions([{ ...worker, branch: "ao/composer-review/root", provisionSteps: [{ id: "worktree", status: "done" }] }])],
			isError: false, isSuccess: true,
		});
		view.rerender(<QueryClientProvider client={queryClient}><TooltipProvider><SessionsBoard projectId="p1" /></TooltipProvider></QueryClientProvider>);
		expect(within(card()).queryByRole("status")).not.toBeInTheDocument();
		expect(within(card()).getByText("ao/composer-review/root")).toBeInTheDocument();
	});

	it("shows start failure instead of Awaiting PR on a failed card", () => {
		workspaceQueryMock.mockReturnValue({
			data: [workspaceWithSessions([boardSession({
				id: "s-setup-failed",
				title: "failed-setup-task",
				status: "idle",
				kanbanColumn: "building",
				displayStatus: "Awaiting PR",
				provisionState: "failed",
			})])],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");
		const card = screen.getByText("failed-setup-task").closest('[data-testid="board-session-card"]') as HTMLElement;
		expect(within(card).getByTestId("session-status")).toHaveTextContent("Start failed");
		expect(within(card).queryByText("Awaiting PR")).not.toBeInTheDocument();
	});

	it("styles each card by the Kanban column the daemon placed it in", () => {
		workspaceQueryMock.mockReturnValue({
			data: [
				{
					id: "p1",
					name: "radic",
					path: "/tmp/radic",
					sessions: [
						{
							id: "s0",
							workspaceId: "p1",
							workspaceName: "radic",
							title: "idle-card-task",
							provider: "claude-code",
							branch: "ao/radic-5",
							status: "idle",
							kanbanColumn: "building",
							activity: { state: "idle", lastActivityAt: "2026-01-01T00:00:00Z" },
							updatedAt: "2026-01-01T00:00:00Z",
							prs: [],
						},
						{
							id: "s1",
							workspaceId: "p1",
							workspaceName: "radic",
							title: "no-signal-card-task",
							provider: "claude-code",
							branch: "ao/radic-6",
							status: "no_signal",
							kanbanColumn: "needs_review",
							activity: { state: "idle", lastActivityAt: "2026-01-01T00:00:00Z" },
							updatedAt: "2026-01-01T00:00:00Z",
							prs: [],
						},
						{
							id: "s2",
							workspaceId: "p1",
							workspaceName: "radic",
							title: "draft-card-task",
							provider: "claude-code",
							branch: "ao/radic-7",
							status: "draft",
							kanbanColumn: "validating",
							activity: { state: "idle", lastActivityAt: "2026-01-01T00:00:00Z" },
							updatedAt: "2026-01-01T00:00:00Z",
							prs: [],
						},
					],
				},
			],
			isError: false,
		});

		renderBoard("p1");
		const idleCard = screen.getByText("idle-card-task").closest('[data-testid="board-session-card"]') as HTMLElement;
		const noSignalCard = screen.getByText("no-signal-card-task").closest('[data-testid="board-session-card"]') as HTMLElement;
		const draftCard = screen.getByText("draft-card-task").closest('[data-testid="board-session-card"]') as HTMLElement;

		expect(within(idleCard).getByText("Idle").parentElement).toHaveAttribute(
			"data-kanban-column",
			"building",
		);
		expect(within(noSignalCard).getByText("No signal").parentElement).toHaveAttribute(
			"data-kanban-column",
			"building",
		);
		expect(within(draftCard).getByText("Draft PR").parentElement).toHaveAttribute(
			"data-kanban-column",
			"validating",
		);
	});

	it("places a no-signal display status alongside idle even with a review column", () => {
		workspaceQueryMock.mockReturnValue({
			data: [workspaceWithSessions([
				boardSession({
					id: "no-signal-review",
					title: "silent reviewer",
					status: "review_pending",
					kanbanColumn: "needs_review",
					displayStatus: "No signal",
				}),
			])],
			isError: false,
		});

		renderBoard("p1");
		const card = screen.getByText("silent reviewer").closest('[data-testid="board-session-card"]') as HTMLElement;
		expect(within(card).getByText("No signal").parentElement).toHaveAttribute("data-kanban-column", "building");
		const building = screen.getAllByTestId("board-column").find((column) => column.dataset.column === "building");
		expect(building).toBeDefined();
		expect(within(building!).getByText("silent reviewer")).toBeInTheDocument();
	});

	it("keeps a PR-less exited session in the building lane with an Exited badge", () => {
		workspaceQueryMock.mockReturnValue({
			data: [
				workspaceWithSessions([
					{
						id: "s-exited",
						workspaceId: "p1",
						workspaceName: "radic",
						title: "agent-exited-task",
						provider: "codex",
						branch: "ao/exited",
						status: "exited",
						// What the daemon derives for a worker with no PR, whatever its
						// runtime status. Set explicitly so this covers the daemon path,
						// not the older-daemon fallback.
						kanbanColumn: "building",
						activity: { state: "exited", lastActivityAt: "2026-01-01T00:00:00Z" },
						updatedAt: "2026-01-01T00:00:00Z",
						prs: [],
					},
				]),
			],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");

		// Lanes follow the daemon's column: a worker with no PR is still building,
		// whatever its runtime status. The card keeps its Exited badge.
		const buildingColumn = screen.getByLabelText("Building sessions");
		expect(within(buildingColumn).getByText("agent-exited-task")).toBeInTheDocument();
		expect(within(buildingColumn).getByText("Exited").parentElement).toHaveAttribute(
			"data-kanban-column",
			"building",
		);
	});

	it("swaps the building lane's cards when navigating between project boards", () => {
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		workspaceQueryMock.mockReturnValue({
			data: [
				{
					id: "p1",
					name: "radic",
					path: "/tmp/radic",
					sessions: [
						{
							id: "p1-active",
							workspaceId: "p1",
							workspaceName: "radic",
							title: "p1 active",
							provider: "claude-code",
							branch: "ao/radic-active",
							status: "working",
							kanbanColumn: "building",
							activity: { state: "active", lastActivityAt: "2026-01-01T00:00:00Z" },
							updatedAt: "2026-01-01T00:00:00Z",
							prs: [],
						},
						{
							id: "p1-idle",
							workspaceId: "p1",
							workspaceName: "radic",
							title: "p1 idle",
							provider: "claude-code",
							branch: "ao/radic-idle",
							status: "idle",
							kanbanColumn: "building",
							activity: { state: "idle", lastActivityAt: "2026-01-01T00:00:00Z" },
							updatedAt: "2026-01-01T00:00:00Z",
							prs: [],
						},
					],
				},
				{
					id: "p2",
					name: "other",
					path: "/tmp/other",
					sessions: [
						{
							id: "p2-active",
							workspaceId: "p2",
							workspaceName: "other",
							title: "p2 active",
							provider: "claude-code",
							branch: "ao/other-active",
							status: "working",
							kanbanColumn: "building",
							activity: { state: "active", lastActivityAt: "2026-01-01T00:00:00Z" },
							updatedAt: "2026-01-01T00:00:00Z",
							prs: [],
						},
						{
							id: "p2-idle",
							workspaceId: "p2",
							workspaceName: "other",
							title: "p2 idle",
							provider: "claude-code",
							branch: "ao/other-idle",
							status: "idle",
							kanbanColumn: "building",
							activity: { state: "idle", lastActivityAt: "2026-01-01T00:00:00Z" },
							updatedAt: "2026-01-01T00:00:00Z",
							prs: [],
						},
					],
				},
			],
			isError: false,
		});
		const view = renderBoardWithClient(queryClient, "p1");

		const p1Lane = screen.getByRole("region", { name: "Building sessions" });
		expect(p1Lane).toHaveTextContent("p1 idle");
		expect(p1Lane).toHaveTextContent("p1 active");

		view.rerender(
			<QueryClientProvider client={queryClient}>
				<TooltipProvider>
					<SessionsBoard projectId="p2" />
				</TooltipProvider>
			</QueryClientProvider>,
		);

		const p2Lane = screen.getByRole("region", { name: "Building sessions" });
		expect(screen.queryByText("p1 idle")).not.toBeInTheDocument();
		expect(p2Lane).toHaveTextContent("p2 idle");
		expect(p2Lane).toHaveTextContent("p2 active");
	});

	it("keeps a live merged session in the ready lane and opens its card without restore", async () => {
		workspaceQueryMock.mockReturnValue({
			data: [workspaceWithSessions([boardSession({ id: "s-merged", title: "merged worker", status: "merged" })])],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");

		const readyLane = screen.getByRole("region", { name: "Ready sessions" });
		expect(within(readyLane).getByText("Ready")).toHaveClass("text-status-ready");
		expect(within(readyLane).getByText("merged worker")).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: /^Archive, \d+ sessions?$/ })).not.toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Restore merged worker" })).not.toBeInTheDocument();

		await userEvent.click(screen.getByText("merged worker"));

		expect(postMock).not.toHaveBeenCalled();
		expect(navigateMock).toHaveBeenCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "p1", sessionId: "s-merged" },
		});
	});

	it("groups lanes by the daemon's Kanban column, not by display status", () => {
		workspaceQueryMock.mockReturnValue({
			data: [
				workspaceWithSessions([
					// Both are "working" on the card; only the column decides the lane.
					boardSession({
						id: "s-validating",
						title: "validating worker",
						status: "working",
						kanbanColumn: "validating",
					}),
					boardSession({
						id: "s-building",
						title: "building worker",
						status: "working",
						kanbanColumn: "building",
					}),
					// Mergeable on the card, but no Tallpine loop is turning it, so the
					// review-feedback loop is on a person's turn.
					boardSession({
						id: "s-needs-review",
						title: "in review worker",
						status: "mergeable",
						kanbanColumn: "needs_review",
					}),
				]),
			],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");

		const lane = (label: string) => screen.getByLabelText(label);
		expect(within(lane("Building sessions")).getByText("building worker")).toBeInTheDocument();
		expect(within(lane("Validating sessions")).getByText("validating worker")).toBeInTheDocument();
		expect(within(lane("In review sessions")).getByText("in review worker")).toBeInTheDocument();
		expect(within(lane("Ready sessions")).queryByText("in review worker")).toBeNull();
	});

	it("renders the daemon's display status on the card", () => {
		workspaceQueryMock.mockReturnValue({
			data: [
				workspaceWithSessions([
					boardSession({
						id: "s-ci",
						title: "ci worker",
						status: "ci_failed",
						kanbanColumn: "validating",
						displayStatus: "Fixing CI failures",
					}),
				]),
			],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");

		expect(screen.getByText("Fixing CI failures")).toBeInTheDocument();
		expect(screen.queryByText("CI failed")).not.toBeInTheDocument();
	});

	it("highlights every user-attention status while leaving ordinary cards neutral", () => {
		const attentionStatuses = [
			"ci_failed",
			"changes_requested",
		] as const;
		workspaceQueryMock.mockReturnValue({
			data: [
				workspaceWithSessions([
					...attentionStatuses.map((status) =>
						boardSession({
							id: `s-${status}`,
							kanbanColumn: "building",
							status,
							title: `${status} worker`,
						}),
					),
					boardSession({ id: "s-idle", title: "idle worker", status: "idle" }),
				]),
			],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");

		for (const status of attentionStatuses) {
			const card = screen
				.getByText(`${status} worker`)
				.closest('[data-testid="board-session-card"]');
			expect(card).toHaveClass(
				"animate-attention-card-pulse",
				"border-status-needs-you",
				"bg-[color-mix(in_srgb,var(--color-status-needs-you)_8%,var(--color-surface))]",
			);
		}

		const ordinaryCard = screen
			.getByText("idle worker")
			.closest('[data-testid="board-session-card"]');
		expect(ordinaryCard).toHaveClass("border-border", "bg-surface");
		expect(ordinaryCard).not.toHaveClass("animate-attention-card-pulse");
	});

	it("orders the lanes building, validating, in review, then ready", () => {
		workspaceQueryMock.mockReturnValue({
			data: [workspaceWithSessions([boardSession({ id: "s-one", title: "worker one", status: "idle" })])],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");

		expect(screen.getAllByTestId("board-column").map((column) => column.dataset.column)).toEqual([
			"building",
			"validating",
			"needs_review",
			"ready",
		]);
	});

	it("uses the shared minimal scrollbar styling for every Kanban lane", () => {
		workspaceQueryMock.mockReturnValue({
			data: [
				workspaceWithSessions([
					boardSession({ id: "s-idle", title: "idle worker", status: "idle" }),
					boardSession({ id: "s-working", title: "working worker", status: "working" }),
					boardSession({ id: "s-action", title: "action worker", status: "needs_input" }),
					boardSession({ id: "s-review", title: "review worker", status: "review_pending" }),
					boardSession({ id: "s-ready", title: "ready worker", status: "mergeable" }),
					boardSession({ id: "s-merged", title: "merged worker", status: "merged" }),
				]),
			],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");

		const laneScrollers = screen
			.getAllByTestId("board-column")
			.flatMap((column) => Array.from(column.querySelectorAll<HTMLElement>(".overflow-y-auto")));
		expect(laneScrollers).toHaveLength(4);
		for (const scroller of laneScrollers) {
			expect(scroller).toHaveClass("board-scrollbar", "overflow-y-auto");
		}
	});
});
