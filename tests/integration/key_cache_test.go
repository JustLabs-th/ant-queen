package integration

import (
	"context"
	"testing"
)

// A model call with an identity provider's token reuses what the token resolved to, so calls do not rewrite the
// person and their key each time; revoking the key still applies at once.
func TestIdPTokenCallsDoNotRewriteTheirKey(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	ctx := context.Background()
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	user := m.sign(t, map[string]any{"sub": "alice", "email": "alice@example.test", "azp": "ant-code", "groups": []string{"/llm-users"}})
	putPolicy(t, f, svc, "llm-users", `["fast"]`, 30, 2, 0)
	if status, body, _ := f.call("GET", "/v1/models", user, "", false); status != 200 {
		t.Fatalf("first call: %d %s", status, body)
	}
	versions := func() (key, person string) {
		t.Helper()
		if e := f.rt.Store.DB.QueryRow(ctx, `SELECT (SELECT xmin::text FROM api_keys WHERE prefix='sso'), (SELECT xmin::text FROM users WHERE subject='alice')`).Scan(&key, &person); e != nil {
			t.Fatal(e)
		}
		return key, person
	}
	keyBefore, personBefore := versions()
	for i := 0; i < 3; i++ {
		if status, body, _ := f.call("GET", "/v1/models", user, "", false); status != 200 {
			t.Fatalf("call %d: %d %s", i+2, status, body)
		}
	}
	if keyAfter, personAfter := versions(); keyAfter != keyBefore || personAfter != personBefore {
		t.Fatalf("repeat calls rewrote rows: key %s→%s, person %s→%s", keyBefore, keyAfter, personBefore, personAfter)
	}
	if _, e := f.rt.Store.DB.Exec(ctx, `UPDATE api_keys SET revoked_at=now() WHERE prefix='sso'`); e != nil {
		t.Fatal(e)
	}
	if status, _, _ := f.call("GET", "/v1/models", user, "", false); status != 403 {
		t.Fatalf("a revoked key must be refused at once, got %d", status)
	}
}
