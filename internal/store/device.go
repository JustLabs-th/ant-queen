package store

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Signing in through queen: device grants and the tokens they turn into (docs/login-broker.md).

// SessionTokenPrefix marks a token queen issued for one worker session (docs/worker-codex.md).
const SessionTokenPrefix = "ws_"

const (
	// AccessTokenPrefix marks a queen access token, so /v1 can tell it from an IdP token or an API key.
	AccessTokenPrefix  = "qa_"
	refreshTokenPrefix = "qr_"
	DeviceGrantTTL     = 10 * time.Minute
	AccessTokenTTL     = time.Hour
	RefreshTokenTTL    = 7 * 24 * time.Hour
	// LoginMaxAge bounds a tool sign-in however often it is refreshed: after it the person signs in again, so
	// the identity provider is asked again and the groups saved with the sign-in are read afresh.
	LoginMaxAge       = 30 * 24 * time.Hour
	devicePollSeconds = 5
)

// Letters without vowels or look-alikes, so a code read aloud or typed cannot spell anything or be misread.
const userCodeAlphabet = "BCDFGHJKLMNPQRSTVWXZ"

// Outcomes of polling a device grant that are not a token.
var (
	ErrAuthorizationPending = errors.New("authorization_pending")
	ErrSlowDown             = errors.New("slow_down")
	ErrAccessDenied         = errors.New("access_denied")
	ErrExpiredToken         = errors.New("expired_token")
	ErrInvalidGrant         = errors.New("invalid_grant")
)

// DeniedError is ErrAccessDenied with the reason the grant was refused (the person denied it, or none of their
// roles allows using tools), so the tool can tell them.
type DeniedError struct{ Reason string }

func (e DeniedError) Error() string        { return ErrAccessDenied.Error() }
func (e DeniedError) Is(target error) bool { return target == ErrAccessDenied }

// DeviceGrant is what the browser page needs to show before a person approves.
type DeviceGrant struct {
	UserCode string
	ClientID string
	Status   string
	Expires  time.Time
}

// LoginTokens is what a finished device grant or a refresh gives the tool.
type LoginTokens struct {
	Access, Refresh string
	AccessExpires   time.Time
	Groups          []string
	UserID          string
}

// LoginIdentity is who an access token belongs to.
type LoginIdentity struct {
	UserID, Email, Subject, Role string
	CanReadPayload               bool
	Groups                       []string
}

func newUserCode() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	var sb strings.Builder
	for i, c := range b {
		if i == 4 {
			sb.WriteByte('-')
		}
		sb.WriteByte(userCodeAlphabet[int(c)%len(userCodeAlphabet)])
	}
	return sb.String()
}

// NormalizeUserCode accepts what a person types (any case, with or without the dash or spaces).
func NormalizeUserCode(s string) string {
	s = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(s)))
	if len(s) != 8 {
		return ""
	}
	return s[:4] + "-" + s[4:]
}

// CreateDeviceGrant starts a sign-in for a tool. The device code is shown only here.
func (s *Store) CreateDeviceGrant(ctx context.Context, clientID string) (deviceCode, userCode string, expires time.Time, err error) {
	_, _ = s.DB.Exec(ctx, `DELETE FROM device_grants WHERE expires_at < now() - interval '1 day'`)
	deviceCode = "qd_" + ID() + ID()
	expires = time.Now().Add(DeviceGrantTTL)
	for range 5 {
		userCode = newUserCode()
		tag, e := s.DB.Exec(ctx, `INSERT INTO device_grants(device_hash,user_code,client_id,interval_seconds,expires_at) VALUES($1,$2,$3,$4,$5)
ON CONFLICT (user_code) DO NOTHING`, Hash(deviceCode), userCode, clientID, devicePollSeconds, expires)
		if e != nil {
			return "", "", time.Time{}, e
		}
		if tag.RowsAffected() == 1 {
			return deviceCode, userCode, expires, nil
		}
	}
	return "", "", time.Time{}, errors.New("no free user code")
}

// DeviceGrantByUserCode looks up a grant for the approval page.
func (s *Store) DeviceGrantByUserCode(ctx context.Context, userCode string) (DeviceGrant, error) {
	var g DeviceGrant
	e := s.DB.QueryRow(ctx, `SELECT user_code, client_id, status, expires_at FROM device_grants WHERE user_code=$1`, userCode).Scan(&g.UserCode, &g.ClientID, &g.Status, &g.Expires)
	if errors.Is(e, pgx.ErrNoRows) {
		return g, ErrNotFound
	}
	return g, e
}

