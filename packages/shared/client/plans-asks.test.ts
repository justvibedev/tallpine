import { describe, expect, it } from "vitest";
import { earlierAsk, asksForChat, laneAsksElsewhere } from "../ask/model";
import { answerAsk, listProjectAsks, type OwnerAsk } from "./asks";
import { ApiError } from "./errors";
import { errorResponse, fakeClient, fakeHttpClient } from "./fake-transport";
import {
	acceptPlanDefaults,
	answerPlan,
	approvePlan,
	buildPlanAnyway,
	cancelPlan,
	commentOnPlan,
	getItemPlan,
	isPlannerEnabled,
	listProjectPlans,
	replanItem,
	startPlan,
} from "./plans";

const plan = { ref: "B1" };

describe("plans", () => {
	it("lists plans, and answers empty while the planner switch is off (404)", async () => {
		const { client, calls } = fakeClient(() => Response.json({ plans: [{ ref: "B1" }] }));
		expect(await listProjectPlans(client, "p 1")).toEqual([{ ref: "B1" }]);
		expect(calls[0]).toMatchObject({ method: "GET", path: "/api/v1/projects/p%201/plans" });
		const off = fakeClient(() => errorResponse(404, "NOT_FOUND", "off"));
		expect(await listProjectPlans(off.client, "p")).toEqual([]);
		expect(await getItemPlan(off.client, "p", "B1")).toBeNull();
		expect(await isPlannerEnabled(off.client, "p")).toBe(false);
		expect(await isPlannerEnabled(client, "p")).toBe(true);
	});

	it("reads the planner switch being off the same over the throwing HTTP transport", async () => {
		const off = fakeHttpClient(() => errorResponse(404, "NOT_FOUND", "off"));
		expect(await listProjectPlans(off.client, "p")).toEqual([]);
		expect(await getItemPlan(off.client, "p", "B1")).toBeNull();
		expect(await isPlannerEnabled(off.client, "p")).toBe(false);
		const on = fakeHttpClient(() => Response.json({ plans: [] }));
		expect(await isPlannerEnabled(on.client, "p")).toBe(true);
		const refused = fakeHttpClient(() => errorResponse(500, "INTERNAL", "boom"));
		await expect(listProjectPlans(refused.client, "p")).rejects.toMatchObject({ status: 500, code: "INTERNAL" });
	});

	it("reads one item's plan", async () => {
		const { client, calls } = fakeClient(() => Response.json({ plan }));
		expect(await getItemPlan(client, "p", "B1")).toEqual(plan);
		expect(calls[0]).toMatchObject({ method: "GET", path: "/api/v1/projects/p/backlog/B1/plan" });
	});

	it("sends every owner action to its route with its body and returns the plan", async () => {
		const { client, calls } = fakeClient(() => Response.json({ plan }));
		await answerPlan(client, "p", "B1", { answers: [] } as never);
		await acceptPlanDefaults(client, "p", "B1");
		await approvePlan(client, "p", "B1", "  ship it ");
		await approvePlan(client, "p", "B1");
		await startPlan(client, "p", "B1");
		await replanItem(client, "p", "B1", "again");
		await commentOnPlan(client, "p", "B1", " why? ");
		await cancelPlan(client, "p", "B1");
		expect(await buildPlanAnyway(client, "p", "B1")).toEqual(plan);
		expect(calls.map((c) => [c.path.replace("/api/v1/projects/p/backlog/B1/plan", ""), c.body])).toEqual([
			["/answers", { answers: [] }],
			["/defaults", {}],
			["/approve", { comment: "ship it" }],
			["/approve", {}],
			["", undefined],
			["/replan", { comment: "again" }],
			["/comment", { text: "why?" }],
			["/cancel", undefined],
			["/build-anyway", {}],
		]);
		expect(calls.every((c) => c.method === "POST")).toBe(true);
	});

	it("throws the daemon's refusal as ApiError with its code and message", async () => {
		const { client } = fakeClient(() => errorResponse(409, "PLAN_STALE", "The plan changed."));
		const failure = await approvePlan(client, "p", "B1").catch((error: unknown) => error);
		expect(failure).toBeInstanceOf(ApiError);
		expect(failure).toMatchObject({ status: 409, code: "PLAN_STALE", message: "The plan changed.", requestId: "req-1" });
	});
});

const ask = (fields: Partial<OwnerAsk>): OwnerAsk => ({ id: "1", ref: "A1", text: "?", options: [], recommended: "", state: "open", ...fields }) as OwnerAsk;

describe("asks", () => {
	it("lists every state of the project's asks", async () => {
		const { client, calls } = fakeClient(() => Response.json({ asks: [ask({})] }));
		expect(await listProjectAsks(client, "p")).toHaveLength(1);
		expect(calls[0]).toMatchObject({ method: "GET", path: "/api/v1/projects/p/asks", query: { state: "all" } });
	});

	it("answers an ask and reports a failed delivery", async () => {
		const { client, calls } = fakeClient(() => Response.json({ ask: ask({ state: "answered" }), deliveryFailed: true }));
		const result = await answerAsk(client, "p", "A1", { option: "yes" });
		expect(result.deliveryFailed).toBe(true);
		expect(calls[0]).toMatchObject({ method: "POST", path: "/api/v1/projects/p/asks/A1/answer", body: { option: "yes" } });
	});

	it("throws the refusal with the daemon's message", async () => {
		const { client } = fakeClient(() => errorResponse(409, "ASK_CLOSED", "Already answered."));
		await expect(answerAsk(client, "p", "A1", { other: "x" })).rejects.toMatchObject({ code: "ASK_CLOSED", message: "Already answered." });
	});
});

describe("ask model", () => {
	const asks = [
		ask({ ref: "A1", state: "answered" }),
		ask({ ref: "A2", lane: "ui" }),
		ask({ ref: "A3" }),
		ask({ ref: "A4", reaskOf: "A1" }),
	];
	it("puts un-laned open asks in the main chat and lane asks in their lane", () => {
		expect(asksForChat(asks, undefined).map((a) => a.ref)).toEqual(["A3", "A4"]);
		expect(asksForChat(asks, "ui").map((a) => a.ref)).toEqual(["A2"]);
		expect(laneAsksElsewhere(asks, undefined).map((a) => a.ref)).toEqual(["A2"]);
		expect(laneAsksElsewhere(asks, "ui")).toEqual([]);
	});
	it("finds the earlier ask a re-ask repeats", () => {
		expect(earlierAsk(asks, asks[3])?.ref).toBe("A1");
		expect(earlierAsk(asks, asks[2])).toBeUndefined();
	});
});
