/**
 * Typecheck fixture (never imported, never bundled): the phone reads daemon
 * shapes through schema-derived types, so a renamed or misspelled field is a
 * compile error, not a silent `undefined` at runtime. Each `@ts-expect-error`
 * below names a field the schema does not have; if any of these types were
 * loosened back into a hand-typed or index-signature shape, the directive would
 * go unused and `npm run typecheck` would fail.
 */
import type { ApiClient } from "@tallpine/shared/client/api-client";
import { sendReviewFeedback } from "@tallpine/shared/client/reviews";
import type { ConversationSnapshot, ConversationTurn } from "../chat/types";
import type { NotificationPage } from "./notifications";
import type { SessionReviews } from "./reviews";
import type { WireSession } from "./normalize";

declare const client: ApiClient;
declare const reviews: SessionReviews;
declare const turn: ConversationTurn;
declare const snapshot: ConversationSnapshot;
declare const page: NotificationPage;
declare const wire: WireSession;

export function wireTypeFixture(): unknown[] {
	return [
		reviews.reviewerHandleId,
		// @ts-expect-error the field is reviewerHandleId; a renamed field must not compile.
		reviews.reviewerHandle,
		turn.state === "recovered",
		// @ts-expect-error a turn state the daemon does not send.
		turn.state === "paused",
		snapshot.capabilities,
		// @ts-expect-error the snapshot has no `can` field; capabilities are the list.
		snapshot.can,
		page.unreadCount,
		// @ts-expect-error the page field is unreadCount.
		page.unread,
		wire.kanbanColumn,
		// @ts-expect-error the daemon's field is kanbanColumn.
		wire.column,
		sendReviewFeedback(client, "session", { kind: "review_run", reviewRunId: "run" }),
		// @ts-expect-error the reference field is reviewRunId; text is never sent.
		sendReviewFeedback(client, "session", { kind: "review_run", text: "Review summary" }),
	];
}
