package integration

import (
	"ant-queen/internal/store"
	"strings"
	"testing"
)

func TestExplicitFreePricing(t *testing.T) {
	f := newFixture(t, nil)
	ctx := t.Context()
	s := f.rt.Store
	m := f.c.Models["fast"]
	m.InputUSDPerMillion = 0
	m.OutputUSDPerMillion = 0
	if err := s.SetModel(ctx, "fast", m); err != nil {
		t.Fatal(err)
	}
	_, token, err := s.CreateKey(ctx, store.Key{Name: "budget", Models: []string{"fast"}, RPM: 60, Concurrency: 2, Budget: 5000})
	if err != nil {
		t.Fatal(err)
	}
	catalog := func() bool {
		status, b, _ := f.call("GET", "/v1/models", token, "", false)
		if status != 200 {
			t.Fatal(status)
		}
		return strings.Contains(string(b), `"pricing_required":true`)
	}
	if !catalog() {
		t.Fatal("missing price not flagged")
	}
	if status, _, _ := f.call("POST", "/v1/chat/completions", token, chat("fast", false), false); status != 400 {
		t.Fatal(status)
	}
	update := func(body string, want int) {
		t.Helper()
		code, b, _ := f.call("PATCH", "/admin/api/models/fast/pricing", "", body, true)
		if code != want {
			t.Fatal(code, string(b))
		}
	}
	update(`{"provider":"openai","model":"mock-openai","free":true,"input_usd_per_million":1}`, 400)
	update(`{"provider":"openai","model":"other","free":true}`, 409)
	update(`{"provider":"openai","model":"mock-openai","free":true}`, 204)
	update(`{"provider":"openai","model":"mock-openai","input_usd_per_million":1}`, 409)
	if catalog() {
		t.Fatal("free model marked as missing price")
	}
	status, _, headers := f.call("POST", "/v1/chat/completions", token, chat("fast", false), false)
	if status != 200 {
		t.Fatal(status)
	}
	r := f.waitRequest(headers.Get("X-Request-ID"), "completed")
	if r.Cost != 0 {
		t.Fatal(r.Cost)
	}
}
