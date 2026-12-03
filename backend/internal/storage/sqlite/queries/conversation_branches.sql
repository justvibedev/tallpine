-- name: InsertConversationBranch :exec
INSERT INTO conversation_branches (
    id, conversation_id, session_id, provider_conversation_id,
    parent_branch_id, fork_after_turn_id, replaced_turn_id,
    replacement_turn_id, fork_after_sequence, strategy, replay_cutoff_sequence,
    replay_truncated, provider_scope_id, provider_ids_scoped, created_at, handoff_note
) VALUES (
    sqlc.arg(id), sqlc.arg(conversation_id), sqlc.narg(session_id),
    sqlc.arg(provider_conversation_id), sqlc.narg(parent_branch_id),
    sqlc.narg(fork_after_turn_id), sqlc.narg(replaced_turn_id),
    sqlc.narg(replacement_turn_id), sqlc.arg(fork_after_sequence), sqlc.arg(strategy),
    sqlc.arg(replay_cutoff_sequence), sqlc.arg(replay_truncated), sqlc.arg(provider_scope_id), sqlc.arg(provider_ids_scoped), sqlc.arg(created_at), sqlc.arg(handoff_note)
);

-- name: InsertReviewConversationBranch :exec
INSERT INTO conversation_branches (id, conversation_id, session_id, review_id, provider_conversation_id, parent_branch_id, fork_after_turn_id, replaced_turn_id, replacement_turn_id, fork_after_sequence, strategy, replay_cutoff_sequence, replay_truncated, provider_scope_id, provider_ids_scoped, created_at)
VALUES (?, ?, ?, ?, ?, NULL, NULL, NULL, NULL, 0, 'native', 0, 0, '', 0, ?);

-- name: SelectConversationBranch :one
WITH RECURSIVE lineage(id, parent_branch_id, replaced_turn_id, provider_scope_id, depth) AS (
    SELECT branch.id, branch.parent_branch_id, branch.replaced_turn_id,
           branch.provider_scope_id, 0
    FROM conversation_branches AS branch
    WHERE branch.conversation_id = sqlc.arg(conversation_id)
      AND branch.id = sqlc.arg(branch_id)
    UNION ALL
    SELECT parent.id, parent.parent_branch_id, parent.replaced_turn_id,
           parent.provider_scope_id, lineage.depth + 1
    FROM lineage
    JOIN conversation_branches AS parent ON parent.id = lineage.parent_branch_id
    WHERE parent.conversation_id = sqlc.arg(conversation_id)
)
SELECT b.*, b.id = c.active_branch_id AS active,
       CAST(COALESCE((
           SELECT lineage.provider_scope_id
           FROM lineage
           WHERE lineage.provider_scope_id <> ''
              OR lineage.parent_branch_id IS NULL
              OR lineage.replaced_turn_id IS NULL
           ORDER BY lineage.depth
           LIMIT 1
       ), '') AS TEXT) AS effective_provider_scope_id,
       CAST(COALESCE((
           SELECT lineage.id
           FROM lineage
           WHERE lineage.parent_branch_id IS NULL
              OR lineage.replaced_turn_id IS NULL
           ORDER BY lineage.depth
           LIMIT 1
       ), '') AS TEXT) AS provider_binding_id
FROM conversation_branches AS b
JOIN conversations AS c ON c.id = b.conversation_id
WHERE b.conversation_id = sqlc.arg(conversation_id)
  AND b.id = sqlc.arg(branch_id)
LIMIT 1;

-- name: SelectConversationBranches :many
WITH RECURSIVE lineages(branch_id, id, parent_branch_id, replaced_turn_id, provider_scope_id, depth) AS (
    SELECT branch.id, branch.id, branch.parent_branch_id, branch.replaced_turn_id,
           branch.provider_scope_id, 0
    FROM conversation_branches AS branch
    WHERE branch.conversation_id = sqlc.arg(conversation_id)
    UNION ALL
    SELECT lineage.branch_id, parent.id, parent.parent_branch_id,
           parent.replaced_turn_id, parent.provider_scope_id, lineage.depth + 1
    FROM lineages AS lineage
    JOIN conversation_branches AS parent ON parent.id = lineage.parent_branch_id
    WHERE parent.conversation_id = sqlc.arg(conversation_id)
)
SELECT b.*, b.id = c.active_branch_id AS active,
       CAST(COALESCE((
           SELECT lineage.provider_scope_id
           FROM lineages AS lineage
           WHERE lineage.branch_id = b.id
             AND (lineage.provider_scope_id <> ''
                  OR lineage.parent_branch_id IS NULL
                  OR lineage.replaced_turn_id IS NULL)
           ORDER BY lineage.depth
           LIMIT 1
       ), '') AS TEXT) AS effective_provider_scope_id,
       CAST(COALESCE((
           SELECT lineage.id
           FROM lineages AS lineage
           WHERE lineage.branch_id = b.id
             AND (lineage.parent_branch_id IS NULL OR lineage.replaced_turn_id IS NULL)
           ORDER BY lineage.depth
           LIMIT 1
       ), '') AS TEXT) AS provider_binding_id
