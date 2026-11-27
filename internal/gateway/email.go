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
	from := ""
	if m := g.Mail.Current(ctx).Mailer; m != nil {
		from = m.From()
	}
	return g.emailToolFor(from)
}

func (g *Gateway) emailToolFor(from string) map[string]any {
	return map[string]any{
		"name": emailSendTool,
		"description": "Send an e-mail from the company's address " + from + ". Only company addresses are accepted as recipients, " +
			"and the message goes out as plain text. Use it only when the user asked for an e-mail to be sent.",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"to", "subject", "body"},
			"properties": map[string]any{
				"to":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Recipient addresses, plain name@domain."},
				"subject": map[string]any{"type": "string", "description": "One line."},
				"body":    map[string]any{"type": "string", "description": "Plain text."},
			},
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

	msg, bad := mailFromArgs(args)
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
	sent, e := mail.Send(ctx, msg)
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
func mailFromArgs(args map[string]any) (mailer.Message, string) {
	var m mailer.Message
	for key := range args {
		if key != "to" && key != "subject" && key != "body" {
			return m, "unknown argument " + clipText(key) + "; use to, subject and body"
		}
	}
	list, ok := args["to"].([]any)
	if !ok {
		return m, "to must be a list of addresses"
	}
	for _, v := range list {
		s, ok := v.(string)
		if !ok {
			return m, "to must be a list of addresses"
		}
		m.To = append(m.To, s)
	}
	var okS, okB bool
	m.Subject, okS = args["subject"].(string)
	m.Body, okB = args["body"].(string)
	if !okS || !okB {
		return m, "subject and body must be text"
	}
	return m, ""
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
