-- name: InsertConversationMessage :exec
INSERT INTO conversation_messages (
    id, conversation_id, turn_id, sequence, revision, role, origin,
    text, streaming, provider_item_id, client_message_id, client_payload_hash,
    delivery_content_json, continuation, sender_session_id, sender_project_id, sender_display_name,
    created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- Folding a streaming delta: append to the existing text and bump the revision
-- so a client can detect a gap. The provider item id is the correlation key
-- because Tallpine does not know the message id the provider will use.
-- name: AppendConversationMessageDelta :exec
UPDATE conversation_messages
SET text = text || ?, revision = revision + 1,
    streaming = NOT EXISTS (
        SELECT 1 FROM conversation_turns
        WHERE conversation_turns.id = conversation_messages.turn_id
          AND conversation_turns.state IN ('completed', 'recovered', 'interrupted', 'failed', 'cancelled')
    ), updated_at = ?
WHERE conversation_messages.conversation_id = ? AND conversation_messages.provider_item_id = ?;

-- name: SettleConversationMessage :exec
UPDATE conversation_messages
SET text = ?, revision = revision + 1, streaming = 0, updated_at = ?
WHERE conversation_id = ? AND provider_item_id = ?;

-- name: SelectConversationMessageByProviderItem :one
SELECT * FROM conversation_messages
WHERE conversation_id = ? AND provider_item_id = ?
LIMIT 1;

-- name: SelectConversationMessageByClientID :one
SELECT * FROM conversation_messages
WHERE conversation_id = ? AND client_message_id = ?
LIMIT 1;

-- A native history import has the provider turn identity but not Tallpine's turn id.
-- Looking through the turn also detects a message Tallpine wrote before dispatch, which
-- prevents a Chat -> TUI -> Chat cycle from rendering the same prompt twice.
-- name: SelectConversationUserMessageByTurn :one
SELECT conversation_messages.*
FROM conversation_messages
JOIN conversation_turns ON conversation_turns.id = conversation_messages.turn_id
WHERE conversation_messages.conversation_id = ?
  AND conversation_turns.provider_turn_id = ?
  AND conversation_messages.role = 'user'
LIMIT 1;

-- Prose the agent still remembers. Rows belonging to a rolled-back turn are left
-- out: rollback discarded them provider-side, and showing a person a message the
-- agent has no memory of is the one way this feature can lie.
--
-- Undispatched queue items cancelled from the dock settle as cancelled rather
-- than interrupted. Stop and handoff still mark the queue interrupted.
--
-- Rows with turn_id IS NULL survive the filter on purpose. Those are items the
-- provider never attributed to a turn, and hiding what Tallpine cannot prove belonged to
-- the discarded range would be a guess dressed up as a fact.
-- NOTE: keep these comments ASCII. sqlc locates its star-expansion edits by byte
-- offset, so a multi-byte character here silently corrupts later queries.
-- name: SelectConversationMessages :many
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
)
SELECT conversation_messages.* FROM conversation_messages
JOIN active_path AS path ON path.branch_id = conversation_messages.branch_id
WHERE conversation_messages.conversation_id = sqlc.arg(conversation_id)
  AND (path.max_sequence IS NULL OR conversation_messages.sequence <= path.max_sequence)
  AND (conversation_messages.turn_id IS NULL OR conversation_messages.turn_id NOT IN (
      SELECT discarded.id FROM conversation_turns AS discarded
      WHERE discarded.conversation_id = sqlc.arg(conversation_id)
        AND (
          discarded.rolled_back_at IS NOT NULL
          OR (discarded.promoted_to_turn_id IS NOT NULL AND discarded.batched_input = 0)
          OR discarded.state = 'cancelled'
        )
  ))
ORDER BY conversation_messages.sequence;

-- Budget IDs and byte lengths before loading payload columns. A single
-- oversized row remains readable so every page cursor can advance.
-- name: SelectConversationMessagesPage :many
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
), page_candidates AS (
SELECT conversation_messages.id, conversation_messages.sequence,
       length(CAST(conversation_messages.text AS BLOB)) + length(CAST(conversation_messages.delivery_content_json AS BLOB)) AS row_bytes
FROM conversation_messages
JOIN active_path AS path ON path.branch_id = conversation_messages.branch_id
WHERE conversation_messages.conversation_id = sqlc.arg(conversation_id)
  AND conversation_messages.sequence < sqlc.arg(before_sequence)
  AND (path.max_sequence IS NULL OR conversation_messages.sequence <= path.max_sequence)
  AND (conversation_messages.turn_id IS NULL OR conversation_messages.turn_id NOT IN (
      SELECT discarded.id FROM conversation_turns AS discarded
      WHERE discarded.conversation_id = sqlc.arg(conversation_id)
        AND (
          discarded.rolled_back_at IS NOT NULL
          OR (discarded.promoted_to_turn_id IS NOT NULL AND discarded.batched_input = 0)
          OR discarded.state = 'cancelled'
        )
  ))
ORDER BY conversation_messages.sequence DESC
LIMIT sqlc.arg(page_limit)
), page_budget(id, sequence, total_bytes, row_position) AS (
    SELECT id, sequence,
           SUM(row_bytes) OVER (ORDER BY sequence DESC ROWS UNBOUNDED PRECEDING) AS total_bytes,
           ROW_NUMBER() OVER (ORDER BY sequence DESC) AS row_position
    FROM page_candidates
)
SELECT conversation_messages.* FROM conversation_messages
JOIN page_budget AS budget ON conversation_messages.id = budget.id
WHERE budget.total_bytes <= CAST(sqlc.arg(page_bytes) AS INTEGER) OR budget.row_position = 1
ORDER BY budget.sequence DESC;

-- Existence-only probe (no payload columns) for rows older than a cursor.
-- name: HasConversationMessagesBefore :one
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
)
SELECT 1 AS found
FROM conversation_messages
JOIN active_path AS path ON path.branch_id = conversation_messages.branch_id
WHERE conversation_messages.conversation_id = sqlc.arg(conversation_id)
  AND conversation_messages.sequence < sqlc.arg(before_sequence)
  AND (path.max_sequence IS NULL OR conversation_messages.sequence <= path.max_sequence)
  AND (conversation_messages.turn_id IS NULL OR conversation_messages.turn_id NOT IN (
      SELECT discarded.id FROM conversation_turns AS discarded
      WHERE discarded.conversation_id = sqlc.arg(conversation_id)
        AND (
          discarded.rolled_back_at IS NOT NULL
          OR (discarded.promoted_to_turn_id IS NOT NULL AND discarded.batched_input = 0)
          OR discarded.state = 'cancelled'
        )
  ))
LIMIT 1;
