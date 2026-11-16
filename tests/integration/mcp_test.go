package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ant-queen/internal/config"
	"ant-queen/internal/store"
)

// fakeMCP is a connector: an MCP server that checks the gateway's credential.
type fakeMCP struct {
	secret string
	sse    bool
	mode   string // "", "broken" or "slow"
	calls  atomic.Int64
	auth   atomic.Value
}

func (m *fakeMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.auth.Store(r.Header.Get("Authorization"))
	if m.mode == "broken" {
		http.Error(w, "down", 500)
		return
	}
	if m.mode == "slow" {
		time.Sleep(3 * time.Second)
	}
	if r.Method == http.MethodDelete {
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+m.secret {
		http.Error(w, "unauthorized", 401)
		return
	}
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if len(req.ID) == 0 {
		w.WriteHeader(202)
		return
	}
	var result any
	switch req.Method {
	case "initialize":
		w.Header().Set("Mcp-Session-Id", "s-1")
		result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "fake"}}
	case "tools/list":
		result = map[string]any{"tools": []map[string]any{
			{"name": "search", "description": "Search documents", "inputSchema": map[string]any{"type": "object"}},
			{"name": "get.doc", "description": "Read one document", "inputSchema": map[string]any{"type": "object"}},
		}}
	case "tools/call":
		m.calls.Add(1)
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.Name == "get.doc" {
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32001, "message": "document missing"}})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(b)
			return
		}
		result = map[string]any{"content": []map[string]any{{"type": "text", "text": fmt.Sprintf("%s found for %v", p.Name, p.Arguments["q"])}}}
	}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	if m.sse {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{}}\n\nevent: message\ndata: %s\n\n", b)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

func mcpFixture(t *testing.T, m *oidcMock) *fixture {
	return newFixture(t, func(c *config.Config) {
		c.Auth = config.Auth{Mode: "oidc", Issuer: m.server.URL, ClientID: "gateway-test", ClientSecret: "secret", GroupsClaim: "groups", ServiceAudience: "gateway-test", OwnerGroups: []string{"org-owners"}, AdminGroups: []string{"org-admins"}, ServiceClients: []string{"ai-service"}}
		c.Connectors = config.Connectors{AllowInsecureLocalhost: true, Timeout: time.Second, MaxResponseBytes: 64 << 10}
	})
}

func rpc(t *testing.T, f *fixture, tok, body string) (int, map[string]any, string) {
	t.Helper()
	status, b, _ := f.call("POST", "/v1/mcp", tok, body, false)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return status, out, string(b)
}

func toolNames(res map[string]any) []string {
	var names []string
	r, _ := res["result"].(map[string]any)
	tools, _ := r["tools"].([]any)
	for _, x := range tools {
		names = append(names, x.(map[string]any)["name"].(string))
	}
	return names
}

