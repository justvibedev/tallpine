import { apiMocks, bridgeMocks, hostMocks, noop, openSource, projectValidation, renderChooseFlow } from "./CreateProjectFlow.test.setup";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, onTestFinished, vi } from "vitest";
import { CreateProjectFlow } from "./CreateProjectFlow";
import { useUiStore } from "../stores/ui-store";

describe("CreateProjectFlow remote host", () => {
	it("switches the shared picker back to this computer", async () => {
		const user = userEvent.setup();
		const onSelectHost = vi.fn();
		renderChooseFlow({
			initialOpen: true,
			hostId: "host-a",
			hostLabel: "Host A",
			remoteHosts: [{ hostId: "host-a", label: "Host A", url: "https://a.test", status: "connected" }],
			onSelectHost,
		});
		await user.click(screen.getByRole("combobox", { name: "Computer" }));
		await user.click(screen.getByRole("option", { name: "This computer" }));
		expect(onSelectHost).toHaveBeenCalledWith(undefined);
	});

	it("shows safe Git clone guidance from a failed host clone", async () => {
		const user = userEvent.setup();
		hostMocks.aPost.mockResolvedValueOnce({
			error: {
				code: "GIT_CLONE_FAILED",
				message: "fatal: Authentication failed for https://user:secret@github.com/acme/private.git",
			},
		});
		renderChooseFlow({ hostId: "host-a", hostLabel: "Host A", connected: true });

		await openSource(user, "Clone a repo");
		fireEvent.click(await screen.findByText("Continue clone"));

		await waitFor(() => expect(useUiStore.getState().globalToast?.body).toBe(
			"Could not clone this repository. Check the URL, your Git credentials, and your network connection.",
		));
		expect(useUiStore.getState().globalToast?.body).not.toContain("secret");
	});

	it("explains a clone that ran past its time limit", async () => {
		const user = userEvent.setup();
		hostMocks.aPost.mockResolvedValueOnce({
			error: { code: "GIT_CLONE_TIMED_OUT", message: "Cloning this repository took too long and was stopped." },
		});
		renderChooseFlow({ hostId: "host-a", hostLabel: "Host A", connected: true });

		await openSource(user, "Clone a repo");
		fireEvent.click(await screen.findByText("Continue clone"));

		await waitFor(() => expect(useUiStore.getState().globalToast?.body).toBe(
			"Cloning took too long and was stopped. Check your network connection and try again.",
		));
	});

	it("uses the shared source picker, host folder picker, and agent sheet without dismissing between steps", async () => {
		const user = userEvent.setup();
		const onDismiss = vi.fn();
		const onCreateProject = vi.fn().mockResolvedValue(undefined);
		hostMocks.aGet.mockResolvedValue({ data: { path: "/srv/todo-app", parent: "/srv", entries: [], truncated: false } });
		hostMocks.aPost.mockResolvedValue({ data: projectValidation("/srv/todo-app") });
		render(<QueryClientProvider client={new QueryClient()}><CreateProjectFlow
			mode="choose" initialOpen hostId="host-a" hostLabel="Host A" connected
			onCreateProject={onCreateProject} onInitializeProject={noop.onInitializeProject} onDismiss={onDismiss}
		/></QueryClientProvider>);
		await user.click(screen.getByRole("button", { name: "Open a local folder" }));
		expect(await screen.findByRole("dialog", { name: "Choose a folder on Host A" })).toBeInTheDocument();
		await user.click(await screen.findByRole("button", { name: "Use this folder" }));
		await waitFor(() => expect(hostMocks.aPost).toHaveBeenCalledWith("/api/v1/imports/validate", {
			body: { importKind: "project", path: "/srv/todo-app" },
		}));
		expect(await screen.findByTestId("agent-sheet")).toHaveAttribute("data-path", "/srv/todo-app");
		expect(onDismiss).not.toHaveBeenCalled();
		await user.click(screen.getByRole("button", { name: "Submit agents" }));
		await waitFor(() => expect(onCreateProject).toHaveBeenCalledWith({
			path: "/srv/todo-app", asWorkspace: false, workerAgent: "codex", orchestratorAgent: "codex",
		}));
		expect(apiMocks.POST).not.toHaveBeenCalled();
		expect(bridgeMocks.chooseDirectory).not.toHaveBeenCalled();
	});

	it("prepares a clone on the selected host and passes its token to project registration", async () => {
		const user = userEvent.setup();
		const onCreateProject = vi.fn().mockResolvedValue(undefined);
		hostMocks.bPost.mockImplementation(async (path: string) => path === "/api/v1/projects/clone/prepare"
			? { data: { path: "/repo/empty-repository", preparationId: "prepared-b" } }
			: { data: projectValidation("/repo/empty-repository") });
		render(<QueryClientProvider client={new QueryClient()}><CreateProjectFlow
			mode="choose" initialOpen hostId="host-b" hostLabel="Host B" connected
			onCreateProject={onCreateProject} onInitializeProject={noop.onInitializeProject}
		/></QueryClientProvider>);
		expect(screen.getByText("Use a project already on Host B")).toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Clone a repo" }));
		await user.click(await screen.findByRole("button", { name: "Continue clone" }));
		expect(await screen.findByTestId("agent-sheet")).toHaveAttribute("data-path", "/repo/empty-repository");
		await user.click(screen.getByRole("button", { name: "Submit agents" }));
		await waitFor(() => expect(onCreateProject).toHaveBeenCalledWith({
			path: "/repo/empty-repository", clonePreparationId: "prepared-b", workerAgent: "codex", orchestratorAgent: "codex",
		}));
		expect(hostMocks.bPost).toHaveBeenCalledWith("/api/v1/projects/clone/prepare", {
			body: { remoteUrl: "file:///source/empty-repository.git", destinationParent: "/repo" },
			signal: expect.any(AbortSignal),
		});
		expect(apiMocks.POST).not.toHaveBeenCalled();
	});
});

