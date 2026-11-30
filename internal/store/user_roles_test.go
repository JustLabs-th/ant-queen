package store

import (
	"slices"
	"testing"
)

func TestMergeSpecsFollowsTheDocument(t *testing.T) {
	var a, b RoleSpec
	a.Tools.Allow = []string{"read_file", "grep"}
	a.Tools.Deny = []string{"shell"}
	a.Mode.Default, a.Mode.Max = "default", "accept-edits"
	a.Limits.MaxSteps = 100
	b.Tools.Allow = []string{"grep", "shell"}
	b.Rules.Deny = []string{"write(**/.env)"}
	b.Mode.Default, b.Mode.Max = "plan", "auto"
	b.Limits.MaxSteps = 30
	b.Instructions = "Be careful."
	m := MergeSpecs([]RoleSpec{a, b})
	if !slices.Equal(m.Tools.Allow, []string{"read_file", "grep", "shell"}) {
		t.Errorf("allow lists add up without repeats: %v", m.Tools.Allow)
	}
	if !slices.Equal(m.Tools.Deny, []string{"shell"}) {
		t.Errorf("a deny in any role stays, so shell is denied although another role allows it: %v", m.Tools.Deny)
	}
	if m.Mode.Default != "plan" || m.Mode.Max != "accept-edits" {
		t.Errorf("modes take the more restrictive: %+v", m.Mode)
	}
	if m.Limits.MaxSteps != 30 {
		t.Errorf("numbers take the smaller: %d", m.Limits.MaxSteps)
	}
	if m.Tools.Allow == nil || m.Paths == nil {
		t.Error("lists are never null")
	}
}

func TestRoleSpecValidate(t *testing.T) {
	good := RoleSpec{}
	good.Rules.Deny = []string{"shell(rm -rf *)"}
	good.Mode.Default, good.Mode.Max = "default", "accept-edits"
	if e := good.Validate(); e != nil {
		t.Fatal(e)
	}
	bad := map[string]func(*RoleSpec){
		"rule":        func(s *RoleSpec) { s.Rules.Deny = []string{"rm -rf"} },
		"mode":        func(s *RoleSpec) { s.Mode.Max = "yolo" },
		"mode order":  func(s *RoleSpec) { s.Mode.Default, s.Mode.Max = "auto", "plan" },
		"steps":       func(s *RoleSpec) { s.Limits.MaxSteps = -1 },
		"empty entry": func(s *RoleSpec) { s.Tools.Allow = []string{" "} },
	}
	for name, mutate := range bad {
		s := RoleSpec{}
		mutate(&s)
		if s.Validate() == nil {
			t.Errorf("%s should be refused", name)
		}
	}
}
