import "./SidebarSessions.test.setup";
import { dragEnds, mockParams, workspace, session, renderSidebar, fireDrag } from "./Sidebar.test.setup";
import {
	act,
	fireEvent,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { SIDEBAR_DEFAULT_WIDTH, SIDEBAR_MIN_WIDTH } from "./Sidebar";
import { STANDALONE_PROJECT_KIND, STANDALONE_WORKSPACE_ID, type WorkspaceSummary } from "../types/workspace";

describe("Sidebar", () => {
	it("caps the project list at 10 until Show more is clicked", async () => {
		const user = userEvent.setup();
		const manyProjects = Array.from({ length: 14 }, (_, index) => ({
			...workspace,
			id: `proj-${index + 1}`,
			name: `Project ${index + 1}`,
			path: `/repo/project-${index + 1}`,
		}));
		renderSidebar({ workspaces: manyProjects });

		expect(screen.getByText("Project 10")).toBeInTheDocument();
		expect(screen.queryByText("Project 11")).not.toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Show 4 more projects" })).toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Show 4 more projects" }));

		expect(screen.getByText("Project 11")).toBeInTheDocument();
		expect(screen.getByText("Project 14")).toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Show fewer projects" })).toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Show fewer projects" }));

		expect(screen.queryByText("Project 11")).not.toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Show 4 more projects" })).toBeInTheDocument();
	});

	it("keeps the active project row at the top of the scroller", () => {
		mockParams.projectId = "proj-1";
		const other: WorkspaceSummary = {
			...workspace,
			id: "proj-2",
			name: "Project Two",
			path: "/repo/project-two",
		};

		renderSidebar({ workspaces: [workspace, other] });

		const activeRow = document.querySelector('[data-project-drag-row][data-project-id="proj-1"]');
		expect(activeRow).toHaveClass("sticky", "top-0", "z-20", "bg-sidebar");
	});

	it("caps each project's agent list at 6 until its Show more is clicked", async () => {
		const user = userEvent.setup();
		renderSidebar({
			workspaces: [
				{
					...workspace,
					sessions: Array.from({ length: 9 }, (_, index) => ({
						...session,
						id: `proj-1-${index + 1}`,
						title: `Agent ${index + 1}`,
						// Descending so sortedWorkerSessions keeps the fixture order.
						updatedAt: `2026-06-${30 - index}T00:00:00Z`,
					})),
				},
			],
		});

		const list = screen.getByTestId("session-list-proj-1");
		expect(within(list).getByText("Agent 6")).toBeInTheDocument();
		expect(screen.queryByText("Agent 7")).not.toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Show 3 more agents" }));

		expect(screen.getByText("Agent 7")).toBeInTheDocument();
		expect(screen.getByText("Agent 9")).toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Show fewer agents" }));

		expect(screen.queryByText("Agent 7")).not.toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Show 3 more agents" })).toBeInTheDocument();
	});

	it("lifts a project's agent cap when the open session sits past it", () => {
		mockParams.projectId = "proj-1";
		mockParams.sessionId = "proj-1-8";
		renderSidebar({
			workspaces: [
				{
					...workspace,
					sessions: Array.from({ length: 9 }, (_, index) => ({
						...session,
						id: `proj-1-${index + 1}`,
						title: `Agent ${index + 1}`,
						updatedAt: `2026-06-${30 - index}T00:00:00Z`,
					})),
				},
			],
		});

		expect(screen.getByText("Agent 8")).toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Show fewer agents" })).toBeInTheDocument();
	});

	it("keeps Scratchpad mounted, bounded and un-clipped by a long Projects list", () => {
		const manyProjects = Array.from({ length: 14 }, (_, index) => ({
			...workspace,
			id: `proj-${index + 1}`,
			name: `Project ${index + 1}`,
			path: `/repo/project-${index + 1}`,
		}));
		renderSidebar({
			workspaces: [
				...manyProjects,
				{
					id: STANDALONE_WORKSPACE_ID,
					name: "Scratchpad",
					kind: STANDALONE_PROJECT_KIND,
					path: "",
					sessions: [{ ...session, id: "adhoc-1", title: "adhoc one", workspaceId: STANDALONE_WORKSPACE_ID, workspaceName: "Scratchpad" }],
				},
			],
		});

		const section = document.querySelector<HTMLElement>("[data-scratchpad-section]")!;
		expect(section).toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Scratchpad" })).toBeVisible();
		expect(section).toContainElement(screen.getByText("adhoc one"));
		// Both sections sit in auto-sized grid rows: each takes its content height,
		// spare space goes to whichever needs it, and a tie splits the column evenly.
		expect(section).not.toHaveClass("shrink-0");
		expect(section.style.maxHeight).toBe("");
		const projects = screen.getByTestId("sidebar-projects-scroller");
		expect(projects).toHaveClass("min-h-0", "flex-1", "overflow-y-auto");
		expect(projects.style.maxHeight).toBe("");
		expect(section.parentElement).toHaveClass("grid", "min-h-0", "auto-rows-[minmax(0,auto)]");
		expect(section.parentElement?.style.getPropertyValue("--sidebar-scratchpad-reserved-height")).toBe("");
	});

	it("fits the project list to content up to the full available height", async () => {
		const user = userEvent.setup();
		const manyProjects = Array.from({ length: 14 }, (_, index) => ({
			...workspace,
			id: `proj-${index + 1}`,
			name: `Project ${index + 1}`,
			path: `/repo/project-${index + 1}`,
		}));
		renderSidebar({ workspaces: manyProjects });

		const scroller = screen.getByTestId("sidebar-projects-scroller");
		expect(scroller).toHaveClass("overflow-y-auto");
		expect(scroller).toContainElement(screen.getByText("Project 1"));
		expect(scroller.style.height).toBe("");
		// Height comes from flex layout, not a measured CSS variable.
		expect(scroller.style.maxHeight).toBe("");
		expect(scroller).toHaveClass("min-h-0", "flex-1");

		// Show more stays directly beneath the project list and reveals the remainder.
		const showMore = screen.getByRole("button", { name: "Show 4 more projects" });
		expect(showMore.parentElement).toBe(scroller.parentElement?.parentElement);
		await user.click(showMore);
		expect(scroller.style.maxHeight).toBe("");
		expect(scroller).toHaveClass("overflow-y-auto");
	});

	it("collapses the project list from the Projects header", async () => {
		const user = userEvent.setup();
		renderSidebar();

		await user.click(screen.getByRole("button", { name: "Projects" }));
		expect(screen.getByRole("button", { name: "Projects" })).toHaveAttribute("aria-expanded", "false");
		expect(screen.queryByTestId("sidebar-projects-scroller")).not.toBeInTheDocument();
		expect(screen.queryByText("Project One")).not.toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Projects" }));
		expect(screen.getByRole("button", { name: "Projects" })).toHaveAttribute("aria-expanded", "true");
		expect(screen.getByText("Project One")).toBeInTheDocument();
		expect(screen.getByTestId("sidebar-projects-scroller")).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: /Show (more|fewer) projects/ })).not.toBeInTheDocument();
	});

	it("keeps the project list capped behind Show more while the sidebar is toggled off", () => {
		const manyProjects = Array.from({ length: 14 }, (_, index) => ({
			...workspace,
			id: `proj-${index + 1}`,
			name: `Project ${index + 1}`,
			path: `/repo/project-${index + 1}`,
		}));
		renderSidebar({ workspaces: manyProjects, initialOpen: false });

		// The sidebar slides away (offcanvas); it has no icon rail, so its lists
		// must not lift their caps just because it is collapsed.
		expect(screen.queryByText("Project 11")).not.toBeInTheDocument();
		expect(screen.getByRole("button", { hidden: true, name: /more projects/ })).toBeInTheDocument();
	});

	it("does not reopen a closed Projects section when the sidebar is toggled off and on", async () => {
		const user = userEvent.setup();
		renderSidebar();

		await user.click(screen.getByRole("button", { name: "Projects" }));
		expect(screen.getByRole("button", { name: "Projects" })).toHaveAttribute("aria-expanded", "false");
		await waitFor(() => expect(screen.queryByText(workspace.name)).not.toBeInTheDocument());

		await user.click(screen.getByRole("button", { name: "Toggle sessions panel" }));
		// While the sidebar is off, the closed section must not be forced open.
		expect(screen.queryByText(workspace.name)).not.toBeInTheDocument();
		await user.click(screen.getAllByRole("button", { hidden: true, name: "Expand sidebar" })[0]);

		expect(screen.getByRole("button", { name: "Projects" })).toHaveAttribute("aria-expanded", "false");
		expect(screen.queryByText(workspace.name)).not.toBeInTheDocument();
	});

	it("clamps width at minimum when dragged past the resize floor (no auto-collapse)", async () => {
		renderSidebar();

		const resizeHandle = screen.getByTestId("resize-handle");
		expect(resizeHandle).toBeInTheDocument();
		expect(document.querySelector('[data-slot="sidebar"][data-state="expanded"]')).toBeInTheDocument();
		expect(document.documentElement.style.getPropertyValue("--tallpine-sidebar-w")).toBe("");

		fireEvent.pointerDown(resizeHandle, { clientX: SIDEBAR_DEFAULT_WIDTH });
		// Drag well past minimum — sidebar should stay expanded and clamp at min.
		fireEvent.pointerMove(window, { clientX: SIDEBAR_MIN_WIDTH - 50 });
		fireEvent.pointerUp(window);

		// Sidebar stays expanded; dragging no longer collapses it.
		expect(document.querySelector('[data-slot="sidebar"][data-state="expanded"]')).toBeInTheDocument();
		expect(
			document
				.querySelector<HTMLElement>('[data-slot="sidebar-gap"]')
				?.style.getPropertyValue("--tallpine-sidebar-w"),
		).toBe(`${SIDEBAR_MIN_WIDTH}px`);
	});

	it("persists the latest clamped width on pointer-up before the queued frame", () => {
		renderSidebar();
		const resizeHandle = screen.getByTestId("resize-handle");
		const gap = document.querySelector<HTMLElement>('[data-slot="sidebar-gap"]')!;
		const initialWidth = gap.style.getPropertyValue("--tallpine-sidebar-w");
		fireEvent.pointerDown(resizeHandle, { clientX: SIDEBAR_DEFAULT_WIDTH });
		fireEvent.pointerMove(window, { clientX: SIDEBAR_MIN_WIDTH + 5 });
		expect(gap.style.getPropertyValue("--tallpine-sidebar-w")).toBe(initialWidth);
		fireEvent.pointerUp(window);
		expect(gap.style.getPropertyValue("--tallpine-sidebar-w")).toBe(`${SIDEBAR_MIN_WIDTH + 5}px`);
		expect(window.localStorage.getItem("ao-sidebar-w")).toBe(String(SIDEBAR_MIN_WIDTH + 5));
	});

	it("never drops the floor below SIDEBAR_MIN_WIDTH", () => {
		renderSidebar();
		const gap = document.querySelector<HTMLElement>('[data-slot="sidebar-gap"]')!;
		fireEvent.pointerDown(screen.getByTestId("resize-handle"), { clientX: SIDEBAR_DEFAULT_WIDTH });
		fireEvent.pointerMove(window, { clientX: 0 });
		fireEvent.pointerUp(window);
		expect(gap.style.getPropertyValue("--tallpine-sidebar-w")).toBe(`${SIDEBAR_MIN_WIDTH}px`);
	});

	it("commits a project drop", () => {
		renderSidebar({
			workspaces: [
				{ ...workspace, id: "alpha", name: "Alpha" },
				{ ...workspace, id: "bravo", name: "Bravo" },
			],
		});

		const bravoRow = document.querySelector('[data-project-drag-row][data-project-id="bravo"]')!;
		const alphaTarget = document.querySelector('li[data-project-drop-target][data-project-id="alpha"]')!;
		fireDrag("dragStart", bravoRow, {});
		// jsdom rows measure as zero-height, so clientY 0 lands in the top half — drop before Alpha.
		fireDrag("dragOver", alphaTarget, { clientY: 0 });
		fireDrag("drop", alphaTarget, {});

		expect(Array.from(document.querySelectorAll("[data-project-label]"), (node) => node.textContent)).toEqual(["Bravo", "Alpha"]);
		expect(JSON.parse(window.localStorage.getItem("ao.sidebar.project-order") ?? "null")).toEqual(["bravo", "alpha"]);
	});

	it("keeps the ad hoc group out of the project list and its drag ordering", () => {
		renderSidebar({
			workspaces: [
				{ ...workspace, id: "alpha", name: "Alpha" },
				{ ...workspace, id: "bravo", name: "Bravo" },
				{
					id: STANDALONE_WORKSPACE_ID,
					name: "Scratchpad",
					kind: STANDALONE_PROJECT_KIND,
					path: "",
					sessions: [],
				},
			],
		});
		const labels = () => Array.from(document.querySelectorAll("[data-project-label]"), (node) => node.textContent);

		// The ad hoc group is its own section, never a row in the project list.
		expect(labels()).toEqual(["Alpha", "Bravo"]);
		expect(document.querySelector(`li[data-project-id="${STANDALONE_WORKSPACE_ID}"]`)).toBeNull();
		expect(screen.getByRole("button", { name: "Scratchpad" })).toBeInTheDocument();

		const bravoRow = document.querySelector('[data-project-drag-row][data-project-id="bravo"]')!;
		const alphaTarget = document.querySelector('li[data-project-drop-target][data-project-id="alpha"]')!;
		fireDrag("dragStart", bravoRow, {});
		// jsdom rows measure as zero-height, so clientY 0 lands in the top half — drop before Alpha.
		fireDrag("dragOver", alphaTarget, { clientY: 0 });
		fireDrag("drop", alphaTarget, {});
		expect(labels()).toEqual(["Bravo", "Alpha"]);
	});

	it("commits a session drop within its project", () => {
		renderSidebar({
			workspaces: [{
				...workspace,
				sessions: [
					{ ...session, id: "first", title: "First", updatedAt: "2026-06-30T01:00:00Z" },
					{ ...session, id: "second", title: "Second", updatedAt: "2026-06-30T00:00:00Z" },
				],
			}],
		});

		act(() => dragEnds.get("sidebar-sessions-proj-1")?.({ active: { id: "second" }, over: { id: "first" } }));

		expect(Array.from(document.querySelectorAll('[data-testid="session-list-proj-1"] button[aria-label^="Open "]'), (node) => node.getAttribute("aria-label"))).toEqual([
			"Open Second",
			"Open First",
		]);
	});

	it.each(["light", "dark"] as const)("uses a visible project drop indicator in the %s theme", (theme) => {
		document.documentElement.classList.toggle("dark", theme === "dark");
		try {
			renderSidebar({
				workspaces: [
					{ ...workspace, id: "alpha", name: "Alpha" },
					{ ...workspace, id: "bravo", name: "Bravo" },
				],
			});

			const bravoRow = document.querySelector('[data-project-drag-row][data-project-id="bravo"]')!;
			const alphaTarget = document.querySelector('li[data-project-drop-target][data-project-id="alpha"]')!;
			fireDrag("dragStart", bravoRow, {});
			fireDrag("dragOver", alphaTarget, { clientY: 0 });

			const indicator = document.querySelector("[data-project-drop-line]");
			expect(indicator).not.toBeNull();
			expect(indicator).toHaveClass("bg-foreground");
			expect(indicator).not.toHaveClass("bg-white");
		} finally {
			document.documentElement.classList.remove("dark");
		}
	});
});
