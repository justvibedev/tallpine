import { ShellRoute, renderShell, shellMocks, workspaces, zoomMocks } from "./shell-new-session-shortcut.test.setup";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { CancelledError, type QueryClient } from "@tanstack/react-query";
import { Suspense } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { useSidebarOrderStore } from "../stores/sidebar-order-store";
import { useUiStore } from "../stores/ui-store";
import type { WorkspaceSummary } from "../types/workspace";
import { Route } from "../routes/_shell";
import { apiClient } from "../lib/api-client";

describe("shell workspace startup", () => {
	// The shell lazy-loads the starting chat; warm the module so the first render
	// that needs it resolves within findBy's default timeout.
	beforeAll(async () => {
		await import("../components/chat/OrchestratorStartingChat");
	});
	it("rechecks a connected host when its session queries fail", async () => {
		useUiStore.setState({ remoteHosts: true });
		const view = await renderShell();
		await waitFor(() => expect(shellMocks.listRemoteHosts).toHaveBeenCalledTimes(1));

		shellMocks.state.remoteFailedHostIds = ["box-a"];
		view.rerender(<Suspense fallback={null}><ShellRoute /></Suspense>);
		await waitFor(() => expect(shellMocks.listRemoteHosts).toHaveBeenCalledTimes(2));

		view.rerender(<Suspense fallback={null}><ShellRoute /></Suspense>);
		expect(shellMocks.listRemoteHosts).toHaveBeenCalledTimes(2);
	});

	it("opens the shared Project settings dialog for the selected remote host", async () => {
		shellMocks.state.remoteWorkspaces = [
			{ hostId: "box-a", id: "shared", name: "Shared", path: "/a", sessions: [] },
			{ hostId: "box-b", id: "shared", name: "Shared", path: "/b", sessions: [] },
		] as WorkspaceSummary[];
		await renderShell();

		act(() => shellMocks.state.configureRemoteProject?.("box-b", "shared"));
		expect(useUiStore.getState().settingsModal).toEqual({ scope: "project", projectId: "shared", hostId: "box-b" });
	});

	it("leaves a remote session only when removing its project on the same host", async () => {
		useUiStore.setState({ remoteHosts: true });
		shellMocks.state.routeParams = { hostId: "box-a", sessionId: "same-session" };
		shellMocks.state.remoteWorkspaces = [
			{ hostId: "box-a", id: "project-a", sessions: [{ id: "same-session" }] },
			{ hostId: "box-b", id: "project-b", sessions: [{ id: "same-session" }] },
		] as WorkspaceSummary[];
		await renderShell();

		await shellMocks.state.removeRemoteProject?.("box-b", "project-b");
		expect(shellMocks.navigate).not.toHaveBeenCalled();
		await shellMocks.state.removeRemoteProject?.("box-a", "project-a");
		expect(shellMocks.navigate).toHaveBeenCalledWith({ to: "/" });
	});

	it("leaves chat hibernation to the daemon's durable setting", async () => {
		shellMocks.state.daemonStatus = { state: "ready", port: 4777, pid: 101 };
		await renderShell();
		await new Promise((resolve) => setTimeout(resolve, 20));
		expect(apiClient.PATCH).not.toHaveBeenCalledWith("/api/v1/settings/chat-hibernation", expect.anything());
	});

	it("routes duplicate-path project adds to the registered project and shows a toast", async () => {
		shellMocks.state.daemonStatus = { state: "ready", port: 4777 };
		vi.mocked(apiClient.POST).mockResolvedValueOnce({
			data: undefined,
			error: {
				code: "PATH_ALREADY_REGISTERED",
				message: "A project at this path is already registered",
			},
		});

		await renderShell();

		await expect(
			shellMocks.state.shellValue?.createProject?.({
				path: "/one/",
				workerAgent: "codex",
				orchestratorAgent: "codex",
			}),
		).resolves.toBeUndefined();

		expect(shellMocks.navigate).toHaveBeenCalledWith({
			to: "/projects/$projectId",
			params: { projectId: "proj-1" },
		});
		expect(screen.getByTestId("global-toast")).toHaveTextContent("Project already added");
	});

	it("finishes clone provisioning after registration committed but its response was lost", async () => {
		shellMocks.state.daemonStatus = { state: "ready", port: 4777 };
		shellMocks.state.routeParams = { projectId: "proj-1" };
		vi.mocked(apiClient.POST)
			.mockReset()
			.mockRejectedValueOnce(new TypeError("Failed to fetch"))
			.mockResolvedValueOnce({ error: {
				code: "PATH_ALREADY_REGISTERED", message: "Already registered", details: { existingProjectId: "proj-1" },
			} })
			.mockResolvedValueOnce({ data: { session: {
				id: "orch-existing", projectId: "proj-1", kind: "orchestrator", mode: "chat",
			} } });
		await renderShell();
		const input = { path: "/one", workerAgent: "codex", orchestratorAgent: "codex", clonePreparationId: "prepared" };
		await expect(shellMocks.state.shellValue?.createProject?.(input)).rejects.toThrow("Failed to fetch");
		await expect(shellMocks.state.shellValue?.createProject?.(input)).resolves.toBeUndefined();
		await waitFor(() => expect(shellMocks.navigate).toHaveBeenCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-1", sessionId: "orch-existing" },
		}));
		expect(apiClient.POST).toHaveBeenCalledWith("/api/v1/sessions", {
			body: { projectId: "proj-1", kind: "orchestrator", harness: "codex" },
		});
		expect(apiClient.POST).toHaveBeenCalledTimes(3);
		expect(useUiStore.getState().provisioningProjectIds.has("proj-1")).toBe(false);
	});

	it("uses the daemon project identity when an imported path is an alias", async () => {
		shellMocks.state.daemonStatus = { state: "ready", port: 4777 };
		vi.mocked(apiClient.POST).mockResolvedValueOnce({ error: {
			code: "PATH_ALREADY_REGISTERED", message: "Already registered", details: { existingProjectId: "proj-1" },
		} });
		await renderShell();
		await expect(shellMocks.state.shellValue?.createProject?.({
			path: "/alias/one", workerAgent: "codex", orchestratorAgent: "codex",
		})).resolves.toBeUndefined();
		expect(shellMocks.navigate).toHaveBeenCalledWith({
			to: "/projects/$projectId", params: { projectId: "proj-1" },
		});
	});

	it("refreshes a stale project list before opening the daemon's registered identity", async () => {
		shellMocks.state.daemonStatus = { state: "ready", port: 4777 };
		vi.mocked(apiClient.POST).mockResolvedValueOnce({ error: {
			code: "PATH_ALREADY_REGISTERED", message: "Already registered", details: { existingProjectId: "new-registration" },
		} });
		await renderShell();
		shellMocks.queryClient.fetchQuery.mockResolvedValueOnce([{ ...workspaces[0], id: "new-registration", path: "/canonical" }]);
		await expect(shellMocks.state.shellValue?.createProject?.({ path: "/alias", workerAgent: "codex", orchestratorAgent: "codex" })).resolves.toBeUndefined();
		expect(shellMocks.queryClient.fetchQuery).toHaveBeenCalledWith(expect.objectContaining({ staleTime: 0, retry: false }));
		expect(shellMocks.navigate).toHaveBeenCalledWith({ to: "/projects/$projectId", params: { projectId: "new-registration" } });
	});

	it.each([undefined, null, 123, [], "", "missing", "../outside"])(
		"does not navigate to an unverified conflict identity: %j", async (existingProjectId) => {
			shellMocks.state.daemonStatus = { state: "ready", port: 4777 };
			vi.mocked(apiClient.POST).mockResolvedValueOnce({ error: {
				code: "PATH_ALREADY_REGISTERED", message: "Already registered", requestId: "request-4403", details: { existingProjectId },
			} });
			await renderShell();
			await expect(shellMocks.state.shellValue?.createProject?.({ path: "/unknown", workerAgent: "codex", orchestratorAgent: "codex" })).rejects.toMatchObject({
				code: "PATH_ALREADY_REGISTERED", requestId: "request-4403", details: { existingProjectId },
			});
			expect(shellMocks.navigate).not.toHaveBeenCalled();
		},
	);

	it("preserves the original conflict when refreshing registered projects fails", async () => {
		shellMocks.state.daemonStatus = { state: "ready", port: 4777 };
		vi.mocked(apiClient.POST).mockResolvedValueOnce({ error: {
			code: "PATH_ALREADY_REGISTERED", message: "Already registered", details: { existingProjectId: "not-cached" },
		} });
		await renderShell();
		shellMocks.queryClient.fetchQuery.mockRejectedValueOnce(new Error("refresh failed"));
		await expect(shellMocks.state.shellValue?.createProject?.({ path: "/unknown", workerAgent: "codex", orchestratorAgent: "codex" })).rejects.toMatchObject({ code: "PATH_ALREADY_REGISTERED", message: "Already registered" });
		expect(shellMocks.navigate).not.toHaveBeenCalled();
	});

	it("forwards an explicit default branch when creating a local project", async () => {
		shellMocks.state.daemonStatus = { state: "ready", port: 4777 };
		vi.mocked(apiClient.POST).mockResolvedValueOnce({
			data: {
				project: {
					id: "proj-new",
					name: "proj-new",
					kind: "single_repo",
					path: "/repo/project",
					workspaceRepos: [],
				},
			},
		});

		await renderShell();

		await shellMocks.state.shellValue?.createProject?.({
			path: "/repo/project",
			defaultBranch: "main",
			workerAgent: "codex",
			orchestratorAgent: "codex",
		});

		expect(apiClient.POST).toHaveBeenCalledWith("/api/v1/projects", {
			body: {
				path: "/repo/project",
				asWorkspace: undefined,
				config: {
					defaultBranch: "main",
					worker: { agent: "codex" },
					orchestrator: { agent: "codex" },
				},
			},
		});
	});


	it("opens optimistic chat during submission without a loading page", async () => {
		useUiStore.getState().setProjectCreationPending(true);
		const view = await renderShell();
		const composer = await screen.findByLabelText("Message the agent");
		expect(composer.closest("form")).toHaveAttribute("data-starting", "true");
		expect(screen.getByTestId("session-workspace-topbar")).toBeVisible();
		shellMocks.state.routeParams = { projectId: "proj-1" };
		act(() => {
			useUiStore.getState().setProjectProvisioning("proj-1", true);
			useUiStore.getState().setProjectCreationPending(false);
		});
		view.rerender(<Suspense fallback={null}><ShellRoute /></Suspense>);
		expect(screen.getByText("Getting your project ready")).toBeInTheDocument();
		shellMocks.state.routeParams = { projectId: "proj-1", sessionId: "sess-1" };
		view.rerender(<Suspense fallback={null}><ShellRoute /></Suspense>);
		expect(screen.getByLabelText("Message the agent")).toBe(composer);
		expect(screen.getByText("Getting your project ready")).toBeInTheDocument();
		act(() => useUiStore.getState().setProjectProvisioning("proj-1", false));
		expect(screen.queryByText("Getting your project ready")).not.toBeInTheDocument();
	});

	const spawnNewProject = () => {
		shellMocks.state.daemonStatus = { state: "ready", port: 3101 };
		vi.mocked(apiClient.POST)
			.mockResolvedValueOnce({ data: { project: { id: "proj-new", name: "New", kind: "single_repo", path: "/repo/new" } } })
			.mockResolvedValueOnce({ data: { session: { id: "orch-new", projectId: "proj-new", kind: "orchestrator", mode: "chat", provisionState: "provisioning" } } });
	};

	it.each([
		{ savedOrder: ["proj-2", "proj-1"] },
		{ savedOrder: ["proj-2", "proj-1", "proj-new"] },
	])("saves a newly created project first ahead of saved order $savedOrder", async ({ savedOrder }) => {
		spawnNewProject();
		useSidebarOrderStore.getState().setProjectOrder(savedOrder);
		await renderShell();
		await shellMocks.state.shellValue?.createProject?.({ path: "/repo/new", workerAgent: "codex", orchestratorAgent: "codex" });

		expect(useSidebarOrderStore.getState().projectOrder).toEqual(["proj-new", "proj-2", "proj-1"]);
		expect(JSON.parse(window.localStorage.getItem("ao.sidebar.project-order") ?? "null")).toEqual(["proj-new", "proj-2", "proj-1"]);
	});

	it("opens the returned orchestrator without waiting for a workspace refetch", async () => {
		spawnNewProject();
		shellMocks.state.routeParams = { projectId: "proj-new" };
		await renderShell();
		await shellMocks.state.shellValue?.createProject?.({ path: "/repo/new", workerAgent: "codex", orchestratorAgent: "codex" });
		await waitFor(() => expect(shellMocks.navigate).toHaveBeenCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-new", sessionId: "orch-new" },
		}));
		const publish = shellMocks.queryClient.setQueryData.mock.calls.at(-1)?.[1] as (current: WorkspaceSummary[]) => WorkspaceSummary[];
		expect(publish([{ ...workspaces[0], id: "proj-new", name: "New", sessions: [] }])[0].sessions[0]).toMatchObject({ id: "orch-new", mode: "chat", provisionState: "provisioning" });
		expect(useUiStore.getState().provisioningProjectIds.has("proj-new")).toBe(false);
	});

	it("does not pull the user back to a new orchestrator after they left the project", async () => {
		spawnNewProject();
		shellMocks.state.routeParams = { projectId: "other" };
		await renderShell();
		await shellMocks.state.shellValue?.createProject?.({ path: "/repo/new", workerAgent: "codex", orchestratorAgent: "codex" });
		await waitFor(() => expect(useUiStore.getState().provisioningProjectIds.has("proj-new")).toBe(false));
		expect(shellMocks.navigate).not.toHaveBeenCalledWith(expect.objectContaining({ to: "/projects/$projectId/sessions/$sessionId" }));
	});

	it("leaves the session topbar row to the session split instead of reserving a full-width shell row", async () => {
		shellMocks.state.routeParams = { sessionId: "sess-1" };
		await renderShell();

		const sidebar = screen.getByTestId("sidebar");
		expect(screen.queryByTestId("session-topbar-host")).not.toBeInTheDocument();
		// The route shell owns only the frame. SessionView places its topbar host
		// inside the terminal panel so the inspector header can occupy this row too.
		expect(sidebar).not.toHaveAttribute("data-topbar-offset", "session");
		expect(document.querySelector(".center-panel-shell--session > .center-panel-surface")).toBeInTheDocument();
	});

	it("keeps the macOS zoom/topbar token writer mounted in the shell", async () => {
		zoomMocks.useWindowZoomFactor.mockClear();
		await renderShell();
		expect(zoomMocks.useWindowZoomFactor).toHaveBeenCalled();
	});

	it("mounts the icon rail beside the Sessions panel with the rail width on the provider", async () => {
		await renderShell();

		const rail = document.querySelector('[data-slot="shell-nav-rail"]');
		expect(rail).toBeInTheDocument();
		// The rail paints after the panel so it stays on top while the panel slides away.
		expect(screen.getByTestId("sidebar").compareDocumentPosition(rail!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
		expect(screen.getByTestId("sidebar-provider").className).toContain("[--tallpine-rail-w:var(--size-sidebar-icon)]");
	});

	it("reveals the shell while session recovery remains pending", async () => {
		const checking: WorkspaceSummary[] = workspaces.map((workspace) => ({ ...workspace,
			sessions: workspace.sessions.map((session) => ({ ...session, statusReadiness: "checking" })),
		}));
		shellMocks.state.daemonStatus = { state: "ready", port: 4777 };
		shellMocks.state.workspaceQuery = { data: checking, dataUpdatedAt: 100, isError: false, isSuccess: true };
		shellMocks.queryClient.getQueryState.mockReturnValue({ dataUpdatedAt: 100 });
		shellMocks.queryClient.fetchQuery.mockResolvedValueOnce(checking);
		await renderShell();
		await waitFor(() => expect(shellMocks.state.shellValue?.workspaceStartupState).toBe("ready"));
		expect(screen.queryByTestId("daemon-startup-loader")).not.toBeInTheDocument();
		expect(screen.getByTestId("sidebar-provider")).toBeInTheDocument();
	});

	it("forces a confirmed fetch and preserves a collapsed sidebar preference", async () => {
		let resolveFetch: ((value: WorkspaceSummary[]) => void) | undefined;
		useUiStore.setState({ isSidebarOpen: false });
		shellMocks.state.daemonStatus = { state: "ready", port: 4777 };
		shellMocks.state.workspaceQuery = {
			data: [],
			dataUpdatedAt: 100,
			isError: false,
			isSuccess: true,
		};
		shellMocks.queryClient.getQueryState.mockReturnValue({ dataUpdatedAt: 100 });
		shellMocks.queryClient.fetchQuery.mockReturnValueOnce(
			new Promise<WorkspaceSummary[]>((resolve) => {
				resolveFetch = resolve;
			}),
		);

		const view = await renderShell();
		expect(screen.getByTestId("daemon-startup-loader")).toBeInTheDocument();
		expect(screen.queryByTestId("sidebar-provider")).not.toBeInTheDocument();
		expect(shellMocks.queryClient.fetchQuery).toHaveBeenCalledWith(expect.objectContaining({ staleTime: 0 }));

		await act(async () => resolveFetch?.(workspaces));

		await waitFor(() => expect(shellMocks.state.shellValue?.workspaceStartupState).toBe("ready"));
		expect(screen.getByTestId("sidebar-provider")).toHaveAttribute("data-open", "false");
		expect(useUiStore.getState().isSidebarOpen).toBe(false);
		view.unmount();
	});

	it("does not turn a cancelled confirmed fetch into a startup error", async () => {
		shellMocks.state.daemonStatus = { state: "ready", port: 4777 };
		shellMocks.state.workspaceQuery = {
			data: [],
			dataUpdatedAt: 100,
			isError: false,
			isSuccess: true,
		};
		shellMocks.queryClient.getQueryState.mockReturnValue({ dataUpdatedAt: 100 });
		shellMocks.queryClient.fetchQuery.mockRejectedValueOnce(new CancelledError());

		await renderShell();

		await waitFor(() =>
			expect(shellMocks.queryClient.fetchQuery).toHaveBeenCalledWith(expect.objectContaining({ staleTime: 0 })),
		);
		expect(screen.getByTestId("daemon-startup-loader")).toBeInTheDocument();
	});

	it("forces a workspace fetch when a daemon returns ready on the same port", async () => {
		shellMocks.state.daemonStatus = { state: "starting", port: 4777 };
		shellMocks.queryClient.fetchQuery.mockResolvedValue(workspaces);

		const view = await renderShell();
		expect(screen.getByTestId("daemon-startup-loader")).toBeInTheDocument();
		expect(shellMocks.queryClient.fetchQuery).not.toHaveBeenCalled();

		shellMocks.state.daemonStatus = { state: "ready", port: 4777 };
		view.rerender(
			<Suspense fallback={null}>
				<ShellRoute />
			</Suspense>,
		);

		await waitFor(() =>
			expect(shellMocks.queryClient.fetchQuery).toHaveBeenCalledWith(expect.objectContaining({ staleTime: 0 })),
		);
		await waitFor(() => expect(shellMocks.state.shellValue?.workspaceStartupState).toBe("ready"));
	});

	it("recovers after a newer workspace query succeeds", async () => {
		shellMocks.state.daemonStatus = { state: "ready", port: 4777 };
		shellMocks.state.workspaceQuery = {
			data: workspaces,
			dataUpdatedAt: 100,
			isError: false,
			isSuccess: true,
		};
		shellMocks.queryClient.getQueryState.mockReturnValue({ dataUpdatedAt: 100 });
		shellMocks.queryClient.fetchQuery.mockRejectedValueOnce(new Error("temporary failure"));

		const view = await renderShell();
		await waitFor(() => expect(shellMocks.state.shellValue?.workspaceStartupState).toBe("error"));

		shellMocks.state.workspaceQuery = {
			...shellMocks.state.workspaceQuery,
			dataUpdatedAt: 200,
		};
		view.rerender(
			<Suspense fallback={null}>
				<ShellRoute />
			</Suspense>,
		);

		await waitFor(() => expect(shellMocks.state.shellValue?.workspaceStartupState).toBe("ready"));
	});
});

