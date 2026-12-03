import { chatViewPostMock, workspaces, shellTerminalsState, workerSession, render } from "./SessionView.test.setup";
import { resetSessionViewState } from "./SessionView.test.reset";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";
import { SessionView } from "./SessionView";
import { useUiStore } from "../stores/ui-store";

describe("SessionView", () => {
	beforeEach(() => {
		resetSessionViewState();
	});

	it("keeps a session-scoped shell reachable from a Chat session", () => {
		workspaces[0].sessions[0].mode = "chat";
		shellTerminalsState.data = [
			{
				handleId: "chat-shell",
				sessionId: "sess-1",
				title: "chat worktree shell",
				workingDir: "/p",
				createdAt: "2026-08-04T00:00:00Z",
			},
		];

		render(<SessionView sessionId="sess-1" />);
		expect(screen.getByTestId("chat-surface")).toBeInTheDocument();

		// Selecting the shell keeps the chat surface mounted — the shell renders
		// as a tab inside it instead of swapping in the terminal CenterPane.
		act(() => useUiStore.getState().setActiveShellTerminal("chat-shell"));
		expect(screen.getByTestId("chat-surface")).toBeInTheDocument();
		expect(screen.getByTestId("terminal-target")).toHaveTextContent("shell");

		fireEvent.click(screen.getByRole("button", { name: "select chat tab" }));
		expect(screen.getByTestId("chat-surface")).toBeInTheDocument();
		expect(screen.queryByTestId("terminal-target")).not.toBeInTheDocument();
	});

	it("keeps only the selected primary Chat tab awake", async () => {
		workerSession("sess-1").mode = "chat";
		shellTerminalsState.data = [{
			handleId: "chat-shell",
			sessionId: "sess-1",
			title: "chat shell",
			workingDir: "/p",
			createdAt: "2026-08-04T00:00:00Z",
		}];
		const view = render(<SessionView sessionId="sess-1" />);
		await waitFor(() => expect(chatViewPostMock).toHaveBeenCalledWith(
			"/api/v1/sessions/{sessionId}/chat-view",
			expect.objectContaining({
				params: { path: { sessionId: "sess-1" } },
				body: { viewId: expect.any(String), active: true },
			}),
		));
		const viewId = chatViewPostMock.mock.calls[0][1].body.viewId;

		act(() => useUiStore.getState().setActiveShellTerminal("chat-shell"));
		await waitFor(() => expect(chatViewPostMock).toHaveBeenCalledWith(
			"/api/v1/sessions/{sessionId}/chat-view",
			{ params: { path: { sessionId: "sess-1" } }, body: { viewId, active: false } },
		));
		fireEvent.click(screen.getByRole("button", { name: "select chat tab" }));
		await waitFor(() => expect(chatViewPostMock.mock.calls.filter(([, input]) => input.body.active)).toHaveLength(2));
		view.unmount();
		await waitFor(() => expect(chatViewPostMock.mock.calls.filter(([, input]) => !input.body.active)).toHaveLength(2));
	});

	it("releases Chat without waiting for a pending wake and cleans up its late response", async () => {
		workerSession("sess-1").mode = "chat";
		let finishWake!: (result: { error: undefined }) => void;
		chatViewPostMock.mockImplementationOnce(() => new Promise((resolve) => { finishWake = resolve; }));
		const view = render(<SessionView sessionId="sess-1" />);
		await waitFor(() => expect(chatViewPostMock).toHaveBeenCalledTimes(1));
		const viewId = chatViewPostMock.mock.calls[0][1].body.viewId;
		view.unmount();
		await waitFor(() => expect(chatViewPostMock).toHaveBeenLastCalledWith(
			"/api/v1/sessions/{sessionId}/chat-view",
			{ params: { path: { sessionId: "sess-1" } }, body: { viewId, active: false } },
		));
		await act(async () => { finishWake({ error: undefined }); });
		expect(chatViewPostMock.mock.calls.filter(([, input]) => !input.body.active)).toHaveLength(2);
	});

	it("retries a failed automatic wake only after reopening Chat", async () => {
		workerSession("sess-1").mode = "chat";
		chatViewPostMock.mockReset()
			.mockResolvedValueOnce({ error: { code: "CHAT_RESUME_FAILED" } })
			.mockResolvedValue({ error: undefined });
		const view = render(<SessionView sessionId="sess-1" />);
		await waitFor(() => expect(chatViewPostMock.mock.calls.filter(([, input]) => input.body.active)).toHaveLength(1));

		view.rerender(<SessionView sessionId="sess-2" />);
		await waitFor(() => expect(chatViewPostMock.mock.calls.some(([, input]) => input.body.active === false)).toBe(true));
		view.rerender(<SessionView sessionId="sess-1" />);
		await waitFor(() => expect(chatViewPostMock.mock.calls.filter(([, input]) => input.body.active)).toHaveLength(2));
	});

	it("does not wake Chat while restoring its selected shell tab", async () => {
		workerSession("sess-1").mode = "chat";
		shellTerminalsState.data = [{
			handleId: "chat-shell",
			sessionId: "sess-1",
			title: "chat shell",
			workingDir: "/p",
			createdAt: "2026-08-04T00:00:00Z",
		}];
		useUiStore.setState({ activeShellTerminalHandleId: "chat-shell" });
		shellTerminalsState.loaded = false;

		const view = render(<SessionView sessionId="sess-1" />);
		expect(chatViewPostMock).not.toHaveBeenCalled();
		shellTerminalsState.loaded = true;
		view.rerender(<SessionView sessionId="sess-1" />);
		await waitFor(() => expect(screen.getByTestId("terminal-target")).toHaveTextContent("shell"));
		expect(chatViewPostMock).not.toHaveBeenCalledWith(
			"/api/v1/sessions/{sessionId}/chat-view",
			expect.objectContaining({ body: expect.objectContaining({ active: true }) }),
		);

		fireEvent.click(screen.getByRole("button", { name: "select chat tab" }));
		await waitFor(() => expect(chatViewPostMock).toHaveBeenCalledWith(
			"/api/v1/sessions/{sessionId}/chat-view",
			expect.objectContaining({ body: expect.objectContaining({ active: true }) }),
		));
	});

	it("keeps Chat awake when the selected shell belongs to another session", async () => {
		workerSession("sess-1").mode = "chat";
		shellTerminalsState.data = [{
			handleId: "other-shell",
			sessionId: "sess-2",
			title: "other shell",
			workingDir: "/p",
			createdAt: "2026-08-04T00:00:00Z",
		}];
		useUiStore.setState({ activeShellTerminalHandleId: "other-shell" });

		render(<SessionView sessionId="sess-1" />);
		await waitFor(() => expect(chatViewPostMock).toHaveBeenCalledWith(
			"/api/v1/sessions/{sessionId}/chat-view",
			expect.objectContaining({ body: expect.objectContaining({ active: true }) }),
		));
	});

	it("remounts the session-owned Chat surface when navigation selects another Chat session", () => {
		workerSession("sess-1").mode = "chat";
		workerSession("sess-2").mode = "chat";
		const view = render(<SessionView sessionId="sess-1" />);
		const firstSurface = screen.getByTestId("chat-surface");

		view.rerender(<SessionView sessionId="sess-2" />);

		expect(screen.getByTestId("chat-surface")).not.toBe(firstSurface);
	});
});
