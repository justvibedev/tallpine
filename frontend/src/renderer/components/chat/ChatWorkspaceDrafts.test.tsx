import "./ChatWorkspaceActions.test.setup";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { typeInLexicalEditor } from "../../test/lexical";
import { describe, expect, it, vi } from "vitest";
import { ChatWorkspace } from "./ChatWorkspace";
import { readChatSessionDraft } from "../../lib/chat-drafts";
import { renderChat as render } from "../../test/render-chat";
import {
	idleSnapshot,
	chatSession,
} from "./ChatWorkspaceTestHelpers";

describe("ChatWorkspace message actions", () => {
	it("restores the latest composer text after the same session fully remounts", async () => {
		const first = idleSnapshot();
		const draft = "persist every character across a full surface remount";
		const firstView = render(<ChatWorkspace snapshot={first} onSend={vi.fn()} />);
		await typeInLexicalEditor(screen.getByLabelText("Message the agent"), draft);

		firstView.unmount();
		render(
			<ChatWorkspace
				snapshot={{ ...first, conversationId: "replacement-controller-conversation" }}
				onSend={vi.fn()}
			/>,
		);

		await waitFor(() =>
			expect(screen.getByLabelText("Message the agent")).toHaveTextContent(draft),
		);
	});

	it("keeps independent composer drafts for remounted sessions", async () => {
		const sessionA = idleSnapshot();
		const sessionB = {
			...sessionA,
			sessionId: "independent-draft-session",
			conversationId: "independent-draft-conversation",
		};

		const firstView = render(<ChatWorkspace snapshot={sessionA} onSend={vi.fn()} />);
		await typeInLexicalEditor(screen.getByLabelText("Message the agent"), "session A draft");
		firstView.unmount();

		const secondView = render(<ChatWorkspace snapshot={sessionB} onSend={vi.fn()} />);
		const secondComposer = screen.getByLabelText("Message the agent");
		expect(secondComposer).toHaveTextContent("");
		await typeInLexicalEditor(secondComposer, "session B draft");
		secondView.unmount();

		const restoredA = render(<ChatWorkspace snapshot={sessionA} onSend={vi.fn()} />);
		expect(screen.getByLabelText("Message the agent")).toHaveTextContent("session A draft");
		restoredA.unmount();

		render(<ChatWorkspace snapshot={sessionB} onSend={vi.fn()} />);
		expect(screen.getByLabelText("Message the agent")).toHaveTextContent("session B draft");
	});

	it("keeps renderer drafts separate for two hosts with the same daemon session ID", async () => {
		const snapshot = idleSnapshot();
		const session = { ...chatSession, createdAt: "2026-08-25T09:00:00.000Z" };
		const a = `host-A:${snapshot.sessionId}`;
		const b = `host-B:${snapshot.sessionId}`;
		const first = render(<ChatWorkspace snapshot={snapshot} session={session} uiSessionId={a} onSend={vi.fn()} />);
		await typeInLexicalEditor(screen.getByLabelText("Message the agent"), "draft on A");
		first.unmount();

		const second = render(<ChatWorkspace snapshot={snapshot} session={session} uiSessionId={b} onSend={vi.fn()} />);
		expect(screen.getByLabelText("Message the agent")).toHaveTextContent("");
		await typeInLexicalEditor(screen.getByLabelText("Message the agent"), "draft on B");
		second.unmount();

		const restored = render(<ChatWorkspace snapshot={snapshot} session={session} uiSessionId={a} onSend={vi.fn()} />);
		expect(screen.getByLabelText("Message the agent")).toHaveTextContent("draft on A");
		restored.unmount();

		render(<ChatWorkspace snapshot={snapshot} session={session} uiSessionId={b} onSend={vi.fn()} />);
		expect(screen.getByLabelText("Message the agent")).toHaveTextContent("draft on B");
	});

	it("saves a reviewer draft separately from its worker conversation", async () => {
		const snapshot = idleSnapshot();
		const draftOwner = { sessionId: "review:review-1", incarnation: "review-1" };
		const view = render(<ChatWorkspace snapshot={snapshot} draftOwner={draftOwner} onSend={vi.fn()} />);
		await typeInLexicalEditor(screen.getByLabelText("Message the agent"), "reviewer reply");
		await waitFor(() => expect(readChatSessionDraft(draftOwner).composer.text).toBe("reviewer reply"));
		expect(readChatSessionDraft({ sessionId: snapshot.sessionId, incarnation: snapshot.sessionId }).composer.text).toBe("");
		view.unmount();
		render(<ChatWorkspace snapshot={snapshot} draftOwner={draftOwner} onSend={vi.fn()} />);
		expect(screen.getByLabelText("Message the agent")).toHaveTextContent("reviewer reply");
		expect(screen.queryByText("Draft couldn’t be saved.")).not.toBeInTheDocument();
	});

	it("lets only the newest daemon session incarnation own restored drafts", async () => {
		const snapshot = idleSnapshot();
		const firstIncarnation = {
			...chatSession,
			createdAt: "2026-08-25T09:00:00.000Z",
		};
		const replacementIncarnation = {
			...chatSession,
			createdAt: "2026-08-26T09:00:00.000Z",
		};
		const view = render(
			<ChatWorkspace
				snapshot={snapshot}
				session={firstIncarnation}
				onSend={vi.fn()}
			/>,
		);
		await typeInLexicalEditor(
			screen.getByLabelText("Message the agent"),
			"draft from deleted incarnation",
		);

		view.rerender(
			<ChatWorkspace
				snapshot={snapshot}
				session={replacementIncarnation}
				onSend={vi.fn()}
			/>,
		);
		const replacementComposer = await screen.findByLabelText("Message the agent");
		expect(replacementComposer).toHaveTextContent("");
		await typeInLexicalEditor(replacementComposer, "replacement draft");
		await waitFor(() =>
			expect(
				readChatSessionDraft({
					sessionId: snapshot.sessionId,
					incarnation: replacementIncarnation.createdAt,
				}).composer.text,
			).toBe("replacement draft"),
		);

		view.rerender(
			<ChatWorkspace
				snapshot={snapshot}
				session={firstIncarnation}
				onSend={vi.fn()}
			/>,
		);
		expect(await screen.findByRole("alert")).toHaveTextContent(
			"This Chat view belongs to an older session incarnation. Reopen the current session to continue.",
		);
		expect(screen.queryByLabelText("Message the agent")).not.toBeInTheDocument();
		expect(screen.queryByText(/Drafts can’t be saved right now/)).not.toBeInTheDocument();
		expect(
			readChatSessionDraft({
				sessionId: snapshot.sessionId,
				incarnation: replacementIncarnation.createdAt,
			}).composer.text,
		).toBe("replacement draft");
	});

	it("keeps Chat usable in memory when draft storage cannot activate", async () => {
		// Same shape as the inline-edit test above, where "Edit user message" is offered.
		const snapshot = { ...idleSnapshot(), capabilities: [], hasMoreBefore: false };
		const onSend = vi.fn();
		const session = {
			...chatSession,
			createdAt: "2026-08-26T09:30:00.000Z",
		};
		const backing = window.localStorage;
		const storage = {
			getItem: backing.getItem.bind(backing),
			removeItem: backing.removeItem.bind(backing),
			setItem: (_key: string, _value: string): void => {
				throw new DOMException("blocked", "SecurityError");
			},
		} as Storage;
		const localStorage = vi.spyOn(window, "localStorage", "get").mockReturnValue(storage);

		try {
			render(<ChatWorkspace snapshot={snapshot} session={session} onSend={onSend} onEditMessage={vi.fn()} />);
			expect(
				await screen.findByText(
					"Drafts can’t be saved right now. You can keep chatting, but unsent text won’t be kept if you leave this chat.",
				),
			).toBeInTheDocument();
			expect(screen.queryByText(/older session incarnation/)).not.toBeInTheDocument();
			expect(screen.getByRole("log")).toBeInTheDocument();
			// Editing a sent message depends on a saved draft, so it is not offered.
			expect(screen.queryByRole("button", { name: "Edit user message" })).not.toBeInTheDocument();

			const composer = await screen.findByLabelText("Message the agent");
			await typeInLexicalEditor(composer, "send without draft storage");
			fireEvent.keyDown(composer, { key: "Enter" });
			await waitFor(() => expect(onSend.mock.calls[0]?.[0]).toBe("send without draft storage"));
			expect(
				readChatSessionDraft({ sessionId: snapshot.sessionId, incarnation: session.createdAt }, backing).composer.text,
			).toBe("");
		} finally {
			localStorage.mockRestore();
		}
	});

	it("saves drafts again once storage recovers and the window regains focus", async () => {
		const snapshot = idleSnapshot();
		const session = {
			...chatSession,
			createdAt: "2026-08-26T09:45:00.000Z",
		};
		const backing = window.localStorage;
		let failWrites = true;
		const storage = {
			getItem: backing.getItem.bind(backing),
			removeItem: backing.removeItem.bind(backing),
			setItem: (key: string, value: string) => {
				if (failWrites) throw new DOMException("blocked", "SecurityError");
				backing.setItem(key, value);
			},
		} as Storage;
		const localStorage = vi.spyOn(window, "localStorage", "get").mockReturnValue(storage);

		try {
			render(<ChatWorkspace snapshot={snapshot} session={session} onSend={vi.fn()} />);
			expect(await screen.findByText(/Drafts can’t be saved right now/)).toBeInTheDocument();

			failWrites = false;
			fireEvent.focus(window);
			await waitFor(() => expect(screen.queryByText(/Drafts can’t be saved right now/)).not.toBeInTheDocument());
			await typeInLexicalEditor(await screen.findByLabelText("Message the agent"), "saved after recovery");
			await waitFor(() =>
				expect(
					readChatSessionDraft({ sessionId: snapshot.sessionId, incarnation: session.createdAt }, backing).composer.text,
				).toBe("saved after recovery"),
			);
		} finally {
			localStorage.mockRestore();
		}
	});
});
