-- +goose Up
-- What one worker is for, written by an administrator: the last layer of its sessions' Codex instructions
-- (docs/worker-codex.md, section 4).
ALTER TABLE workers ADD COLUMN instructions text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE workers DROP COLUMN instructions;
