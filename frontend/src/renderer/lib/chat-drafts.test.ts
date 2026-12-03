import { MemoryStorage } from "./chat-drafts-test-helpers";
import { describe, expect, it } from "vitest";
import {
	activateChatDraftScope,
	beginChatComposerMutation,
	beginChatInlineEditMutation,
	clearAcceptedChatComposer,
	clearAcceptedChatInlineEdit,
	clearRejectedChatComposerDelivery,
	clearUncertainChatComposerDelivery,
	finishChatComposerMutation,
	finishChatInlineEditMutation,
	getChatComposerMutation,
	getChatInlineEditMutation,
	markChatComposerDeliveryAccepted,
	markChatInlineEditDeliveryAccepted,
	prepareChatComposerDelivery,
	prepareChatInlineEditDelivery,
	readChatSessionDraft,
	writeChatAttachments,
	writeChatComposerText,
	writeChatExcerptReferences,
	writeChatInlineEdit,
	type DraftStorage,
	type ChatDraftScope,
} from "./chat-drafts";

describe("optimistic composer drafts", () => {
	const sent = { id: "sent", path: ".tallpine/attachments/sent.png", name: "sent.png", mimeType: "image/png", bytes: 4 };
	const next = { ...sent, id: "next", path: ".tallpine/attachments/next.png" };
	const input = {
		kind: "send" as const, optimistic: true, nativeImages: true,
		composerText: "same request", attachments: [sent],
		requestText: "same request\n\nAttached files:\n- .tallpine/attachments/sent.png",
		clientMessageId: "optimistic-send-1",
	};

	it("separates the sent snapshot from a repeated next draft and keeps both across retry", () => {
		const storage = new MemoryStorage();
		const prepared = prepareChatComposerDelivery("optimistic", input, storage);
		if (!prepared.ok) throw new Error("Failed to prepare test delivery");
		expect(prepared.draft.composer).toMatchObject({
			revision: prepared.mutation.revision + 1, text: "", attachments: [],
			delivery: { nativeImages: true, draft: { text: input.composerText, attachments: [sent] } },
		});
		writeChatComposerText("optimistic", input.composerText, storage);
		writeChatAttachments("optimistic", [next], storage);
		const retry = prepareChatComposerDelivery("optimistic", { ...input, clientMessageId: "ignored" }, storage);
		expect(retry).toMatchObject({ ok: true, recovered: true, mutation: prepared.mutation });
		markChatComposerDeliveryAccepted("optimistic", input.clientMessageId, prepared.mutation.revision, storage);
		expect(clearAcceptedChatComposer("optimistic", prepared.mutation.revision, storage, [sent.id, next.id]))
			.toMatchObject({ ok: true, cleared: false });
		expect(readChatSessionDraft("optimistic", storage).composer).toMatchObject({ text: input.composerText, attachments: [next] });
		expect(readChatSessionDraft("optimistic", storage).composer.delivery).toBeUndefined();
	});

	it("reports the untouched empty next composer as cleared after acceptance", () => {
		const storage = new MemoryStorage();
		const prepared = prepareChatComposerDelivery("empty-next-draft", input, storage);
		if (!prepared.ok) throw new Error("Failed to prepare test delivery");
		expect(clearAcceptedChatComposer("empty-next-draft", prepared.mutation.revision, storage))
			.toMatchObject({ ok: true, cleared: true, draft: { composer: { text: "", attachments: [] } } });
		expect(readChatSessionDraft("empty-next-draft", storage).composer.delivery).toBeUndefined();
	});

	it.each(["empty", "text", "attachment"])("keeps the rejected original alongside a %s next draft", (kind) => {
		const storage = new MemoryStorage();
		const prepared = prepareChatComposerDelivery("rejected", input, storage);
		if (!prepared.ok) throw new Error("Failed to prepare test delivery");
		if (kind === "text") writeChatComposerText("rejected", "next draft", storage);
		if (kind === "attachment") writeChatAttachments("rejected", [next], storage);
		expect(clearRejectedChatComposerDelivery("rejected", input.clientMessageId, prepared.mutation.revision, storage).ok).toBe(true);
		const restored = readChatSessionDraft("rejected", storage).composer;
		if (kind === "empty") {
			expect(restored).toMatchObject({ text: input.composerText, attachments: [sent] });
			expect(restored.delivery).toBeUndefined();
		} else {
			expect(restored.text).toBe(kind === "text" ? "next draft" : "");
			expect(restored.attachments).toEqual(kind === "attachment" ? [next] : []);
			expect(restored.delivery).toEqual(prepared.mutation);
		}
	});

	it("keeps the editable draft intact when optimistic preparation cannot persist", () => {
		const backing = new MemoryStorage();
		writeChatComposerText("unproven-optimistic", input.composerText, backing);
		const failing: DraftStorage = {
			getItem: backing.getItem.bind(backing), removeItem: backing.removeItem.bind(backing),
			setItem: () => { throw new DOMException("full", "QuotaExceededError"); },
		};
		expect(prepareChatComposerDelivery("unproven-optimistic", input, failing).ok).toBe(false);
		expect(readChatSessionDraft("unproven-optimistic", backing).composer.text).toBe(input.composerText);
		expect(readChatSessionDraft("unproven-optimistic", backing).composer.delivery).toBeUndefined();
	});

	it("skips a stale failed-save retry without changing a newer draft", () => {
		const storage = new MemoryStorage();
		const old = writeChatComposerText("failed-save", "draft A", storage);
		const newer = writeChatComposerText("failed-save", "draft B", storage);
		expect(writeChatComposerText("failed-save", "unsaved A", storage, old.draft.composer.revision)).toEqual(newer);
		expect(readChatSessionDraft("failed-save", storage).composer.text).toBe("draft B");
		expect(writeChatComposerText("failed-save", "latest draft", storage, newer.draft.composer.revision).draft.composer.text).toBe("latest draft");
	});

	it.each([
		null,
		{ text: 1, attachments: [] },
		{ text: "original", attachments: null },
		{ text: "original", attachments: [{ ...sent, id: "" }] },
		{ text: "original", attachments: [{ ...sent, path: "/outside-workspace" }] },
	])("rejects an invalid persisted sent snapshot: %j", (draft) => {
		const storage = new MemoryStorage();
		prepareChatComposerDelivery("invalid-snapshot", input, storage);
		for (const [key, raw] of storage.values) {
			const record = JSON.parse(raw);
			if (record.composer) {
				record.composer.delivery.draft = draft;
				storage.setItem(key, JSON.stringify(record));
			}
		}
		expect(readChatSessionDraft("invalid-snapshot", storage).composer.delivery).toBeUndefined();
	});

	it("keeps excerpt sends recoverable for editing after a definitive refusal", () => {
		const storage = new MemoryStorage();
		const excerpts = [{
			id: "excerpt-1", conversationId: "conversation-1", messageId: "message-1",
			revision: 2, text: "selected context", role: "assistant" as const,
		}];
		const prepared = prepareChatComposerDelivery("excerpt-refusal", { ...input, excerpts }, storage);
		if (!prepared.ok) throw new Error("Failed to prepare test delivery");
		expect(prepared.draft.composer).toMatchObject({
			revision: prepared.mutation.revision, text: input.composerText,
			attachments: [sent], excerpts,
		});
		expect(prepared.mutation.draft).toBeUndefined();
		expect(prepared.mutation.excerpts).toEqual(excerpts);

		expect(clearRejectedChatComposerDelivery("excerpt-refusal", input.clientMessageId, prepared.mutation.revision, storage).ok).toBe(true);
		const restored = readChatSessionDraft("excerpt-refusal", storage).composer;
		expect(restored).toMatchObject({ text: input.composerText, attachments: [sent], excerpts });
		expect(restored.delivery).toBeUndefined();
	});
});

