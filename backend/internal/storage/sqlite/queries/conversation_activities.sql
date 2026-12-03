-- branch_id is the conversation's active branch, written by the INSERT itself so
-- conversation_activities_branch_insert has nothing to do. That trigger only acts
-- on a row that arrives with an empty branch_id and would otherwise UPDATE every
-- activity it has just written: two writes per activity instead of one.
-- name: InsertConversationActivity :exec
INSERT INTO conversation_activities (
    id, conversation_id, turn_id, sequence, revision, kind, status,
    summary, detail_json, request_id, provider_item_id, created_at, updated_at, branch_id
) VALUES (
    sqlc.arg(id), sqlc.arg(conversation_id), sqlc.arg(turn_id), sqlc.arg(sequence), sqlc.arg(revision),
    sqlc.arg(kind), sqlc.arg(status), sqlc.arg(summary), sqlc.arg(detail_json), sqlc.arg(request_id),
    sqlc.arg(provider_item_id), sqlc.arg(created_at), sqlc.arg(updated_at),
    COALESCE((SELECT active_branch_id FROM conversations WHERE id = sqlc.arg(conversation_id)), '')
);

-- name: SettleConversationActivity :exec
UPDATE conversation_activities
SET status = ?, summary = ?, detail_json = ?, revision = revision + 1, updated_at = ?
WHERE conversation_id = ? AND provider_item_id = ? AND status <> 'cancelled';

-- Resolving an approval matches on the provider's request id, so a card the user
-- left on screen cannot answer a request that replaced it.
-- Merge the resolution into the provider payload so the offered decision kinds
-- remain available to audit/history readers after the request is answered.
-- name: ResolveConversationApproval :exec
UPDATE conversation_activities
SET status = 'resolved',
    detail_json = json_patch(detail_json, CAST(sqlc.arg(detail_json) AS TEXT)),
    revision = revision + 1,
    updated_at = sqlc.arg(updated_at)
WHERE conversation_id = sqlc.arg(conversation_id)
  AND request_id = sqlc.arg(request_id)
  AND status = 'pending';

-- name: HasPendingConversationInteractions :one
SELECT EXISTS (
    SELECT 1
    FROM conversation_activities
    WHERE conversation_id = ?
      AND kind IN ('approval', 'user_input')
      AND status = 'pending'
);

-- Any approval still pending when a controller dies can never be answered: the
-- provider call it was blocking is gone.
-- name: FailPendingConversationApprovals :exec
UPDATE conversation_activities
SET status = 'failed', revision = revision + 1, updated_at = ?
WHERE conversation_id = ? AND kind = 'approval' AND status = 'pending';

-- A structured input request is held by an in-memory provider RPC just like an
-- approval. If that controller disappears, the old card must stop accepting
-- answers because there is no longer a provider call to receive one.
-- name: FailPendingConversationInputs :exec
UPDATE conversation_activities
SET status = 'failed', revision = revision + 1, updated_at = ?
WHERE conversation_id = ? AND kind = 'user_input' AND status = 'pending';

-- A project conversation can move to a new orchestrator while the old provider
-- stream is still closing. Settle only requests owned by turns from that old
-- session; conversation-wide cleanup would also fail the replacement's requests.
-- name: FailPendingConversationRequestsForSession :exec
UPDATE conversation_activities
SET status = 'failed', revision = revision + 1, updated_at = sqlc.arg(updated_at)
WHERE conversation_activities.conversation_id = sqlc.arg(target_conversation_id)
  AND kind IN ('approval', 'user_input')
  AND status = 'pending'
  AND turn_id IN (
    SELECT id
    FROM conversation_turns
    WHERE conversation_turns.conversation_id = sqlc.arg(target_conversation_id)
      AND handled_by_session_id = sqlc.arg(handled_by_session_id)
  );

-- name: FailPendingReviewRequests :exec
UPDATE conversation_activities
SET status = 'failed', revision = revision + 1, updated_at = sqlc.arg(updated_at)
WHERE conversation_activities.conversation_id = sqlc.arg(conversation_id)
  AND kind IN ('approval', 'user_input')
  AND status = 'pending'
  AND conversation_activities.turn_id IN (
    SELECT conversation_turns.id FROM conversation_turns
    WHERE conversation_turns.conversation_id = sqlc.arg(conversation_id)
      AND conversation_turns.handled_by_review_id = sqlc.arg(review_id)
  );

