-- The head of the send queue: the oldest message recorded while the agent was
-- busy. Joined to its own user message because dispatching needs the text, and
-- the queue is durable rows rather than controller memory, so a restart can see
-- what was never sent.
-- NOTE: keep these comments ASCII. sqlc locates its star-expansion edits by byte
-- offset, so a multi-byte character here silently corrupts later queries.
-- name: SelectNextQueuedConversationTurn :one
SELECT conversation_turns.id,
       conversation_messages.text,
       conversation_messages.client_message_id,
       conversation_messages.origin,
       conversation_messages.delivery_content_json,
       conversation_messages.sender_session_id,
       conversation_messages.sender_project_id,
       conversation_messages.sender_display_name
FROM conversation_turns
JOIN conversation_messages
    ON conversation_messages.turn_id = conversation_turns.id
    AND conversation_messages.role = 'user'
WHERE conversation_turns.conversation_id = ?
  AND conversation_turns.state = 'queued'
  AND conversation_turns.promotion_started_at IS NULL
ORDER BY conversation_turns.requested_at, conversation_turns.rowid
LIMIT 1;

-- name: SelectQueuedConversationBatch :many
SELECT conversation_turns.id,
       conversation_messages.text,
       conversation_messages.client_message_id,
       conversation_messages.origin,
       conversation_messages.delivery_content_json,
       conversation_messages.sender_session_id,
       conversation_messages.sender_project_id,
       conversation_messages.sender_display_name
FROM conversation_turns
JOIN conversation_messages
    ON conversation_messages.turn_id = conversation_turns.id
    AND conversation_messages.role = 'user'
WHERE conversation_turns.conversation_id = ?
  AND conversation_turns.state = 'queued'
  AND conversation_turns.promotion_started_at IS NULL
ORDER BY conversation_turns.requested_at, conversation_turns.rowid;

-- Claim one selected queue item before contacting the provider. execrows is the
-- compare-and-set result: zero means the turn is absent, settled, or already being
-- promoted, and the provider must not be called.
-- name: ReserveQueuedConversationTurnForPromotion :execrows
UPDATE conversation_turns
SET promotion_started_at = sqlc.arg(promotion_started_at)
WHERE id = sqlc.arg(id)
  AND conversation_id = sqlc.arg(conversation_id)
  AND state = 'queued'
  AND promotion_started_at IS NULL;

-- The content is loaded after the compare-and-set, from Tallpine's durable message
-- rather than from a client request that could be stale or substituted.
-- name: SelectReservedConversationTurnForPromotion :one
SELECT conversation_turns.id,
       conversation_messages.text,
       conversation_messages.client_message_id,
       conversation_messages.origin,
       conversation_messages.delivery_content_json
FROM conversation_turns
JOIN conversation_messages
    ON conversation_messages.turn_id = conversation_turns.id
    AND conversation_messages.role = 'user'
WHERE conversation_turns.id = sqlc.arg(id)
  AND conversation_turns.conversation_id = sqlc.arg(conversation_id)
  AND conversation_turns.state = 'queued'
  AND conversation_turns.promotion_started_at IS NOT NULL
LIMIT 1;

-- A provider refusal returns the item to exactly the queue position it already
-- owned; requested_at is deliberately untouched.
-- name: ReleaseQueuedConversationTurnPromotion :execrows
UPDATE conversation_turns
SET promotion_started_at = NULL
WHERE id = sqlc.arg(id)
  AND conversation_id = sqlc.arg(conversation_id)
  AND state = 'queued'
  AND promotion_started_at IS NOT NULL;

-- A detached controller may have crossed the provider boundary before its
-- batch receipt was recorded. Keep the source visible and fail closed on resume.
-- name: FailReservedQueuedConversationTurns :exec
UPDATE conversation_turns
SET state = 'failed',
    error_message = 'queued delivery outcome is uncertain after controller reconnect',
    completed_at = ?
WHERE conversation_id = ?
  AND state = 'queued'
  AND promotion_started_at IS NOT NULL;

-- The provider has accepted the guidance. Link the durable source to the Tallpine turn
-- that absorbed it and take it out of the queue in the same transaction that
-- inserts the visible steer activity.
-- name: CompleteQueuedConversationTurnPromotion :execrows
UPDATE conversation_turns
SET state = 'completed',
    completed_at = sqlc.arg(completed_at),
    promotion_started_at = NULL,
    promoted_to_turn_id = sqlc.arg(promoted_to_turn_id)
WHERE id = sqlc.arg(id)
  AND conversation_id = sqlc.arg(conversation_id)
  AND state = 'queued'
  AND promotion_started_at IS NOT NULL;

