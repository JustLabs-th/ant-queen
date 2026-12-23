package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrBudget = errors.New("budget exceeded")
var ErrNotFound = errors.New("not found")
var ErrInUse = errors.New("in use")

// Sealer encrypts and decrypts what the store keeps secret: provider keys, connector tokens, captured payloads.
// A value is sealed for a scope and opens only for the same scope, so one sealed for a purpose cannot be
// replayed for another. The store owns this interface; capture.Cipher is what the gateway gives it.
type Sealer interface {
	Seal(plaintext []byte, scope string) ([]byte, error)
	Open(sealed []byte, scope string) ([]byte, error)
}

type Store struct {
	DB     *pgxpool.Pool
	Cipher Sealer
	// settings caches the Admin UI settings (see Settings).
	settings settingsCache
}

func New(ctx context.Context, dsn string, c Sealer) (*Store, error) {
	db, e := pgxpool.New(ctx, dsn)
	if e != nil {
		return nil, e
	}
	if e = db.Ping(ctx); e != nil {
		db.Close()
		return nil, e
	}
	return &Store{DB: db, Cipher: c}, nil
}
func ID() string           { return rand.Text() }
func Hash(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

type Key struct {
	PolicyName string `json:"policy_name,omitempty"`
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Prefix      string   `json:"prefix"`
	Owner       *string  `json:"owner_user_id"`
	Models      []string `json:"allowed_models"`
	RPM         int      `json:"rpm"`
	Concurrency int      `json:"concurrency"`
	Budget      int64    `json:"monthly_budget_microusd"`
	// Connectors this key may call through /v1/mcp (from the policy for SSO identities).
	Connectors []string   `json:"allowed_connectors"`
	RevokedAt  *time.Time `json:"revoked_at"`
	CreatedAt  time.Time  `json:"created_at"`
	// Worker is the worker a call comes through when it was made for a person in one of their worker sessions. It
	// is not stored with the key; the request log records it (Request.By).
	Worker string `json:"-"`
}

const keyColumns = `id,name,prefix,owner_user_id,allowed_models,rpm,concurrency,monthly_budget_microusd,allowed_connectors,revoked_at,created_at,COALESCE(policy_name,'')`

func scanKey(row pgx.Row) (Key, error) {
	var k Key
	e := row.Scan(&k.ID, &k.Name, &k.Prefix, &k.Owner, &k.Models, &k.RPM, &k.Concurrency, &k.Budget, &k.Connectors, &k.RevokedAt, &k.CreatedAt, &k.PolicyName)
	return k, e
}
func (s *Store) FindKey(ctx context.Context, token string) (Key, error) {
	return scanKey(s.DB.QueryRow(ctx, `SELECT `+keyColumns+` FROM api_keys WHERE token_hash=$1 AND revoked_at IS NULL`, Hash(token)))
}
// KeyByID returns a key as it is now: ErrRevoked once revoked, ErrNotFound when there is none.
func (s *Store) KeyByID(ctx context.Context, id string) (Key, error) {
	k, e := scanKey(s.DB.QueryRow(ctx, `SELECT `+keyColumns+` FROM api_keys WHERE id=$1`, id))
	if errors.Is(e, pgx.ErrNoRows) {
		return Key{}, ErrNotFound
	}
	if e != nil {
		return Key{}, e
	}
	if k.RevokedAt != nil {
		return Key{}, ErrRevoked
	}
	return k, nil
}
func (s *Store) CreateKey(ctx context.Context, k Key) (Key, string, error) {
	token := "gw_" + ID() + ID()
	k.ID = ID()
	k.Prefix = token[:12]
	if k.PolicyName != "" {
		// Serialize creation with policy updates, including changes to the budget.
		key, err := scanKey(s.DB.QueryRow(ctx, `INSERT INTO api_keys(id,name,prefix,token_hash,owner_user_id,policy_name,allowed_models,rpm,concurrency,monthly_budget_microusd,allowed_connectors)
SELECT $1,$2,$3,$4,$5,name,allowed_models,rpm,concurrency,monthly_budget_microusd,allowed_connectors
FROM policies WHERE name=$6 FOR SHARE RETURNING `+keyColumns, k.ID, k.Name, k.Prefix, Hash(token), k.Owner, k.PolicyName))
		if errors.Is(err, pgx.ErrNoRows) {
			return Key{}, "", ErrNoPolicy
		}
		if err != nil {
			return Key{}, "", err
		}
		return key, token, nil
	}
	e := s.DB.QueryRow(ctx, `INSERT INTO api_keys(id,name,prefix,token_hash,owner_user_id,allowed_models,rpm,concurrency,monthly_budget_microusd) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING created_at`, k.ID, k.Name, k.Prefix, Hash(token), k.Owner, k.Models, k.RPM, k.Concurrency, k.Budget).Scan(&k.CreatedAt)
	return k, token, e
}
// Keys lists the keys a person can see. Keys removed from the list are left out unless includeRemoved is set, which
// the request filters use so old requests can still be found by their key.
func (s *Store) Keys(ctx context.Context, includeRemoved bool) ([]Key, error) {
	rows, e := s.DB.Query(ctx, `SELECT `+keyColumns+` FROM api_keys WHERE $1 OR removed_at IS NULL ORDER BY created_at DESC`, includeRemoved)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Key{}
	for rows.Next() {
		k, e := scanKey(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, k)
	}
	return out, rows.Err()
}
func (s *Store) Revoke(ctx context.Context, id string) error {
	tag, e := s.DB.Exec(ctx, `UPDATE api_keys SET revoked_at=now(),policy_name=NULL WHERE id=$1 AND revoked_at IS NULL`, id)
	if e == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return e
}
// RemoveKey takes a revoked key off the list. A key still in use is refused: revoke it first.
func (s *Store) RemoveKey(ctx context.Context, id string) error {
	tag, e := s.DB.Exec(ctx, `UPDATE api_keys SET removed_at=now() WHERE id=$1 AND revoked_at IS NOT NULL AND removed_at IS NULL`, id)
	if e != nil {
		return e
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	var active bool
	if e = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM api_keys WHERE id=$1 AND revoked_at IS NULL)`, id).Scan(&active); e != nil {
		return e
	}
	if active {
		return ErrInUse
	}
	return ErrNotFound
}
func (s *Store) Rotate(ctx context.Context, id string) (string, error) {
	token := "gw_" + ID() + ID()
	tag, e := s.DB.Exec(ctx, `UPDATE api_keys SET token_hash=$2,prefix=$3 WHERE id=$1 AND revoked_at IS NULL`, id, Hash(token), token[:12])
	if e == nil && tag.RowsAffected() == 0 {
		return "", ErrNotFound
	}
	return token, e
}

type Request struct {
	Operation     string     `json:"operation"`
	FirstOutputAt *time.Time `json:"first_output_at"`
	ID            string     `json:"id"`
	KeyID         *string    `json:"key_id"`
	Owner         *string    `json:"owner_user_id"`
	Model         string     `json:"model"`
	Provider      string     `json:"provider"`
	Stream        bool       `json:"stream"`
	State         string     `json:"state"`
	Status        int        `json:"http_status"`
	Input         int64      `json:"input_tokens"`
	Output        int64      `json:"output_tokens"`
	Cost          int64      `json:"cost_microusd"`
	UsageStatus   string     `json:"usage_status"`
	StartedAt     time.Time  `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at"`
	Error         string     `json:"error_code"`
	ArchiveKey    *string    `json:"archive_key"`
	// Encrypted tells whether the captured payloads are sealed (see the capture_encryption setting).
	Encrypted bool `json:"encrypted"`
	// Worker is the worker the call came through, for a call made in a person's worker session.
	Worker *string `json:"worker_id"`
}

const requestColumns = `id,key_id,owner_user_id,worker_id,model,provider,stream,state,http_status,input_tokens,output_tokens,cost_microusd,usage_status,started_at,finished_at,error_code,archive_key,first_output_at,operation,encrypted`

func scanRequest(row pgx.Row) (Request, error) {
	var r Request
	e := row.Scan(&r.ID, &r.KeyID, &r.Owner, &r.Worker, &r.Model, &r.Provider, &r.Stream, &r.State, &r.Status, &r.Input, &r.Output, &r.Cost, &r.UsageStatus, &r.StartedAt, &r.FinishedAt, &r.Error, &r.ArchiveKey, &r.FirstOutputAt, &r.Operation, &r.Encrypted)
	return r, e
}

// By records whose key a request was made with: the key, its owner and, for a worker session, the worker.
func (r *Request) By(k Key) {
	r.KeyID, r.Owner = &k.ID, k.Owner
	if k.Worker != "" {
		r.Worker = &k.Worker
	}
}

func (s *Store) Start(ctx context.Context, r Request, body []byte, days int) error {
	return s.StartRecording(ctx, &r, body, days)
}

// StartRecording returns the immutable capture mode on the request so the
// gateway can append events without looking it up in a separate transaction.
func (s *Store) StartRecording(ctx context.Context, r *Request, body []byte, days int) error {
	if r.Operation == "" {
		r.Operation = "chat.completion"
	}
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	e = tx.QueryRow(ctx, `INSERT INTO requests(id,key_id,owner_user_id,worker_id,model,provider,stream,expires_at,operation,encrypted) VALUES($1,$2,$3,$9,$4,$5,$6,now()+make_interval(days=>`+retentionDaysSQL("$7")+`),$8,`+captureEncryptedSQL+`) RETURNING encrypted`, r.ID, r.KeyID, r.Owner, r.Model, r.Provider, r.Stream, days, r.Operation, r.Worker).Scan(&r.Encrypted)
	if e != nil {
		return e
	}
	sealed, e := s.sealIf(body, r.ID, r.Encrypted)
	if e != nil {
		return e
	}
	_, e = tx.Exec(ctx, `INSERT INTO capture_events(request_id,stage,payload) VALUES($1,'client_request',$2)`, r.ID, sealed)
	if e != nil {
		return e
	}
	return tx.Commit(ctx)
}
func (s *Store) Capture(ctx context.Context, requestID, attemptID, stage string, body []byte) error {
	var aid *string
	if attemptID != "" {
		aid = &attemptID
	}
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	// The row lock also serializes capture against archival.
	var encrypted bool
	e = tx.QueryRow(ctx, `UPDATE requests SET last_activity_at=now() WHERE id=$1 AND `+capturable+` RETURNING encrypted`, requestID).Scan(&encrypted)
	if errors.Is(e, pgx.ErrNoRows) {
		return errors.New("request is not capturable")
	}
	if e != nil {
		return e
	}
	sealed, e := s.sealIf(body, requestID, encrypted)
	if e != nil {
		return e
	}
	_, e = tx.Exec(ctx, `INSERT INTO capture_events(request_id,attempt_id,stage,payload) VALUES($1,$2,$3,$4)`, requestID, aid, stage, sealed)
	if e != nil {
		return e
	}
	return tx.Commit(ctx)
}
// capturable is the condition on requests for adding to a request's capture: it is still running and its
// events have not been moved to the archive.
const capturable = `archive_key IS NULL AND finished_at IS NULL`

// CaptureEvent is one payload kept for a request at a stage (see CaptureEvents).
type CaptureEvent struct {
	Stage   string
	Payload []byte
}

// CaptureMode says whether a request's payloads are sealed. It is fixed when the request starts, so a caller
// that captures often (a stream) reads it once and passes it to CaptureEvents.
func (s *Store) CaptureMode(ctx context.Context, requestID string) (encrypted bool, err error) {
	err = s.DB.QueryRow(ctx, `SELECT encrypted FROM requests WHERE id=$1`, requestID).Scan(&encrypted)
	return encrypted, err
}

// CaptureEvents keeps several payloads of a request in one statement, so one database round trip, in the order
// given. encrypted must be the request's CaptureMode. Like Capture it refuses a request that is no longer
// capturable, and the row lock it takes serializes it against archival.
func (s *Store) CaptureEvents(ctx context.Context, requestID, attemptID string, encrypted bool, events ...CaptureEvent) error {
	var aid *string
	if attemptID != "" {
		aid = &attemptID
	}
	stages := make([]string, len(events))
	payloads := make([][]byte, len(events))
	for i, v := range events {
		sealed, e := s.sealIf(v.Payload, requestID, encrypted)
		if e != nil {
			return e
		}
		stages[i], payloads[i] = v.Stage, sealed
	}
	tag, e := s.DB.Exec(ctx, `WITH r AS (UPDATE requests SET last_activity_at=now() WHERE id=$1 AND `+capturable+` AND encrypted=$5 RETURNING id)
INSERT INTO capture_events(request_id,attempt_id,stage,payload)
SELECT r.id, $2, e.stage, e.payload FROM r, unnest($3::text[], $4::bytea[]) WITH ORDINALITY AS e(stage, payload, n) ORDER BY e.n`,
		requestID, aid, stages, payloads, encrypted)
	if e != nil {
		return e
	}
	if tag.RowsAffected() != int64(len(events)) {
		return errors.New("request is not capturable")
	}
	return nil
}

func (s *Store) Attempt(ctx context.Context, rid, provider, model string, ordinal int) (string, error) {
	id := ID()
	_, e := s.DB.Exec(ctx, `INSERT INTO request_attempts(id,request_id,ordinal,provider,model) VALUES($1,$2,$3,$4,$5)`, id, rid, ordinal, provider, model)
	return id, e
}
func (s *Store) FinishAttempt(ctx context.Context, id, state string, status int) error {
	_, e := s.DB.Exec(ctx, `UPDATE request_attempts SET state=$2,http_status=$3,finished_at=now() WHERE id=$1`, id, state, status)
	return e
}

// AttemptServedBy keeps where a managed pool ran the attempt, as JSON for the console.
func (s *Store) AttemptServedBy(ctx context.Context, id string, servedBy []byte) error {
	_, e := s.DB.Exec(ctx, `UPDATE request_attempts SET served_by=$2 WHERE id=$1`, id, servedBy)
	return e
}
func (s *Store) Reserve(ctx context.Context, rid, key string, amount int64) error {
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	var budget int64
	e = tx.QueryRow(ctx, `SELECT monthly_budget_microusd FROM api_keys WHERE id=$1 AND revoked_at IS NULL FOR UPDATE`, key).Scan(&budget)
	if e != nil {
		return e
	}
	// The upsert holds the row lock until commit. Read the balances directly
	// from its RETURNING clause instead of locking the same row a second time.
	var period time.Time
	var spent, reserved int64
	e = tx.QueryRow(ctx, `INSERT INTO budget_periods(key_id,period) VALUES($1,date_trunc('month',now() AT TIME ZONE 'UTC')::date) ON CONFLICT(key_id,period) DO UPDATE SET key_id=EXCLUDED.key_id RETURNING period,spent_microusd,reserved_microusd`, key).Scan(&period, &spent, &reserved)
	if e != nil {
		return e
	}
	if budget > 0 && spent+reserved+amount > budget {
		return ErrBudget
	}
	_, e = tx.Exec(ctx, `UPDATE budget_periods SET reserved_microusd=reserved_microusd+$3 WHERE key_id=$1 AND period=$2`, key, period, amount)
	if e != nil {
		return e
	}
	_, e = tx.Exec(ctx, `INSERT INTO budget_reservations(request_id,key_id,period,amount_microusd) VALUES($1,$2,$3,$4)`, rid, key, period, amount)
	if e != nil {
		return e
	}
	return tx.Commit(ctx)
}
func (s *Store) Finish(ctx context.Context, r Request) error {
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	var finished *time.Time
	e = tx.QueryRow(ctx, `SELECT finished_at FROM requests WHERE id=$1 FOR UPDATE`, r.ID).Scan(&finished)
	if e != nil {
		return e
	}
	if finished != nil {
		return nil
	}
	var key string
	var period time.Time
	var amount int64
	e = tx.QueryRow(ctx, `UPDATE budget_reservations SET settled_at=now() WHERE request_id=$1 AND settled_at IS NULL RETURNING key_id,period,amount_microusd`, r.ID).Scan(&key, &period, &amount)
	if e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return e
	}
	if e == nil {
		if r.UsageStatus == "unknown" {
			r.Cost = amount
			r.UsageStatus = "estimated_unknown"
		}
		_, e = tx.Exec(ctx, `UPDATE budget_periods SET reserved_microusd=reserved_microusd-$3,spent_microusd=spent_microusd+$4 WHERE key_id=$1 AND period=$2`, key, period, amount, r.Cost)
		if e != nil {
			return e
		}
	}
	_, e = tx.Exec(ctx, `INSERT INTO usage_ledger(request_id,cost_microusd,status) VALUES($1,$2,$3)`, r.ID, r.Cost, r.UsageStatus)
	if e != nil {
		return e
	}
	_, e = tx.Exec(ctx, `UPDATE requests SET state=$2,http_status=$3,input_tokens=$4,output_tokens=$5,cost_microusd=$6,usage_status=$7,error_code=$8,finished_at=now(),first_output_at=$9,provider=$10 WHERE id=$1`, r.ID, r.State, r.Status, r.Input, r.Output, r.Cost, r.UsageStatus, r.Error, r.FirstOutputAt, r.Provider)
	if e != nil {
		return e
	}
	return tx.Commit(ctx)
}

