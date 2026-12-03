import { describe, expect, it } from "vitest";
import { apiErrorCode } from "./errors";
import { editConversationTurn, sendConversationMessage, steerConversation, steerQueuedTurn } from "./conversation";
import { errorResponse, fakeClient } from "./fake-transport";
import { endLane, renameSession } from "./sessions";

describe("conversation commands", () => {
	it("sends a message, marking attachment uploads", async () => {
		const { client, calls } = fakeClient(() => Response.json({ turnId: "t1", duplicate: false }, { status: 202 }));
		const body = { text: "hi", clientMessageId: "m1" } as never;
		expect(await sendConversationMessage(client, "s1", body)).toMatchObject({ turnId: "t1" });
		await sendConversationMessage(client, "s1", body, { hasAttachments: true });
		expect(calls[0]).toMatchObject({ method: "POST", path: "/api/v1/sessions/s1/conversation/messages", body: { text: "hi", clientMessageId: "m1" } });
		expect(calls[0].headers.get("X-AO-Attachment-Upload")).toBeNull();
		expect(calls[1].headers.get("X-AO-Attachment-Upload")).toBe("1");
	});

	it("steers the running turn and promotes a queued turn", async () => {
		const { client, calls } = fakeClient(() => Response.json({ providerTurnId: "p1" }, { status: 202 }));
		await steerConversation(client, "s1", { text: "also this", clientMessageId: "m2" } as never, { hasAttachments: true });
		await steerQueuedTurn(client, "s1", "t 2");
		expect(calls.map((c) => [c.path, c.body])).toEqual([
			["/api/v1/sessions/s1/conversation/steer", { text: "also this", clientMessageId: "m2" }],
			["/api/v1/sessions/s1/conversation/turns/t%202/steer", undefined],
		]);
		expect(calls[0].headers.get("X-AO-Attachment-Upload")).toBe("1");
	});

	it("edits a sent turn", async () => {
		const { client, calls } = fakeClient(() => Response.json({ turnId: "t3", activeBranchId: "b", sourceBranchId: "a" }, { status: 202 }));
		expect(await editConversationTurn(client, "s1", "t1", { text: "fixed", clientMessageId: "m3" })).toMatchObject({ turnId: "t3" });
		expect(calls[0]).toMatchObject({ path: "/api/v1/sessions/s1/conversation/turns/t1/edit", body: { text: "fixed", clientMessageId: "m3" } });
	});

	it("keeps a refusal's code so callers can classify it", async () => {
		const { client } = fakeClient(() => errorResponse(409, "CHAT_NO_ACTIVE_TURN", "No turn is running."));
		const failure = await steerConversation(client, "s1", { text: "x" } as never).catch((error: unknown) => error);
		expect(apiErrorCode(failure)).toBe("CHAT_NO_ACTIVE_TURN");
		expect(failure).toMatchObject({ status: 409, message: "No turn is running." });
	});
});

describe("sessions and lanes", () => {
	it("renames a session", async () => {
		const { client, calls } = fakeClient(() => Response.json({}));
		await renameSession(client, "s1", "New name");
		expect(calls[0]).toMatchObject({ method: "PATCH", path: "/api/v1/sessions/s1", body: { displayName: "New name" } });
	});

	it("names the status when a rename fails without a message", async () => {
		const { client } = fakeClient(() => new Response("", { status: 500 }));
		await expect(renameSession(client, "s1", "x")).rejects.toMatchObject({ message: "Failed to rename session (500)" });
	});

	it("ends a lane, sending dryRun only when asked", async () => {
		const { client, calls } = fakeClient(() => Response.json({ orchestrator: "o1", workers: ["w1"] }));
		expect(await endLane(client, "lane-1", { dryRun: true })).toEqual({ orchestrator: "o1", workers: ["w1"] });
		await endLane(client, "lane-1");
		expect(calls.map((c) => c.body)).toEqual([{ sessionId: "lane-1", dryRun: true }, { sessionId: "lane-1" }]);
		expect(calls[0].path).toBe("/api/v1/orchestrators/end");
	});

	it("surfaces the daemon's refusal to end a lane with unsaved work", async () => {
		const { client } = fakeClient(() => errorResponse(409, "LANE_DIRTY", "The lane has unsaved work."));
		await expect(endLane(client, "lane-1")).rejects.toMatchObject({ code: "LANE_DIRTY", message: "The lane has unsaved work." });
	});
});