func TestMCPGathersAndForwardsConnectorTools(t *testing.T) {
	m := newOIDCMock(t)
	f := mcpFixture(t, m)
	ctx := context.Background()
	rag := &fakeMCP{secret: "rag-" + connectorSecret}
	docs := &fakeMCP{secret: "docs-" + connectorSecret, sse: true}
	broken := &fakeMCP{mode: "broken"}
	slow := &fakeMCP{secret: "x", mode: "slow"}
	upstreams := map[string]*fakeMCP{"rag": rag, "docs": docs, "broken": broken, "slow": slow, "jira": {secret: "j"}, "off": {secret: "o"}}
	for name, u := range upstreams {
		srv := httptest.NewServer(u)
		t.Cleanup(srv.Close)
		cred := u.secret
		if e := f.rt.Store.PutConnector(ctx, store.Connector{Name: name, Kind: "remote_mcp", URL: srv.URL + "/mcp", Enabled: name != "off"}, &cred); e != nil {
			t.Fatal(e)
		}
	}
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	user := m.sign(t, map[string]any{"sub": "alice", "email": "alice@example.test", "azp": "ant-code", "groups": []string{"/llm-users"}})
	if status, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"llm-users","allowed_models":["fast"],"rpm":100,"concurrency":4,"allowed_connectors":["rag","docs","broken","slow","off"]}`, false); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}

	// Transport basics.
	if status, _, _ := rpc(t, f, "", `{"jsonrpc":"2.0","id":1,"method":"ping"}`); status != 401 {
		t.Fatalf("anonymous: %d", status)
	}
	if status, _, _ := f.call("GET", "/v1/mcp", user, "", false); status != 405 {
		t.Fatalf("GET: %d", status)
	}
	if status, _, _ := rpc(t, f, user, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); status != 202 {
		t.Fatalf("notification: %d", status)
	}
	if _, res, raw := rpc(t, f, user, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t"}}}`); !strings.Contains(raw, `"protocolVersion":"2025-03-26"`) || !strings.Contains(raw, `"tools"`) {
		t.Fatalf("initialize: %v", res)
	}
	if _, _, raw := rpc(t, f, user, `{"jsonrpc":"2.0","id":2,"method":"resources/list"}`); !strings.Contains(raw, `-32601`) {
		t.Fatalf("unknown method: %s", raw)
	}

	// tools/list: granted and enabled connectors only; a broken or slow one is left out, not fatal.
	start := time.Now()
	_, res, raw := rpc(t, f, user, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	names := strings.Join(toolNames(res), ",")
	if names != "rag__search,rag__get_doc,docs__search,docs__get_doc" && names != "docs__search,docs__get_doc,rag__search,rag__get_doc" {
		t.Fatalf("tools: %s (%s)", names, raw)
	}
	if !strings.Contains(raw, `"ant-queen/unavailable":["broken","slow"]`) || time.Since(start) > 2500*time.Millisecond {
		t.Fatalf("unavailable connectors: %s after %v", raw, time.Since(start))
	}
	if strings.Contains(raw, connectorSecret) {
		t.Fatal("credential in tools/list")
	}

	// tools/call: forwarded with the server-side credential, JSON and SSE alike.
	for _, tool := range []string{"rag__search", "docs__search"} {
		_, res, raw = rpc(t, f, user, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"`+tool+`","arguments":{"q":"needle-arg"}}}`)
		if !strings.Contains(raw, `search found for needle-arg`) || strings.Contains(raw, connectorSecret) {
			t.Fatalf("%s: %s", tool, raw)
		}
	}
	if rag.auth.Load() != "Bearer rag-"+connectorSecret || docs.auth.Load() != "Bearer docs-"+connectorSecret {
		t.Fatal("connector did not receive its own credential")
	}
	// A tool error from the connector comes back as a tool result with isError.
	if _, _, raw = rpc(t, f, user, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"rag__get_doc","arguments":{}}}`); !strings.Contains(raw, `"isError":true`) || !strings.Contains(raw, "document missing") {
		t.Fatalf("tool error: %s", raw)
	}
	// A connector that is down answers as a tool error too.
	if _, _, raw = rpc(t, f, user, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"broken__search","arguments":{}}}`); !strings.Contains(raw, `"isError":true`) {
		t.Fatalf("broken connector: %s", raw)
	}

	// Not granted, disabled and unknown connectors are refused alike.
	before := upstreams["jira"].calls.Load() + upstreams["off"].calls.Load()
	for _, tool := range []string{"jira__search", "off__search", "nope__search", "nosep"} {
		if _, _, raw = rpc(t, f, user, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"`+tool+`","arguments":{}}}`); !strings.Contains(raw, `-32602`) {
			t.Fatalf("%s allowed: %s", tool, raw)
		}
	}
	if upstreams["jira"].calls.Load()+upstreams["off"].calls.Load() != before {
		t.Fatal("a refused call reached its connector")
	}

	// Company deny rules hide and refuse tools, by tool or by whole connector.
	if e := f.rt.Store.SetSetting(ctx, store.ClientKey, store.ClientSettings{DenyRules: []string{"mcp(rag__get_doc)", "mcp(docs)"}}); e != nil {
		t.Fatal(e)
	}
	_, res, _ = rpc(t, f, user, `{"jsonrpc":"2.0","id":8,"method":"tools/list"}`)
	if names = strings.Join(toolNames(res), ","); names != "rag__search" {
		t.Fatalf("after deny rules: %s", names)
	}
	for _, tool := range []string{"rag__get_doc", "docs__search"} {
		if _, _, raw = rpc(t, f, user, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"`+tool+`","arguments":{}}}`); !strings.Contains(raw, `-32602`) {
			t.Fatalf("%s not denied: %s", tool, raw)
		}
	}

	// Every call is logged by who, connector, tool and outcome, without its arguments or result.
	type row struct {
		model, provider, state, errorCode string
		status                            int
		encrypted                         bool
		id                                string
	}
	rows, e := f.rt.Store.DB.Query(ctx, `SELECT id,model,provider,state,http_status,error_code,encrypted FROM requests WHERE operation='mcp.tools_call' ORDER BY started_at`)
	if e != nil {
		t.Fatal(e)
	}
	var calls []row
	for rows.Next() {
		var r row
		if e := rows.Scan(&r.id, &r.model, &r.provider, &r.state, &r.status, &r.errorCode, &r.encrypted); e != nil {
			t.Fatal(e)
		}
		calls = append(calls, r)
	}
	rows.Close()
	// A name without "__" names no connector and is refused before it is logged.
	if len(calls) != 9 || calls[0].model != "rag__search" || calls[0].provider != "rag" || calls[0].state != "completed" || calls[2].errorCode != "tool_error" || calls[2].state != "completed" || calls[3].errorCode != "connector_failed" || calls[4].errorCode != "connector_not_allowed" || calls[5].errorCode != "connector_not_allowed" || calls[7].errorCode != "denied_by_policy" {
		t.Fatalf("call log: %+v", calls)
	}
	noArgs := func(id string, encrypted bool) {
		t.Helper()
		ev, e := f.rt.Store.DB.Query(ctx, `SELECT payload FROM capture_events WHERE request_id=$1`, id)
		if e != nil {
			t.Fatal(e)
		}
		defer ev.Close()
		for ev.Next() {
			var p []byte
			_ = ev.Scan(&p)
			plain, e := f.rt.Store.OpenCapture(p, id, encrypted)
			if e != nil {
				t.Fatal(e)
			}
			if bytes.Contains(plain, []byte("needle-arg")) || bytes.Contains(plain, []byte("found for")) {
				t.Fatalf("payload captured without the setting: %s", plain)
			}
		}
	}
	noArgs(calls[0].id, calls[0].encrypted)
	var leaked int
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT count(*) FROM requests WHERE error_code LIKE '%'||$1||'%' OR model LIKE '%'||$1||'%'`, connectorSecret).Scan(&leaked); e != nil || leaked != 0 {
		t.Fatalf("credential in the request log: %d %v", leaked, e)
	}
	var lists int
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT count(*) FROM requests WHERE operation='mcp.tools_list' AND error_code='connector_unavailable'`).Scan(&lists); e != nil || lists != 2 {
		t.Fatalf("tools/list log: %d %v", lists, e)
	}

	// With connector payload capture on, arguments and results are kept (sealed by default).
	if e := f.rt.Store.SetSetting(ctx, store.ConnectorCaptureKey, true); e != nil {
		t.Fatal(e)
	}
	_, _, _ = rpc(t, f, user, `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"rag__search","arguments":{"q":"captured-arg"}}}`)
	var id string
	var encrypted bool
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT id,encrypted FROM requests WHERE operation='mcp.tools_call' ORDER BY started_at DESC LIMIT 1`).Scan(&id, &encrypted); e != nil || !encrypted {
		t.Fatalf("captured call: %v encrypted=%v", e, encrypted)
	}
	var all []byte
	ev, _ := f.rt.Store.DB.Query(ctx, `SELECT payload FROM capture_events WHERE request_id=$1 ORDER BY id`, id)
	for ev.Next() {
		var p []byte
		_ = ev.Scan(&p)
		if bytes.Contains(p, []byte("captured-arg")) {
			t.Fatal("captured payload stored in plain text")
		}
		plain, _ := f.rt.Store.OpenCapture(p, id, true)
		all = append(all, plain...)
	}
	ev.Close()
	if !bytes.Contains(all, []byte("captured-arg")) || !bytes.Contains(all, []byte("search found for captured-arg")) {
		t.Fatalf("capture missing: %s", all)
	}

	// A user whose groups grant no connector sees none.
	other := m.sign(t, map[string]any{"sub": "bob", "azp": "ant-code", "groups": []string{"/other"}})
	if status, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"other","allowed_models":["fast"],"rpm":100,"concurrency":4}`, false); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}
	if _, res, raw = rpc(t, f, other, `{"jsonrpc":"2.0","id":11,"method":"tools/list"}`); len(toolNames(res)) != 0 || !strings.Contains(raw, `"tools":[]`) {
		t.Fatalf("ungranted user: %s", raw)
	}
	if _, _, raw = rpc(t, f, other, `{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"rag__search","arguments":{}}}`); !strings.Contains(raw, `-32602`) {
		t.Fatalf("ungranted call: %s", raw)
	}
}