describe("Chat draft storage", () => {
	it("persists transcript excerpts and journals the exact references for retry", () => {
		const storage = new MemoryStorage();
		const scope: ChatDraftScope = { sessionId: "excerpt-session", incarnation: "excerpt-session" };
		const excerpts = [{
			id: "excerpt-1",
			conversationId: "conversation-1",
			messageId: "message-1",
			revision: 2,
			text: "selected context",
			role: "assistant" as const,
		}];

		expect(writeChatExcerptReferences(scope, excerpts, storage).ok).toBe(true);
		expect(readChatSessionDraft(scope, storage).composer.excerpts).toEqual(excerpts);
		const prepared = prepareChatComposerDelivery(scope, {
			kind: "send",
			composerText: "follow up",
			attachments: [],
			excerpts,
			requestText: "follow up",
			clientMessageId: "delivery-1",
		}, storage);
		expect(prepared.ok).toBe(true);
		if (!prepared.ok) return;
		expect(prepared.mutation.excerpts).toEqual(excerpts);
		expect(clearAcceptedChatComposer(scope, prepared.mutation.revision, storage)).toMatchObject({
			ok: true,
			cleared: true,
		});
		expect(readChatSessionDraft(scope, storage).composer.excerpts ?? []).toEqual([]);
	});

	it("lets authoritative recreation purge once while every late obsolete callback fails closed", () => {
		const storage = new MemoryStorage();
		const first: ChatDraftScope = {
			sessionId: "session-recreated",
			incarnation: "2026-08-25T09:00:00.000Z",
		};
		const replacement: ChatDraftScope = {
			sessionId: first.sessionId,
			incarnation: "2026-08-26T09:00:00.000Z",
		};
		expect(activateChatDraftScope(first, storage)).toMatchObject({ ok: true });
		writeChatComposerText(first, "belongs to deleted session", storage);
		writeChatAttachments(
			first,
			[
				{
					id: "old-attachment",
					path: ".tallpine/attachments/old.png",
					name: "old.png",
					mimeType: "image/png",
					bytes: 10,
				},
			],
			storage,
		);
		const oldSend = prepareChatComposerDelivery(
			first,
			{
				kind: "steer",
				composerText: "belongs to deleted session",
				attachments: [],
				requestText: "belongs to deleted session",
				clientMessageId: "old-unresolved-delivery",
			},
			storage,
		);
		const oldEdit = prepareChatInlineEditDelivery(
			first,
			{
				turnId: "old-turn",
				text: "old edit",
				content: [],
				clientMessageId: "old-edit-delivery",
			},
			storage,
		);
		expect(oldSend.ok).toBe(true);
		expect(oldEdit.ok).toBe(true);
		expect(beginChatComposerMutation(first)).toBeTypeOf("symbol");
		expect(beginChatInlineEditMutation(first)).toBeTypeOf("symbol");

		expect(activateChatDraftScope(replacement, storage)).toMatchObject({
			ok: true,
			replaced: true,
		});
		expect(writeChatComposerText(replacement, "replacement draft", storage).ok).toBe(true);
		expect(
			writeChatAttachments(
				replacement,
				[
					{
						id: "new-attachment",
						path: ".tallpine/attachments/new.png",
						name: "new.png",
						mimeType: "image/png",
						bytes: 20,
					},
				],
				storage,
			).ok,
		).toBe(true);
		expect(
			writeChatInlineEdit(
				replacement,
				{ turnId: "new-turn", text: "replacement edit", content: [] },
				storage,
			).ok,
		).toBe(true);

		// These model late FileReader/staging, send, edit, and stale-render callbacks
		// from the deleted incarnation after the replacement already owns storage.
		expect(writeChatComposerText(first, "late old text", storage).ok).toBe(false);
		expect(
			writeChatAttachments(
				first,
				[
					{
						id: "late-old-attachment",
						path: ".tallpine/attachments/late-old.png",
						name: "late-old.png",
						mimeType: "image/png",
						bytes: 30,
					},
				],
				storage,
			).ok,
		).toBe(false);
		expect(
			markChatComposerDeliveryAccepted(
				first,
				"old-unresolved-delivery",
				oldSend.mutation!.revision,
				storage,
			).ok,
		).toBe(false);
		expect(
			markChatInlineEditDeliveryAccepted(
				first,
				"old-edit-delivery",
				oldEdit.mutation!.revision,
				storage,
			).ok,
		).toBe(false);
		expect(activateChatDraftScope(first, storage)).toMatchObject({
			ok: false,
			reason: "obsolete",
		});

		const restored = readChatSessionDraft(replacement, storage);
		expect(restored).toMatchObject({
			sessionId: replacement.sessionId,
			incarnation: replacement.incarnation,
			composer: {
				text: "replacement draft",
				attachments: [{ id: "new-attachment", path: ".tallpine/attachments/new.png" }],
			},
			inlineEdit: { turnId: "new-turn", text: "replacement edit" },
		});
		expect(restored.composer.delivery).toBeUndefined();
		expect(getChatComposerMutation(first)).toEqual({ pending: false });
		expect(getChatInlineEditMutation(first)).toEqual({ pending: false });
	});

	it("keeps both incarnations fail closed until an interrupted authoritative purge finishes", () => {
		const backing = new MemoryStorage();
		const first: ChatDraftScope = {
			sessionId: "session-purge",
			incarnation: "2026-08-25T09:00:00.000Z",
		};
		const replacement: ChatDraftScope = {
			sessionId: first.sessionId,
			incarnation: "2026-08-26T09:00:00.000Z",
		};
		expect(activateChatDraftScope(first, backing)).toMatchObject({ ok: true });
		writeChatComposerText(first, "obsolete", backing);
		const blockedRemoval: DraftStorage = {
			getItem: backing.getItem.bind(backing),
			setItem: backing.setItem.bind(backing),
			removeItem: () => {
				throw new DOMException("blocked", "SecurityError");
			},
		};

		expect(activateChatDraftScope(replacement, blockedRemoval)).toMatchObject({
			ok: false,
			reason: "storage",
		});
		expect(writeChatComposerText(first, "late obsolete write", backing).ok).toBe(false);
		expect(writeChatComposerText(replacement, "too early", backing).ok).toBe(false);
		expect(backing.values.get(`ao.chat.draft:${encodeURIComponent(first.sessionId)}`)).toContain(
			"obsolete",
		);

		expect(activateChatDraftScope(replacement, backing)).toMatchObject({
			ok: true,
			replaced: true,
		});
		expect(writeChatComposerText(replacement, "replacement draft", backing).ok).toBe(true);
		expect(readChatSessionDraft(replacement, backing).composer.text).toBe("replacement draft");
		expect(writeChatComposerText(first, "still obsolete", backing).ok).toBe(false);
	});

	it("purges retained receipts when an authoritative incarnation replaces their scope", () => {
		const storage = new MemoryStorage();
		const first: ChatDraftScope = {
			sessionId: "session-retained-receipts",
			incarnation: "2026-08-25T09:00:00.000Z",
		};
		const replacement: ChatDraftScope = {
			sessionId: first.sessionId,
			incarnation: "2026-08-26T09:00:00.000Z",
		};
		expect(activateChatDraftScope(first, storage)).toMatchObject({ ok: true });

		const composerRevision = writeChatComposerText(first, "accepted", storage).draft.composer
			.revision;
		const composerToken = beginChatComposerMutation(first)!;
		finishChatComposerMutation(
			first,
			composerToken,
			composerRevision,
			clearAcceptedChatComposer(first, composerRevision, storage),
		);
		const inlineRevision = writeChatInlineEdit(
			first,
			{ turnId: "turn-1", text: "accepted edit", content: [] },
			storage,
		).draft.inlineEdit!.revision;
		const inlineToken = beginChatInlineEditMutation(first)!;
		finishChatInlineEditMutation(
			first,
			inlineToken,
			inlineRevision,
			clearAcceptedChatInlineEdit(first, inlineRevision, storage),
		);
		expect(getChatComposerMutation(first).accepted).toBeDefined();
		expect(getChatInlineEditMutation(first).accepted).toBeDefined();

		expect(activateChatDraftScope(replacement, storage)).toMatchObject({
			ok: true,
			replaced: true,
			previousIncarnation: first.incarnation,
		});
		expect(getChatComposerMutation(first)).toEqual({ pending: false });
		expect(getChatInlineEditMutation(first)).toEqual({ pending: false });
	});

	it("warned abandon clears only an uncertain steer journal", () => {
		const storage = new MemoryStorage();
		const scope: ChatDraftScope = { sessionId: "session-abandon", incarnation: "one" };
		const attachment = {
			id: "staged",
			path: ".tallpine/attachments/staged.png",
			name: "staged.png",
			mimeType: "image/png",
			bytes: 10,
		};
		const prepared = prepareChatComposerDelivery(
			scope,
			{
				kind: "steer",
				composerText: "possibly delivered",
				attachments: [attachment],
				requestText: "possibly delivered",
				clientMessageId: "uncertain-steer",
			},
			storage,
		);
		expect(prepared.ok).toBe(true);

		expect(
			clearUncertainChatComposerDelivery(
				scope,
				"uncertain-steer",
				prepared.mutation!.revision,
				storage,
			),
		).toMatchObject({ ok: true });
		expect(readChatSessionDraft(scope, storage).composer).toMatchObject({
			text: "possibly delivered",
			attachments: [attachment],
		});
		expect(readChatSessionDraft(scope, storage).composer.delivery).toBeUndefined();
	});
	it("round-trips independent composer, attachment, and inline-edit state per session", () => {
		const storage = new MemoryStorage();
		writeChatComposerText("session/a", "composer A", storage);
		writeChatAttachments(
			"session/a",
			[
				{
					id: "attachment-a",
					path: ".tallpine/attachments/attachment-a.png",
					name: "a.png",
					mimeType: "image/png",
					bytes: 4,
				},
			],
			storage,
		);
		writeChatInlineEdit(
			"session/a",
			{
				turnId: "turn-a",
				text: "edit A",
				content: [{ type: "image", name: "a.png" }],
			},
			storage,
		);
		writeChatComposerText("session/b", "composer B", storage);

		const sessionA = readChatSessionDraft("session/a", storage);
		expect(sessionA.composer.text).toBe("composer A");
		expect(sessionA.composer.attachments).toEqual([
			expect.objectContaining({
				id: "attachment-a",
				path: ".tallpine/attachments/attachment-a.png",
			}),
		]);
		expect(sessionA.inlineEdit).toEqual(expect.objectContaining({ turnId: "turn-a", text: "edit A" }));
		expect(readChatSessionDraft("session/b", storage).composer.text).toBe("composer B");
	});

	it("does not clear a composer revision changed while an accepted send was pending", () => {
		const storage = new MemoryStorage();
		const accepted = writeChatComposerText("session-a", "submitted", storage).draft.composer.revision;
		writeChatComposerText("session-a", "newer input", storage);

		const staleClear = clearAcceptedChatComposer("session-a", accepted, storage);
		expect(staleClear).toMatchObject({ ok: true, cleared: false });
		expect(readChatSessionDraft("session-a", storage).composer.text).toBe("newer input");

		const whitespaceRevision = writeChatComposerText("session-a", "submitted ", storage).draft.composer.revision;
		expect(clearAcceptedChatComposer("session-a", accepted, storage)).toMatchObject({
			ok: true,
			cleared: false,
		});
		expect(readChatSessionDraft("session-a", storage).composer.text).toBe("submitted ");

		expect(clearAcceptedChatComposer("session-a", whitespaceRevision, storage)).toMatchObject({
			ok: true,
			cleared: true,
		});
		expect(readChatSessionDraft("session-a", storage).composer.text).toBe("");
	});

	it("clears inline-edit metadata without touching the independent composer", () => {
		const storage = new MemoryStorage();
		writeChatComposerText("session-a", "keep composer", storage);
		writeChatInlineEdit("session-a", { turnId: "turn-a", text: "discard edit", content: [] }, storage);

		expect(writeChatInlineEdit("session-a", undefined, storage).ok).toBe(true);
		const restored = readChatSessionDraft("session-a", storage);
		expect(restored.inlineEdit).toBeUndefined();
		expect(restored.composer.text).toBe("keep composer");
	});

	it("does not clear a newer inline edit when an older accepted edit completes", () => {
		const storage = new MemoryStorage();
		const accepted = writeChatInlineEdit(
			"session-a",
			{ turnId: "turn-a", text: "submitted edit", content: [] },
			storage,
		).draft.inlineEdit?.revision;
		expect(accepted).toBeTypeOf("string");
		writeChatInlineEdit("session-a", { turnId: "turn-a", text: "newer remounted edit", content: [] }, storage);

		expect(clearAcceptedChatInlineEdit("session-a", accepted!, storage)).toMatchObject({
			ok: true,
			cleared: false,
		});
		expect(readChatSessionDraft("session-a", storage).inlineEdit?.text).toBe("newer remounted edit");
	});

	it("rejects corrupt and foreign-session records", () => {
		const storage = new MemoryStorage();
		const key = `ao.chat.draft:${encodeURIComponent("session-a")}`;
		storage.setItem(key, "not json");
		expect(readChatSessionDraft("session-a", storage).composer.text).toBe("");
		expect(writeChatComposerText("session-a", "recovered", storage).ok).toBe(true);
		expect(readChatSessionDraft("session-a", storage).composer.text).toBe("recovered");

		storage.setItem(
			key,
			JSON.stringify({
				schemaVersion: 1,
				sessionId: "session-b",
				composer: { revision: 1, text: "leak", attachments: [] },
			}),
		);
		expect(readChatSessionDraft("session-a", storage).composer.text).toBe("");
	});

	it("reports quota and removal failures instead of silently claiming durability", () => {
		const unreadableStorage: DraftStorage = {
			getItem: () => {
				throw new DOMException("blocked", "SecurityError");
			},
			setItem: () => undefined,
			removeItem: () => undefined,
		};
		expect(writeChatAttachments("session-a", [], unreadableStorage).ok).toBe(false);
		expect(clearAcceptedChatComposer("session-a", 0, unreadableStorage)).toMatchObject({
			ok: false,
			cleared: false,
		});

		const quotaStorage: DraftStorage = {
			getItem: () => null,
			setItem: () => {
				throw new DOMException("full", "QuotaExceededError");
			},
			removeItem: () => undefined,
		};
		expect(writeChatComposerText("session-a", "not durable", quotaStorage).ok).toBe(false);

		const backing = new MemoryStorage();
		const accepted = writeChatComposerText("session-a", "accepted", backing).draft.composer.revision;
		const removalFailure: DraftStorage = {
			getItem: (key) => backing.getItem(key),
			setItem: (key, value) => backing.setItem(key, value),
			removeItem: () => {
				throw new DOMException("blocked", "SecurityError");
			},
		};
		expect(clearAcceptedChatComposer("session-a", accepted, removalFailure)).toMatchObject({
			ok: false,
			cleared: false,
		});
		expect(readChatSessionDraft("session-a", backing).composer.text).toBe("accepted");
	});
});
