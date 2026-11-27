package integration

import (
	"net/http/httptest"
	"strings"
	"testing"

	"ant-queen/internal/config"
	"ant-queen/internal/mailer"
)

// Settings > Email: an Owner saves the mail settings in the Admin UI and the email tool follows,
// without a restart, with the token sealed and never shown again.
func TestEmailSettingsFromTheAdminUI(t *testing.T) {
	m := newOIDCMock(t)
	api := &mailAPI{}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	f := emailFixture(t, m, nil)
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	owner := m.sign(t, map[string]any{"sub": "olivia", "email": "olivia@example.test", "email_verified": true, "groups": []string{"org-owners"}})
	admin := m.sign(t, map[string]any{"sub": "adam", "email": "adam@example.test", "groups": []string{"org-admins"}})
	alice := m.sign(t, map[string]any{"sub": "alice", "email": "alice@example.test", "azp": "ant-code", "groups": []string{"/llm-users"}})

	get := func(tok string) (int, string) {
		s, b, _ := f.call("GET", "/admin/api/email", tok, "", true)
		return s, string(b)
	}
	put := func(tok, body string) (int, string) {
		s, b, _ := f.call("PUT", "/admin/api/email", tok, body, true)
		return s, string(b)
	}
	tools := func() string {
		_, _, raw := rpc(t, f, alice, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
		return raw
	}
	valid := func(extra string) string {
		return `{"transport":"http","from":"bot@corp.example","allowed_domains":["Corp.example","example.test"],"max_recipients":3,` +
			`"http":{"url":"` + srv.URL + `/api/email"` + extra + `}}`
	}
	if s, _, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"llm-users","allowed_models":["fast"],"rpm":100,"concurrency":4,"allowed_connectors":["email"]}`, false); s != 200 {
		t.Fatalf("policy: %d", s)
	}

	// Nothing saved: off, and everyone with Admin can see that.
	if s, b := get(admin); s != 200 || !strings.Contains(b, `"source":"none"`) || !strings.Contains(b, `"active":false`) {
		t.Fatalf("empty: %d %s", s, b)
	}
	if strings.Contains(tools(), "email__") {
		t.Fatal("the tool is offered before anything is set up")
	}

	// Only an Owner changes it; what is invalid is refused with the reason.
	if s, _ := put(admin, valid(`,"token":"`+mailToken+`"`)); s != 403 {
		t.Fatalf("an admin saved the settings: %d", s)
	}
	if s, b := put(owner, `{"transport":"http","from":"bot@corp.example","allowed_domains":[],"http":{"url":"`+srv.URL+`","token":"x"}}`); s != 400 || !strings.Contains(b, "allowed_domains") {
		t.Fatalf("no domains: %d %s", s, b)
	}
	if s, b := put(owner, valid("")); s != 400 || !strings.Contains(b, "token") {
		t.Fatalf("no token: %d %s", s, b)
	}
	if s, b := put(owner, `{"transport":"smtp","from":"bot@corp.example","allowed_domains":["corp.example"],"smtp":{"host":"smtp.corp.example","tls":"none","username":"u","password":"p"}}`); s != 400 {
		t.Fatalf("a password over a plain connection: %d %s", s, b)
	}

	// Saved: the tool appears at once and the token never comes back.
	s, b := put(owner, valid(`,"token":"`+mailToken+`"`))
	if s != 200 || !strings.Contains(b, `"source":"ui"`) || !strings.Contains(b, `"active":true`) || !strings.Contains(b, `"token_configured":true`) || strings.Contains(b, mailToken) {
		t.Fatalf("save: %d %s", s, b)
	}
	if !strings.Contains(b, `"corp.example","example.test"`) {
		t.Fatalf("domains were not cleaned: %s", b)
	}
	if s, b = get(admin); s != 200 || strings.Contains(b, mailToken) || !strings.Contains(b, `"token_configured":true`) {
		t.Fatalf("read back: %d %s", s, b)
	}
	if s, bb, _ := f.call("GET", "/admin/api/builtin-connectors", owner, "", true); s != 200 || !strings.Contains(string(bb), `"configured":true`) {
		t.Fatalf("builtin: %d %s", s, bb)
	}
	if raw := tools(); !strings.Contains(raw, "email__send") || !strings.Contains(raw, "bot@corp.example") {
		t.Fatalf("the tool is not offered: %s", raw)
	}
	send := func() string {
		_, res, raw := rpc(t, f, alice, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"email__send","arguments":{"to":["a@corp.example"],"subject":"hi","body":"there"}}}`)
		_ = res
		return raw
	}
	if raw := send(); !strings.Contains(raw, "The mail was sent to a@corp.example.") || api.count() != 1 || api.sent[0]["token"] != mailToken {
		t.Fatalf("send: %s (%d sent)", raw, api.count())
	}

	// A later save without the token keeps it; the test message goes to the Owner.
	if s, b = put(owner, valid("")); s != 200 || !strings.Contains(b, `"token_configured":true`) {
		t.Fatalf("keep token: %d %s", s, b)
	}
	s, bb, _ := f.call("POST", "/admin/api/email/test", owner, "", true)
	if s != 200 || !strings.Contains(string(bb), `"ok":true`) || api.count() != 2 || toJSON(api.sent[1]["toAddress"]) != `["olivia@example.test"]` || api.sent[1]["token"] != mailToken {
		t.Fatalf("test mail: %d %s (%d sent) %v", s, bb, api.count(), api.sent)
	}

	// In a person's own name: refused until the Owner allows it, then the test goes out as the Owner.
	s, bb, _ = f.call("POST", "/admin/api/email/test", owner, `{"as_me":true}`, true)
	if s != 200 || !strings.Contains(string(bb), `"ok":false`) || !strings.Contains(string(bb), "not enabled") || api.count() != 2 {
		t.Fatalf("as me while off: %d %s", s, bb)
	}
	if s, b = put(owner, strings.Replace(valid(""), `"max_recipients":3,`, `"max_recipients":3,"allow_send_as_user":true,`, 1)); s != 200 || !strings.Contains(b, `"allow_send_as_user":true`) {
		t.Fatalf("allow: %d %s", s, b)
	}
	s, bb, _ = f.call("POST", "/admin/api/email/test", owner, `{"as_me":true}`, true)
	if s != 200 || !strings.Contains(string(bb), `"ok":true`) || api.count() != 3 || api.sent[2]["fromAddress"] != "olivia@example.test" || !strings.Contains(api.sent[2]["body"].(string), "Sent by Ant Code at the request of olivia@example.test.") {
		t.Fatalf("as me: %d %s %v", s, bb, api.sent)
	}
	if s, b = put(owner, valid("")); s != 200 || strings.Contains(b, `"allow_send_as_user":true`) {
		t.Fatalf("allow was not switched off by a save without it: %d %s", s, b)
	}

	// The default sender: "user" needs the switch, and is shown back.
	userDefault := func(allow bool) string {
		return strings.Replace(valid(""), `"max_recipients":3,`, `"max_recipients":3,"allow_send_as_user":`+map[bool]string{true: "true", false: "false"}[allow]+`,"default_sender":"user",`, 1)
	}
	if s, b = put(owner, userDefault(false)); s != 400 || !strings.Contains(b, "default_sender") {
		t.Fatalf("default user without the switch: %d %s", s, b)
	}
	if s, b = put(owner, userDefault(true)); s != 200 || !strings.Contains(b, `"default_sender":"user"`) {
		t.Fatalf("default user: %d %s", s, b)
	}
	// The tests below use the company address, which the test buttons always ask for explicitly.
	s, bb, _ = f.call("POST", "/admin/api/email/test", owner, `{"as_me":false}`, true)
	if s != 200 || !strings.Contains(string(bb), `"ok":true`) || api.sent[api.count()-1]["fromAddress"] != "bot@corp.example" {
		t.Fatalf("test from the company address while the default is the person: %d %s", s, bb)
	}
	if s, b = put(owner, valid("")); s != 200 || strings.Contains(b, `"default_sender":"user"`) {
		t.Fatalf("default was kept without the switch: %d %s", s, b)
	}
	sentBefore := api.count()
	_ = sentBefore

	// A mail server that fails is a result of the test, without the token in it.
	api.mu.Lock()
	api.status = 500
	api.mu.Unlock()
	s, bb, _ = f.call("POST", "/admin/api/email/test", owner, "", true)
	if s != 200 || !strings.Contains(string(bb), `"ok":false`) || strings.Contains(string(bb), mailToken) {
		t.Fatalf("failing test: %d %s", s, bb)
	}
	api.mu.Lock()
	api.status = 0
	api.mu.Unlock()

	// An address outside the allowed domains is refused by the policy.
	if s, b = put(owner, `{"transport":"http","from":"bot@corp.example","allowed_domains":["corp.example"],"http":{"url":"`+srv.URL+`/api/email"}}`); s != 200 {
		t.Fatalf("narrow: %d %s", s, b)
	}
	s, bb, _ = f.call("POST", "/admin/api/email/test", owner, "", true)
	if s != 200 || !strings.Contains(string(bb), `"ok":false`) || !strings.Contains(string(bb), "mail policy") || api.count() != 4 {
		t.Fatalf("outside the domain: %d %s", s, bb)
	}

	// Switched off: no tool, and the test says why. Settings stay.
	if s, b = put(owner, `{"enabled":false,"transport":"http","from":"bot@corp.example","allowed_domains":["corp.example"],"http":{"url":"`+srv.URL+`/api/email"}}`); s != 200 || !strings.Contains(b, `"active":false`) || !strings.Contains(b, `"enabled":false`) {
		t.Fatalf("off: %d %s", s, b)
	}
	if strings.Contains(tools(), "email__") {
		t.Fatal("the tool is offered while switched off")
	}
	if _, bb, _ = f.call("POST", "/admin/api/email/test", owner, "", true); !strings.Contains(string(bb), "switched off") {
		t.Fatalf("test while off: %s", bb)
	}

	// Removed: the secrets are gone too.
	if s, bb, _ = f.call("DELETE", "/admin/api/email", owner, "", true); s != 200 || !strings.Contains(string(bb), `"source":"none"`) {
		t.Fatalf("delete: %d %s", s, bb)
	}
	var n int
	if e := f.rt.Store.DB.QueryRow(t.Context(), `SELECT count(*) FROM email_settings`).Scan(&n); e != nil || n != 0 {
		t.Fatalf("row left behind: %d %v", n, e)
	}
	if s, b = put(owner, `{"transport":"http","from":"bot@corp.example","allowed_domains":["corp.example"],"http":{"url":"`+srv.URL+`/api/email"}}`); s != 400 || !strings.Contains(b, "token") {
		t.Fatalf("a removed token came back: %d %s", s, b)
	}
}

