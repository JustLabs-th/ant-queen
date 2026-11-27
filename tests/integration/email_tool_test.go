package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"ant-queen/internal/config"
	"ant-queen/internal/mailer"
)

// mailAPI stands in for the company's mail API and keeps what it was asked to send.
type mailAPI struct {
	mu     sync.Mutex
	sent   []map[string]any
	status int
}

func (m *mailAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.status != 0 {
		http.Error(w, "boom: "+r.Header.Get("Content-Type")+" "+body["token"].(string), m.status)
		return
	}
	m.sent = append(m.sent, body)
	w.WriteHeader(200)
}

func (m *mailAPI) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sent)
}

func emailFixture(t *testing.T, m *oidcMock, mail *config.Config) *fixture {
	return newFixture(t, func(c *config.Config) {
		c.Auth = config.Auth{Mode: "oidc", Issuer: m.server.URL, ClientID: "gateway-test", ClientSecret: "secret", GroupsClaim: "groups", ServiceAudience: "gateway-test", OwnerGroups: []string{"org-owners"}, AdminGroups: []string{"org-admins"}, ServiceClients: []string{"ai-service"}}
		c.Connectors = config.Connectors{AllowInsecureLocalhost: true, Timeout: time.Second, MaxResponseBytes: 64 << 10}
		if mail != nil {
			c.Email = mail.Email
		}
	})
}

const mailToken = "mail-api-token-must-not-leak"