describe("CreateProjectFlow droppedPath", () => {
	it("shows the standalone agent action when the host provides one", async () => {
		const onCreateStandaloneAgent = vi.fn();
		const user = userEvent.setup();
		renderChooseFlow({ onCreateStandaloneAgent });

		await user.click(screen.getByRole("button", { name: "New project" }));
		await user.click(await screen.findByRole("button", { name: "Start a standalone agent" }));

		expect(onCreateStandaloneAgent).toHaveBeenCalledOnce();
		await waitFor(() => expect(screen.queryByRole("button", { name: "Start a standalone agent" })).not.toBeInTheDocument());
	});

	it("does not open on mount", () => {
		render(<CreateProjectFlow mode="choose" {...noop} droppedPath={null} />);
		expect(screen.queryByRole("button", { name: "Open a workspace" })).not.toBeInTheDocument();
	});

	it("opens the mode picker without invoking the native folder chooser", async () => {
		const { rerender } = render(<CreateProjectFlow mode="choose" {...noop} droppedPath={null} />);

		rerender(<CreateProjectFlow mode="choose" {...noop} droppedPath={{ nonce: 1, path: "/dropped/proj" }} />);

		expect(await screen.findByRole("button", { name: "Open a local folder" })).toBeInTheDocument();
		expect(bridgeMocks.chooseDirectory).not.toHaveBeenCalled();
	});

	it.each([["with a remote", true], ["without a remote", false]])("uses the dropped path for preflight and opens the agent sheet, skipping the native dialog (%s)", async (_label, hasOrigin) => {
		const user = userEvent.setup();
		apiMocks.POST.mockResolvedValueOnce({ data: projectValidation("/dropped/proj", { root: { hasOrigin } }) });
		const { rerender } = render(<CreateProjectFlow mode="choose" {...noop} droppedPath={null} />);
		rerender(<CreateProjectFlow mode="choose" {...noop} droppedPath={{ nonce: 1, path: "/dropped/proj" }} />);

		await user.click(await screen.findByRole("button", { name: "Open a local folder" }));

		await waitFor(() =>
			expect(apiMocks.POST).toHaveBeenCalledWith("/api/v1/imports/validate", {
				body: { importKind: "project", path: "/dropped/proj" },
			}),
		);
		expect(bridgeMocks.chooseDirectory).not.toHaveBeenCalled();
		const sheet = await screen.findByTestId("agent-sheet");
		expect(sheet).toHaveAttribute("data-path", "/dropped/proj");
		expect(sheet).toHaveAttribute("data-kind", "single_repo");
	});

	it("does not let a stale dropped path leak into the next manual New Project click", async () => {
		const user = userEvent.setup();
		bridgeMocks.chooseDirectory.mockResolvedValue("/manually/chosen");
		apiMocks.POST.mockResolvedValueOnce({ data: projectValidation("/manually/chosen") });
		const { rerender } = render(
			<CreateProjectFlow mode="choose" {...noop} droppedPath={null} openSignal={0} />,
		);

		// Drop a folder, then dismiss the mode picker without picking a kind.
		rerender(<CreateProjectFlow mode="choose" {...noop} droppedPath={{ nonce: 1, path: "/dropped/proj" }} openSignal={0} />);
		await user.click(await screen.findByRole("button", { name: "Close new project dialog" }));
		await waitFor(() => expect(screen.queryByRole("button", { name: "Open a local folder" })).not.toBeInTheDocument());

		// A manual "New Project" (⌘N-style openSignal bump) must fall back to the
		// native dialog, not silently reuse the dismissed drop's path.
		rerender(<CreateProjectFlow mode="choose" {...noop} droppedPath={{ nonce: 1, path: "/dropped/proj" }} openSignal={1} />);
		await user.click(await screen.findByRole("button", { name: "Open a local folder" }));

		await waitFor(() => expect(bridgeMocks.chooseDirectory).toHaveBeenCalledTimes(1));
		await waitFor(() =>
			expect(apiMocks.POST).toHaveBeenCalledWith("/api/v1/imports/validate", {
				body: { importKind: "project", path: "/manually/chosen" },
			}),
		);
	});

	it("retains the selected folder and agent sheet after an unrelated create failure", async () => {
		const user = userEvent.setup();
		const onCreateProject = vi.fn().mockRejectedValueOnce(new Error("Tallpine daemon is not ready.")).mockResolvedValueOnce(undefined);
		apiMocks.POST.mockResolvedValueOnce({ data: projectValidation("/dropped/project") });
		const { rerender } = render(
			<CreateProjectFlow mode="choose" {...noop} onCreateProject={onCreateProject} droppedPath={null} />,
		);
		rerender(<CreateProjectFlow mode="choose" {...noop} onCreateProject={onCreateProject} droppedPath={{ nonce: 1, path: "/dropped/project" }} />);
		await user.click(await screen.findByRole("button", { name: "Open a local folder" }));
		await user.click(await screen.findByRole("button", { name: "Submit agents" }));
		await waitFor(() => expect(onCreateProject).toHaveBeenCalledTimes(1));
		expect(screen.getByTestId("agent-sheet")).toHaveAttribute("data-path", "/dropped/project");
		await user.click(screen.getByRole("button", { name: "Submit agents" }));
		await waitFor(() => expect(onCreateProject).toHaveBeenCalledTimes(2));
		await waitFor(() => expect(screen.queryByTestId("agent-sheet")).not.toBeInTheDocument());
		expect(bridgeMocks.chooseDirectory).not.toHaveBeenCalled();
	});

	it("ignores a drop while the agent sheet is already open", async () => {
		const user = userEvent.setup();
		apiMocks.POST.mockResolvedValueOnce({ data: projectValidation("/dropped/first") });
		const { rerender } = render(<CreateProjectFlow mode="choose" {...noop} droppedPath={null} />);
		rerender(<CreateProjectFlow mode="choose" {...noop} droppedPath={{ nonce: 1, path: "/dropped/first" }} />);
		await user.click(await screen.findByRole("button", { name: "Open a local folder" }));
		const sheet = await screen.findByTestId("agent-sheet");
		expect(sheet).toHaveAttribute("data-path", "/dropped/first");

		// A second, different folder is dropped while the agent sheet is open.
		rerender(<CreateProjectFlow mode="choose" {...noop} droppedPath={{ nonce: 2, path: "/dropped/second" }} />);

		expect(screen.getByTestId("agent-sheet")).toHaveAttribute("data-path", "/dropped/first");
		expect(screen.queryByRole("button", { name: "Open a local folder" })).not.toBeInTheDocument();
	});

	it.each([null, "/chosen/projects"])("uses a sensible clone destination with saved folder %s", async (saved) => {
		window.localStorage.removeItem("ao.clone.lastDestinationParent");
		if (saved) window.localStorage.setItem("ao.clone.lastDestinationParent", saved);
		const user = userEvent.setup();
		const { rerender } = render(<CreateProjectFlow mode="choose" {...noop} openSignal={0} />);
		rerender(<CreateProjectFlow mode="choose" {...noop} openSignal={1} />);
		await user.click(await screen.findByRole("button", { name: "Clone a repo" }));
		expect(await screen.findByTestId("clone-dialog")).toHaveAttribute("data-destination", saved ?? "~/tallpine/projects");
		window.localStorage.removeItem("ao.clone.lastDestinationParent");
	});

	it("ignores a drop while the clone-from-Git dialog is open", async () => {
		const user = userEvent.setup();
		const { rerender } = render(
			<CreateProjectFlow mode="choose" {...noop} droppedPath={null} openSignal={0} />,
		);

		// Open the mode picker manually and switch to the clone flow.
		rerender(<CreateProjectFlow mode="choose" {...noop} droppedPath={null} openSignal={1} />);
		await user.click(await screen.findByRole("button", { name: "Clone a repo" }));
		expect(await screen.findByTestId("clone-dialog")).toBeInTheDocument();

		// A folder is dropped while the clone dialog is on screen.
		rerender(
			<CreateProjectFlow mode="choose" {...noop} droppedPath={{ nonce: 1, path: "/dropped/proj" }} openSignal={1} />,
		);

		expect(screen.getByTestId("clone-dialog")).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Open a local folder" })).not.toBeInTheDocument();
		expect(bridgeMocks.chooseDirectory).not.toHaveBeenCalled();
	});

	it("routes an empty clone through Prepare project", async () => {
		const user = userEvent.setup();
		apiMocks.POST
			.mockResolvedValueOnce({ data: { path: "/repo/empty-repository", remoteUrl: "file:///source/empty-repository.git", preparationId: "prep-empty" } })
			.mockResolvedValueOnce({
				data: projectValidation("/repo/empty-repository", {
					nextStep: "prepare_git",
					root: { requiredActions: ["git_commit", "set_remote"], hasCommit: false, hasOrigin: false },
				}),
			});

		renderChooseFlow();
		await openSource(user, "Clone a repo");
		fireEvent.click(await screen.findByText("Continue clone"));

		expect(await screen.findByText("Prepare project")).toBeInTheDocument();
		expect(apiMocks.POST).toHaveBeenNthCalledWith(1, "/api/v1/projects/clone/prepare", expect.anything());
		expect(apiMocks.POST).toHaveBeenNthCalledWith(2, "/api/v1/imports/validate", {
			body: { importKind: "project", path: "/repo/empty-repository" },
		});
	});

	it("keeps the clone dialog visible until preparation is ready", async () => {
		const user = userEvent.setup();
		let resolveClone!: (value: unknown) => void;
		let resolveValidation!: (value: unknown) => void;
		apiMocks.POST.mockImplementation((path: string) => {
			if (path === "/api/v1/projects/clone/prepare") {
				return new Promise((resolve) => {
					resolveClone = resolve;
				});
			}
			return new Promise((resolve) => {
				resolveValidation = resolve;
			});
		});

		renderChooseFlow();
		await openSource(user, "Clone a repo");
		fireEvent.click(await screen.findByText("Continue clone"));
		expect(screen.getByTestId("clone-dialog")).toBeInTheDocument();

		resolveClone({ data: { path: "/repo/empty-repository", remoteUrl: "file:///source/empty-repository.git", preparationId: "prep-empty" } });
		await waitFor(() => expect(apiMocks.POST).toHaveBeenCalledWith("/api/v1/imports/validate", expect.anything()));
		expect(screen.getByTestId("clone-dialog")).toBeInTheDocument();
		resolveValidation({ data: projectValidation("/repo/empty-repository", { nextStep: "prepare_git" }) });
		expect(await screen.findByText("Prepare project")).toBeInTheDocument();
		expect(screen.queryByTestId("clone-dialog")).not.toBeInTheDocument();
	});

	it("keeps clone inputs and reuse controls when existing-checkout validation fails", async () => {
		const user = userEvent.setup();
		let resolveValidation!: (value: unknown) => void;
		apiMocks.POST.mockImplementationOnce(() => new Promise((resolve) => { resolveValidation = resolve; }))
			.mockResolvedValueOnce({ data: projectValidation("/repo/existing") });
		renderChooseFlow();
		await openSource(user, "Clone a repo");
		await screen.findByTestId("clone-dialog");
		fireEvent.change(screen.getByLabelText("Clone URL"), { target: { value: "file:///source/existing.git" } });
		const destination = screen.getByTestId("clone-dialog").getAttribute("data-destination");
		fireEvent.click(screen.getByText("Use existing checkout"));
		expect(screen.getByTestId("clone-dialog")).toBeInTheDocument();
		expect(screen.getByText("Use existing checkout")).toBeDisabled();
		resolveValidation({ error: { message: "Validation unavailable" } });
		await waitFor(() => expect(screen.getByTestId("clone-dialog")).toHaveTextContent("Validation unavailable"));
		expect(screen.getByLabelText("Clone URL")).toHaveValue("file:///source/existing.git");
		expect(screen.getByTestId("clone-dialog")).toHaveAttribute("data-destination", destination);
		fireEvent.click(screen.getByText("Use existing checkout"));
		expect(await screen.findByTestId("agent-sheet")).toHaveAttribute("data-path", "/repo/existing");
		expect(screen.queryByTestId("clone-dialog")).not.toBeInTheDocument();
		expect(apiMocks.POST.mock.calls.every(([path]) => path === "/api/v1/imports/validate")).toBe(true);
	});

	it.each(["prepare_git", "error"] as const)("closes the clone dialog when reused-checkout validation requires %s", async (nextStep) => {
		const user = userEvent.setup();
		apiMocks.POST.mockResolvedValueOnce({ data: projectValidation("/repo/existing", {
			nextStep,
			isValid: nextStep !== "error",
			blockingErrors: nextStep === "error" ? ["UNSUPPORTED_GIT_METADATA"] : [],
			root: nextStep === "error" ? { blockingErrors: ["UNSUPPORTED_GIT_METADATA"] } : { requiredActions: ["git_commit"], hasCommit: false },
		}) });
		renderChooseFlow();
		await openSource(user, "Clone a repo");
		fireEvent.click(await screen.findByText("Use existing checkout"));
		expect(await screen.findByRole("dialog", { name: nextStep === "prepare_git" ? "Prepare project" : "Import project" })).toBeInTheDocument();
		expect(screen.queryByTestId("clone-dialog")).not.toBeInTheDocument();
	});

	it("keeps a successful clone and retries validation without cloning again", async () => {
		const user = userEvent.setup();
		let validations = 0;
		apiMocks.POST.mockImplementation(async (path: string) => {
			if (path === "/api/v1/projects/clone/prepare") return { data: { path: "/repo/empty-repository", remoteUrl: "file:///source/empty-repository.git", preparationId: "prep-incomplete" } };
			if (path === "/api/v1/imports/validate") return ++validations === 1 ? { error: { message: "rpc failed: request_id=secret" } } : { data: projectValidation("/repo/empty-repository") };
			return {};
		});
		renderChooseFlow();
		await openSource(user, "Clone a repo");
		fireEvent.click(await screen.findByText("Continue clone"));
		await waitFor(() => expect(useUiStore.getState().globalToast?.body).toContain("Retry to check this checkout again without cloning"));
		expect(useUiStore.getState().globalToast?.body).not.toContain("request_id");
		fireEvent.click(screen.getByText("Continue clone"));
		expect(await screen.findByTestId("agent-sheet")).toHaveAttribute("data-path", "/repo/empty-repository");
		expect(apiMocks.POST.mock.calls.filter(([path]) => path === "/api/v1/projects/clone/prepare")).toHaveLength(1);
		expect(apiMocks.POST.mock.calls.some(([path]) => path === "/api/v1/projects/clone/cleanup")).toBe(false);
	});

	it("retries registration without cloning again and lets users keep a failed checkout", async () => {
		const user = userEvent.setup();
		const create = vi.fn().mockRejectedValue(new Error("Choose another project name."));
		apiMocks.POST.mockImplementation(async (path: string) => path === "/api/v1/projects/clone/prepare"
			? { data: { path: "/repo/empty-repository", remoteUrl: "file:///source/empty-repository.git", preparationId: "prep-kept" } }
			: { data: projectValidation("/repo/empty-repository") });
		renderChooseFlow({ onCreateProject: create });
		await openSource(user, "Clone a repo");
		fireEvent.click(await screen.findByText("Continue clone"));
		fireEvent.click(await screen.findByText("Submit agents"));
		expect(await screen.findByText(/Project setup failed. Your checkout is safe/)).toHaveTextContent("Choose another project name.");
		fireEvent.click(screen.getByText("Submit agents"));
		await waitFor(() => expect(create).toHaveBeenCalledTimes(2));
		fireEvent.click(await screen.findByText("Keep checkout and close"));
		await waitFor(() => expect(screen.queryByTestId("agent-sheet")).not.toBeInTheDocument());
		expect(apiMocks.POST.mock.calls.filter(([path]) => path === "/api/v1/projects/clone/prepare")).toHaveLength(1);
		expect(apiMocks.POST).toHaveBeenCalledWith("/api/v1/projects/clone/cleanup", {
			body: { path: "/repo/empty-repository", preparationId: "prep-kept", keepCheckout: true },
		});
	});

	it("automatically retries a temporary registration failure", async () => {
		const user = userEvent.setup();
		const create = vi.fn().mockRejectedValueOnce(new TypeError("Failed to fetch")).mockResolvedValue(undefined);
		apiMocks.POST.mockImplementation(async (path: string) => path === "/api/v1/projects/clone/prepare"
			? { data: { path: "/repo/empty-repository", remoteUrl: "file:///source/empty-repository.git", preparationId: "prep-retry" } }
			: { data: projectValidation("/repo/empty-repository") });
		renderChooseFlow({ onCreateProject: create });
		await openSource(user, "Clone a repo");
		fireEvent.click(await screen.findByText("Continue clone"));
		fireEvent.click(await screen.findByText("Submit agents"));
		await waitFor(() => expect(create).toHaveBeenCalledTimes(2), { timeout: 5000 });
		expect(apiMocks.POST.mock.calls.filter(([path]) => path === "/api/v1/projects/clone/prepare")).toHaveLength(1);
	});

	it("keeps a failed checkout cleanup retryable before leaving clone", async () => {
		const user = userEvent.setup();
		let cleanupAttempts = 0;
		apiMocks.POST.mockImplementation(async (path: string) => {
			if (path === "/api/v1/projects/clone/prepare") {
				return { data: { path: "/repo/incomplete", remoteUrl: "file:///source/incomplete.git", preparationId: "prep-incomplete" } };
			}
			if (path === "/api/v1/imports/validate") return { error: { message: "validation unavailable" } };
			if (path === "/api/v1/projects/clone/cleanup") {
				cleanupAttempts += 1;
				return cleanupAttempts === 1 ? { error: { message: "permission denied" } } : {};
			}
			return {};
		});

		renderChooseFlow();
		await openSource(user, "Clone a repo");
		fireEvent.click(await screen.findByText("Continue clone"));

		await waitFor(() => expect(useUiStore.getState().globalToast?.body).toContain("Retry to check this checkout again without cloning"));
		fireEvent.click(screen.getByText("Back clone"));
		await waitFor(() => expect(cleanupAttempts).toBe(1));
		expect(screen.getByTestId("clone-dialog")).toBeInTheDocument();
		expect(useUiStore.getState().globalToast?.body).toBe(
			"permission denied",
		);

		fireEvent.click(screen.getByText("Back clone"));
		await waitFor(() => expect(cleanupAttempts).toBe(2));
		expect(await screen.findByRole("button", { name: "Clone a repo" })).toBeInTheDocument();
		expect(screen.queryByTestId("clone-dialog")).not.toBeInTheDocument();
	});

	it("starts clone details fresh each time it opens", async () => {
		const user = userEvent.setup();
		renderChooseFlow();
		await openSource(user, "Clone a repo");
		fireEvent.change(await screen.findByLabelText("Clone URL"), { target: { value: "https://example.com/old.git" } });
		fireEvent.click(screen.getByText("Back clone"));
		fireEvent.click(await screen.findByRole("button", { name: "Clone a repo" }));

		expect(await screen.findByLabelText("Clone URL")).toHaveValue("");
	});

	it("steps the clone dialog aside while Settings is open and keeps its details", async () => {
		const user = userEvent.setup();
		onTestFinished(() => useUiStore.setState({ settingsModal: null }));
		renderChooseFlow();
		await openSource(user, "Clone a repo");
		fireEvent.change(await screen.findByLabelText("Clone URL"), { target: { value: "https://example.com/kept.git" } });

		act(() => useUiStore.getState().openGlobalSettings("harness"));
		await waitFor(() => expect(screen.queryByTestId("clone-dialog")).not.toBeInTheDocument());

		act(() => useUiStore.getState().closeSettings());
		expect(await screen.findByLabelText("Clone URL")).toHaveValue("https://example.com/kept.git");
	});

	it("goes from clone agent setup directly to page loading without a progress modal", async () => {
		const user = userEvent.setup();
		let finishCreate!: () => void;
		const onCreateProject = vi.fn(() => new Promise<void>((resolve) => {
			finishCreate = resolve;
		}));
		apiMocks.POST
			.mockResolvedValueOnce({ data: { path: "/repo/cloned", remoteUrl: "file:///source/cloned.git", preparationId: "prep-cloned" } })
			.mockResolvedValueOnce({ data: projectValidation("/repo/cloned") });

		renderChooseFlow({ onCreateProject });
		await openSource(user, "Clone a repo");
		fireEvent.click(await screen.findByText("Continue clone"));
		await user.click(await screen.findByRole("button", { name: "Submit agents" }));
		expect(onCreateProject).toHaveBeenCalledWith(expect.objectContaining({
			path: "/repo/cloned",
			clonePreparationId: "prep-cloned",
		}));
		expect(useUiStore.getState().projectCreationPending).toBe(true);
		expect(screen.queryByRole("dialog", { name: "Creating the project" })).not.toBeInTheDocument();

		expect(screen.queryByRole("button", { name: "Cancel" })).not.toBeInTheDocument();
		fireEvent.keyDown(document, { key: "Escape" });
		expect(useUiStore.getState().projectCreationPending).toBe(true);
		expect(screen.queryByTestId("agent-sheet")).not.toBeInTheDocument();

		await act(async () => finishCreate());
		await waitFor(() => expect(useUiStore.getState().projectCreationPending).toBe(false));
		expect(screen.queryByTestId("agent-sheet")).not.toBeInTheDocument();
	});

});

describe("CreateProjectFlow project import validation", () => {
	it("opens a registered project before validation or agent selection", async () => {
		const user = userEvent.setup();
		const onOpenExistingProject = vi.fn();
		bridgeMocks.chooseDirectory.mockResolvedValue("/repo/existing/");

		render(
			<CreateProjectFlow
				mode="choose"
				{...noop}
				existingProjectPaths={["/repo/existing"]}
				onOpenExistingProject={onOpenExistingProject}
			>
				{({ choosePath }) => <button onClick={choosePath}>New project</button>}
			</CreateProjectFlow>,
		);

		await openSource(user, "Open a local folder");

		await waitFor(() => expect(onOpenExistingProject).toHaveBeenCalledWith("/repo/existing"));
		expect(apiMocks.POST).not.toHaveBeenCalled();
		expect(screen.queryByTestId("agent-sheet")).not.toBeInTheDocument();
		expect(useUiStore.getState().globalToasts).toHaveLength(1);
		expect(useUiStore.getState().globalToast).toMatchObject({
			title: "Project already added",
			body: "Opened the registered project for this folder.",
		});
	});
});
