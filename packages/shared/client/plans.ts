/** Project plans: list, read and every owner action on one plan (moved from desktop lib/plan-api.ts). */

import type { components } from "../api/schema";
import { PLAN_PATHS, isPlannerOff } from "../api/plan";
import { commentBody } from "../plan/plan-comments";
import type { ApiClient } from "./api-client";
import { failRequest, settle, settledStatus } from "./errors";

export type PlanView = components["schemas"]["PlanView"];
export type ProjectPlan = components["schemas"]["ProjectPlan"];
export type PlanAnswersRequest = components["schemas"]["PlanAnswersRequest"];

export const projectPlansKey = (projectId: string) => ["backlog", projectId, "plans"] as const;
export const itemPlanKey = (projectId: string, ref: string) => ["backlog", projectId, "plan", ref] as const;
export const plannerEnabledKey = (projectId: string) => ["backlog", projectId, "planner-enabled"] as const;

type Params = { params: { path: { projectId: string; ref: string } } };
const at = (projectId: string, ref: string): Params => ({ params: { path: { projectId, ref } } });

/** Plans of a project that still wait on someone. Empty while the planner switch is off (404). */
export async function listProjectPlans(client: ApiClient, projectId: string): Promise<ProjectPlan[]> {
	const result = await settle(client.GET(PLAN_PATHS.list, { params: { path: { projectId } } }));
	if (isPlannerOff(settledStatus(result))) return [];
	const { data, error, response } = result;
	if (error || response?.ok === false) failRequest(error, response);
	return data?.plans ?? [];
}

/** The item's full plan record, with the stale flag. Null when there is none or the planner is off. */
export async function getItemPlan(client: ApiClient, projectId: string, ref: string): Promise<PlanView | null> {
	const result = await settle(client.GET(PLAN_PATHS.item, at(projectId, ref)));
	if (isPlannerOff(settledStatus(result))) return null;
	const { data, error, response } = result;
	if (error || response?.ok === false || !data) failRequest(error, response);
	return data.plan;
}

/** Whether this daemon's planner switch is on: the plans list answers 404 while it is off. */
export async function isPlannerEnabled(client: ApiClient, projectId: string): Promise<boolean> {
	const { response } = await settle(client.GET(PLAN_PATHS.list, { params: { path: { projectId } } }));
	return response?.ok === true;
}

type PlanResult = { data?: { plan: PlanView }; error?: unknown; response: Response };
function planOf({ data, error, response }: PlanResult): PlanView {
	if (error || response?.ok === false || !data) failRequest(error, response);
	return data.plan;
}

export async function answerPlan(client: ApiClient, projectId: string, ref: string, body: PlanAnswersRequest): Promise<PlanView> {
	return planOf(await client.POST(PLAN_PATHS.answers, { ...at(projectId, ref), body }));
}

export async function acceptPlanDefaults(client: ApiClient, projectId: string, ref: string): Promise<PlanView> {
	return planOf(await client.POST(PLAN_PATHS.defaults, { ...at(projectId, ref), body: {} }));
}

/** Approves the plan; with a comment the approval waits until the planner accepts it. */
export async function approvePlan(client: ApiClient, projectId: string, ref: string, comment?: string): Promise<PlanView> {
	return planOf(await client.POST(PLAN_PATHS.approve, { ...at(projectId, ref), body: commentBody(comment) }));
}

export async function startPlan(client: ApiClient, projectId: string, ref: string): Promise<PlanView> {
	return planOf(await client.POST(PLAN_PATHS.item, at(projectId, ref)));
}

/** Plans again; a comment becomes the new planner's instructions. */
export async function replanItem(client: ApiClient, projectId: string, ref: string, comment?: string): Promise<PlanView> {
	return planOf(await client.POST(PLAN_PATHS.replan, { ...at(projectId, ref), body: commentBody(comment) }));
}

/** Comments on the whole submitted plan; its planner answers. */
export async function commentOnPlan(client: ApiClient, projectId: string, ref: string, text: string): Promise<PlanView> {
	return planOf(await client.POST(PLAN_PATHS.comment, { ...at(projectId, ref), body: { text: text.trim() } }));
}

export async function cancelPlan(client: ApiClient, projectId: string, ref: string): Promise<PlanView> {
	return planOf(await client.POST(PLAN_PATHS.cancel, at(projectId, ref)));
}

export async function buildPlanAnyway(client: ApiClient, projectId: string, ref: string): Promise<PlanView> {
	return planOf(await client.POST(PLAN_PATHS.buildAnyway, { ...at(projectId, ref), body: {} }));
}
