package integration

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

// Role mapping and retention set in the Admin UI add to the operator config: they take effect
// without a restart, only an Owner can change them, and clearing them falls back to the config.
func TestUISettingsAddRolesAndRetention(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	put := func(c *http.Client, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest("PUT", f.server.URL+"/admin/api/settings", strings.NewReader(body))
		req.Header.Set("X-Gateway-Admin", "1")
		resp, e := c.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	// Each group signs in as its own account, so one sign-in does not change another's role.
	role := func(groups string) (*http.Client, string) {
		t.Helper()
		m.setSubject("sub" + strings.ReplaceAll(groups, "/", "-"))
		m.setGroups(groups)
		c, status := oidcLogin(t, f, m)
		if status != 303 {
			t.Fatal("login", status)
		}
		_, body := me(t, f, c)
		return c, body
	}

	owner, body := role("/org-owners")
	if !strings.Contains(body, `"role":"owner"`) {
		t.Fatalf("owner from config: %s", body)
	}
	if _, body = role("/ui-admins"); !strings.Contains(body, `"role":"viewer"`) {
		t.Fatalf("ui-admins before the role: %s", body)
	}

	for _, bad := range []string{`{"retention_days":5000}`, `{"retention_days":-1}`, `{"admin_groups":["a"]}`, `{}`} {
		if code, b := put(owner, bad); code != 400 {
			t.Fatalf("%s accepted: %d %s", bad, code, b)
		}
	}
	code, b := put(owner, `{"retention_days":7}`)
	if code != 200 || !strings.Contains(b, `"retention_days":7`) || !strings.Contains(b, `"config":{`) {
		t.Fatalf("save: %d %s", code, b)
	}
	// Admin console access for a group is a role now: create it, then map the group to it.
	if code, b = ownerCall(t, f, owner, "PUT", "/admin/api/roles/ui-admin", `{"console":"admin"}`); code != 200 {
		t.Fatalf("create the role: %d %s", code, b)
	}
	if code, b = ownerCall(t, f, owner, "PUT", "/admin/api/role-groups", `{"name":"/ui-admins","roles":["ui-admin"]}`); code != 200 || !strings.Contains(b, `"name":"ui-admins"`) {
		t.Fatalf("map the group: %d %s", code, b)
	}
	var audited int
	if e := f.rt.Store.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_events WHERE action IN ('role.put','role.group','settings.retention_days')`).Scan(&audited); e != nil || audited != 3 {
		t.Fatalf("audit rows %d %v", audited, e)
	}

	uiAdmin, body := role("/ui-admins")
	if !strings.Contains(body, `"role":"admin"`) {
		t.Fatalf("ui-admins after the setting: %s", body)
	}
	if _, body = role("/org-admins"); !strings.Contains(body, `"role":"admin"`) {
		t.Fatalf("config admin group stopped working: %s", body)
	}
	if code, b = put(uiAdmin, `{"retention_days":1}`); code != 403 {
		t.Fatalf("an Admin changed settings: %d %s", code, b)
	}

	status, out, h := f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
	if status != 200 {
		t.Fatalf("%d %s", status, out)
	}
	var days float64
	if e := f.rt.Store.DB.QueryRow(context.Background(), `SELECT extract(epoch FROM expires_at-started_at)/86400 FROM requests WHERE id=$1`, h.Get("X-Request-ID")).Scan(&days); e != nil || days < 6.99 || days > 7.01 {
		t.Fatalf("retention %v days, want 7 (%v)", days, e)
	}

	// Cleared: back to the config alone.
	if code, b = ownerCall(t, f, owner, "PUT", "/admin/api/role-groups", `{"name":"ui-admins","roles":[]}`); code != 200 {
		t.Fatalf("unmap the group: %d %s", code, b)
	}
	if code, b = put(owner, `{"retention_days":0}`); code != 200 || !strings.Contains(b, `"retention_days":0`) {
		t.Fatalf("clear: %d %s", code, b)
	}
	if _, body = role("/ui-admins"); !strings.Contains(body, `"role":"viewer"`) {
		t.Fatalf("ui-admins after unmapping: %s", body)
	}
	status, out, h = f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false)
	if status != 200 {
		t.Fatalf("%d %s", status, out)
	}
	if e := f.rt.Store.DB.QueryRow(context.Background(), `SELECT extract(epoch FROM expires_at-started_at)/86400 FROM requests WHERE id=$1`, h.Get("X-Request-ID")).Scan(&days); e != nil || days < 29.99 || days > 30.01 {
		t.Fatalf("retention %v days after clearing, want the config's 30 (%v)", days, e)
	}
}