// The configuration file wins: the page shows it and refuses to save over it.
func TestEmailSettingsFromTheConfigFileAreReadOnly(t *testing.T) {
	m := newOIDCMock(t)
	f := emailFixture(t, m, &config.Config{Email: &mailer.Config{
		Transport: "http", From: "bot@corp.example", AllowedDomains: []string{"corp.example"},
		HTTP: mailer.HTTP{URL: "http://mail.corp.example/api/email", Token: mailToken},
	}})
	owner := m.sign(t, map[string]any{"sub": "olivia", "email": "olivia@example.test", "groups": []string{"org-owners"}})
	s, b, _ := f.call("GET", "/admin/api/email", owner, "", true)
	if s != 200 || !strings.Contains(string(b), `"source":"config"`) || !strings.Contains(string(b), `"active":true`) || strings.Contains(string(b), mailToken) || !strings.Contains(string(b), `"token_configured":true`) {
		t.Fatalf("config view: %d %s", s, b)
	}
	if s, b, _ = f.call("PUT", "/admin/api/email", owner, `{"transport":"http","from":"x@corp.example","allowed_domains":["corp.example"],"http":{"url":"http://x.corp.example","token":"t"}}`, true); s != 409 {
		t.Fatalf("saved over the file: %d %s", s, b)
	}
}

