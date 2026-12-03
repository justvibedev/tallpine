import { describe, expect, it } from "vitest";
import { ApiError } from "./errors";
import { errorResponse, fakeClient, fakeHttpClient } from "./fake-transport";
import { clearNotifications, deleteNotification, listNotifications, markNotificationsRead } from "./notifications";
import {
	cancelSessionReview,
	getSessionReviews,
	killSessionReviewer,
	requestSessionRereview,
	resolveSessionReviewComment,
	restoreSessionReviewer,
	sendReviewFeedback,
	switchSessionReviewer,
	triggerSessionReview,
} from "./reviews";

describe("notifications", () => {
	it("lists a page with status, limit and cursor; drops an empty cursor", async () => {
		const { client, calls } = fakeClient(() => Response.json({ notifications: [], unreadCount: 0 }));
		await listNotifications(client, { status: "unread", limit: 50, cursor: "" });
		await listNotifications(client, { status: "all", limit: 50, cursor: "c2" });
		expect(calls.map((c) => c.query)).toEqual([
			{ status: "unread", limit: "50" },
			{ status: "all", limit: "50", cursor: "c2" },
		]);
	});

	it("marks all read with an empty body, or exactly the given ids", async () => {
		const { client, calls } = fakeClient(() => Response.json({ updatedCount: 2 }));
		expect(await markNotificationsRead(client, [])).toBe(2);
		await markNotificationsRead(client, ["n1"]);
		expect(calls.map((c) => [c.method, c.path, c.body])).toEqual([
			["POST", "/api/v1/notifications/read-all", {}],
			["POST", "/api/v1/notifications/read-all", { ids: ["n1"] }],
		]);
	});

	it("clears all, and deletes one treating 404 as already gone", async () => {
		const { client, calls } = fakeClient((call) =>
			call.path.endsWith("/gone") ? errorResponse(404, "NOT_FOUND", "gone") : Response.json({ clearedCount: 1, notification: { id: "n1" } }),
		);
		expect(await clearNotifications(client)).toMatchObject({ clearedCount: 1 });
		expect(await deleteNotification(client, "n1")).toEqual({ id: "n1" });
		expect(await deleteNotification(client, "gone")).toBeNull();
		expect(calls.map((c) => `${c.method} ${c.path}`)).toEqual([
			"DELETE /api/v1/notifications",
			"DELETE /api/v1/notifications/n1",
			"DELETE /api/v1/notifications/gone",
		]);
	});

	it("treats a notification already gone as deleted over the throwing HTTP transport", async () => {
		const gone = fakeHttpClient(() => errorResponse(404, "NOT_FOUND", "gone"));
		expect(await deleteNotification(gone.client, "n1")).toBeNull();
		const refused = fakeHttpClient(() => errorResponse(403, "FORBIDDEN", "no"));
		await expect(deleteNotification(refused.client, "n1")).rejects.toMatchObject({ status: 403, code: "FORBIDDEN" });
	});

	it("uses its fallback message when the daemon sends no envelope", async () => {
		const { client } = fakeClient(() => new Response("", { status: 500 }));
		await expect(listNotifications(client, { status: "all" })).rejects.toMatchObject({ status: 500, message: "Could not load notifications" });
	});
});

describe("reviews", () => {
	it("reads a session's reviews, defaulting an empty answer", async () => {
		const { client, calls } = fakeClient(() => new Response(null, { status: 200, headers: { "Content-Length": "0" } }));
		expect(await getSessionReviews(client, "s1")).toMatchObject({ reviews: [], runs: [], activeReviewers: [], queuedReviews: [] });
		expect(calls[0]).toMatchObject({ method: "GET", path: "/api/v1/sessions/s1/reviews" });
	});

	it("triggers a review and reports a reused pass (200) apart from a new one (201)", async () => {
		let status = 201;
		const { client, calls } = fakeClient(() => Response.json({ reviews: [] }, { status }));
		expect((await triggerSessionReview(client, "s1", { rerun: true })).reused).toBe(false);
		status = 200;
		expect((await triggerSessionReview(client, "s1")).reused).toBe(true);
		expect(calls.map((c) => c.body)).toEqual([{ rerun: true }, undefined]);
	});

	it("sends each reviewer command to its route", async () => {
		const { client, calls } = fakeClient(() => Response.json({}));
		await cancelSessionReview(client, "s1");
		await killSessionReviewer(client, "s1");
		await switchSessionReviewer(client, "s1", { harness: "codex" });
		await restoreSessionReviewer(client, "s1");
		await requestSessionRereview(client, "s1", { pullRequestUrl: "u", reviewerId: "r" });
		await resolveSessionReviewComment(client, "s1", { pullRequestUrl: "u", commentUrl: "c" });
		expect(calls.map((c) => [c.path.replace("/api/v1/sessions/s1/reviews", ""), c.body])).toEqual([
			["/cancel", undefined],
			["/kill", undefined],
			["/switch", { harness: "codex" }],
			["/restore", undefined],
			["/rerequest", { pullRequestUrl: "u", reviewerId: "r" }],
			["/comments/resolve", { pullRequestUrl: "u", commentUrl: "c" }],
		]);
	});

	it("sends review feedback as a reference, never as text", async () => {
		const { client, calls } = fakeClient(() => Response.json({}));
		await sendReviewFeedback(client, "s1", { kind: "review_run", reviewRunId: "run-1" });
		expect(calls[0]).toMatchObject({ method: "POST", path: "/api/v1/sessions/s1/review-feedback", body: { kind: "review_run", reviewRunId: "run-1" } });
	});

	it("throws ApiError with the caller's fallback when the envelope has no message", async () => {
		const { client } = fakeClient(() => Response.json({ code: "REVIEW_BUSY" }, { status: 409 }));
		const failure = await cancelSessionReview(client, "s1", "Unable to cancel").catch((error: unknown) => error);
		expect(failure).toBeInstanceOf(ApiError);
		expect(failure).toMatchObject({ status: 409, code: "REVIEW_BUSY", message: "Unable to cancel" });
	});
});
