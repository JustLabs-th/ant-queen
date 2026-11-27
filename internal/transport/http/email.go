package httptransport

import (
	"errors"
	"net/http"
	"strings"

	"ant-queen/internal/gateway"
	"ant-queen/internal/identity"
	"ant-queen/internal/mailer"
)

type emailSMTPView struct {
	Host               string `json:"host"`
	Port               int    `json:"port"`
	TLS                string `json:"tls"`
	Username           string `json:"username"`
	HelloName          string `json:"hello_name"`
	PasswordConfigured bool   `json:"password_configured"`
}

type emailHTTPView struct {
	URL             string `json:"url"`
	TokenConfigured bool   `json:"token_configured"`
}

// emailSettingsView is the mail configuration as a browser may see it: never a password or token.
type emailSettingsView struct {
	Transport      string   `json:"transport"`
	From           string   `json:"from"`
	AllowedDomains []string `json:"allowed_domains"`
	MaxRecipients  int      `json:"max_recipients"`
	// AllowSendAsUser lets a message go out under the address of the person it is sent for.
	AllowSendAsUser bool `json:"allow_send_as_user"`
	// DefaultSender is who a message goes out as when the agent does not say: "system" or "user".
	DefaultSender string        `json:"default_sender"`
	SMTP          emailSMTPView `json:"smtp"`
	HTTP          emailHTTPView `json:"http"`
}

func viewOf(c mailer.Config) emailSettingsView {
	transport := c.Transport
	if transport == "" {
		transport = "smtp"
	}
	domains := c.AllowedDomains
	if domains == nil {
		domains = []string{}
	}
	max := c.MaxRecipients
	if max == 0 {
		max = 5
	}
	defaultSender := c.DefaultSender
	if defaultSender == "" || !c.AllowSendAsUser {
		defaultSender = "system"
	}
	tls := c.SMTP.TLS
	if tls == "" {
		tls = "starttls"
	}
	return emailSettingsView{
		Transport: transport, From: c.From, AllowedDomains: domains, MaxRecipients: max, AllowSendAsUser: c.AllowSendAsUser, DefaultSender: defaultSender,
		SMTP: emailSMTPView{Host: c.SMTP.Host, Port: c.SMTP.Port, TLS: tls, Username: c.SMTP.Username, HelloName: c.SMTP.HelloName, PasswordConfigured: c.SMTP.Password != ""},
		HTTP: emailHTTPView{URL: c.HTTP.URL, TokenConfigured: c.HTTP.Token != ""},
	}
}

type emailStatus struct {
	// Source is "config" (the configuration file, read-only here), "ui" (saved on this page) or "none".
	Source string `json:"source"`
	// Active says whether the email tool is on right now.
	Active bool `json:"active"`
	// Enabled is the switch of settings saved here; it is true for the file.
	Enabled bool `json:"enabled"`
	// Error says why settings that exist cannot be used.
	Error    string             `json:"error,omitempty"`
	Settings *emailSettingsView `json:"settings"`
}

func (a *Admin) emailStatus(r *http.Request) (emailStatus, error) {
	state := a.Mail.Current(r.Context())
	out := emailStatus{Source: state.Source, Active: state.Mailer != nil, Enabled: state.Enabled}
	if state.Err != nil {
		out.Error = state.Err.Error()
	}
	switch state.Source {
	case gateway.MailFromConfig:
		v := viewOf(*a.Config.Email)
		out.Settings = &v
	case gateway.MailFromUI:
		saved, e := a.Store.EmailSettings(r.Context())
		if e != nil {
			return out, e
		}
		if saved != nil {
			v := viewOf(saved.Config)
			out.Settings, out.Enabled = &v, saved.Enabled
		}
	}
	return out, nil
}

// Email shows the mail settings in force (Admin).
func (a *Admin) Email(w http.ResponseWriter, r *http.Request) {
	out, e := a.emailStatus(r)
	if e != nil {
		http.Error(w, "email settings unavailable", 503)
		return
	}
	respond(w, out)
}

// secret decides what a password or token becomes: nil keeps the stored one, "" removes it.
func secret(in *string, stored string) string {
	if in == nil {
		return stored
	}
	return strings.TrimSpace(*in)
}

