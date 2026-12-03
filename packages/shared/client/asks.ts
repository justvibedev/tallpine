/** Owner asks of a project: list and answer (moved from desktop lib/ask-api.ts). */

import type { components } from "../api/schema";
import type { ApiClient } from "./api-client";
import { failRequest } from "./errors";

export type OwnerAsk = components["schemas"]["OwnerAsk"];

/** Under the project's backlog key, so a backlog_changed event (kind "ask") refetches it. */
export const projectAsksKey = (projectId: string) => ["backlog", projectId, "asks"] as const;

const ASKS = "/api/v1/projects/{projectId}/asks" as const;
const ANSWER = "/api/v1/projects/{projectId}/asks/{ref}/answer" as const;

/**
 * The project's asks, oldest first. All states: the strip shows the open ones
 * and a re-asked card looks up the earlier answer among the rest.
 */
export async function listProjectAsks(client: ApiClient, projectId: string): Promise<OwnerAsk[]> {
	const { data, error, response } = await client.GET(ASKS, { params: { path: { projectId }, query: { state: "all" } } });
	if (error || response?.ok === false) failRequest(error, response);
	return data?.asks ?? [];
}

/** The owner's answer: a chosen option id, or free text ("Other"). */
export type AskAnswerInput = { option: string; other?: undefined } | { other: string; option?: undefined };

/** deliveryFailed: recorded, but no live orchestrator got the reply. */
export async function answerAsk(
	client: ApiClient,
	projectId: string,
	ref: string,
	input: AskAnswerInput,
): Promise<{ ask: OwnerAsk; deliveryFailed: boolean }> {
	const { data, error, response } = await client.POST(ANSWER, { params: { path: { projectId, ref } }, body: input });
	if (error || response?.ok === false || !data) failRequest(error, response);
	return { ask: data.ask, deliveryFailed: data.deliveryFailed === true };
}
