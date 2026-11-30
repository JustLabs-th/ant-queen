-- +goose Up
-- Edge machines that run an ant-worker, how they enrolled, who may drive them, and the sessions people
-- opened on them. See docs/worker-link.md.

-- A worker. Its secret is shown to nobody after enrollment; only a hash is kept. The previous secret
-- stays valid for ten minutes after a rotation so a worker can switch without dropping its link.
CREATE TABLE workers (
 id text PRIMARY KEY,
 label text NOT NULL,
 -- The agent role (docs/worker-roles.md); NULL means the built-in `locked`. No foreign key until roles exist.
 agent_role text,
 secret_hash text NOT NULL,
 prev_secret_hash text,
 prev_valid_until timestamptz,
 enrolled_by text REFERENCES users(id) ON DELETE SET NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 last_seen_at timestamptz,
 last_seen_addr text NOT NULL DEFAULT '',
 revoked_at timestamptz
);
CREATE INDEX workers_label_idx ON workers(label);

-- One-time tokens that turn into a worker. Only the hash of the token is kept.
CREATE TABLE worker_enrollments (
 token_hash text PRIMARY KEY,
 label text NOT NULL,
 agent_role text,
 created_by text REFERENCES users(id) ON DELETE SET NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL,
 used_at timestamptz,
 worker_id text REFERENCES workers(id) ON DELETE SET NULL
);

-- Who may drive which worker. Default deny. A grant names one worker or every worker under a label, and
-- may carry a user role to use on them instead of the person's general ones.
CREATE TABLE worker_access (
 id bigserial PRIMARY KEY,
 kind text NOT NULL CHECK (kind IN ('group', 'user', 'client')),
 subject text NOT NULL,
 worker text REFERENCES workers(id) ON DELETE CASCADE,
 label text,
 role text,
 created_by text REFERENCES users(id) ON DELETE SET NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 CHECK ((worker IS NULL) <> (label IS NULL))
);
CREATE UNIQUE INDEX worker_access_unique ON worker_access(kind, subject, coalesce(worker, ''), coalesce(label, ''));

-- Metadata of each session; the content stays on the edge machine and in the model capture.
CREATE TABLE link_sessions (
 id text PRIMARY KEY,
 worker_id text NOT NULL REFERENCES workers(id) ON DELETE CASCADE,
 person_id text REFERENCES users(id) ON DELETE SET NULL,
 started_at timestamptz NOT NULL DEFAULT now(),
 ended_at timestamptz,
 end_reason text NOT NULL DEFAULT '',
 frames_to_worker bigint NOT NULL DEFAULT 0,
 frames_to_controller bigint NOT NULL DEFAULT 0
);
CREATE INDEX link_sessions_worker_idx ON link_sessions(worker_id, started_at DESC);
-- +goose Down
DROP TABLE link_sessions, worker_access, worker_enrollments, workers;
