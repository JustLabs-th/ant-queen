package integration

import (
	"ant-queen/internal/store"
	"encoding/json"
	"testing"
)

func TestLinkedPolicy(t *testing.T) {
	f := newFixture(t, nil)
	call := func(method, path, body string, want int) []byte {
		t.Helper()
		status, b, _ := f.call(method, "/admin/api/"+path, "", body, true)
		if status != want {
			t.Fatalf("%s %s: %d %s", method, path, status, b)
		}
		return b
	}
	original := `{"name":"team","allowed_models":["fast"],"rpm":30,"concurrency":2,"monthly_budget_microusd":1000000}`
	updated := `{"name":"team","allowed_models":["quality"],"rpm":20,"concurrency":1,"monthly_budget_microusd":1}`
	call("PUT", "policies", original, 200)
	call("PUT", "policies", `{"name":"extra","allowed_models":["quality"],"rpm":80,"concurrency":3}`, 200)
	var preview struct {
		Effective store.Policy `json:"effective"`
	}
	b := call("POST", "policies/preview", `{"include":["extra"],"draft":`+original+`}`, 200)
	if json.Unmarshal(b, &preview) != nil || len(preview.Effective.Models) != 2 || preview.Effective.Budget != 0 || preview.Effective.RPM != 80 {
		t.Fatal(string(b))
	}
	call("POST", "keys", `{"name":"app","policy_name":"missing"}`, 409)
	call("POST", "keys", `{"name":"app","policy_name":"team","rpm":99}`, 400)
	var result struct {
		Key   store.Key
		Token string
	}
	if json.Unmarshal(call("POST", "keys", `{"name":"app","policy_name":"team"}`, 200), &result) != nil || result.Key.PolicyName != "team" || result.Key.Budget != 1000000 {
		t.Fatal(result.Key)
	}
	call("DELETE", "policies?name=team", "", 409)
	call("PUT", "policies", updated, 200)
	k, e := f.rt.Store.FindKey(t.Context(), result.Token)
	if e != nil || k.RPM != 20 || k.Concurrency != 1 || k.Budget != 1 || len(k.Models) != 1 || k.Models[0] != "quality" {
		t.Fatal(k, e)
	}
	for model, want := range map[string]int{"fast": 403, "quality": 402} {
		if status, _, _ := f.call("POST", "/v1/chat/completions", result.Token, chat(model, false), false); status != want {
			t.Fatal(model, status)
		}
	}
	if e := f.rt.Store.Revoke(t.Context(), k.ID); e != nil {
		t.Fatal(e)
	}
	call("DELETE", "policies?name=team", "", 204)
}