type Filter struct {
	Model, KeyID, Owner, State, Before, After string
	Status                                    int
	Limit                                     int
}

func (s *Store) Requests(ctx context.Context, f Filter) ([]Request, error) {
	if f.Limit < 1 || f.Limit > 200 {
		f.Limit = 50
	}
	rows, e := s.DB.Query(ctx, `SELECT `+requestColumns+` FROM requests WHERE ($1='' OR model=$1) AND ($2='' OR key_id=$2) AND ($3='' OR owner_user_id=$3) AND ($4='' OR state=$4) AND ($5=0 OR http_status=$5) AND ($6='' OR started_at < NULLIF($6,'')::timestamptz) AND ($8='' OR started_at >= NULLIF($8,'')::timestamptz) ORDER BY started_at DESC LIMIT $7`, f.Model, f.KeyID, f.Owner, f.State, f.Status, f.Before, f.Limit, f.After)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Request{}
	for rows.Next() {
		r, e := scanRequest(rows)
		if e != nil {
			return nil, e
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
func (s *Store) Request(ctx context.Context, id string) (Request, error) {
	return scanRequest(s.DB.QueryRow(ctx, `SELECT `+requestColumns+` FROM requests WHERE id=$1`, id))
}

type Event struct {
	ID        int64     `json:"id"`
	AttemptID *string   `json:"attempt_id"`
	Stage     string    `json:"stage"`
	Payload   []byte    `json:"payload"`
	CreatedAt time.Time `json:"created_at"`
}

func Events(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, rid string) ([]Event, error) {
	rows, e := q.Query(ctx, `SELECT id,attempt_id,stage,payload,created_at FROM capture_events WHERE request_id=$1 ORDER BY id`, rid)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var v Event
		if e = rows.Scan(&v.ID, &v.AttemptID, &v.Stage, &v.Payload, &v.CreatedAt); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (s *Store) Audit(ctx context.Context, actor, action, target, rid string) error {
	_, e := s.DB.Exec(ctx, `INSERT INTO audit_events(actor,action,target,request_id) VALUES($1,$2,$3,$4)`, actor, action, target, rid)
	return e
}
func (s *Store) JSONRows(ctx context.Context, query string, args ...any) ([]json.RawMessage, error) {
	rows, e := s.DB.Query(ctx, query, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var b []byte
		if e = rows.Scan(&b); e != nil {
			return nil, e
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
