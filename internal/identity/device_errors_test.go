package identity

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"ant-queen/internal/store"
)

// Every outcome of the token endpoint that is not a token comes with words the tool can show the person.
func TestTokenErrorsAreDescribed(t *testing.T) {
	for _, e := range []error{store.ErrAuthorizationPending, store.ErrSlowDown, store.ErrAccessDenied, store.ErrExpiredToken, store.ErrInvalidGrant} {
		if tokenErrorDescription(e) == "" {
			t.Errorf("%v has no description", e)
		}
	}
	if d := tokenErrorDescription(store.ErrInvalidGrant); !strings.Contains(d, "30-day") {
		t.Errorf("an ended sign-in should name its limit: %q", d)
	}
}

// A denial carries its reason, and still reads as access_denied to OAuth clients.
func TestDenialCarriesItsReason(t *testing.T) {
	e := fmt.Errorf("exchange: %w", store.DeniedError{Reason: "None of your roles allows using tools."})
	if !errors.Is(e, store.ErrAccessDenied) || (store.DeniedError{}).Error() != "access_denied" {
		t.Fatal("a denial must still be access_denied")
	}
	if d := tokenErrorDescription(e); d != "None of your roles allows using tools." {
		t.Fatalf("the reason must reach the tool: %q", d)
	}
	if d := tokenErrorDescription(store.DeniedError{}); d == "" {
		t.Fatal("a denial without a reason still gets a description")
	}
}
