package store

import (
	"slices"
	"testing"
)

func TestMergeSpecsFollowsTheDocument(t *testing.T) {
	var a, b ToolSpec
	a.Tools.Allow = []string{"read_file", "grep"}
	a.Tools.Deny = []string{"shell"}
	a.Mode.Default, a.Mode.Max = "default", "accept-edits"
	a.Limits.MaxSteps = 100
	b.Tools.Allow = []string{"grep", "shell"}
	b.Rules.Deny = []string{"write(**/.env)"}
	b.Mode.Default, b.Mode.Max = "plan", "auto"
	b.Limits.MaxSteps = 30
	b.Instructions = "Be careful."
	m := MergeSpecs([]ToolSpec{a, b})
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

func TestToolSpecValidate(t *testing.T) {
	good := ToolSpec{}
	good.Rules.Deny = []string{"shell(rm -rf *)"}
	good.Mode.Default, good.Mode.Max = "default", "accept-edits"
	if e := good.Validate(); e != nil {
		t.Fatal(e)
	}
	bad := map[string]func(*ToolSpec){
		"rule":        func(s *ToolSpec) { s.Rules.Deny = []string{"rm -rf"} },
		"mode":        func(s *ToolSpec) { s.Mode.Max = "yolo" },
		"mode order":  func(s *ToolSpec) { s.Mode.Default, s.Mode.Max = "auto", "plan" },
		"steps":       func(s *ToolSpec) { s.Limits.MaxSteps = -1 },
		"empty entry": func(s *ToolSpec) { s.Tools.Allow = []string{" "} },
	}
	for name, mutate := range bad {
		s := ToolSpec{}
		mutate(&s)
		if s.Validate() == nil {
			t.Errorf("%s should be refused", name)
		}
	}
}

func TestMaxConsoleTakesTheHigherLevel(t *testing.T) {
	for _, c := range []struct{ a, b, want string }{
		{ConsoleNone, ConsoleViewer, ConsoleViewer},
		{ConsoleAdmin, ConsoleViewer, ConsoleAdmin},
		{ConsoleViewer, ConsoleOwner, ConsoleOwner},
		{ConsoleNone, ConsoleNone, ConsoleNone},
		{"", ConsoleViewer, ConsoleViewer},
		{"nonsense", ConsoleNone, ConsoleNone},
	} {
		if got := MaxConsole(c.a, c.b); got != c.want {
			t.Errorf("MaxConsole(%q, %q) = %q, want %q", c.a, c.b, got, c.want)
		}
	}
}
