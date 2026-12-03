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

func TestSandboxModeIsValidatedAndTheStrictestOfTheRolesWins(t *testing.T) {
	for _, mode := range []string{"", "off", "low", "appcontainer"} {
		var s ToolSpec
		s.Sandbox.Mode = mode
		if e := s.Validate(); e != nil {
			t.Errorf("mode %q: %v", mode, e)
		}
	}
	var bad ToolSpec
	bad.Sandbox.Mode = "strict"
	if bad.Validate() == nil {
		t.Error("an unknown sandbox mode is refused")
	}

	var none, low, container ToolSpec
	low.Sandbox.Mode = "low"
	low.Sandbox.Readable = []string{`C:\Tools`}
	container.Sandbox.Mode = "appcontainer"
	container.Sandbox.Readable = []string{`C:\Tools`, `D:\SDK`}
	merged := MergeSpecs([]ToolSpec{none, low, container})
	if merged.Sandbox.Mode != "appcontainer" {
		t.Errorf("the strictest mode wins: %q", merged.Sandbox.Mode)
	}
	if len(merged.Sandbox.Readable) != 2 {
		t.Errorf("folders add up without repeats: %v", merged.Sandbox.Readable)
	}
	if got := MergeSpecs([]ToolSpec{none, none}).Sandbox.Mode; got != "" {
		t.Errorf("no role asks for one: %q", got)
	}
	if got := MergeSpecs([]ToolSpec{low, none}).Sandbox.Mode; got != "low" {
		t.Errorf("a role that says nothing does not lower it: %q", got)
	}
}

func TestLeavingTheSandboxIsValidatedAndARefusalInAnyRoleWins(t *testing.T) {
	for _, choice := range []string{"", "ask", "never"} {
		var s ToolSpec
		s.Sandbox.Outside = choice
		if e := s.Validate(); e != nil {
			t.Errorf("%q: %v", choice, e)
		}
	}
	var bad ToolSpec
	bad.Sandbox.Outside = "always"
	if bad.Validate() == nil {
		t.Error("an unknown choice is refused")
	}
	var none, asks, refuses ToolSpec
	asks.Sandbox.Outside = "ask"
	refuses.Sandbox.Outside = "never"
	if got := MergeSpecs([]ToolSpec{asks, refuses, none}).Sandbox.Outside; got != "never" {
		t.Errorf("a refusal in any role wins: %q", got)
	}
	if got := MergeSpecs([]ToolSpec{none, asks}).Sandbox.Outside; got != "ask" {
		t.Errorf("a role that says nothing does not change it: %q", got)
	}
}
