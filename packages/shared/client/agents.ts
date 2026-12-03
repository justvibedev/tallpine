/** Agent catalog commands: re-detect installed agents, read or refresh an agent's models. */

import type { ApiClient, JsonResult } from "./api-client";
import { failRequest } from "./errors";

export type AgentRefreshResult = JsonResult<"/api/v1/agents/refresh", "post">;
export type AgentModelCatalogResult = JsonResult<"/api/v1/agents/{agent}/models", "get">;

/** Re-detect the agents installed on the daemon's machine. */
export async function refreshAgents(client: ApiClient, fallback?: string): Promise<AgentRefreshResult | undefined> {
	const { data, error, response } = await client.POST("/api/v1/agents/refresh");
	if (error || response?.ok === false) failRequest(error, response, fallback);
	return data;
}

export type AgentModelsQuery = {
	/** Project whose agent settings scope the catalog; empty for the global one. */
	projectId?: string;
	/** Skip per-account usage, returning only the catalog. */
	catalogOnly?: boolean;
};

const modelsQuery = (query: AgentModelsQuery) => ({
	projectId: query.projectId || undefined,
	...(query.catalogOnly ? { catalogOnly: true } : {}),
});

/** The daemon's cached model catalog for one agent. */
export async function getAgentModels(client: ApiClient, agent: string, query: AgentModelsQuery = {}, signal?: AbortSignal) {
	const { data, error, response } = await client.GET("/api/v1/agents/{agent}/models", {
		signal,
		params: { path: { agent }, query: modelsQuery(query) },
	});
	if (error || response?.ok === false || !data) failRequest(error, response);
	return data;
}

/** Asks the agent for its models again; `revalidate` keeps serving the cache while it does. */
export async function refreshAgentModels(
	client: ApiClient,
	agent: string,
	query: AgentModelsQuery & { revalidate?: boolean } = {},
	signal?: AbortSignal,
) {
	const { data, error, response } = await client.POST("/api/v1/agents/{agent}/models/refresh", {
		signal,
		params: { path: { agent }, query: { ...modelsQuery(query), revalidate: query.revalidate || undefined } },
	});
	if (error || response?.ok === false || !data) failRequest(error, response);
	return data;
}