FROM conversation_branches AS b
JOIN conversations AS c ON c.id = b.conversation_id
WHERE b.conversation_id = sqlc.arg(conversation_id)
ORDER BY b.created_at, b.id;

-- The selected human prompt must belong to the active lineage. Its immutable
-- sequence determines one ancestry boundary for turns, messages, activities and
-- provider events. The previous provider turn is the fork target; it is empty for
-- the first prompt, which tells the service to start a fresh provider thread.
-- A provider boundary is the nearest ancestor that is either the root or has no
-- replaced turn. Agent switching creates the latter kind: older Tallpine history stays
-- visible, but its provider turn ids can never be sent to the new driver.
-- name: SelectConversationEditAnchor :one
WITH RECURSIVE active_path(branch_id, max_sequence, depth) AS (
    SELECT conversations.active_branch_id, CAST(NULL AS INTEGER), 0
    FROM conversations
    WHERE conversations.id = sqlc.arg(conversation_id)
    UNION ALL
    SELECT branch.parent_branch_id,
           CASE
               WHEN path.max_sequence IS NULL THEN branch.fork_after_sequence
               WHEN branch.fork_after_sequence < path.max_sequence THEN branch.fork_after_sequence
               ELSE path.max_sequence
           END,
           path.depth + 1
    FROM active_path AS path
    JOIN conversation_branches AS branch ON branch.id = path.branch_id
    WHERE branch.parent_branch_id IS NOT NULL
), active_binding_floor AS (
    SELECT branch.id, branch.fork_after_sequence
    FROM active_path AS path
    JOIN conversation_branches AS branch ON branch.id = path.branch_id
    WHERE branch.parent_branch_id IS NULL
       OR branch.replaced_turn_id IS NULL
    ORDER BY path.depth
    LIMIT 1
), active_opaque_scope_floor AS (
    SELECT branch.id, branch.fork_after_sequence
    FROM active_path AS path
    JOIN conversation_branches AS branch ON branch.id = path.branch_id
    WHERE branch.provider_scope_id <> ''
       OR branch.parent_branch_id IS NULL
       OR branch.replaced_turn_id IS NULL
    ORDER BY path.depth
    LIMIT 1
), active_branch AS (
    SELECT branch.*
    FROM conversations AS conversation
    JOIN conversation_branches AS branch ON branch.id = conversation.active_branch_id
    WHERE conversation.id = sqlc.arg(conversation_id)
), selected_message AS (
    SELECT message.conversation_id,
           message.turn_id,
           message.sequence,
           message.delivery_content_json,
           active_binding_floor.fork_after_sequence AS replay_floor_sequence,
           active_opaque_scope_floor.fork_after_sequence AS opaque_scope_floor_sequence,
           active_branch.parent_branch_id IS NOT NULL
               AND active_branch.replaced_turn_id = message.turn_id
               AND active_branch.replacement_turn_id IS NULL AS retry_active_branch
    FROM conversation_messages AS message
    JOIN active_path AS path ON path.branch_id = message.branch_id
    CROSS JOIN active_branch
    CROSS JOIN active_binding_floor
    CROSS JOIN active_opaque_scope_floor
    WHERE message.conversation_id = sqlc.arg(conversation_id)
      AND message.turn_id = sqlc.arg(replaced_turn_id)
      AND message.role = 'user'
      AND message.origin = 'human'
      AND message.sequence > active_binding_floor.fork_after_sequence
      AND (
          path.max_sequence IS NULL
          OR message.sequence <= path.max_sequence
          OR (
              active_branch.replaced_turn_id = message.turn_id
              AND active_branch.replacement_turn_id IS NULL
          )
      )
    LIMIT 1
)
SELECT selected_message.conversation_id,
       conversation.active_branch_id AS source_branch_id,
       selected_message.turn_id AS replaced_turn_id,
       CAST(COALESCE((
           SELECT previous_turn.provider_turn_id
           FROM conversation_messages AS previous_message
           JOIN conversation_turns AS previous_turn
             ON previous_turn.id = previous_message.turn_id
           JOIN active_path AS previous_path
             ON previous_path.branch_id = previous_message.branch_id
           WHERE previous_message.conversation_id = selected_message.conversation_id
             AND previous_message.role = 'user'
             AND previous_message.sequence < selected_message.sequence
             AND previous_message.sequence > selected_message.opaque_scope_floor_sequence
             AND previous_turn.provider_turn_id <> ''
             AND previous_turn.rolled_back_at IS NULL
             AND (previous_path.max_sequence IS NULL
                  OR previous_message.sequence <= previous_path.max_sequence)
           ORDER BY previous_message.sequence DESC
           LIMIT 1
       ), '') AS TEXT) AS previous_provider_turn_id,
       selected_message.sequence - 1 AS fork_after_sequence,
       selected_message.replay_floor_sequence,
       EXISTS (
           SELECT 1
           FROM conversation_messages AS prior_message
           JOIN active_path AS prior_path ON prior_path.branch_id = prior_message.branch_id
           LEFT JOIN conversation_turns AS prior_turn ON prior_turn.id = prior_message.turn_id
           WHERE prior_message.conversation_id = selected_message.conversation_id
             AND prior_message.sequence > selected_message.replay_floor_sequence
             AND prior_message.sequence < selected_message.sequence
             AND TRIM(prior_message.text) <> ''
             AND (prior_message.turn_id IS NULL OR prior_turn.rolled_back_at IS NULL)
             AND (prior_path.max_sequence IS NULL OR prior_message.sequence <= prior_path.max_sequence)
           UNION ALL
           SELECT 1
           FROM conversation_activities AS prior_activity
           JOIN active_path AS prior_path ON prior_path.branch_id = prior_activity.branch_id
           LEFT JOIN conversation_turns AS prior_turn ON prior_turn.id = prior_activity.turn_id
           WHERE prior_activity.conversation_id = selected_message.conversation_id
             AND prior_activity.sequence > selected_message.replay_floor_sequence
             AND prior_activity.sequence < selected_message.sequence
             -- This row tells Tallpine's UI that a fresh provider context began; it is
             -- not provider-visible context to reconstruct before the first prompt.
             AND prior_activity.provider_item_id NOT LIKE 'ao-context-reset:%'
             AND prior_activity.status <> 'cancelled'
             AND (prior_activity.turn_id IS NULL OR prior_turn.rolled_back_at IS NULL)
             AND (prior_path.max_sequence IS NULL OR prior_activity.sequence <= prior_path.max_sequence)
           LIMIT 1
       ) AS has_prior_context,
       selected_message.delivery_content_json AS original_delivery_content_json,
       selected_message.retry_active_branch
