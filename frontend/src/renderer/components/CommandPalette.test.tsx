import { createProjectFlowMock, ctx, getMock, navigateMock, paletteInput, postMock, pressEscape, pressKey, renderPalette, restoreMock, workspaceSubscriptionMock } from "./CommandPalette.test.setup";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";
import { useUiStore } from "../stores/ui-store";
import { appShortcutBus } from "../test/app-shortcut-bus";

describe("CommandPalette gating", () => {
	it("does not mount the project-import flow until New project is selected", async () => {
		renderPalette();
		expect(createProjectFlowMock.props).toBeNull();

		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		await screen.findByPlaceholderText(/search projects/i);
		expect(createProjectFlowMock.props).toBeNull();

		fireEvent.click(screen.getByText("New project"));
		await waitFor(() => expect(createProjectFlowMock.props).not.toBeNull());
	});

	it("subscribes to workspace updates only while open", () => {
		renderPalette();
		expect(workspaceSubscriptionMock).toHaveBeenLastCalledWith({ subscribed: false });

		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		expect(workspaceSubscriptionMock).toHaveBeenLastCalledWith({ subscribed: true });
	});

	it("does not re-render while closed when its parent re-renders", () => {
		const { rerenderPalette } = renderPalette();
		const renders = workspaceSubscriptionMock.mock.calls.length;
		// The shell re-renders on every workspace write while agents run.
		rerenderPalette();
		rerenderPalette();
		expect(workspaceSubscriptionMock.mock.calls.length).toBe(renders);
	});

	it("renders nothing and binds no shortcut on a disabled (stable) build", () => {
		ctx.enabled = false;
		renderPalette();
		pressKey({ key: "k", metaKey: true });
		expect(paletteInput()).toBeNull();
		expect(useUiStore.getState().isCommandPaletteOpen).toBe(false);
	});
});

describe("CommandPalette backlog panel command", () => {
	const listed = async (pathname: string, params: typeof ctx.params) => {
		ctx.pathname = pathname;
		ctx.params = params;
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		await screen.findByPlaceholderText(/search projects/i);
		return screen.queryByText("Open backlog") !== null;
	};

	it("is offered on a project board and not on /backlog or a remote host", async () => {
		expect(await listed("/projects/proj-1", { projectId: "proj-1" })).toBe(true);
	});

	it("opens the Backlog page, also from a session", async () => {
		ctx.pathname = "/projects/proj-1/sessions/w-fix";
		ctx.params = { projectId: "proj-1", sessionId: "w-fix" };
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		await screen.findByPlaceholderText(/search projects/i);
		fireEvent.click(screen.getByText("Open backlog"));
		expect(navigateMock).toHaveBeenCalledWith({ to: "/backlog" });
	});

	it.each([
		["the Backlog page", "/backlog", {}],
		["a remote host", "/hosts/host-a/projects/proj-1", { hostId: "host-a", projectId: "proj-1" }],
	])("is not offered on %s", async (_name, pathname, params) => {
		expect(await listed(pathname, params)).toBe(false);
	});
});

