import { boardSession, navigateMock, renderBoard, workspaceQueryMock, workspaceWithSessions } from "./SessionsBoard.test.setup";
import { act, fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it } from "vitest";
import { useUiStore } from "../stores/ui-store";
import { latestSessionArtifacts } from "./SessionsBoardAdapters";

describe("SessionsBoard artifacts", () => {
	beforeEach(() => {
		useUiStore.setState({ inspectorSessions: {}, workspaceFileOpenRequest: null });
	});

	const artifact = (name: string, updatedAt: string, kind: "html" | "markdown" = "markdown") => ({
		kind,
		name,
		path: `out/${name}`,
		size: 10,
		updatedAt,
	});

	it("shows only the latest artifacts and opens the session with the clicked one", async () => {
		workspaceQueryMock.mockReturnValue({
			data: [
				workspaceWithSessions([
					boardSession({
						id: "s-art",
						title: "Write the report",
						status: "working",
						outputType: "artifact",
						artifactFiles: [
							artifact("old.md", "2026-01-01T00:00:00Z"),
							artifact("newest.html", "2026-01-03T00:00:00Z", "html"),
							artifact("middle.md", "2026-01-02T00:00:00Z"),
							artifact("oldest.md", "2025-12-01T00:00:00Z"),
						],
					}),
				]),
			],
			isError: false,
			isSuccess: true,
		});
		renderBoard("p1");

		const list = await screen.findByTestId("board-session-artifacts");
		const links = within(list).getAllByRole("button", { name: /^Open artifact / });
		expect(links.map((link) => link.textContent)).toEqual(["newest.html", "middle.md"]);
		expect(list).toHaveTextContent("+2 more");

		await userEvent.click(screen.getByRole("button", { name: "Open artifact middle.md" }));

		expect(useUiStore.getState().workspaceFileOpenRequest).toMatchObject({
			sessionId: "s-art",
			path: "out/middle.md",
			source: "artifact",
		});
		expect(navigateMock).toHaveBeenCalledTimes(1);
		expect(navigateMock).toHaveBeenCalledWith({
			to: "/projects/$projectId/sessions/$sessionId",
			params: { projectId: "p1", sessionId: "s-art" },
		});
	});

	it.each([3, 10, 12])("expands and collapses %i artifacts in place, capped at ten", async (count) => {
		workspaceQueryMock.mockReturnValue({
			data: [workspaceWithSessions([boardSession({
				id: "s-art",
				title: "Write the report",
				status: "working",
				outputType: "artifact",
				artifactFiles: Array.from({ length: count }, (_, index) =>
					artifact(`file-${String(index + 1).padStart(2, "0")}.md`, "2026-01-01T00:00:00Z")),
			})])],
			isError: false,
			isSuccess: true,
		});
		renderBoard("p1");

		const list = await screen.findByTestId("board-session-artifacts");
		const more = within(list).getByRole("button", { name: `+${count - 2} more` });
		expect(more).toHaveAttribute("aria-expanded", "false");
		more.focus();
		await userEvent.keyboard("{Enter}");

		expect(more).toHaveAttribute("aria-expanded", "true");
		expect(document.getElementById(more.getAttribute("aria-controls")!)).toBeInTheDocument();
		expect(within(list).getAllByRole("button", { name: /^Open artifact / })).toHaveLength(Math.min(count, 10));
		expect(navigateMock).not.toHaveBeenCalled();
		expect(useUiStore.getState().workspaceFileOpenRequest).toBeNull();

		if (count > 10) {
			await userEvent.click(within(list).getByRole("button", { name: "Open in inspector" }));
			// SessionView initializes the inspector when navigation mounts a session.
			useUiStore.getState().initializeInspectorSession("s-art", false, true);
			expect(useUiStore.getState().inspectorSessions["s-art"]).toMatchObject({
				initialized: true, isOpen: true, view: "artifacts",
			});
			expect(useUiStore.getState().workspaceFileOpenRequest).toBeNull();
			expect(navigateMock).toHaveBeenCalledTimes(1);
		} else {
			expect(within(list).queryByRole("button", { name: "Open in inspector" })).not.toBeInTheDocument();
		}

		await userEvent.click(within(list).getByRole("button", { name: "Show less" }));
		expect(within(list).getAllByRole("button", { name: /^Open artifact / })).toHaveLength(2);
		expect(more).toHaveAttribute("aria-expanded", "false");
	});

	it.each([1, 2])("shows %i artifacts without expansion controls", async (count) => {
		workspaceQueryMock.mockReturnValue({
			data: [workspaceWithSessions([boardSession({
				id: "s-art", title: "Write the report", status: "working", outputType: "artifact",
				artifactFiles: Array.from({ length: count }, (_, index) => artifact(`file-${index}.md`, "2026-01-01T00:00:00Z")),
			})])],
			isError: false,
			isSuccess: true,
		});
		renderBoard("p1");
		const list = await screen.findByTestId("board-session-artifacts");
		expect(within(list).getAllByRole("button")).toHaveLength(count);
		expect(within(list).queryByRole("button", { name: /more|Show less|Open in inspector/ })).not.toBeInTheDocument();
	});

	it.each(["pointer", "keyboard"])("suppresses previews after expansion until intentional %s interaction", async (interaction) => {
		workspaceQueryMock.mockReturnValue({
			data: [workspaceWithSessions([boardSession({
				id: "s-art", title: "Write the report", status: "working", outputType: "artifact",
				artifactFiles: ["a.md", "b.md", "c.md"].map((name) => artifact(name, "2026-01-01T00:00:00Z")),
			})])],
			isError: false,
			isSuccess: true,
		});
		renderBoard("p1");
		await userEvent.click(await screen.findByRole("button", { name: "+1 more" }));
		const row = screen.getByRole("button", { name: "Open artifact c.md" });
		fireEvent.pointerOver(row, { pointerType: "mouse", clientX: 0, clientY: 0 });
		fireEvent.pointerMove(row, { pointerType: "mouse", clientX: 0, clientY: 0 });
		await act(() => new Promise((resolve) => setTimeout(resolve, 350)));
		expect(screen.queryByRole("status", { name: "c.md" })).not.toBeInTheDocument();

		if (interaction === "pointer") {
			fireEvent.pointerMove(row, { pointerType: "mouse", clientX: 10, clientY: 10 });
			expect(screen.queryByRole("status", { name: "c.md" })).not.toBeInTheDocument();
			await act(() => new Promise((resolve) => setTimeout(resolve, 200)));
			fireEvent.pointerMove(row, { pointerType: "mouse", clientX: 20, clientY: 20 });
			await act(() => new Promise((resolve) => setTimeout(resolve, 200)));
			expect(screen.queryByRole("status", { name: "c.md" })).not.toBeInTheDocument();
		} else {
			fireEvent.focus(row);
		}
		expect(await screen.findByRole("status", { name: "c.md" })).toBeInTheDocument();
		expect(navigateMock).not.toHaveBeenCalled();
	});

	it("orders artifacts with equal or unparseable timestamps by path", () => {
		const latest = latestSessionArtifacts(
			[
				artifact("b.md", "2026-01-01T00:00:00Z"),
				artifact("bad.md", "not-a-date"),
				artifact("a.md", "2026-01-01T00:00:00Z"),
			],
			3,
		);
		expect(latest.map((file) => file.name)).toEqual(["a.md", "b.md", "bad.md"]);
	});

	it("shows no artifacts for sessions whose output is not artifacts", async () => {
		workspaceQueryMock.mockReturnValue({
			data: [
				workspaceWithSessions([
					boardSession({
						id: "s-pr",
						title: "Fix the bug",
						status: "working",
						artifactFiles: [artifact("notes.md", "2026-01-01T00:00:00Z")],
					}),
				]),
			],
			isError: false,
			isSuccess: true,
		});
		renderBoard("p1");

		await screen.findByText("Fix the bug");
		expect(screen.queryByTestId("board-session-artifacts")).not.toBeInTheDocument();
	});
});
