-- Chat conversation storage.
--
-- Ordering has a single writer: NextConversationSequence bumps and returns
-- latest_sequence, and callers use that value for the row they are about to
-- insert. Both statements run inside one store-level transaction so two
-- concurrent writers cannot mint the same position.

-- name: InsertConversation :exec
INSERT INTO conversations (
    id, scope, project_id, session_id, current_session_id, latest_sequence,
    active_branch_id, created_at, updated_at
)
VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?);

-- name: InsertReviewConversation :exec
INSERT INTO conversations (id, scope, project_id, review_id, current_review_id, latest_sequence, active_branch_id, created_at, updated_at)
VALUES (?, 'review', ?, ?, ?, 0, ?, ?, ?);

-- name: SelectConversationByReview :one
SELECT * FROM conversations WHERE current_review_id = ? LIMIT 1;

-- An orchestrator's first controller moves the prompts queued during provisioning
-- into the project row and detaches the session-scoped row in one transaction
-- (#6523). Migration 0197 detached the rows older builds left bound to both. If a
-- session is still bound to two rows, the project row is the live one.
-- name: SelectConversationBySession :one
SELECT * FROM conversations WHERE current_session_id = ?
ORDER BY scope = 'project' DESC, created_at DESC, id DESC
LIMIT 1;

-- Sessions in the batch whose latest Chat turn the person interrupted. The
-- conversation is the one SelectConversationBySession picks. A cancelled turn is
-- a queued prompt the user withdrew, so it never counts as the latest turn.
-- name: ListInterruptedSessions :many
WITH wanted_session AS (
    SELECT CAST(j.value AS TEXT) AS session_id
    FROM json_each(?) AS j
),
session_conversation AS (
    SELECT wanted_session.session_id, (
        SELECT conversations.id FROM conversations
        WHERE conversations.current_session_id = wanted_session.session_id
        ORDER BY conversations.scope = 'project' DESC, conversations.created_at DESC, conversations.id DESC
        LIMIT 1
    ) AS conversation_id
    FROM wanted_session
)
SELECT CAST(session_conversation.session_id AS TEXT) AS session_id
FROM session_conversation
WHERE (
    SELECT conversation_turns.state FROM conversation_turns
    WHERE conversation_turns.conversation_id = session_conversation.conversation_id
      AND conversation_turns.promoted_to_turn_id IS NULL
      AND conversation_turns.rolled_back_at IS NULL
      AND conversation_turns.state <> 'cancelled'
    ORDER BY conversation_turns.requested_at DESC, conversation_turns.rowid DESC
    LIMIT 1
) = 'interrupted';

-- The session-scoped rows a session is bound to besides the given conversation:
-- where an orchestrator's provisioning-time prompts wait for its project row.
-- name: SelectProvisioningConversationsForSession :many
SELECT id, latest_sequence FROM conversations
WHERE current_session_id = ? AND scope = 'session' AND id <> ?
ORDER BY created_at, id;

-- Delivery content that may hold excerpt references to the conversation it is
-- moving out of.
-- name: SelectConversationDeliveryContent :many
SELECT id, delivery_content_json FROM conversation_messages
WHERE conversation_id = ? AND delivery_content_json <> '';

-- name: SetConversationMessageDeliveryContent :exec
UPDATE conversation_messages SET delivery_content_json = ? WHERE id = ?;

-- Move a provisioning row's turns into the conversation that adopts them. IDs and
-- requested_at stay, so queue order and every turn id a client holds still work.
-- A turn whose prompt already reached the target under the same client message id
-- stays behind: it would break the target's unique client id.
-- name: MoveConversationTurns :exec
UPDATE conversation_turns
SET conversation_id = sqlc.arg(target_id), branch_id = sqlc.arg(branch_id)
WHERE conversation_turns.conversation_id = sqlc.arg(source_id)
  AND conversation_turns.id NOT IN (
      SELECT moved.turn_id FROM conversation_messages AS moved
      JOIN conversation_messages AS delivered
        ON delivered.conversation_id = sqlc.arg(target_id)
       AND delivered.client_message_id = moved.client_message_id
      WHERE moved.conversation_id = sqlc.arg(source_id)
        AND moved.client_message_id <> ''
        AND moved.turn_id IS NOT NULL
  );

-- Messages and activities follow their turns. Offsetting every sequence by the
-- target's latest keeps their order and places them after the target's history.
-- name: MoveConversationMessages :exec
UPDATE conversation_messages
SET conversation_id = sqlc.arg(target_id), branch_id = sqlc.arg(branch_id),
    sequence = sequence + sqlc.arg(sequence_offset)
WHERE conversation_messages.conversation_id = sqlc.arg(source_id)
  AND (conversation_messages.turn_id IS NULL OR conversation_messages.turn_id IN (
      SELECT id FROM conversation_turns WHERE conversation_turns.conversation_id = sqlc.arg(target_id)
  ));

-- name: MoveConversationActivities :exec
UPDATE conversation_activities
SET conversation_id = sqlc.arg(target_id), branch_id = sqlc.arg(branch_id),
    sequence = sequence + sqlc.arg(sequence_offset)
WHERE conversation_activities.conversation_id = sqlc.arg(source_id)
  AND (conversation_activities.turn_id IS NULL OR conversation_activities.turn_id IN (
      SELECT id FROM conversation_turns WHERE conversation_turns.conversation_id = sqlc.arg(target_id)
  ));

-- Queued-edit receipts keep a retried edit idempotent after the move.
-- name: MoveConversationQueuedEditDeliveries :exec
UPDATE conversation_queued_edit_deliveries
SET conversation_id = sqlc.arg(target_id)
WHERE conversation_queued_edit_deliveries.conversation_id = sqlc.arg(source_id)
  AND conversation_queued_edit_deliveries.client_message_id NOT IN (
      SELECT existing.client_message_id FROM conversation_queued_edit_deliveries AS existing
      WHERE existing.conversation_id = sqlc.arg(target_id)
  );

-- name: AdvanceConversationSequence :exec
UPDATE conversations SET latest_sequence = latest_sequence + ?, updated_at = ?
WHERE id = ?;

-- name: DetachSessionConversation :exec
UPDATE conversations SET current_session_id = NULL, updated_at = ?
WHERE id = ? AND scope = 'session' AND current_session_id = ?;

-- name: SelectSessionForActivityProviderItem :one
SELECT current_session_id
FROM conversations
JOIN conversation_activities ON conversation_activities.conversation_id = conversations.id
WHERE conversation_activities.provider_item_id = ?
  AND conversation_activities.provider_item_id <> ''
  AND current_session_id IS NOT NULL
LIMIT 1;

-- name: SelectProjectConversation :one
SELECT * FROM conversations WHERE project_id = ? AND scope = 'project' LIMIT 1;

-- name: BindProjectConversationSession :exec
UPDATE conversations SET current_session_id = ?, updated_at = ?
WHERE id = ? AND scope = 'project';

-- A project conversation's queue is drained only by its current owner, and a
-- primary Chat turn binds only under its handling session's generation. When
-- the conversation is rebound to a new orchestrator, turns still queued for an
-- earlier one move to it; otherwise the successor's drain cannot bind them.
-- name: SelectForeignQueuedTurnRows :many
SELECT CAST('message' AS TEXT) AS kind, conversation_messages.id, conversation_messages.sequence
FROM conversation_messages
JOIN conversation_turns ON conversation_turns.id = conversation_messages.turn_id
WHERE conversation_turns.conversation_id = sqlc.arg(conversation_id)
  AND conversation_messages.conversation_id = sqlc.arg(conversation_id)
  AND conversation_turns.state = 'queued'
  AND conversation_turns.handled_by_review_id IS NULL
  AND conversation_turns.handled_by_session_id <> sqlc.arg(session_id)
UNION ALL
SELECT CAST('activity' AS TEXT) AS kind, conversation_activities.id, conversation_activities.sequence
FROM conversation_activities
JOIN conversation_turns ON conversation_turns.id = conversation_activities.turn_id
WHERE conversation_turns.conversation_id = sqlc.arg(conversation_id)
  AND conversation_activities.conversation_id = sqlc.arg(conversation_id)
  AND conversation_turns.state = 'queued'
  AND conversation_turns.handled_by_review_id IS NULL
  AND conversation_turns.handled_by_session_id <> sqlc.arg(session_id)
ORDER BY 3;

-- name: SetConversationMessageSequence :exec
UPDATE conversation_messages SET sequence = sqlc.arg(sequence)
WHERE id = sqlc.arg(id) AND conversation_id = sqlc.arg(conversation_id);

-- name: SetConversationActivitySequence :exec
UPDATE conversation_activities SET sequence = sqlc.arg(sequence)
WHERE id = sqlc.arg(id) AND conversation_id = sqlc.arg(conversation_id);

-- name: AdoptQueuedConversationTurns :exec
UPDATE conversation_turns
SET handled_by_session_id = sqlc.arg(session_id)
WHERE conversation_id = sqlc.arg(conversation_id)
  AND state = 'queued'
  AND handled_by_review_id IS NULL
  AND handled_by_session_id <> sqlc.arg(session_id);

-- name: SelectConversationByID :one
SELECT * FROM conversations WHERE id = ? LIMIT 1;

-- name: HasConversationTurns :one
SELECT EXISTS (SELECT 1 FROM conversation_turns WHERE conversation_id = ?);

-- Turns the provider finished, whichever harness ran them. The per-model ledger
-- only counts turns for harnesses that report spend by model.
-- name: CountFinishedConversationTurns :one
SELECT COUNT(*) FROM conversation_turns
WHERE conversation_id = ? AND state IN ('completed', 'recovered');

-- Hibernation only needs the latest visible user prompt's outcome. Match the
-- active-branch and discarded-turn filters used by SelectConversationMessages
-- without loading the entire conversation timeline.
-- name: LatestVisibleUserTurnSettled :one
WITH RECURSIVE active_path(branch_id, max_sequence) AS (
    SELECT conversations.active_branch_id, CAST(NULL AS INTEGER)
    FROM conversations
    WHERE conversations.id = sqlc.arg(conversation_id)
    UNION ALL
    SELECT branch.parent_branch_id,
           CASE
               WHEN path.max_sequence IS NULL THEN branch.fork_after_sequence
               WHEN branch.fork_after_sequence < path.max_sequence THEN branch.fork_after_sequence
               ELSE path.max_sequence
           END
    FROM active_path AS path
    JOIN conversation_branches AS branch ON branch.id = path.branch_id
    WHERE branch.parent_branch_id IS NOT NULL
), latest_user AS (
    SELECT turn.handled_by_session_id, turn.state, turn.completed_at
    FROM conversation_messages AS message
    JOIN active_path AS path ON path.branch_id = message.branch_id
    LEFT JOIN conversation_turns AS turn ON turn.id = message.turn_id
    WHERE message.conversation_id = sqlc.arg(conversation_id)
      AND message.role = 'user'
      AND (path.max_sequence IS NULL OR message.sequence <= path.max_sequence)
      AND (message.turn_id IS NULL OR turn.id IS NULL OR (
          turn.rolled_back_at IS NULL AND turn.promoted_to_turn_id IS NULL AND turn.state <> 'cancelled'
      ))
    ORDER BY message.sequence DESC
    LIMIT 1
)
SELECT EXISTS (
    SELECT 1 FROM latest_user
    WHERE handled_by_session_id = sqlc.arg(session_id)
      AND completed_at IS NOT NULL
      AND state IN ('completed', 'failed', 'interrupted', 'recovered')
);

-- name: ReleaseUntouchedConversationProvider :execrows
-- The conversation's current session is the owner. A project conversation
-- (orchestrator) has no owning session_id, and its root branch's session_id
-- records the orchestrator that created it, not the one that holds it now.
UPDATE conversation_branches
SET provider_conversation_id = '', provider_scope_id = sqlc.arg(provider_scope_id)
WHERE parent_branch_id IS NULL
  AND conversation_branches.id = (
      SELECT c.active_branch_id FROM conversations AS c
      WHERE c.current_session_id = sqlc.arg(session_id)
        AND (c.session_id = sqlc.arg(session_id) OR (c.scope = 'project' AND c.session_id IS NULL))
        AND c.latest_sequence = 0
        AND NOT EXISTS (
            SELECT 1 FROM conversation_turns WHERE conversation_id = c.id
        )
  );

-- name: ReplaceUntouchedConversationProvider :execrows
-- Same proof as ReleaseUntouchedConversationProvider, but rebinds the empty
-- root to a fresh provider id and keeps its provider scope, which is part of
-- the persistent provider host's identity.
UPDATE conversation_branches
SET provider_conversation_id = sqlc.arg(provider_conversation_id)
WHERE parent_branch_id IS NULL
  AND conversation_branches.provider_conversation_id = sqlc.arg(expected_provider_conversation_id)
  AND conversation_branches.id = (
      SELECT c.active_branch_id FROM conversations AS c
      WHERE c.current_session_id = sqlc.arg(session_id)
        AND (c.session_id = sqlc.arg(session_id) OR (c.scope = 'project' AND c.session_id IS NULL))
        AND c.latest_sequence = 0
        AND NOT EXISTS (
            SELECT 1 FROM conversation_turns WHERE conversation_id = c.id
        )
  );

-- The next turn's provider choices. Written only when the user picks something,
-- so NULL keeps meaning "use whatever the conversation was started with".
-- NOTE: keep these comments ASCII. sqlc locates its star-expansion edits by byte
-- offset, so a multi-byte character here silently corrupts later queries.
-- name: UpdateConversationTurnSettings :exec
UPDATE conversations
SET model = ?, reasoning_effort = ?, approval_mode = ?, opencode_mode = ?, auto_compact_window = ?, updated_at = ?
WHERE id = ?;

-- Token position for the conversation, latest wins.
--
-- The provider reports this after every tool call, so this UPDATE runs often and
-- deliberately overwrites: there is one current answer to "how full is this
-- conversation", and keeping the history of that answer is what buried the
-- timeline before. updated_at is deliberately NOT touched -- usage arriving is the
-- provider talking about the conversation, not the conversation changing, and
-- bumping it on every tool call would make every chat session look freshly active.
-- NOTE: keep these comments ASCII. sqlc locates its star-expansion edits by byte
-- offset, so a multi-byte character here silently corrupts later queries.
-- name: UpdateConversationUsage :exec
UPDATE conversations
SET context_used = ?,
    context_window = ?,
    usage_input_tokens = ?,
    usage_output_tokens = ?,
    usage_cached_tokens = ?,
    usage_total_tokens = ?,
    usage_cost = ?,
    usage_currency = ?
WHERE id = ?;

-- Account quota position, latest wins. Percentages in 0..100; the resets columns
-- are remaining seconds, not the absolute instant the provider sends.
-- name: UpdateConversationRateLimits :exec
UPDATE conversations
SET rate_limit_primary_percent = ?,
    rate_limit_secondary_percent = ?,
    rate_limit_primary_resets_in = ?,
    rate_limit_secondary_resets_in = ?,
    rate_limit_plan = ?
WHERE id = ?;

-- When the conversation's history was last summarized to reclaim context. Set
-- alongside the timeline row so the two cannot disagree about whether a
-- compaction happened.
-- NOTE: keep these comments ASCII. sqlc locates its star-expansion edits by byte
-- offset, so a multi-byte character here silently corrupts later queries.
-- name: MarkConversationCompacted :exec
UPDATE conversations
SET compacted_at = ?, updated_at = ?
WHERE id = ?;

-- The thread title the provider reports for this conversation. Kept even when the
-- user has overridden the Tallpine label, because it is the name the conversation has in
-- the provider's own history.
-- NOTE: keep these comments ASCII. sqlc locates its star-expansion edits by byte
-- offset, so a multi-byte character here silently corrupts later queries.
-- name: UpdateConversationProviderTitle :exec
UPDATE conversations
SET provider_title = ?, updated_at = ?
WHERE id = ?;

-- The last title Tallpine pushed into sessions.display_name. It is the compare-and-set
-- witness that lets a later provider title replace a label Tallpine wrote while never
-- replacing one a person chose.
-- name: UpdateConversationAppliedTitle :exec
UPDATE conversations
SET applied_title = ?, updated_at = ?
WHERE id = ?;

-- The provider answering with a model other than the one that was asked for.
-- Latest wins: there is one current answer to "which model is actually replying".
-- updated_at is bumped because unlike a usage report this IS a change to the
-- conversation, and a client that caches on updated_at has to see it.
-- NOTE: keep these comments ASCII. sqlc locates its star-expansion edits by byte
-- offset, so a multi-byte character here silently corrupts later queries.
-- name: UpdateConversationModelReroute :exec
UPDATE conversations
SET model_reroute_json = ?, updated_at = ?
WHERE id = ?;

-- The provider account this conversation runs under, including the moment it last
-- asked for credentials Tallpine does not hold. Latest wins.
-- name: UpdateConversationAccount :exec
UPDATE conversations
SET account_json = ?, updated_at = ?
WHERE id = ?;

-- The provider's own lifecycle view of the thread. Latest wins.
--
-- updated_at is deliberately NOT touched here. Thread status flips to active and
-- back to idle on every turn, and bumping updated_at on each would make every chat
-- conversation look freshly modified twice per message. The same reasoning
-- UpdateConversationUsage documents.
-- NOTE: keep these comments ASCII. sqlc locates its star-expansion edits by byte
-- offset, so a multi-byte character here silently corrupts later queries.
-- name: UpdateConversationThreadState :exec
UPDATE conversations
SET thread_state_json = ?
WHERE id = ?;

-- Tool server startup state. Latest wins, and updated_at is left alone for the
-- same reason as thread state: every server re-reports on every turn.
-- name: UpdateConversationMcpServers :exec
UPDATE conversations
SET mcp_servers_json = ?
WHERE id = ?;

-- name: NextConversationSequence :one
UPDATE conversations
SET latest_sequence = latest_sequence + 1, updated_at = ?
WHERE id = ?
RETURNING latest_sequence;

-- Push a provider thread title into the session label, without ever overwriting a
-- name a person chose.
--
-- One statement, not a read followed by a write: a manual rename landing between the
-- two would be silently discarded. The guard admits exactly two cases - the session
-- has no label yet, or it still carries the title Tallpine last wrote - so anything a user
-- typed wins by simply not matching.
--
-- It lives with the conversation queries rather than the session ones because it is
-- part of the conversation title lifecycle; sessions is only the table the value
-- lands in.
-- name: ApplyConversationTitleToSession :execrows
UPDATE sessions
SET revision = revision + 1, display_name = ?, updated_at = ?
WHERE id = ?
  AND (display_name = '' OR display_name = ?);

-- name: AddConversationModelUsage :exec
INSERT INTO conversation_model_usage (
    conversation_id, model, input_tokens, cache_creation_tokens, cache_read_tokens, output_tokens, credits, turns, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?)
ON CONFLICT (conversation_id, model) DO UPDATE SET
    input_tokens = input_tokens + excluded.input_tokens,
    cache_creation_tokens = cache_creation_tokens + excluded.cache_creation_tokens,
    cache_read_tokens = cache_read_tokens + excluded.cache_read_tokens,
    output_tokens = output_tokens + excluded.output_tokens,
    credits = credits + excluded.credits,
    turns = turns + 1,
    updated_at = excluded.updated_at;

-- name: ListConversationModelUsage :many
SELECT * FROM conversation_model_usage WHERE conversation_id = ? ORDER BY model;
