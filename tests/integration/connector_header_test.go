package integration

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// apiKeyMCP accepts only "ApiKey: <key>" (as Homarr does) and records what it saw.
func apiKeyMCP(key string, sawBearer *atomic.Bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			sawBearer.Store(true)
		}
		if r.Method == http.MethodDelete {
			return
		}
		if r.Header.Get("ApiKey") != key {
			http.Error(w, "unauthorized", 401)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.ID) == 0 {
			w.WriteHeader(202)
			return
		}
		var result any = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "serverInfo": map[string]any{"name": "board"}}
		switch req.Method {
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "board_all", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			result = map[string]any{"content": []map[string]any{{"type": "text", "text": "boards listed"}}}
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(b)
	})
}

func TestSharedConnectorWithCustomAuthHeader(t *testing.T) {
	m := newOIDCMock(t)
	f := mcpFixture(t, m)
	var sawBearer atomic.Bool
	key := "abc123.secret-key-must-not-leak"
	srv := httptest.NewServer(apiKeyMCP(key, &sawBearer))
	t.Cleanup(srv.Close)
	owner := m.sign(t, map[string]any{"sub": "olivia", "email": "olivia@example.test", "groups": []string{"org-owners"}})
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	alice := m.sign(t, map[string]any{"sub": "alice", "email": "alice@example.test", "azp": "ant-code", "groups": []string{"/llm-users"}})
	put := func(body string) (int, string) {
		status, b, _ := f.call("PUT", "/admin/api/connectors/homarr", owner, body, true)
		return status, string(b)
	}

	for _, bad := range []string{"Host", "Content-Length", "Mcp-Session-Id", "Proxy-Authorization", "Api Key", "x:y"} {
		if status, b := put(`{"url":"` + srv.URL + `/api/mcp","auth_header":"` + bad + `","credential":"x"}`); status != 400 {
			t.Errorf("header %q accepted: %d %s", bad, status, b)
		}
	}
	// "Authorization" is the default and is stored as such (empty).
	if status, b := put(`{"url":"` + srv.URL + `/api/mcp","auth_header":"authorization","credential":"x"}`); status != 200 || !strings.Contains(b, `"auth_header":""`) {
		t.Fatalf("authorization: %d %s", status, b)
	}
	status, b := put(`{"url":"` + srv.URL + `/api/mcp","auth_header":"ApiKey","credential":"` + key + `"}`)
	if status != 200 || !strings.Contains(b, `"auth_header":"ApiKey"`) || strings.Contains(b, key) {
		t.Fatalf("put: %d %s", status, b)
	}
	if status, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"llm-users","allowed_models":["fast"],"rpm":100,"concurrency":4,"allowed_connectors":["homarr"]}`, false); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}

	_, res, raw := rpc(t, f, alice, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if names := strings.Join(toolNames(res), ","); names != "homarr__board_all" {
		t.Fatalf("tools: %s", raw)
	}
	if _, _, raw = rpc(t, f, alice, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"homarr__board_all","arguments":{}}}`); !strings.Contains(raw, "boards listed") || strings.Contains(raw, key) {
		t.Fatalf("call: %s", raw)
	}
	if sawBearer.Load() {
		t.Fatal("the credential was also sent as Authorization")
	}
	// Per-user connectors ignore the header: their tokens always go as Bearer.
	if status, b = put(`{"url":"` + srv.URL + `/api/mcp","auth":"per_user","oauth_issuer":"` + m.server.URL + `","oauth_client_id":"c","auth_header":"ApiKey"}`); status != 200 || !strings.Contains(b, `"auth_header":""`) {
		t.Fatalf("per_user header: %d %s", status, b)
	}
}
