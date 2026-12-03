/** Shell terminals on one daemon: list, open, retitle and close. */

import type { components } from "../api/schema";
import type { ApiClient, JsonBody } from "./api-client";
import { apiErrorCode, failRequest, settle } from "./errors";

export type ShellTerminalResponse = components["schemas"]["ShellTerminalResponse"];
export type OpenShellTerminalBody = JsonBody<"/api/v1/shell-terminals", "post">;

export async function listShellTerminals(client: ApiClient): Promise<ShellTerminalResponse[]> {
	const { data, error, response } = await client.GET("/api/v1/shell-terminals");
	if (error || response?.ok === false) failRequest(error, response);
	return data?.shellTerminals ?? [];
}

export async function openShellTerminal(client: ApiClient, body: OpenShellTerminalBody): Promise<ShellTerminalResponse> {
	const { data, error, response } = await client.POST("/api/v1/shell-terminals", { body });
	if (error || response?.ok === false) failRequest(error, response);
	if (!data) throw new Error("Daemon returned no shell terminal");
	return data.shellTerminal;
}

export async function retitleShellTerminal(client: ApiClient, handleId: string, title: string): Promise<ShellTerminalResponse> {
	const { data, error, response } = await client.PATCH("/api/v1/shell-terminals/{handleId}", {
		params: { path: { handleId } },
		body: { title },
	});
	if (error || response?.ok === false) failRequest(error, response);
	if (!data) throw new Error("Daemon returned no shell terminal");
	return data.shellTerminal;
}

/**
 * Closes a shell terminal. A daemon that no longer has the record already holds
 * the requested end state, so SHELL_TERMINAL_NOT_FOUND counts as closed.
 */
export async function closeShellTerminal(client: ApiClient, handleId: string): Promise<void> {
	const { error, response } = await settle(client.DELETE("/api/v1/shell-terminals/{handleId}", { params: { path: { handleId } } }));
	if ((error || response?.ok === false) && apiErrorCode(error) !== "SHELL_TERMINAL_NOT_FOUND") failRequest(error, response);
}
