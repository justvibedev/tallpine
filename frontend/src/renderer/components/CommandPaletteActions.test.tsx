import { choosePathMock, createProjectFlowMock, ctx, getMock, navigateMock, openExternalMock, paletteInput, postMock, pressEscape, renderPalette, restoreMock, spawnMock, workspaceListeners, writeTextMock } from "./CommandPalette.test.setup";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, describe, expect, it } from "vitest";
import { STANDALONE_WORKSPACE_ID } from "../types/workspace";
import { useUiStore } from "../stores/ui-store";
import { CommandPalette } from "./CommandPalette";

describe("CommandPalette actions", () => {
	it("shows disabled New task reason, skips it for selection, and ignores clicks", async () => {
		ctx.params = {};
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		await screen.findByPlaceholderText(/search projects/i);
		expect(screen.getByText("No current project")).toBeInTheDocument();
		await waitFor(() => {
			const selected = document.querySelector('[cmdk-item][data-selected="true"]');
			expect(selected?.textContent).not.toContain("No current project");
			expect(selected?.getAttribute("aria-disabled")).not.toBe("true");
		});
		fireEvent.click(screen.getByText("New task"));
		expect(navigateMock).not.toHaveBeenCalled();
		expect(spawnMock).not.toHaveBeenCalled();
	});

	it("does not spawn Open orchestrator while the project is restarting", async () => {
		ctx.params = { projectId: "proj-1" };
		act(() => useUiStore.setState({ restartingProjectIds: new Set(["proj-1"]) }));
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		await screen.findByPlaceholderText(/search projects/i);
		fireEvent.click(screen.getByText("Open orchestrator"));
		expect(spawnMock).not.toHaveBeenCalled();
		expect(navigateMock).not.toHaveBeenCalled();
	});

	it("opens project settings instead of spawning when no orchestrator agent is configured", async () => {
		ctx.params = { projectId: "proj-2" };
		ctx.workspaces[1].orchestratorAgent = undefined;
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		await screen.findByPlaceholderText(/search projects/i);
		fireEvent.click(screen.getByText("Open orchestrator"));

		expect(useUiStore.getState().settingsModal).toEqual({ scope: "project", projectId: "proj-2" });
		expect(navigateMock).not.toHaveBeenCalled();
		expect(spawnMock).not.toHaveBeenCalled();
		await waitFor(() => expect(paletteInput()).toBeNull());
	});

	it("navigates and closes when selecting a project", async () => {
		ctx.params = {};
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		await screen.findByPlaceholderText(/search projects/i);
		fireEvent.click(screen.getByText("lib"));
		expect(navigateMock).toHaveBeenCalledWith({ to: "/projects/$projectId", params: { projectId: "proj-2" } });
		await waitFor(() => expect(paletteInput()).toBeNull());
	});

	it("re-highlights the first result after the query changes", async () => {
		ctx.params = { projectId: "proj-1" };
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		const input = await screen.findByPlaceholderText(/search projects/i);
		fireEvent.change(input, { target: { value: "ship" } });
		await waitFor(() => {
			const selected = document.querySelector('[cmdk-item][data-selected="true"]');
			expect(selected?.textContent).toContain("ship banner");
		});
		fireEvent.change(input, { target: { value: "fix" } });
		await waitFor(() => {
			const selected = document.querySelector('[cmdk-item][data-selected="true"]');
			expect(selected?.textContent).toContain("fix flake");
		});
	});

	it("spawns only once when Open orchestrator is selected twice (in-flight guard)", async () => {
		ctx.params = { projectId: "proj-2" };
		spawnMock.mockReturnValueOnce(new Promise<string>(() => {}));
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		await screen.findByPlaceholderText(/search projects/i);
		const item = screen.getByText("Open orchestrator");
		fireEvent.click(item);
		fireEvent.click(item);
		expect(spawnMock).toHaveBeenCalledTimes(1);
	});

	it("keeps the palette open and shows an error when spawning an orchestrator fails", async () => {
		ctx.params = { projectId: "proj-2" };
		spawnMock.mockRejectedValueOnce(new Error("daemon down"));
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		await screen.findByPlaceholderText(/search projects/i);
		fireEvent.click(screen.getByText("Open orchestrator"));
		expect(await screen.findByRole("alert")).toHaveTextContent("daemon down");
		expect(spawnMock).toHaveBeenCalledWith("proj-2", "command_palette");
		expect(useUiStore.getState().isCommandPaletteOpen).toBe(true);
	});

	it("navigates home from search and closes", async () => {
		ctx.params = { projectId: "proj-1" };
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		const input = await screen.findByPlaceholderText(/search projects/i);
		fireEvent.change(input, { target: { value: "home" } });
		fireEvent.keyDown(input, { key: "Enter" });
		expect(navigateMock).toHaveBeenCalledWith({ to: "/" });
		await waitFor(() => expect(paletteInput()).toBeNull());
	});

	it("toggles the theme and closes", async () => {
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		const input = await screen.findByPlaceholderText(/search projects/i);
		fireEvent.change(input, { target: { value: "toggle theme" } });
		fireEvent.keyDown(input, { key: "Enter" });
		expect(useUiStore.getState().resolvedTheme).toBe("light");
		expect(input).toHaveValue("toggle theme");
		await waitFor(() => expect(paletteInput()).toBeNull());
	});

	it("opens the new-project path picker and closes the palette", async () => {
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		await screen.findByPlaceholderText(/search projects/i);
		fireEvent.click(screen.getByText("New project"));
		await waitFor(() => expect(choosePathMock).toHaveBeenCalledTimes(1));
		await waitFor(() => expect(paletteInput()).toBeNull());
	});

	it("offers standalone agent creation from the new-project picker", async () => {
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		await screen.findByPlaceholderText(/search projects/i);
		fireEvent.click(screen.getByText("New project"));
		await waitFor(() => expect(createProjectFlowMock.props?.onCreateStandaloneAgent).toBeTypeOf("function"));

		act(() => createProjectFlowMock.props?.onCreateStandaloneAgent?.());
		expect(useUiStore.getState().newTaskRequest?.projectId).toBe(STANDALONE_WORKSPACE_ID);
	});

	it("opens an already registered project selected by the import flow", async () => {
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		await screen.findByPlaceholderText(/search projects/i);
		fireEvent.click(screen.getByText("New project"));
		await waitFor(() => expect(createProjectFlowMock.props).not.toBeNull());

		expect(createProjectFlowMock.props?.existingProjectPaths).toEqual(["/repos/app", "/repos/lib"]);
		await act(async () => createProjectFlowMock.props?.onOpenExistingProject?.("/repos/lib"));

		expect(useUiStore.getState().isCommandPaletteOpen).toBe(false);
		expect(navigateMock).toHaveBeenCalledWith({
			to: "/projects/$projectId",
			params: { projectId: "proj-2" },
		});
	});
});

