// Package mailer sends the e-mail an agent asks for. It is a policy in front of a transport.
//
// An agent that can send mail can also send data out, so the policy is strict and lives here, not in
// the agent: the sender address is fixed by the operator, every recipient must be in an allowed
// domain, and the number of recipients and the size are capped. Nothing in a message can add a header.
// SMTP is the main transport; the company's HTTP mail API is the alternative.
package mailer

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"unicode/utf8"
)

// Message is what an agent may choose. The sender is not part of it.
type Message struct {
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	Body    string   `json:"body"`
}

// Config is the operator's choice of transport and limits.
type Config struct {
	// Transport is "smtp" (the default) or "http".
	Transport string `yaml:"transport" json:"transport"`
	// From is the one sender address; an agent cannot choose another.
	From string `yaml:"from" json:"from"`
	// AllowedDomains are the recipient domains: "corp.example" matches that domain only,
	// "*.corp.example" its subdomains. An empty list lets nothing through.
	AllowedDomains []string `yaml:"allowed_domains" json:"allowed_domains"`
	// MaxRecipients caps one message (default 5).
	MaxRecipients int `yaml:"max_recipients" json:"max_recipients"`
	// AllowSendAsUser lets a message go out under the address of the person it is sent for, when
	// they ask for it (send_as_me), instead of From. Off by default: the mail server or API may only
	// accept registered senders, and mail in a person's name is the Owner's call.
	AllowSendAsUser bool `yaml:"allow_send_as_user" json:"allow_send_as_user"`
	// DefaultSender is who a message goes out as when the agent does not say: "system" (the default,
	// From) or "user" (the person it is sent for, where that is possible; From otherwise). It needs
	// allow_send_as_user. An agent can still ask for the other one in each message.
	DefaultSender string `yaml:"default_sender" json:"default_sender"`
	SMTP          SMTP   `yaml:"smtp" json:"smtp"`
	HTTP          HTTP   `yaml:"http" json:"http"`
}

const (
	defaultMaxRecipients = 5
	maxSubjectBytes      = 300
	maxBodyBytes         = 64 << 10
)

// Validate says what is wrong with the configuration, before anything is sent.
func (c Config) Validate() error {
	if _, _, e := cleanAddress(c.From); e != nil {
		return fmt.Errorf("email.from: %w", e)
	}
	if len(c.AllowedDomains) == 0 {
		return errors.New("email.allowed_domains must list at least one domain: an agent must not be able to mail anyone")
	}
	for _, d := range c.AllowedDomains {
		if strings.TrimSpace(d) == "" || strings.ContainsAny(d, " @/\r\n") {
			return fmt.Errorf("email.allowed_domains: %q is not a domain", d)
		}
	}
	switch c.DefaultSender {
	case "", "system":
	case "user":
		if !c.AllowSendAsUser {
			return errors.New(`email.default_sender "user" needs email.allow_send_as_user`)
		}
	default:
		return fmt.Errorf(`email.default_sender must be "system" or "user", not %q`, c.DefaultSender)
	}
	if c.MaxRecipients < 0 || c.MaxRecipients > 100 {
		return errors.New("email.max_recipients must be between 1 and 100")
	}
	switch c.transport() {
	case "smtp":
		return c.SMTP.validate()
	case "http":
		return c.HTTP.validate()
	default:
		return fmt.Errorf(`email.transport must be "smtp" or "http", not %q`, c.Transport)
	}
}

func (c Config) transport() string {
	if c.Transport == "" {
		return "smtp"
	}
	return c.Transport
}

// transport delivers a message the policy has already passed.
type transport interface {
	send(ctx context.Context, from string, m Message) error
}

// Mailer applies the policy and delivers through the chosen transport.
type Mailer struct {
	policy      Policy
	t           transport
	allowAsUser bool
	defaultUser bool
}

// New builds a Mailer from a valid configuration.
func New(c Config) (*Mailer, error) {
	if e := c.Validate(); e != nil {
		return nil, e
	}
	m := &Mailer{policy: Policy{From: c.From, AllowedDomains: c.AllowedDomains, MaxRecipients: c.MaxRecipients}, allowAsUser: c.AllowSendAsUser, defaultUser: c.AllowSendAsUser && c.DefaultSender == "user"}
	switch c.transport() {
	case "http":
		m.t = httpTransport{c.HTTP}
	default:
		t, e := newSMTP(c.SMTP)
		if e != nil {
			return nil, e
		}
		m.t = t
	}
	return m, nil
}

// Send checks the message against the policy and delivers it. A *PolicyError means the message was
// refused and nothing was sent; its text is safe to show to the agent.
func (m *Mailer) Send(ctx context.Context, msg Message) (Message, error) {
	return m.SendFor(ctx, msg, Options{})
}

// Options are what the gateway, not the agent, decides about one message.
type Options struct {
	// From sends the message under this address instead of the configured one. It is refused unless
	// allow_send_as_user is on and the address is a plain one in an allowed domain.
	From string
	// Footer is added under the body after the policy has checked it, so the agent cannot remove it
	// and it does not count against the size the agent may use.
	Footer string
}

// DefaultsToUser says whether a message goes out as the person it is sent for unless the agent asks
// for the company address.
func (m *Mailer) DefaultsToUser() bool { return m.defaultUser }

