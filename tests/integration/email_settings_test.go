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
	owner := m.sign(t, map[string]any{"sub": "olivia", "email": "olivia@example.test", "groups": []string{"org-owners"}})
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
	if s != 200 || !strings.Contains(string(bb), `"ok":false`) || !strings.Contains(string(bb), "mail policy") || api.count() != 2 {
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
