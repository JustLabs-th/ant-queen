package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
)

// CaptureEncryptionKey names the setting that decides whether new captures are sealed.
const CaptureEncryptionKey = "capture_encryption"

// captureEncryptedSQL is the current capture mode as an SQL expression: on unless an
// Owner turned it off. It is evaluated inside the INSERT of each request, so a request's
// mode is fixed when it starts even if the setting changes while it streams.
const captureEncryptedSQL = `COALESCE((SELECT value = 'true'::jsonb FROM settings WHERE key = 'capture_encryption'), true)`

// CaptureEncryption reports whether new requests have their payloads sealed (default true).
func (s *Store) CaptureEncryption(ctx context.Context) (bool, error) {
	var raw []byte
	e := s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key = $1`, CaptureEncryptionKey).Scan(&raw)
	if errors.Is(e, pgx.ErrNoRows) {
		return true, nil
	}
	if e != nil {
		return false, e
	}
	var on bool
	if e = json.Unmarshal(raw, &on); e != nil {
		return false, e
	}
	return on, nil
}

// SetCaptureEncryption changes the mode for requests that start from now on.
func (s *Store) SetCaptureEncryption(ctx context.Context, on bool) error {
	b, _ := json.Marshal(on)
	_, e := s.DB.Exec(ctx, `INSERT INTO settings(key, value) VALUES($1, $2)
ON CONFLICT(key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, CaptureEncryptionKey, b)
	return e
}

// sealIf seals a capture payload when the request is encrypted, else stores it as is.
func (s *Store) sealIf(body []byte, requestID string, encrypted bool) ([]byte, error) {
	if !encrypted {
		return body, nil
	}
	return s.Cipher.Seal(body, requestID)
}

// OpenCapture returns a captured payload as plaintext, whichever mode it was stored in.
func (s *Store) OpenCapture(payload []byte, requestID string, encrypted bool) ([]byte, error) {
	if !encrypted {
		return payload, nil
	}
	return s.Cipher.Open(payload, requestID)
}
