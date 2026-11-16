package store

import (
	"errors"
	"reflect"
	"testing"
)

func TestMergePoliciesIsMostPermissive(t *testing.T) {
	got, e := MergePolicies([]Policy{
		{Name: "llm-users", Models: []string{"fast"}, RPM: 20, Concurrency: 1, Budget: 5_000_000, Connectors: []string{"rag"}},
		{Name: "org-admins", Models: []string{"quality", "fast"}, RPM: 60, Concurrency: 4, Budget: 2_000_000, Connectors: []string{"jira", "rag"}},
	})
	if e != nil {
		t.Fatal(e)
	}
	want := Policy{Name: "llm-users+org-admins", Models: []string{"fast", "quality"}, RPM: 60, Concurrency: 4, Budget: 5_000_000, Connectors: []string{"jira", "rag"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestMergePoliciesUnlimitedBudgetWinsInAnyOrder(t *testing.T) {
	a := Policy{Name: "a", Models: []string{"fast"}, RPM: 1, Concurrency: 1, Budget: 0}
	b := Policy{Name: "b", Models: []string{"fast"}, RPM: 1, Concurrency: 1, Budget: 9}
	for _, ps := range [][]Policy{{a, b}, {b, a}} {
		got, _ := MergePolicies(ps)
		if got.Budget != 0 {
			t.Fatalf("an unlimited policy must make the merge unlimited: %+v", got)
		}
	}
}

func TestMergePoliciesWithoutMatchIsRefused(t *testing.T) {
	if _, e := MergePolicies(nil); !errors.Is(e, ErrNoPolicy) {
		t.Fatalf("got %v", e)
	}
}
