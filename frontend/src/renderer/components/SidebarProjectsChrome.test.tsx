import "./SidebarProjects.test.setup";
import {
	settingsLayer,
	cloudGateState,
	cloudSessionState,
	navigateMock,
	mockLocation,
	mockParams,
	workspace,
	session,
	renderSidebar,
} from "./Sidebar.test.setup";
import { fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { type WorkspaceSession } from "../types/workspace";

describe("Sidebar", () => {
	it("creates local or remote projects from the header button", async () => {
		const user = userEvent.setup();
		renderSidebar({
			workspaces: [],
			remoteHosts: [
				{ hostId: "box-a", label: "Host A", url: "http://box-a:3011", status: "connected" },
				{ hostId: "box-b", label: "Host B", url: "http://box-b:3011", status: "connected" },
			],
		});

		await user.click(screen.getByRole("button", { name: "New project" }));
		const chooser = await screen.findByRole("dialog");
		expect(screen.queryByRole("button", { name: "Add project on Host B" })).not.toBeInTheDocument();
		await user.click(within(chooser).getByRole("combobox", { name: "Computer" }));
		await user.click(screen.getByRole("option", { name: "Host B" }));
		expect(screen.getByRole("dialog")).toBe(chooser);
		expect(within(chooser).getByRole("combobox", { name: "Computer" })).toHaveTextContent("Host B");
		await user.click(within(chooser).getByRole("combobox", { name: "Computer" }));
		await user.click(screen.getByRole("option", { name: "This computer" }));
		expect(screen.getByRole("dialog")).toBe(chooser);
	});

	it("lists remote projects beside local and Cloud projects with host-qualified sessions", () => {
		mockParams.hostId = "box-b";
		mockParams.projectId = "proj-1";
		mockParams.sessionId = "proj-1-1";
		const remoteSession = (hostId: string, title: string): WorkspaceSession => ({
			...session, hostId, title,
		});
		renderSidebar({
			workspaces: [{ ...workspace, sessions: [session] }],
			remoteHosts: [
				{ hostId: "box-a", label: "Host A", url: "http://box-a:3101", status: "connected" },
				{ hostId: "box-b", label: "Host B", url: "http://box-b:3101", status: "connected" },
			],
			remoteWorkspaces: [
				{ ...workspace, hostId: "box-a", sessions: [remoteSession("box-a", "Task on A")] },
				{ ...workspace, hostId: "box-b", sessions: [remoteSession("box-b", "Task on B")] },
			],
		});

		const projects = screen.getByTestId("sidebar-projects-scroller");
		expect(within(projects).getByText("Host A")).toBeInTheDocument();
		expect(within(projects).getByText("Host B")).toBeInTheDocument();
		expect(screen.queryByText("Remote hosts")).not.toBeInTheDocument();
		const remoteSessions = within(projects).getAllByTestId("remote-session-row");
		expect(remoteSessions).toHaveLength(2);
		expect(remoteSessions[0]).not.toHaveAttribute("aria-current");
		expect(remoteSessions[1]).toHaveAttribute("aria-current", "page");
		fireEvent.click(remoteSessions[0]);
		expect(navigateMock).toHaveBeenCalledWith({
			to: "/host/$hostId/project/$projectId/session/$sessionId",
			params: { hostId: "box-a", projectId: "proj-1", sessionId: "proj-1-1" },
		});
	});



	it("hides cloud account controls when the daemon reports the cloud offering off", () => {
		cloudGateState.cloudEnabled = false;
		cloudSessionState.configured = true;
		cloudSessionState.status = "authenticated";
		cloudSessionState.session = { user: { email: "user@example.com" } };
		renderSidebar();

		expect(screen.queryByLabelText("Signed in as user@example.com")).not.toBeInTheDocument();
	});


	it("has no page rows: Automations, Artifacts and Backlog live on the icon rail", () => {
		mockParams.projectId = "proj-1";
		renderSidebar();

		expect(screen.queryByRole("button", { name: "Automations" })).not.toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "Artifacts" })).not.toBeInTheDocument();
		expect(screen.queryByRole("button", { name: /^Backlog/ })).not.toBeInTheDocument();
	});

	it("shows the Inbox list instead of the project tree on /inbox", () => {
		mockLocation.pathname = "/inbox";
		renderSidebar();
		expect(screen.getByTestId("inbox-list")).toBeInTheDocument();
		expect(screen.queryByTestId("sessions-panel-new")).toBeNull();
	});

	it("keeps the project tree off the Inbox list on other routes", () => {
		mockLocation.pathname = "/sessions";
		renderSidebar();
		expect(screen.queryByTestId("inbox-list")).toBeNull();
	});

	it("shows no Sessions title or + New on the settings layer, only the panel toggle", () => {
		settingsLayer.current = { cueBusy: false, close: vi.fn() };
		try {
			renderSidebar();

			expect(screen.getByTestId("settings-nav")).toBeInTheDocument();
			expect(screen.queryByRole("heading", { name: "Sessions" })).toBeNull();
			expect(screen.queryByTestId("sessions-panel-new")).toBeNull();
			expect(screen.getAllByRole("button", { name: "Toggle sessions panel" })).toHaveLength(1);
		} finally {
			settingsLayer.current = null;
		}
	});

	it("has one panel toggle while open: the header's", () => {
		renderSidebar();

		expect(screen.getAllByRole("button", { name: "Toggle sessions panel" })).toHaveLength(1);
		expect(screen.queryByRole("button", { name: "Collapse sidebar" })).toBeNull();
	});

	it("suppresses focus chrome without removing keyboard focusability", () => {
		renderSidebar();

		expect(document.querySelector('[data-slot="sidebar-container"]')).toHaveClass("sidebar-focusless");
		expect(screen.getByTestId("awake-button")).toHaveAttribute("tabindex", "0");
	});

	it("keeps the Settings footer flush with the bottom edge", () => {
		renderSidebar();

		const footer = document.querySelector('[data-sidebar="footer"]');
		expect(footer).toHaveClass("border-t", "border-border-strong", "!py-2");
		expect(footer?.className).not.toContain("--size-center-panel-bottom-inset");
		expect(footer?.className).not.toContain("--size-center-panel-inset-mac");
	});

	it("keeps the footer controls keyboard-accessible only while the panel is open", () => {
		renderSidebar();
		expect(screen.getByTestId("awake-button")).toHaveAttribute("tabindex", "0");
	});

	it("takes the footer controls out of the tab order while the panel is closed", () => {
		renderSidebar({ initialOpen: false });
		expect(screen.getByTestId("awake-button")).toHaveAttribute("tabindex", "-1");
		// The panel content is off-screen while closed: inert + aria-hidden, but the
		// edge strip that reopens it stays live.
		const inertRegion = screen.getByTestId("awake-button").closest("[inert]");
		expect(inertRegion).toHaveAttribute("aria-hidden", "true");
		expect(inertRegion?.closest('[data-slot="sidebar-container"]')).not.toBeNull();
		expect(document.querySelector('[data-sidebar="rail"]')?.closest("[inert]")).toBeNull();
	});

	it("keeps sidebar scrolling functional without a layout gutter", () => {
		renderSidebar();

		const content = document.querySelector('[data-sidebar="content"]');
		expect(content).toHaveClass("overflow-y-auto", "scrollbar-none");
		expect(content).not.toHaveClass("project-sidebar-scrollbar");
		expect(content).not.toContainElement(screen.getByText("Projects"));
	});
});
