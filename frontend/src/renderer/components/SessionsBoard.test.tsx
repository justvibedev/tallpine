import { appMemoryMock, boardActionsInPanelMock, boardSession, navigateMock, postMock, renderBoard, sessionMemoryMock, workspaceQueryMock, workspaceWithSessions } from "./SessionsBoard.test.setup";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { appI18n } from "../i18n";
import { useUiStore } from "../stores/ui-store";
import { toBoardSessionPresentation } from "./SessionsBoardAdapters";

describe("SessionsBoard", () => {
	it("shows the orchestrator launch surface immediately after project setup", () => {
		workspaceQueryMock.mockReturnValue({ data: [{ id: "p1", name: "New project", path: "/tmp/new-project", sessions: [] }], isSuccess: true });
		useUiStore.getState().setProjectProvisioning("p1", true);
		try {
			renderBoard("p1");
			expect(screen.getByText("Getting your project ready")).toBeInTheDocument();
			expect(screen.getByLabelText("Message the agent")).toBeInTheDocument();
			expect(screen.getByTestId("session-workspace-topbar")).toBeInTheDocument();
		} finally {
			useUiStore.getState().setProjectProvisioning("p1", false);
		}
	});

	it("says a session's status could not be verified, without offering a retry", () => {
		workspaceQueryMock.mockReturnValue({
			data: [workspaceWithSessions([boardSession({ id: "unverified", title: "Unverified task", status: "unknown", displayStatus: "Working", statusReadiness: "unavailable" })])],
			isSuccess: true, isError: false,
		});
		renderBoard("p1");
		expect(screen.queryByText("Working")).not.toBeInTheDocument();
		expect(screen.getByText("Unable to verify")).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Retry status check" })).not.toBeInTheDocument();
		expect(postMock).not.toHaveBeenCalled();
		expect(navigateMock).not.toHaveBeenCalled();
	});

	it("shows what a session costs the machine on its card", () => {
		workspaceQueryMock.mockReturnValue({
			data: [workspaceWithSessions([
				boardSession({ id: "running", title: "Running task", status: "idle", activity: { state: "idle", lastActivityAt: "2026-01-01T00:00:00Z" } }),
				boardSession({ id: "quiet", title: "Quiet task", status: "idle", activity: { state: "idle", lastActivityAt: "2026-01-01T00:00:00Z" } }),
			])],
			isSuccess: true, isError: false,
		});
		sessionMemoryMock.mockReturnValue({
			isError: false,
			data: new Map([["running", { sessionId: "running", rssBytes: 641_728_512, processCount: 3, cpuPercent: 82.4, sampledAt: "", processes: [] }]]),
		});
		renderBoard("p1");
		// The card says what the session costs the machine right now; an unsampled one shows nothing, never 0 MB.
		expect(screen.getAllByTestId("session-resource")).toHaveLength(1);
		expect(screen.getByTestId("session-resource")).toHaveTextContent("612 MB");
		expect(screen.getByTestId("session-resource")).toHaveAttribute("data-resource-tone", "neutral");
	});

	it.each([
		["with Diagnostics off", { diagnostics: false }],
	])("shows no memory light or card memory %s", async (_case, flags) => {
		useUiStore.setState(flags);
		workspaceQueryMock.mockReturnValue({
			data: [workspaceWithSessions([boardSession({ id: "running", title: "Running task", status: "idle", activity: { state: "idle", lastActivityAt: "2026-01-01T00:00:00Z" } })])],
			isSuccess: true, isError: false,
		});
		sessionMemoryMock.mockReturnValue({
			isError: false,
			data: new Map([["running", { sessionId: "running", rssBytes: 641_728_512, processCount: 3, cpuPercent: 82.4, sampledAt: "", processes: [] }]]),
		});
		appMemoryMock.mockReturnValue({ isError: false, data: { app: { rssBytes: 2 * 1024 ** 3, processCount: 4, cpuPercent: 0 }, liveCount: 1 } });
		renderBoard("p1");
		expect(await screen.findByText("Running task")).toBeInTheDocument();
		expect(screen.queryByTestId("session-resource")).not.toBeInTheDocument();
		expect(screen.queryByTestId("app-memory-indicator")).not.toBeInTheDocument();
	});

	it("shows Tallpine memory pressure in the archive bar even with nothing archived", async () => {
		const GIB = 1024 ** 3;
		appMemoryMock.mockReturnValue({
			isError: false,
			data: {
				app: { rssBytes: 12 * GIB, processCount: 20, cpuPercent: 40 },
				system: { totalBytes: 32 * GIB, availableBytes: 2 * GIB, swapTotalBytes: 0, swapUsedBytes: 0, swapBytesPerSec: 0, cpuCount: 8, load1: 1, cpuPercent: 0, pressureRaw: 35, pressureSource: "psi" },
				liveCount: 1,
			},
		});
		workspaceQueryMock.mockReturnValue({
			data: [workspaceWithSessions([boardSession({ id: "live", title: "Live task", status: "working" })])],
			isSuccess: true, isError: false,
		});
		renderBoard("p1");
		expect(screen.queryByRole("button", { name: /^Archive, \d+ sessions?$/ })).not.toBeInTheDocument();
		const indicator = screen.getByTestId("app-memory-indicator");
		expect(indicator).toHaveTextContent("12.0 GB");
		expect(indicator).toHaveAttribute("data-memory-state", "tight");
		expect(indicator).toHaveAttribute("aria-label", "Tight · 2.0 GB free of 32.0 GB · Tallpine holds 12.0 GB · pressure 35.0");
		await userEvent.click(indicator);
		expect(await screen.findByTestId("session-memory-stacked")).toBeInTheDocument();
	});

	it.each(["single_repo", "multi_repo", "cloud", "standalone", undefined] as const)("hides the cue runner for %s projects", (kind) => {
		boardActionsInPanelMock.mockReturnValue(true);
		workspaceQueryMock.mockReturnValue({
			data: [{ ...workspaceWithSessions([]), kind }],
			isError: false,
		});
		renderBoard("p1");
		expect(screen.queryByRole("button", { name: "Run a cue" })).not.toBeInTheDocument();
	});

	it("uses the last human message time rather than generic session updatedAt", () => {
		const presentation = toBoardSessionPresentation(
			boardSession({
				id: "timestamp-session",
				lastUserMessageAt: "2026-01-01T09:00:00Z",
				status: "idle",
				title: "timestamp task",
				updatedAt: "2026-01-01T10:00:00Z",
			}),
		);

		expect(presentation.lastUserMessageAt).toBe("2026-01-01T09:00:00Z");
	});

	it("names dynamic card actions and pull request lifecycle labels", () => {
		workspaceQueryMock.mockReturnValue({
			data: [
				workspaceWithSessions([
					boardSession({
						id: "s-localized",
						title: "localized worker",
						status: "pr_open",
						prs: [
							{
								url: "https://github.com/acme/repo/pull/42",
								number: 42,
								state: "open",
								ci: "passing",
								review: "approved",
								mergeability: "mergeable",
								reviewComments: false,
								updatedAt: "2026-01-01T00:00:00Z",
							},
						],
					}),
				]),
			],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");
		expect(screen.getByRole("button", { name: "Archive localized worker" })).toBeInTheDocument();
		expect(screen.getByRole("link", { name: "PR #42 open" })).toHaveAttribute("href", "https://github.com/acme/repo/pull/42");
	});

	it("does not show an agent setup warning on the board", () => {
		renderBoard();

		expect(screen.queryByText(/reload agents/i)).not.toBeInTheDocument();
	});

	it("shows the Board identity and compact actions in the in-panel board chrome", () => {
		boardActionsInPanelMock.mockReturnValue(true);
		workspaceQueryMock.mockReturnValue({
			data: [
				{
					id: "p1",
					name: "solkit-ui",
					path: "/tmp/solkit-ui",
					kind: "single_repo",
					sessions: [
						{
							id: "s1",
							workspaceId: "p1",
							workspaceName: "solkit-ui",
							title: "test",
							provider: "codex",
							branch: "ao/dev/solkit-ui-5/root",
							status: "running",
							activity: { state: "working", lastActivityAt: "2026-01-01T00:00:00Z" },
							updatedAt: "2026-01-01T00:00:00Z",
							prs: [],
						},
					],
				},
			],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");

		expect(screen.getByTestId("board-topbar-label").textContent).toContain("Board");
		expect(screen.queryByText("solkit-ui")).toBeNull();
		expect(screen.getByRole("button", { name: "New task" }).closest(".center-panel-titlebar")).toHaveClass(
			"workspace-topbar-container",
		);
		expect(
			within(screen.getByRole("button", { name: "New task" })).getByText("Task").hasAttribute("data-compact-label"),
		).toBe(true);
		expect(screen.queryByRole("button", { name: "Run a cue" })).not.toBeInTheDocument();
	});

	it.each([
		["active", "Working", "bg-status-working", true],
		["idle", "Idle", "bg-status-idle", false],
	] as const)("shows %s orchestrator activity in the in-panel board toolbar", (state, label, tone, pulses) => {
		boardActionsInPanelMock.mockReturnValue(true);
		workspaceQueryMock.mockReturnValue({
			data: [
				{
					id: "p1",
					name: "solkit-ui",
					path: "/tmp/solkit-ui",
					sessions: [
						{
							id: "orch-1",
							workspaceId: "p1",
							workspaceName: "solkit-ui",
							title: "orchestrator",
							provider: "codex",
							kind: "orchestrator",
							branch: "main",
							status: "working",
							activity: { state, lastActivityAt: "2026-01-01T00:00:00Z" },
							updatedAt: "2026-01-01T00:00:00Z",
							prs: [],
						},
					],
				},
			],
			isError: false,
			isSuccess: true,
		});

		renderBoard("p1");

		const button = screen.getByRole("button", { name: `Orchestrator, ${label}` });
		const indicator = button.querySelector("span.size-dot-sm") as HTMLElement;
		expect(within(button).getByText("Orchestrator").hasAttribute("data-compact-label")).toBe(true);
		expect(indicator).toHaveAttribute("aria-hidden", "true");
		expect(indicator).toHaveClass(tone);
		expect(indicator).toHaveClass(pulses ? "animate-status-pulse" : "size-dot-sm");
		if (!pulses) expect(indicator).not.toHaveClass("animate-status-pulse");
	});

	it("shows the Board crumb on the root board when actions live in the panel", () => {
		boardActionsInPanelMock.mockReturnValue(true);
		workspaceQueryMock.mockReturnValue({
			data: [
				{
					id: "p1",
					name: "solkit-ui",
					path: "/tmp/solkit-ui",
					sessions: [],
				},
			],
			isError: false,
			isSuccess: true,
		});

		renderBoard();

		expect(screen.getByText("Board")).toBeInTheDocument();
	});

	it("shows a folder-missing banner when the project root no longer exists on disk", () => {
		workspaceQueryMock.mockReturnValue({
			data: [{ ...workspaceWithSessions([]), folderMissing: true }],
		});
		renderBoard("p1");
		expect(screen.getByText(appI18n.t("home.folderMissing"))).toBeInTheDocument();
	});

	it("does not show the folder-missing banner when the project folder exists", () => {
		workspaceQueryMock.mockReturnValue({
			data: [{ ...workspaceWithSessions([]), folderMissing: false }],
		});
		renderBoard("p1");
		expect(screen.queryByText(appI18n.t("home.folderMissing"))).not.toBeInTheDocument();
	});
});
