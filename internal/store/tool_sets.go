package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Tool sets (docs/worker-roles.md): what a person may make an agent do. A tool set is a named document; a role
// points to one, and a person's roles' tool sets combine.

// ToolSpec is the document a tool set holds. Empty fields say nothing.
type ToolSpec struct {
	Tools struct {
		Allow []string `json:"allow"`
		Deny  []string `json:"deny"`
	} `json:"tools"`
	Rules struct {
		Allow []string `json:"allow"`
		Deny  []string `json:"deny"`
	} `json:"rules"`
	Paths   []string `json:"paths"`
	Network struct {
		Hosts []string `json:"hosts"`
	} `json:"network"`
	Skills struct {
		Allow  []string `json:"allow"`
		Create bool     `json:"create"`
	} `json:"skills"`
	Mode struct {
		Default string `json:"default"`
		Max     string `json:"max"`
	} `json:"mode"`
	Approval struct {
		AlwaysAsk []string `json:"always_ask"`
	} `json:"approval"`
	Limits struct {
		MaxSteps            int `json:"max_steps"`
		ShellTimeoutSeconds int `json:"shell_timeout_seconds"`
		MaxFileKB           int `json:"max_file_kb"`
	} `json:"limits"`
	// Sandbox is the boundary shell commands run inside on the person's computer: Mode is "" or "off" (none),
	// "low" (writes only in the project's folders) or "appcontainer" (only those folders, no network, no other
	// files). Readable lists folders outside the project the container may read, such as a toolchain. Outside is
	// whether a command may leave the sandbox: "" says nothing, "ask" lets the person approve each one, "never"
	// refuses it (see sandboxOutsideChoices).
	Sandbox struct {
		Mode     string   `json:"mode"`
		Readable []string `json:"readable"`
		Outside  string   `json:"outside"`
	} `json:"sandbox"`
	Instructions string `json:"instructions"`
}

// ToolSet is a named, reusable ToolSpec.
type ToolSet struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Builtin     bool     `json:"builtin"`
	Spec        ToolSpec `json:"spec"`
}

// Permission modes from the most to the least restrictive, as Ant Code names them.
var roleModes = []string{"plan", "default", "accept-edits", "auto"}

// Sandbox modes from the weakest to the strictest, as Ant Code names them. "" says nothing, like "off".
var sandboxModes = []string{"", "off", "low", "appcontainer"}

// Whether a command may leave the sandbox, from the most to the least permissive. "" says nothing.
var sandboxOutsideChoices = []string{"", "ask", "never"}

// IsSandboxOutsideChoice reports whether v is a value the company settings and tool sets accept for it.
func IsSandboxOutsideChoice(v string) bool {
	return slices.Contains(sandboxOutsideChoices, v)
}

// stricterIn is whichever of a and b comes later in order, which lists choices from the weakest to the strictest.
func stricterIn(order []string, a, b string) string {
	if slices.Index(order, b) > slices.Index(order, a) {
		return b
	}
	return a
}

var roleRule = regexp.MustCompile(`^(shell|read|write|fetch|mcp)\(.+\)$`)

// Normalize turns missing lists into empty ones, so clients never see null.
func (s *ToolSpec) Normalize() {
	for _, l := range []*[]string{&s.Tools.Allow, &s.Tools.Deny, &s.Rules.Allow, &s.Rules.Deny, &s.Paths, &s.Network.Hosts, &s.Skills.Allow, &s.Approval.AlwaysAsk, &s.Sandbox.Readable} {
		if *l == nil {
			*l = []string{}
		}
	}
}

// Validate checks a spec an administrator wrote.
func (s *ToolSpec) Validate() error {
	lists := map[string][]string{"tools.allow": s.Tools.Allow, "tools.deny": s.Tools.Deny, "rules.allow": s.Rules.Allow, "rules.deny": s.Rules.Deny, "paths": s.Paths, "network.hosts": s.Network.Hosts, "skills.allow": s.Skills.Allow, "approval.always_ask": s.Approval.AlwaysAsk, "sandbox.readable": s.Sandbox.Readable}
	for name, l := range lists {
		if len(l) > 200 {
			return fmt.Errorf("%s: at most 200 entries", name)
		}
		for _, v := range l {
			if v = strings.TrimSpace(v); v == "" || len(v) > 300 || strings.ContainsAny(v, "\r\n") {
				return fmt.Errorf("%s: entries are one line, at most 300 characters", name)
			}
		}
	}
	for _, r := range append(slices.Clone(s.Rules.Allow), s.Rules.Deny...) {
		if !roleRule.MatchString(r) {
			return fmt.Errorf("rules: %q is not a rule such as shell(cargo test*) or write(**/.env)", r)
		}
	}
	for _, m := range []string{s.Mode.Default, s.Mode.Max} {
		if m != "" && !slices.Contains(roleModes, m) {
			return fmt.Errorf("mode: %q is not one of %s", m, strings.Join(roleModes, ", "))
		}
	}
	if s.Mode.Default != "" && s.Mode.Max != "" && slices.Index(roleModes, s.Mode.Default) > slices.Index(roleModes, s.Mode.Max) {
		return errors.New("mode: the starting mode cannot be less restrictive than the most permissive one")
	}
	if !slices.Contains(sandboxModes, s.Sandbox.Mode) {
		return fmt.Errorf("sandbox: %q is not one of %s", s.Sandbox.Mode, strings.Join(sandboxModes[1:], ", "))
	}
	if !IsSandboxOutsideChoice(s.Sandbox.Outside) {
		return fmt.Errorf("sandbox.outside: %q is not one of %s", s.Sandbox.Outside, strings.Join(sandboxOutsideChoices[1:], ", "))
	}
	if s.Limits.MaxSteps < 0 || s.Limits.MaxSteps > 10000 || s.Limits.ShellTimeoutSeconds < 0 || s.Limits.ShellTimeoutSeconds > 86400 || s.Limits.MaxFileKB < 0 {
		return errors.New("limits: out of range")
	}
	if len(s.Instructions) > 4000 {
		return errors.New("instructions: at most 4000 characters")
	}
	return nil
}

