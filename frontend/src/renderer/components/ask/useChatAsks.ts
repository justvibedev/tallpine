import { apiClient } from "../../lib/api-client";
import { useQuery } from "@tanstack/react-query";
import { listProjectAsks, projectAsksKey } from "@tallpine/shared/client/asks";
import { asksForChat, laneAsksElsewhere } from "@tallpine/shared/ask/model";

/** The tracked asks this chat shows; one shared query for the strip and the empty-state gate. */
export function useChatAsks(projectId: string | undefined, lane: string | undefined) {
	const query = useQuery({
		queryKey: projectAsksKey(projectId ?? ""),
		queryFn: () => listProjectAsks(apiClient, projectId ?? ""),
		enabled: Boolean(projectId),
		retry: false,
	});
	const all = query.data ?? [];
	return { all, asks: asksForChat(all, lane), elsewhere: laneAsksElsewhere(all, lane) };
}
