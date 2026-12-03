/**
 * Connecting to a daemon: who answers at an address (the public identity probe)
 * and which addresses it advertises now.
 *
 * GET /api/v1/identity is the only route a client may call before it has checked
 * the host, so callers probe with a client whose transport sends no credential.
 */

import type { components } from "../api/schema";
import type { ApiClient } from "./api-client";
import { failRequest } from "./errors";

/** The API version this client speaks; a daemon answering another one is incompatible. */
export const HOST_API_VERSION = 1;

export type IdentityResponse = components["schemas"]["IdentityResponse"];
export type EndpointsResponse = components["schemas"]["EndpointsResponse"];

export type HostIdentity = {
	/** Empty when the daemon did not identify itself. */
	hostId: string;
	/** False when the daemon speaks another API version. */
	compatible: boolean;
};

/** Reads an identity body defensively: it comes from an address not yet verified. */
export function parseHostIdentity(body: unknown): HostIdentity {
	const fields = (typeof body === "object" && body !== null ? body : {}) as { hostId?: unknown; apiVersion?: unknown };
	const hostId = typeof fields.hostId === "string" ? fields.hostId : "";
	return { hostId, compatible: fields.apiVersion === HOST_API_VERSION };
}

export async function readHostIdentity(client: ApiClient, signal?: AbortSignal): Promise<HostIdentity> {
	const { data, error, response } = await client.GET("/api/v1/identity", { signal });
	if (error || response?.ok === false) failRequest(error, response, `identity probe returned ${response?.status}`);
	return parseHostIdentity(data);
}

/** The ways the daemon can be reached now, in preference order (authenticated). */
export async function readAdvertisedEndpoints(client: ApiClient, signal?: AbortSignal): Promise<EndpointsResponse["endpoints"]> {
	const { data, error, response } = await client.GET("/api/v1/endpoints", { signal });
	if (error || response?.ok === false) failRequest(error, response, `endpoint refresh returned ${response?.status}`);
	return data?.endpoints ?? [];
}
