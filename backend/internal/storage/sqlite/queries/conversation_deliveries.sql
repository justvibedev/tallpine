-- name: SelectConversationQueuedEditDelivery :one
SELECT request_hash FROM conversation_queued_edit_deliveries
WHERE conversation_id = ? AND client_message_id = ?;

-- name: InsertConversationQueuedEditDelivery :exec
INSERT INTO conversation_queued_edit_deliveries
(conversation_id, client_message_id, request_hash, created_at)
VALUES (?, ?, ?, ?);

-- name: SelectConversationEditDelivery :one
SELECT * FROM conversation_edit_deliveries
WHERE conversation_id = ? AND client_message_id = ?
LIMIT 1;

-- name: InsertConversationEditDeliveryReservation :execrows
INSERT OR IGNORE INTO conversation_edit_deliveries (
    conversation_id, client_message_id, request_json, state, created_at, provider_work_started
) VALUES (?, ?, ?, 'reserved', ?, 0);

-- name: BeginConversationEditProviderWork :execrows
UPDATE conversation_edit_deliveries
SET provider_work_started = 1
WHERE conversation_id = sqlc.arg(conversation_id)
  AND client_message_id = sqlc.arg(client_message_id)
  AND state = 'reserved' AND provider_work_started = 0
  AND EXISTS (
    SELECT 1 FROM conversations c JOIN sessions s ON s.id = c.current_session_id
    WHERE c.id = conversation_edit_deliveries.conversation_id
      AND s.controller_generation = sqlc.arg(generation)
      AND s.session_mode = 'chat' AND s.is_terminated = 0
  );

-- name: AcceptConversationEditDelivery :execrows
UPDATE conversation_edit_deliveries
SET state = 'accepted',
    source_branch_id = ?,
    active_branch_id = ?,
    turn_id = ?,
    handled_by_session_id = ?,
    provider_turn_id = ?,
    turn_state = ?,
    turn_requested_at = ?,
    rejection_kind = '',
    rejection_message = '',
    settled_at = ?
WHERE conversation_id = ?
  AND client_message_id = ?
  AND state = 'reserved';

-- name: SelectCompletedEditReplacement :one
SELECT sqlc.embed(t), b.parent_branch_id
FROM conversation_messages m
JOIN conversation_turns t ON t.id = m.turn_id
JOIN conversation_branches b ON b.id = m.branch_id
JOIN conversation_edit_deliveries d ON d.conversation_id = m.conversation_id
  AND d.client_message_id = m.client_message_id
WHERE d.conversation_id = ? AND d.client_message_id = ?
  AND d.state = 'reserved' AND t.state = 'completed'
  AND b.replaced_turn_id = json_extract(d.request_json, '$.sourceTurnId')
  AND m.role = 'user'
LIMIT 1;

-- name: RejectConversationEditDelivery :execrows
UPDATE conversation_edit_deliveries
SET state = 'rejected',
    rejection_kind = ?,
    rejection_message = ?,
    settled_at = ?
WHERE conversation_id = ?
  AND client_message_id = ?
  AND state = 'reserved';

-- A steer has no provider-side idempotency guarantee. The row is reserved before
-- provider I/O and remains reserved when Tallpine cannot prove whether the call landed.
-- A retry may replay a settled result, but it must never claim a reserved handle.
-- name: SelectConversationSteerDelivery :one
SELECT * FROM conversation_steer_deliveries
WHERE conversation_id = ? AND client_message_id = ?
LIMIT 1;

-- name: InsertConversationSteerDeliveryReservation :execrows
INSERT OR IGNORE INTO conversation_steer_deliveries (
    conversation_id, client_message_id, request_json, state, created_at
) VALUES (?, ?, ?, 'reserved', ?);

-- name: AcceptConversationSteerDelivery :execrows
UPDATE conversation_steer_deliveries
SET state = 'accepted',
    provider_turn_id = ?,
    activity_id = ?,
    rejection_kind = '',
    rejection_message = '',
    settled_at = ?
WHERE conversation_id = ?
  AND client_message_id = ?
  AND state = 'reserved';

-- name: RejectConversationSteerDelivery :execrows
UPDATE conversation_steer_deliveries
SET state = 'rejected',
    rejection_kind = ?,
    rejection_message = ?,
    settled_at = ?
WHERE conversation_id = ?
  AND client_message_id = ?
  AND state = 'reserved';