// A person can ask for a mail in their own name when the operator allows it. The agent cannot name an
// address: it can only say "as me", and the gateway uses the address its identity provider vouched for.
func TestEmailInThePersonsOwnName(t *testing.T) {
	m := newOIDCMock(t)
	api := &mailAPI{}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	cfg := func(allow bool) *config.Config {
		return &config.Config{Email: &mailer.Config{
			Transport: "http", From: "bot@corp.example", AllowedDomains: []string{"corp.example", "example.test"}, AllowSendAsUser: allow,
			HTTP: mailer.HTTP{URL: srv.URL + "/api/email", Token: mailToken},
		}}
	}
	person := func(sub, email string, verified bool) string {
		return m.sign(t, map[string]any{"sub": sub, "email": email, "email_verified": verified, "azp": "ant-code", "groups": []string{"/llm-users"}})
	}
	setup := func(allow bool) *fixture {
		f := emailFixture(t, m, cfg(allow))
		svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
		if s, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"llm-users","allowed_models":["fast"],"rpm":100,"concurrency":4,"allowed_connectors":["email"]}`, false); s != 200 {
			t.Fatalf("policy: %d %s", s, b)
		}
		return f
	}
	send := func(f *fixture, tok, extra string) string {
		_, _, raw := rpc(t, f, tok, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"email__send","arguments":{"to":["a@corp.example"],"subject":"report","body":"all good"`+extra+`}}}`)
		return raw
	}
	carol := person("carol", "carol@example.test", true)
	dave := person("dave", "dave@example.test", false)
	eve := person("eve", "eve@elsewhere.test", true)

	f := setup(true)
	if _, _, raw := rpc(t, f, carol, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); !strings.Contains(raw, "send_as_me") {
		t.Fatalf("the option is not offered: %s", raw)
	}
	// The usual mail: from the company address, with a line saying who it was sent for.
	if raw := send(f, carol, ""); !strings.Contains(raw, "The mail was sent") || api.count() != 1 {
		t.Fatalf("plain: %s", raw)
	}
	got := api.sent[0]
	if got["fromAddress"] != "bot@corp.example" || !strings.HasSuffix(got["body"].(string), "\n\n-- \nSent by Ant Code at the request of carol@example.test.\n") {
		t.Fatalf("plain mail: %v", got)
	}
	// In her name.
	if raw := send(f, carol, `,"send_as_me":true`); !strings.Contains(raw, "The mail was sent") || api.count() != 2 || api.sent[1]["fromAddress"] != "carol@example.test" {
		t.Fatalf("as carol: %s %v", raw, api.sent)
	}
	// An address nobody vouched for, or outside the allowed domains, is not used; nothing is sent.
	for name, tok := range map[string]string{"unverified": dave, "outside the domains": eve} {
		if raw := send(f, tok, `,"send_as_me":true`); !strings.Contains(raw, `"isError":true`) || !strings.Contains(raw, "The mail was not sent") || api.count() != 2 {
			t.Errorf("%s: %s (%d sent)", name, raw, api.count())
		}
	}
	// She cannot pick an address, and the flag must be a boolean.
	for name, extra := range map[string]string{"a sender": `,"from":"ceo@corp.example"`, "text flag": `,"send_as_me":"yes"`} {
		if raw := send(f, carol, extra); !strings.Contains(raw, `"isError":true`) || api.count() != 2 {
			t.Errorf("%s: %s", name, raw)
		}
	}
	// An unverified person can still send the usual way; the line then names no one.
	if raw := send(f, dave, ""); !strings.Contains(raw, "The mail was sent") || api.count() != 3 || !strings.HasSuffix(api.sent[2]["body"].(string), "\n\n-- \nSent by Ant Code.\n") || strings.Contains(api.sent[2]["body"].(string), "dave@") {
		t.Fatalf("unverified, plain: %v", api.sent)
	}

	// Not allowed by the operator: not offered, and asking for it is refused.
	f = setup(false)
	if _, _, raw := rpc(t, f, carol, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); strings.Contains(raw, "send_as_me") {
		t.Fatalf("offered although off: %s", raw)
	}
	if raw := send(f, carol, `,"send_as_me":true`); !strings.Contains(raw, "not enabled") || api.count() != 3 {
		t.Fatalf("asked while off: %s (%d sent)", raw, api.count())
	}
}

