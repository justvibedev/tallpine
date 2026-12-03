-- Subscription accounts Tallpine launches Claude Code and Codex with.

-- name: ListAgentAccounts :many
SELECT * FROM agent_accounts ORDER BY provider, created_at, id;

-- name: CreateAgentAccount :exec
INSERT INTO agent_accounts (id, provider, home, email, plan, created_at, org_id, org_name, source, auth_method, provider_account_id, verified_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateAgentAccountOrg :exec
UPDATE agent_accounts SET org_id = ?, org_name = ? WHERE id = ?;

-- name: SetAgentAccountLabel :execrows
UPDATE agent_accounts SET label = ? WHERE id = ?;

-- name: DeleteAgentAccount :exec
DELETE FROM agent_accounts WHERE id = ?;

-- name: DeleteAgentAccountDefaultFor :exec
DELETE FROM agent_account_defaults WHERE account_id = ?;

-- name: GetAgentAccountDefault :one
SELECT account_id FROM agent_account_defaults WHERE provider = ?;

-- name: SetAgentAccountDefault :exec
INSERT INTO agent_account_defaults (provider, account_id, set_at) VALUES (?, ?, ?)
ON CONFLICT (provider) DO UPDATE SET account_id = excluded.account_id, set_at = excluded.set_at;

-- name: GetAgentAccountDefaultSetAt :one
SELECT set_at FROM agent_account_defaults WHERE provider = ?;

-- name: BindSessionAgentAccount :exec
INSERT INTO session_agent_accounts (session_id, provider, account_id, bound_at)
VALUES (?, ?, ?, ?)
ON CONFLICT (session_id, provider, bound_at) DO UPDATE SET account_id = excluded.account_id;

-- name: GetSessionAgentAccount :one
SELECT account_id FROM session_agent_accounts
WHERE session_id = ? AND provider = ?
ORDER BY bound_at DESC
LIMIT 1;

-- name: GetSessionAgentAccountBinding :one
SELECT account_id, bound_at FROM session_agent_accounts
WHERE session_id = ? AND provider = ?
ORDER BY bound_at DESC
LIMIT 1;

-- Only a known source-time binding can prove that a turn used another account.
-- name: SessionAgentAccountChangedSince :one
SELECT EXISTS (
    SELECT 1 FROM sessions s
    JOIN session_agent_accounts source ON source.session_id = s.id
      AND source.provider = CASE s.harness WHEN 'claude-code' THEN 'claude' WHEN 'codex' THEN 'codex' ELSE '' END
    WHERE s.id = sqlc.arg(session_id)
      AND source.bound_at = (
          SELECT MAX(a.bound_at) FROM session_agent_accounts a
          WHERE a.session_id = s.id AND a.provider = source.provider
            AND a.bound_at <= sqlc.arg(requested_at)
      )
      AND source.account_id <> (
          SELECT a.account_id FROM session_agent_accounts a
          WHERE a.session_id = s.id AND a.provider = source.provider
          ORDER BY a.bound_at DESC LIMIT 1
      )
);

-- A completed model turn on any session currently bound to the same agent
-- account proves that the account's quota works again, but only if it began
-- after the refusal: a turn already running when the quota ran out proves nothing.
-- name: AccountTurnCompletedSince :one
SELECT EXISTS (
    SELECT 1 FROM sessions me
    JOIN conversation_turns t ON t.state = 'completed' AND t.completed_at > sqlc.arg(since)
      AND COALESCE(t.started_at, t.requested_at) > sqlc.arg(since)
    JOIN sessions o ON o.id = t.handled_by_session_id AND o.harness = me.harness
    WHERE me.id = sqlc.arg(session_id)
      AND (
          SELECT a.account_id FROM session_agent_accounts a
          WHERE a.session_id = o.id
            AND a.provider = CASE o.harness WHEN 'claude-code' THEN 'claude' WHEN 'codex' THEN 'codex' ELSE '' END
          ORDER BY a.bound_at DESC LIMIT 1
      ) = (
          SELECT a.account_id FROM session_agent_accounts a
          WHERE a.session_id = me.id
            AND a.provider = CASE me.harness WHEN 'claude-code' THEN 'claude' WHEN 'codex' THEN 'codex' ELSE '' END
          ORDER BY a.bound_at DESC LIMIT 1
      )
);

-- Each usage event counts for the account its session used when the event
-- happened; an event older than the session's first binding counts for that
-- first account. Days are UTC calendar days.
-- name: AgentAccountUsageSince :many
SELECT
    CAST(COALESCE(
        (SELECT a.account_id FROM session_agent_accounts a
         WHERE a.session_id = b.session_id
           AND a.provider = CASE b.harness WHEN 'claude-code' THEN 'claude' ELSE 'codex' END
           AND a.bound_at <= e.created_at
         ORDER BY a.bound_at DESC LIMIT 1),
        (SELECT a.account_id FROM session_agent_accounts a
         WHERE a.session_id = b.session_id
           AND a.provider = CASE b.harness WHEN 'claude-code' THEN 'claude' ELSE 'codex' END
         ORDER BY a.bound_at ASC LIMIT 1),
        'device-' || CASE b.harness WHEN 'claude-code' THEN 'claude' ELSE 'codex' END
    ) AS TEXT) AS account_id,
    CAST(substr(e.created_at, 1, 10) AS TEXT) AS day,
    e.model_id,
    CAST(COALESCE(SUM(e.input_tokens), 0) AS INTEGER) AS input_tokens,
    CAST(COALESCE(SUM(e.cached_input_tokens), 0) AS INTEGER) AS cached_input_tokens,
    CAST(COALESCE(SUM(e.output_tokens), 0) AS INTEGER) AS output_tokens,
    CAST(COALESCE(SUM(e.estimated_cost_nanos), 0) AS INTEGER) AS estimated_cost_nanos
FROM model_usage_events e
JOIN usage_bindings b ON b.id = e.binding_id
WHERE e.created_at >= sqlc.arg(since)
  AND b.harness IN ('claude-code', 'codex')
  AND (CAST(sqlc.arg(session_id) AS TEXT) = '' OR b.session_id = CAST(sqlc.arg(session_id) AS TEXT))
GROUP BY 1, 2, 3
ORDER BY 2, 1, 3;

-- name: DeletedSessionAccountUsageSince :many
SELECT account_id, day, model_id, input_tokens, cached_input_tokens, output_tokens, estimated_cost_nanos
FROM deleted_session_account_usage
WHERE day >= CAST(sqlc.arg(since_day) AS TEXT)
ORDER BY day, account_id, model_id;

-- name: AddDeletedSessionAccountUsage :exec
INSERT INTO deleted_session_account_usage (
    account_id, day, model_id, input_tokens, cached_input_tokens, output_tokens, estimated_cost_nanos
) VALUES (
    sqlc.arg(account_id), sqlc.arg(day), sqlc.arg(model_id), sqlc.arg(input_tokens),
    sqlc.arg(cached_input_tokens), sqlc.arg(output_tokens), sqlc.arg(estimated_cost_nanos)
)
ON CONFLICT (account_id, day, model_id) DO UPDATE SET
    input_tokens = input_tokens + excluded.input_tokens,
    cached_input_tokens = cached_input_tokens + excluded.cached_input_tokens,
    output_tokens = output_tokens + excluded.output_tokens,
    estimated_cost_nanos = estimated_cost_nanos + excluded.estimated_cost_nanos;

-- name: UpdateAgentAccountCodexDescriptor :execrows
UPDATE agent_accounts
SET email = ?, auth_method = ?, provider_account_id = ?, verified_at = ?
WHERE id = ? AND provider = 'codex';
