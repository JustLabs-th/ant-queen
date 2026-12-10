package store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// The tables behind the worker link (docs/worker-link.md): workers, their enrollment tokens, who may
// drive them, and the metadata of each session.

var (
	// ErrBadEnrollment is a token that is unknown, expired or already used. The three look alike on purpose.
	ErrBadEnrollment = errors.New("enrollment token is not valid")
	// ErrBadWorker is an id and secret that do not name a live worker.
	ErrBadWorker = errors.New("worker credential is not valid")
)

// DefaultDriveLabelKey is the setting naming the worker label everyone may drive by default.
const DefaultDriveLabelKey = "default_drive_label"

const (
	// EnrollmentTTL is how long an enrollment token lasts unless the Owner chose otherwise.
	EnrollmentTTL = 24 * time.Hour
	// SecretGrace is how long the previous secret stays valid after a rotation.
	SecretGrace = 10 * time.Minute
)

// Worker is an enrolled edge machine. The secret is never part of it.
type Worker struct {
	ID         string     `json:"id"`
	Label      string     `json:"label"`
	AgentRole  *string    `json:"agent_role"`
	EnrolledBy *string    `json:"enrolled_by"`
	CreatedAt  time.Time  `json:"created_at"`
	LastSeenAt *time.Time `json:"last_seen_at"`
	LastAddr   string     `json:"last_seen_addr"`
	RevokedAt  *time.Time `json:"revoked_at"`
	// Instructions say what this worker is for: the last layer of its sessions' instructions (docs/worker-codex.md).
	Instructions string `json:"instructions"`
}

const workerColumns = `id, label, agent_role, enrolled_by, created_at, last_seen_at, last_seen_addr, revoked_at, instructions`

func scanWorker(row pgx.Row) (Worker, error) {
	var w Worker
	e := row.Scan(&w.ID, &w.Label, &w.AgentRole, &w.EnrolledBy, &w.CreatedAt, &w.LastSeenAt, &w.LastAddr, &w.RevokedAt, &w.Instructions)
	if errors.Is(e, pgx.ErrNoRows) {
		return w, ErrNotFound
	}
	return w, e
}