-- A batched source joins one provider input but remains its own visible message.
-- name: CompleteQueuedConversationBatchMember :execrows
UPDATE conversation_turns
SET state = 'completed',
    completed_at = sqlc.arg(completed_at),
    promotion_started_at = NULL,
    promoted_to_turn_id = sqlc.arg(promoted_to_turn_id),
    batched_input = 1,
    delivery_mode = sqlc.arg(delivery_mode)
WHERE id = sqlc.arg(id)
  AND conversation_id = sqlc.arg(conversation_id)
  AND state = 'queued'
  AND promotion_started_at IS NOT NULL;

-- Remember the exact combined input so native history replay can identify it
-- without replacing the separate Tallpine transcript messages.
-- name: SetConversationProviderInputText :execrows
UPDATE conversation_turns
SET provider_input_text = ?
WHERE id = ? AND state IN ('queued', 'running', 'completed')
  -- A still-queued turn may be re-recorded: a released batch is redelivered.
  AND (provider_input_text = '' OR state = 'queued');

-- Stopping the agent stops the queue with it: a brake that starts new work
-- instead of ending it would be the wrong shape for the button the user pressed.
-- The cutoff is the moment the user pressed stop, so a message typed after that
-- is still delivered rather than swept up by a cancellation it predates.
-- name: CancelQueuedConversationTurns :exec
UPDATE conversation_turns
SET state = 'interrupted', completed_at = ?
WHERE conversation_id = ? AND state = 'queued' AND requested_at <= ?;

-- An interrupt interface handoff closes intake under the controller's dispatch
-- lock before this runs. There can be no later accepted row to preserve, so the
-- correct operation is independent of wall-clock ordering and cancels the whole
-- durable queue.
-- name: CancelAllQueuedConversationTurns :exec
UPDATE conversation_turns
SET state = 'interrupted', completed_at = ?
WHERE conversation_id = ? AND state = 'queued';

-- Remove one queued turn without disturbing the running turn or later queue items.
-- name: CancelQueuedConversationTurnByID :execrows
UPDATE conversation_turns
SET state = 'cancelled', completed_at = ?
WHERE id = ?
  AND conversation_id = ?
  AND state = 'queued'
  AND promotion_started_at IS NULL;

-- Read only an undispatched human prompt for editing.
-- name: SelectQueuedConversationMessage :one
SELECT conversation_messages.*
FROM conversation_messages
JOIN conversation_turns ON conversation_turns.id = conversation_messages.turn_id
WHERE conversation_messages.conversation_id = ?
  AND conversation_messages.turn_id = ?
  AND conversation_messages.role = 'user'
  AND conversation_messages.origin = 'human'
  AND conversation_turns.state = 'queued'
  AND conversation_turns.promotion_started_at IS NULL;

-- name: SelectQueuedDeliveryMessage :one
SELECT conversation_messages.*
FROM conversation_messages
JOIN conversation_turns ON conversation_turns.id = conversation_messages.turn_id
WHERE conversation_messages.conversation_id = ?
  AND conversation_messages.turn_id = ?
  AND conversation_messages.role = 'user'
  AND conversation_turns.state = 'queued'
  AND conversation_turns.promotion_started_at IS NULL;

-- Rewrite text and content together, only if the edited revision is current.
-- name: UpdateQueuedConversationMessageText :execrows
UPDATE conversation_messages
SET text = ?,
    revision = revision + 1,
    delivery_content_json = ?,
    updated_at = ?
WHERE conversation_messages.conversation_id = ?
  AND conversation_messages.turn_id = ?
  AND conversation_messages.role = 'user'
  AND conversation_messages.revision = ?
  AND EXISTS (
      SELECT 1
      FROM conversation_turns
      WHERE conversation_turns.id = conversation_messages.turn_id
        AND conversation_turns.conversation_id = conversation_messages.conversation_id
        AND conversation_turns.state = 'queued'
        AND conversation_turns.promotion_started_at IS NULL
  );

-- Current queue order for reorder validation and timestamp permutation.
-- name: SelectQueuedConversationTurnOrder :many
SELECT id, requested_at
FROM conversation_turns
WHERE conversation_id = ?
  AND state = 'queued'
  AND promotion_started_at IS NULL
ORDER BY requested_at, rowid;

-- Reassign one queued turn's dispatch position without changing its state.
-- name: UpdateQueuedConversationTurnRequestedAt :execrows
UPDATE conversation_turns
SET requested_at = ?
WHERE id = ?
  AND conversation_id = ?
  AND state = 'queued'
  AND promotion_started_at IS NULL;
