-- The raw provider event archive, and the only way to answer "what did the
-- provider actually say" once a projection turns out to be wrong. The archive
-- janitor removes rows nothing reads again (see provider_event_retention.sql).
--
-- branch_id is the conversation's active branch, written by the INSERT itself:
-- conversation_provider_events_branch_insert only acts on a row that arrives with
-- an empty branch_id, and would otherwise UPDATE every row it has just written.
-- The COALESCE keeps a conversation that does not exist failing on its foreign key,
-- as before; a NULL here would be a NOT NULL violation, which INSERT OR IGNORE skips
-- without an error.
--
-- An identity is a replay when it is archived (the unique dedupe index ignores
-- the row) or when compaction or retention already removed its row and kept the
-- identity in conversation_provider_event_keys (the NOT EXISTS selects no row).
-- name: InsertConversationProviderEvent :execrows
INSERT OR IGNORE INTO conversation_provider_events (
    conversation_id, session_id, provider_event_id, method, payload_json, received_at, branch_id
)
SELECT sqlc.arg(conversation_id), sqlc.arg(session_id), sqlc.arg(provider_event_id), sqlc.arg(method),
       sqlc.arg(payload_json), sqlc.arg(received_at),
       COALESCE((SELECT active_branch_id FROM conversations WHERE id = sqlc.arg(conversation_id)), '')
WHERE sqlc.arg(provider_event_id) = ''
   OR NOT EXISTS (
       SELECT 1 FROM conversation_provider_event_keys k
       WHERE k.conversation_id = sqlc.arg(conversation_id)
         AND k.provider_event_id = sqlc.arg(provider_event_id)
   );

-- name: SelectConversationProviderEvents :many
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
SELECT conversation_provider_events.* FROM conversation_provider_events
JOIN active_path AS path ON path.branch_id = conversation_provider_events.branch_id
WHERE conversation_provider_events.conversation_id = sqlc.arg(conversation_id)
  AND conversation_provider_events.id > sqlc.arg(id)
ORDER BY conversation_provider_events.id
LIMIT sqlc.arg(page_limit);
