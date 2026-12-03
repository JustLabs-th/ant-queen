package httptransport

import (
	"context"
	"testing"

	"ant-queen/internal/store"
)

func TestCompanySettingsAcceptOnlyKnownChoicesForLeavingTheSandbox(t *testing.T) {
	a := &Admin{} // no default model is set, so the store is not consulted
	for _, choice := range []string{"", "ask", "never", " ask "} {
		got, err := a.cleanClient(context.Background(), store.ClientSettings{SandboxOutside: choice})
		if err != nil {
			t.Errorf("%q: %v", choice, err)
		}
		if choice == " ask " && got.SandboxOutside != "ask" {
			t.Errorf("spaces are trimmed: %q", got.SandboxOutside)
		}
	}
	if _, err := a.cleanClient(context.Background(), store.ClientSettings{SandboxOutside: "always"}); err == nil {
		t.Error("an unknown choice is refused")
	}
}
