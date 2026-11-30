-- +goose Up
-- One Role for tools, models and the console (docs/worker-roles.md).
--   tool set : what an agent may do on a person's behalf
--   policy   : which models, and how much (the existing policies table)
--   role     : one tool set + any number of policies + access to queen's own console
--   binding  : an identity-provider group, or one person, has a role
-- It replaces the lists of groups kept as settings (owner_groups, admin_groups, payload_groups) and the groups
-- a policy named for itself (policies.groups): both are turned into roles and bindings below.

CREATE TABLE tool_sets (
 name text PRIMARY KEY,
 description text NOT NULL DEFAULT '',
 builtin boolean NOT NULL DEFAULT false,
 spec jsonb NOT NULL DEFAULT '{}',
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE roles (
 name text PRIMARY KEY,
 description text NOT NULL DEFAULT '',
 builtin boolean NOT NULL DEFAULT false,
 tool_set text REFERENCES tool_sets(name) ON DELETE RESTRICT,
 policies text[] NOT NULL DEFAULT '{}',
 console text NOT NULL DEFAULT 'none' CHECK (console IN ('none','viewer','admin','owner')),
 read_conversations boolean NOT NULL DEFAULT false,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE role_bindings (
 id bigserial PRIMARY KEY,
 kind text NOT NULL CHECK (kind IN ('group','user')),
 subject text NOT NULL,
 role text NOT NULL REFERENCES roles(name) ON DELETE CASCADE,
 created_by text,
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE (kind, subject, role)
);
CREATE INDEX role_bindings_subject ON role_bindings(kind, subject);

-- Ready-made tool sets. They cannot be edited or removed; copy one to change it.
INSERT INTO tool_sets(name, description, builtin, spec) VALUES
('reader', 'Reads and searches. No shell, no writes, no network.', true,
 '{"tools":{"allow":["read_file","glob","grep","ask_user","todo_write","skill"],"deny":["shell","write_file","edit_file","multi_edit","notebook_edit","docx_edit","xlsx_edit","create_skill"]},"mode":{"default":"plan","max":"plan"},"limits":{"max_steps":30}}'),
('analyst', 'Reads, searches the web and edits documents and spreadsheets. No shell.', true,
 '{"tools":{"allow":["read_file","glob","grep","web_search","web_fetch","ask_user","todo_write","skill","write_file","docx_edit","xlsx_edit"],"deny":["shell","create_skill"]},"mode":{"default":"default","max":"accept-edits"},"limits":{"max_steps":50}}'),
('developer', 'Everything a developer needs, with secrets files protected.', true,
 '{"tools":{"allow":["*"],"deny":["create_skill"]},"rules":{"deny":["read(**/.env)","write(**/.env)"]},"mode":{"default":"default","max":"accept-edits"},"limits":{"max_steps":100}}'),
('deployer', 'Like developer, but every command asks first.', true,
 '{"tools":{"allow":["*"],"deny":["create_skill"]},"rules":{"deny":["read(**/.env)","write(**/.env)"]},"approval":{"always_ask":["shell"]},"mode":{"default":"default","max":"default"},"limits":{"max_steps":50},"instructions":"Confirm before changing anything in production."}');

-- Ready-made roles, one per tool set. They give tools and no models and no console, so a policy is added by
-- copying one under another name.
INSERT INTO roles(name, description, builtin, tool_set) SELECT name, description, true, name FROM tool_sets;

-- A person can be known to queen and have no console access at all (someone who only uses tools).
ALTER TABLE users DROP CONSTRAINT users_role_check;
ALTER TABLE users ADD CONSTRAINT users_role_check CHECK (role IN ('owner','admin','viewer','none'));
ALTER TABLE users DROP CONSTRAINT users_granted_role_check;
ALTER TABLE users ADD CONSTRAINT users_granted_role_check CHECK (granted_role IN ('owner','admin','viewer','none'));

-- Lists an Owner kept as settings become one role each, bound to the same groups.
INSERT INTO roles(name, description, console, read_conversations)
SELECT r.name, r.description, r.console, r.rc FROM (VALUES
 ('owner_groups',   'queen-owner',   'Owner of queen (from the old Roles from SSO list)',   'owner',  true),
 ('admin_groups',   'queen-admin',   'Admin of queen (from the old Roles from SSO list)',   'admin',  true),
 ('payload_groups', 'queen-auditor', 'May read conversations (from the old Roles from SSO list)', 'viewer', true)
) AS r(key, name, description, console, rc)
WHERE EXISTS (SELECT 1 FROM settings s WHERE s.key = r.key AND jsonb_typeof(s.value) = 'array' AND jsonb_array_length(s.value) > 0);

INSERT INTO role_bindings(kind, subject, role)
SELECT DISTINCT 'group', ltrim(g, '/'), m.name
FROM (VALUES ('owner_groups','queen-owner'), ('admin_groups','queen-admin'), ('payload_groups','queen-auditor')) AS m(key, name)
JOIN settings s ON s.key = m.key AND jsonb_typeof(s.value) = 'array'
CROSS JOIN LATERAL jsonb_array_elements_text(s.value) AS g
WHERE ltrim(g, '/') <> '' AND EXISTS (SELECT 1 FROM roles r WHERE r.name = m.name);

DELETE FROM settings WHERE key IN ('owner_groups', 'admin_groups', 'payload_groups', 'tool_groups');

-- Each policy that applied to a group becomes a role that gives the policy to that group, with the reader tool
-- set so the people who could sign in before still can. (A policy named for a built-in role gets "-access".)
INSERT INTO roles(name, description, tool_set, policies)
SELECT CASE WHEN p.name IN ('reader','analyst','developer','deployer') THEN p.name || '-access' ELSE p.name END,
       'Models and limits of the policy ' || p.name || ' (from the old policy groups)', 'reader', ARRAY[p.name]
FROM policies p WHERE p.name NOT LIKE 'client:%'
ON CONFLICT (name) DO NOTHING;

INSERT INTO role_bindings(kind, subject, role)
SELECT DISTINCT 'group', ltrim(g, '/'),
       CASE WHEN p.name IN ('reader','analyst','developer','deployer') THEN p.name || '-access' ELSE p.name END
FROM policies p
CROSS JOIN LATERAL unnest(CASE WHEN cardinality(p.groups) > 0 THEN p.groups ELSE ARRAY[p.name] END) AS g
WHERE p.name NOT LIKE 'client:%' AND ltrim(g, '/') <> ''
ON CONFLICT DO NOTHING;

ALTER TABLE policies DROP COLUMN groups;

-- +goose Down
ALTER TABLE policies ADD COLUMN groups text[] NOT NULL DEFAULT '{}';
UPDATE users SET role = 'viewer' WHERE role = 'none';
UPDATE users SET granted_role = 'viewer' WHERE granted_role = 'none';
ALTER TABLE users DROP CONSTRAINT users_granted_role_check;
ALTER TABLE users ADD CONSTRAINT users_granted_role_check CHECK (granted_role IN ('owner','admin','viewer'));
ALTER TABLE users DROP CONSTRAINT users_role_check;
ALTER TABLE users ADD CONSTRAINT users_role_check CHECK (role IN ('owner','admin','viewer'));
DROP TABLE role_bindings;
DROP TABLE roles;
DROP TABLE tool_sets;
