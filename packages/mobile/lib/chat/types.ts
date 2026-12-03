/**
 * Conversation types and selectors for the phone. Every wire shape comes from
 * @tallpine/shared/chat (derived from the daemon schema) so desktop and mobile
 * read one definition; do not hand-type wire shapes here.
 */
import type { SendMessageBody } from "@tallpine/shared/client/conversation";
import type { ConversationActivity, ConversationItem } from "@tallpine/shared/chat/conversation-activity";
import type { ConversationTurn } from "@tallpine/shared/chat/conversation";
import type { ConversationSnapshot } from "@tallpine/shared/chat/conversation-snapshot";

export type {
	ActivityKind,
	ActivityStatus,
	ConversationContentSummary,
	ConversationMessage,
	ConversationPlan,
	ConversationTurn,
	DeliveryState,
	DiffFile,
	PlanStep,
	TurnDiff,
	TurnState,
} from "@tallpine/shared/chat/conversation";
export type {
	ApprovalMode,
	ChatConfigChoice,
	ChatConfigOption,
	ChatModel,
	ChatSkill,
	ConversationAccount,
	ConversationCompaction,
	ConversationRateLimits,
	ConversationSnapshot,
	ConversationThreadState,
	ConversationUsage,
	McpServer,
	TurnSettings,
} from "@tallpine/shared/chat/conversation-snapshot";
export type { ConversationActivity, ConversationItem, DecisionOption, FileChangeFile as FileChange } from "@tallpine/shared/chat/conversation-activity";
export { activityPlan } from "@tallpine/shared/chat/conversation-activity";
export { activeTurn, brokenMcpServers, can, pendingApproval, pendingInput } from "@tallpine/shared/chat/selectors";

export type ControllerState = ConversationSnapshot["controller"]["state"];
/** The typed payload of an activity; which fields are set depends on its kind. */
export type ActivityDetail = NonNullable<ConversationActivity["detail"]>;

/** What a sent message can carry, straight from the send request schema. */
export type ChatImage = NonNullable<SendMessageBody["attachments"]>[number];
export type ChatResource = NonNullable<SendMessageBody["resources"]>[number];
export type ChatExcerpt = NonNullable<SendMessageBody["excerpts"]>[number];

export function turnForItem(snapshot: ConversationSnapshot, item: ConversationItem): ConversationTurn | undefined {
	return item.turnId ? snapshot.turns.find((turn) => turn.id === item.turnId) : undefined;
}