describe("CommandPalette workspace file search", () => {
	it("searches the current session and requests the selected file without navigating", async () => {
		ctx.params = { projectId: "proj-1", sessionId: "w-fix" };
		getMock.mockImplementation(async (path: string) => path.includes("/workspace/search")
			? { data: { query: "App", results: [{ path: "src/components/App.tsx", status: "modified", size: 42, binary: false, fileFingerprint: "v1" }], truncated: false } }
			: { data: {} });
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		const input = await screen.findByPlaceholderText(/search projects/i);
		fireEvent.change(input, { target: { value: "App" } });

		const file = await screen.findByText("App.tsx", {}, { timeout: 2_000 });
		fireEvent.click(file);

		expect(useUiStore.getState().workspaceFileOpenRequest).toMatchObject({
			sessionId: "w-fix",
			path: "src/components/App.tsx",
		});
		expect(navigateMock).not.toHaveBeenCalled();
	});

	it("asks for a worktree on a project page before searching", async () => {
		ctx.params = { projectId: "proj-1" };
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		await screen.findByPlaceholderText(/search projects/i);

		fireEvent.click(screen.getByText("Search files…"));
		expect(await screen.findByPlaceholderText("Choose a session")).toBeInTheDocument();
		expect(screen.getByText("ship banner")).toBeInTheDocument();
		expect(screen.getByText("fix flake")).toBeInTheDocument();
		expect(screen.queryByText("orchestrate")).not.toBeInTheDocument();
		expect(getMock).not.toHaveBeenCalledWith(expect.stringContaining("/workspace/search"), expect.anything());

		fireEvent.click(screen.getByText("fix flake"));
		expect(await screen.findByPlaceholderText("Search files in fix flake…")).toBeInTheDocument();
	});

	it("does not call workspace search until two characters settle", async () => {
		ctx.params = { projectId: "proj-1", sessionId: "w-fix" };
		getMock.mockResolvedValue({ data: { query: "", results: [], truncated: false } });
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		const input = await screen.findByPlaceholderText(/search projects/i);
		fireEvent.change(input, { target: { value: "A" } });
		await new Promise((resolve) => window.setTimeout(resolve, 250));
		expect(getMock).not.toHaveBeenCalledWith(expect.stringContaining("/workspace/search"), expect.anything());

		fireEvent.change(input, { target: { value: "Ap" } });
		await waitFor(() => expect(getMock).toHaveBeenCalledWith(
			expect.stringContaining("/workspace/search"),
			expect.objectContaining({ params: expect.objectContaining({ query: { query: "Ap", limit: 20 } }) }),
		));
	});


	it("navigates to the selected connected-host worktree before opening its file", async () => {
		ctx.params = { hostId: "host-a", projectId: "proj-1" };
		ctx.workspaces[0].hostId = "host-a";
		for (const session of ctx.workspaces[0].sessions) session.hostId = "host-a";
		getMock.mockResolvedValue({
			data: { query: "app", results: [{ path: "src/app.ts", status: "modified", size: 5, binary: false, fileFingerprint: "v1" }], truncated: false },
		});
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		await screen.findByPlaceholderText(/search projects/i);
		fireEvent.click(screen.getByText("Search files…"));
		fireEvent.click(await screen.findByText("fix flake"));
		const input = await screen.findByPlaceholderText("Search files in fix flake…");
		fireEvent.change(input, { target: { value: "app" } });
		fireEvent.click(await screen.findByText("app.ts", {}, { timeout: 2_000 }));

		expect(navigateMock).toHaveBeenCalledWith({
			to: "/host/$hostId/project/$projectId/session/$sessionId",
			params: { hostId: "host-a", projectId: "proj-1", sessionId: "w-fix" },
		});
		expect(useUiStore.getState().workspaceFileOpenRequest).toMatchObject({ hostId: "host-a", sessionId: "w-fix", path: "src/app.ts" });
	});
});

// Chords are matched in the main process (see main/app-shortcuts.ts and its
// tests, which also cover the Windows/Linux terminal yield); the palette only
// reacts to the resulting command.
describe("CommandPalette shortcuts", () => {
	it("opens on the palette command and toggles closed on a second one", async () => {
		renderPalette();
		act(() => appShortcutBus.emit({ id: "command-palette" }));
		expect(await screen.findByPlaceholderText(/search projects/i)).toBeInTheDocument();
		act(() => appShortcutBus.emit({ id: "command-palette" }));
		await waitFor(() => expect(paletteInput()).toBeNull());
	});

	it("quick-opens file search for the session on screen and toggles closed on a second press", async () => {
		ctx.params = { projectId: "proj-1", sessionId: "w-fix" };
		renderPalette();
		act(() => appShortcutBus.emit({ id: "quick-open-file" }));
		expect(await screen.findByPlaceholderText("Search files in fix flake…")).toBeInTheDocument();
		act(() => appShortcutBus.emit({ id: "quick-open-file" }));
		await waitFor(() => expect(paletteInput()).toBeNull());
	});

	it("quick-open falls back to the plain palette when no session is on screen", async () => {
		ctx.params = {};
		renderPalette();
		act(() => appShortcutBus.emit({ id: "quick-open-file" }));
		expect(await screen.findByPlaceholderText(/search projects/i)).toBeInTheDocument();
	});

	it("does not open over an already-open modal", () => {
		renderPalette();
		const modal = document.createElement("div");
		modal.setAttribute("role", "dialog");
		modal.setAttribute("data-state", "open");
		modal.setAttribute("data-fake-modal", "");
		document.body.appendChild(modal);
		act(() => appShortcutBus.emit({ id: "command-palette" }));
		expect(useUiStore.getState().isCommandPaletteOpen).toBe(false);
	});

	it.each([
		{ label: "Cmd", init: { key: "1", metaKey: true } satisfies KeyboardEventInit },
		{ label: "Ctrl", init: { key: "1", ctrlKey: true } satisfies KeyboardEventInit },
	])("swallows $label+digit project-switch while the palette is open", async ({ init }) => {
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		await screen.findByPlaceholderText(/search projects/i);
		expect(pressKey(init).defaultPrevented).toBe(true);
	});

	it("does not swallow Cmd+digit while the palette is closed (project switch still works)", () => {
		renderPalette();
		const event = pressKey({ key: "1", metaKey: true });
		expect(event.defaultPrevented).toBe(false);
	});
});

