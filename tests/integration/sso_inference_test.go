package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"ant-queen/internal/store"
)

const policyJSON = `{"name":%q,"allowed_models":%s,"rpm":%d,"concurrency":%d,"monthly_budget_microusd":%d}`

func TestDesktopSSOSignInAppearsInPeople(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	user := m.sign(t, map[string]any{"sub": "desktop-user", "email": "desktop@example.test", "azp": "ant-code", "groups": []string{"/llm-users"}})
	// The desktop signs in at the IdP, then loads models with its access token.
	// It never visits the gateway's browser login callback.
	status, body, _ := f.call("GET", "/v1/models", user, "", false)
	if status != 403 || !strings.Contains(string(body), "no_access_policy") {
		t.Fatalf("new user must still need a policy: %d %s", status, body)
	}
	status, body, _ = f.call("GET", "/admin/api/users", svc, "", false)
	if status != 200 || !strings.Contains(string(body), `"subject":"desktop-user"`) || !strings.Contains(string(body), `"email":"desktop@example.test"`) {
		t.Fatalf("desktop user missing from People: %d %s", status, body)
	}
	var users []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &users); err != nil || len(users) != 1 {
		t.Fatalf("only the human, not service clients, should appear: %s (%v)", body, err)
	}
	uid := users[0].ID
	putPolicy(t, f, svc, "llm-users", `["fast"]`, 30, 2, 0)

	// An accounting key created by the previous release keeps its identity,
	// budget history and revocation state when it acquires a persisted owner.
	keyID := "sso_" + store.Hash(f.c.Auth.Issuer + "|sub:desktop-user")[:24]
	legacy, err := f.rt.Store.IdentityKey(context.Background(), keyID, "legacy", nil, store.Policy{Models: []string{"fast"}, RPM: 30, Concurrency: 2})
	if err != nil {
		t.Fatal(err)
	}
	status, body, _ = f.call("GET", "/v1/models", user, "", false)
	if status != 200 {
		t.Fatalf("desktop model discovery: %d %s", status, body)
	}
	keys, err := f.rt.Store.Keys(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	var identityKeys int
	for _, k := range keys {
		if k.Prefix == "sso" {
			identityKeys++
			if k.ID != legacy.ID || k.Owner == nil || *k.Owner != uid {
				t.Fatalf("existing identity key must acquire the user as owner: %+v", k)
			}
		}
	}
	if identityKeys != 1 {
		t.Fatalf("expected one existing identity key, got %d", identityKeys)
	}
	if err := f.rt.Store.Revoke(context.Background(), legacy.ID); err != nil {
		t.Fatal(err)
	}
	if status, body, _ = f.call("GET", "/v1/models", user, "", false); status != 403 {
		t.Fatalf("provisioning must not bypass revocation: %d %s", status, body)
	}

	// Browser login for the same issuer/subject reuses the People entry.
	m.setSubject("desktop-user")
	m.setGroups("/llm-users")
	if _, status := oidcLogin(t, f, m); status != 303 {
		t.Fatalf("browser sign-in: %d", status)
	}
	status, body, _ = f.call("GET", "/admin/api/users", svc, "", false)
	if status != 200 || json.Unmarshal(body, &users) != nil || len(users) != 1 || users[0].ID != uid {
		t.Fatalf("browser and desktop must share one People entry: %d %s", status, body)
	}
}

func putPolicy(t *testing.T, f *fixture, svc, name, models string, rpm, conc int, budget int64) {
	t.Helper()
	body := fmt.Sprintf(policyJSON, name, models, rpm, conc, budget)
	status, resp, _ := f.call("PUT", "/admin/api/policies", svc, body, false)
	if status != 200 {
		t.Fatalf("put policy %s: %d %s", name, status, resp)
	}
}

func TestSSOTokenCallsInferenceUnderGroupPolicy(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	user := m.sign(t, map[string]any{"sub": "alice", "email": "alice@example.test", "azp": "ant-code", "groups": []string{"/llm-users"}})

	// Default deny: authenticated, but no policy matches yet.
	status, body, _ := f.call("POST", "/v1/chat/completions", user, chat("fast", false), false)
	if status != 403 || !strings.Contains(string(body), "no_access_policy") {
		t.Fatalf("no policy must be 403: %d %s", status, body)
	}

	putPolicy(t, f, svc, "llm-users", `["fast"]`, 30, 2, 0)
	status, body, _ = f.call("POST", "/v1/chat/completions", user, chat("fast", false), false)
	if status != 200 {
		t.Fatalf("policy allows fast: %d %s", status, body)
	}
	status, body, _ = f.call("POST", "/v1/chat/completions", user, chat("quality", false), false)
	if status != 403 {
		t.Fatalf("model outside the policy must be refused: %d %s", status, body)
	}
	status, body, _ = f.call("GET", "/v1/models", user, "", false)
	if status != 200 || !strings.Contains(string(body), "fast") || strings.Contains(string(body), "quality") {
		t.Fatalf("model list must follow the policy: %d %s", status, body)
	}

	// A second group widens the merged policy; the change applies on the next request.
	admin := m.sign(t, map[string]any{"sub": "alice", "azp": "ant-code", "groups": []string{"/llm-users", "/org-admins"}})
	putPolicy(t, f, svc, "org-admins", `["fast","quality"]`, 60, 4, 0)
	if status, body, _ = f.call("POST", "/v1/chat/completions", admin, chat("quality", false), false); status != 200 {
		t.Fatalf("merged policy allows quality: %d %s", status, body)
	}

	// Usage is recorded against the identity's own key (one key per user, not shared by group).
	status, body, _ = f.call("GET", "/admin/api/keys", svc, "", false)
	if status != 200 || strings.Count(string(body), `"prefix":"sso"`) != 1 || !strings.Contains(string(body), `"name":"sso: `) {
		t.Fatalf("expected one identity key for alice: %d %s", status, body)
	}

	// Revoking that key blocks the identity even though its token is still valid.
	var keys []struct {
		ID     string `json:"id"`
		Prefix string `json:"prefix"`
	}
	if e := json.Unmarshal(body, &keys); e != nil {
		t.Fatal(e)
	}
	for _, k := range keys {
		if k.Prefix == "sso" {
			if status, _, _ = f.call("DELETE", "/admin/api/keys/"+k.ID, svc, "", false); status != 204 {
				t.Fatalf("revoke: %d", status)
			}
		}
	}
	if status, _, _ = f.call("POST", "/v1/chat/completions", user, chat("fast", false), false); status != 403 {
		t.Fatalf("revoked identity must be refused, got %d", status)
	}

	// An identity key can never be used as an API key, and ordinary API keys still work.
	if status, _, _ = f.call("POST", "/v1/chat/completions", f.token, chat("fast", false), false); status != 200 {
		t.Fatalf("API key path broken: %d", status)
	}
}

func TestSSOServiceClientPolicyAndBadTokens(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	putPolicy(t, f, svc, "client:ai-service", `["fast"]`, 10, 1, 0)

	if status, body, _ := f.call("POST", "/v1/chat/completions", svc, chat("fast", false), false); status != 200 {
		t.Fatalf("service client policy: %d %s", status, body)
	}
	for name, tok := range map[string]string{
		"wrong audience": m.sign(t, map[string]any{"sub": "x", "azp": "ai-service", "aud": "other"}),
		"garbage jwt":    "eyJhbGciOiJub25lIn0.eyJzdWIiOiJ4In0.",
	} {
		if status, _, _ := f.call("POST", "/v1/chat/completions", tok, chat("fast", false), false); status != 401 {
			t.Errorf("%s: want 401, got %d", name, status)
		}
	}
}