describe("CommandPalette PR and review actions", () => {
	const openPr = {
		url: "https://github.com/o/r/pull/7",
		number: 7,
		state: "open" as const,
		ci: "passing",
		review: "pending",
		mergeability: "clean",
		reviewComments: false,
		updatedAt: "2026-06-10T00:00:00Z",
	};

	const reviewState = (status: string) => ({
		prNumber: 7,
		prUrl: openPr.url,
		status,
		targetSha: "sha",
		title: "PR 7",
	});

	const mockReviews = (reviews: unknown[]) => {
		getMock.mockImplementation(async (path: string) => {
			if (path === "/api/v1/sessions/{sessionId}/reviews") {
				return { data: { reviewerHandleId: "", reviews } };
			}
			return { data: undefined };
		});
	};

	beforeEach(() => {
		ctx.workspaces[0].sessions[0].prs = [openPr];
		mockReviews([]);
		postMock.mockResolvedValue({ data: { reviewerHandleId: "", reviews: [] } });
	});

	async function openPaletteWithQuery(value: string) {
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		const input = await screen.findByPlaceholderText(/search projects/i);
		fireEvent.change(input, { target: { value } });
		return input;
	}

	it("opens the PR URL externally and closes", async () => {
		await openPaletteWithQuery("open pr");
		fireEvent.click(await screen.findByText("Open PR #7"));
		await waitFor(() => expect(openExternalMock).toHaveBeenCalledWith("https://github.com/o/r/pull/7"));
		await waitFor(() => expect(paletteInput()).toBeNull());
	});

	it("copies the PR URL to the clipboard and closes", async () => {
		await openPaletteWithQuery("copy pr");
		fireEvent.click(await screen.findByText("Copy PR URL #7"));
		await waitFor(() => expect(writeTextMock).toHaveBeenCalledWith("https://github.com/o/r/pull/7"));
		await waitFor(() => expect(paletteInput()).toBeNull());
	});

	it("triggers a review for the PR's session and closes", async () => {
		mockReviews([reviewState("needs_review")]);
		await openPaletteWithQuery("review");
		fireEvent.click(await screen.findByText("Review latest commit #7"));
		await waitFor(() =>
			expect(postMock).toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/reviews/trigger", {
				params: { path: { sessionId: "w-merge" } },
			}),
		);
		await waitFor(() => expect(paletteInput()).toBeNull());
	});

	it("does not post when the review item is not eligible to run", async () => {
		await openPaletteWithQuery("review");
		expect(await screen.findByText("Not eligible for review")).toBeInTheDocument();
		fireEvent.click(screen.getByText("Run review #7"));
		expect(postMock).not.toHaveBeenCalled();
	});

	it("shows Not eligible for review once the session review state loads", async () => {
		await openPaletteWithQuery("review");
		expect(await screen.findByText("Not eligible for review")).toBeInTheDocument();
		fireEvent.click(screen.getByText("Run review #7"));
		expect(postMock).not.toHaveBeenCalled();
	});

	it("disables the review action with Review already running once the session review state loads", async () => {
		mockReviews([reviewState("running")]);
		await openPaletteWithQuery("review");
		expect(await screen.findByText("Review already running")).toBeInTheDocument();
		fireEvent.click(screen.getByText("Reviewing... #7"));
		expect(postMock).not.toHaveBeenCalled();
		expect(useUiStore.getState().isCommandPaletteOpen).toBe(true);
	});

	it("hides the review action until the session's review state loads, then keeps it stable for the rest of the open", async () => {
		let resolveReviews: (value: { data: { reviewerHandleId: string; reviews: unknown[] } }) => void = () => {};
		getMock.mockImplementation(async (path: string) => {
			if (path === "/api/v1/sessions/{sessionId}/reviews") {
				return new Promise((resolve) => {
					resolveReviews = resolve;
				});
			}
			return { data: undefined };
		});
		await openPaletteWithQuery("#7");
		// Open PR / Copy PR URL don't depend on review state; the mutating
		// review action must not render until we actually know it's safe.
		expect(await screen.findByText("Open PR #7")).toBeInTheDocument();
		expect(screen.queryByText(/run review|re-run review|reviewing/i)).toBeNull();
		await waitFor(() =>
			expect(getMock).toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/reviews", {
				params: { path: { sessionId: "w-merge" } },
			}),
		);
		await act(async () => {
			resolveReviews({ data: { reviewerHandleId: "", reviews: [reviewState("running")] } });
		});
		expect(await screen.findByText("Review already running")).toBeInTheDocument();
		// A later poll reflecting a finished review must not retitle the row —
		// this session is frozen for the remainder of this open.
		mockReviews([reviewState("up_to_date")]);
		await act(async () => {
			await Promise.resolve();
		});
		expect(screen.getByText("Reviewing... #7")).toBeInTheDocument();
		expect(screen.queryByText("Re-run review #7")).toBeNull();
	});

	it("does not expose Run review from stale cached data while a background refetch is settling", async () => {
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		queryClient.setQueryData(
			["session-reviews", "w-merge"],
			{ reviewerHandleId: "", reviews: [reviewState("needs_review")] },
			// Force this cached value to look well past the palette's 60s
			// staleTime so opening the palette triggers a background refetch
			// while still returning this (now-outdated) data synchronously.
			{ updatedAt: Date.now() - 120_000 },
		);

		let resolveReviews: (value: { data: { reviewerHandleId: string; reviews: unknown[] } }) => void = () => {};
		getMock.mockImplementation(async (path: string) => {
			if (path === "/api/v1/sessions/{sessionId}/reviews") {
				return new Promise((resolve) => {
					resolveReviews = resolve;
				});
			}
			return { data: undefined };
		});

		render(
			<QueryClientProvider client={queryClient}>
				<CommandPalette />
			</QueryClientProvider>,
		);
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		const input = await screen.findByPlaceholderText(/search projects/i);
		fireEvent.change(input, { target: { value: "#7" } });

		// The stale cached "needs_review" data must not surface as an enabled
		// Run review action while the background refetch is still settling.
		expect(await screen.findByText("Open PR #7")).toBeInTheDocument();
		expect(screen.queryByText(/run review|re-run review/i)).toBeNull();
		await waitFor(() =>
			expect(getMock).toHaveBeenCalledWith("/api/v1/sessions/{sessionId}/reviews", {
				params: { path: { sessionId: "w-merge" } },
			}),
		);

		await act(async () => {
			resolveReviews({ data: { reviewerHandleId: "", reviews: [reviewState("running")] } });
		});

		// Once the refetch settles with the true state, the row must reflect it.
		expect(await screen.findByText("Review already running")).toBeInTheDocument();
		fireEvent.click(screen.getByText("Reviewing... #7"));
		expect(postMock).not.toHaveBeenCalled();
	});

	it("does not expose Run review from stale cached data when a background refetch fails", async () => {
		const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
		queryClient.setQueryData(
			["session-reviews", "w-merge"],
			{ reviewerHandleId: "", reviews: [reviewState("needs_review")] },
			// Force this cached value to look well past the palette's 60s
			// staleTime so opening the palette triggers a background refetch
			// while still returning this (now-outdated) data synchronously.
			{ updatedAt: Date.now() - 120_000 },
		);
		let rejectReviews: (error: Error) => void = () => {};
		getMock.mockImplementation(async (path: string) => {
			if (path === "/api/v1/sessions/{sessionId}/reviews") {
				return new Promise((_resolve, reject) => {
					rejectReviews = reject;
				});
			}
			return { data: undefined };
		});
		render(
			<QueryClientProvider client={queryClient}>
				<CommandPalette />
			</QueryClientProvider>,
		);
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		const input = await screen.findByPlaceholderText(/search projects/i);
		fireEvent.change(input, { target: { value: "#7" } });
		expect(await screen.findByText("Open PR #7")).toBeInTheDocument();
		expect(screen.queryByText(/run review|re-run review/i)).toBeNull();
		await act(async () => {
			rejectReviews(new Error("network error"));
		});
		// TanStack Query keeps the stale cached data and flips isFetching back
		// to false on a failed refetch — the stale "needs_review" value must
		// still not be treated as resolved, so the row must stay hidden rather
		// than reappearing as an enabled Run review.
		await waitFor(() => expect(getMock).toHaveBeenCalled());
		expect(screen.queryByText(/run review|re-run review/i)).toBeNull();
	});
});

