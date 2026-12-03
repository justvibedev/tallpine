-- A retry re-dispatches a failed turn's durable prompt as a NEW turn. Content is
-- loaded from Tallpine's own rows, never from the caller, so the daemon owns what gets
-- sent again.
-- name: SelectRetryableConversationPrompt :one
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
SELECT conversation_messages.text,
       conversation_messages.origin,
       conversation_messages.continuation,
       conversation_messages.delivery_content_json,
       conversation_turns.provider_input_text,
       EXISTS (
           SELECT 1
           FROM active_path AS path
           WHERE path.branch_id = conversation_messages.branch_id
             AND (path.max_sequence IS NULL OR conversation_messages.sequence <= path.max_sequence)
       ) AS active_lineage
FROM conversation_turns
JOIN conversation_messages
    ON conversation_messages.turn_id = conversation_turns.id
    AND conversation_messages.role = 'user'
WHERE conversation_turns.id = sqlc.arg(id)
  AND conversation_turns.conversation_id = sqlc.arg(conversation_id)
  AND conversation_turns.state = 'failed'
LIMIT 1;

-- Content blocks for every message absorbed by a failed provider turn.
-- Row order matches the original batch, including steer fallback batches.
-- name: SelectConversationProviderInputContent :many
SELECT conversation_turns.id AS source_turn_id, conversation_messages.delivery_content_json
FROM conversation_turns
JOIN conversation_messages ON conversation_messages.turn_id = conversation_turns.id
    AND conversation_messages.role = 'user'
WHERE conversation_turns.conversation_id = sqlc.arg(conversation_id)
  AND (conversation_turns.id = sqlc.arg(turn_id)
       OR conversation_turns.promoted_to_turn_id = sqlc.arg(turn_id))
ORDER BY conversation_turns.rowid;

-- Accepted steering inputs are separate provider inputs on the same turn.
-- Their detail rows retain the exact content sent to the provider.
-- name: SelectConversationSteerRetryInputs :many
SELECT detail_json FROM conversation_activities
WHERE conversation_id = sqlc.arg(conversation_id)
  AND turn_id = sqlc.arg(turn_id)
  AND kind = 'system'
  AND status = 'completed'
  AND json_extract(detail_json, '$.event') = 'steer'
ORDER BY sequence;

-- A replayed retry request returns the attempt already linked to its source.
-- The relation is daemon-owned rather than inferred from caller-controlled text.
-- name: SelectConversationRetryTurnIDBySource :one
SELECT id FROM conversation_turns
WHERE conversation_id = sqlc.arg(conversation_id)
  AND retry_of_turn_id = sqlc.arg(retry_of_turn_id)
LIMIT 1;

-- name: SetConversationTurnAutoResume :execrows
UPDATE conversation_turns
SET usage_limit_resets_at = COALESCE(sqlc.narg(resets_at), usage_limit_resets_at),
    usage_limit_auto_resume = sqlc.arg(enabled),
    usage_limit_resume_error = sqlc.arg(resume_error)
WHERE id = sqlc.arg(id) AND conversation_id = sqlc.arg(conversation_id);

-- name: PostponeConversationTurnAutoResume :execrows
UPDATE conversation_turns
SET usage_limit_resets_at = sqlc.arg(resets_at)
WHERE id = sqlc.arg(id) AND conversation_id = sqlc.arg(conversation_id)
  AND usage_limit_auto_resume = 1;

-- Consent and its due deadline are checked in the transaction creating a retry.
-- name: ConsumeConversationTurnAutoResume :execrows
UPDATE conversation_turns
SET usage_limit_auto_resume = 0, usage_limit_resume_error = ''
WHERE id = sqlc.arg(id) AND conversation_id = sqlc.arg(conversation_id)
  AND handled_by_session_id = sqlc.arg(session_id)
  AND state = 'failed' AND rolled_back_at IS NULL
  AND usage_limit_auto_resume = 1 AND usage_limit_resets_at <= sqlc.arg(now);

-- name: SelectAutoResumeConversationTurns :many
SELECT * FROM conversation_turns
WHERE usage_limit_auto_resume = 1
ORDER BY usage_limit_resets_at, id;

