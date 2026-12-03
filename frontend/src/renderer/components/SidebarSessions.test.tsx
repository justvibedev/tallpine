import "./SidebarSessions.test.setup";
import {
	commandPaletteEnabled,
	workspace,
	session,
	sidebarPR,
	CreateProjectHandler,
	InitializeProjectHandler,
	renderSidebar,
	mockAgentReadinessResponse,
	chooseOption,
} from "./Sidebar.test.setup";
import {
	act,
	fireEvent,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { agentReadiness } from "../test/agent-readiness-fixtures";
import { useUiStore } from "../stores/ui-store";

describe("Sidebar", () => {
	it("shows ancestor repo warning in agent sheet for workspace inside existing repo", async () => {
		const user = userEvent.setup();
		const onCreateProject = vi.fn().mockResolvedValue({
			data: { project: { id: "ws-1", name: "My Workspace", kind: "workspace", path: "/repo/inner" } },
			error: null,
		}) as unknown as CreateProjectHandler;
		const onInitializeProject = vi.fn().mockResolvedValue(undefined) as InitializeProjectHandler;
		window.tallpine!.app.chooseDirectory = vi.fn().mockResolvedValue("/repo/inner");
		window.tallpine!.app.checkAncestorRepo = vi
			.fn()
			.mockResolvedValue(
				"Selected folder is inside an existing Git repository at /repo. Tallpine will initialize this folder as a separate repository.",
			);
		renderSidebar({ onCreateProject, onInitializeProject });

		await user.click(screen.getByLabelText("New project"));
		await user.click(screen.getByRole("button", { name: /^Open a workspace$/i }));
		await screen.findByRole("dialog", { name: "Import workspace" });
		await user.click(screen.getByRole("button", { name: "Continue" }));
		expect(
			screen.getByText(
				"Selected folder is inside an existing Git repository at /repo. Tallpine will initialize this folder as a separate repository.",
			),
		).toBeInTheDocument();
		expect(
			screen.getByText(
				"If this folder needs Git setup, Tallpine will initialize it and create the first commit before starting.",
			),
		).toBeInTheDocument();
		await chooseOption(screen.getByRole("combobox", { name: "Orchestrator agent" }), "Claude Code");
		await user.click(screen.getByRole("button", { name: "Create workspace and start" }));

		await waitFor(() => expect(onCreateProject).toHaveBeenCalledTimes(1));
		expect(onCreateProject).toHaveBeenCalledWith(
			expect.objectContaining({ path: "/repo/inner", asWorkspace: true }),
		);
		expect(onInitializeProject).not.toHaveBeenCalled();
		expect(window.tallpine!.app.checkAncestorRepo).toHaveBeenCalledWith("/repo/inner");
	});

	it("opens global settings from the footer menu when no project is selected", async () => {
		const user = userEvent.setup();
		renderSidebar();

		await user.click(screen.getByRole("button", { name: /project actions/i }));

		expect(await screen.findByRole("menuitem", { name: /settings/i })).toBeInTheDocument();
	});

	it("hides unavailable agents while keeping ready agents selectable", async () => {
		const user = userEvent.setup();
		const onCreateProject = vi.fn().mockResolvedValue(undefined) as CreateProjectHandler;
		window.tallpine!.app.chooseDirectory = vi.fn().mockResolvedValue("/repo/new-project");
		mockAgentReadinessResponse({
			data: {
				agents: [
					agentReadiness("claude-code", "Claude Code"),
					agentReadiness("cursor", "Cursor", { authentication: "unauthorized" }),
					agentReadiness("aider", "Aider", { installation: "not_installed", authentication: "unknown" }),
				],
			},
			error: undefined,
		});
		renderSidebar({ onCreateProject, seedAgents: false });

		await user.click(screen.getByLabelText("New project"));
		await user.click(screen.getByRole("button", { name: /^Open a local folder$/i }));
		expect(await screen.findByRole("dialog", { name: "Set up project" })).toBeInTheDocument();

		await user.click(screen.getByRole("combobox", { name: "Orchestrator agent" }));
		const options = await screen.findAllByRole("option");
		expect(options.map((option) => option.textContent)).toEqual([
			"Claude Code",
			"Manage agents…",
		]);
		expect(options[1]).not.toHaveAttribute("aria-disabled", "true");
		await user.keyboard("{Escape}");

		await user.click(screen.getByRole("button", { name: "Create and start" }));

		await waitFor(() =>
			expect(onCreateProject).toHaveBeenCalledWith(expect.objectContaining({ orchestratorAgent: "claude-code" })),
		);
	});

	it("updates project agent options when the catalog loads after the dialog opens", async () => {
		const user = userEvent.setup();
		const onCreateProject = vi.fn().mockResolvedValue(undefined) as CreateProjectHandler;
		window.tallpine!.app.chooseDirectory = vi.fn().mockResolvedValue("/repo/new-project");
		let resolveAgents!: (value: {
			data: { agents: ReturnType<typeof agentReadiness>[] };
			error: undefined;
		}) => void;
		mockAgentReadinessResponse(
			new Promise((resolve) => {
				resolveAgents = resolve;
			}),
		);
		renderSidebar({ onCreateProject, seedAgents: false });

		await user.click(screen.getByLabelText("New project"));
		await user.click(screen.getByRole("button", { name: /^Open a local folder$/i }));
		expect(await screen.findByRole("dialog", { name: "Set up project" })).toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Create and start" })).toBeDisabled();

		resolveAgents({
			data: {
				agents: [agentReadiness("claude-code", "Claude Code"), agentReadiness("codex", "Codex")],
			},
			error: undefined,
		});

		await chooseOption(screen.getByRole("combobox", { name: "Orchestrator agent" }), "Claude Code");
		await user.click(screen.getByRole("button", { name: "Create and start" }));

		await waitFor(() =>
			expect(onCreateProject).toHaveBeenCalledWith({
				path: "/repo/new-project",
				workerAgent: "claude-code",
				orchestratorAgent: "claude-code",
				trackerIntake: undefined,
				asWorkspace: false,
			}),
		);
	});

	it("opens the command palette when Search is clicked", async () => {
		const user = userEvent.setup();
		renderSidebar();
		expect(useUiStore.getState().isCommandPaletteOpen).toBe(false);
		await user.click(screen.getByRole("button", { name: /Search/ }));
		expect(useUiStore.getState().isCommandPaletteOpen).toBe(true);
		expect(screen.getByRole("button", { name: /Search/ })).toHaveTextContent(/(?:⌘ |Ctrl\+)K/);
	});

	it("defers opening the palette until the Search click has been dispatched", async () => {
		renderSidebar();
		fireEvent.click(screen.getByRole("button", { name: /Search/ }));
		// Still closed inside the click's task: the palette dialog must not mount
		// while the pointer sequence that opened it is still being handled.
		expect(useUiStore.getState().isCommandPaletteOpen).toBe(false);
		await act(async () => {});
		expect(useUiStore.getState().isCommandPaletteOpen).toBe(true);
	});

	it("hides Search when the command palette feature is disabled", () => {
		commandPaletteEnabled.current = false;
		renderSidebar();
		expect(screen.queryByRole("button", { name: /Search/ })).not.toBeInTheDocument();
	});

	it("shows the project name and context in the ConfirmDialog description", async () => {
		const user = userEvent.setup();
		renderSidebar();

		await user.click(screen.getByLabelText("Project actions for Project One"));
		await user.click(await screen.findByRole("menuitem", { name: "Remove project" }));

		const dialog = await screen.findByRole("dialog", { name: "Remove project" });
		expect(dialog).toHaveTextContent("Project One");
		expect(dialog).toHaveTextContent("live sessions");
		expect(dialog).toHaveTextContent("repository folder");
	});

	it("warns when removing a project would hide open pull requests", async () => {
		const user = userEvent.setup();
		const workspaceWithPullRequests = {
			...workspace,
			sessions: [
				{ ...session, prs: [sidebarPR()] },
				{
					...session,
					id: "proj-1-2",
					prs: [
						sidebarPR(),
						sidebarPR({ number: 8, state: "draft", url: "https://github.com/acme/project-one/pull/8" }),
						sidebarPR({ number: 9, state: "merged", url: "https://github.com/acme/project-one/pull/9" }),
					],
				},
			],
		};
		renderSidebar({ workspaces: [workspaceWithPullRequests] });

		await user.click(screen.getByLabelText("Project actions for Project One"));
		await user.click(await screen.findByRole("menuitem", { name: "Remove project" }));

		expect(await screen.findByRole("dialog", { name: "Remove project" })).toHaveTextContent(
			"2 open pull requests belong to this project. Removing it will hide those pull requests from Tallpine, but will not close them.",
		);
	});

	it("always shows action icons and reserves padding for them", () => {
		renderSidebar();

		const projectRow = screen.getByText("Project One").closest('button, [role="button"]');
		const actionCluster = screen.getByLabelText("Project actions for Project One").parentElement;

		if (!projectRow) throw new Error("Project row button not found");
		expect(projectRow).toHaveClass("pr-sidebar-project-actions");
		expect(actionCluster).toHaveAttribute("data-project-actions");
		expect(actionCluster).toHaveClass("right-1", "gap-0.5");
		expect(within(actionCluster as HTMLElement).getAllByRole("button")).toHaveLength(2);
		expect(screen.getByLabelText("Project actions for Project One")).not.toHaveClass("opacity-0");
	});

	it("optically aligns the project folder and label with its action icons", () => {
		renderSidebar();

		const projectRow = screen.getByText("Project One").closest('button, [role="button"]');
		expect(projectRow?.querySelector("[data-project-folder-visual]")).toHaveClass("translate-y-px");
		expect(projectRow?.querySelector("[data-project-label]")).toHaveClass("translate-y-px");
	});

	it("paints the dot from its board section while activity drives the pulse", () => {
		renderSidebar({
			workspaces: [
				{
					...workspace,
					sessions: [
						{
							...session,
							id: "proj-1-idle",
							title: "idle task",
							status: "idle",
							activity: { state: "idle", lastActivityAt: "2026-06-30T00:00:00Z" },
						},
						{
							...session,
							id: "proj-1-work",
							title: "working task",
							status: "working",
							activity: { state: "active", lastActivityAt: "2026-06-30T00:00:00Z" },
						},
						{
							...session,
							id: "proj-1-ci",
							title: "ci failed task",
							status: "working",
							scmStatus: "ci_failed",
							activity: { state: "active", lastActivityAt: "2026-06-30T00:00:00Z" },
							prs: [sidebarPR({ ci: "failing" })],
						},
						{
							...session,
							id: "proj-1-review",
							title: "review task",
							status: "working",
							scmStatus: "pr_open",
							activity: { state: "active", lastActivityAt: "2026-06-30T00:00:00Z" },
							prs: [sidebarPR()],
						},
						{
							...session,
							id: "proj-1-ready",
							title: "ready task",
							status: "working",
							scmStatus: "mergeable",
							activity: { state: "active", lastActivityAt: "2026-06-30T00:00:00Z" },
							prs: [sidebarPR({ mergeability: "mergeable" })],
						},
						{
							...session,
							id: "proj-1-merged",
							title: "merged task",
							status: "working",
							scmStatus: "merged",
							activity: { state: "active", lastActivityAt: "2026-06-30T00:00:00Z" },
							prs: [sidebarPR({ state: "merged" })],
						},
					],
				},
			],
		});
		const sessionDot = (title: string) =>
			screen.getByLabelText(`Open ${title}`).querySelector<HTMLElement>("[data-session-status]");

		// No pull request: the dot falls back to runtime status.
		expect(sessionDot("idle task")).toHaveClass("bg-status-idle");
		expect(sessionDot("idle task")).not.toHaveClass("animate-status-pulse");

		const workingDot = sessionDot("working task");
		expect(workingDot).toHaveClass("bg-status-working");
		expect(workingDot).toHaveClass("animate-status-pulse");

		// The board-section tone stays visible while the pulse says the agent is busy.
		expect(sessionDot("ci failed task")).toHaveClass("bg-status-exited", "animate-status-pulse");
		expect(sessionDot("review task")).toHaveClass("bg-status-in-review", "animate-status-pulse");
		expect(sessionDot("ready task")).toHaveClass("bg-status-ready", "animate-status-pulse");
		expect(sessionDot("merged task")).toHaveClass("bg-status-merged", "animate-status-pulse");
	});

	it("blinks blue when an idle-section session has working activity", () => {
		renderSidebar({
			workspaces: [
				{
					...workspace,
					sessions: [
						{
							...session,
							id: "proj-1-idle-working",
							title: "idle task receiving work",
							status: "idle",
							activity: { state: "active", lastActivityAt: "2026-06-30T00:00:00Z" },
						},
					],
				},
			],
		});

		const dot = screen
			.getByLabelText("Open idle task receiving work")
			.querySelector<HTMLElement>("[data-session-status]");
		expect(dot).toHaveClass("bg-status-working", "animate-status-pulse");
	});

	it("holds the dot still for idle activity and keeps its PR tone", async () => {
		renderSidebar({
			workspaces: [
				{
					...workspace,
					sessions: [
						{
							...session,
							id: "proj-1-idle-activity",
							title: "idle activity task",
							status: "idle",
							activity: { state: "idle", lastActivityAt: "2026-06-30T00:00:00Z" },
						},
						{
							...session,
							id: "proj-1-idle-draft",
							title: "idle draft task",
							status: "draft",
							scmStatus: "draft",
							activity: { state: "idle", lastActivityAt: "2026-06-30T00:00:00Z" },
							prs: [sidebarPR({ state: "draft" })],
						},
					],
				},
			],
		});


		const idleActivityDot = screen
			.getByLabelText("Open idle activity task")
			.querySelector<HTMLElement>("span.rounded-full");
		const idleDraftDot = screen.getByLabelText("Open idle draft task").querySelector<HTMLElement>("span.rounded-full");

		// An idle session with no pull request stays gray; a parked draft keeps
		// the in-review tone the board gives it, without any motion.
		expect(idleActivityDot).toHaveClass("bg-status-idle");
		expect(idleDraftDot).toHaveClass("bg-status-in-review");
		expect(idleActivityDot).not.toHaveClass("animate-status-pulse");
		expect(idleDraftDot).not.toHaveClass("animate-status-pulse");
	});
});