func TestEmailToolSendsWithinThePolicy(t *testing.T) {
	m := newOIDCMock(t)
	api := &mailAPI{}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	f := emailFixture(t, m, &config.Config{Email: &mailer.Config{
		Transport: "http", From: "bot@corp.example", AllowedDomains: []string{"corp.example"}, MaxRecipients: 2,
		HTTP: mailer.HTTP{URL: srv.URL + "/api/email", Token: mailToken},
	}})
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	owner := m.sign(t, map[string]any{"sub": "olivia", "email": "olivia@example.test", "groups": []string{"org-owners"}})
	alice := m.sign(t, map[string]any{"sub": "alice", "email": "alice@example.test", "azp": "ant-code", "groups": []string{"/llm-users"}})
	bob := m.sign(t, map[string]any{"sub": "bob", "email": "bob@example.test", "azp": "ant-code", "groups": []string{"/others"}})
	put := func(body string) int {
		status, b, _ := f.call("PUT", "/admin/api/policies", svc, body, false)
		if status != 200 {
			t.Logf("policy: %s", b)
		}
		return status
	}
	// The built-in connector can be granted without being stored; an unknown name still cannot.
	if s := put(`{"name":"llm-users","allowed_models":["fast"],"rpm":100,"concurrency":4,"allowed_connectors":["email"]}`); s != 200 {
		t.Fatalf("granting email: %d", s)
	}
	if s := put(`{"name":"others","allowed_models":["fast"],"rpm":100,"concurrency":4,"allowed_connectors":[]}`); s != 200 {
		t.Fatalf("policy: %d", s)
	}
	if s := put(`{"name":"bad","allowed_models":["fast"],"rpm":1,"concurrency":1,"allowed_connectors":["nope"]}`); s != 400 {
		t.Fatalf("an unknown connector was accepted: %d", s)
	}
	// Nothing stored can take the built-in name.
	if status, b, _ := f.call("PUT", "/admin/api/connectors/email", owner, `{"url":"https://example.test/mcp","credential":"x"}`, true); status != 400 {
		t.Fatalf("a connector named email was accepted: %d %s", status, b)
	}
	if status, b, _ := f.call("GET", "/admin/api/builtin-connectors", owner, "", true); status != 200 || !strings.Contains(string(b), `"name":"email"`) || !strings.Contains(string(b), `"configured":true`) {
		t.Fatalf("builtin list: %d %s", status, b)
	}

	call := func(tok, args string) (string, map[string]any) {
		_, res, raw := rpc(t, f, tok, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"email__send","arguments":`+args+`}}`)
		return raw, res
	}
	good := `{"to":["Somchai@CORP.example","somchai@corp.example"],"subject":"สรุป","body":"สวัสดีครับ"}`

	// Not granted: no tool, and a call answers like a tool that does not exist.
	if _, res, raw := rpc(t, f, bob, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); strings.Contains(raw, "email__") {
		t.Fatalf("an ungranted key sees the tool: %v", res)
	}
	if raw, _ := call(bob, good); !strings.Contains(raw, "unknown tool or connector not available") || api.count() != 0 {
		t.Fatalf("ungranted call: %s (%d sent)", raw, api.count())
	}

	// Granted: the tool is listed, with the fixed sender in its description.
	_, res, raw := rpc(t, f, alice, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if names := strings.Join(toolNames(res), ","); names != "email__send" || !strings.Contains(raw, "bot@corp.example") {
		t.Fatalf("tools: %s", raw)
	}
	raw, _ = call(alice, good)
	if !strings.Contains(raw, "The mail was sent to Somchai@corp.example.") || strings.Contains(raw, `"isError":true`) || strings.Contains(raw, mailToken) {
		t.Fatalf("send: %s", raw)
	}
	if api.count() != 1 {
		t.Fatalf("%d mails reached the API", api.count())
	}
	got := api.sent[0]
	if got["fromAddress"] != "bot@corp.example" || got["token"] != mailToken || got["subject"] != "สรุป" || toJSON(got["toAddress"]) != `["Somchai@corp.example"]` {
		t.Fatalf("what the API got: %v", got)
	}

	// What the policy refuses is reported to the model and never reaches the API.
	for name, args := range map[string]string{
		"outside the domain": `{"to":["x@evil.example"],"subject":"s","body":"b"}`,
		"too many":           `{"to":["a@corp.example","b@corp.example","c@corp.example"],"subject":"s","body":"b"}`,
		"header injection":   `{"to":["a@corp.example"],"subject":"s\r\nBcc: x@evil.example","body":"b"}`,
		"a sender":           `{"from":"ceo@corp.example","to":["a@corp.example"],"subject":"s","body":"b"}`,
		"a cc":               `{"to":["a@corp.example"],"cc":["x@evil.example"],"subject":"s","body":"b"}`,
		"to as text":         `{"to":"a@corp.example","subject":"s","body":"b"}`,
		"body as number":     `{"to":["a@corp.example"],"subject":"s","body":7}`,
		"no arguments":       `{}`,
	} {
		if raw, _ := call(alice, args); !strings.Contains(raw, `"isError":true`) || !strings.Contains(raw, "The mail was not sent") {
			t.Errorf("%s: %s", name, raw)
		}
	}
	if api.count() != 1 {
		t.Fatalf("a refused mail reached the API: %d", api.count())
	}

	// A failing mail API: the model is told it failed, not what the API said (it echoes the token here).
	api.mu.Lock()
	api.status = 500
	api.mu.Unlock()
	if raw, _ := call(alice, good); !strings.Contains(raw, `"isError":true`) || !strings.Contains(raw, "could not be sent") || strings.Contains(raw, mailToken) || strings.Contains(raw, "boom") {
		t.Fatalf("a failing API: %s", raw)
	}
}

func toJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// Without the email section the tool does not exist, even for a key that was granted it.
func TestEmailToolIsOffWithoutConfiguration(t *testing.T) {
	m := newOIDCMock(t)
	f := emailFixture(t, m, nil)
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	alice := m.sign(t, map[string]any{"sub": "alice", "email": "alice@example.test", "azp": "ant-code", "groups": []string{"/llm-users"}})
	if status, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"llm-users","allowed_models":["fast"],"rpm":100,"concurrency":4,"allowed_connectors":["email"]}`, false); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}
	if _, _, raw := rpc(t, f, alice, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); strings.Contains(raw, "email__") {
		t.Fatalf("the tool is offered: %s", raw)
	}
	if _, _, raw := rpc(t, f, alice, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"email__send","arguments":{"to":["a@corp.example"],"subject":"s","body":"b"}}}`); !strings.Contains(raw, "unknown tool or connector not available") {
		t.Fatalf("call: %s", raw)
	}
}
