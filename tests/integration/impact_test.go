package integration

import (
	"encoding/json"
	"strings"
	"testing"

	"ant-queen/internal/config"
	"ant-queen/internal/store"
)

func TestChangeImpact(t *testing.T) {
	f := newFixture(t, nil)
	ctx := t.Context()
	s := f.rt.Store
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	m := f.c.Models["fast"]
	must(s.SetModel(ctx, "secondary", m))
	m.Fallbacks = []config.Fallback{{Alias: "secondary", Provider: "openai"}}
	must(s.SetModel(ctx, "primary", m))
	must(s.PutPolicy(ctx, store.Policy{Name: "engineering", Models: []string{"secondary"}, RPM: 20, Concurrency: 1}))
	must(s.PutRole(ctx, store.Role{Name: "developers", Console: "none", Policies: []string{"engineering"}}))
	must(s.SetBindings(ctx, "group", "team", []string{"developers"}, ""))
	k, token, e := s.CreateKey(ctx, store.Key{Name: "erp", PolicyName: "engineering"})
	must(e)
	type snapshot struct {
		Groups map[string]store.ImpactGroup `json:"groups"`
		Block  string                       `json:"delete_blocker"`
	}
	get := func(kind, name string) snapshot {
		t.Helper()
		code, b, _ := f.call("GET", "/admin/api/impact?kind="+kind+"&name="+name, "", "", true)
		if code != 200 || strings.Contains(string(b), token) || strings.Contains(string(b), "upstream-secret") {
			t.Fatal("bad response", code)
		}
		var p snapshot
		must(json.Unmarshal(b, &p))
		return p
	}
	p := get("model", "secondary")
	for group, want := range map[string]string{"backups": "primary", "policies": "engineering", "keys": "erp", "roles": "developers", "groups": "team"} {
		g := p.Groups[group]
		if g.Count != 1 || len(g.Names) != 1 || g.Names[0] != want {
			t.Fatal(group, g)
		}
	}
	if p.Block == "" || get("provider", "openai").Groups["aliases"].Count != 3 || get("policy", "engineering").Block == "" {
		t.Fatal(p)
	}
	must(s.Revoke(ctx, k.ID))
	p = get("policy", "engineering")
	if p.Block != "" || p.Groups["keys"].Count != 0 {
		t.Fatal(p)
	}
}

// Draining a pool affects whatever reaches it, through every provider that points at it.
func TestPoolImpact(t *testing.T) {
	const controller = "http://controller.test:9000"
	t.Setenv("QUEEN_INFRASTRUCTURE_URL", controller)
	f := newFixture(t, func(c *config.Config) {
		for name, pool := range map[string]string{"first": "coding", "second": "coding", "other": "vision"} {
			c.Providers[name] = config.Provider{Type: "openai", BaseURL: controller + "/pools/" + pool + "/v1", APIKey: "routing"}
			m := c.Models["fast"]
			m.Provider = name
			c.Models["alias-"+name] = m
		}
	})
	if _, _, e := f.rt.Store.CreateKey(t.Context(), store.Key{Name: "erp", Models: []string{"alias-second"}, RPM: 1, Concurrency: 1}); e != nil {
		t.Fatal(e)
	}
	groups := func(pool string, want int) map[string]store.ImpactGroup {
		t.Helper()
		code, b, _ := f.call("GET", "/admin/api/impact?kind=pool&name="+pool, "", "", true)
		if code != want || strings.Contains(string(b), "controller.test") {
			t.Fatalf("%d %s", code, b)
		}
		var p struct {
			Groups map[string]store.ImpactGroup `json:"groups"`
		}
		if want == 200 && json.Unmarshal(b, &p) != nil {
			t.Fatalf("%s", b)
		}
		return p.Groups
	}
	got := groups("coding", 200)
	for group, want := range map[string]string{"providers": "first,second", "aliases": "alias-first,alias-second", "keys": "erp"} {
		if strings.Join(got[group].Names, ",") != want {
			t.Fatal(group, got[group])
		}
	}
	if got := groups("empty", 200); len(got) != 0 {
		t.Fatal(got)
	}
	groups("..%2Fetc", 400)
}
