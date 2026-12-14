package store

import (
	"context"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// The SQL of worker jobs; their rules are in jobs.go.

const jobColumns = `id, name, description, worker_id, owner_user_id, trigger, schedule, time_zone, prompt, folder, model,
 time_limit_seconds, notify, enabled, next_run_at, created_at`

func scanJob(row pgx.Row) (Job, error) {
	var j Job
	var seconds int
	e := row.Scan(&j.ID, &j.Name, &j.Description, &j.WorkerID, &j.OwnerID, &j.Trigger, &j.Schedule, &j.TimeZone, &j.Prompt,
		&j.Folder, &j.Model, &seconds, &j.Notify, &j.Enabled, &j.NextRunAt, &j.CreatedAt)
	if errors.Is(e, pgx.ErrNoRows) {
		return j, ErrNotFound
	}
	j.TimeLimit = time.Duration(seconds) * time.Second
	return j, e
}

// nextRunAt is when an enabled scheduled job runs next after `now`; nil for one that runs on no schedule now.
func nextRunAt(j Job, now time.Time) (*time.Time, error) {
	if !j.Enabled || j.Trigger != JobOnSchedule {
		return nil, nil
	}
	next, err := NextJobRun(j.Schedule, j.TimeZone, now)
	if err != nil {
		return nil, err
	}
	return &next, nil
}

// CreateJob stores a new job after NormalizeJob, enabled, with its first run after `now`.
func (s *Store) CreateJob(ctx context.Context, j Job, now time.Time) (Job, error) {
	j.Enabled = true
	j, err := NormalizeJob(j)
	if err != nil {
		return Job{}, err
	}
	next, err := nextRunAt(j, now)
	if err != nil {
		return Job{}, err
	}
	return scanJob(s.DB.QueryRow(ctx, `INSERT INTO jobs(id, name, description, worker_id, owner_user_id, trigger, schedule,
 time_zone, prompt, folder, model, time_limit_seconds, notify, enabled, next_run_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15) RETURNING `+jobColumns,
		"job_"+ID(), j.Name, j.Description, j.WorkerID, j.OwnerID, j.Trigger, j.Schedule, j.TimeZone, j.Prompt, j.Folder,
		j.Model, int(j.TimeLimit/time.Second), j.Notify, j.Enabled, next))
}

// Job returns one job.
func (s *Store) Job(ctx context.Context, id string) (Job, error) {
	return scanJob(s.DB.QueryRow(ctx, `SELECT `+jobColumns+` FROM jobs WHERE id = $1`, id))
}

// Jobs lists the jobs `ownerID` owns, newest first; every job when ownerID is empty (for Admins).
func (s *Store) Jobs(ctx context.Context, ownerID string) ([]Job, error) {
	rows, e := s.DB.Query(ctx, `SELECT `+jobColumns+` FROM jobs WHERE $1 = '' OR owner_user_id = $1 ORDER BY created_at DESC`, ownerID)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		j, e := scanJob(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// UpdateJob applies an owner's edit (EditJob) and schedules the job's next run from `now`. A run already going
// keeps the job as it was when it started.
func (s *Store) UpdateJob(ctx context.Context, id string, edit JobEdit, now time.Time) (Job, error) {
	current, err := s.Job(ctx, id)
	if err != nil {
		return Job{}, err
	}
	j, err := EditJob(current, edit)
	if err != nil {
		return Job{}, err
	}
	next, err := nextRunAt(j, now)
	if err != nil {
		return Job{}, err
	}
	return scanJob(s.DB.QueryRow(ctx, `UPDATE jobs SET name=$2, description=$3, schedule=$4, time_zone=$5, prompt=$6, folder=$7,
 model=$8, time_limit_seconds=$9, notify=$10, next_run_at=$11, updated_at=now() WHERE id=$1 RETURNING `+jobColumns,
		id, j.Name, j.Description, j.Schedule, j.TimeZone, j.Prompt, j.Folder, j.Model, int(j.TimeLimit/time.Second), j.Notify, next))
}

// SetJobEnabled pauses or resumes a job; resuming schedules its next run after `now`, so missed runs are not made up.
func (s *Store) SetJobEnabled(ctx context.Context, id string, enabled bool, now time.Time) (Job, error) {
	j, err := s.Job(ctx, id)
	if err != nil {
		return Job{}, err
	}
	j.Enabled = enabled
	next, err := nextRunAt(j, now)
	if err != nil {
		return Job{}, err
	}
	return scanJob(s.DB.QueryRow(ctx, `UPDATE jobs SET enabled = $2, next_run_at = $3, updated_at = now() WHERE id = $1
 RETURNING `+jobColumns, id, enabled, next))
}

// jobWebhookScope binds a job's sealed webhook secret to that job, so a sealed secret copied to another row does not open.
func jobWebhookScope(id string) string { return "job-webhook:" + id }

// NewJobWebhookSecret gives webhook job `id` a new secret and returns it; it is shown once, and the old one stops
// working at once. ErrNotFound for a job that is not a webhook job.
func (s *Store) NewJobWebhookSecret(ctx context.Context, id string) (string, error) {
	if s.Cipher == nil {
		return "", errors.New("no encryption key")
	}
	secret := "whs_" + newSecret()
	sealed, e := s.Cipher.Seal([]byte(secret), jobWebhookScope(id))
	if e != nil {
		return "", e
	}
	tag, e := s.DB.Exec(ctx, `UPDATE jobs SET webhook_secret_seal = $2, updated_at = now() WHERE id = $1 AND trigger = 'webhook'`, id, sealed)
	if e != nil {
		return "", e
	}
	if tag.RowsAffected() == 0 {
		return "", ErrNotFound
	}
	return secret, nil
}

// JobWebhookSecret is webhook job `id`'s secret, to check a call's signature; ErrNotFound when it has none.
func (s *Store) JobWebhookSecret(ctx context.Context, id string) ([]byte, error) {
	var sealed []byte
	e := s.DB.QueryRow(ctx, `SELECT webhook_secret_seal FROM jobs WHERE id = $1 AND trigger = 'webhook'`, id).Scan(&sealed)
	if errors.Is(e, pgx.ErrNoRows) || e == nil && sealed == nil {
		return nil, ErrNotFound
	}
	if e != nil {
		return nil, e
	}
	if s.Cipher == nil {
		return nil, errors.New("no encryption key")
	}
	return s.Cipher.Open(sealed, jobWebhookScope(id))
}

// DeleteJob removes a job and its runs.
func (s *Store) DeleteJob(ctx context.Context, id string) error {
	tag, e := s.DB.Exec(ctx, `DELETE FROM jobs WHERE id = $1`, id)
	if e != nil {
		return e
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DueJob is a scheduled job whose time has come, with the time it was due.
type DueJob struct {
	Job
	Due time.Time
}

// ClaimDueJobs takes the enabled scheduled jobs due at `now` and moves each one's next run past `now`, in one
// transaction with the rows locked, so two gateways never take the same run. Runs missed in between are not
// made up: the next one is the first after `now`.
func (s *Store) ClaimDueJobs(ctx context.Context, now time.Time) ([]DueJob, error) {
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return nil, e
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, e := tx.Query(ctx, `SELECT `+jobColumns+` FROM jobs WHERE enabled AND trigger = 'schedule' AND next_run_at <= $1
 ORDER BY next_run_at FOR UPDATE SKIP LOCKED`, now)
	if e != nil {
		return nil, e
	}
	var due []DueJob
	for rows.Next() {
		j, e := scanJob(rows)
		if e != nil {
			rows.Close()
			return nil, e
		}
		due = append(due, DueJob{Job: j, Due: *j.NextRunAt})
	}
	rows.Close()
	if e := rows.Err(); e != nil {
		return nil, e
	}
	for i, d := range due {
		next, e := nextRunAt(d.Job, now)
		if e != nil {
			return nil, e
		}
		if _, e := tx.Exec(ctx, `UPDATE jobs SET next_run_at = $2 WHERE id = $1`, d.ID, next); e != nil {
			return nil, e
		}
		due[i].NextRunAt = next
	}
	return due, tx.Commit(ctx)
}

// JobRun is one run of a job.
type JobRun struct {
	ID        string     `json:"id"`
	JobID     string     `json:"job_id"`
	Trigger   string     `json:"trigger"`
	Status    string     `json:"status"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at"`
	Answer    string     `json:"answer"`
	Error     string     `json:"error"`
	ThreadID  string     `json:"thread_id"`
}

// JobRunRunning is the status of a run in progress; a job has at most one.
const JobRunRunning = "running"

// maxJobRunText is how much of a run's final answer, or of its error, is kept (docs/worker-jobs.md, decision 10).
const maxJobRunText = 64 << 10

const jobRunColumns = `id, job_id, trigger, status, started_at, ended_at, answer, error, thread_id`

func scanJobRun(row pgx.Row) (JobRun, error) {
	var r JobRun
	e := row.Scan(&r.ID, &r.JobID, &r.Trigger, &r.Status, &r.StartedAt, &r.EndedAt, &r.Answer, &r.Error, &r.ThreadID)
	if errors.Is(e, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, e
}

// StartJobRun records a run of `jobID` as running, or, when one is already running, a `skipped` run that has ended
// (docs/worker-jobs.md, decision 5). started says which.
// `delivery` is the id a webhook caller gave its call, kept to find the call again; empty otherwise.
func (s *Store) StartJobRun(ctx context.Context, jobID, trigger, delivery string) (run JobRun, started bool, err error) {
	run, err = scanJobRun(s.DB.QueryRow(ctx, `INSERT INTO job_runs(id, job_id, trigger, status, delivery_id) VALUES($1,$2,$3,'running',$4)
 ON CONFLICT (job_id) WHERE status = 'running' DO NOTHING RETURNING `+jobRunColumns, "run_"+ID(), jobID, trigger, delivery))
	if !errors.Is(err, ErrNotFound) {
		return run, err == nil, err
	}
	run, err = scanJobRun(s.DB.QueryRow(ctx, `INSERT INTO job_runs(id, job_id, trigger, status, delivery_id, ended_at, error)
 VALUES($1,$2,$3,'skipped',$4,now(),'The previous run had not ended.') RETURNING `+jobRunColumns, "run_"+ID(), jobID, trigger, delivery))
	return run, false, err
}

// FinishJobRun ends a running run with its status, final answer, error and thread; long texts are cut.
func (s *Store) FinishJobRun(ctx context.Context, id, status, answer, errText, threadID string) (JobRun, error) {
	return scanJobRun(s.DB.QueryRow(ctx, `UPDATE job_runs SET status=$2, answer=$3, error=$4, thread_id=$5, ended_at=now()
 WHERE id=$1 AND status='running' RETURNING `+jobRunColumns, id, status, cut(answer, maxJobRunText), cut(errText, maxJobRunText), threadID))
}

// JobRuns lists a job's latest runs, newest first.
func (s *Store) JobRuns(ctx context.Context, jobID string, limit int) ([]JobRun, error) {
	rows, e := s.DB.Query(ctx, `SELECT `+jobRunColumns+` FROM job_runs WHERE job_id=$1 ORDER BY started_at DESC LIMIT $2`, jobID, limit)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []JobRun{}
	for rows.Next() {
		r, e := scanJobRun(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// InterruptJobRuns ends the runs a previous gateway left running: a restart ends every worker session, so none of
// them is still going. Called once at start.
func (s *Store) InterruptJobRuns(ctx context.Context) (int64, error) {
	tag, e := s.DB.Exec(ctx, `UPDATE job_runs SET status='interrupted', ended_at=now(), error='Ant Queen restarted during the run.'
 WHERE status='running'`)
	return tag.RowsAffected(), e
}

// cut keeps at most `limit` bytes of `text`, on a character boundary.
func cut(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}