// newSecret returns 32 random bytes as hex.
func newSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ValidLabel says whether a label is a short word list: letters, digits, dot, dash and underscore.
func ValidLabel(label string) bool {
	if len(label) < 1 || len(label) > 64 {
		return false
	}
	for _, r := range label {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}

// CreateEnrollment makes a one-time token for a new worker under `label`. The token is returned once;
// only its hash is stored.
func (s *Store) CreateEnrollment(ctx context.Context, label string, agentRole *string, createdBy string, ttl time.Duration) (string, time.Time, error) {
	if !ValidLabel(label) {
		return "", time.Time{}, errors.New("invalid label")
	}
	if ttl <= 0 {
		ttl = EnrollmentTTL
	}
	token := "ew_" + newSecret()
	expires := time.Now().Add(ttl)
	// created_by is a person's row if there is one; an actor with no row (open admin, a service) leaves it empty.
	_, e := s.DB.Exec(ctx, `INSERT INTO worker_enrollments(token_hash, label, agent_role, created_by, expires_at)
 VALUES($1,$2,$3,(SELECT id FROM users WHERE id = $4),$5)`, Hash(token), label, agentRole, createdBy, expires)
	return token, expires, e
}

// Enroll spends an enrollment token and creates the worker. `secretHash` is Hash(secret), where the
// worker made the secret itself, so queen never sees it.
func (s *Store) Enroll(ctx context.Context, token, secretHash, addr string) (Worker, error) {
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return Worker{}, e
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var label string
	var agentRole, createdBy *string
	e = tx.QueryRow(ctx, `SELECT label, agent_role, created_by FROM worker_enrollments
 WHERE token_hash = $1 AND used_at IS NULL AND expires_at > now() FOR UPDATE`, Hash(token)).Scan(&label, &agentRole, &createdBy)
	if errors.Is(e, pgx.ErrNoRows) {
		return Worker{}, ErrBadEnrollment
	}
	if e != nil {
		return Worker{}, e
	}
	id := "wk_" + strings.ToLower(rand.Text())[:16]
	w, e := scanWorker(tx.QueryRow(ctx, `INSERT INTO workers(id, label, agent_role, secret_hash, enrolled_by, last_seen_at, last_seen_addr)
 VALUES($1,$2,$3,$4,$5,now(),$6) RETURNING `+workerColumns, id, label, agentRole, secretHash, createdBy, addr))
	if e != nil {
		return Worker{}, e
	}
	if _, e = tx.Exec(ctx, `UPDATE worker_enrollments SET used_at = now(), worker_id = $2 WHERE token_hash = $1`, Hash(token), id); e != nil {
		return Worker{}, e
	}
	return w, tx.Commit(ctx)
}

// AuthenticateWorker checks an id and secret. A revoked worker never passes. The previous secret passes
// until its grace period ends. It records when and from where the worker was last seen.
func (s *Store) AuthenticateWorker(ctx context.Context, id, secret, addr string) (Worker, error) {
	var current string
	var prev *string
	var prevUntil *time.Time
	w, e := scanWorkerWithSecrets(s.DB.QueryRow(ctx, `SELECT `+workerColumns+`, secret_hash, prev_secret_hash, prev_valid_until FROM workers WHERE id = $1`, id), &current, &prev, &prevUntil)
	if errors.Is(e, ErrNotFound) {
		return Worker{}, ErrBadWorker
	}
	if e != nil {
		return Worker{}, e
	}
	given := Hash(secret)
	ok := subtle.ConstantTimeCompare([]byte(given), []byte(current)) == 1
	if !ok && prev != nil && prevUntil != nil && time.Now().Before(*prevUntil) {
		ok = subtle.ConstantTimeCompare([]byte(given), []byte(*prev)) == 1
	}
	if !ok || w.RevokedAt != nil {
		return Worker{}, ErrBadWorker
	}
	_, _ = s.DB.Exec(ctx, `UPDATE workers SET last_seen_at = now(), last_seen_addr = $2 WHERE id = $1`, id, addr)
	return w, nil
}

func scanWorkerWithSecrets(row pgx.Row, current *string, prev **string, until **time.Time) (Worker, error) {
	var w Worker
	e := row.Scan(&w.ID, &w.Label, &w.AgentRole, &w.EnrolledBy, &w.CreatedAt, &w.LastSeenAt, &w.LastAddr, &w.RevokedAt, &w.Instructions, current, prev, until)
	if errors.Is(e, pgx.ErrNoRows) {
		return w, ErrNotFound
	}
	return w, e
}

// Worker returns one worker.
func (s *Store) Worker(ctx context.Context, id string) (Worker, error) {
	return scanWorker(s.DB.QueryRow(ctx, `SELECT `+workerColumns+` FROM workers WHERE id = $1`, id))
}

// Workers lists every worker, newest first.
func (s *Store) Workers(ctx context.Context) ([]Worker, error) {
	rows, e := s.DB.Query(ctx, `SELECT `+workerColumns+` FROM workers ORDER BY created_at DESC`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Worker{}
	for rows.Next() {
		w, e := scanWorker(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// SetWorkerInstructions replaces what worker `id` is for. Check them with ValidWorkerInstructions first.
func (s *Store) SetWorkerInstructions(ctx context.Context, id, instructions string) error {
	tag, e := s.DB.Exec(ctx, `UPDATE workers SET instructions = $2 WHERE id = $1`, id, instructions)
	if e != nil {
		return e
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeWorker ends a worker's right to connect. Revoking twice is not an error.
func (s *Store) RevokeWorker(ctx context.Context, id string) error {
	tag, e := s.DB.Exec(ctx, `UPDATE workers SET revoked_at = COALESCE(revoked_at, now()) WHERE id = $1`, id)
	if e != nil {
		return e
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// RotateWorkerSecret replaces a worker's secret with `newHash`; the old one works for SecretGrace more.
func (s *Store) RotateWorkerSecret(ctx context.Context, id, newHash string) error {
	tag, e := s.DB.Exec(ctx, `UPDATE workers SET prev_secret_hash = secret_hash, prev_valid_until = now() + $3::interval, secret_hash = $2
 WHERE id = $1 AND revoked_at IS NULL`, id, newHash, SecretGrace.String())
	if e != nil {
		return e
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- who may drive which worker ----

// Access is one grant to drive workers.
type Access struct {
	ID        int64     `json:"id"`
	Kind      string    `json:"kind"`
	Subject   string    `json:"subject"`
	Worker    *string   `json:"worker"`
	Label     *string   `json:"label"`
	Role      *string   `json:"role"`
	CreatedBy *string   `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

// Subject is who is asking to drive a worker: a person, the groups they belong to, or a service client.
type Subject struct {
	UserID string
	Groups []string
	Client string
}

// GrantAccess lets `kind`/`subject` drive a worker or a label. `role` is an optional user role to use there.
func (s *Store) GrantAccess(ctx context.Context, kind, subject string, worker, label, role *string, createdBy string) (Access, error) {
	if kind != "group" && kind != "user" && kind != "client" {
		return Access{}, errors.New("invalid kind")
	}
	if strings.TrimSpace(subject) == "" || (worker == nil) == (label == nil) {
		return Access{}, errors.New("name a subject and exactly one of worker or label")
	}
	if label != nil && !ValidLabel(*label) {
		return Access{}, errors.New("invalid label")
	}
	var a Access
	e := s.DB.QueryRow(ctx, `INSERT INTO worker_access(kind, subject, worker, label, role, created_by) VALUES($1,$2,$3,$4,$5,(SELECT id FROM users WHERE id = $6))
 ON CONFLICT (kind, subject, coalesce(worker, ''), coalesce(label, '')) DO UPDATE SET role = EXCLUDED.role
 RETURNING id, kind, subject, worker, label, role, created_by, created_at`, kind, subject, worker, label, role, createdBy).
		Scan(&a.ID, &a.Kind, &a.Subject, &a.Worker, &a.Label, &a.Role, &a.CreatedBy, &a.CreatedAt)
	return a, e
}

// RevokeAccess removes one grant.
func (s *Store) RevokeAccess(ctx context.Context, id int64) error {
	tag, e := s.DB.Exec(ctx, `DELETE FROM worker_access WHERE id = $1`, id)
	if e != nil {
		return e
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// AccessList lists every grant.
func (s *Store) AccessList(ctx context.Context) ([]Access, error) {
	rows, e := s.DB.Query(ctx, `SELECT id, kind, subject, worker, label, role, created_by, created_at FROM worker_access ORDER BY id`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Access{}
	for rows.Next() {
		var a Access
		if e = rows.Scan(&a.ID, &a.Kind, &a.Subject, &a.Worker, &a.Label, &a.Role, &a.CreatedBy, &a.CreatedAt); e != nil {
			return nil, e
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// DriveGrant is what lets someone drive a worker: whether they may, and the user role attached to the
// grant that allowed it (nil when the grant names none or the label is open to everyone).
type DriveGrant struct {
	Allowed bool
	Role    *string
}

// MayDrive says whether `who` may drive `w`. Default deny: only a grant to the person, one of their
// groups or their service client, for this worker or its label, or the open default label, allows it.
// When several grants allow it, one that names a role wins over one that does not, and a grant to the
// person over a group's.
func (s *Store) MayDrive(ctx context.Context, who Subject, w Worker) (DriveGrant, error) {
	if w.RevokedAt != nil {
		return DriveGrant{}, nil
	}
	groups := who.Groups
	if groups == nil {
		groups = []string{}
	}
	var role *string
	e := s.DB.QueryRow(ctx, `SELECT role FROM worker_access
 WHERE (worker = $1 OR label = $2)
   AND ((kind = 'user' AND subject = $3) OR (kind = 'group' AND subject = ANY($4)) OR (kind = 'client' AND subject = $5))
 ORDER BY (role IS NOT NULL) DESC, (kind = 'user') DESC, id LIMIT 1`, w.ID, w.Label, who.UserID, groups, who.Client).Scan(&role)
	if e == nil {
		return DriveGrant{Allowed: true, Role: role}, nil
	}
	if !errors.Is(e, pgx.ErrNoRows) {
		return DriveGrant{}, e
	}
	// The label an Owner opened to everyone.
	st, e := s.Settings(ctx)
	if e != nil {
		return DriveGrant{}, e
	}
	if st.DefaultDriveLabel != "" && st.DefaultDriveLabel == w.Label && (who.UserID != "" || who.Client != "") {
		return DriveGrant{Allowed: true}, nil
	}
	return DriveGrant{}, nil
}

// ---- sessions ----

// StartLinkSession records that a person opened a session on a worker.
func (s *Store) StartLinkSession(ctx context.Context, id, workerID, personID string) error {
	// A person with no row in users (a service client, an IdP user queen has not stored) is recorded in the
	// audit trail only.
	_, e := s.DB.Exec(ctx, `INSERT INTO link_sessions(id, worker_id, person_id) VALUES($1,$2,(SELECT id FROM users WHERE id = $3))`, id, workerID, personID)
	return e
}

// EndLinkSession records how a session ended and how many frames went each way.
func (s *Store) EndLinkSession(ctx context.Context, id, reason string, toWorker, toController int64) error {
	_, e := s.DB.Exec(ctx, `UPDATE link_sessions SET ended_at = COALESCE(ended_at, now()), end_reason = $2, frames_to_worker = $3, frames_to_controller = $4 WHERE id = $1`,
		id, reason, toWorker, toController)
	return e
}
