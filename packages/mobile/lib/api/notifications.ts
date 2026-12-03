import type { components } from "@tallpine/shared/api/schema";
import { listNotifications, markNotificationsRead, type NotificationsPageResponse } from "@tallpine/shared/client/notifications";
import type { ServerConfig } from "../config";
import { apiClient } from "./http";

// ---- Notification history ---------------------------------------------------

export type NotificationType = components["schemas"]["NotificationResponse"]["type"];

export type NotificationRecord = components["schemas"]["NotificationResponse"];

export type NotificationPage = Pick<NotificationsPageResponse, "notifications" | "nextCursor" | "unreadCount">;

// History behind the Settings → Notifications row. Push only ever surfaces the
// notifications that arrive while the phone is reachable; this is the durable
// record the daemon keeps either way. Bound to one pairing; the call itself is
// the shared client's.
export function getNotifications(
	cfg: ServerConfig,
	opts: { status: "unread" | "all"; limit?: number; cursor?: string },
	init?: Pick<RequestInit, "signal">,
): Promise<NotificationPage> {
	return listNotifications(apiClient(cfg), opts, init?.signal ?? undefined);
}

// With ids, only those rows are marked, so unread rows on pages the screen has
// not loaded yet stay unread. Without ids, every unread row on the machine is.
export async function markAllNotificationsRead(cfg: ServerConfig, ids: readonly string[] = []): Promise<void> {
	await markNotificationsRead(apiClient(cfg), ids);
}
