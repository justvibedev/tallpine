-- name: InsertConversationTurn :exec
INSERT INTO conversation_turns (
    id, conversation_id, handled_by_session_id, provider_turn_id,
    controller_generation, retry_of_turn_id, state, requested_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: InsertReviewConversationTurn :exec
INSERT INTO conversation_turns (
    id, conversation_id, handled_by_session_id, handled_by_review_id,
    provider_turn_id, controller_generation, retry_of_turn_id, state, requested_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- A turn the PROVIDER started that Tallpine never dispatched: a compaction runs as its
-- own turn, and so does work resumed inside the provider's own history. Without a
-- row every item it emits correlates to no turn, which silently unpicks the
-- timeline. INSERT OR IGNORE because the provider re-announces a turn on resume.
-- NOTE: keep these comments ASCII. sqlc locates its star-expansion edits by byte
-- offset, so a multi-byte character here silently corrupts later queries.
-- name: AdoptProviderConversationTurn :exec
INSERT OR IGNORE INTO conversation_turns (
    id, conversation_id, handled_by_session_id, provider_turn_id,
    controller_generation, state, requested_at, started_at
) VALUES (?, ?, ?, ?, ?, 'running', ?, ?);

-- name: AdoptReviewProviderConversationTurn :exec
INSERT OR IGNORE INTO conversation_turns (
    id, conversation_id, handled_by_session_id, handled_by_review_id,
    provider_turn_id, controller_generation, state, requested_at, started_at
) VALUES (?, ?, ?, ?, ?, ?, 'running', ?, ?);

-- Correlating a provider notification back to its turn happens on every streamed
-- event, so it is a keyed lookup rather than a scan.
-- name: SelectConversationTurnByProviderID :one
SELECT * FROM conversation_turns
WHERE conversation_id = ? AND provider_turn_id = ?
LIMIT 1;

-- name: BindConversationTurnProviderID :exec
UPDATE conversation_turns
SET provider_turn_id = ?, started_at = COALESCE(started_at, ?)
WHERE id = ?;

-- name: MarkConversationTurnStarted :exec
UPDATE conversation_turns
SET state = 'running', started_at = COALESCE(started_at, ?)
WHERE id = ?;

-- name: SettleConversationTurn :exec
UPDATE conversation_turns
SET state = ?, error_message = ?, completed_at = COALESCE(completed_at, ?)
WHERE id = ?;

-- A streamed assistant item may not receive item/completed when steering causes
-- the provider to finish the turn without replaying it: the accumulated text is
-- still the durable answer, and the enclosing turn is the terminal boundary.
-- name: SettleStreamingConversationMessagesForTurn :exec
UPDATE conversation_messages
SET streaming = 0, revision = revision + 1, updated_at = sqlc.arg(updated_at)
WHERE conversation_id = sqlc.arg(conversation_id)
  AND turn_id = sqlc.arg(turn_id)
  AND role = 'assistant'
  AND streaming = 1;

-- A provider can acknowledge an interrupted/failed turn without first emitting
-- item/completed for the command it killed. Settle those rows with the enclosing
-- turn so clients never show a permanent live spinner for work that has stopped.
-- name: SettleRunningConversationActivitiesForTurn :exec
UPDATE conversation_activities
SET status = sqlc.arg(status), revision = revision + 1, updated_at = sqlc.arg(updated_at)
WHERE conversation_activities.conversation_id = sqlc.arg(conversation_id)
  AND turn_id = sqlc.arg(turn_id)
  AND status = 'running';

-- Successful completion is the terminal fact for a plan even when the provider
-- omits its customary final plan notification. Keep the timeline copy identical
-- to the turn copy that SettleTurn finalizes from the same event.
-- name: FinalizeConversationPlanActivity :exec
UPDATE conversation_activities
SET status = 'completed',
    summary = sqlc.arg(summary),
    detail_json = sqlc.arg(detail_json),
    revision = revision + 1,
    updated_at = sqlc.arg(updated_at)
WHERE conversation_activities.conversation_id = sqlc.arg(conversation_id)
  AND turn_id = sqlc.arg(turn_id)
  AND kind = 'plan';

-- The same invariant applies when startup discovers work abandoned by a dead
-- controller. This runs before SettleOrphanedConversationTurns while their turn
-- states still identify the affected rows.
-- name: FailOrphanedConversationActivities :exec
UPDATE conversation_activities
SET status = 'failed', revision = revision + 1, updated_at = sqlc.arg(updated_at)
WHERE status = 'running'
  AND turn_id IN (
      SELECT id FROM conversation_turns
      WHERE handled_by_session_id = sqlc.arg(handled_by_session_id)
        AND state IN ('queued', 'running')
  );

-- Restart reconciliation: a turn left running by a dead controller is not
-- evidence the work finished, so it is settled honestly rather than silently
-- completed.
-- name: SettleOrphanedConversationTurns :exec
UPDATE conversation_turns
SET state = 'failed',
    error_message = 'controller ended before the turn completed',
    completed_at = ?
WHERE handled_by_session_id = ? AND state IN ('queued', 'running');

-- The queued messages a dying controller never delivered, with who sent them,
-- so each sender can be told (B867). Read in the same transaction that fails
-- them.
-- name: ListOrphanedQueuedConversationTurns :many
SELECT conversation_turns.id,
       conversation_turns.requested_at,
       conversation_messages.text,
       conversation_messages.sender_session_id
FROM conversation_turns
JOIN conversation_messages
    ON conversation_messages.turn_id = conversation_turns.id
    AND conversation_messages.role = 'user'
WHERE conversation_turns.handled_by_session_id = ?
  AND conversation_turns.state = 'queued'
ORDER BY conversation_turns.requested_at, conversation_turns.rowid, conversation_messages.sequence;

-- A queued message never reached the provider, so it is labelled undelivered
-- rather than with the running turn's "ended before the turn completed".
-- name: FailOrphanedQueuedConversationTurns :exec
UPDATE conversation_turns
SET state = 'failed',
    error_message = 'undelivered: the agent ended before this queued message reached it',
    completed_at = ?
WHERE handled_by_session_id = ? AND state = 'queued';

-- Startup reconciliation settles only what the dead controller had in flight.
-- Queued turns never reached the provider, so they stay queued for the
-- replacement controller to deliver.
-- name: SettleOrphanedRunningConversationTurns :exec
UPDATE conversation_turns
SET state = 'failed',
    error_message = 'controller ended before the turn completed',
    completed_at = ?
WHERE handled_by_session_id = ? AND state = 'running';

-- Reviewer Chat has its own controller generation on review, separate from
-- the worker session. Settle only turns owned by that review conversation.
-- name: FailOrphanedReviewActivities :exec
UPDATE conversation_activities
SET status = 'failed', revision = revision + 1, updated_at = sqlc.arg(updated_at)
WHERE conversation_activities.conversation_id = sqlc.arg(conversation_id)
  AND status = 'running'
  AND conversation_activities.turn_id IN (
      SELECT conversation_turns.id FROM conversation_turns
      WHERE conversation_turns.conversation_id = sqlc.arg(conversation_id)
        AND conversation_turns.handled_by_review_id = sqlc.arg(review_id)
        AND conversation_turns.state IN ('queued', 'running')
  );

-- name: SettleOrphanedReviewTurns :exec
UPDATE conversation_turns
SET state = 'failed',
    error_message = 'controller ended before the turn completed',
    completed_at = sqlc.arg(completed_at)
WHERE conversation_turns.conversation_id = sqlc.arg(conversation_id)
  AND conversation_turns.handled_by_review_id = sqlc.arg(review_id)
  AND conversation_turns.state IN ('queued', 'running');

-- The running turns visible on the active branch, in the same order as the
-- snapshot. Interrupt uses this exact projection when in-memory turn tracking
-- has lost what the UI is showing; nested provider turns mean more than one row
-- can legitimately be running at once, and Stop must not leave one behind. A
-- live reconnect reads it too: it needs only the running turns, and loading the
-- whole history instead could outlast its recovery deadline (B810).
-- name: ListVisibleRunningTurnsForConversation :many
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
  AND conversation_turns.state = 'running'
  AND conversation_turns.promoted_to_turn_id IS NULL
  AND (path.max_sequence IS NULL OR EXISTS (
      SELECT 1 FROM conversation_messages AS lineage_message
      WHERE lineage_message.turn_id = conversation_turns.id
        AND lineage_message.conversation_id = conversation_turns.conversation_id
        AND lineage_message.sequence <= path.max_sequence
      UNION ALL
      SELECT 1 FROM conversation_activities AS lineage_activity
      WHERE lineage_activity.turn_id = conversation_turns.id
        AND lineage_activity.conversation_id = conversation_turns.conversation_id
        AND lineage_activity.sequence <= path.max_sequence
  ))
ORDER BY conversation_turns.requested_at, conversation_turns.rowid;

-- Overwrite the turn's changed-file summary. The provider re-sends the whole diff
-- on every update, so the latest payload is the complete answer and there is
-- nothing to merge with what was there before.
-- NOTE: keep these comments ASCII. sqlc locates its star-expansion edits by byte
-- offset, so a multi-byte character here silently corrupts later queries.
-- name: UpdateConversationTurnDiff :execrows
UPDATE conversation_turns
SET diff_json = ?
WHERE conversation_id = ? AND provider_turn_id = ?;

-- Overwrite the turn's plan. The provider re-sends the whole plan on every change,
-- so the latest payload is the complete answer and there is nothing to merge.
--
-- execrows so the caller can tell "recorded" from "no such turn", which is a real
-- case after a restart: a plan can arrive for a provider turn Tallpine never recorded.
-- NOTE: keep these comments ASCII. sqlc locates its star-expansion edits by byte
-- offset, so a multi-byte character here silently corrupts later queries.
-- name: UpdateConversationTurnPlan :execrows
UPDATE conversation_turns
SET plan_json = ?
WHERE conversation_id = ? AND provider_turn_id = ?;

-- name: SelectConversationTurnByID :one
SELECT * FROM conversation_turns WHERE id = ? LIMIT 1;

-- Turns are read in full, rolled-back ones included. They carry rolled_back_at, so
-- a client can report how much an undo discarded instead of watching the timeline
-- silently shrink.
-- NOTE: keep these comments ASCII. sqlc locates its star-expansion edits by byte
-- offset, so a multi-byte character here silently corrupts later queries.
-- name: SelectConversationTurns :many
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
  AND conversation_turns.promoted_to_turn_id IS NULL
  AND (path.max_sequence IS NULL OR EXISTS (
      SELECT 1 FROM conversation_messages AS lineage_message
      WHERE lineage_message.turn_id = conversation_turns.id
        AND lineage_message.conversation_id = conversation_turns.conversation_id
        AND lineage_message.sequence <= path.max_sequence
      UNION ALL
      SELECT 1 FROM conversation_activities AS lineage_activity
      WHERE lineage_activity.turn_id = conversation_turns.id
        AND lineage_activity.conversation_id = conversation_turns.conversation_id
        AND lineage_activity.sequence <= path.max_sequence
  ))
ORDER BY conversation_turns.requested_at, conversation_turns.rowid;

-- The latest non-discarded turn uses the same active lineage and ordering as
-- SelectConversationTurns, independently of where late timeline items occur.
-- name: SelectLatestConversationTurn :one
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
  AND conversation_turns.promoted_to_turn_id IS NULL
  AND conversation_turns.rolled_back_at IS NULL
  AND (path.max_sequence IS NULL OR EXISTS (
      SELECT 1 FROM conversation_messages AS lineage_message
      WHERE lineage_message.turn_id = conversation_turns.id
        AND lineage_message.conversation_id = conversation_turns.conversation_id
        AND lineage_message.sequence <= path.max_sequence
      UNION ALL
      SELECT 1 FROM conversation_activities AS lineage_activity
      WHERE lineage_activity.turn_id = conversation_turns.id
        AND lineage_activity.conversation_id = conversation_turns.conversation_id
        AND lineage_activity.sequence <= path.max_sequence
  ))
ORDER BY conversation_turns.requested_at DESC, conversation_turns.rowid DESC
LIMIT 1;

-- Turns represented by one bounded timeline page. Active turns are included
-- even before their first item arrives, so the live-turn controls never vanish.
-- name: SelectConversationTurnsPage :many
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
  AND conversation_turns.promoted_to_turn_id IS NULL
  AND (path.max_sequence IS NULL OR EXISTS (
      SELECT 1 FROM conversation_messages AS lineage_message
      WHERE lineage_message.turn_id = conversation_turns.id
        AND lineage_message.conversation_id = conversation_turns.conversation_id
        AND lineage_message.sequence <= path.max_sequence
      UNION ALL
      SELECT 1 FROM conversation_activities AS lineage_activity
      WHERE lineage_activity.turn_id = conversation_turns.id
        AND lineage_activity.conversation_id = conversation_turns.conversation_id
        AND lineage_activity.sequence <= path.max_sequence
  ))
  AND (
    conversation_turns.state IN ('queued', 'running')
    OR conversation_turns.id IN (
      SELECT turn_id FROM conversation_messages
      WHERE conversation_messages.conversation_id = sqlc.arg(conversation_id)
        AND turn_id IS NOT NULL
        AND conversation_messages.sequence >= sqlc.arg(oldest_sequence)
        AND conversation_messages.sequence < sqlc.arg(before_sequence)
      UNION
      SELECT turn_id FROM conversation_activities
      WHERE conversation_activities.conversation_id = sqlc.arg(conversation_id)
        AND turn_id IS NOT NULL
        AND conversation_activities.sequence >= sqlc.arg(oldest_sequence)
        AND conversation_activities.sequence < sqlc.arg(before_sequence)
    )
  )
ORDER BY conversation_turns.requested_at, conversation_turns.rowid;

-- Everything from the named turn to the end of the conversation, which is the range
-- an undo discards. Inclusive of the named turn: the state a person wants back is
-- the one from before they sent the message they pointed at.
--
-- The cut is on rowid rather than requested_at because rowid is assigned by the
-- insert and strictly increasing, so it orders turns recorded in the same clock tick
-- the same way SelectConversationTurns does. Two turns sharing a timestamp is
-- ordinary; two turns sharing a rowid is impossible.
-- name: MarkConversationTurnsRolledBack :execrows
UPDATE conversation_turns
SET rolled_back_at = ?
WHERE conversation_turns.conversation_id = ?
  AND conversation_turns.rolled_back_at IS NULL
  AND (
      conversation_turns.rowid >= (
          SELECT anchor.rowid FROM conversation_turns AS anchor WHERE anchor.id = sqlc.arg(anchor_turn_id)
      )
      OR conversation_turns.promoted_to_turn_id IN (
          SELECT target.id FROM conversation_turns AS target
          WHERE target.conversation_id = conversation_turns.conversation_id
            AND target.rowid >= (
                SELECT anchor.rowid FROM conversation_turns AS anchor WHERE anchor.id = sqlc.arg(anchor_turn_id)
            )
      )
  );

-- A discarded turn that never reached the provider settles as interrupted rather
-- than staying queued forever. Nothing went wrong and nothing failed: the user
-- undid the conversation out from under a message that was still waiting, and
-- dispatching it later would send it against a history it was never written for.
-- name: InterruptRolledBackQueuedTurns :exec
UPDATE conversation_turns
SET state = 'interrupted', completed_at = ?
WHERE conversation_id = ?
  AND state IN ('queued', 'running')
  AND rolled_back_at IS NOT NULL;

-- Older Tallpine builds stored compaction boundaries without their provider turn.
-- Correlate those at or after the rollback anchor so the normal rolled-back-turn
-- filter hides facts the provider has now forgotten. The anchor's rows all live
-- in the target conversation; scoping the lookups to it keeps them on the
-- conversation indexes instead of scanning every message and activity.
-- name: AttachLegacyCompactionsToRollbackAnchor :exec
UPDATE conversation_activities
SET turn_id = sqlc.arg(anchor_turn_id),
    revision = revision + 1,
    updated_at = sqlc.arg(updated_at)
WHERE conversation_activities.conversation_id = sqlc.arg(target_conversation_id)
  AND turn_id IS NULL
  AND kind = 'system'
  AND json_extract(detail_json, '$.event') = 'compaction'
  AND sequence >= COALESCE((
      SELECT MIN(sequence) FROM (
          SELECT anchor_message.sequence FROM conversation_messages AS anchor_message
          WHERE anchor_message.conversation_id = sqlc.arg(target_conversation_id)
            AND anchor_message.turn_id = sqlc.arg(anchor_turn_id)
          UNION ALL
          SELECT anchor_activity.sequence FROM conversation_activities AS anchor_activity
          WHERE anchor_activity.conversation_id = sqlc.arg(target_conversation_id)
            AND anchor_activity.turn_id = sqlc.arg(anchor_turn_id)
      )
  ), 0);

-- Conversation state must describe the latest compaction that still exists in
-- provider history after rollback, not the latest one Tallpine ever observed.
-- name: RecomputeConversationCompactedAt :exec
UPDATE conversations
SET compacted_at = (
      SELECT MAX(activity.created_at)
      FROM conversation_activities AS activity
      WHERE activity.conversation_id = conversations.id
        AND activity.kind = 'system'
        AND json_extract(activity.detail_json, '$.event') = 'compaction'
        AND (activity.turn_id IS NULL OR activity.turn_id NOT IN (
            SELECT discarded.id FROM conversation_turns AS discarded
            WHERE discarded.conversation_id = conversations.id
              AND discarded.rolled_back_at IS NOT NULL
        ))
    ),
    updated_at = sqlc.arg(updated_at)
WHERE conversations.id = sqlc.arg(target_conversation_id);

-- An approval inside a discarded turn can never be answered: the provider call it
-- was blocking belongs to history the provider has dropped. A rollback is refused
-- while a turn runs, so in practice there is nothing here to close; the statement
-- exists so the invariant is enforced rather than argued.
-- name: FailRolledBackConversationApprovals :exec
UPDATE conversation_activities
SET status = 'failed', revision = revision + 1, updated_at = ?
WHERE conversation_activities.conversation_id = ?
  AND conversation_activities.kind = 'approval'
  AND conversation_activities.status = 'pending'
  AND conversation_activities.turn_id IN (
      SELECT discarded.id FROM conversation_turns AS discarded
      WHERE discarded.conversation_id = ? AND discarded.rolled_back_at IS NOT NULL
  );

-- The newest turn a session's controller ran to a normal end. A turn cut off by
-- a restart is interrupted or recovered, not completed, so it never counts.
-- name: SelectLatestCompletedTurnBySession :one
SELECT * FROM conversation_turns
WHERE handled_by_session_id = ? AND state = 'completed'
  AND completed_at IS NOT NULL AND rolled_back_at IS NULL
ORDER BY completed_at DESC
LIMIT 1;
