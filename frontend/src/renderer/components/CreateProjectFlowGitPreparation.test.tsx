import { apiMocks, bridgeMocks, noop, okScan, openSource, projectValidation, renderChooseFlow } from "./CreateProjectFlow.test.setup";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { CreateProjectFlow } from "./CreateProjectFlow";
import { useUiStore } from "../stores/ui-store";

describe("CreateProjectFlow project import validation", () => {
	it("prefills a default GitHub remote URL for the selected project", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/project-no-git");
		apiMocks.POST.mockResolvedValueOnce({
			data: projectValidation("/repo/project-no-git", {
				nextStep: "prepare_git",
				root: {
					hasOrigin: false,
					requiredActions: ["create_remote_repository"],
				},
			}),
		});

		renderChooseFlow();

		await openSource(user, "Open a local folder");

		await waitFor(() => expect(screen.getByLabelText("Owner")).toHaveTextContent("username"));
		expect(screen.getByLabelText("Repository name")).toHaveValue("project-no-git");
			expect(screen.queryByText(/Will create/)).not.toBeInTheDocument();
		expect(screen.queryByText("Repository name is available.")).not.toBeInTheDocument();
	});

	it("shows Other after selecting a custom GitHub owner", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/project-no-git");
		apiMocks.POST.mockResolvedValueOnce({
			data: projectValidation("/repo/project-no-git", {
				nextStep: "prepare_git",
				root: {
					hasOrigin: false,
					requiredActions: ["create_remote_repository"],
				},
			}),
		});

		renderChooseFlow();
		await openSource(user, "Open a local folder");

		await user.click(await screen.findByLabelText("Owner"));
		await user.click(await screen.findByRole("option", { name: "Use a different owner" }));

		expect(screen.getByText("Other")).toBeInTheDocument();
		expect(screen.getByRole("textbox", { name: "Owner" })).toHaveValue("username");
	});

	it("requires an available GitHub repository name", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/project");
		bridgeMocks.checkGitHubRepositoryAvailability.mockResolvedValue({ available: false, message: "Repository name is already in use for this owner." });
		apiMocks.POST.mockResolvedValueOnce({
			data: projectValidation("/repo/project", {
				nextStep: "prepare_git",
				root: {
					hasOrigin: false,
					requiredActions: ["create_remote_repository"],
				},
			}),
		});

		renderChooseFlow();

		await openSource(user, "Open a local folder");

		expect(await screen.findByRole("alert")).toHaveTextContent("Repository name is already in use for this owner.");
			expect(screen.getByRole("button", { name: "Create repository and continue" })).toBeDisabled();
	});

	it("checks repository availability again when the repository name changes", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/project");
		bridgeMocks.checkGitHubRepositoryAvailability
			.mockResolvedValueOnce({ available: false, message: "Repository name is already in use for this owner." })
			.mockResolvedValueOnce({ available: true });
		apiMocks.POST.mockResolvedValueOnce({
			data: projectValidation("/repo/project", {
				nextStep: "prepare_git",
				root: {
					hasOrigin: false,
					requiredActions: ["create_remote_repository"],
				},
			}),
		});

		renderChooseFlow();

		await openSource(user, "Open a local folder");

		expect(await screen.findByText("Repository name is already in use for this owner.")).toBeInTheDocument();
		const repoNameInput = screen.getByLabelText("Repository name");
		await user.clear(repoNameInput);
		await user.type(repoNameInput, "project-new");

		await waitFor(() => expect(bridgeMocks.checkGitHubRepositoryAvailability).toHaveBeenLastCalledWith({ owner: "username", name: "project-new" }));
		expect(screen.getByText("project")).toBeInTheDocument();
		expect(screen.queryByText("Repository name is available.")).not.toBeInTheDocument();
			expect(screen.getByRole("button", { name: "Create repository and continue" })).toBeEnabled();
	});

	it.each([
		"/repo/Tallpine Desktop App",
		"C:\\repo\\Tallpine Desktop App",
	])("normalizes spaces in a repository name from %s", async (repoPath) => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue(repoPath);
		apiMocks.POST
			.mockResolvedValueOnce({
				data: projectValidation(repoPath, {
					nextStep: "prepare_git",
					root: { hasOrigin: false, requiredActions: ["create_remote_repository"] },
				}),
			})
			.mockResolvedValueOnce({
				data: {
					events: [{ repoPath, action: "create_remote_repository", state: "success" }],
					validation: projectValidation(repoPath),
				},
			});

		renderChooseFlow();
		await openSource(user, "Open a local folder");

		expect(await screen.findByLabelText("Repository name")).toHaveValue("Tallpine Desktop App");
		expect(screen.getByText("Will create `Tallpine-Desktop-App`")).toBeInTheDocument();
		await waitFor(() => expect(bridgeMocks.checkGitHubRepositoryAvailability).toHaveBeenCalledWith({
			owner: "username",
			name: "Tallpine-Desktop-App",
		}));
		await waitFor(() => expect(screen.getByRole("button", { name: "Create repository and continue" })).toBeEnabled());
		await user.click(screen.getByRole("button", { name: "Create repository and continue" }));

		await waitFor(() => expect(apiMocks.POST).toHaveBeenLastCalledWith("/api/v1/imports/prepare-git", {
			body: {
				importKind: "project",
				path: repoPath,
				approvedActions: ["create_remote_repository"],
				remoteUrl: "https://github.com/username/Tallpine-Desktop-App.git",
				githubRepository: { owner: "username", name: "Tallpine-Desktop-App", private: true },
				stepwise: true,
			},
		}));
	});

	it("prepares the project and then opens agent selection", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/project");
		apiMocks.POST
			.mockResolvedValueOnce({
				data: projectValidation("/repo/project", {
					nextStep: "prepare_git",
					root: {
						isRepo: false,
						hasCommit: false,
						hasOrigin: false,
						needsGitInit: true,
						requiredActions: ["git_init", "git_commit", "create_remote_repository"],
					},
				}),
			})
			.mockResolvedValueOnce({
				data: {
					events: [
						{ repoPath: "/repo/project", action: "git_init", state: "pending" },
						{ repoPath: "/repo/project", action: "git_init", state: "running" },
						{ repoPath: "/repo/project", action: "git_init", state: "success" },
					],
					validation: projectValidation("/repo/project", {
						nextStep: "prepare_git",
						root: { isRepo: true, hasCommit: false, hasOrigin: false, requiredActions: ["git_commit", "create_remote_repository"] },
					}),
				},
			})
			.mockResolvedValueOnce({
				data: {
					events: [
						{ repoPath: "/repo/project", action: "git_commit", state: "pending" },
						{ repoPath: "/repo/project", action: "git_commit", state: "running" },
						{ repoPath: "/repo/project", action: "git_commit", state: "success" },
					],
					validation: projectValidation("/repo/project", {
						nextStep: "prepare_git",
						root: { isRepo: true, hasCommit: true, hasOrigin: false, requiredActions: ["create_remote_repository"] },
					}),
				},
			})
			.mockResolvedValueOnce({
				data: {
					events: [
						{ repoPath: "/repo/project", action: "create_remote_repository", state: "pending" },
						{ repoPath: "/repo/project", action: "create_remote_repository", state: "running" },
						{ repoPath: "/repo/project", action: "create_remote_repository", state: "success" },
					],
					validation: projectValidation("/repo/project"),
				},
			});

		renderChooseFlow();

		await openSource(user, "Open a local folder");
		const ownerInput = await screen.findByLabelText("Owner");
		await user.click(ownerInput);
		await user.click(await screen.findByRole("option", { name: "acme" }));
		const privateRepository = screen.getByRole("switch", { name: "Private repository" });
		expect(privateRepository).toBeChecked();
		expect(screen.getByText("Private repository")).toBeInTheDocument();
		expect(screen.getByText("Only you and people you invite can see this repo")).toBeInTheDocument();
		await user.click(privateRepository);
		expect(privateRepository).not.toBeChecked();
		expect(screen.getByRole("switch", { name: "Public repository" })).toBe(privateRepository);
		expect(screen.getByText("Public repository")).toBeInTheDocument();
		expect(screen.getByText("Anyone on the internet can see this repo")).toBeInTheDocument();
			await waitFor(() => expect(screen.getByRole("button", { name: "Create repository and continue" })).toBeEnabled());
			await user.click(screen.getByRole("button", { name: "Create repository and continue" }));

		await waitFor(() =>
			expect(apiMocks.POST).toHaveBeenLastCalledWith("/api/v1/imports/prepare-git", {
				body: {
					importKind: "project",
					path: "/repo/project",
					approvedActions: ["git_init", "git_commit", "create_remote_repository"],
					remoteUrl: "https://github.com/acme/project.git",
					githubRepository: { owner: "acme", name: "project", private: false },
					stepwise: true,
				},
			}),
		);
		expect(apiMocks.POST).toHaveBeenCalledTimes(4);
		const sheet = await screen.findByTestId("agent-sheet");
		expect(sheet).toHaveAttribute("data-path", "/repo/project");
		expect(screen.queryByText("Prepare project")).not.toBeInTheDocument();
	});

	it("updates visibility toggle label, helper text, and accessible name dynamically when toggled", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/project");
		apiMocks.POST.mockResolvedValueOnce({
			data: projectValidation("/repo/project", {
				nextStep: "prepare_git",
				root: { hasOrigin: false, requiredActions: ["create_remote_repository"] },
			}),
		});

		renderChooseFlow();

		await openSource(user, "Open a local folder");
		const ownerInput = await screen.findByLabelText("Owner");
		await user.click(ownerInput);
		await user.click(await screen.findByRole("option", { name: "acme" }));

		// Default state is ON (Private repository)
		const toggle = screen.getByRole("switch", { name: "Private repository" });
		expect(toggle).toBeChecked();
		expect(screen.getByText("Private repository")).toBeInTheDocument();
		expect(screen.getByText("Only you and people you invite can see this repo")).toBeInTheDocument();

		// Toggle to OFF (Public repository)
		await user.click(toggle);
		expect(toggle).not.toBeChecked();
		expect(screen.getByRole("switch", { name: "Public repository" })).toBe(toggle);
		expect(screen.getByText("Public repository")).toBeInTheDocument();
		expect(screen.getByText("Anyone on the internet can see this repo")).toBeInTheDocument();

		// Toggle back to ON (Private repository)
		await user.click(toggle);
		expect(toggle).toBeChecked();
		expect(screen.getByRole("switch", { name: "Private repository" })).toBe(toggle);
		expect(screen.getByText("Private repository")).toBeInTheDocument();
		expect(screen.getByText("Only you and people you invite can see this repo")).toBeInTheDocument();
	});

	it("blocks an unavailable GitHub repository before Git preparation", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/project");
		bridgeMocks.checkGitHubRepositoryAvailability.mockResolvedValue({ available: false, message: "Repository name is already in use for this owner." });
		apiMocks.POST.mockResolvedValueOnce({
			data: projectValidation("/repo/project", {
				nextStep: "prepare_git",
				root: { hasOrigin: false, requiredActions: ["create_remote_repository"] },
			}),
		});

		renderChooseFlow();

		await openSource(user, "Open a local folder");

		await waitFor(() => expect(bridgeMocks.checkGitHubRepositoryAvailability).toHaveBeenCalledWith({ owner: "username", name: "project" }));
		expect(apiMocks.POST).toHaveBeenCalledTimes(1);
		expect(screen.getByText("Repository name is already in use for this owner.")).toBeInTheDocument();
			expect(screen.getByRole("button", { name: "Create repository and continue" })).toBeDisabled();
		expect(screen.queryByTestId("agent-sheet")).not.toBeInTheDocument();
	});

	it("toasts and shakes the agent sheet when project creation fails", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/project");
		apiMocks.POST.mockResolvedValueOnce({ data: projectValidation("/repo/project") });
		const onCreateProject = vi.fn().mockRejectedValue(new Error("rpc failed: request_id=secret INTERNAL_FAILURE"));

		render(
			<CreateProjectFlow mode="choose" {...noop} onCreateProject={onCreateProject}>
				{({ choosePath }) => <button onClick={choosePath}>New project</button>}
			</CreateProjectFlow>,
		);

		await openSource(user, "Open a local folder");
		await user.click(await screen.findByRole("button", { name: "Submit agents" }));

		await waitFor(() => expect(useUiStore.getState().globalToast?.body).toBe("Tallpine could not create this project. Try again."));
		const sheet = screen.getByTestId("agent-sheet");
		expect(sheet).toHaveTextContent("Tallpine could not create this project. Try again.");
		expect(sheet).not.toHaveTextContent("request_id");
		await waitFor(() => expect(sheet).toHaveClass("modal-shake"));
	});

	it("submits single_repo imports without a blocking branch lookup", async () => {
		const user = userEvent.setup();
		const onCreateProject = vi.fn(async () => undefined);
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/project");
		apiMocks.POST.mockResolvedValueOnce({ data: projectValidation("/repo/project") });

		renderChooseFlow({ onCreateProject });
		await openSource(user, "Open a local folder");
		await user.click(await screen.findByRole("button", { name: "Submit agents" }));

		await waitFor(() =>
			expect(onCreateProject).toHaveBeenCalledWith({
				path: "/repo/project",
				asWorkspace: false,
				workerAgent: "codex",
				orchestratorAgent: "codex",
			}),
		);
		// The daemon resolves the base branch itself; the import must not
		// block on a branch lookup before submitting.
		expect(bridgeMocks.getRepositoryBranch).not.toHaveBeenCalled();
	});

	it("preserves the checked-out root branch when importing a workspace", async () => {
		const user = userEvent.setup();
		const onCreateProject = vi.fn(async () => undefined);
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/project");
		bridgeMocks.getRepositoryBranch.mockResolvedValue("main");
		bridgeMocks.scanImportFolder.mockResolvedValue({
			path: "/repo/project",
			repos: [{ ...okScan("/repo/project/app").repos[0], name: "app", relativePath: "app" }],
		});
		apiMocks.POST.mockResolvedValueOnce({
			data: {
				...projectValidation("/repo/project", {
					root: { isRepo: false, hasCommit: false, hasOrigin: false, needsGitInit: true },
					childRepos: [{
						repoPath: "/repo/project/app", isRepo: true, hasCommit: true, hasOrigin: true,
						isEmptyFolder: false, needsGitInit: false, requiredActions: [], blockingErrors: [],
					}],
				}),
				importKind: "workspace",
			},
		});

		renderChooseFlow({ onCreateProject });
		await openSource(user, "Open a workspace");
		await user.click(await screen.findByRole("button", { name: "Continue" }));
		await user.click(await screen.findByRole("button", { name: "Submit agents" }));

		await waitFor(() =>
			expect(onCreateProject).toHaveBeenCalledWith({
				path: "/repo/project",
				asWorkspace: true,
				defaultBranch: "main",
				workerAgent: "codex",
				orchestratorAgent: "codex",
			}),
		);
		expect(bridgeMocks.getRepositoryBranch).toHaveBeenCalledWith("/repo/project");
	});

	it("shows queued and running setup progress after continue is clicked", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/project");
		let resolveInit!: (value: unknown) => void;
		let resolveCommit!: (value: unknown) => void;
		let resolveRemote!: (value: unknown) => void;
		apiMocks.POST
			.mockResolvedValueOnce({
				data: projectValidation("/repo/project", {
					nextStep: "prepare_git",
					root: {
						isRepo: false,
						hasCommit: false,
						hasOrigin: false,
						needsGitInit: true,
						requiredActions: ["git_init", "git_commit", "create_remote_repository"],
					},
				}),
			})
			.mockReturnValueOnce(
				new Promise((resolve) => {
					resolveInit = resolve;
				}),
			)
			.mockReturnValueOnce(new Promise((resolve) => {
				resolveCommit = resolve;
			}))
			.mockReturnValueOnce(new Promise((resolve) => {
				resolveRemote = resolve;
			}));

		render(
			<CreateProjectFlow mode="choose" {...noop}>
				{({ choosePath }) => <button onClick={choosePath}>New project</button>}
			</CreateProjectFlow>,
		);

		await openSource(user, "Open a local folder");
		const ownerInput = await screen.findByLabelText("Owner");
		await user.click(ownerInput);
		await user.click(await screen.findByRole("option", { name: "acme" }));
			await waitFor(() => expect(screen.getByRole("button", { name: "Create repository and continue" })).toBeEnabled());
			await user.click(screen.getByRole("button", { name: "Create repository and continue" }));

		expect(await screen.findByText("Running project setup. Tallpine is preparing this repository now.")).toBeInTheDocument();
		expect(screen.getAllByText("In progress")).toHaveLength(1);
		expect(screen.getAllByText("Queued")).toHaveLength(2);
		expect(apiMocks.POST).toHaveBeenCalledTimes(2);

		resolveInit({
			data: {
				events: [
					{ repoPath: "/repo/project", action: "git_init", state: "success" },
				],
				validation: projectValidation("/repo/project", {
					nextStep: "prepare_git",
					root: { isRepo: true, hasCommit: false, hasOrigin: false, requiredActions: ["git_commit", "create_remote_repository"] },
				}),
			},
		});
		await waitFor(() => expect(apiMocks.POST).toHaveBeenCalledTimes(3));
		expect(screen.getAllByText("Done")).toHaveLength(1);
		expect(screen.getAllByText("In progress")).toHaveLength(1);
		expect(screen.getAllByText("Queued")).toHaveLength(1);

		resolveCommit({
			data: {
				events: [{ repoPath: "/repo/project", action: "git_commit", state: "success" }],
				validation: projectValidation("/repo/project", {
					nextStep: "prepare_git",
					root: { isRepo: true, hasCommit: true, hasOrigin: false, requiredActions: ["create_remote_repository"] },
				}),
			},
		});
		await waitFor(() => expect(apiMocks.POST).toHaveBeenCalledTimes(4));
		expect(screen.getAllByText("Done")).toHaveLength(2);
		expect(screen.getAllByText("In progress")).toHaveLength(1);

		resolveRemote({
			data: {
				events: [{ repoPath: "/repo/project", action: "create_remote_repository", state: "success" }],
				validation: projectValidation("/repo/project"),
			},
		});

		expect((await screen.findByTestId("agent-sheet"))).toHaveAttribute("data-path", "/repo/project");
	});

	it("shows a failed preparation step and allows retry", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/project");
		apiMocks.POST
			.mockResolvedValueOnce({
				data: projectValidation("/repo/project", {
					nextStep: "prepare_git",
					root: {
						isRepo: false,
						hasCommit: false,
						hasOrigin: false,
						requiredActions: ["git_init", "git_commit", "create_remote_repository"],
					},
				}),
			})
			.mockResolvedValueOnce({
				data: {
					events: [{ repoPath: "/repo/project", action: "git_init", state: "success" }],
					validation: projectValidation("/repo/project", {
						nextStep: "prepare_git",
						root: { isRepo: true, hasCommit: false, hasOrigin: false, requiredActions: ["git_commit", "create_remote_repository"] },
					}),
				},
			})
			.mockResolvedValueOnce({
				data: {
					events: [
						{ repoPath: "/repo/project", action: "git_commit", state: "running" },
						{ repoPath: "/repo/project", action: "git_commit", state: "error", error: "commit hook failed" },
					],
					validation: projectValidation("/repo/project", {
						nextStep: "prepare_git",
						root: {
							hasOrigin: false,
							requiredActions: ["git_commit", "create_remote_repository"],
						},
					}),
				},
			})
			.mockResolvedValueOnce({
				data: {
					events: [{ repoPath: "/repo/project", action: "git_commit", state: "success" }],
					validation: projectValidation("/repo/project", {
						nextStep: "prepare_git",
						root: { isRepo: true, hasCommit: true, hasOrigin: false, requiredActions: ["create_remote_repository"] },
					}),
				},
			})
			.mockResolvedValueOnce({
				data: {
					events: [{ repoPath: "/repo/project", action: "create_remote_repository", state: "success" }],
					validation: projectValidation("/repo/project"),
				},
			});

		renderChooseFlow();
		await openSource(user, "Open a local folder");
		const ownerInput = await screen.findByLabelText("Owner");
		await user.click(ownerInput);
		await user.click(await screen.findByRole("option", { name: "acme" }));
			await waitFor(() => expect(screen.getByRole("button", { name: "Create repository and continue" })).toBeEnabled());
			await user.click(screen.getByRole("button", { name: "Create repository and continue" }));

		await waitFor(() => expect(useUiStore.getState().globalToast?.body).toMatch(/failed while running Initial commit/i));
		await waitFor(() => expect(screen.getByRole("dialog", { name: "Prepare project" })).toHaveClass("modal-shake"));
		expect(screen.getAllByText("Done")).toHaveLength(1);
		expect(screen.getAllByText("Needs attention")).toHaveLength(1);
		expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
		expect(screen.queryByTestId("agent-sheet")).not.toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Retry" }));
		expect((await screen.findByTestId("agent-sheet"))).toHaveAttribute("data-path", "/repo/project");
		expect(apiMocks.POST).toHaveBeenCalledTimes(5);
		expect(apiMocks.POST.mock.calls[3]?.[1]).toMatchObject({
			body: { approvedActions: ["git_commit", "create_remote_repository"], stepwise: true },
		});
	});
});