// DecideDevice records the person's answer. groups is what the identity provider said about them.
func (s *Store) DecideDevice(ctx context.Context, userCode, userID string, approve bool, groups []string, reason string) error {
	status := "denied"
	if approve {
		status = "approved"
	}
	if groups == nil {
		groups = []string{}
	}
	g, _ := json.Marshal(groups)
	tag, e := s.DB.Exec(ctx, `UPDATE device_grants SET status=$2, user_id=$3, groups=$4, reason=$5 WHERE user_code=$1 AND status='pending' AND expires_at > now()`, userCode, status, userID, g, reason)
	if e != nil {
		return e
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ExchangeDevice is the tool polling with its device code. It returns tokens once the person approved,
// exactly once; before that one of the Err values above.
func (s *Store) ExchangeDevice(ctx context.Context, deviceCode, clientID string) (LoginTokens, error) {
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return LoginTokens{}, e
	}
	defer tx.Rollback(ctx)
	var (
		status, client, reason string
		userID                 *string
		groups                 []byte
		interval               int
		last                   *time.Time
		expires                time.Time
	)
	e = tx.QueryRow(ctx, `SELECT status, client_id, user_id, groups, reason, interval_seconds, last_polled_at, expires_at FROM device_grants WHERE device_hash=$1 FOR UPDATE`, Hash(deviceCode)).
		Scan(&status, &client, &userID, &groups, &reason, &interval, &last, &expires)
	if errors.Is(e, pgx.ErrNoRows) || (e == nil && client != clientID) {
		return LoginTokens{}, ErrInvalidGrant
	}
	if e != nil {
		return LoginTokens{}, e
	}
	if time.Now().After(expires) {
		return LoginTokens{}, ErrExpiredToken
	}
	if status == "pending" || status == "approved" {
		// Polling faster than the interval is told to slow down, and the interval grows.
		if last != nil && time.Since(*last) < time.Duration(interval)*time.Second {
			if _, e = tx.Exec(ctx, `UPDATE device_grants SET interval_seconds = interval_seconds + 5, last_polled_at = now() WHERE device_hash=$1`, Hash(deviceCode)); e != nil {
				return LoginTokens{}, e
			}
			return LoginTokens{}, commitThen(ctx, tx, ErrSlowDown)
		}
		if _, e = tx.Exec(ctx, `UPDATE device_grants SET last_polled_at = now() WHERE device_hash=$1`, Hash(deviceCode)); e != nil {
			return LoginTokens{}, e
		}
	}
	switch status {
	case "pending":
		return LoginTokens{}, commitThen(ctx, tx, ErrAuthorizationPending)
	case "denied":
		if _, e = tx.Exec(ctx, `UPDATE device_grants SET status='used' WHERE device_hash=$1`, Hash(deviceCode)); e != nil {
			return LoginTokens{}, e
		}
		return LoginTokens{}, commitThen(ctx, tx, DeniedError{Reason: reason})
	case "approved":
	default:
		return LoginTokens{}, ErrInvalidGrant
	}
	if userID == nil {
		return LoginTokens{}, ErrInvalidGrant
	}
	var gl []string
	_ = json.Unmarshal(groups, &gl)
	t, e := issueLogin(ctx, tx, *userID, clientID, gl)
	if e != nil {
		return LoginTokens{}, e
	}
	if _, e = tx.Exec(ctx, `UPDATE device_grants SET status='used' WHERE device_hash=$1`, Hash(deviceCode)); e != nil {
		return LoginTokens{}, e
	}
	return t, tx.Commit(ctx)
}

// DeniedReason is why a grant was denied, for the page the person sees.
func (s *Store) DeniedReason(ctx context.Context, userCode string) string {
	var r string
	_ = s.DB.QueryRow(ctx, `SELECT reason FROM device_grants WHERE user_code=$1`, userCode).Scan(&r)
	return r
}

// commitThen keeps the bookkeeping done in tx (poll time, interval) and returns the outcome.
func commitThen(ctx context.Context, tx pgx.Tx, outcome error) error {
	if e := tx.Commit(ctx); e != nil {
		return e
	}
	return outcome
}

func issueLogin(ctx context.Context, tx pgx.Tx, userID, clientID string, groups []string) (LoginTokens, error) {
	if groups == nil {
		groups = []string{}
	}
	g, _ := json.Marshal(groups)
	t := LoginTokens{Access: AccessTokenPrefix + ID() + ID(), Refresh: refreshTokenPrefix + ID() + ID(), AccessExpires: time.Now().Add(AccessTokenTTL), Groups: groups, UserID: userID}
	_, e := tx.Exec(ctx, `INSERT INTO login_tokens(id,user_id,client_id,access_hash,refresh_hash,groups,access_expires_at,refresh_expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
		ID(), userID, clientID, Hash(t.Access), Hash(t.Refresh), g, t.AccessExpires, time.Now().Add(RefreshTokenTTL))
	return t, e
}

// RefreshLogin trades a refresh token for a new pair. The old refresh token stops working; a stale one
// presented again is refused.
func (s *Store) RefreshLogin(ctx context.Context, refresh, clientID string) (LoginTokens, error) {
	if !strings.HasPrefix(refresh, refreshTokenPrefix) {
		return LoginTokens{}, ErrInvalidGrant
	}
	t := LoginTokens{Access: AccessTokenPrefix + ID() + ID(), Refresh: refreshTokenPrefix + ID() + ID(), AccessExpires: time.Now().Add(AccessTokenTTL)}
	var groups []byte
	e := s.DB.QueryRow(ctx, `UPDATE login_tokens SET access_hash=$3, refresh_hash=$4, access_expires_at=$5,
 refresh_expires_at=LEAST($6, created_at + make_interval(secs=>$7)), last_used_at=now()
WHERE refresh_hash=$1 AND client_id=$2 AND revoked_at IS NULL AND refresh_expires_at > now()
 AND created_at > now() - make_interval(secs=>$7) RETURNING groups`,
		Hash(refresh), clientID, Hash(t.Access), Hash(t.Refresh), t.AccessExpires, time.Now().Add(RefreshTokenTTL), LoginMaxAge.Seconds()).Scan(&groups)
	if errors.Is(e, pgx.ErrNoRows) {
		return LoginTokens{}, ErrInvalidGrant
	}
	if e != nil {
		return LoginTokens{}, e
	}
	_ = json.Unmarshal(groups, &t.Groups)
	return t, nil
}

// LoginFor resolves a queen access token to the person it was issued to. Role and payload access are
// read now, so a change an Owner makes applies at once; groups are those of the sign-in.
func (s *Store) LoginFor(ctx context.Context, access string) (LoginIdentity, error) {
	var id LoginIdentity
	var groups []byte
	e := s.DB.QueryRow(ctx, `SELECT u.id, u.email, u.subject, u.role, u.can_read_payload, t.groups
FROM login_tokens t JOIN users u ON u.id = t.user_id
WHERE t.access_hash=$1 AND t.revoked_at IS NULL AND t.access_expires_at > now()`, Hash(access)).
		Scan(&id.UserID, &id.Email, &id.Subject, &id.Role, &id.CanReadPayload, &groups)
	if errors.Is(e, pgx.ErrNoRows) {
		return id, ErrNotFound
	}
	if e != nil {
		return id, e
	}
	_ = json.Unmarshal(groups, &id.Groups)
	_, _ = s.DB.Exec(ctx, `UPDATE login_tokens SET last_used_at=now() WHERE access_hash=$1 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute')`, Hash(access))
	return id, nil
}

// UserIdentity is a person's identity from their row, for work queen does in their name with nobody signed in (a
// worker job's run). Groups are left to the caller: they come from the person's last sign-in.
func (s *Store) UserIdentity(ctx context.Context, userID string) (LoginIdentity, error) {
	id := LoginIdentity{UserID: userID}
	e := s.DB.QueryRow(ctx, `SELECT email, subject, role, can_read_payload FROM users WHERE id=$1`, userID).
		Scan(&id.Email, &id.Subject, &id.Role, &id.CanReadPayload)
	if errors.Is(e, pgx.ErrNoRows) {
		return id, ErrNotFound
	}
	return id, e
}

// RevokeLogin ends the sign-in a token (access or refresh) belongs to.
func (s *Store) RevokeLogin(ctx context.Context, token string) error {
	_, e := s.DB.Exec(ctx, `UPDATE login_tokens SET revoked_at=now() WHERE (access_hash=$1 OR refresh_hash=$1) AND revoked_at IS NULL`, Hash(token))
	return e
}

// SignOut ends every sign-in of a person at once: their browser sessions and the sign-ins of their tools. It
// returns ErrNotFound for a person queen does not know.
func (s *Store) SignOut(ctx context.Context, userID string) error {
	tx, e := s.DB.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	var known bool
	if e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1)`, userID).Scan(&known); e != nil {
		return e
	}
	if !known {
		return ErrNotFound
	}
	if e = endSignIns(ctx, tx, userID); e != nil {
		return e
	}
	return tx.Commit(ctx)
}

// LogoutSubject applies an identity provider's back-channel logout: it ends every sign-in of the person with
// this issuer and subject. jtiHash identifies the logout token; one seen before is a replay, reported and
// otherwise ignored. The token is recorded in the same transaction, so an attempt that fails leaves it free for
// the identity provider's retry.
func (s *Store) LogoutSubject(ctx context.Context, issuer, subject, jtiHash string) (replayed bool, err error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `INSERT INTO logout_tokens(jti_hash) VALUES($1) ON CONFLICT DO NOTHING`, jtiHash)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return true, nil
	}
	var userID string
	err = tx.QueryRow(ctx, `SELECT id FROM users WHERE issuer=$1 AND subject=$2`, issuer, subject).Scan(&userID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if err == nil {
		if err = endSignIns(ctx, tx, userID); err != nil {
			return false, err
		}
	}
	return false, tx.Commit(ctx)
}

// endSignIns is what signing a person out means: no browser session and no tool token of theirs works after it.
func endSignIns(ctx context.Context, tx pgx.Tx, userID string) error {
	if _, e := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id=$1`, userID); e != nil {
		return e
	}
	_, e := tx.Exec(ctx, `UPDATE login_tokens SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, userID)
	return e
}
