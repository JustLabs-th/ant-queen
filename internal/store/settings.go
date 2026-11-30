package store

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// Keys of the settings an Owner changes in the Admin UI (table settings).
const (
	CaptureEncryptionKey = "capture_encryption"
	RetentionDaysKey     = "retention_days"
	OwnerGroupsKey       = "owner_groups"
	AdminGroupsKey       = "admin_groups"
	PayloadGroupsKey     = "payload_groups"
	ToolGroupsKey        = "tool_groups"
	ServiceClientsKey    = "service_clients"
	ClientKey            = "client"
	ConnectorCaptureKey  = "connector_capture"
	SSOKey               = "sso"
	DefaultRoleMemberKey = "default_role_member"
	DefaultRoleAdminKey  = "default_role_admin"
)

// ClientSettings are what Ant Code reads from GET /v1/client-config. Empty values leave the
// app's own defaults in place. The app applies them itself, so they are company policy for
// people using the official build, not a security boundary: the gateway still enforces
// models, rates, budgets and logging.
type ClientSettings struct {
	// DefaultModel is the alias new chats start with, when the person may use it.
	DefaultModel string `json:"default_model"`
	// DefaultMode is the permission mode new chats start in; MaxMode the least restrictive one
	// a person may switch to. Modes from most to least restrictive: plan, default, accept-edits, auto.
	DefaultMode string `json:"default_mode"`
	MaxMode     string `json:"max_mode"`
	// MaxSteps caps the agent's steps per turn; 0 leaves the app default.
	MaxSteps int `json:"max_steps"`
	// DenyRules are added to every person's deny rules, e.g. "read(**/.env)" or "shell(curl *)".
	DenyRules []string `json:"deny_rules"`
	// Instructions are appended to the system prompt of every chat.
	Instructions string `json:"instructions"`
	// Notice is shown to people when they sign in, e.g. what is recorded and who can read it.
	Notice string `json:"notice"`
}

// Settings are the values set in the Admin UI. Lists add to the operator config rather than
// replace it, so config (for example owner_subjects) always remains a way back in.
type Settings struct {
	CaptureEncryption bool `json:"capture_encryption"`
	// RetentionDays overrides capture.retention_days for new requests; 0 means the config value.
	RetentionDays  int            `json:"retention_days"`
	OwnerGroups    []string       `json:"owner_groups"`
	AdminGroups    []string       `json:"admin_groups"`
	PayloadGroups  []string       `json:"payload_groups"`
	ToolGroups     []string       `json:"tool_groups"`
	ServiceClients []string       `json:"service_clients"`
	Client         ClientSettings `json:"client"`
	// ConnectorCapture stores connector tool arguments and results with each /v1/mcp call
	// (sealed when capture_encryption is on). Off by default: only who called what, and the outcome.
	ConnectorCapture bool `json:"connector_capture"`
	// DefaultDriveLabel is the worker label everyone may drive without a grant (docs/worker-link.md, section 7).
	DefaultDriveLabel string `json:"default_drive_label"`
	// SSO is the identity-provider connection an Owner set in the Admin UI. Each field that is set
	// replaces the config value; the rest still come from the config file (see docs/sso-setup.md).
	SSO SSOSettings `json:"sso"`
	// DefaultRoleMember and DefaultRoleAdmin are the user roles for a person who has none, for everyone
	// else and for those who are Owner or Admin of queen. Empty means the built-in `reader`.
	DefaultRoleMember string `json:"default_role_member"`
	DefaultRoleAdmin  string `json:"default_role_admin"`
}

// captureEncryptedSQL is the current capture mode as an SQL expression: on unless an
// Owner turned it off. It is evaluated inside the INSERT of each request, so a request's
// mode is fixed when it starts even if the setting changes while it streams.
const captureEncryptedSQL = `COALESCE((SELECT value = 'true'::jsonb FROM settings WHERE key = 'capture_encryption'), true)`

// retentionDaysSQL is the retention for a new request: the UI value, else the config value ($n).
func retentionDaysSQL(param string) string {
	return `COALESCE((SELECT (value)::int FROM settings WHERE key = 'retention_days'), ` + param + `)`
}

// How long Settings may serve a cached copy. Role checks run on every SSO request, so they are
// not read from PostgreSQL each time; a change made on another instance shows within this delay.
const settingsTTL = 5 * time.Second

type settingsCache struct {
	mu   sync.Mutex
	at   time.Time
	data Settings
}

// Settings returns the UI settings, with defaults for those never set.
func (s *Store) Settings(ctx context.Context) (Settings, error) {
	c := &s.settings
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.at.IsZero() && time.Since(c.at) < settingsTTL {
		return c.data, nil
	}
	rows, e := s.DB.Query(ctx, `SELECT key, value FROM settings`)
	if e != nil {
		return Settings{}, e
	}
	defer rows.Close()
	out := Settings{CaptureEncryption: true}
	for rows.Next() {
		var key string
		var raw []byte
		if e = rows.Scan(&key, &raw); e != nil {
			return Settings{}, e
		}
		var target any
		switch key {
		case CaptureEncryptionKey:
			target = &out.CaptureEncryption
		case RetentionDaysKey:
			target = &out.RetentionDays
		case OwnerGroupsKey:
			target = &out.OwnerGroups
		case AdminGroupsKey:
			target = &out.AdminGroups
		case PayloadGroupsKey:
			target = &out.PayloadGroups
		case ToolGroupsKey:
			target = &out.ToolGroups
		case ServiceClientsKey:
			target = &out.ServiceClients
		case ClientKey:
			target = &out.Client
		case ConnectorCaptureKey:
			target = &out.ConnectorCapture
		case DefaultDriveLabelKey:
			target = &out.DefaultDriveLabel
		case SSOKey:
			target = &out.SSO
		case DefaultRoleMemberKey:
			target = &out.DefaultRoleMember
		case DefaultRoleAdminKey:
			target = &out.DefaultRoleAdmin
		default:
			continue
		}
		if e = json.Unmarshal(raw, target); e != nil {
			return Settings{}, e
		}
	}
	if e = rows.Err(); e != nil {
		return Settings{}, e
	}
	c.data, c.at = out, time.Now()
	return out, nil
}

// SetSetting stores one setting. A nil value removes it, so the default applies again.
func (s *Store) SetSetting(ctx context.Context, key string, value any) error {
	var e error
	if value == nil {
		_, e = s.DB.Exec(ctx, `DELETE FROM settings WHERE key = $1`, key)
	} else {
		b, err := json.Marshal(value)
		if err != nil {
			return err
		}
		_, e = s.DB.Exec(ctx, `INSERT INTO settings(key, value) VALUES($1, $2)
ON CONFLICT(key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, key, b)
	}
	s.settings.mu.Lock()
	s.settings.at = time.Time{}
	s.settings.mu.Unlock()
	return e
}

// CaptureEncryption reports whether new requests have their payloads sealed (default true).
func (s *Store) CaptureEncryption(ctx context.Context) (bool, error) {
	v, e := s.Settings(ctx)
	return v.CaptureEncryption, e
}

// SetCaptureEncryption changes the mode for requests that start from now on.
func (s *Store) SetCaptureEncryption(ctx context.Context, on bool) error {
	return s.SetSetting(ctx, CaptureEncryptionKey, on)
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
