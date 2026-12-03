/**
 * Notifications on one daemon: list a page, mark read, clear. Desktop calls these
 * for its local daemon and for every connected remote host with that host's client.
 */

import type { components } from "../api/schema";
import type { ApiClient } from "./api-client";
import { failRequest, settle, settledStatus } from "./errors";

export type NotificationDTO = components["schemas"]["NotificationResponse"];
export type NotificationListStatus = "unread" | "all";
export type NotificationsPageResponse = components["schemas"]["ListNotificationsResponse"];
export type ClearNotificationsResult = components["schemas"]["ClearNotificationsResponse"];

export async function listNotifications(
	client: ApiClient,
	query: { status: NotificationListStatus; limit?: number; cursor?: string },
	signal?: AbortSignal,
): Promise<NotificationsPageResponse> {
	const { data, error, response } = await client.GET("/api/v1/notifications", {
		signal,
		params: { query: { status: query.status, limit: query.limit, cursor: query.cursor || undefined } },
	});
	if (error || response?.ok === false || !data) failRequest(error, response, "Could not load notifications");
	return data;
}

/**
 * Empty `ids` marks every unread row. Non-empty `ids` marks exactly those rows,
 * so incremental clients keep later unread pages reachable. Returns the count.
 */
export async function markNotificationsRead(client: ApiClient, ids: readonly string[]): Promise<number> {
	const { data, error, response } = await client.POST("/api/v1/notifications/read-all", {
		body: ids.length === 0 ? {} : { ids: [...ids] },
	});
	if (error || response?.ok === false) failRequest(error, response, "Could not mark notifications read");
	return data?.updatedCount ?? 0;
}

export async function clearNotifications(client: ApiClient): Promise<ClearNotificationsResult> {
	const { data, error, response } = await client.DELETE("/api/v1/notifications");
	if (error || response?.ok === false || !data) failRequest(error, response, "Could not clear notifications");
	return data;
}

/**
 * Deletes one notification. Null when it was already gone (404): another window
 * may have cleared it first, and the requested end state already holds.
 */
export async function deleteNotification(client: ApiClient, id: string): Promise<NotificationDTO | null> {
	const result = await settle(client.DELETE("/api/v1/notifications/{id}", { params: { path: { id } } }));
	if (settledStatus(result) === 404) return null;
	const { data, error, response } = result;
	if (error || response?.ok === false || !data) failRequest(error, response, "Could not clear notification");
	return data.notification;
}