describe("CommandPalette drill-in + Enter", () => {
	it("opens a session's actions panel, then jumps with a second Enter", async () => {
		ctx.params = {};
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		const input = await screen.findByPlaceholderText(/search projects/i);

		fireEvent.change(input, { target: { value: "ship" } });
		await waitFor(() => {
			const selected = document.querySelector('[cmdk-item][data-selected="true"]');
			expect(selected?.textContent).toContain("ship banner");
		});
		fireEvent.keyDown(input, { key: "Enter" });

		const actionsInput = await screen.findByPlaceholderText(/search actions/i);
		expect(navigateMock).not.toHaveBeenCalled();
		await waitFor(() => {
			const selected = document.querySelector('[cmdk-item][data-selected="true"]');
			expect(selected?.textContent).toContain("Jump to session");
		});
		fireEvent.keyDown(actionsInput, { key: "Enter" });

		expect(navigateMock).toHaveBeenCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-1", sessionId: "w-merge" },
		});
		await waitFor(() => expect(paletteInput()).toBeNull());
	});

	it("opens the highest-scoring match, not the first category", async () => {
		ctx.params = {};
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		const input = await screen.findByPlaceholderText(/search projects/i);

		// "app" is the exact project title but also a keyword hit on the Needs
		// attention rows, which render above Projects by default.
		fireEvent.change(input, { target: { value: "app" } });
		await waitFor(() => {
			const selected = document.querySelector('[cmdk-item][data-selected="true"]');
			expect(selected?.getAttribute("data-value")).toBe("project:proj-1");
		});
		fireEvent.keyDown(input, { key: "Enter" });

		expect(navigateMock).toHaveBeenCalledWith({ to: "/projects/$projectId", params: { projectId: "proj-1" } });
	});

	it("jumps to an archived (terminated) session via search + Enter", async () => {
		ctx.params = {};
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
		expect(screen.getByText("Resume agent")).toBeInTheDocument();
		expect(screen.getByText("Jump to session")).toBeInTheDocument();

		pressEscape();
		expect(await screen.findByPlaceholderText(/search projects/i)).toBeInTheDocument();
	});

	it("finds a terminated session the live list omits by paging the archive in while searching", async () => {
		ctx.params = {};
		const original = ctx.workspaces;
		onTestFinished(() => { ctx.workspaces = original; });
		ctx.workspaces = ctx.workspaces.map((workspace) => ({
			...workspace,
			sessions: workspace.sessions.filter((session) => session.id !== "w-archived"),
		}));
		getMock.mockImplementation(async (path: string, init?: { params?: { query?: Record<string, unknown> } }) =>
			path === "/api/v1/sessions" && init?.params?.query?.active === false
				? { data: { sessions: [{ id: "w-old", projectId: "proj-1", harness: "codex", kind: "worker", status: "terminated", isTerminated: true, displayName: "ancient cleanup", prs: [] }] } }
				: { data: { query: "", results: [], truncated: false } });
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		const input = await screen.findByPlaceholderText(/search projects/i);
		// Nothing is read from the archive until there is text to match.
		expect(getMock).not.toHaveBeenCalledWith("/api/v1/sessions", expect.anything());

		fireEvent.change(input, { target: { value: "ancient" } });
		await waitFor(() => {
			const selected = document.querySelector('[cmdk-item][data-selected="true"]');
			expect(selected?.textContent).toContain("ancient cleanup");
		});
		expect(getMock).toHaveBeenCalledWith("/api/v1/sessions", { params: { query: expect.objectContaining({ active: false, kind: "worker" }) } });
	});

	it("does not offer Resume for a live worker", async () => {
		ctx.params = {};
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		const input = await screen.findByPlaceholderText(/search projects/i);

		fireEvent.change(input, { target: { value: "flake" } });
		await waitFor(() => {
			const selected = document.querySelector('[cmdk-item][data-selected="true"]');
			expect(selected?.textContent).toContain("fix flake");
		});
		fireEvent.keyDown(input, { key: "Enter" });

		await screen.findByPlaceholderText(/search actions/i);
		expect(screen.queryByText("Resume agent")).toBeNull();
		expect(screen.getByText("Copy branch name")).toBeInTheDocument();
	});

	it("dispatches restore when Resume is selected and closes the palette on success", async () => {
		restoreMock.mockResolvedValue({ status: "success" });
		ctx.params = {};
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

		fireEvent.click(screen.getByText("Resume agent"));
		await waitFor(() => expect(restoreMock).toHaveBeenCalledWith("w-archived"));
		await waitFor(() =>
			expect(navigateMock).toHaveBeenCalledWith({
				to: "/projects/$projectId/sessions/$sessionId",
				params: { projectId: "proj-1", sessionId: "w-archived" },
			}),
		);
		await waitFor(() => expect(paletteInput()).toBeNull());
	});

	it("restates a not-resumable refusal instead of echoing the daemon envelope", async () => {
		restoreMock.mockResolvedValue({ status: "not_resumable", message: "SESSION_NOT_RESUMABLE" });
		ctx.params = {};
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

		fireEvent.click(screen.getByText("Resume agent"));
		expect(await screen.findByRole("alert")).toHaveTextContent(/no saved agent session or prompt/i);
		expect(navigateMock).not.toHaveBeenCalled();
	});

	it("surfaces an inline error and stays open when resume is rejected", async () => {
		restoreMock.mockResolvedValue({ status: "error", message: "Session is not restorable" });
		ctx.params = {};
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

		fireEvent.click(screen.getByText("Resume agent"));
		expect(await screen.findByRole("alert")).toHaveTextContent("not restorable");
		expect(useUiStore.getState().isCommandPaletteOpen).toBe(true);
	});
});

