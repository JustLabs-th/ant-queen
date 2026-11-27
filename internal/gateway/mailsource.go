package gateway

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"ant-queen/internal/mailer"
	"ant-queen/internal/store"
)

// How long stored mail settings are served from memory. Every gateway instance rereads them at this
// interval, so a change made in the Admin UI reaches all of them without a restart.
const mailSettingsTTL = 5 * time.Second

// Where the mail settings in force come from.
const (
	MailFromConfig = "config" // the email section of the configuration file
	MailFromUI     = "ui"     // saved in the Admin UI
	MailNone       = "none"
)

// MailSource decides which mailer the email connector uses: the configuration file when it has an
// email section (so the operator can always pin it), otherwise what an Owner saved in the Admin UI.
type MailSource struct {
	store *store.Store
	// fixed is built once from the file; fixedErr says why it is unusable.
	configured bool
	fixed      *mailer.Mailer
	fixedErr   error

	mu      sync.Mutex
	checked time.Time
	stamp   time.Time // updated_at of the stored row the cached mailer was built from
	cur     *mailer.Mailer
	err     error
	enabled bool
	has     bool
}

func NewMailSource(file *mailer.Config, s *store.Store) *MailSource {
	m := &MailSource{store: s}
	if file != nil {
		m.configured = true
		if fixed, e := mailer.New(*file); e != nil {
			m.fixedErr = e
			slog.Error("email is configured but unusable; the email tool is off", "error", e)
		} else {
			m.fixed = fixed
		}
	}
	return m
}

// MailState is what is in force right now.
type MailState struct {
	Source string
	// Mailer is nil when the tool is off: no settings, switched off, or unusable ones (Err says why).
	Mailer *mailer.Mailer
	// Enabled is false when stored settings exist but were switched off.
	Enabled bool
	Err     error
}

// Refresh makes the next lookup reread the stored settings, for the instance that just saved them.
func (m *MailSource) Refresh() {
	m.mu.Lock()
	m.checked = time.Time{}
	m.mu.Unlock()
}

// Current returns the mail settings in force.
func (m *MailSource) Current(ctx context.Context) MailState {
	if m == nil {
		return MailState{Source: MailNone}
	}
	if m.configured {
		return MailState{Source: MailFromConfig, Mailer: m.fixed, Enabled: true, Err: m.fixedErr}
	}
	if m.store == nil {
		return MailState{Source: MailNone}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.checked.IsZero() || time.Since(m.checked) >= mailSettingsTTL {
		saved, e := m.store.EmailSettings(ctx)
		switch {
		case e != nil:
			// Keep serving what worked: a database hiccup must not switch the tool off or on.
			slog.Warn("could not read the stored email settings", "error", e)
		case saved == nil:
			m.cur, m.err, m.enabled, m.has, m.stamp = nil, nil, false, false, time.Time{}
		case !m.has || !saved.UpdatedAt.Equal(m.stamp):
			m.has, m.enabled, m.stamp = true, saved.Enabled, saved.UpdatedAt
			m.cur, m.err = nil, nil
			if saved.Enabled {
				if m.cur, m.err = mailer.New(saved.Config); m.err != nil {
					slog.Error("the stored email settings are unusable; the email tool is off", "error", m.err)
				}
			}
		}
		if e == nil {
			m.checked = time.Now()
		}
	}
	if !m.has {
		return MailState{Source: MailNone}
	}
	return MailState{Source: MailFromUI, Mailer: m.cur, Enabled: m.enabled, Err: m.err}
}