-- Retry attempts outside the active branch still consume their source action.
-- name: SelectConversationRetriedSourceTurnIDs :many
SELECT CAST(retry_of_turn_id AS TEXT) AS retry_of_turn_id
FROM conversation_turns
WHERE conversation_id = sqlc.arg(conversation_id)
  AND retry_of_turn_id IS NOT NULL;

-- Prompt eligibility must survive the original message falling outside a page.
-- name: SelectConversationHumanPromptTurnIDs :many
SELECT DISTINCT CAST(turn_id AS TEXT) AS turn_id
FROM conversation_messages
WHERE conversation_id = sqlc.arg(conversation_id)
  AND turn_id IS NOT NULL AND role = 'user' AND origin = 'human';

-- A completed turn proves usable authentication only for the current controller
-- and active provider branch, after the last rejection/account change.
-- name: SelectVerifiedAuthenticationTurn :one
SELECT t.* FROM conversation_turns t
JOIN conversations c ON c.id = t.conversation_id
WHERE t.conversation_id = sqlc.arg(conversation_id)
  AND t.controller_generation = COALESCE(
    (SELECT controller_generation FROM review WHERE id = c.current_review_id),
    (SELECT controller_generation FROM sessions WHERE id = c.current_session_id))
  AND (sqlc.arg(generation) = '' OR t.controller_generation = sqlc.arg(generation))
  AND t.branch_id = c.active_branch_id
  AND t.state = 'completed' AND t.rolled_back_at IS NULL
  AND t.provider_turn_id <> ''
  AND EXISTS (
    SELECT 1 FROM conversation_provider_events e
    JOIN conversation_branches b ON b.id = c.active_branch_id
    WHERE e.conversation_id = c.id AND e.branch_id = c.active_branch_id
      AND e.method = 'turn.completed'
      AND json_extract(e.payload_json, '$.providerTurnId') = t.provider_turn_id
      AND json_extract(e.payload_json, '$.turnState') = 'completed'
      AND json_extract(e.payload_json, '$.error') IS NULL
      AND COALESCE(json_extract(e.payload_json, '$.providerConversationId'), '') IN ('', b.provider_conversation_id)
  )
  AND (sqlc.arg(provider_turn_id) = '' OR t.provider_turn_id = sqlc.arg(provider_turn_id))
  AND t.started_at > sqlc.arg(after_at)
  AND t.completed_at > sqlc.arg(after_at)
ORDER BY t.completed_at DESC LIMIT 1;

-- Session conversations still waiting for the user to sign in again, with the
-- harness each session runs, so a confirmed login can be matched to them.
-- name: SelectConversationsAwaitingLogin :many
SELECT conversations.id AS conversation_id, sessions.id AS session_id, sessions.harness
FROM conversations
JOIN sessions ON sessions.id = conversations.current_session_id
WHERE json_extract(conversations.account_json, '$.reauthRequiredAt') IS NOT NULL;

-- Queued work stays held behind a failed source until its retry succeeds.
-- name: SelectLatestAutoResumeConversationTurn :one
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
SELECT conversation_turns.* FROM conversation_turns
JOIN active_path AS path ON path.branch_id = conversation_turns.branch_id
WHERE conversation_turns.conversation_id = sqlc.arg(conversation_id)
  AND conversation_turns.state NOT IN ('queued', 'cancelled')
  AND conversation_turns.promoted_to_turn_id IS NULL
  AND conversation_turns.rolled_back_at IS NULL
  AND (path.max_sequence IS NULL OR EXISTS (
      SELECT 1 FROM conversation_messages AS lineage_message
      WHERE lineage_message.turn_id = conversation_turns.id
        AND lineage_message.sequence <= path.max_sequence
      UNION ALL
      SELECT 1 FROM conversation_activities AS lineage_activity
      WHERE lineage_activity.turn_id = conversation_turns.id
        AND lineage_activity.sequence <= path.max_sequence
  ))
ORDER BY conversation_turns.requested_at DESC, conversation_turns.rowid DESC
LIMIT 1;
