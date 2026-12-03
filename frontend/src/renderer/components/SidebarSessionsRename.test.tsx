import "./SidebarSessions.test.setup";
import { navigateMock, mockParams, renameSessionMock, workspace, session, renderSidebar } from "./Sidebar.test.setup";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

describe("Sidebar", () => {
	it("renames a session inline by double-clicking its name", async () => {
		const user = userEvent.setup();
		const workspaceWithSession = { ...workspace, sessions: [session] };
		renderSidebar({ workspaces: [workspaceWithSession] });

		await user.dblClick(screen.getByRole("button", { name: "Open fix login" }));
		expect(navigateMock).toHaveBeenCalledTimes(1);
		const input = screen.getByLabelText("Rename fix login");
		await user.clear(input);
		await user.type(input, "polish login{Enter}");

		await waitFor(() => expect(renameSessionMock).toHaveBeenCalledWith(expect.anything(), "proj-1-1", "polish login"));
		expect(navigateMock).toHaveBeenCalledTimes(1);
	});

	it("still opens a session after an unpaired single click", async () => {
		renderSidebar({ workspaces: [{ ...workspace, sessions: [session] }] });

		fireEvent.click(screen.getByRole("button", { name: "Open fix login" }), { detail: 1 });
		expect(navigateMock).toHaveBeenCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "proj-1", sessionId: "proj-1-1" },
		});
	});

	it("starts the same inline rename from the session context menu", async () => {
		const user = userEvent.setup();
		renderSidebar({ workspaces: [{ ...workspace, sessions: [session] }] });

		fireEvent.contextMenu(screen.getByRole("button", { name: "Open fix login" }));
		const renameItem = await screen.findByRole("menuitem", { name: "Rename fix login" });
		const menu = renameItem.closest('[role="menu"]');
		if (!menu) throw new Error("Session context menu not found");
		expect(within(menu as HTMLElement).getAllByRole("menuitem").map((item) => item.textContent)).toEqual(["Rename", "Archive session", "Copy session ID", "Copy session link"]);
		expect(renameItem).toHaveTextContent(/^Rename$/);
		expect(renameItem.querySelector("svg")).toBeInTheDocument();
		await user.click(renameItem);

		expect(screen.getByRole("textbox", { name: "Rename fix login" })).toHaveFocus();
		expect(navigateMock).not.toHaveBeenCalled();
	});

	it("caps the inline rename input at 100 characters", async () => {
		const user = userEvent.setup();
		const workspaceWithSession = { ...workspace, sessions: [session] };
		renderSidebar({ workspaces: [workspaceWithSession] });

		await user.dblClick(screen.getByText("fix login"));
		expect(screen.getByLabelText("Rename fix login")).toHaveAttribute("maxlength", "100");
	});

	it("renders rename as an unboxed inline label editor", async () => {
		const user = userEvent.setup();
		const lastUserMessageAt = "2026-06-29T23:55:00Z";
		mockParams.sessionId = session.id;
		renderSidebar({
			workspaces: [{ ...workspace, sessions: [{ ...session, lastUserMessageAt }] }],
		});

		await user.dblClick(screen.getByText("fix login"));
		const input = screen.getByLabelText("Rename fix login");
		const time = input.parentElement?.querySelector("time");

		expect(input).toHaveAttribute("data-session-inline-editor");
		expect(input).toHaveClass("border-0", "bg-transparent!", "p-0", "ring-0");
		expect(input).not.toHaveClass("rounded-xs", "border-accent", "px-1", "focus-visible:ring-1");
		expect(input.parentElement).toHaveAttribute("data-session-row");
		expect(input.parentElement?.className).toContain("group/nav-row");
		expect(input.parentElement).toHaveClass("text-foreground", "pr-1");
		expect(input.parentElement).not.toHaveClass("bg-interactive-active");
		const highlight = input.parentElement?.querySelector("[data-nav-row-highlight]");
		expect(highlight).toBeTruthy();
		expect(highlight?.className).toMatch(/bg-interactive-active/);
		expect(highlight?.className).toMatch(/opacity-100/);
		expect(time).toHaveAttribute("data-session-message-age", "");
		expect(time).toHaveAttribute("datetime", lastUserMessageAt);
		expect(time).toHaveClass("font-sans", "tabular-nums");
		expect(time).not.toHaveClass("font-mono");
	});

	it("offers F2 as a keyboard rename path", async () => {
		const user = userEvent.setup();
		renderSidebar({ workspaces: [{ ...workspace, sessions: [session] }] });

		const openSession = screen.getByLabelText("Open fix login");
		expect(openSession).toHaveAttribute("aria-keyshortcuts", "F2");
		openSession.focus();
		await user.keyboard("{F2}");

		expect(screen.getByLabelText("Rename fix login")).toHaveFocus();
	});

	it("retains a double-tap rename path for touch", () => {
		renderSidebar({ workspaces: [{ ...workspace, sessions: [session] }] });

		const label = screen.getByText("fix login");
		fireEvent.pointerUp(label, { pointerType: "touch" });
		fireEvent.pointerUp(label, { pointerType: "touch" });

		expect(screen.getByLabelText("Rename fix login")).toBeInTheDocument();
	});

	it("cancels the inline rename on Escape without calling the daemon", async () => {
		const user = userEvent.setup();
		const workspaceWithSession = { ...workspace, sessions: [session] };
		renderSidebar({ workspaces: [workspaceWithSession] });

		await user.dblClick(screen.getByText("fix login"));
		const input = screen.getByLabelText("Rename fix login");
		await user.clear(input);
		await user.type(input, "discard me{Escape}");

		expect(renameSessionMock).not.toHaveBeenCalled();
		expect(screen.getByLabelText("Open fix login")).toBeInTheDocument();
	});
});
