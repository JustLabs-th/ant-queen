package gateway

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"ant-queen/internal/mailer"
	"ant-queen/internal/quota"
	"ant-queen/internal/store"
)

const (
	// EmailConnector is the name of the built-in connector that sends mail. Policies and keys grant it
	// like any other connector; it needs the email section of the configuration and cannot be created
	// or replaced from the admin API.
	EmailConnector = "email"
	emailSendTool  = EmailConnector + toolSep + "send"
)

// BuiltinConnectors are the connector names the gateway provides itself.
var BuiltinConnectors = []string{EmailConnector}

// emailOffered says whether this key sees the email tool: the operator configured mail, the key was
// granted it, and the company does not deny it.
func (g *Gateway) emailOffered(ctx context.Context, k store.Key, deny []string) bool {
	return slices.Contains(k.Connectors, EmailConnector) && !mcpDenied(deny, emailSendTool) && g.Mail.Current(ctx).Mailer != nil
}

func (g *Gateway) emailTool(ctx context.Context) map[string]any {
	from, asMe, byDefault := "", false, false
	if m := g.Mail.Current(ctx).Mailer; m != nil {
		from, asMe, byDefault = m.From(), m.AllowsSendAsUser(), m.DefaultsToUser()
	}
	props := map[string]any{
		"to":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Recipient addresses, plain name@domain."},
		"subject": map[string]any{"type": "string", "description": "One line."},
		"body":    map[string]any{"type": "string", "description": "Plain text."},
	}
	note := ""
	switch {
	case asMe && byDefault:
		props["send_as_me"] = map[string]any{"type": "boolean", "description": "Leave out for the normal case: the mail goes out under the user's own address. Pass false only when the user asked for the company address, or the mail is a notice from the company rather than from them."}
		note = " Unless send_as_me is false, it goes out under the user's own address, not the company address, so leave send_as_me out for the user's own mail, scheduled reports they asked for included."
	case asMe:
		props["send_as_me"] = map[string]any{"type": "boolean", "description": "Pass true to send under the user's own address. Do it when the user says the mail is from them (\"send it as me\", \"in my name\", \"from my address\") or it is their own message to someone, such as telling a colleague something on their behalf. Leave it out for a notice from the company."}
		note = " Without send_as_me it goes out from the company address; with send_as_me true it goes out under the user's own address."
	}
	return map[string]any{
		"name": emailSendTool,
		"description": "Send an e-mail from the company's address " + from + ". Only company addresses are accepted as recipients, " +
			"and the message goes out as plain text." + note + " Use it only when the user asked for an e-mail to be sent.",
		"inputSchema": map[string]any{
			"type":       "object",
			"required":   []string{"to", "subject", "body"},
			"properties": props,
		},
	}
}

// emailCall handles tools/call for email__send. The mail policy (recipients, size, sender) is in the
// mailer; here are the grant, the rate limit and the record of the call. A refusal by the policy is
// a tool error with its reason, so the model can fix the message; a transport failure says only that
// the mail was not sent.
func (g *Gateway) emailCall(ctx context.Context, w http.ResponseWriter, k store.Key, name string, args map[string]any, deny []string, record store.Request, started bool) (any, *rpcError) {
	refuse := func(status int, code string, err *rpcError) (any, *rpcError) {
		record.Status, record.Error = status, code
		g.logFinish(started, record)
		return nil, err
	}
	if !g.emailOffered(ctx, k, deny) || name != emailSendTool {
		// The same answer as for a connector that does not exist, so nothing can be probed.
		return refuse(403, "connector_not_allowed", &rpcError{-32602, "unknown tool or connector not available to you: " + name})
	}
	release, e := g.Quota.Acquire(ctx, k.ID, record.ID, k.RPM, k.Concurrency, g.Config.Connectors.WithDefaults().Timeout*3)
	if e != nil {
		if errors.Is(e, quota.ErrLimit) {
			w.Header().Set("Retry-After", "60")
			writeError(w, 429, "rate_limit", "Rate or concurrency limit exceeded")
			record.Status, record.Error = 429, "rate_limit"
			g.logFinish(started, record)
			return nil, &rpcError{429, "rate limited"}
		}
		return refuse(503, "quota_unavailable", &rpcError{-32603, "quota service unavailable"})
	}
	defer release()

	msg, asMe, bad := mailFromArgs(args)
	say := func(state string, status int, code, text string) (any, *rpcError) {
		record.State, record.Status, record.Error = state, status, code
		g.logFinish(started, record)
		return map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": code != ""}, nil
	}
	if bad != "" {
		return say("completed", 200, "mail_refused", "The mail was not sent: "+bad)
	}
	mail := g.Mail.Current(ctx).Mailer
	if mail == nil {
		return say("completed", 200, "mail_refused", "The mail was not sent: e-mail was switched off a moment ago.")
	}
	opts, why := MailOptions(ctx, g.Store, mail, k.Owner, asMe)
	if why != "" {
		return say("completed", 200, "mail_refused", "The mail was not sent: "+why)
	}
	sent, e := mail.SendFor(ctx, msg, opts)
	var pe *mailer.PolicyError
	switch {
	case errors.As(e, &pe):
		return say("completed", 200, "mail_refused", "The mail was not sent: "+pe.Reason)
	case e != nil:
		slog.Warn("mail not sent", "request_id", record.ID, "key_id", k.ID, "error", e)
		return say("failed", 502, "mail_failed", "The mail could not be sent. Try again later.")
	}
	// The addresses are personal data: the log keeps how many and to which domains, not who.
	slog.Info("mail sent", "request_id", record.ID, "key_id", k.ID, "recipients", len(sent.To), "domains", domainsOf(sent.To))
	return say("completed", 200, "", "The mail was sent to "+strings.Join(sent.To, ", ")+".")
}

