import "./ChatWorkspaceActions.test.setup";
// The setup module registers vi.mock calls, so it must be imported before ChatWorkspace.
import {
	writeText,
} from "./ChatWorkspace.test.setup";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { typeInLexicalEditor } from "../../test/lexical";
import { describe, expect, it, vi } from "vitest";
import { ChatWorkspace } from "./ChatWorkspace";
import { chatFixture } from "../../lib/chat-fixture";
import type { ConversationMessage } from "@tallpine/shared/chat/conversation";
import { getChatDraftBoundary } from "../../lib/chat-draft-boundary";
import { renderChat as render } from "../../test/render-chat";
import { idleSnapshot } from "./ChatWorkspaceTestHelpers";

describe("ChatWorkspace message actions", () => {
	it("hides first-message editing until the conversation controller is ready", () => {
		render(
			<ChatWorkspace
				snapshot={{
					...idleSnapshot(),
					controller: { state: "stopped" },
					capabilities: ["fork", "prompt_replay", "embedded_context"],
					hasMoreBefore: false,
				}}
				onEditMessage={vi.fn(async () => undefined)}
			/>,
		);

		expect(screen.queryByRole("button", { name: "Edit user message" })).not.toBeInTheDocument();
	});

	it("offers exact first-message edits even when the provider cannot branch or replay history", async () => {
		const user = userEvent.setup();
		const onEditMessage = vi.fn(async () => undefined);
		const view = render(
			<ChatWorkspace
				snapshot={{
					...idleSnapshot(),
					capabilities: [],
					hasMoreBefore: true,
				}}
				onEditMessage={onEditMessage}
			/>,
		);

		// The earliest loaded prompt is not necessarily the first provider prompt
		// until every older page has been loaded.
		expect(screen.queryByRole("button", { name: "Edit user message" })).not.toBeInTheDocument();
		view.rerender(
			<ChatWorkspace
				snapshot={{
					...idleSnapshot(),
					capabilities: [],
					hasMoreBefore: false,
				}}
				onEditMessage={onEditMessage}
			/>,
		);

		const editButtons = screen.getAllByRole("button", {
			name: "Edit user message",
		});
		expect(editButtons).toHaveLength(1);
		await user.click(editButtons[0]!);
		expect(screen.queryByText(/Reconstructed context:/)).not.toBeInTheDocument();

		const editor = screen.getByRole("textbox", { name: "Edit message" });
		await user.clear(editor);
		await user.type(editor, "Replace the first prompt exactly.");
		await user.click(screen.getByRole("button", { name: "Send edited message" }));

		expect(onEditMessage).toHaveBeenCalledWith(
			"turn-1",
			"Replace the first prompt exactly.",
			expect.any(String),
		);
	});

	it("uses the server's first eligible prompt after a provider boundary", () => {
		const snapshot = idleSnapshot();
		render(
			<ChatWorkspace
				snapshot={{
					...snapshot,
					capabilities: [],
					hasMoreBefore: false,
					items: snapshot.items.map((item) =>
						item.kind === "message" && item.turnId === "turn-1"
							? { ...item, editAvailable: false }
							: item,
					),
				}}
				onEditMessage={vi.fn(async () => undefined)}
			/>,
		);

		const edits = screen.getAllByRole("button", {
			name: "Edit user message",
		});
		expect(edits).toHaveLength(1);
	});

	it("offers reconstructed historical edits only when text replay and embedded context are both negotiated", async () => {
		const user = userEvent.setup();
		const onEditMessage = vi.fn(async () => undefined);
		const promptReplayOnly = {
			...idleSnapshot(),
			capabilities: ["prompt_replay"],
		};
		const view = render(
			<ChatWorkspace snapshot={promptReplayOnly} onEditMessage={onEditMessage} />,
		);

		// The first prompt is still exactly reconstructable in a fresh provider session.
		expect(screen.getAllByRole("button", { name: "Edit user message" })).toHaveLength(1);

		view.rerender(
			<ChatWorkspace
				snapshot={{
					...promptReplayOnly,
					capabilities: ["prompt_replay", "embedded_context"],
				}}
				onEditMessage={onEditMessage}
			/>,
		);

		expect(screen.getAllByRole("button", { name: "Edit user message" })).toHaveLength(2);
		await user.click(screen.getAllByRole("button", { name: "Edit user message" })[1]!);
		const disclosure = screen.getByText(/Reconstructed context:/);
		expect(disclosure).toHaveTextContent(
			"Reconstructed context: text messages will be replayed into a new agent session. Tool calls, approvals, and workspace history will not be replayed; current worktree files stay as they are.",
		);
		expect(screen.getByRole("textbox", { name: "Edit message" })).toHaveAttribute(
			"aria-describedby",
			disclosure.id,
		);
	});

	it("keeps replay available when the provider also supports native forks", async () => {
		const user = userEvent.setup();
		const snapshot = idleSnapshot();
		render(
			<ChatWorkspace
				snapshot={{
					...snapshot,
					capabilities: ["fork", "prompt_replay", "embedded_context"],
					branchedFromEarlierMessage: true,
					branchMaterialization: {
						strategy: "approximate_context",
						replayTruncated: false,
					},
					turns: snapshot.turns.map((turn) => ({
						...turn,
						providerTurnId: undefined,
					})),
				}}
				onEditMessage={vi.fn(async () => undefined)}
			/>,
		);

		expect(screen.getAllByRole("button", { name: "Edit user message" })).toHaveLength(2);
		await user.click(screen.getAllByRole("button", { name: "Edit user message" })[1]!);
		expect(screen.getByText(/Reconstructed context:/)).toBeVisible();
	});

	it("requires a prior visible provider turn before offering a native historical fork", () => {
		const snapshot = idleSnapshot();
		render(
			<ChatWorkspace
				snapshot={{
					...snapshot,
					capabilities: ["fork"],
					turns: snapshot.turns.map((turn) =>
						turn.id === "turn-1" ? { ...turn, providerTurnId: undefined } : turn,
					),
				}}
				onEditMessage={vi.fn(async () => undefined)}
			/>,
		);

		// The first provider prompt can always be restarted fresh. The second needs
		// either a prior provider turn to fork or negotiated reconstructed replay.
		expect(screen.getAllByRole("button", { name: "Edit user message" })).toHaveLength(1);
	});

	it("does not warn about reconstruction when a native fork anchor is visible", async () => {
		const user = userEvent.setup();
		render(
			<ChatWorkspace
				snapshot={{
					...idleSnapshot(),
					capabilities: ["fork", "prompt_replay", "embedded_context"],
					nativeForkAvailableAfterSequence: 1,
				}}
				onEditMessage={vi.fn(async () => undefined)}
			/>,
		);

		await user.click(screen.getAllByRole("button", { name: "Edit user message" })[1]!);
		expect(screen.queryByText(/Reconstructed context:/)).not.toBeInTheDocument();
	});

	it("keeps reconstructed ancestor prompts editable when their provider ids belong to the source scope", () => {
		const snapshot = idleSnapshot();
		render(
			<ChatWorkspace
				snapshot={{
					...snapshot,
					capabilities: ["prompt_replay", "embedded_context"],
					branchedFromEarlierMessage: true,
					branchMaterialization: {
						strategy: "approximate_context",
						replayTruncated: false,
					},
					turns: snapshot.turns.map((turn) =>
						turn.id === "turn-1" ? { ...turn, providerTurnId: undefined } : turn,
					),
				}}
				onEditMessage={vi.fn(async () => undefined)}
			/>,
		);

		expect(screen.getAllByRole("button", { name: "Edit user message" })).toHaveLength(2);
	});

	it("treats the earliest loaded prompt as historical while older pages remain", async () => {
		const user = userEvent.setup();
		render(
			<ChatWorkspace
				snapshot={{
					...idleSnapshot(),
					hasMoreBefore: true,
					capabilities: ["prompt_replay", "embedded_context"],
				}}
				onEditMessage={vi.fn(async () => undefined)}
			/>,
		);

		await user.click(screen.getAllByRole("button", { name: "Edit user message" })[0]!);
		expect(screen.getByText(/Reconstructed context:/)).toBeVisible();
	});

	it("uses the durable native anchor when its prompt is on an older page", async () => {
		const user = userEvent.setup();
		render(
			<ChatWorkspace
				snapshot={{
					...idleSnapshot(),
					hasMoreBefore: true,
					capabilities: ["fork"],
					nativeForkAvailableAfterSequence: 1,
				}}
				onEditMessage={vi.fn(async () => undefined)}
			/>,
		);

		const editButtons = screen.getAllByRole("button", {
			name: "Edit user message",
		});
		expect(editButtons).toHaveLength(1);
		await user.click(editButtons[0]!);
		expect(screen.queryByText(/Reconstructed context:/)).not.toBeInTheDocument();
	});

	it("copies a human message as the exact text the user sent", async () => {
		const user = userEvent.setup();
		render(<ChatWorkspace snapshot={chatFixture} />);

		await user.click(screen.getAllByRole("button", { name: "Copy user message" })[0]!);

		expect(writeText).toHaveBeenCalledTimes(1);
		expect(writeText).toHaveBeenCalledWith(
			"Check the worktree state and tell me what changed since the base commit.",
		);
	});

	it("edits a human message through the branch endpoint without touching the composer", async () => {
		const user = userEvent.setup();
		const onRollback = vi.fn();
		const onEditMessage = vi.fn(async () => undefined);
		render(
			<ChatWorkspace
				snapshot={idleSnapshot()}
				onRollback={onRollback}
				onEditMessage={onEditMessage}
			/>,
		);
		const composer = screen.getByLabelText("Message the agent");
		await typeInLexicalEditor(composer, "unsent composer draft");

		await user.click(screen.getAllByRole("button", { name: "Edit user message" })[0]!);
		expect(composer).toHaveTextContent("unsent composer draft");

		const editor = screen.getByRole("textbox", { name: "Edit message" });
		expect(editor).toHaveFocus();
		expect(editor).toHaveValue(
			"Check the worktree state and tell me what changed since the base commit.",
		);

		await user.clear(editor);
		await user.type(editor, "Check worktree state, including staged files.");
		fireEvent.keyDown(editor, { key: "Enter", metaKey: true });

		await waitFor(() =>
			expect(onEditMessage).toHaveBeenCalledWith(
				"turn-1",
				"Check worktree state, including staged files.",
				expect.any(String),
			),
		);
		expect(onRollback).not.toHaveBeenCalled();
		expect(composer).toHaveTextContent("unsent composer draft");
	});

	it("hides editing while another turn is active", () => {
		render(<ChatWorkspace snapshot={chatFixture} onEditMessage={vi.fn(async () => undefined)} />);

		expect(screen.queryByRole("button", { name: "Edit user message" })).not.toBeInTheDocument();
	});

	it("retains the inline draft when branch creation fails", async () => {
		const user = userEvent.setup();
		const onEditMessage = vi.fn(async () => {
			throw new Error("branch failed");
		});
		const approximateSnapshot = {
			...idleSnapshot(),
			capabilities: ["prompt_replay", "embedded_context"],
		};
		const view = render(
			<ChatWorkspace
				snapshot={approximateSnapshot}
				onEditMessage={onEditMessage}
				editMessageError="branch failed"
			/>,
		);

		await user.click(screen.getAllByRole("button", { name: "Edit user message" })[1]!);
		const editor = screen.getByRole("textbox", { name: "Edit message" });
		await user.clear(editor);
		await user.type(editor, "keep this draft");
		fireEvent.keyDown(editor, { key: "Enter", ctrlKey: true });

		await waitFor(() =>
			expect(onEditMessage).toHaveBeenCalledWith(
				"turn-2",
				"keep this draft",
				expect.any(String),
			),
		);
		expect(screen.getByRole("textbox", { name: "Edit message" })).toHaveValue("keep this draft");
		expect(screen.getByRole("alert")).toHaveTextContent("branch failed");
		expect(screen.getByText(/Reconstructed context:/)).toBeVisible();

		view.rerender(
			<ChatWorkspace
				snapshot={{
					...approximateSnapshot,
					items: [],
					turns: [],
				}}
				onEditMessage={onEditMessage}
				editMessageError="branch failed"
			/>,
		);
		expect(screen.getByRole("textbox", { name: "Edit message" })).toHaveValue("keep this draft");
		expect(screen.getByRole("alert")).toHaveTextContent("branch failed");
		expect(screen.getByText(/Reconstructed context:/)).toBeVisible();

		// An ambiguous provider failure can durably activate the replacement branch.
		// Keep its journal actionable when that branch refetch arrives: the user still
		// needs the exact editor to retry with the same ID or abandon recovery.
		view.rerender(
			<ChatWorkspace
				snapshot={{
					...approximateSnapshot,
					activeBranchId: "branch-failed",
					branchedFromEarlierMessage: true,
					items: [],
					turns: [],
				}}
				onEditMessage={onEditMessage}
				editMessageError="branch failed"
			/>,
		);
		const recoveringEditor = await screen.findByRole("textbox", { name: "Edit message" });
		expect(recoveringEditor).toBeDisabled();
		expect(recoveringEditor).toHaveValue("keep this draft");
		expect(screen.getByRole("button", { name: "Retry edit safely" })).toBeInTheDocument();
		expect(screen.getByRole("button", { name: "Abandon edit recovery" })).toBeInTheDocument();
		await waitFor(() =>
			expect(getChatDraftBoundary(approximateSnapshot.sessionId)).toBeUndefined(),
		);
	});

	it("lets the user retry a failed replacement on the active approximate branch", async () => {
		const user = userEvent.setup();
		const snapshot = idleSnapshot();
		render(
			<ChatWorkspace
				snapshot={{
					...snapshot,
					activeBranchId: "branch-failed",
					branchedFromEarlierMessage: true,
					branchMaterialization: {
						strategy: "approximate_context",
						replayTruncated: false,
					},
					capabilities: ["prompt_replay", "embedded_context"],
					turns: snapshot.turns.map((turn) =>
						turn.id === "turn-2"
							? {
									...turn,
									state: "failed" as const,
									providerTurnId: undefined,
									errorMessage: "provider unavailable",
								}
							: turn,
					),
				}}
				onEditMessage={vi.fn(async () => undefined)}
			/>,
		);

		const edits = screen.getAllByRole("button", {
			name: "Edit user message",
		});
		expect(edits).toHaveLength(2);
		await user.click(edits[1]!);
		expect(screen.getByRole("textbox", { name: "Edit message" })).toBeVisible();
	});

	it("navigates prompt branches without a persistent context notice", async () => {
		const user = userEvent.setup();
		const onActivateBranch = vi.fn(async () => undefined);
		const snapshot = {
			...idleSnapshot(),
			activeBranchId: "branch-current",
			branchedFromEarlierMessage: true,
			branchMaterialization: {
				strategy: "approximate_context" as const,
				replayTruncated: true,
			},
			branchPoints: [
				{
					turnId: "turn-1",
					position: 2,
					total: 3,
					previousBranchId: "branch-previous",
					nextBranchId: "branch-next",
				},
			],
		};
		render(<ChatWorkspace snapshot={snapshot} onActivateBranch={onActivateBranch} />);

		expect(screen.getByText("2 / 3")).toBeVisible();
		expect(screen.queryByText(/Reconstructed context/)).not.toBeInTheDocument();
		await user.click(
			screen.getByRole("button", {
				name: "Previous conversation branch",
			}),
		);
		expect(onActivateBranch).toHaveBeenCalledWith("branch-previous");
	});

	it("does not label a provider-native branch as exact context", () => {
		render(
			<ChatWorkspace
				snapshot={{
					...idleSnapshot(),
					branchedFromEarlierMessage: true,
					branchMaterialization: {
						strategy: "native",
						replayTruncated: false,
					},
				}}
			/>,
		);

		expect(screen.queryByText(/Exact context/)).not.toBeInTheDocument();
	});

	it("copies an assistant message as the markdown the agent wrote", async () => {
		const user = userEvent.setup();
		const snapshot = structuredClone(chatFixture);
		const finalIndex = snapshot.items.findIndex((item) => item.id === "m-2");
		const finalMessage = snapshot.items[finalIndex] as ConversationMessage;
		snapshot.items.splice(finalIndex, 0, {
			...finalMessage,
			id: "m-intermediate",
			sequence: finalMessage.sequence - 0.5,
			text: "Intermediate progress while the turn is still working.",
		});
		render(<ChatWorkspace snapshot={snapshot} />);

		const copies = screen.getAllByRole("button", {
			name: /copy message as markdown/i,
		});
		expect(copies).toHaveLength(1);
		const copy = copies[0]!;
		await user.click(copy);

		expect(writeText).toHaveBeenCalledTimes(1);
		const copied = writeText.mock.calls[0]![0];
		// The stored text, fences and all — not a re-serialization of the rendered DOM.
		expect(copied).toContain("```go");
		expect(copied).toContain("func (m *Manager) Spawn");
		expect(copied).not.toContain("Intermediate progress");
	});

	it("offers no copy on a message that is still arriving", () => {
		const snapshot = structuredClone(chatFixture);
		snapshot.items = snapshot.items.filter((item) => item.sequence <= 12);
		render(<ChatWorkspace snapshot={snapshot} />);
		// The latest assistant message is mid-stream; its copy action remains mounted
		// in the bottom row while the response continues.
		expect(screen.queryByLabelText("still writing")).not.toBeInTheDocument();
		expect(screen.queryByText("Writing…")).not.toBeInTheDocument();
	});

	it("does not show a writing caret while prose is streaming", () => {
		render(<ChatWorkspace snapshot={chatFixture} />);
		expect(screen.queryByLabelText("still writing")).not.toBeInTheDocument();
	});
});
