package identity

import (
	"encoding/json"
	"testing"
)

func TestClaimTrueOnlyAcceptsTrue(t *testing.T) {
	for raw, want := range map[string]bool{
		`true`:    true,
		`"true"`:  true,
		`"TRUE"`:  true,
		`" true"`: true,
		`false`:   false,
		`"false"`: false,
		`"yes"`:   false,
		`"1"`:     false,
		`1`:       false,
		`null`:    false,
		`""`:      false,
		`{}`:      false,
		`[true]`:  false,
	} {
		if got := claimTrue(json.RawMessage(raw)); got != want {
			t.Errorf("claimTrue(%s) = %v, want %v", raw, got, want)
		}
	}
	if claimTrue(nil) {
		t.Error("an absent claim is not verified")
	}
}