FROM selected_message
JOIN conversations AS conversation ON conversation.id = selected_message.conversation_id;

-- The renderer receives bounded history pages, so it cannot infer a native fork
-- anchor by scanning only the currently loaded turns. Return the first durable,
-- provider-backed human prompt in the active opaque provider scope; every later
-- prompt has a native anchor when the driver advertises fork.
-- name: SelectConversationNativeForkAvailableAfterSequence :one
WITH RECURSIVE active_path(branch_id, max_sequence, depth) AS (
    SELECT conversations.active_branch_id, CAST(NULL AS INTEGER), 0
    FROM conversations
    WHERE conversations.id = sqlc.arg(conversation_id)
    UNION ALL
    SELECT branch.parent_branch_id,
           CASE
               WHEN path.max_sequence IS NULL THEN branch.fork_after_sequence
               WHEN branch.fork_after_sequence < path.max_sequence THEN branch.fork_after_sequence
               ELSE path.max_sequence
           END,
           path.depth + 1
    FROM active_path AS path
    JOIN conversation_branches AS branch ON branch.id = path.branch_id
    WHERE branch.parent_branch_id IS NOT NULL
), active_opaque_scope_floor AS (
    SELECT branch.fork_after_sequence
    FROM active_path AS path
    JOIN conversation_branches AS branch ON branch.id = path.branch_id
    WHERE branch.provider_scope_id <> ''
       OR branch.parent_branch_id IS NULL
       OR branch.replaced_turn_id IS NULL
    ORDER BY path.depth
    LIMIT 1
)
SELECT CAST(COALESCE(MIN(message.sequence), 0) AS INTEGER)
FROM conversation_messages AS message
JOIN conversation_turns AS turn ON turn.id = message.turn_id
JOIN active_path AS path ON path.branch_id = message.branch_id
CROSS JOIN active_opaque_scope_floor
WHERE message.conversation_id = sqlc.arg(conversation_id)
  AND message.role = 'user'
  AND message.origin = 'human'
  AND message.sequence > active_opaque_scope_floor.fork_after_sequence
  AND turn.provider_turn_id <> ''
  AND turn.rolled_back_at IS NULL
  AND (path.max_sequence IS NULL OR message.sequence <= path.max_sequence);