describe("CommandPalette inline task composer", () => {
	async function openComposer() {
		ctx.params = { projectId: "proj-1" };
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		await screen.findByPlaceholderText(/search projects/i);
		fireEvent.click(screen.getByText("New task"));
		return screen.findByTestId("task-composer");
	}

	it("opens the composer inline instead of a dialog", async () => {
		await openComposer();
		expect(screen.getByTestId("task-composer")).toHaveTextContent("proj-1");
		expect(screen.queryByTestId("new-task-dialog")).toBeNull();
	});

	it("navigates to the created session and closes on success", async () => {
		await openComposer();
		fireEvent.click(screen.getByText("stub-create"));
		await waitFor(() =>
			expect(navigateMock).toHaveBeenCalledWith({
				to: "/projects/$projectId/sessions/$sessionId",
				params: { projectId: "proj-1", sessionId: "new-session" },
			}),
		);
		await waitFor(() => expect(paletteInput()).toBeNull());
	});

	it("lets a layer opened inside the composer take Escape first", async () => {
		await openComposer();
		fireEvent.click(screen.getByText("stub-dirty"));
		fireEvent.click(screen.getByText("stub-open-layer"));
		expect(await screen.findByText("nested layer")).toBeInTheDocument();

		pressEscape();
		await waitFor(() => expect(screen.queryByText("nested layer")).toBeNull());
		expect(screen.queryByText(/discard this draft/i)).toBeNull();
		expect(screen.getByTestId("task-composer")).toBeInTheDocument();

		pressEscape();
		expect(await screen.findByText(/discard this draft/i)).toBeInTheDocument();
	});

	it("confirms before discarding a dirty draft", async () => {
		await openComposer();
		fireEvent.click(screen.getByText("stub-dirty"));
		pressEscape();
		expect(await screen.findByText(/discard this draft/i)).toBeInTheDocument();
		expect(screen.getByTestId("task-composer")).toBeInTheDocument();
	});

	it("announces the discard prompt as an alert and focuses Keep editing", async () => {
		await openComposer();
		fireEvent.click(screen.getByText("stub-dirty"));
		pressEscape();
		const alert = await screen.findByRole("alert");
		expect(alert).toHaveTextContent(/discard this draft/i);
		const keepEditing = within(alert).getByRole("button", { name: /keep editing/i });
		await waitFor(() => expect(keepEditing).toHaveFocus());

		fireEvent.click(keepEditing);
		await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
		await waitFor(() => expect(screen.getByLabelText("stub-composer-input")).toHaveFocus());
		expect(screen.getByTestId("task-composer")).toBeInTheDocument();
	});

	it("lets Tab and Shift+Tab out of the composer to the dialog's focus trap but keeps other keys from cmdk", async () => {
		const composer = await openComposer();
		const seen: string[] = [];
		const onKeyDown = (event: KeyboardEvent) => seen.push(event.key);
		document.addEventListener("keydown", onKeyDown);
		try {
			const input = within(composer).getByLabelText("stub-composer-input");
			fireEvent.keyDown(input, { key: "Tab" });
			fireEvent.keyDown(input, { key: "Tab", shiftKey: true });
			fireEvent.keyDown(input, { key: "a" });
			fireEvent.keyDown(input, { key: "ArrowDown" });
			expect(seen).toEqual(["Tab", "Tab"]);
		} finally {
			document.removeEventListener("keydown", onKeyDown);
		}
	});

	it("blocks dismissal while a create is in flight, then navigates on completion", async () => {
		await openComposer();
		fireEvent.click(screen.getByText("stub-dirty"));
		fireEvent.click(screen.getByText("stub-submit-start"));
		pressEscape();
		expect(screen.queryByText(/discard this draft/i)).toBeNull();
		expect(screen.getByTestId("task-composer")).toBeInTheDocument();
		expect(navigateMock).not.toHaveBeenCalled();
		fireEvent.click(screen.getByText("stub-create"));
		await waitFor(() =>
			expect(navigateMock).toHaveBeenCalledWith({
				to: "/projects/$projectId/sessions/$sessionId",
				params: { projectId: "proj-1", sessionId: "new-session" },
			}),
		);
	});
});

