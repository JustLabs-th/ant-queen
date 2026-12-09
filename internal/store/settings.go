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
	ServiceClientsKey    = "service_clients"
	ClientKey            = "client"
	ConnectorCaptureKey  = "connector_capture"
	SSOKey               = "sso"
	DefaultRoleKey       = "default_role"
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
	// Sandbox is the boundary shell commands run inside on everyone's computer: "" or "off" (none), "low" or
	// "appcontainer" (see ToolSpec.Sandbox). A tool set can ask for a stricter one, never a weaker one. The app
	// has no setting of its own for this: only the company decides.
	Sandbox string `json:"sandbox"`
	// SandboxOutside is whether a command may leave the sandbox: "ask" lets the person approve each one (to
	// install a program, say); "" or "never" refuses it. A tool set can refuse it where the company allows it.
	SandboxOutside string `json:"sandbox_outside"`
}

// Settings are the values set in the Admin UI. Lists add to the operator config rather than
// replace it, so config (for example owner_subjects) always remains a way back in. Who may enter the
// console and use tools is not here: roles decide it (roles.go).
type Settings struct {
	DronesPolicy      *DronesPolicyRelease `json:"-"`
	CaptureEncryption bool                 `json:"capture_encryption"`
	// RetentionDays overrides capture.retention_days for new requests; 0 means the config value.
	RetentionDays  int            `json:"retention_days"`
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
	// DefaultRole is the role for a person who has none from a group or by hand. Empty means such a person
	// gets nothing: no console, no tools.
	DefaultRole string `json:"default_role"`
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
		case ServiceClientsKey:
			target = &out.ServiceClients
		case dronesPolicyReleaseKey:
			target = &out.DronesPolicy
		case ClientKey:
			target = &out.Client
		case ConnectorCaptureKey:
			target = &out.ConnectorCapture
		case DefaultDriveLabelKey:
			target = &out.DefaultDriveLabel
		case SSOKey:
			target = &out.SSO
		case DefaultRoleKey:
			target = &out.DefaultRole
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
