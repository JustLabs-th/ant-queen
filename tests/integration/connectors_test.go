package integration

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

const connectorSecret = "s3cret-connector-token-42"

// Connectors are stored with a sealed credential that no API, audit row or database column
// shows in plain text; names, kinds and URLs are validated; a granted connector cannot be deleted.
func TestConnectorStoreAndAdminAPI(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	put := func(name, body string) (int, string) {
		t.Helper()
		status, b, _ := f.call("PUT", "/admin/api/connectors/"+name, "", body, true)
		return status, string(b)
	}

	for name, body := range map[string]string{
		"a__b":  `{"url":"https://tools.example.com/mcp"}`,
		"a.b":   `{"url":"https://tools.example.com/mcp"}`,
		"-x":    `{"url":"https://tools.example.com/mcp"}`,
		"rag_":  `{"url":"https://tools.example.com/mcp"}`,
		"plain": `{"url":"http://tools.example.com/mcp"}`,
		"meta":  `{"url":"https://169.254.169.254/latest"}`,
		"lan":   `{"url":"https://192.168.100.25/mcp"}`,
		"creds": `{"url":"https://user:pw@tools.example.com/mcp"}`,
		"kind":  `{"kind":"stdio","url":"https://tools.example.com/mcp"}`,
	} {
		if status, b := put(name, body); status != 400 {
			t.Fatalf("%s %s accepted: %d %s", name, body, status, b)
		}
	}
	if status, b, _ := f.call("PUT", "/admin/api/connectors/rag", "", `{"url":"https://tools.example.com/mcp"}`, false); status != 403 {
		t.Fatalf("change without the admin header: %d %s", status, b)
	}

	status, b := put("rag", `{"url":"https://tools.example.com/mcp","credential":"`+connectorSecret+`"}`)
	if status != 200 || !strings.Contains(b, `"credential_configured":true`) || !strings.Contains(b, `"enabled":true`) || strings.Contains(b, connectorSecret) {
		t.Fatalf("create: %d %s", status, b)
	}
	if got, e := f.rt.Store.ConnectorCredential(ctx, "rag"); e != nil || got != connectorSecret {
		t.Fatalf("credential round trip: %q %v", got, e)
	}
	var sealed []byte
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT credential_sealed FROM connectors WHERE name='rag'`).Scan(&sealed); e != nil || bytes.Contains(sealed, []byte(connectorSecret)) {
		t.Fatalf("credential stored in plain text or missing: %v", e)
	}

	// Saving without a credential keeps it; disabling is stored.
	if status, b = put("rag", `{"url":"https://tools2.example.com/mcp","enabled":false}`); status != 200 || !strings.Contains(b, `"credential_configured":true`) || !strings.Contains(b, `"enabled":false`) {
		t.Fatalf("keep credential: %d %s", status, b)
	}
	if got, _ := f.rt.Store.ConnectorCredential(ctx, "rag"); got != connectorSecret {
		t.Fatal("credential lost when saving without one")
	}
	if status, b = put("other", `{"url":"https://other.example.com/mcp","credential":"x"}`); status != 200 {
		t.Fatalf("second connector: %d %s", status, b)
	}
	if status, b = put("other", `{"url":"https://other.example.com/mcp","credential":""}`); status != 200 || !strings.Contains(b, `"credential_configured":false`) {
		t.Fatalf("remove credential: %d %s", status, b)
	}

	status, list, _ := f.call("GET", "/admin/api/connectors", "", "", false)
	if status != 200 || !strings.Contains(string(list), `"name":"rag"`) || bytes.Contains(list, []byte(connectorSecret)) || bytes.Contains(list, []byte("credential_sealed")) {
		t.Fatalf("list: %d %s", status, list)
	}
	var leaked int
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE target LIKE '%'||$1||'%'`, connectorSecret).Scan(&leaked); e != nil || leaked != 0 {
		t.Fatalf("credential in the audit log: %d %v", leaked, e)
	}
	var audited int
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE action='connector.put'`).Scan(&audited); e != nil || audited != 4 {
		t.Fatalf("connector.put audit rows %d %v", audited, e)
	}

	// Policies may only grant connectors that exist, and a granted connector cannot be deleted.
	policy := func(connectors string) (int, string) {
		status, b, _ := f.call("PUT", "/admin/api/policies", "", `{"name":"llm-users","allowed_models":["fast"],"rpm":10,"concurrency":1,"allowed_connectors":`+connectors+`}`, true)
		return status, string(b)
	}
	if status, b = policy(`["nope"]`); status != 400 {
		t.Fatalf("unknown connector granted: %d %s", status, b)
	}
	if status, b = policy(`["rag"]`); status != 200 {
		t.Fatalf("grant: %d %s", status, b)
	}
	if status, b, _ := f.call("GET", "/admin/api/policies", "", "", false); status != 200 || !strings.Contains(string(b), `"allowed_connectors":["rag"]`) {
		t.Fatalf("policy list: %d %s", status, b)
	}
	if status, b, _ := f.call("DELETE", "/admin/api/connectors/rag", "", "", true); status != 409 {
		t.Fatalf("delete while granted: %d %s", status, b)
	}
	if status, b = policy(`[]`); status != 200 {
		t.Fatalf("revoke: %d %s", status, b)
	}
	if status, b, _ := f.call("DELETE", "/admin/api/connectors/rag", "", "", true); status != 204 {
		t.Fatalf("delete: %d %s", status, b)
	}
	if status, _, _ := f.call("DELETE", "/admin/api/connectors/rag", "", "", true); status != 404 {
		t.Fatalf("delete again: %d", status)
	}
}

// Only an Owner changes connectors; Admins and Viewers can read the list.
func TestConnectorsOwnerOnly(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	as := func(groups string) *http.Client {
		t.Helper()
		m.setSubject("sub" + strings.ReplaceAll(groups, "/", "-"))
		m.setGroups(groups)
		c, status := oidcLogin(t, f, m)
		if status != 303 {
			t.Fatal("login", status)
		}
		return c
	}
	do := func(c *http.Client, method, path, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, f.server.URL+path, strings.NewReader(body))
		req.Header.Set("X-Gateway-Admin", "1")
		resp, e := c.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	body := `{"url":"https://tools.example.com/mcp","credential":"` + connectorSecret + `"}`
	owner, admin, viewer := as("/org-owners"), as("/org-admins"), as("/llm-users")
	if status, b := do(admin, "PUT", "/admin/api/connectors/rag", body); status != 403 {
		t.Fatalf("admin created a connector: %d %s", status, b)
	}
	if status, b := do(owner, "PUT", "/admin/api/connectors/rag", body); status != 200 {
		t.Fatalf("owner: %d %s", status, b)
	}
	for _, c := range []*http.Client{admin, viewer} {
		if status, b := do(c, "GET", "/admin/api/connectors", ""); status != 200 || !strings.Contains(b, `"rag"`) || strings.Contains(b, connectorSecret) {
			t.Fatalf("read: %d %s", status, b)
		}
	}
	if status, b := do(viewer, "DELETE", "/admin/api/connectors/rag", ""); status != 403 {
		t.Fatalf("viewer deleted a connector: %d %s", status, b)
	}
}