// PutEmail saves the mail settings (Owner). They apply only when the configuration file has no
// email section; the file stays the way to pin them.
func (a *Admin) PutEmail(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled         *bool    `json:"enabled"`
		Transport       string   `json:"transport"`
		From            string   `json:"from"`
		AllowedDomains  []string `json:"allowed_domains"`
		MaxRecipients   int      `json:"max_recipients"`
		AllowSendAsUser bool     `json:"allow_send_as_user"`
		DefaultSender   string   `json:"default_sender"`
		SMTP            struct {
			Host      string  `json:"host"`
			Port      int     `json:"port"`
			TLS       string  `json:"tls"`
			Username  string  `json:"username"`
			HelloName string  `json:"hello_name"`
			Password  *string `json:"password"`
		} `json:"smtp"`
		HTTP struct {
			URL   string  `json:"url"`
			Token *string `json:"token"`
		} `json:"http"`
	}
	if !decode(w, r, &in) {
		return
	}
	if a.Config.Email != nil {
		http.Error(w, "the email section of the configuration file is in force; change it there, or remove it to use these settings", 409)
		return
	}
	var stored mailer.Config
	if saved, e := a.Store.EmailSettings(r.Context()); e != nil {
		http.Error(w, "email settings unavailable", 503)
		return
	} else if saved != nil {
		stored = saved.Config
	}
	var domains []string
	seen := map[string]bool{}
	for _, d := range in.AllowedDomains {
		d = strings.ToLower(strings.TrimSpace(d))
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		domains = append(domains, d)
	}
	if len(domains) > 100 {
		http.Error(w, "at most 100 allowed domains", 400)
		return
	}
	c := mailer.Config{
		Transport:       strings.TrimSpace(in.Transport),
		From:            strings.TrimSpace(in.From),
		AllowedDomains:  domains,
		MaxRecipients:   in.MaxRecipients,
		AllowSendAsUser: in.AllowSendAsUser,
		DefaultSender:   strings.TrimSpace(in.DefaultSender),
		SMTP: mailer.SMTP{
			Host: strings.TrimSpace(in.SMTP.Host), Port: in.SMTP.Port, TLS: strings.TrimSpace(in.SMTP.TLS),
			Username: strings.TrimSpace(in.SMTP.Username), HelloName: strings.TrimSpace(in.SMTP.HelloName),
			Password: secret(in.SMTP.Password, stored.SMTP.Password),
		},
		HTTP: mailer.HTTP{URL: strings.TrimSpace(in.HTTP.URL), Token: secret(in.HTTP.Token, stored.HTTP.Token)},
	}
	for _, s := range []string{c.From, c.SMTP.Host, c.SMTP.Username, c.SMTP.HelloName, c.HTTP.URL, c.SMTP.Password, c.HTTP.Token} {
		if len(s) > 1024 || strings.ContainsAny(s, "\r\n") {
			http.Error(w, "a field is too long or has a line break", 400)
			return
		}
	}
	// Only the chosen transport is checked, and only it is kept: what was typed for the other one
	// (a half-filled form, an old password) is not stored.
	switch c.Transport {
	case "", "smtp":
		c.Transport, c.HTTP = "smtp", mailer.HTTP{}
	case "http":
		c.SMTP = mailer.SMTP{TLS: "starttls"}
	}
	if e := c.Validate(); e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if !a.audit(w, r, "email.put", c.Transport+" "+c.From) {
		return
	}
	if e := a.Store.PutEmailSettings(r.Context(), enabled, c); e != nil {
		http.Error(w, "email settings were not saved", 503)
		return
	}
	a.Mail.Refresh()
	out, e := a.emailStatus(r)
	if e != nil {
		http.Error(w, "email settings unavailable", 503)
		return
	}
	respond(w, out)
}

// DeleteEmail removes the saved mail settings and their secrets (Owner).
func (a *Admin) DeleteEmail(w http.ResponseWriter, r *http.Request) {
	if !a.audit(w, r, "email.delete", "") {
		return
	}
	if e := a.Store.DeleteEmailSettings(r.Context()); e != nil {
		http.Error(w, "email settings were not removed", 503)
		return
	}
	a.Mail.Refresh()
	out, e := a.emailStatus(r)
	if e != nil {
		http.Error(w, "email settings unavailable", 503)
		return
	}
	respond(w, out)
}

// TestEmail sends one test message to the signed-in Owner through the settings in force, so the
// whole path is tried: the policy, the transport and the mail server. With as_me the message goes out
// under the Owner's own address, as the email tool does for send_as_me. It answers 200 either way,
// with ok and the reason, because a failed test is a result, not an error of this request.
func (a *Admin) TestEmail(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AsMe bool `json:"as_me"`
	}
	if r.ContentLength != 0 && !decode(w, r, &in) {
		return
	}
	who := identity.From(r.Context())
	to := strings.TrimSpace(who.Email)
	if to == "" {
		http.Error(w, "your account has no e-mail address to send the test to", 400)
		return
	}
	state := a.Mail.Current(r.Context())
	if state.Mailer == nil {
		reason := "e-mail is not set up"
		switch {
		case state.Err != nil:
			reason = "the settings cannot be used: " + state.Err.Error()
		case state.Source != gateway.MailNone && !state.Enabled:
			reason = "e-mail is switched off"
		}
		respond(w, map[string]any{"ok": false, "error": reason})
		return
	}
	opts, why := gateway.MailOptions(r.Context(), a.Store, state.Mailer, &who.ID, &in.AsMe)
	if why != "" {
		respond(w, map[string]any{"ok": false, "error": why})
		return
	}
	if !a.audit(w, r, "email.test", map[bool]string{false: "system", true: "as_me"}[in.AsMe]) {
		return
	}
	sentFrom := state.Mailer.From()
	if opts.From != "" {
		sentFrom = opts.From
	}
	_, e := state.Mailer.SendFor(r.Context(), mailer.Message{
		To:      []string{to},
		Subject: "Ant Queen test e-mail",
		Body:    "This message was sent from Settings > Email in the Ant Queen admin console to check that mail works.\n",
	}, opts)
	var pe *mailer.PolicyError
	switch {
	case e == nil:
		respond(w, map[string]any{"ok": true, "to": to, "from": sentFrom})
	case errors.As(e, &pe):
		respond(w, map[string]any{"ok": false, "error": "refused by the mail policy: " + pe.Reason})
	default:
		respond(w, map[string]any{"ok": false, "error": e.Error()})
	}
}
