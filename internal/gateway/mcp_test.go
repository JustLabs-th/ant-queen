package gateway

import (
	"strings"
	"testing"
)

func TestExposedToolNames(t *testing.T) {
	for in, want := range map[[2]string]string{
		{"rag", "search"}:     "rag__search",
		{"rag", "get.doc"}:    "rag__get_doc",
		{"jira", "issue/get"}: "jira__issue_get",
		{"x", "ไทย"}:          "x_____",
		{"rag", "a-b_c"}:      "rag__a-b_c",
		{"rag", "with space"}: "rag__with_space",
	} {
		if got := exposedName(in[0], in[1]); got != want {
			t.Errorf("%v: got %q want %q", in, got, want)
		}
	}
}

func TestMCPDenyRulesMatchAntCode(t *testing.T) {
	cases := []struct {
		rules []string
		name  string
		deny  bool
	}{
		{[]string{"mcp(rag)"}, "rag", true},
		{[]string{"mcp(rag)"}, "rag__search", true},
		{[]string{"mcp(rag)"}, "ragged__search", false},
		{[]string{"mcp(rag__search)"}, "rag__search", true},
		{[]string{"mcp(rag__search)"}, "rag__get_doc", false},
		{[]string{"mcp(mcp__rag)"}, "rag__search", true},
		{[]string{"mcp(*)"}, "jira__x", true},
		{[]string{"shell(curl *)", "read(**/.env)"}, "rag__search", false},
		{nil, "rag__search", false},
	}
	for _, c := range cases {
		if got := mcpDenied(c.rules, c.name); got != c.deny {
			t.Errorf("%v on %s: got %v", c.rules, c.name, got)
		}
	}
}

func TestReadSSEResponse(t *testing.T) {
	stream := "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\n" +
		"event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":9,\"result\":{\"ok\":true}}\n\n"
	got, e := readSSEResponse(strings.NewReader(stream), 9, 1<<20)
	if e != nil || !strings.Contains(string(got), `"ok":true`) {
		t.Fatalf("got %s %v", got, e)
	}
	if _, e = readSSEResponse(strings.NewReader(stream), 7, 1<<20); e == nil {
		t.Fatal("a stream without the response must fail")
	}
	big := "data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":\"" + strings.Repeat("x", 4096) + "\"}\n\n"
	if _, e = readSSEResponse(strings.NewReader(big), 1, 1024); e == nil || !strings.Contains(e.Error(), "max_response_bytes") {
		t.Fatalf("oversized stream: %v", e)
	}
}

func TestOAuthScopesAlwaysAskForEmail(t *testing.T) {
	for in, want := range map[string]string{
		"":                     "openid email",
		"read:repository":      "read:repository openid email",
		"openid  read:issue":   "openid read:issue email",
		"email openid profile": "email openid profile",
	} {
		if got := oauthScopes(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}
