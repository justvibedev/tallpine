import "./SidebarProjects.test.setup";
import {
	navigateMock,
	postMock,
	CreateProjectHandler,
	CloneProjectHandler,
	InitializeProjectHandler,
	repoStatus,
	importValidation,
	renderSidebar,
	chooseOption,
	codedError,
	openCreateProjectDialog,
} from "./Sidebar.test.setup";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { useUiStore } from "../stores/ui-store";

describe("Sidebar", () => {
	it("opens the create-project flow when the no-project shortcut signal arrives", async () => {
		renderSidebar();

		act(() => {
			useUiStore.getState().requestCreateProject();
		});

		expect(await screen.findByRole("dialog", { name: "Add a project" })).toBeInTheDocument();
	});

	it("keeps the create-project shortcut available when there are no projects", async () => {
		renderSidebar({ workspaces: [] });

		act(() => {
			useUiStore.getState().requestCreateProject();
		});

		expect(await screen.findByRole("dialog", { name: "Add a project" })).toBeInTheDocument();
	});

	it("defaults worker and orchestrator agents when creating a project", async () => {
		const user = userEvent.setup();
		const onCreateProject = vi.fn().mockResolvedValue(undefined) as CreateProjectHandler;
		window.tallpine!.app.chooseDirectory = vi.fn().mockResolvedValue("/repo/new-project");
		renderSidebar({ onCreateProject });

		await user.click(screen.getByLabelText("New project"));
		expect(screen.getByRole("dialog", { name: "Add a project" })).toBeInTheDocument();
		expect(window.tallpine!.app.chooseDirectory).not.toHaveBeenCalled();
		await user.click(screen.getByRole("button", { name: /^Open a local folder$/i }));

		expect(await screen.findByRole("dialog", { name: "Set up project" })).toBeInTheDocument();
		expect(window.tallpine!.app.chooseDirectory).toHaveBeenCalledWith("Choose a project repository");
		const dialog = screen.getByRole("dialog", { name: "Set up project" });
		expect(dialog).toHaveClass("left-1/2", "top-1/2", "-translate-x-1/2", "-translate-y-1/2");
		await user.click(screen.getByRole("button", { name: "Create and start" }));

		await waitFor(() =>
			expect(onCreateProject).toHaveBeenCalledWith(
				expect.objectContaining({
					path: "/repo/new-project",
					workerAgent: "claude-code",
					orchestratorAgent: "claude-code",
				}),
			),
		);
	});

	it("opens an already registered project before agent setup", async () => {
		const user = userEvent.setup();
		useUiStore.getState().clearGlobalToast();
		window.tallpine!.app.chooseDirectory = vi.fn().mockResolvedValue("/repo/project-one/");
		renderSidebar();

		await user.click(screen.getByLabelText("New project"));
		await user.click(screen.getByRole("button", { name: /^Open a local folder$/i }));

		await waitFor(() => expect(navigateMock).toHaveBeenCalledWith({
			to: "/projects/$projectId",
			params: { projectId: "proj-1" },
		}));
		expect(screen.queryByRole("dialog", { name: "Set up project" })).not.toBeInTheDocument();
		expect(postMock).not.toHaveBeenCalledWith("/api/v1/imports/validate", expect.anything());
		expect(useUiStore.getState().globalToasts).toHaveLength(1);
		expect(useUiStore.getState().globalToast).toMatchObject({
			title: "Project already added",
			body: "Opened the registered project for this folder.",
		});
	});

	it("clones a Git URL into the selected folder before starting agents", async () => {
		const user = userEvent.setup();
		const onCloneProject = vi.fn().mockResolvedValue(undefined) as CloneProjectHandler;
		const onCreateProject = vi.fn().mockResolvedValue(undefined) as CreateProjectHandler;
		window.tallpine!.app.chooseDirectory = vi.fn().mockResolvedValue("/repo");
		renderSidebar({ onCloneProject, onCreateProject });

		await user.click(screen.getByLabelText("New project"));
		await user.click(screen.getByRole("button", { name: "Clone a repo" }));
		expect(await screen.findByRole("dialog", { name: "Clone a Git repository" })).toBeInTheDocument();

		await user.type(
			await screen.findByRole("textbox", { name: "Repository URL" }),
			"git@github.com:acme/web-app.git",
		);
		await user.click(screen.getByRole("button", { name: "Choose where to clone the repository" }));
		expect(window.tallpine!.app.chooseDirectory).toHaveBeenCalledWith({ title: "Choose where to clone the repository", defaultPath: "~/tallpine/projects" });
		await waitFor(() => expect(screen.getByRole("button", { name: "Continue" })).toBeEnabled());
		await user.click(screen.getByRole("button", { name: "Continue" }));

		expect(await screen.findByRole("dialog", { name: "Set up project" })).toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Create and start" }));
		await waitFor(() => expect(onCreateProject).toHaveBeenCalledWith(expect.objectContaining({
			path: "/repo/web-app",
			clonePreparationId: "prep-web-app",
			workerAgent: "claude-code",
			orchestratorAgent: "claude-code",
		})));
		expect(onCloneProject).not.toHaveBeenCalled();
	});

	it("creates the selected local repository after backing out of a clone", async () => {
		const user = userEvent.setup();
		const onCloneProject = vi.fn().mockResolvedValue(undefined) as CloneProjectHandler;
		const onCreateProject = vi.fn().mockResolvedValue(undefined) as CreateProjectHandler;
		window.tallpine!.app.chooseDirectory = vi
			.fn()
			.mockResolvedValueOnce("/repo")
			.mockResolvedValueOnce("/repo/local-project");
		window.tallpine!.app.scanImportFolder = vi.fn().mockResolvedValue({
			path: "/repo/local-project",
			repos: [
				{
					name: "local-project",
					path: "/repo/local-project",
					relativePath: ".",
					branch: "main",
					remote: "origin",
					hasRemote: true,
					status: "ok",
				},
			],
		});
		renderSidebar({ onCloneProject, onCreateProject });

		await user.click(screen.getByLabelText("New project"));
		await user.click(screen.getByRole("button", { name: "Clone a repo" }));
		await user.type(
			await screen.findByRole("textbox", { name: "Repository URL" }),
			"git@github.com:acme/web-app.git",
		);
		await user.click(screen.getByRole("button", { name: "Choose where to clone the repository" }));
		await waitFor(() => expect(screen.getByRole("button", { name: "Continue" })).toBeEnabled());
		await user.click(await screen.findByRole("button", { name: "Continue" }));

		await user.click(await screen.findByRole("button", { name: "Back to clone details" }));
		await user.click(await screen.findByRole("button", { name: "Back to code source" }));
		await user.click(await screen.findByRole("button", { name: /^Open a local folder$/i }));

		expect(await screen.findByRole("dialog", { name: "Set up project" })).toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Create and start" }));

		await waitFor(() =>
			expect(onCreateProject).toHaveBeenCalledWith(
				expect.objectContaining({
					path: "/repo/local-project",
					workerAgent: "claude-code",
					orchestratorAgent: "claude-code",
				}),
			),
		);
		expect(onCloneProject).not.toHaveBeenCalled();
	});

	it("opens the agent sheet after project validation", async () => {
		const onCreateProject = vi.fn().mockResolvedValue(undefined) as CreateProjectHandler;
		const onInitializeProject = vi.fn().mockResolvedValue(undefined) as InitializeProjectHandler;
		renderSidebar({ onCreateProject, onInitializeProject });
		const user = await openCreateProjectDialog("/repo/new-project", { path: "/repo/new-project", repos: [] });

		expect(await screen.findByRole("dialog", { name: "Set up project" })).toBeInTheDocument();
		expect(onInitializeProject).not.toHaveBeenCalled();
		await user.click(screen.getByRole("button", { name: "Create and start" }));
		await waitFor(() => expect(onCreateProject).toHaveBeenCalledTimes(1));
	});

	it("opens agent setup for a validated project folder nested inside a parent repo", async () => {
		const user = userEvent.setup();
		const onCreateProject = vi.fn().mockResolvedValue(undefined) as CreateProjectHandler;
		const onInitializeProject = vi.fn().mockResolvedValue(undefined) as InitializeProjectHandler;
		window.tallpine!.app.chooseDirectory = vi.fn().mockResolvedValue("/repo/parent/universe");
		window.tallpine!.app.scanImportFolder = vi.fn().mockResolvedValue({
			path: "/repo/parent/universe",
			repos: [],
			setupWarning:
				"Selected folder is inside an existing Git repository at /repo/parent. Tallpine will initialize this folder as a separate repository.",
		});
		renderSidebar({ onCreateProject, onInitializeProject });

		await user.click(screen.getByLabelText("New project"));
		await user.click(screen.getByRole("button", { name: /^Open a local folder$/i }));

		expect(await screen.findByRole("dialog", { name: "Set up project" })).toBeInTheDocument();
		expect(onInitializeProject).not.toHaveBeenCalled();
		expect(onCreateProject).not.toHaveBeenCalled();

		await user.click(screen.getByRole("button", { name: "Create and start" }));
		await waitFor(() => expect(onCreateProject).toHaveBeenCalledTimes(1));
	});

	it("shows repository initialization recovery for git repos with no commits", async () => {
		const onCreateProject = vi.fn().mockResolvedValue(undefined) as CreateProjectHandler;
		const onInitializeProject = vi.fn().mockResolvedValue(undefined) as InitializeProjectHandler;
		renderSidebar({ onCreateProject, onInitializeProject });
		const user = await openCreateProjectDialog("/repo/unborn", {
			path: "/repo/unborn",
			repos: [
				{
					name: "unborn",
					path: "/repo/unborn",
					relativePath: ".",
					branch: "HEAD",
					remote: "",
					hasRemote: false,
					status: "error",
					reason: "Repository must have at least one commit.",
				},
			],
		});
		expect(await screen.findByRole("dialog", { name: "Set up project" })).toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Create and start" }));
		await waitFor(() => expect(onCreateProject).toHaveBeenCalledTimes(1));
	});

	it("does not initialize Git when the project creation is cancelled", async () => {
		const onCreateProject = vi
			.fn()
			.mockRejectedValueOnce(
				codedError("This folder is not a Git repository.", "NOT_A_GIT_REPO"),
			) as unknown as CreateProjectHandler;
		const onInitializeProject = vi.fn().mockResolvedValue(undefined) as InitializeProjectHandler;
		renderSidebar({ onCreateProject, onInitializeProject });
		const user = await openCreateProjectDialog("/repo/new-project", { path: "/repo/new-project", repos: [] });
	await user.click(screen.getByRole("button", { name: "Close project agents dialog" }));
		expect(onInitializeProject).not.toHaveBeenCalled();
		expect(screen.queryByRole("dialog", { name: "Set up project" })).not.toBeInTheDocument();
	});

	it("does not initialize Git a second time after validation", async () => {
		const onCreateProject = vi.fn().mockResolvedValue(undefined) as CreateProjectHandler;
		const onInitializeProject = vi.fn().mockRejectedValue(new Error("git init failed")) as InitializeProjectHandler;
		renderSidebar({ onCreateProject, onInitializeProject });
		const user = await openCreateProjectDialog("/repo/new-project", { path: "/repo/new-project", repos: [] });
		await user.click(screen.getByRole("button", { name: "Create and start" }));
		await waitFor(() => expect(onCreateProject).toHaveBeenCalledTimes(1));
		expect(onInitializeProject).not.toHaveBeenCalled();
	});

	it("can create a workspace project from the project add flow", async () => {
		const user = userEvent.setup();
		const onCreateProject = vi.fn().mockResolvedValue(undefined) as CreateProjectHandler;
		window.tallpine!.app.chooseDirectory = vi.fn().mockResolvedValue("/repo/workspace");
		renderSidebar({ onCreateProject });

		await user.click(screen.getByLabelText("New project"));
		await user.click(screen.getByRole("button", { name: /^Open a workspace$/i }));

		expect(window.tallpine!.app.chooseDirectory).toHaveBeenCalledWith("Choose a workspace folder");
		await screen.findByRole("dialog", { name: "Import workspace" });
		await user.click(screen.getByRole("button", { name: "Continue" }));
		await chooseOption(screen.getByRole("combobox", { name: "Worker agent" }), "Codex");
		await chooseOption(screen.getByRole("combobox", { name: "Orchestrator agent" }), "Claude Code");
		await user.click(screen.getByRole("button", { name: "Create workspace and start" }));

		await waitFor(() =>
			expect(onCreateProject).toHaveBeenCalledWith({
				path: "/repo/workspace",
				workerAgent: "codex",
				orchestratorAgent: "claude-code",
				asWorkspace: true,
			}),
		);
	});

	it("does not run single-repo Git setup recovery for workspace imports", async () => {
		const user = userEvent.setup();
		const onCreateProject = vi
			.fn()
			.mockRejectedValueOnce(
				codedError("This folder is not a Git repository.", "NOT_A_GIT_REPO"),
			) as unknown as CreateProjectHandler;
		const onInitializeProject = vi.fn().mockResolvedValue(undefined) as InitializeProjectHandler;
		window.tallpine!.app.chooseDirectory = vi.fn().mockResolvedValue("/repo/workspace");
		window.tallpine!.app.checkAncestorRepo = vi.fn().mockResolvedValue(undefined);
		renderSidebar({ onCreateProject, onInitializeProject });

		await user.click(screen.getByLabelText("New project"));
		await user.click(screen.getByRole("button", { name: /^Open a workspace$/i }));
		await screen.findByRole("dialog", { name: "Import workspace" });
		await user.click(screen.getByRole("button", { name: "Continue" }));
		await chooseOption(screen.getByRole("combobox", { name: "Orchestrator agent" }), "Claude Code");
		await user.click(screen.getByRole("button", { name: "Create workspace and start" }));

		await waitFor(() => expect(onCreateProject).toHaveBeenCalledTimes(1));
		expect(onInitializeProject).not.toHaveBeenCalled();
		await waitFor(() => expect(useUiStore.getState().globalToast?.body).toBe("This folder is not a Git repository."));
		expect(screen.queryByText(/Import failed · workspace not registered/i)).not.toBeInTheDocument();
		expect(window.tallpine!.app.checkAncestorRepo).toHaveBeenCalledWith("/repo/workspace");
		expect(window.tallpine!.app.scanImportFolder).toHaveBeenCalledTimes(2);
	});

	it("shows detected repository validation when workspace import fails", async () => {
		const user = userEvent.setup();
		const onCreateProject = vi.fn().mockRejectedValue(new Error("workspace not registered")) as CreateProjectHandler;
		window.tallpine!.app.chooseDirectory = vi.fn().mockResolvedValue("/Users/test/dev/acme");
		window.tallpine!.app.checkAncestorRepo = vi.fn().mockResolvedValue(undefined);
		postMock.mockImplementation(async (path: string, options?: { body?: { importKind?: string; path?: string } }) => {
			if (path === "/api/v1/imports/validate") {
				return {
					data: importValidation(options?.body?.path ?? "/Users/test/dev/acme", {
						childRepos: [repoStatus("/Users/test/dev/acme/api", { isRepo: true, hasCommit: true, hasOrigin: true })],
					}),
					error: undefined,
				};
			}
			return { data: undefined, error: undefined };
		});
		window.tallpine!.app.scanImportFolder = vi.fn().mockResolvedValueOnce({
			path: "/Users/test/dev/acme",
			repos: [],
		}).mockResolvedValueOnce({
			path: "/Users/test/dev/acme",
			repos: [
				{
					name: "web",
					path: "/Users/test/dev/acme/web",
					relativePath: "web",
					branch: "HEAD",
					remote: "",
					hasRemote: false,
					status: "error",
					reason: "Repository name is reserved by Tallpine.",
				},
				{
					name: "api",
					path: "/Users/test/dev/acme/api",
					relativePath: "api",
					branch: "main",
					remote: "git@github.com:acme/api.git",
					hasRemote: true,
					status: "ok",
				},
			],
		});
		renderSidebar({ onCreateProject });

		await user.click(screen.getByLabelText("New project"));
		await user.click(screen.getByRole("button", { name: /^Open a workspace$/i }));
		await screen.findByRole("dialog", { name: "Import workspace" });
		await user.click(screen.getByRole("button", { name: "Continue" }));
		await chooseOption(screen.getByRole("combobox", { name: "Orchestrator agent" }), "Claude Code");
		await user.click(screen.getByRole("button", { name: "Create workspace and start" }));

		await waitFor(() => expect(useUiStore.getState().globalToast?.body).toBe("workspace not registered"));
		expect(screen.queryByText(/Import failed · workspace not registered/i)).not.toBeInTheDocument();
		expect(screen.queryByText("workspace not registered")).not.toBeInTheDocument();
		expect(window.tallpine!.app.checkAncestorRepo).toHaveBeenCalledWith("/Users/test/dev/acme");
		expect(window.tallpine!.app.scanImportFolder).toHaveBeenCalledTimes(2);
	});

	it("blocks workspace import when no child repository is initialized", async () => {
		const user = userEvent.setup();
		const onCreateProject = vi.fn().mockRejectedValue(new Error("workspace not registered")) as CreateProjectHandler;
		window.tallpine!.app.chooseDirectory = vi.fn().mockResolvedValue("/repo/workspace");
		window.tallpine!.app.checkAncestorRepo = vi.fn().mockResolvedValue(undefined);
		postMock.mockImplementation(async (path: string, options?: { body?: { importKind?: string; path?: string } }) => {
			if (path === "/api/v1/imports/validate") {
				return {
					data: importValidation(options?.body?.path ?? "/repo/workspace", {
						isValid: false,
						blockingErrors: ["WORKSPACE_CHILD_REPO_REQUIRED"],
						nextStep: "error",
					}),
					error: undefined,
				};
			}
			return { data: undefined, error: undefined };
		});
		renderSidebar({ onCreateProject });

		await user.click(screen.getByLabelText("New project"));
		await user.click(screen.getByRole("button", { name: /^Open a workspace$/i }));
		expect(screen.getByText("Importing a workspace requires at least one direct child Git repository that already has a commit and an origin remote. You can import this folder as a project instead.")).toBeInTheDocument();
		expect(screen.queryByText("No repositories detected in this folder.")).not.toBeInTheDocument();
		expect(screen.queryByText("/repo/workspace")).not.toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Continue" })).not.toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Import as project" })).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Cancel" })).not.toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Go Back" }));
		expect(screen.getByRole("dialog", { name: "Add a project" })).toBeInTheDocument();
		expect(onCreateProject).not.toHaveBeenCalled();
	});

	it("imports a workspace without initialized repositories that need fixes", async () => {
		const user = userEvent.setup();
		window.tallpine!.app.chooseDirectory = vi.fn().mockResolvedValue("/repo/workspace");
		window.tallpine!.app.checkAncestorRepo = vi.fn().mockResolvedValue(undefined);
		postMock.mockImplementation(async (path: string, options?: { body?: { importKind?: string; path?: string } }) => {
			if (path === "/api/v1/imports/validate") {
				return {
					data: importValidation(options?.body?.path ?? "/repo/workspace", {
						childRepos: [
							repoStatus("/repo/workspace/api", { isRepo: true, hasCommit: true, hasOrigin: true }),
							repoStatus("/repo/workspace/unborn", { isRepo: true, requiredActions: ["git_commit", "set_remote"] }),
							repoStatus("/repo/workspace/no-remote", { isRepo: true, hasCommit: true, requiredActions: ["set_remote"] }),
						],
						nextStep: "prepare_git",
					}),
					error: undefined,
				};
			}
			return { data: undefined, error: undefined };
		});
		window.tallpine!.app.scanImportFolder = vi.fn().mockResolvedValue({
			path: "/repo/workspace",
			repos: [
				{ name: "api", path: "/repo/workspace/api", relativePath: "api", branch: "main", remote: "origin", hasRemote: true, status: "ok" },
				{ name: "unborn", path: "/repo/workspace/unborn", relativePath: "unborn", branch: "", remote: "", hasRemote: false, status: "ok", needsGitInit: true },
				{ name: "no-remote", path: "/repo/workspace/no-remote", relativePath: "no-remote", branch: "main", remote: "", hasRemote: false, status: "ok", needsGitInit: true },
			],
		});
		renderSidebar({ onCreateProject: vi.fn().mockResolvedValue(undefined) as CreateProjectHandler });

		await user.click(screen.getByLabelText("New project"));
		await user.click(screen.getByRole("button", { name: /^Open a workspace$/i }));
		await screen.findByRole("dialog", { name: "Import workspace" });

		expect(screen.getByText("unborn")).toBeInTheDocument();
		expect(screen.queryByText("Set an origin remote for the child repositories marked below before importing this workspace.")).not.toBeInTheDocument();
		expect(screen.getByText("The 2 repositories marked below have no commit or origin remote yet. Tallpine will import this workspace without them, and agents will not work in them.")).toBeInTheDocument();
		expect(screen.getByText("Git setup needed · Not included")).toBeInTheDocument();
		expect(screen.getByText("No remote · Not included")).toBeInTheDocument();
		expect(screen.queryByRole("dialog", { name: "Prepare project" })).not.toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Continue" })).toBeEnabled();
		expect(screen.queryByRole("button", { name: /Set up|Hide setup/i })).not.toBeInTheDocument();
		expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
	});

	it("blocks workspace repositories until their remotes are configured", async () => {
		const user = userEvent.setup();
		window.tallpine!.app.chooseDirectory = vi.fn().mockResolvedValue("/repo/workspace");
		window.tallpine!.app.checkAncestorRepo = vi.fn().mockResolvedValue(undefined);
		postMock.mockImplementation(async (path: string, options?: { body?: { importKind?: string; path?: string } }) => {
			if (path === "/api/v1/imports/validate") {
				return {
					data: importValidation(options?.body?.path ?? "/repo/workspace", {
						childRepos: [repoStatus("/repo/workspace/temp", { isRepo: true, hasCommit: true, requiredActions: ["set_remote"] })],
						nextStep: "prepare_git",
					}),
					error: undefined,
				};
			}
			return { data: undefined, error: undefined };
		});
		window.tallpine!.app.scanImportFolder = vi.fn().mockResolvedValue({
			path: "/repo/workspace",
			repos: [{ name: "temp", path: "/repo/workspace/temp", relativePath: "temp", branch: "main", remote: "", hasRemote: false, isRepo: true, hasCommit: true, status: "ok", needsGitInit: false }],
		});
		renderSidebar({ onCreateProject: vi.fn().mockResolvedValue(undefined) as CreateProjectHandler });

		await user.click(screen.getByLabelText("New project"));
		await user.click(screen.getByRole("button", { name: /^Open a workspace$/i }));
		expect(screen.getByRole("dialog", { name: "Import workspace" })).toBeInTheDocument();
		expect(screen.getByText("temp")).toBeInTheDocument();
		expect(screen.getByText("Set an origin remote for the child repositories marked below before importing this workspace.")).toBeInTheDocument();
		expect(screen.queryByRole("textbox", { name: "Origin remote URL" })).not.toBeInTheDocument();
		expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
		expect(screen.queryByRole("button", { name: /Set up|Hide setup/i })).not.toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Continue" })).toBeDisabled();
	});

	it("offers project import when all workspace children are plain folders", async () => {
		const user = userEvent.setup();
		window.tallpine!.app.chooseDirectory = vi.fn().mockResolvedValue("/repo/workspace");
		window.tallpine!.app.checkAncestorRepo = vi.fn().mockResolvedValue(undefined);
		postMock.mockResolvedValue({
				data: importValidation("/repo/workspace", {
					isValid: false,
					blockingErrors: ["WORKSPACE_CHILD_REPO_REQUIRED"],
					root: repoStatus("/repo/workspace", { needsGitInit: true, requiredActions: ["git_init", "git_commit", "set_remote"] }),
					nextStep: "error",
				}),
				error: undefined,
		});
		window.tallpine!.app.scanImportFolder = vi.fn().mockResolvedValue({
			path: "/repo/workspace",
			repos: [
				{ name: "app", path: "/repo/workspace/app", relativePath: "app", branch: "", remote: "", hasRemote: false, isRepo: false, hasCommit: false, status: "ok", needsGitInit: true },
				{ name: "docs", path: "/repo/workspace/docs", relativePath: "docs", branch: "", remote: "", hasRemote: false, isRepo: false, hasCommit: false, status: "ok", needsGitInit: true },
			],
		});
		renderSidebar({ onCreateProject: vi.fn().mockResolvedValue(undefined) as CreateProjectHandler });

		await user.click(screen.getByLabelText("New project"));
		await user.click(screen.getByRole("button", { name: /^Open a workspace$/i }));
		expect(screen.queryByRole("button", { name: "Continue" })).not.toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Import as project" })).toBeInTheDocument();
		expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
	});

	it("does not rescan folders for non-validation create failures", async () => {
		const user = userEvent.setup();
		const onCreateProject = vi.fn().mockRejectedValue(new Error("Tallpine daemon is not ready.")) as CreateProjectHandler;
		window.tallpine!.app.chooseDirectory = vi.fn().mockResolvedValue("/repo/workspace");
		window.tallpine!.app.checkAncestorRepo = vi.fn().mockResolvedValue(undefined);
		renderSidebar({ onCreateProject });

		await user.click(screen.getByLabelText("New project"));
		await user.click(screen.getByRole("button", { name: /^Open a workspace$/i }));
		await screen.findByRole("dialog", { name: "Import workspace" });
		await user.click(screen.getByRole("button", { name: "Continue" }));
		await chooseOption(screen.getByRole("combobox", { name: "Orchestrator agent" }), "Claude Code");
		await user.click(screen.getByRole("button", { name: "Create workspace and start" }));

		await waitFor(() => expect(useUiStore.getState().globalToast).toMatchObject({
			title: "Project setup failed",
			body: "Tallpine daemon is not ready.",
		}));
		expect(screen.getByRole("dialog", { name: "Add a project" })).toBeInTheDocument();
		// The initial folder validation is required by the import step. The
		// non-validation create failure must not trigger a second scan.
		expect(window.tallpine!.app.checkAncestorRepo).toHaveBeenCalledWith("/repo/workspace");
		expect(window.tallpine!.app.scanImportFolder).toHaveBeenCalledTimes(1);
	});
});
