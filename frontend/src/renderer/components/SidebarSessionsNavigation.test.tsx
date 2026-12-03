import "./SidebarSessions.test.setup";
import {
	navigateMock,
	mockParams,
	postMock,
	workspace,
	session,
	confirmArchiveFromRow,
	renderSidebar,
} from "./Sidebar.test.setup";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

describe("Sidebar", () => {
	it("shows sessions on load and hides them once collapsed", async () => {
		const user = userEvent.setup();
		const workspaceWithSessions = {
			...workspace,
			sessions: [session, { ...session, id: "proj-1-2", title: "second task" }],
		};
		renderSidebar({ workspaces: [workspaceWithSessions] });

		expect(screen.getByLabelText("Open fix login")).toBeInTheDocument();
		expect(screen.getByLabelText("Open second task")).toBeInTheDocument();

		// Collapse via folder icon
		const folder = screen.getByLabelText("Toggle Project One sessions");
		expect(folder).toBeTruthy();
		await user.click(folder);

		expect(screen.queryByLabelText("Open fix login")).not.toBeInTheDocument();
		expect(screen.queryByLabelText("Open second task")).not.toBeInTheDocument();
	});

	it("starts every project collapsed when the expanded-project store is empty", () => {
		renderSidebar({
			expandedProjectIds: [],
			workspaces: [{ ...workspace, sessions: [session] }],
		});

		expect(screen.queryByLabelText("Open fix login")).not.toBeInTheDocument();
		expect(screen.getByLabelText("Toggle Project One sessions")).toHaveAttribute(
			"aria-expanded",
			"false",
		);
	});

	it("reveals the active project when opening a worker-session deep link", async () => {
		const user = userEvent.setup();
		mockParams.projectId = workspace.id;
		mockParams.sessionId = session.id;
		renderSidebar({
			expandedProjectIds: [],
			workspaces: [{ ...workspace, sessions: [session] }],
		});

		expect(screen.getByLabelText("Open fix login")).toBeInTheDocument();
		expect(screen.getByLabelText("Toggle Project One sessions")).toHaveAttribute(
			"aria-expanded",
			"true",
		);

		await user.click(screen.getByLabelText("Toggle Project One sessions"));
		expect(screen.queryByLabelText("Open fix login")).not.toBeInTheDocument();
		expect(screen.getByLabelText("Toggle Project One sessions")).toHaveAttribute(
			"aria-expanded",
			"false",
		);
	});

	it("restores only the projects saved as expanded and persists toggles", async () => {
		const user = userEvent.setup();
		const secondWorkspace = {
			...workspace,
			id: "proj-2",
			name: "Project Two",
			sessions: [{ ...session, id: "proj-2-1", title: "second task" }],
		};
		renderSidebar({
			expandedProjectIds: [workspace.id],
			workspaces: [{ ...workspace, sessions: [session] }, secondWorkspace],
		});

		expect(screen.getByLabelText("Open fix login")).toBeInTheDocument();
		expect(screen.queryByLabelText("Open second task")).not.toBeInTheDocument();

		await user.click(screen.getByLabelText("Toggle Project One sessions"));
		expect(JSON.parse(window.localStorage.getItem("ao.sidebar.expanded-projects") ?? "null")).toEqual([]);
	});

	it("hides all sessions when project is collapsed via folder icon", async () => {
		const user = userEvent.setup();
		mockParams.projectId = "proj-1";
		mockParams.sessionId = "proj-1-2";
		renderSidebar({
			workspaces: [
				{
					...workspace,
					sessions: [session, { ...session, id: "proj-1-2", title: "second task" }],
				},
			],
		});

		const projectRow = screen.getByText("Project One").closest('button, [role="button"]')!;
		// Project starts expanded — sessions visible
		expect(screen.getByLabelText("Open second task")).toBeInTheDocument();
		expect(screen.getByLabelText("Open fix login")).toBeInTheDocument();
		expect(projectRow).toHaveAttribute("aria-expanded", "true");

		// Collapse via folder icon
		const folder = screen.getByLabelText("Toggle Project One sessions");
		expect(folder).toBeTruthy();
		await user.click(folder);

		expect(projectRow).toHaveAttribute("aria-expanded", "false");
		expect(screen.queryByLabelText("Open second task")).not.toBeInTheDocument();
		expect(screen.queryByLabelText("Open fix login")).not.toBeInTheDocument();
	});

	it("keeps merged sessions in the list until they are terminated", async () => {
		renderSidebar({
			workspaces: [
				{
					...workspace,
					sessions: [
						{ ...session, id: "merged-live", title: "merged live task", status: "merged", isTerminated: false },
						{ ...session, id: "merged-done", title: "merged terminated task", status: "merged", isTerminated: true },
					],
				},
			],
		});


		expect(screen.getByLabelText("Open merged live task")).toBeInTheDocument();
		expect(screen.queryByLabelText("Open merged terminated task")).not.toBeInTheDocument();
	});

	it("confirms before archiving a session and names the action archive, not delete", async () => {
		renderSidebar({ workspaces: [{ ...workspace, sessions: [session] }] });

		const row = screen.getByLabelText("Open fix login").closest<HTMLElement>("[data-session-row]")!;
		const archiveButton = within(row).getByLabelText("Archive session");
		expect(archiveButton.querySelector("svg")).toHaveClass("lucide-archive");

		fireEvent.click(archiveButton);
		expect(postMock).not.toHaveBeenCalled();

		const dialog = await screen.findByRole("dialog", {
			name: "Are you sure you want to archive this session?",
		});
		expect(dialog).toHaveTextContent("You can always restore it from the Archive section later.");
		fireEvent.click(within(dialog).getByRole("button", { name: "No" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
		expect(postMock).not.toHaveBeenCalled();

		await confirmArchiveFromRow(row);

		await waitFor(() =>
			expect(postMock).toHaveBeenCalledWith(
				"/api/v1/sessions/{sessionId}/kill",
				expect.objectContaining({ params: { path: { sessionId: "proj-1-1" } } }),
			),
		);
	});

	it("shifts to the adjacent session when deleting the active session", async () => {
		mockParams.projectId = "proj-1";
		mockParams.sessionId = "proj-1-2";
		renderSidebar({
			workspaces: [
				{
					...workspace,
					sessions: [
						{ ...session, id: "proj-1-1", title: "first task", updatedAt: "2026-06-30T00:00:00Z" },
						{ ...session, id: "proj-1-2", title: "second task", updatedAt: "2026-06-30T01:00:00Z" },
					],
				},
			],
		});

		const row = screen.getByLabelText("Open second task").closest<HTMLElement>("[data-session-row]")!;
		await confirmArchiveFromRow(row);

		await waitFor(() =>
			expect(postMock).toHaveBeenCalledWith(
				"/api/v1/sessions/{sessionId}/kill",
				expect.objectContaining({ params: { path: { sessionId: "proj-1-2" } } }),
			),
		);
		await waitFor(() =>
			expect(navigateMock).toHaveBeenCalledWith({
				to: "/projects/$projectId/sessions/$sessionId",
				params: { projectId: "proj-1", sessionId: "proj-1-1" },
			}),
		);
	});

	it("shifts to the orchestrator when killing the only worker session in a project with an active orchestrator", async () => {
		mockParams.projectId = "proj-1";
		mockParams.sessionId = "proj-1-1";
		renderSidebar({
			workspaces: [
				{
					...workspace,
					sessions: [
						{ ...session, id: "proj-1-1", title: "sole worker" },
						{
							...session,
							id: "orch-1",
							title: "Orchestrator",
							kind: "orchestrator",
							isTerminated: false,
						},
					],
				},
			],
		});

		const row = screen.getByLabelText("Open sole worker").closest<HTMLElement>("[data-session-row]")!;
		await confirmArchiveFromRow(row);

		await waitFor(() =>
			expect(postMock).toHaveBeenCalledWith(
				"/api/v1/sessions/{sessionId}/kill",
				expect.objectContaining({ params: { path: { sessionId: "proj-1-1" } } }),
			),
		);

		await waitFor(() =>
			expect(navigateMock).toHaveBeenCalledWith({
				to: "/projects/$projectId/sessions/$sessionId",
				params: { projectId: "proj-1", sessionId: "orch-1" },
			}),
		);
	});

	it("shifts to the project board when killing the only worker session in a project without an orchestrator", async () => {
		mockParams.projectId = "proj-1";
		mockParams.sessionId = "proj-1-1";
		renderSidebar({
			workspaces: [
				{
					...workspace,
					sessions: [{ ...session, id: "proj-1-1", title: "sole worker" }],
				},
			],
		});

		const row = screen.getByLabelText("Open sole worker").closest<HTMLElement>("[data-session-row]")!;
		await confirmArchiveFromRow(row);

		await waitFor(() =>
			expect(postMock).toHaveBeenCalledWith(
				"/api/v1/sessions/{sessionId}/kill",
				expect.objectContaining({ params: { path: { sessionId: "proj-1-1" } } }),
			),
		);

		await waitFor(() =>
			expect(navigateMock).toHaveBeenCalledWith({
				to: "/projects/$projectId",
				params: { projectId: "proj-1" },
			}),
		);
	});

	it("does not navigate away when killing an inactive session", async () => {
		mockParams.projectId = "proj-1";
		mockParams.sessionId = "proj-1-1";
		renderSidebar({
			workspaces: [
				{
					...workspace,
					sessions: [
						{ ...session, id: "proj-1-1", title: "active task", updatedAt: "2026-06-30T00:00:00Z" },
						{ ...session, id: "proj-1-2", title: "inactive task", updatedAt: "2026-06-30T01:00:00Z" },
					],
				},
			],
		});

		const row = screen.getByLabelText("Open inactive task").closest<HTMLElement>("[data-session-row]")!;
		await confirmArchiveFromRow(row);

		await waitFor(() =>
			expect(postMock).toHaveBeenCalledWith(
				"/api/v1/sessions/{sessionId}/kill",
				expect.objectContaining({ params: { path: { sessionId: "proj-1-2" } } }),
			),
		);
		expect(navigateMock).not.toHaveBeenCalled();
	});

	it("shifts to the next session when killing an active pinned session", async () => {
		mockParams.projectId = "proj-1";
		mockParams.sessionId = "proj-1-2";
		renderSidebar({
			workspaces: [
				{
					...workspace,
					sessions: [
						{ ...session, id: "proj-1-1", title: "first task", isPinned: false, updatedAt: "2026-06-30T00:00:00Z" },
						{ ...session, id: "proj-1-2", title: "pinned task", isPinned: true, pinnedAt: "2026-06-30T01:00:00Z", updatedAt: "2026-06-30T01:00:00Z" },
					],
				},
			],
		});

		const pinnedList = screen.getByTestId("pinned-session-list");
		const row = within(pinnedList).getByLabelText("Open pinned task").closest<HTMLElement>("[data-session-row]")!;
		await confirmArchiveFromRow(row);

		await waitFor(() =>
			expect(postMock).toHaveBeenCalledWith(
				"/api/v1/sessions/{sessionId}/kill",
				expect.objectContaining({ params: { path: { sessionId: "proj-1-2" } } }),
			),
		);
		await waitFor(() =>
			expect(navigateMock).toHaveBeenCalledWith({
				to: "/projects/$projectId/sessions/$sessionId",
				params: { projectId: "proj-1", sessionId: "proj-1-1" },
			}),
		);
	});

	it("keeps pinned sessions with the same ID distinct across local and two hosts", () => {
		mockParams.hostId = "box-b";
		mockParams.projectId = "proj-1";
		mockParams.sessionId = "shared";
		const pinned = { ...session, id: "shared", title: "shared task", isPinned: true, pinnedAt: "2026-06-30T01:00:00Z" };
		renderSidebar({
			workspaces: [{ ...workspace, sessions: [pinned] }],
			remoteHosts: [
				{ hostId: "box-a", label: "Host A", url: "http://box-a:3011", status: "connected" },
				{ hostId: "box-b", label: "Host B", url: "http://box-b:3011", status: "connected" },
			],
			remoteWorkspaces: [
				{ ...workspace, hostId: "box-a", sessions: [{ ...pinned, hostId: "box-a" }] },
				{ ...workspace, hostId: "box-b", sessions: [{ ...pinned, hostId: "box-b" }] },
			],
		});
		const list = screen.getByTestId("pinned-session-list");
		const hostA = within(list).getByText("Host A").closest<HTMLElement>("[data-session-row]")!;
		const hostB = within(list).getByText("Host B").closest<HTMLElement>("[data-session-row]")!;
		const local = within(list).getByRole("button", { name: "Open shared task" });
		expect(within(hostA).getByRole("button", { name: "Open shared task · Host A" })).not.toHaveAttribute("aria-current");
		expect(within(hostB).getByRole("button", { name: "Open shared task · Host B" })).toHaveAttribute("aria-current", "page");
		fireEvent.click(within(hostA).getByRole("button", { name: "Open shared task · Host A" }));
		expect(navigateMock).toHaveBeenLastCalledWith({ to: "/host/$hostId/project/$projectId/session/$sessionId", params: { hostId: "box-a", projectId: "proj-1", sessionId: "shared" } });
		fireEvent.click(within(hostB).getByRole("button", { name: "Open shared task · Host B" }));
		expect(navigateMock).toHaveBeenLastCalledWith({ to: "/host/$hostId/project/$projectId/session/$sessionId", params: { hostId: "box-b", projectId: "proj-1", sessionId: "shared" } });
		fireEvent.click(local);
		expect(navigateMock).toHaveBeenLastCalledWith({ to: "/projects/$projectId/sessions/$sessionId", params: { projectId: "proj-1", sessionId: "shared" } });
	});

	it("shifts to the adjacent session when killing an active pinned session with multiple remaining sessions", async () => {
		mockParams.projectId = "proj-1";
		mockParams.sessionId = "proj-1-1";
		renderSidebar({
			workspaces: [
				{
					...workspace,
					sessions: [
						{ ...session, id: "proj-1-3", title: "newest task", updatedAt: "2026-06-30T02:00:00Z" },
						{ ...session, id: "proj-1-2", title: "middle task", updatedAt: "2026-06-30T01:00:00Z" },
						{ ...session, id: "proj-1-1", title: "oldest pinned task", isPinned: true, pinnedAt: "2026-06-30T00:00:00Z", updatedAt: "2026-06-30T00:00:00Z" },
					],
				},
			],
		});

		const pinnedList = screen.getByTestId("pinned-session-list");
		const row = within(pinnedList).getByLabelText("Open oldest pinned task").closest<HTMLElement>("[data-session-row]")!;
		await confirmArchiveFromRow(row);

		await waitFor(() =>
			expect(postMock).toHaveBeenCalledWith(
				"/api/v1/sessions/{sessionId}/kill",
				expect.objectContaining({ params: { path: { sessionId: "proj-1-1" } } }),
			),
		);
		await waitFor(() =>
			expect(navigateMock).toHaveBeenCalledWith({
				to: "/projects/$projectId/sessions/$sessionId",
				params: { projectId: "proj-1", sessionId: "proj-1-2" },
			}),
		);
	});

	it("navigates optimistically when killing the active session", async () => {
		mockParams.projectId = "proj-1";
		mockParams.sessionId = "proj-1-1";
		let resolveKill: (() => void) | undefined;
		postMock.mockImplementation(
			() =>
				new Promise((resolve) => {
					resolveKill = () => resolve({ data: { ok: true }, error: undefined, response: new Response(null, { status: 200 }) });
				}),
		);
		renderSidebar({
			workspaces: [
				{
					...workspace,
					sessions: [
						{ ...session, id: "proj-1-1", title: "first task", updatedAt: "2026-06-30T00:00:00Z" },
					],
				},
			],
		});

		const row = screen.getByLabelText("Open first task").closest<HTMLElement>("[data-session-row]")!;
		await confirmArchiveFromRow(row);

		// Navigation occurs optimistically on click rather than waiting for daemon round-trip.
		expect(navigateMock).toHaveBeenCalledWith({
			to: "/projects/$projectId",
			params: { projectId: "proj-1" },
		});

		resolveKill?.();
	});
});