// CanSendAs says whether a message may go out under addr: sending as a person is on, and the address
// is a plain one in an allowed domain.
func (m *Mailer) CanSendAs(addr string) bool {
	if !m.allowAsUser {
		return false
	}
	_, domain, e := cleanAddress(addr)
	return e == nil && domainAllowed(domain, m.policy.AllowedDomains)
}

// AllowsSendAsUser says whether a message may go out under the address of the person it is sent for.
func (m *Mailer) AllowsSendAsUser() bool { return m.allowAsUser }

// SendFor is Send with Options.
func (m *Mailer) SendFor(ctx context.Context, msg Message, o Options) (Message, error) {
	checked, e := m.policy.Check(msg)
	if e != nil {
		return Message{}, e
	}
	from := m.policy.From
	if o.From != "" {
		if !m.allowAsUser {
			return Message{}, refuse("sending in a person's own name is not enabled")
		}
		addr, domain, e := cleanAddress(o.From)
		if e != nil || !domainAllowed(domain, m.policy.AllowedDomains) {
			return Message{}, refuse("your address is not one this service may send as")
		}
		from = addr
	}
	if o.Footer != "" {
		checked.Body += "\n\n-- \n" + o.Footer + "\n"
	}
	if e = m.t.send(ctx, from, checked); e != nil {
		return Message{}, fmt.Errorf("the mail could not be sent: %w", e)
	}
	return checked, nil
}

// From is the sender address every message goes out under.
func (m *Mailer) From() string { return m.policy.From }

// Policy is what a message must satisfy.
type Policy struct {
	From           string
	AllowedDomains []string
	MaxRecipients  int
}

// PolicyError is a refusal with a reason for the agent.
type PolicyError struct{ Reason string }

func (e *PolicyError) Error() string { return e.Reason }

func refuse(format string, a ...any) error { return &PolicyError{Reason: fmt.Sprintf(format, a...)} }

// Check returns the message cleaned up (trimmed, recipients lower-cased in the domain and without
// duplicates), or a *PolicyError.
func (p Policy) Check(m Message) (Message, error) {
	limit := p.MaxRecipients
	if limit <= 0 {
		limit = defaultMaxRecipients
	}
	if len(m.To) == 0 {
		return Message{}, refuse("there is no recipient")
	}
	if len(m.To) > limit {
		return Message{}, refuse("%d recipients; at most %d are allowed in one message", len(m.To), limit)
	}
	out := Message{}
	seen := map[string]bool{}
	for _, raw := range m.To {
		addr, domain, e := cleanAddress(raw)
		if e != nil {
			return Message{}, refuse("recipient %q is not a plain e-mail address (%v)", clip(raw), e)
		}
		if !domainAllowed(domain, p.AllowedDomains) {
			return Message{}, refuse("recipient %s is not in an allowed domain", addr)
		}
		// One mailbox gets one copy: local parts are case-insensitive in practice.
		if key := strings.ToLower(addr); !seen[key] {
			seen[key] = true
			out.To = append(out.To, addr)
		}
	}
	subject := strings.TrimSpace(m.Subject)
	switch {
	case subject == "":
		return Message{}, refuse("the subject is empty")
	case len(subject) > maxSubjectBytes:
		return Message{}, refuse("the subject is longer than %d bytes", maxSubjectBytes)
	case !utf8.ValidString(subject) || strings.ContainsFunc(subject, isControl):
		return Message{}, refuse("the subject must be one line of text")
	}
	out.Subject = subject
	switch {
	case strings.TrimSpace(m.Body) == "":
		return Message{}, refuse("the body is empty")
	case len(m.Body) > maxBodyBytes:
		return Message{}, refuse("the body is longer than %d bytes", maxBodyBytes)
	case !utf8.ValidString(m.Body) || strings.ContainsRune(m.Body, 0):
		return Message{}, refuse("the body must be text")
	}
	out.Body = m.Body
	return out, nil
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

func clip(s string) string {
	if r := []rune(s); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return s
}

// cleanAddress accepts only a bare address ("a@corp.example"): no name, no quotes, no comments, no
// control characters, ASCII only. It returns the address with its domain lower-cased, and the domain.
func cleanAddress(s string) (addr, domain string, err error) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 254 {
		return "", "", errors.New("empty or too long")
	}
	for _, r := range s {
		if r > 0x7e || isControl(r) || r == ' ' {
			return "", "", errors.New("it has spaces, control or non-ASCII characters")
		}
	}
	a, e := mail.ParseAddress(s)
	if e != nil || a.Name != "" || a.Address != s {
		return "", "", errors.New("it is not of the form name@domain")
	}
	at := strings.LastIndex(s, "@")
	if at <= 0 || at == len(s)-1 || !strings.Contains(s[at+1:], ".") {
		return "", "", errors.New("it is not of the form name@domain")
	}
	domain = strings.ToLower(s[at+1:])
	return s[:at] + "@" + domain, domain, nil
}

func domainAllowed(domain string, allowed []string) bool {
	for _, a := range allowed {
		a = strings.ToLower(strings.TrimSpace(a))
		switch {
		case a == "":
		case strings.HasPrefix(a, "*."):
			if suffix := a[1:]; strings.HasSuffix(domain, suffix) && len(domain) > len(suffix) {
				return true
			}
		case domain == a:
			return true
		}
	}
	return false
}