describe("CommandPalette back navigation", () => {
	async function drillIntoTest() {
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		const input = await screen.findByPlaceholderText(/search projects/i);
		fireEvent.change(input, { target: { value: "archived" } });
		await waitFor(() => {
			const selected = document.querySelector('[cmdk-item][data-selected="true"]');
			expect(selected?.textContent).toContain("archived cleanup");
		});
		fireEvent.keyDown(input, { key: "Enter" });
		return screen.findByPlaceholderText(/search actions/i);
	}

	it("pops to root on Backspace at an empty query", async () => {
		ctx.params = {};
		const actionsInput = await drillIntoTest();
		fireEvent.keyDown(actionsInput, { key: "Backspace" });
		expect(await screen.findByPlaceholderText(/search projects/i)).toBeInTheDocument();
	});

	it("blocks a duplicate resume while one is in flight", async () => {
		restoreMock.mockReturnValueOnce(new Promise<never>(() => {}));
		ctx.params = {};
		await drillIntoTest();
		fireEvent.click(screen.getByText("Resume agent"));
		expect(restoreMock).toHaveBeenCalledTimes(1);
		fireEvent.click(screen.getByText("Resume agent"));
		expect(restoreMock).toHaveBeenCalledTimes(1);
	});

	it("still dismisses while a command hangs, and drops the late result", async () => {
		let reject: (err: Error) => void = () => undefined;
		restoreMock.mockReturnValueOnce(new Promise<never>((_resolve, r) => (reject = r)));
		ctx.params = {};
		await drillIntoTest();
		fireEvent.click(screen.getByText("Resume agent"));

		pressEscape();
		expect(await screen.findByPlaceholderText(/search projects/i)).toBeInTheDocument();

		await act(async () => {
			reject(new Error("daemon went away"));
			await Promise.resolve();
		});
		expect(screen.queryByRole("alert")).toBeNull();
	});

	it("lets an IME consume Escape instead of popping the view", async () => {
		ctx.params = {};
		await drillIntoTest();
		const composing = new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true });
		Object.defineProperty(composing, "isComposing", { value: true });
		act(() => {
			document.body.dispatchEvent(composing);
		});
		expect(screen.getByPlaceholderText(/search actions/i)).toBeInTheDocument();
		pressEscape();
		expect(await screen.findByPlaceholderText(/search projects/i)).toBeInTheDocument();
	});

	it("auto-pops to root when the scoped session disappears", async () => {
		ctx.params = {};
		const original = ctx.workspaces;
		try {
			renderPalette();
			act(() => useUiStore.getState().setCommandPaletteOpen(true));
			const input = await screen.findByPlaceholderText(/search projects/i);
			fireEvent.change(input, { target: { value: "archived" } });
			await waitFor(() => {
				const selected = document.querySelector('[cmdk-item][data-selected="true"]');
				expect(selected?.textContent).toContain("archived cleanup");
			});
			fireEvent.keyDown(input, { key: "Enter" });
			await screen.findByPlaceholderText(/search actions/i);

			ctx.workspaces = original.map((w) => ({ ...w, sessions: w.sessions.filter((s) => s.id !== "w-archived") }));
			act(() => workspaceListeners.forEach((listener) => listener()));
			expect(await screen.findByPlaceholderText(/search projects/i)).toBeInTheDocument();
			expect(await screen.findByRole("alert")).toHaveTextContent(/no longer available/i);
		} finally {
			ctx.workspaces = original;
		}
	});
});