describe("shell route loader", () => {
	const loader = Route.options.loader as (args: { context: { queryClient: Pick<QueryClient, "fetchQuery"> } }) => Promise<unknown>;

	it("treats a workspace fetch cancelled by a newer refetch as warmed, not a shell error", async () => {
		const fetchQuery = vi.fn(() => Promise.reject(new CancelledError()));
		await expect(loader({ context: { queryClient: { fetchQuery } as unknown as QueryClient } })).resolves.toBeUndefined();
		expect(fetchQuery).toHaveBeenCalledTimes(1);
	});

	it("still fails the shell on a real workspace fetch error", async () => {
		const failure = new Error("daemon down");
		const fetchQuery = vi.fn(() => Promise.reject(failure));
		await expect(loader({ context: { queryClient: { fetchQuery } as unknown as QueryClient } })).rejects.toBe(failure);
	});
});

describe("shell sidebar toggle", () => {
	it("does not open a collapsed sidebar on titlebar hover", async () => {
		useUiStore.setState({ isSidebarOpen: false });
		await renderShell();

		const provider = screen.getByTestId("sidebar-provider");
		const expandTrigger = screen.getByRole("button", { name: "Expand sidebar" });

		expect(provider).toHaveAttribute("data-open", "false");
		fireEvent.pointerEnter(expandTrigger);

		expect(provider).toHaveAttribute("data-open", "false");
		expect(useUiStore.getState().isSidebarOpen).toBe(false);
	});

	it("opens the sidebar when the titlebar toggle is clicked", async () => {
		useUiStore.setState({ isSidebarOpen: false });
		await renderShell();

		fireEvent.click(screen.getByRole("button", { name: "Expand sidebar" }));

		expect(useUiStore.getState().isSidebarOpen).toBe(true);
		expect(screen.getByTestId("sidebar-provider")).toHaveAttribute("data-open", "true");
		expect(screen.getByRole("button", { name: "Collapse sidebar" })).toBeInTheDocument();
	});
});
