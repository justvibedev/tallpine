/** Session and lane commands: rename a session, end a lane orchestrator. */

import type { ApiClient } from "./api-client";
import { failRequest } from "./errors";

/**
 * Rename the session shown on the board without changing its conversation
 * history. The daemon enforces the same 100-character limit as spawn `--name`.
 */
export async function renameSession(client: ApiClient, sessionId: string, displayName: string): Promise<void> {
	const { error, response } = await client.PATCH("/api/v1/sessions/{sessionId}", {
		params: { path: { sessionId } },
		body: { displayName },
	});
	if (error || response?.ok === false) failRequest(error, response, `Failed to rename session${response ? ` (${response.status})` : ""}`);
}

export type EndLaneResult = {
	/** Orchestrator the lane's live workers moved to; empty for a dry run. */
	orchestrator: string;
	/** Live workers that moved (dry run: that would move). */
	workers: string[];
};

/**
 * Fully remove a lane orchestrator and hand its live workers to the default
 * orchestrator. With `dryRun` nothing changes: the daemon returns the workers
 * that would move, or refuses when the orchestrator's worktree holds unsaved work.
 */
export async function endLane(client: ApiClient, orchestratorId: string, options: { dryRun?: boolean } = {}): Promise<EndLaneResult> {
	const { data, error, response } = await client.POST("/api/v1/orchestrators/end", {
		body: { sessionId: orchestratorId, dryRun: options.dryRun || undefined },
	});
	if (error || response?.ok === false || !data) failRequest(error, response, `Failed to end the lane (${response?.status})`);
	return { orchestrator: data.orchestrator ?? "", workers: data.workers ?? [] };
}
