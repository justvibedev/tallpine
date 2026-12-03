import "./SidebarProjects.test.setup";
import {
	navigateMock,
	mockParams,
	spawnMock,
	resumeOrchestratorMock,
	workspace,
	session,
	exitedOrchestrator,
	RemoveProjectHandler,
	renderSidebar,
} from "./Sidebar.test.setup";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { type WorkspaceSession, type WorkspaceSummary } from "../types/workspace";
import { sessionInterfaceTransitionStatus } from "../test/interface-transition-fixtures";
import { useUiStore } from "../stores/ui-store";
import { sessionInterfaceTransitionQueryKey } from "../hooks/useSessionInterfaceTransition";

describe("Sidebar", () => {
	it("opens project settings instead of spawning when no orchestrator agent is configured", async () => {
		const user = userEvent.setup();
		renderSidebar({ workspaces: [{ ...workspace, orchestratorAgent: undefined }] });

		await user.click(screen.getByRole("button", { name: "Spawn Project One orchestrator" }));

		expect(useUiStore.getState().settingsModal).toEqual({ scope: "project", projectId: "proj-1" });
		expect(navigateMock).not.toHaveBeenCalled();
		expect(spawnMock).not.toHaveBeenCalled();
	});

	// The sidebar owns its own openOrchestrator, separate from
	// useProjectOrchestratorAction. Clicking Orchestrator on an orchestrator whose
	// agent exited must resume it, not navigate to the dead terminal.
	it("resumes an exited orchestrator instead of opening its dead terminal", async () => {
		const user = userEvent.setup();
		renderSidebar({ workspaces: [{ ...workspace, sessions: [exitedOrchestrator] }] });

		await user.click(screen.getByRole("button", { name: "Open Project One orchestrator" }));

		await waitFor(() => expect(resumeOrchestratorMock).toHaveBeenCalledWith("proj-1-orch"));
		expect(spawnMock).not.toHaveBeenCalled();
	});

	it("opens an exited orchestrator at once and reports a failed resume", async () => {
		const user = userEvent.setup();
		const error = new Error("resume request failed");
		useUiStore.getState().clearGlobalToast();
		vi.spyOn(console, "error").mockImplementation(() => {});
		resumeOrchestratorMock.mockRejectedValueOnce(error);
		renderSidebar({ workspaces: [{ ...workspace, sessions: [exitedOrchestrator] }] });

		await user.click(screen.getByRole("button", { name: "Open Project One orchestrator" }));

		expect(navigateMock).toHaveBeenCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-1", sessionId: "proj-1-orch" },
		});
		await waitFor(() => expect(console.error).toHaveBeenCalledWith("Failed to resume orchestrator:", error));
		expect(useUiStore.getState().globalToast).toMatchObject({
			title: "Resume agent",
			body: "resume request failed",
			tone: "error",
		});
	});

	it("opens an exited orchestrator without resuming during an interface transition", async () => {
		const user = userEvent.setup();
		renderSidebar({
			workspaces: [{ ...workspace, sessions: [exitedOrchestrator] }],
			seed: (client) => {
				client.setQueryData(
					sessionInterfaceTransitionQueryKey(exitedOrchestrator.id),
					sessionInterfaceTransitionStatus(exitedOrchestrator.id),
				);
			},
		});

		await user.click(screen.getByRole("button", { name: "Open Project One orchestrator" }));

		expect(resumeOrchestratorMock).not.toHaveBeenCalled();
		expect(navigateMock).toHaveBeenCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-1", sessionId: "proj-1-orch" },
		});
	});

	it("does not spawn from the sidebar while the orchestrator is provisioning", async () => {
		const user = userEvent.setup();
		useUiStore.getState().setProjectProvisioning("proj-1", true);
		try {
			renderSidebar();

			const spawnButton = screen.getByRole("button", { name: "Spawn Project One orchestrator" });
			expect(spawnButton).toBeDisabled();
			await user.click(spawnButton);

			expect(spawnMock).not.toHaveBeenCalled();
			expect(navigateMock).not.toHaveBeenCalled();
		} finally {
			useUiStore.getState().setProjectProvisioning("proj-1", false);
		}
	});

	it("shows a ConfirmDialog and calls onRemoveProject when confirmed", async () => {
		mockParams.projectId = "proj-1";
		const user = userEvent.setup();
		const onRemoveProject = renderSidebar();

		await user.click(screen.getByLabelText("Project actions for Project One"));
		await user.click(await screen.findByRole("menuitem", { name: "Remove project" }));

		// The ConfirmDialog renders via Radix Portal — find it by role
		const dialog = await screen.findByRole("dialog", { name: "Remove project" });
		expect(dialog).toBeInTheDocument();
		expect(dialog).toHaveTextContent("Project One");

		await user.click(screen.getByRole("button", { name: "Remove" }));
		await waitFor(() => expect(onRemoveProject).toHaveBeenCalledTimes(1));
		expect(navigateMock).toHaveBeenCalledWith({ to: "/" });
	});

	it("keeps focus when removing a project that is not focused", async () => {
		mockParams.projectId = "proj-2";
		const user = userEvent.setup();
		const onRemoveProject = renderSidebar();
		await user.click(screen.getByLabelText("Project actions for Project One"));
		await user.click(await screen.findByRole("menuitem", { name: "Remove project" }));
		await user.click(await screen.findByRole("button", { name: "Remove" }));
		await waitFor(() => expect(onRemoveProject).toHaveBeenCalledTimes(1));
		expect(navigateMock).not.toHaveBeenCalledWith({ to: "/" });
	});

	it("dismisses project removal immediately and shows progress outside the modal", async () => {
		mockParams.projectId = "proj-1";
		let finishRemoval!: () => void;
		const onRemoveProject = vi.fn(
			() =>
				new Promise<void>((resolve) => {
					finishRemoval = resolve;
				}),
		) as RemoveProjectHandler;
		const user = userEvent.setup();
		renderSidebar({ onRemoveProject });

		await user.click(screen.getByLabelText("Project actions for Project One"));
		await user.click(await screen.findByRole("menuitem", { name: "Remove project" }));
		await user.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Remove" }));

		expect(screen.queryByRole("dialog", { name: "Remove project" })).not.toBeInTheDocument();
		expect(navigateMock).toHaveBeenCalledWith({ to: "/" });
		expect(screen.getByRole("status")).toHaveTextContent("Removing Project One");

		finishRemoval();
		await waitFor(() => expect(screen.queryByRole("status")).not.toBeInTheDocument());
	});

	it("does not remove the project when cancellation is clicked in the ConfirmDialog", async () => {
		const user = userEvent.setup();
		const onRemoveProject = renderSidebar();

		await user.click(screen.getByLabelText("Project actions for Project One"));
		await user.click(await screen.findByRole("menuitem", { name: "Remove project" }));

		await screen.findByRole("dialog", { name: "Remove project" });
		await user.click(screen.getByRole("button", { name: "Cancel" }));

		// Dialog should close and the handler must not have fired
		await waitFor(() => expect(screen.queryByRole("dialog", { name: "Remove project" })).not.toBeInTheDocument());
		expect(onRemoveProject).not.toHaveBeenCalled();
	});

	it("keeps the removal dialog dismissed and surfaces failures in the sidebar", async () => {
		mockParams.projectId = "proj-1";
		const user = userEvent.setup();
		const onRemoveProject = vi
			.fn()
			.mockRejectedValueOnce(new Error("Failed to remove project")) as RemoveProjectHandler;
		renderSidebar({ onRemoveProject });

		await user.click(screen.getByLabelText("Project actions for Project One"));
		await user.click(await screen.findByRole("menuitem", { name: "Remove project" }));
		await screen.findByRole("dialog", { name: "Remove project" });
		await user.click(screen.getByRole("button", { name: "Remove" }));

		expect(await screen.findByText("Failed to remove project")).toBeInTheDocument();
		expect(screen.queryByRole("dialog", { name: "Remove project" })).not.toBeInTheDocument();
		expect(navigateMock).toHaveBeenCalledWith({ to: "/" });
	});

	it("requests a new task for the project from the kebab menu", async () => {
		const user = userEvent.setup();
		renderSidebar();
		const before = useUiStore.getState().newTaskRequest?.nonce ?? 0;

		await user.click(screen.getByLabelText("Project actions for Project One"));
		await user.click(await screen.findByRole("menuitem", { name: /New task/ }));

		const request = useUiStore.getState().newTaskRequest;
		expect(request?.projectId).toBe("proj-1");
		expect(request?.nonce ?? 0).toBeGreaterThan(before);
	});

	it("reveals orchestrator and kebab buttons on the project row (no dashboard button)", () => {
		renderSidebar();

		expect(screen.queryByLabelText("Open Project One dashboard")).not.toBeInTheDocument();
		expect(screen.getByLabelText("Spawn Project One orchestrator")).toBeInTheDocument();
		expect(screen.getByLabelText("Project actions for Project One")).toBeInTheDocument();
	});

	it("keeps project row actions in the keyboard tab order without a duplicate disclosure stop", () => {
		renderSidebar({ workspaces: [{ ...workspace, sessions: [session] }] });

		const disclosure = screen.getByLabelText("Toggle Project One sessions");
		expect(disclosure.tagName).toBe("BUTTON");
		// The overlay folder button duplicates the project row's tab stop.
		expect(disclosure).toHaveProperty("tabIndex", -1);
		expect(screen.getByLabelText("Spawn Project One orchestrator")).toHaveProperty("tabIndex", 0);
		expect(screen.getByLabelText("Project actions for Project One")).toHaveProperty("tabIndex", 0);
		expect(screen.getByLabelText("Pin session")).toHaveProperty("tabIndex", 0);
		expect(screen.queryByRole("button", { name: "Rename fix login" })).not.toBeInTheDocument();
		expect(screen.getByLabelText("Archive session")).toHaveProperty("tabIndex", 0);
	});

	it("fades the message age out in favor of the overlaid hover actions", () => {
		const lastUserMessageAt = "2026-06-29T23:55:00Z";
		renderSidebar({
			workspaces: [{ ...workspace, sessions: [{ ...session, lastUserMessageAt }] }],
		});

		const openSession = screen.getByLabelText("Open fix login");
		const label = within(openSession).getByText("fix login");
		const actions = screen.getByLabelText("Pin session").closest("[data-session-actions]");
		const actionButtons = screen.getByLabelText("Pin session").parentElement;
		const time = actions?.querySelector("time");

		expect(openSession).toHaveClass("pr-[36px]");
		expect(openSession).toHaveClass(
			"group-hover/session-row:pr-sidebar-project-actions",
			"group-has-[:focus-visible]/session-row:pr-sidebar-project-actions",
		);
		expect(label).toHaveClass("min-w-0", "flex-1", "truncate");
		expect(actions).toHaveAttribute("data-session-actions");
		expect(actionButtons).toHaveClass(
			"absolute",
			"right-1",
			"gap-0.5",
			"opacity-0",
			"scale-[0.8]",
			"duration-normal",
			"group-has-[:focus-visible]/session-row:pointer-events-auto",
			"group-has-[:focus-visible]/session-row:scale-100",
			"group-has-[:focus-visible]/session-row:opacity-100",
		);
		expect(actionButtons).toHaveAttribute("data-session-action-buttons", "");
		expect(time).toHaveAttribute("datetime", lastUserMessageAt);
		expect(time).toHaveClass(
			"absolute",
			"right-2",
			"opacity-100",
			"group-has-[:focus-visible]/session-row:opacity-0",
		);
		expect(openSession).toHaveClass("pl-1.5");
		expect(openSession.closest("li")).toHaveClass("pl-0.5");
	});

	it("keeps session status and actions stable when an action receives keyboard focus", async () => {
		const user = userEvent.setup();
		renderSidebar({ workspaces: [{ ...workspace, sessions: [session] }] });

		const openSession = screen.getByLabelText("Open fix login");
		const row = openSession.closest<HTMLElement>("[data-session-row]");
		const status = openSession.querySelector("[data-session-status]");

		if (!row) throw new Error("Session row not found");
		expect(status).toBeInTheDocument();
		openSession.focus();
		await user.tab();

		expect(screen.getByLabelText("Pin session")).toHaveFocus();
		expect(row).toContainElement(openSession);
		expect(row).toContainElement(status as HTMLElement);
		expect(row).toContainElement(screen.getByLabelText("Pin session"));
	});

	it("toggles project sessions from the folder icon without selecting the project first", async () => {
		const user = userEvent.setup();
		const other: WorkspaceSummary = {
			id: "proj-2",
			name: "Project Two",
			path: "/repo/project-two",
			orchestratorAgent: "claude-code",
			sessions: [{ ...session, id: "proj-2-1", workspaceId: "proj-2", workspaceName: "Project Two", title: "other task" }],
		};
		renderSidebar({
			workspaces: [{ ...workspace, sessions: [session] }, other],
		});

		expect(screen.getByText("fix login")).toBeInTheDocument();
		expect(screen.getByText("other task")).toBeInTheDocument();

		const folder = screen.getByLabelText("Toggle Project Two sessions");
		expect(folder).toBeTruthy();
		await user.click(folder);

		expect(screen.queryByText("other task")).not.toBeInTheDocument();
		expect(screen.getByText("fix login")).toBeInTheDocument();
		expect(navigateMock).not.toHaveBeenCalled();
	});


	it("uses deliberate interaction recency for both worker order and age", () => {
		const at = "2026-07-05T00:00:00Z";
		const directed = {
			...session, id: "directed", title: "orchestrator directed",
			lastUserMessageAt: "2026-07-01T00:00:00Z", lastInteractionAt: at,
		};
		const human = {
			...session, id: "human", title: "human directed",
			lastUserMessageAt: "2026-07-03T00:00:00Z",
		};
		renderSidebar({ workspaces: [{ ...workspace, sessions: [human, directed] }] });
		const directedButton = screen.getByLabelText("Open orchestrator directed");
		const humanButton = screen.getByLabelText("Open human directed");
		expect(directedButton.compareDocumentPosition(humanButton) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
		expect(document.querySelector(`time[datetime="${at}"]`)).toHaveAttribute("datetime", at);
	});

	it("lists worker sessions by the user's last message, matching the row's message age", () => {
		// Agent activity bumps updatedAt, but must not reorder rows past the shown age.
		const busyAgent: WorkspaceSession = {
			...session,
			id: "proj-1-busy",
			title: "busy agent",
			createdAt: "2026-06-29T00:00:00Z",
			lastUserMessageAt: "2026-07-01T00:00:00Z",
			updatedAt: "2026-07-05T00:00:00Z",
		};
		const recentlyMessaged: WorkspaceSession = {
			...session,
			id: "proj-1-messaged",
			title: "recently messaged",
			createdAt: "2026-06-29T00:00:00Z",
			lastUserMessageAt: "2026-07-03T00:00:00Z",
			updatedAt: "2026-07-03T00:00:00Z",
		};
		const neverMessaged: WorkspaceSession = {
			...session,
			id: "proj-1-never-messaged",
			title: "never messaged",
			createdAt: "2026-07-02T00:00:00Z",
			updatedAt: "2026-07-06T00:00:00Z",
		};
		const invalidMessage: WorkspaceSession = {
			...session,
			id: "proj-1-invalid-message",
			title: "invalid message",
			createdAt: "2026-06-28T00:00:00Z",
			lastUserMessageAt: "not-a-timestamp",
			updatedAt: "2026-07-07T00:00:00Z",
		};
		const tieOlderUpdate: WorkspaceSession = {
			...session,
			id: "proj-1-tie-older",
			title: "tie older update",
			createdAt: "2026-06-27T00:00:00Z",
			updatedAt: "2026-06-27T00:00:00Z",
		};
		const tieNewerUpdate: WorkspaceSession = {
			...session,
			id: "proj-1-tie-newer",
			title: "tie newer update",
			createdAt: "2026-06-27T00:00:00Z",
			updatedAt: "2026-06-28T00:00:00Z",
		};
		renderSidebar({
			workspaces: [{
				...workspace,
				sessions: [busyAgent, tieOlderUpdate, recentlyMessaged, invalidMessage, neverMessaged, tieNewerUpdate],
			}],
		});

		const sessionButtons = Array.from(document.querySelectorAll<HTMLButtonElement>('[data-session-row] button[aria-label^="Open "]'));
		expect(sessionButtons.map((button) => button.getAttribute("aria-label"))).toEqual([
			"Open recently messaged",
			"Open never messaged",
			"Open busy agent",
			"Open invalid message",
			"Open tie newer update",
			"Open tie older update",
		]);
	});

	it("navigates to the project board when a project with worker sessions is clicked", async () => {
		const user = userEvent.setup();
		renderSidebar({ workspaces: [{ ...workspace, sessions: [session] }] });

		// Click the project name text — it's inside SidebarMenuButton and bubbles up to onProjectClick.
		await user.click(screen.getByText("Project One"));

		expect(navigateMock).toHaveBeenCalledWith({ to: "/projects/$projectId", params: { projectId: "proj-1" } });
	});

	it("opens the board, not the orchestrator, when an empty project row is clicked", async () => {
		renderSidebar({ workspaces: [{ ...workspace, sessions: [] }] });
		await userEvent.click(screen.getByText("Project One"));
		expect(navigateMock).toHaveBeenCalledWith({ to: "/projects/$projectId", params: { projectId: "proj-1" } });
		expect(spawnMock).not.toHaveBeenCalled();
	});

	it.each([false, true])("opens an empty project's orchestrator from its button (existing: %s)", async (existing) => {
		const orchestrator: WorkspaceSession = { ...session, id: "proj-1-orc", kind: "orchestrator", title: "Orchestrator" };
		spawnMock.mockResolvedValue(orchestrator.id);
		renderSidebar({ workspaces: [{ ...workspace, sessions: existing ? [orchestrator] : [] }] });
		await userEvent.click(screen.getByRole("button", { name: existing ? "Open Project One orchestrator" : "Spawn Project One orchestrator" }));
		await waitFor(() => expect(navigateMock).toHaveBeenCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-1", sessionId: orchestrator.id },
		}));
		expect(spawnMock).toHaveBeenCalledTimes(existing ? 0 : 1);
	});

	it("returns to the project board from an orchestrator session without collapsing", async () => {
		const user = userEvent.setup();
		const orchestrator: WorkspaceSession = {
			...session,
			id: "proj-1-orc",
			title: "Orchestrator",
			kind: "orchestrator",
		};
		mockParams.projectId = "proj-1";
		mockParams.sessionId = "proj-1-orc";
		renderSidebar({
			workspaces: [{ ...workspace, sessions: [orchestrator, session] }],
		});

		expect(screen.getByLabelText("Open fix login")).toBeInTheDocument();

		await user.click(screen.getByText("Project One"));

		expect(navigateMock).toHaveBeenCalledWith({ to: "/projects/$projectId", params: { projectId: "proj-1" } });
		expect(screen.getByLabelText("Open fix login")).toBeInTheDocument();
		expect(screen.getByText("Project One").closest("button")).toHaveAttribute("aria-expanded", "true");
	});

	it("collapses an expanded project when its board is already active", async () => {
		const user = userEvent.setup();
		mockParams.projectId = "proj-1";
		mockParams.sessionId = undefined;
		renderSidebar({
			workspaces: [{ ...workspace, sessions: [session] }],
		});

		expect(screen.getByLabelText("Open fix login")).toBeInTheDocument();

		await user.click(screen.getByText("Project One"));

		expect(navigateMock).not.toHaveBeenCalled();
		expect(screen.queryByLabelText("Open fix login")).not.toBeInTheDocument();
		expect(screen.getByText("Project One").closest("button")).toHaveAttribute("aria-expanded", "false");
	});

	it("expands a collapsed project when opening its orchestrator", async () => {
		const user = userEvent.setup();
		const orchestrator: WorkspaceSession = {
			...session,
			id: "proj-1-orc",
			title: "Orchestrator",
			kind: "orchestrator",
		};
		renderSidebar({
			workspaces: [{ ...workspace, sessions: [orchestrator, session] }],
		});

		await user.click(screen.getByLabelText("Toggle Project One sessions"));
		expect(screen.queryByLabelText("Open fix login")).not.toBeInTheDocument();
		expect(screen.getByText("Project One").closest("button")).toHaveAttribute("aria-expanded", "false");

		await user.click(screen.getByRole("button", { name: "Open Project One orchestrator" }));

		expect(navigateMock).toHaveBeenCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-1", sessionId: "proj-1-orc" },
		});
		expect(screen.getByLabelText("Open fix login")).toBeInTheDocument();
		expect(screen.getByText("Project One").closest("button")).toHaveAttribute("aria-expanded", "true");
	});
});