// MoreRestrictiveMode is the more restrictive of two permission modes; an empty one says nothing.
func MoreRestrictiveMode(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	case slices.Index(roleModes, b) < slices.Index(roleModes, a):
		return b
	}
	return a
}

// MergeSpecs combines the tool sets of a person's roles: allow lists add up, a deny in any role stays (the caller applies
// deny over allow), numbers take the smaller, modes the more restrictive.
func MergeSpecs(specs []ToolSpec) ToolSpec {
	var out ToolSpec
	add := func(dst *[]string, src []string) {
		for _, v := range src {
			if !slices.Contains(*dst, v) {
				*dst = append(*dst, v)
			}
		}
	}
	strict := func(cur, v string) string {
		if v == "" {
			return cur
		}
		if cur == "" || slices.Index(roleModes, v) < slices.Index(roleModes, cur) {
			return v
		}
		return cur
	}
	small := func(cur, v int) int {
		if v > 0 && (cur == 0 || v < cur) {
			return v
		}
		return cur
	}
	for _, s := range specs {
		add(&out.Tools.Allow, s.Tools.Allow)
		add(&out.Tools.Deny, s.Tools.Deny)
		add(&out.Rules.Allow, s.Rules.Allow)
		add(&out.Rules.Deny, s.Rules.Deny)
		add(&out.Paths, s.Paths)
		add(&out.Network.Hosts, s.Network.Hosts)
		add(&out.Skills.Allow, s.Skills.Allow)
		add(&out.Approval.AlwaysAsk, s.Approval.AlwaysAsk)
		out.Skills.Create = out.Skills.Create || s.Skills.Create
		add(&out.Sandbox.Readable, s.Sandbox.Readable)
		// The strictest of the person's roles.
		out.Sandbox.Mode = stricterIn(sandboxModes, out.Sandbox.Mode, s.Sandbox.Mode)
		out.Sandbox.Outside = stricterIn(sandboxOutsideChoices, out.Sandbox.Outside, s.Sandbox.Outside)
		out.Mode.Default = strict(out.Mode.Default, s.Mode.Default)
		out.Mode.Max = strict(out.Mode.Max, s.Mode.Max)
		out.Limits.MaxSteps = small(out.Limits.MaxSteps, s.Limits.MaxSteps)
		out.Limits.ShellTimeoutSeconds = small(out.Limits.ShellTimeoutSeconds, s.Limits.ShellTimeoutSeconds)
		out.Limits.MaxFileKB = small(out.Limits.MaxFileKB, s.Limits.MaxFileKB)
		if s.Instructions != "" && !strings.Contains(out.Instructions, s.Instructions) {
			if out.Instructions != "" {
				out.Instructions += "\n"
			}
			out.Instructions += s.Instructions
		}
	}
	out.Normalize()
	return out
}

// ErrBuiltin means a ready-made tool set or role cannot be changed.
var ErrBuiltin = errors.New("a ready-made tool set or role cannot be changed")

func (s *Store) ToolSets(ctx context.Context) ([]ToolSet, error) {
	rows, e := s.DB.Query(ctx, `SELECT name, description, builtin, spec FROM tool_sets ORDER BY builtin DESC, name`)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []ToolSet{}
	for rows.Next() {
		var t ToolSet
		var spec []byte
		if e = rows.Scan(&t.Name, &t.Description, &t.Builtin, &spec); e != nil {
			return nil, e
		}
		_ = json.Unmarshal(spec, &t.Spec)
		t.Spec.Normalize()
		out = append(out, t)
	}
	return out, rows.Err()
}

// ToolSet returns one tool set; ErrNotFound when there is none.
func (s *Store) ToolSet(ctx context.Context, name string) (ToolSet, error) {
	var t ToolSet
	var spec []byte
	e := s.DB.QueryRow(ctx, `SELECT name, description, builtin, spec FROM tool_sets WHERE name=$1`, name).Scan(&t.Name, &t.Description, &t.Builtin, &spec)
	if errors.Is(e, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	_ = json.Unmarshal(spec, &t.Spec)
	t.Spec.Normalize()
	return t, e
}

// PutToolSet creates or changes a tool set of the administrator's own.
func (s *Store) PutToolSet(ctx context.Context, t ToolSet) error {
	if old, e := s.ToolSet(ctx, t.Name); e == nil && old.Builtin {
		return ErrBuiltin
	}
	t.Spec.Normalize()
	spec, e := json.Marshal(t.Spec)
	if e != nil {
		return e
	}
	_, e = s.DB.Exec(ctx, `INSERT INTO tool_sets(name, description, spec) VALUES($1,$2,$3)
ON CONFLICT(name) DO UPDATE SET description=EXCLUDED.description, spec=EXCLUDED.spec, updated_at=now()`, t.Name, t.Description, spec)
	return e
}

// DeleteToolSet removes a tool set, ready-made or not, unless a role still uses it.
func (s *Store) DeleteToolSet(ctx context.Context, name string) error {
	if _, e := s.ToolSet(ctx, name); e != nil {
		return e
	}
	var used int
	if e := s.DB.QueryRow(ctx, `SELECT count(*) FROM roles WHERE tool_set=$1`, name).Scan(&used); e != nil {
		return e
	}
	if used > 0 {
		return ErrInUse
	}
	_, e := s.DB.Exec(ctx, `DELETE FROM tool_sets WHERE name=$1`, name)
	return e
}
