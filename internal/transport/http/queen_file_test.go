package httptransport

import (
	"strings"
	"testing"
)

func TestTheQueenFileNamesQueensPublicAddress(t *testing.T) {
	got := queenFileTOML(" https://ant-queen.example/ ")
	if !strings.HasSuffix(got, "\nurl = \"https://ant-queen.example\"\n") {
		t.Fatalf("queen.toml:\n%s", got)
	}
	for _, line := range strings.Split(strings.TrimSpace(got), "\n") {
		if !strings.HasPrefix(line, "#") && !strings.HasPrefix(line, "url = ") {
			t.Fatalf("only comments and url, as ant-link reads it with unknown keys refused: %q", line)
		}
	}
}
