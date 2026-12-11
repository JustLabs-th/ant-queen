-- +goose Up
-- Work queen sends to a worker by itself, as the job's owner, on a schedule or when a webhook is called, and each
-- run of it (docs/worker-jobs.md). The rules a row must follow are store.NormalizeJob; the checks here only keep
-- the database from holding what no code would write.
CREATE TABLE jobs (
 id text PRIMARY KEY,
 name text NOT NULL,
 description text NOT NULL DEFAULT '',
 worker_id text NOT NULL REFERENCES workers(id) ON DELETE CASCADE,
 owner_user_id text NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 trigger text NOT NULL CHECK (trigger IN ('schedule', 'webhook')),
 schedule text NOT NULL DEFAULT '',
 time_zone text NOT NULL DEFAULT '',
 -- The webhook's secret, sealed with the gateway's key (queen must read it to check a signature); NULL for a
 -- scheduled job and for a webhook job until its owner makes one.
 webhook_secret_seal bytea,
 prompt text NOT NULL,
 folder text NOT NULL DEFAULT '',
 model text NOT NULL DEFAULT '',
 time_limit_seconds integer NOT NULL CHECK (time_limit_seconds BETWEEN 60 AND 7200),
 notify text NOT NULL CHECK (notify IN ('never', 'failure', 'always')),
 enabled boolean NOT NULL DEFAULT true,
 next_run_at timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX jobs_owner_idx ON jobs(owner_user_id);
CREATE INDEX jobs_due_idx ON jobs(next_run_at) WHERE enabled AND trigger = 'schedule';

CREATE TABLE job_runs (
 id text PRIMARY KEY,
 job_id text NOT NULL REFERENCES jobs(id) ON DELETE CASCADE,
 trigger text NOT NULL CHECK (trigger IN ('schedule', 'webhook', 'manual')),
 status text NOT NULL CHECK (status IN ('running', 'completed', 'failed', 'interrupted', 'timed_out', 'skipped', 'worker_offline', 'refused')),
 started_at timestamptz NOT NULL DEFAULT now(),
 ended_at timestamptz,
 answer text NOT NULL DEFAULT '',
 error text NOT NULL DEFAULT '',
 thread_id text NOT NULL DEFAULT '',
 delivery_id text NOT NULL DEFAULT ''
);
CREATE INDEX job_runs_job_idx ON job_runs(job_id, started_at DESC);
-- One run at a time per job (docs/worker-jobs.md, decision 5).
CREATE UNIQUE INDEX job_runs_one_running_idx ON job_runs(job_id) WHERE status = 'running';

-- +goose Down
DROP TABLE job_runs;
DROP TABLE jobs;