-- Append streamed command output, capped in one statement.
--
-- The cap is applied here rather than in Go so the read, the concatenation, and
-- the truncation flag commit atomically: a runaway command must not be able to
-- interleave a second delta between a length check and the write that acts on it.
-- substr() does the capping and the CASE records that it happened, so output is
-- never silently cut.
--
-- SQLite length() on TEXT counts characters, not bytes, so the byte ceiling is up
-- to 4x max_output_chars in pathological UTF-8. That is still bounded and far
-- below the megabytes-per-row this exists to prevent; command output is
-- overwhelmingly ASCII.
--
-- execrows so the caller can tell "appended" from "no such activity yet", which
-- is a real case: a delta can arrive before the item/started that creates the row.
-- Once truncation is recorded, later deltas are deliberate no-ops. Keeping the
-- revision stable prevents the activity CDC trigger from invalidating every live
-- conversation client for text the row can no longer retain.
-- The first delta also drops the output a snapshot stored in detail_json before
-- any streamed (B842): from now on the read path shows this column instead, so
-- the copy is never shown again. Later snapshots are stored without it (see
-- store.compactActivityDetail). SET expressions read the row before the update,
-- so command_output = '' means this is the first delta.
-- NOTE: keep these comments ASCII. sqlc locates its star-expansion edits by byte
-- offset, so a multi-byte character here silently corrupts later queries.
-- name: AppendConversationActivityOutput :execrows
UPDATE conversation_activities
SET command_output = substr(command_output || sqlc.arg(delta), 1, sqlc.arg(max_output_chars)),
    detail_json = CASE
        WHEN command_output = '' AND instr(detail_json, '"output') > 0 AND json_valid(detail_json)
        THEN json_remove(detail_json, '$.output', '$.outputTruncated', '$.outputSource', '$.outputMayBePartial')
        ELSE detail_json
    END,
    command_output_truncated = CASE
        WHEN length(command_output) + length(sqlc.arg(delta)) > sqlc.arg(max_output_chars) THEN 1
        ELSE command_output_truncated
    END,
    revision = revision + 1,
    updated_at = sqlc.arg(updated_at)
WHERE conversation_id = sqlc.arg(conversation_id)
  AND provider_item_id = sqlc.arg(provider_item_id)
  AND status <> 'cancelled'
  AND command_output_truncated = 0;

-- Append provider prose streamed for one activity, capped in one statement.
--
-- Same shape and same reasoning as AppendConversationActivityOutput, against a
-- different column: this is the provider's own text for the item (reasoning
-- summary, terminal keystrokes, tool progress), not a program's output. The two are
-- kept apart because a reader must be able to tell them apart, and because a PTY
-- echoes what is typed, so merging them would show every keystroke twice.
--
-- execrows so the caller can tell "appended" from "no such activity yet", which is
-- a real case: a reasoning delta can arrive before the item/started that creates
-- the row.
-- As with command output, a capped stream stays immutable so a provider that keeps
-- emitting cannot create a no-visible-change CDC storm.
-- NOTE: keep these comments ASCII. sqlc locates its star-expansion edits by byte
-- offset, so a multi-byte character here silently corrupts later queries.
-- name: AppendConversationActivityStreamedText :execrows
UPDATE conversation_activities
SET streamed_text = substr(streamed_text || sqlc.arg(delta), 1, sqlc.arg(max_text_chars)),
    streamed_text_truncated = CASE
        WHEN length(streamed_text) + length(sqlc.arg(delta)) > sqlc.arg(max_text_chars) THEN 1
        ELSE streamed_text_truncated
    END,
    revision = revision + 1,
    updated_at = sqlc.arg(updated_at)
WHERE conversation_id = sqlc.arg(conversation_id)
  AND provider_item_id = sqlc.arg(provider_item_id)
  AND status <> 'cancelled'
  AND streamed_text_truncated = 0;

-- A capped delta is still associated with a real activity. Append callers use
-- this probe to distinguish that harmless no-op from the ordinary provider race
-- where output arrives before item/started creates the activity.
-- name: ConversationActivityExistsForProviderItem :one
SELECT EXISTS(
    SELECT 1
    FROM conversation_activities
    WHERE conversation_id = sqlc.arg(conversation_id)
      AND provider_item_id = sqlc.arg(provider_item_id)
      AND status <> 'cancelled'
);

-- Replace the streamed text with the provider's settled version.
--
-- Reasoning arrives twice: as deltas while the model works, and as the item's own
-- summary array when it completes. The settled form is authoritative, so it
-- replaces rather than appends -- the same relationship SettleConversationMessage
-- has with AppendConversationMessageDelta, and for the same reason: a client that
-- accumulated a dropped delta would otherwise keep a gap forever.
-- NOTE: keep these comments ASCII. sqlc locates its star-expansion edits by byte
-- offset, so a multi-byte character here silently corrupts later queries.
-- name: SettleConversationActivityStreamedText :execrows
UPDATE conversation_activities
SET streamed_text = ?, streamed_text_truncated = 0, revision = revision + 1, updated_at = ?
WHERE conversation_id = ? AND provider_item_id = ? AND status <> 'cancelled';