describe("CommandPalette backlog entries", () => {
	const open = async () => {
		renderPalette();
		act(() => useUiStore.getState().setCommandPaletteOpen(true));
		return await screen.findByPlaceholderText(/search projects/i);
	};
	const addRow = () => screen.findByText(/^Add “.*” to backlog$/);
	const resetBacklogState = () => useUiStore.setState({ backlogCaptureRequest: null, globalToasts: [], globalToast: null });

	it("lists Add to backlog… and opens the capture popover from it", async () => {
		resetBacklogState();
		await open();
		fireEvent.click(await screen.findByText("Add to backlog…"));
		expect(useUiStore.getState().backlogCaptureRequest).toMatchObject({ title: "" });
		expect(useUiStore.getState().isCommandPaletteOpen).toBe(false);
	});

	it("puts Add \"<query>\" to backlog last for any query, and files it under the project in view", async () => {
		resetBacklogState();
		ctx.params = { projectId: "proj-1" };
		postMock.mockImplementation(async (path: string) =>
			path === "/api/v1/projects/{projectId}/backlog" ? { data: { item: { id: "bl-1", ref: "B7", projectId: "proj-1", title: "fix the leak" } } } : { data: {} });
		const input = await open();
		fireEvent.change(input, { target: { value: "fix the leak" } });
		const row = await addRow();
		const rows = screen.getAllByRole("option");
		expect(rows.at(-1)).toContainElement(row);

		fireEvent.click(row);
		await waitFor(() => expect(postMock).toHaveBeenCalledWith("/api/v1/projects/{projectId}/backlog", expect.objectContaining({
			params: { path: { projectId: "proj-1" } },
			body: { title: "fix the leak", open: true },
		})));
		await waitFor(() => expect(useUiStore.getState().globalToasts.map((toast) => toast.title)).toContain("Added B7 · fix the leak"));
		expect(useUiStore.getState().isCommandPaletteOpen).toBe(false);
	});

	it("hands the text to the capture popover when no project is in view", async () => {
		resetBacklogState();
		ctx.params = {};
		const input = await open();
		fireEvent.change(input, { target: { value: "park this" } });
		fireEvent.click(await addRow());
		expect(useUiStore.getState().backlogCaptureRequest).toMatchObject({ title: "park this" });
		expect(postMock).not.toHaveBeenCalledWith("/api/v1/projects/{projectId}/backlog", expect.anything());
	});

	it("has no Add row without a query", async () => {
		await open();
		expect(screen.queryByText(/^Add “.*” to backlog$/)).not.toBeInTheDocument();
	});
});