-- name: UpdateConversationBranchReplacement :execrows
UPDATE conversation_branches
SET replacement_turn_id = sqlc.arg(replacement_turn_id)
WHERE conversation_branches.id = sqlc.arg(branch_id)
  AND conversation_branches.conversation_id = (
      SELECT conversation_turns.conversation_id
      FROM conversation_turns
      WHERE conversation_turns.id = sqlc.arg(replacement_turn_id)
  );

-- An edit child is activated before its first prompt is sent so provider events
-- land on the right lineage. If Tallpine stops between those durable steps, startup
-- uses the first human prompt actually written on that child as its replacement.
-- name: SelectFirstHumanTurnOnBranch :one
SELECT conversation_turns.id
FROM conversation_turns
JOIN conversation_messages
  ON conversation_messages.turn_id = conversation_turns.id
 AND conversation_messages.conversation_id = conversation_turns.conversation_id
WHERE conversation_turns.conversation_id = sqlc.arg(conversation_id)
  AND conversation_turns.branch_id = sqlc.arg(branch_id)
  AND conversation_messages.branch_id = sqlc.arg(branch_id)
  AND conversation_messages.role = 'user'
  AND conversation_messages.origin = 'human'
  AND conversation_turns.rolled_back_at IS NULL
ORDER BY conversation_messages.sequence, conversation_turns.id
LIMIT 1;

-- name: ActivateConversationBranch :execrows
UPDATE conversations
SET active_branch_id = ?, updated_at = ?
WHERE id = ?;

-- Intake a session queued before its fresh provider existed belongs to that
-- provider's scope, so native replay can correlate it after a restart. Rows
-- move with their turn; dispatched or rolled-back turns stay where they are.
-- name: MoveUndispatchedTurnMessagesToBranch :exec
UPDATE conversation_messages
SET branch_id = sqlc.arg(branch_id)
WHERE conversation_messages.conversation_id = sqlc.arg(conversation_id)
  AND conversation_messages.branch_id = sqlc.arg(parent_branch_id)
  AND conversation_messages.turn_id IN (
      SELECT intake.id FROM conversation_turns AS intake
      WHERE intake.conversation_id = sqlc.arg(conversation_id)
        AND intake.branch_id = sqlc.arg(parent_branch_id)
        AND intake.handled_by_session_id = sqlc.arg(session_id)
        AND intake.state = 'queued' AND intake.provider_turn_id = '' AND intake.rolled_back_at IS NULL
  );

-- name: MoveUndispatchedTurnActivitiesToBranch :exec
UPDATE conversation_activities
SET branch_id = sqlc.arg(branch_id)
WHERE conversation_activities.conversation_id = sqlc.arg(conversation_id)
  AND conversation_activities.branch_id = sqlc.arg(parent_branch_id)
  AND conversation_activities.turn_id IN (
      SELECT intake.id FROM conversation_turns AS intake
      WHERE intake.conversation_id = sqlc.arg(conversation_id)
        AND intake.branch_id = sqlc.arg(parent_branch_id)
        AND intake.handled_by_session_id = sqlc.arg(session_id)
        AND intake.state = 'queued' AND intake.provider_turn_id = '' AND intake.rolled_back_at IS NULL
  );

-- name: MoveUndispatchedTurnsToBranch :exec
UPDATE conversation_turns
SET branch_id = sqlc.arg(branch_id)
WHERE conversation_id = sqlc.arg(conversation_id)
  AND branch_id = sqlc.arg(parent_branch_id)
  AND handled_by_session_id = sqlc.arg(session_id)
  AND state = 'queued' AND provider_turn_id = '' AND rolled_back_at IS NULL;