-- name: SelectConversationActivityByProviderItem :one
SELECT * FROM conversation_activities
WHERE conversation_id = ? AND provider_item_id = ?
LIMIT 1;

-- name: SelectConversationContextResetSequence :one
SELECT CAST(COALESCE(MAX(sequence), 0) AS INTEGER) AS sequence
FROM conversation_activities
WHERE conversation_id = ?
  AND kind = 'system'
  AND provider_item_id = ?;

-- Activities the agent still remembers, filtered the same way messages are and for
-- the same reason. See SelectConversationMessages.
-- name: SelectConversationActivities :many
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
SELECT conversation_activities.* FROM conversation_activities
JOIN active_path AS path ON path.branch_id = conversation_activities.branch_id
WHERE conversation_activities.conversation_id = sqlc.arg(conversation_id)
  AND (path.max_sequence IS NULL OR conversation_activities.sequence <= path.max_sequence)
  AND (conversation_activities.turn_id IS NULL OR conversation_activities.turn_id NOT IN (
      SELECT discarded.id FROM conversation_turns AS discarded
      WHERE discarded.conversation_id = sqlc.arg(conversation_id)
        AND (
          discarded.rolled_back_at IS NOT NULL
          OR discarded.state = 'cancelled'
        )
  ))
ORDER BY conversation_activities.sequence;

-- Budget IDs and byte lengths before loading payload columns. A single
-- oversized row remains readable so every page cursor can advance.
-- name: SelectConversationActivitiesPage :many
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
SELECT conversation_activities.id, conversation_activities.sequence,
       length(CAST(conversation_activities.summary AS BLOB)) + length(CAST(conversation_activities.detail_json AS BLOB)) + length(CAST(conversation_activities.command_output AS BLOB)) + length(CAST(conversation_activities.streamed_text AS BLOB)) AS row_bytes
FROM conversation_activities
JOIN active_path AS path ON path.branch_id = conversation_activities.branch_id
WHERE conversation_activities.conversation_id = sqlc.arg(conversation_id)
  AND conversation_activities.sequence < sqlc.arg(before_sequence)
  AND (path.max_sequence IS NULL OR conversation_activities.sequence <= path.max_sequence)
  AND (conversation_activities.turn_id IS NULL OR conversation_activities.turn_id NOT IN (
      SELECT discarded.id FROM conversation_turns AS discarded
      WHERE discarded.conversation_id = sqlc.arg(conversation_id)
        AND (
          discarded.rolled_back_at IS NOT NULL
          OR discarded.state = 'cancelled'
        )
  ))
ORDER BY conversation_activities.sequence DESC
LIMIT sqlc.arg(page_limit)
), page_budget(id, sequence, total_bytes, row_position) AS (
    SELECT id, sequence,
           SUM(row_bytes) OVER (ORDER BY sequence DESC ROWS UNBOUNDED PRECEDING) AS total_bytes,
           ROW_NUMBER() OVER (ORDER BY sequence DESC) AS row_position
    FROM page_candidates
)
SELECT conversation_activities.* FROM conversation_activities
JOIN page_budget AS budget ON conversation_activities.id = budget.id
WHERE budget.total_bytes <= CAST(sqlc.arg(page_bytes) AS INTEGER) OR budget.row_position = 1
ORDER BY budget.sequence DESC;

-- Existence-only probe (no payload columns) for rows older than a cursor.
-- name: HasConversationActivitiesBefore :one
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
FROM conversation_activities
JOIN active_path AS path ON path.branch_id = conversation_activities.branch_id
WHERE conversation_activities.conversation_id = sqlc.arg(conversation_id)
  AND conversation_activities.sequence < sqlc.arg(before_sequence)
  AND (path.max_sequence IS NULL OR conversation_activities.sequence <= path.max_sequence)
  AND (conversation_activities.turn_id IS NULL OR conversation_activities.turn_id NOT IN (
      SELECT discarded.id FROM conversation_turns AS discarded
      WHERE discarded.conversation_id = sqlc.arg(conversation_id)
        AND (
          discarded.rolled_back_at IS NOT NULL
          OR discarded.state = 'cancelled'
        )
  ))
LIMIT 1;