// With default_sender "user", a mail goes out in the person's name unless the agent asks for the
// company address, and falls back to it (rather than failing) when the person's address cannot be used.
func TestEmailDefaultSenderIsThePerson(t *testing.T) {
	m := newOIDCMock(t)
	api := &mailAPI{}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	f := emailFixture(t, m, &config.Config{Email: &mailer.Config{
		Transport: "http", From: "bot@corp.example", AllowedDomains: []string{"corp.example", "example.test"},
		AllowSendAsUser: true, DefaultSender: "user",
		HTTP: mailer.HTTP{URL: srv.URL + "/api/email", Token: mailToken},
	}})
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	if s, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"llm-users","allowed_models":["fast"],"rpm":100,"concurrency":4,"allowed_connectors":["email"]}`, false); s != 200 {
		t.Fatalf("policy: %d %s", s, b)
	}
	person := func(sub, email string, verified bool) string {
		return m.sign(t, map[string]any{"sub": sub, "email": email, "email_verified": verified, "azp": "ant-code", "groups": []string{"/llm-users"}})
	}
	send := func(tok, extra string) string {
		_, _, raw := rpc(t, f, tok, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"email__send","arguments":{"to":["a@corp.example"],"subject":"hi","body":"there"`+extra+`}}}`)
		return raw
	}
	carol := person("carol", "carol@example.test", true)
	dave := person("dave", "dave@example.test", false)
	eve := person("eve", "eve@elsewhere.test", true)
	from := func() string { return api.sent[api.count()-1]["fromAddress"].(string) }

	if _, _, raw := rpc(t, f, carol, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); !strings.Contains(raw, "Unless send_as_me is false") {
		t.Fatalf("the tool does not say what the default is: %s", raw)
	}
	if raw := send(carol, ""); !strings.Contains(raw, "The mail was sent") || from() != "carol@example.test" {
		t.Fatalf("default: %s %v", raw, api.sent)
	}
	if raw := send(carol, `,"send_as_me":false`); !strings.Contains(raw, "The mail was sent") || from() != "bot@corp.example" {
		t.Fatalf("asked for the company address: %s %v", raw, api.sent)
	}
	if raw := send(carol, `,"send_as_me":true`); !strings.Contains(raw, "The mail was sent") || from() != "carol@example.test" {
		t.Fatalf("asked for the person: %s %v", raw, api.sent)
	}
	// An address that cannot be used: the default falls back to the company address, an explicit ask is refused.
	for name, tok := range map[string]string{"unverified": dave, "outside the domains": eve} {
		n := api.count()
		if raw := send(tok, ""); !strings.Contains(raw, "The mail was sent") || api.count() != n+1 || from() != "bot@corp.example" {
			t.Errorf("%s, default: %s (from %s)", name, raw, from())
		}
		if raw := send(tok, `,"send_as_me":true`); !strings.Contains(raw, `"isError":true`) || api.count() != n+1 {
			t.Errorf("%s, asked: %s", name, raw)
		}
	}
}
