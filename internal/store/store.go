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
	billing  billingQueue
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
	PolicyName  string   `json:"policy_name,omitempty"`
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
	return s.StartWithMetadata(ctx, r, body, nil, days)
}

// StartWithMetadata seals the client payload and optional HTTP metadata
// separately with the capture mode returned by the same request insert.
func (s *Store) StartWithMetadata(ctx context.Context, r *Request, body, metadata []byte, days int) error {
	if r.Operation == "" {
		r.Operation = "chat.completion"
	}
	// In the default sealed mode both event payloads can be prepared before
	// the insert. The SQL predicate checks the live setting, so plaintext
	// is never sent speculatively. Other modes use the transactional path.
	if metadata != nil && s.Cipher != nil {
		sealed, err := s.Cipher.Seal(body, r.ID)
		if err != nil {
			return err
		}
		meta, err := s.Cipher.Seal(metadata, r.ID)
		if err != nil {
			return err
		}
		tag, err := s.DB.Exec(ctx, `WITH created AS (
 INSERT INTO requests(id,key_id,owner_user_id,worker_id,model,provider,stream,expires_at,operation,encrypted)
 SELECT $1,$2,$3,$9,$4,$5,$6,now()+make_interval(days=>`+retentionDaysSQL("$7")+`),$8,true
 WHERE `+captureEncryptedSQL+` RETURNING id
)
INSERT INTO capture_events(request_id,stage,payload)
SELECT c.id,e.stage,e.payload FROM created c CROSS JOIN
 (VALUES(1,'client_request',$10::bytea),(2,'client_request_metadata',$11::bytea)) AS e(n,stage,payload)
 ORDER BY e.n`, r.ID, r.KeyID, r.Owner, r.Model, r.Provider, r.Stream, days, r.Operation, r.Worker, sealed, meta)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 2 {
			r.Encrypted = true
			return nil
		}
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
	if metadata == nil {
		_, e = tx.Exec(ctx, `INSERT INTO capture_events(request_id,stage,payload) VALUES($1,'client_request',$2)`, r.ID, sealed)
	} else {
		meta, err := s.sealIf(metadata, r.ID, r.Encrypted)
		if err != nil {
			return err
		}
		_, e = tx.Exec(ctx, `INSERT INTO capture_events(request_id,stage,payload)
 VALUES($1,'client_request',$2),($1,'client_request_metadata',$3)`, r.ID, sealed, meta)
	}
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

// StartAttempt journals the outgoing request in the same commit as the
// attempt. A failed write must prevent any provider dispatch.
func (s *Store) StartAttempt(ctx context.Context, r *Request, model string, ordinal int, body []byte) (string, error) {
	sealed, err := s.sealIf(body, r.ID, r.Encrypted)
	if err != nil {
		return "", err
	}
	aid := ID()
	tag, err := s.DB.Exec(ctx, `WITH active AS (
 UPDATE requests SET last_activity_at=now() WHERE id=$1 AND `+capturable+` AND encrypted=$7 RETURNING id
 ), attempt AS (
 INSERT INTO request_attempts(id,request_id,ordinal,provider,model)
 SELECT $2,id,$3,$4,$5 FROM active RETURNING request_id,id
 )
 INSERT INTO capture_events(request_id,attempt_id,stage,payload)
 SELECT request_id,id,'upstream_request',$6 FROM attempt`, r.ID, aid, ordinal, r.Provider, model, sealed, r.Encrypted)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", errors.New("request is not capturable")
	}
	return aid, nil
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
	return s.reserve(ctx, rid, key, amount, "", "", "", nil, false)
}

// ReserveAttempt commits the first provider payload and its budget reservation
// together. Later attempts already have their budget reserved by the first.
func (s *Store) ReserveAttempt(ctx context.Context, r *Request, key, model string, amount int64, body []byte) (string, error) {
	sealed, err := s.sealIf(body, r.ID, r.Encrypted)
	if err != nil {
		return "", err
	}
	id := ID()
	err = s.reserve(ctx, r.ID, key, amount, id, r.Provider, model, sealed, r.Encrypted)
	return id, err
}

func (s *Store) reserve(ctx context.Context, rid, key string, amount int64, aid, provider, model string, sealed []byte, encrypted bool) error {
	// SHARE keeps revocation and budget edits out until this statement
	// commits, while allowing concurrent request FK checks. The upsert
	// checks the latest locked balance, even if another insert won the race.
	var active, reserved bool
	err := s.bill(ctx, key, `WITH eligible AS (
 UPDATE requests SET last_activity_at=now() WHERE id=$1 AND `+capturable+` AND ($4::text='' OR (key_id=$2 AND encrypted=$8)) RETURNING id
`+reserveSQL, []any{rid, key, amount, aid, provider, model, sealed, encrypted}, []any{&active, &reserved})
	return reservationResult(active, reserved, err)
}

// AdmitAttempt atomically records the incoming request before its first
// outbound event. A budget refusal still commits the incoming audit trail.
// When encryption is disabled, no rows are created and the caller must
// use StartWithMetadata to select the current capture mode.
func (s *Store) AdmitAttempt(ctx context.Context, r *Request, model string, amount int64, body, raw, metadata []byte, days int) (string, bool, error) {
	if s.Cipher == nil || r.KeyID == nil {
		return "", false, nil
	}
	input, err := s.Cipher.Seal(raw, r.ID)
	if err != nil {
		return "", false, err
	}
	meta, err := s.Cipher.Seal(metadata, r.ID)
	if err != nil {
		return "", false, err
	}
	output, err := s.Cipher.Seal(body, r.ID)
	if err != nil {
		return "", false, err
	}
	aid := ID()
	var active, reserved, created bool
	err = s.bill(ctx, *r.KeyID, `WITH created AS (
 INSERT INTO requests(id,key_id,owner_user_id,worker_id,model,provider,stream,expires_at,operation,encrypted)
 SELECT $1,$2,$8,$9,$10,$5,$11,now()+make_interval(days=>`+retentionDaysSQL("$12")+`),'chat.completion',true
 WHERE `+captureEncryptedSQL+` RETURNING id
), incoming AS (
 INSERT INTO capture_events(request_id,stage,payload)
 SELECT c.id,e.stage,e.payload FROM created c CROSS JOIN
 (VALUES(1,'client_request',$13::bytea),(2,'client_request_metadata',$14::bytea)) AS e(n,stage,payload)
 ORDER BY e.n RETURNING request_id
), eligible AS (
 SELECT DISTINCT request_id AS id FROM incoming
`+reserveSQL+`, EXISTS(SELECT FROM created)`, []any{r.ID, *r.KeyID, amount, aid, r.Provider, model, output, r.Owner, r.Worker, r.Model, r.Stream, days, input, meta}, []any{&active, &reserved, &created})
	if err != nil || !created {
		return "", false, err
	}
	r.Encrypted = true
	r.Operation = "chat.completion"
	return aid, true, reservationResult(active, reserved, nil)
}

const reserveSQL = `), active AS (
 SELECT id, monthly_budget_microusd AS budget FROM api_keys
 WHERE id=$2 AND revoked_at IS NULL AND EXISTS (SELECT FROM eligible) FOR SHARE
), balance AS (
 INSERT INTO budget_periods AS b(key_id,period,reserved_microusd)
 SELECT id,date_trunc('month',now() AT TIME ZONE 'UTC')::date,$3::bigint
 FROM active WHERE budget=0 OR $3<=budget
 ON CONFLICT (key_id,period) DO UPDATE
 SET reserved_microusd=b.reserved_microusd+EXCLUDED.reserved_microusd
 WHERE (SELECT budget FROM active)=0
    OR b.spent_microusd+b.reserved_microusd+EXCLUDED.reserved_microusd <= (SELECT budget FROM active)
 RETURNING key_id,period
), reservation AS (
 INSERT INTO budget_reservations(request_id,key_id,period,amount_microusd)
 SELECT $1,key_id,period,$3 FROM balance RETURNING request_id
), attempt AS (
 INSERT INTO request_attempts(id,request_id,ordinal,provider,model)
 SELECT $4,request_id,1,$5,$6 FROM reservation WHERE $4<>''
 RETURNING id,request_id
), payload AS (
 INSERT INTO capture_events(request_id,attempt_id,stage,payload)
 SELECT request_id,id,'upstream_request',$7 FROM attempt
)
SELECT EXISTS(SELECT FROM active), EXISTS(SELECT FROM reservation)`

func reservationResult(active, reserved bool, err error) error {
	if err != nil {
		return err
	}
	if !active {
		return pgx.ErrNoRows
	}
	if !reserved {
		return ErrBudget
	}
	return nil
}

func (s *Store) Finish(ctx context.Context, r Request) error {
	return s.FinishWithAttempt(ctx, r, "", 0)
}

func (s *Store) FinishWithAttempt(ctx context.Context, r Request, aid string, status int) error {
	// Serialize with capture, recovery and other finishers. A second call
	// still finds the request but produces no charge or ledger row. All
	// writes commit together, without holding the balance across round trips.
	var id string
	key := ""
	if r.KeyID != nil {
		key = *r.KeyID
	}
	return s.bill(ctx, key, `WITH target AS (
 SELECT id,finished_at FROM requests WHERE id=$1 FOR UPDATE
), settled AS (
 UPDATE budget_reservations b SET settled_at=now()
 FROM target t WHERE b.request_id=t.id AND t.finished_at IS NULL AND b.settled_at IS NULL
 RETURNING b.request_id,b.key_id,b.period,b.amount_microusd
), charge AS (
 SELECT t.id,s.key_id,s.period,s.amount_microusd,
   CASE WHEN s.request_id IS NOT NULL AND $7::text='unknown' THEN s.amount_microusd ELSE $6::bigint END AS cost,
   CASE WHEN s.request_id IS NOT NULL AND $7='unknown' THEN 'estimated_unknown' ELSE $7 END AS status
 FROM target t LEFT JOIN settled s ON s.request_id=t.id WHERE t.finished_at IS NULL
), balance AS (
 UPDATE budget_periods b SET reserved_microusd=b.reserved_microusd-c.amount_microusd,
   spent_microusd=b.spent_microusd+c.cost
 FROM charge c WHERE b.key_id=c.key_id AND b.period=c.period
), ledger AS (
 INSERT INTO usage_ledger(request_id,cost_microusd,status) SELECT id,cost,status FROM charge
), last_attempt AS (
 UPDATE request_attempts a SET state=$2,http_status=$12,finished_at=now()
 FROM charge c WHERE a.request_id=c.id AND a.id=$11 AND a.finished_at IS NULL
), completed AS (
 UPDATE requests r SET state=$2,http_status=$3,input_tokens=$4,output_tokens=$5,
   cost_microusd=c.cost,usage_status=c.status,error_code=$8,finished_at=now(),first_output_at=$9,provider=$10
 FROM charge c WHERE r.id=c.id
)
SELECT id FROM target`, []any{r.ID, r.State, r.Status, r.Input, r.Output, r.Cost, r.UsageStatus, r.Error, r.FirstOutputAt, r.Provider, aid, status}, []any{&id})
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
