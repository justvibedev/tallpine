-- +goose Up
-- When the owner last picked the account new sessions of a provider start on.
-- A session spawned by another inherits that session's account only when the
-- account was chosen after this, so a switch of the default is never undone
-- by a session the switch has not moved yet. NULL: set before this column.
ALTER TABLE agent_account_defaults ADD COLUMN set_at TIMESTAMP;

-- +goose Down
ALTER TABLE agent_account_defaults DROP COLUMN set_at;
