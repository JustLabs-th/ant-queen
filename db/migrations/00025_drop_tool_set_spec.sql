-- +goose Up
-- A tool set only marks that a role gives tools; what Codex may do is the role's Drones policy
-- (docs/codex-policy.md, Step 6). Its document of tools, rules, modes and limits decided nothing any more, and
-- the ready-made tool sets and roles described that document, so their descriptions say what holds now.
ALTER TABLE tool_sets DROP COLUMN spec;
UPDATE tool_sets SET description = 'Gives tools. What Codex may do is the Drones policy of the role that uses it.'
 WHERE builtin AND name IN ('reader', 'analyst', 'developer', 'deployer');
UPDATE roles SET description = 'Gives tools. What Codex may do is this role''s Drones policy.'
 WHERE builtin AND name IN ('reader', 'analyst', 'developer', 'deployer');

-- +goose Down
ALTER TABLE tool_sets ADD COLUMN spec jsonb NOT NULL DEFAULT '{}';
UPDATE tool_sets t SET description = d.description FROM (VALUES
 ('reader', 'Reads and searches. No shell, no writes, no network.'),
 ('analyst', 'Reads, searches the web and edits documents and spreadsheets. No shell.'),
 ('developer', 'Everything a developer needs, with secrets files protected.'),
 ('deployer', 'Like developer, but every command asks first.')) AS d(name, description)
 WHERE t.builtin AND t.name = d.name;
UPDATE roles r SET description = t.description FROM tool_sets t WHERE r.builtin AND r.name = t.name;
