package gateway

import (
	"encoding/json"
	"testing"
)

// A provider is held to email_verified only when it sends the claim: many send none.
func TestProviderEmailUnverified(t *testing.T) {
	for body, want := range map[string]bool{
		`{"email":"a@x.test"}`:                          false, // not sent
		`{"email":"a@x.test","email_verified":null}`:    false,
		`{"email":"a@x.test","email_verified":true}`:    false,
		`{"email":"a@x.test","email_verified":"true"}`:  false,
		`{"email":"a@x.test","email_verified":"TRUE"}`:  false,
		`{"email":"a@x.test","email_verified":false}`:   true,
		`{"email":"a@x.test","email_verified":"false"}`: true,
		`{"email":"a@x.test","email_verified":"no"}`:    true,
		`{"email":"a@x.test","email_verified":0}`:       true,
		`{"email":"a@x.test","email_verified":{}}`:      true,
	} {
		var u userInfo
		if e := json.Unmarshal([]byte(body), &u); e != nil {
			t.Fatal(e)
		}
		if got := u.emailUnverified(); got != want {
			t.Errorf("%s: emailUnverified = %v, want %v", body, got, want)
		}
	}
}
