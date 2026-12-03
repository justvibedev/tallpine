import { apiMocks, bridgeMocks, openSource, projectValidation, renderChooseFlow } from "./CreateProjectFlow.test.setup";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { useUiStore } from "../stores/ui-store";

describe("CreateProjectFlow project import validation", () => {
	it("offers to import a repository selected as a workspace as a project", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/project");
		apiMocks.POST
			.mockResolvedValueOnce({
				data: projectValidation("/repo/project", {
					// Root repository classification is authoritative even if an older
					// daemon omits the explicit choose-import-kind transition.
					nextStep: "continue",
					warning: "This folder is already a Git project. Tallpine will import it as a project instead of a workspace.",
				}),
			})
			.mockResolvedValueOnce({ data: projectValidation("/repo/project") });

		renderChooseFlow();

		await openSource(user, "Open a workspace");

		expect(await screen.findByText("This is a single repository, not a collection of repositories. Import it as a project instead.")).toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Import as project" })).toBeInTheDocument();
		expect(screen.queryByText("proj")).not.toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Import as project" }));
		expect(screen.queryByTestId("agent-sheet")).not.toBeInTheDocument();
		expect(screen.queryByText("Choose a project folder")).not.toBeInTheDocument();

		const sheet = await screen.findByTestId("agent-sheet");
		expect(sheet).toHaveAttribute("data-path", "/repo/project");
		expect(sheet).toHaveAttribute("data-kind", "single_repo");
		expect(screen.queryByRole("dialog", { name: "Import workspace" })).not.toBeInTheDocument();
		expect(apiMocks.POST).toHaveBeenNthCalledWith(2, "/api/v1/imports/validate", {
			body: { importKind: "project", path: "/repo/project" },
		});
	});

	it("keeps workspace import available when the parent repository has no remote", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/workspace");
		bridgeMocks.scanImportFolder.mockResolvedValue({
			path: "/repo/workspace",
			repos: [{
				name: "app",
				path: "/repo/workspace/app",
				relativePath: "app",
				branch: "main",
				remote: "https://github.com/acme/app.git",
				hasRemote: true,
				isRepo: true,
				hasCommit: true,
				status: "ok",
				needsGitInit: false,
			}],
		});
		apiMocks.POST.mockResolvedValueOnce({
			data: {
				...projectValidation("/repo/workspace", {
					nextStep: "continue",
					root: { isRepo: true, hasCommit: true, hasOrigin: false, requiredActions: ["create_remote_repository"] },
					childRepos: [{
						repoPath: "/repo/workspace/app",
						isRepo: true,
						hasCommit: true,
						hasOrigin: true,
						isEmptyFolder: false,
						needsGitInit: false,
						requiredActions: [],
						blockingErrors: [],
					}],
				}),
				importKind: "workspace",
			},
		});

		renderChooseFlow();
		await openSource(user, "Open a workspace");

		expect(screen.queryByText("This is a single repository, not a collection of repositories. Import it as a project instead.")).not.toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Import as project" })).not.toBeInTheDocument();
		expect(await screen.findByText("app")).toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Continue" }));

		expect(await screen.findByTestId("agent-sheet")).toHaveAttribute("data-kind", "workspace");
		expect(screen.getByTestId("agent-sheet")).toHaveAttribute("data-path", "/repo/workspace");
	});

	it("blocks workspace import when a child repository has no remote", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/workspace");
		bridgeMocks.scanImportFolder.mockResolvedValue({
			path: "/repo/workspace",
			repos: [{
				name: "app",
				path: "/repo/workspace/app",
				relativePath: "app",
				branch: "main",
				remote: "",
				hasRemote: false,
				isRepo: true,
				hasCommit: true,
				status: "ok",
				needsGitInit: false,
			}],
		});
		apiMocks.POST.mockResolvedValueOnce({
				data: {
					...projectValidation("/repo/workspace", {
						nextStep: "prepare_git",
						root: { isRepo: false, hasCommit: false, hasOrigin: false, needsGitInit: true, requiredActions: [] },
						childRepos: [{
							repoPath: "/repo/workspace/app",
							isRepo: true,
							hasCommit: true,
							hasOrigin: false,
							isEmptyFolder: false,
							needsGitInit: false,
							requiredActions: ["set_remote"],
							blockingErrors: [],
						}],
					}),
					importKind: "workspace",
				},
			});

		renderChooseFlow();
		await openSource(user, "Open a workspace");
		expect(screen.getByText("Set an origin remote for the child repositories marked below before importing this workspace.")).toBeInTheDocument();
		expect(screen.getByText("app")).toBeInTheDocument();
		expect(screen.getByText("Setup required")).toBeInTheDocument();
		expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
		expect(screen.queryByRole("textbox", { name: "Origin remote URL" })).not.toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Continue" })).toBeDisabled();
		expect(apiMocks.POST).toHaveBeenCalledTimes(1);
	});

	it("imports a workspace without child repositories that have no remote when another child is ready", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/workspace");
		bridgeMocks.scanImportFolder.mockResolvedValue({
			path: "/repo/workspace",
			repos: [
				{ name: "api", path: "/repo/workspace/api", relativePath: "api", branch: "main", remote: "git@github.com:acme/api.git", hasRemote: true, isRepo: true, hasCommit: true, status: "ok", needsGitInit: false },
				{ name: "warehouse", path: "/repo/workspace/warehouse", relativePath: "warehouse", branch: "main", remote: "", hasRemote: false, isRepo: true, hasCommit: true, status: "ok", needsGitInit: false },
			],
		});
		apiMocks.POST.mockResolvedValueOnce({
			data: {
				...projectValidation("/repo/workspace", {
					nextStep: "prepare_git",
					root: { isRepo: false, hasCommit: false, hasOrigin: false, needsGitInit: true, requiredActions: [] },
					childRepos: [
						{ repoPath: "/repo/workspace/api", isRepo: true, hasCommit: true, hasOrigin: true, isEmptyFolder: false, needsGitInit: false, requiredActions: [], blockingErrors: [] },
						{ repoPath: "/repo/workspace/warehouse", isRepo: true, hasCommit: true, hasOrigin: false, isEmptyFolder: false, needsGitInit: false, requiredActions: ["set_remote"], blockingErrors: [] },
					],
				}),
				importKind: "workspace",
			},
		});

		renderChooseFlow();
		await openSource(user, "Open a workspace");
		expect(screen.queryByText("Set an origin remote for the child repositories marked below before importing this workspace.")).not.toBeInTheDocument();
		expect(screen.getByText("The repository marked below has no commit or origin remote yet. Tallpine will import this workspace without it, and agents will not work in it.")).toBeInTheDocument();
		expect(screen.getByText("No remote · Not included")).toBeInTheDocument();
		expect(screen.queryByText("Setup required")).not.toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Continue" }));

		expect(await screen.findByTestId("agent-sheet")).toHaveAttribute("data-kind", "workspace");
		expect(screen.getByTestId("agent-sheet")).toHaveAttribute("data-path", "/repo/workspace");
	});

	it("disables workspace import when no child Git repositories exist", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/workspace");
		bridgeMocks.scanImportFolder.mockResolvedValue({ path: "/repo/workspace", repos: [] });
		apiMocks.POST.mockResolvedValueOnce({
			data: {
				...projectValidation("/repo/workspace", {
					isValid: false,
					blockingErrors: ["WORKSPACE_CHILD_REPO_REQUIRED"],
					nextStep: "error",
					root: { isRepo: false, hasCommit: false, hasOrigin: false, needsGitInit: true, blockingErrors: ["WORKSPACE_CHILD_REPO_REQUIRED"] },
				}),
				importKind: "workspace",
			},
		});

		renderChooseFlow();
		await openSource(user, "Open a workspace");

		expect(screen.getByText("Importing a workspace requires at least one direct child Git repository that already has a commit and an origin remote. You can import this folder as a project instead.")).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Continue" })).not.toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Import as project" })).toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Go Back" })).toBeInTheDocument();
		expect(useUiStore.getState().globalToast).toBeNull();
		expect(screen.getByRole("dialog", { name: "Import workspace" })).not.toHaveClass("modal-shake");
	});

	it("keeps workspace import disabled when only non-Git child folders exist", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/workspace");
		bridgeMocks.scanImportFolder.mockResolvedValue({
			path: "/repo/workspace",
			repos: [{ name: "empty", path: "/repo/workspace/empty", relativePath: "empty", branch: "", remote: "", hasRemote: false, isRepo: false, hasCommit: false, status: "ok", needsGitInit: true }],
		});
		apiMocks.POST.mockResolvedValueOnce({
			data: {
				...projectValidation("/repo/workspace", {
					isValid: false,
					blockingErrors: ["WORKSPACE_CHILD_REPO_REQUIRED"],
					nextStep: "error",
					root: { isRepo: false, hasCommit: false, hasOrigin: false, needsGitInit: true, blockingErrors: ["WORKSPACE_CHILD_REPO_REQUIRED"] },
					childRepos: [],
				}),
				importKind: "workspace",
			},
		});

		renderChooseFlow();
		await openSource(user, "Open a workspace");

		expect(screen.getByText("Importing a workspace requires at least one direct child Git repository that already has a commit and an origin remote. You can import this folder as a project instead.")).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Continue" })).not.toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Import as project" })).toBeInTheDocument();
		expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
	});

	it("blocks invalid workspace validation with a toast and modal shake", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/workspace");
		bridgeMocks.scanImportFolder.mockResolvedValue({ path: "/repo/workspace", repos: [] });
		apiMocks.POST.mockResolvedValueOnce({
			data: {
				...projectValidation("/repo/workspace", {
					isValid: false,
					blockingErrors: ["UNSUPPORTED_GIT_METADATA"],
					nextStep: "error",
					root: { blockingErrors: ["UNSUPPORTED_GIT_METADATA"] },
				}),
				importKind: "workspace",
			},
		});

		renderChooseFlow();
		await openSource(user, "Open a workspace");

		expect(useUiStore.getState().globalToast?.body).toBe("Repair the Git metadata or choose a different folder.");
		await waitFor(() => expect(screen.getByRole("dialog", { name: "Import workspace" })).toHaveClass("modal-shake"));
		expect(screen.queryByRole("button", { name: "Continue" })).not.toBeInTheDocument();
		expect(screen.queryByText("Import failed · workspace not registered")).not.toBeInTheDocument();
	});

	it("uses one shared backdrop while switching between flow modals", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/project");
		apiMocks.POST.mockResolvedValueOnce({ data: projectValidation("/repo/project", { nextStep: "prepare_git" }) });

		renderChooseFlow();

		await openSource(user, "Open a local folder");
		await screen.findByText("Prepare project");

		expect(document.querySelectorAll(".dialog-overlay")).toHaveLength(1);
	});

	it("shows validation failure before agent selection", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/bad-project");
		apiMocks.POST.mockResolvedValueOnce({
			data: projectValidation("/bad-project", {
				isValid: false,
				blockingErrors: ["INVALID_PATH"],
				nextStep: "error",
			}),
		});

		renderChooseFlow();

		await openSource(user, "Open a local folder");

		await waitFor(() => expect(useUiStore.getState().globalToast?.body).toBe("Choose a folder Tallpine can read."));
		expect(screen.queryByTestId("agent-sheet")).not.toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Back to import source" }));
		expect(screen.getByRole("button", { name: "Open a local folder" })).toBeInTheDocument();
	});

	it("requires plain roots with child repositories to be imported as workspaces", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/parent");
		bridgeMocks.scanImportFolder.mockResolvedValue({
			path: "/repo/parent",
			repos: [{ name: "web", path: "/repo/parent/web", relativePath: "web", branch: "main", remote: "https://example.com/web.git", hasRemote: true, isRepo: true, hasCommit: true, status: "ok", needsGitInit: false }],
		});
		apiMocks.POST.mockResolvedValueOnce({
			data: projectValidation("/repo/parent", {
				nextStep: "choose_import_kind",
				root: {
					isRepo: false,
					hasCommit: false,
					hasOrigin: false,
					needsGitInit: true,
					requiredActions: ["git_init", "git_commit", "create_remote_repository"],
				},
				childRepos: [
					{
						repoPath: "/repo/parent/web",
						isRepo: true,
						hasCommit: true,
						hasOrigin: true,
						isEmptyFolder: false,
						needsGitInit: false,
						requiredActions: [],
						blockingErrors: [],
					},
				],
			}),
		});
		apiMocks.POST.mockResolvedValueOnce({
			data: projectValidation("/repo/parent", {
				root: { isRepo: false, hasCommit: false, hasOrigin: false, needsGitInit: true, requiredActions: ["git_init", "git_commit", "create_remote_repository"] },
				childRepos: [{ repoPath: "/repo/parent/web", isRepo: true, hasCommit: true, hasOrigin: true, isEmptyFolder: false, needsGitInit: false, requiredActions: [], blockingErrors: [] }],
			}),
		});

		renderChooseFlow();

		await openSource(user, "Open a local folder");

		expect(await screen.findByText("This folder contains child Git repositories. Import it as a workspace instead.")).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Continue" })).not.toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Back" })).not.toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Import as workspace" }));
		expect(await screen.findByRole("dialog", { name: "Import workspace" })).toBeInTheDocument();
		expect(apiMocks.POST).toHaveBeenNthCalledWith(2, "/api/v1/imports/validate", {
			body: { importKind: "workspace", path: "/repo/parent" },
		});
	});

	it("groups all required Git preparation behind one approval", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/project");
		apiMocks.POST.mockResolvedValueOnce({
			data: projectValidation("/repo/project", {
				nextStep: "prepare_git",
				root: {
					hasCommit: false,
					hasOrigin: false,
					requiredActions: ["git_commit", "create_remote_repository"],
				},
			}),
		});

		renderChooseFlow();

		await openSource(user, "Open a local folder");

		expect(await screen.findByText("Prepare project")).toBeInTheDocument();
		expect(screen.queryByText("Project setup")).not.toBeInTheDocument();
		expect(screen.getByText("project")).toBeInTheDocument();
		expect(screen.getByText("does not have a GitHub remote. Tallpine will create a repository, add it as origin, and push the current branch.")).toBeInTheDocument();
		expect(screen.queryByRole("checkbox", { name: "Set up Git for this project" })).not.toBeInTheDocument();
		expect(screen.queryByText("Git initialization")).not.toBeInTheDocument();
		expect(screen.queryByText("Initial commit")).not.toBeInTheDocument();
		expect(screen.queryByText("Remote setup")).not.toBeInTheDocument();
		expect(screen.queryByText("Create the first commit so the project has a usable history.")).not.toBeInTheDocument();
		await waitFor(() => expect(screen.getByLabelText("Owner")).toHaveTextContent("username"));
		expect(screen.getByLabelText("Repository name")).toHaveValue("project");
			expect(screen.getByRole("button", { name: "Create repository and continue" })).toBeDisabled();
		expect(screen.queryByText("Plain folder")).not.toBeInTheDocument();
		expect(screen.queryByText("No commit yet")).not.toBeInTheDocument();
		expect(screen.queryByText("No origin remote")).not.toBeInTheDocument();
	});

	it("shows a project-with-child-repos warning before agent selection", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/project");
		apiMocks.POST.mockResolvedValueOnce({
			data: projectValidation("/repo/project", {
				warning: "This folder contains child Git repositories and will be imported as one project.",
				childRepos: [{
					repoPath: "/repo/project/child",
					isRepo: true,
					hasCommit: true,
					hasOrigin: true,
					isEmptyFolder: false,
					needsGitInit: false,
					requiredActions: [],
					blockingErrors: [],
				}],
			}),
		});

		renderChooseFlow();

		await openSource(user, "Open a local folder");

		expect(await screen.findByText("This folder contains child Git repositories and will be imported as one project.")).toBeInTheDocument();
		expect(screen.queryByTestId("agent-sheet")).not.toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Continue" }));
		expect(await screen.findByTestId("agent-sheet")).toHaveAttribute("data-path", "/repo/project");
		expect(apiMocks.POST).toHaveBeenCalledTimes(1);
	});
});
