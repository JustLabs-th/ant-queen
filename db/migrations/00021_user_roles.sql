-- +goose Up
-- User roles: what a person may make an agent do (docs/worker-roles.md). A role is a named document of
-- permissions. Roles reach people three ways: a group an IdP sends maps to roles (kind 'group'), an
-- administrator assigns roles to one person (kind 'user'), or the default for their class applies.

CREATE TABLE user_roles (
 name text PRIMARY KEY,
 description text NOT NULL DEFAULT '',
 builtin boolean NOT NULL DEFAULT false,
 spec jsonb NOT NULL DEFAULT '{}',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE role_bindings (
 id bigserial PRIMARY KEY,
 kind text NOT NULL CHECK (kind IN ('group','user')),
 subject text NOT NULL,
 role text NOT NULL REFERENCES user_roles(name) ON DELETE CASCADE,
 created_by text,
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE (kind, subject, role)
);
CREATE INDEX role_bindings_subject ON role_bindings(kind, subject);

-- Ready-made roles. They cannot be edited or removed; copy one to change it. `reader` is what a person gets
-- when nothing else has been chosen.
INSERT INTO user_roles(name, description, builtin, spec) VALUES
('reader', 'Reads and searches. No shell, no writes, no network.', true,
 '{"tools":{"allow":["read_file","glob","grep","ask_user","todo_write","skill"],"deny":["shell","write_file","edit_file","multi_edit","notebook_edit","docx_edit","xlsx_edit","create_skill"]},"mode":{"default":"plan","max":"plan"},"limits":{"max_steps":30}}'),
('analyst', 'Reads, searches the web and edits documents and spreadsheets. No shell.', true,
 '{"tools":{"allow":["read_file","glob","grep","web_search","web_fetch","ask_user","todo_write","skill","write_file","docx_edit","xlsx_edit"],"deny":["shell","create_skill"]},"mode":{"default":"default","max":"accept-edits"},"limits":{"max_steps":50}}'),
('developer', 'Everything a developer needs, with secrets files protected.', true,
 '{"tools":{"allow":["*"],"deny":["create_skill"]},"rules":{"deny":["read(**/.env)","write(**/.env)"]},"mode":{"default":"default","max":"accept-edits"},"limits":{"max_steps":100}}'),
('deployer', 'Like developer, but every command asks first.', true,
 '{"tools":{"allow":["*"],"deny":["create_skill"]},"rules":{"deny":["read(**/.env)","write(**/.env)"]},"approval":{"always_ask":["shell"]},"mode":{"default":"default","max":"default"},"limits":{"max_steps":50},"instructions":"Confirm before changing anything in production."}');

-- +goose Down
DROP TABLE role_bindings;
DROP TABLE user_roles;
