package store

import (
	"context"
	"errors"
	"time"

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
