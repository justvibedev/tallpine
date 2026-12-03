import "./SidebarProjects.test.setup";
import { navigateMock, workspace, session, renderSidebar } from "./Sidebar.test.setup";
import { fireEvent, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { STANDALONE_PROJECT_KIND, STANDALONE_WORKSPACE_ID } from "../types/workspace";
import { useUiStore } from "../stores/ui-store";

describe("Sidebar", () => {
	it("opens the standalone board from the Scratchpad archived sessions action", () => {
		renderSidebar({
			workspaces: [
				{
					id: STANDALONE_WORKSPACE_ID,
					name: "Scratchpad",
					kind: STANDALONE_PROJECT_KIND,
					path: "",
					sessions: [
						{
							...session,
							id: "adhoc-archived",
							title: "archived",
							workspaceId: STANDALONE_WORKSPACE_ID,
							workspaceName: "Scratchpad",
							isTerminated: true,
							status: "terminated",
						},
					],
				},
			],
		});

		const archiveAction = screen.getByRole("button", { name: "Archived sessions" }).closest("[data-scratchpad-archive-action]");
		expect(archiveAction).toHaveClass("opacity-0", "scale-[0.8]");
		fireEvent.click(screen.getByRole("button", { name: "Archived sessions" }));

		expect(navigateMock).toHaveBeenCalledWith({ to: "/sessions" });
	});

	it("opens a new ad hoc agent directly from the ad hoc row action", async () => {
		const user = userEvent.setup();
		renderSidebar({
			workspaces: [
				{
					id: STANDALONE_WORKSPACE_ID,
					name: "Scratchpad",
					kind: STANDALONE_PROJECT_KIND,
					path: "",
					sessions: [],
				},
			],
		});
		const before = useUiStore.getState().newTaskRequest?.nonce ?? 0;

		expect(screen.queryByLabelText("Project actions for Scratchpad")).not.toBeInTheDocument();
		await user.click(screen.getByRole("button", { name: "Open a new agent" }));

		const request = useUiStore.getState().newTaskRequest;
		expect(request?.projectId).toBe(STANDALONE_WORKSPACE_ID);
		expect(request?.nonce ?? 0).toBeGreaterThan(before);
	});

	it("lists ad hoc agents in their own Scratchpad section, not under a project row", () => {
		renderSidebar({
			workspaces: [
				workspace,
				{
					id: STANDALONE_WORKSPACE_ID,
					name: "Scratchpad",
					kind: STANDALONE_PROJECT_KIND,
					path: "",
					sessions: [
						{ ...session, id: "adhoc-1", title: "baby", workspaceId: STANDALONE_WORKSPACE_ID, workspaceName: "Scratchpad" },
					],
				},
			],
		});

		// Section header, not a project row.
		expect(screen.getByRole("button", { name: "Scratchpad" })).toBeInTheDocument();
		expect(document.querySelector(`li[data-project-id="${STANDALONE_WORKSPACE_ID}"]`)).toBeNull();
		const section = document.querySelector("[data-scratchpad-section]")!;
		expect(section).toContainElement(screen.getByText("baby"));
		expect(section).toHaveClass("mb-2", "min-h-0");
		expect(screen.queryByRole("button", { name: /show (more|fewer) agents/i })).not.toBeInTheDocument();
		expect(screen.getByTestId("sidebar-projects-scroller")).not.toContainElement(screen.getByText("baby"));
	});

	it("optically centers the Project and Scratchpad header add icons", () => {
		renderSidebar({
			workspaces: [
				workspace,
				{
					id: STANDALONE_WORKSPACE_ID,
					name: "Scratchpad",
					kind: STANDALONE_PROJECT_KIND,
					path: "",
					sessions: [],
				},
			],
		});

		for (const label of ["New project", "Open a new agent"]) {
			// Shared 24px row-action button; the icon is centered by the grid, no optical nudge.
			expect(screen.getByRole("button", { name: label })).toHaveClass("size-6", "place-items-center");
		}
	});

	it("opens an ad hoc agent on its own session route", async () => {
		const user = userEvent.setup();
		renderSidebar({
			workspaces: [
				{
					id: STANDALONE_WORKSPACE_ID,
					name: "Scratchpad",
					kind: STANDALONE_PROJECT_KIND,
					path: "",
					sessions: [
						{ ...session, id: "adhoc-1", title: "baby", workspaceId: STANDALONE_WORKSPACE_ID, workspaceName: "Scratchpad" },
					],
				},
			],
		});

		await user.click(screen.getByText("baby"));

		expect(navigateMock).toHaveBeenCalledWith({ to: "/sessions/$sessionId", params: { sessionId: "adhoc-1" } });
	});

	it("collapses the Scratchpad section from its header", async () => {
		const user = userEvent.setup();
		renderSidebar({
			workspaces: [
				{
					id: STANDALONE_WORKSPACE_ID,
					name: "Scratchpad",
					kind: STANDALONE_PROJECT_KIND,
					path: "",
					sessions: [
						{ ...session, id: "adhoc-1", title: "baby", workspaceId: STANDALONE_WORKSPACE_ID, workspaceName: "Scratchpad" },
					],
				},
			],
		});

		await user.click(screen.getByRole("button", { name: "Scratchpad" }));
		expect(screen.queryByText("baby")).not.toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Scratchpad" }));
		expect(screen.getByText("baby")).toBeInTheDocument();
	});

	it("caps the ad hoc agent list at 10 and lets the section grow to half the available height", async () => {
		const user = userEvent.setup();
		renderSidebar({
			workspaces: [
				{
					id: STANDALONE_WORKSPACE_ID,
					name: "Scratchpad",
					kind: STANDALONE_PROJECT_KIND,
					path: "",
					sessions: Array.from({ length: 13 }, (_, index) => ({
						...session,
						id: `adhoc-${index + 1}`,
						title: `Agent ${index + 1}`,
						workspaceId: STANDALONE_WORKSPACE_ID,
						workspaceName: "Scratchpad",
						// Descending so sortedWorkerSessions keeps the fixture order.
						updatedAt: `2026-06-${30 - index}T00:00:00Z`,
					})),
				},
			],
		});

		expect(screen.getByText("Agent 10")).toBeInTheDocument();
		expect(screen.queryByText("Agent 11")).not.toBeInTheDocument();

		const scroller = screen.getByTestId("sidebar-scratchpad-scroller");
		expect(scroller).toHaveClass("overflow-y-auto");
		expect(scroller.style.height).toBe("");
		expect(scroller.style.maxHeight).toBe("");
		expect(document.querySelector<HTMLElement>("[data-scratchpad-section]")!.style.maxHeight).toBe("");

		await user.click(screen.getByRole("button", { name: "Show 3 more agents" }));

		expect(screen.getByText("Agent 11")).toBeInTheDocument();
		expect(screen.getByText("Agent 13")).toBeInTheDocument();
		expect(scroller.style.maxHeight).toBe("");
		expect(screen.getByRole("button", { name: "Show fewer agents" })).toBeInTheDocument();

		await user.click(screen.getByRole("button", { name: "Show fewer agents" }));

		expect(screen.queryByText("Agent 11")).not.toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Show 3 more agents" })).toBeInTheDocument();
	});

	it("shows scroll-edge fades on project and Scratchpad sections as they scroll", () => {
		renderSidebar({
			workspaces: [
				...Array.from({ length: 2 }, (_, index) => ({
					...workspace,
					id: `proj-${index + 1}`,
					name: `Project ${index + 1}`,
				})),
				{
					id: STANDALONE_WORKSPACE_ID,
					name: "Scratchpad",
					kind: STANDALONE_PROJECT_KIND,
					path: "",
					sessions: [{ ...session, id: "adhoc-1", title: "baby", workspaceId: STANDALONE_WORKSPACE_ID, workspaceName: "Scratchpad" }],
				},
			],
		});

		for (const testId of ["sidebar-projects-scroller", "sidebar-scratchpad-scroller"]) {
			const scroller = screen.getByTestId(testId);
			Object.defineProperties(scroller, {
				scrollHeight: { configurable: true, value: 200 },
				clientHeight: { configurable: true, value: 100 },
				scrollTop: { configurable: true, writable: true, value: 0 },
			});

			fireEvent.scroll(scroller);
			expect(scroller.parentElement?.querySelector(".sidebar-section-scroll-fade--bottom")).toBeInTheDocument();
			expect(scroller.parentElement?.querySelector(".sidebar-section-scroll-fade--top")).not.toBeInTheDocument();

			scroller.scrollTop = 50;
			fireEvent.scroll(scroller);
			expect(scroller.parentElement?.querySelector(".sidebar-section-scroll-fade--top")).toBeInTheDocument();
			expect(scroller.parentElement?.querySelector(".sidebar-section-scroll-fade--bottom")).toBeInTheDocument();

			scroller.scrollTop = 100;
			fireEvent.scroll(scroller);
			expect(scroller.parentElement?.querySelector(".sidebar-section-scroll-fade--top")).toBeInTheDocument();
			expect(scroller.parentElement?.querySelector(".sidebar-section-scroll-fade--bottom")).not.toBeInTheDocument();
		}
	});

	it("offers ad hoc agent creation from the project add flow before the ad hoc row exists", async () => {
		const user = userEvent.setup();
		renderSidebar();
		const before = useUiStore.getState().newTaskRequest?.nonce ?? 0;

		await user.click(screen.getByLabelText("New project"));
		await user.click(await screen.findByRole("button", { name: "Start a standalone agent" }));

		const request = useUiStore.getState().newTaskRequest;
		expect(request?.projectId).toBe(STANDALONE_WORKSPACE_ID);
		expect(request?.nonce ?? 0).toBeGreaterThan(before);
	});
});