// mailFromArgs reads the tool arguments strictly: a field of the wrong type is an error the model can
// read, not something to guess at.
func mailFromArgs(args map[string]any) (m mailer.Message, asMe *bool, bad string) {
	for key := range args {
		if key != "to" && key != "subject" && key != "body" && key != "send_as_me" {
			return m, nil, "unknown argument " + clipText(key) + "; use to, subject, body and send_as_me"
		}
	}
	if v, present := args["send_as_me"]; present {
		b, ok := v.(bool)
		if !ok {
			return m, nil, "send_as_me must be true or false"
		}
		asMe = &b
	}
	list, ok := args["to"].([]any)
	if !ok {
		return m, nil, "to must be a list of addresses"
	}
	for _, v := range list {
		s, ok := v.(string)
		if !ok {
			return m, nil, "to must be a list of addresses"
		}
		m.To = append(m.To, s)
	}
	var okS, okB bool
	m.Subject, okS = args["subject"].(string)
	m.Body, okB = args["body"].(string)
	if !okS || !okB {
		return m, nil, "subject and body must be text"
	}
	return m, asMe, ""
}

// MailOptions works out who a message goes out as, and the line written under it, for the person it
// is sent for (nil when no person is behind the call, as with a key that has no owner). A person's
// address is used only when their identity provider vouched for it; a refusal says why, for the agent.
func MailOptions(ctx context.Context, s *store.Store, m *mailer.Mailer, userID *string, asMe *bool) (mailer.Options, string) {
	var email string
	var verified bool
	if userID != nil && s != nil {
		if e, v, err := s.UserEmail(ctx, *userID); err == nil {
			email, verified = strings.TrimSpace(e), v
		}
	}
	if !verified {
		email = ""
	}
	opts := mailer.Options{Footer: "Sent by Ant Code."}
	if email != "" {
		opts.Footer = "Sent by Ant Code at the request of " + email + "."
	}
	// Asked for in this message, or the default when the agent says nothing. Only an explicit ask is
	// refused when it cannot be done; the default falls back to the company address.
	explicit := asMe != nil && *asMe
	if !explicit {
		if asMe == nil && m.DefaultsToUser() && m.CanSendAs(email) {
			opts.From = email
		}
		return opts, ""
	}
	switch {
	case !m.AllowsSendAsUser():
		return opts, "sending in the user's own name is not enabled; leave send_as_me out"
	case email == "":
		return opts, "the user's e-mail address is not known or not verified, so the mail cannot go out in their name; leave send_as_me out"
	}
	opts.From = email
	return opts, ""
}

func domainsOf(addrs []string) []string {
	var out []string
	for _, a := range addrs {
		if at := strings.LastIndex(a, "@"); at >= 0 && !slices.Contains(out, a[at+1:]) {
			out = append(out, a[at+1:])
		}
	}
	return out
}

func clipText(s string) string {
	if r := []rune(s); len(r) > 40 {
		return string(r[:40]) + "…"
	}
	return s
}
