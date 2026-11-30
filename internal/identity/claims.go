package identity

import (
	"encoding/json"
	"fmt"
	"sort"
)

// What an Owner sees of their own sign-in when setting up the role mapping: the claims the identity
// provider sent, the groups queen read from them, and which claims could hold groups. It is kept per
// person, replaced at each browser sign-in, and only ever shown to that person.

// claimValue is one claim and which token it came from.
type claimValue struct {
	From  string          `json:"from"` // "id" or "access"
	Value json.RawMessage `json:"value"`
}

// ClaimsSnapshot is the stored view of a sign-in.
type ClaimsSnapshot struct {
	GroupsClaim string                `json:"groups_claim"`
	Groups      []string              `json:"groups"`
	Claims      map[string]claimValue `json:"claims"`
	// Candidates are claims (a dotted name for one level down) that hold a list of strings, which is
	// what a groups claim looks like.
	Candidates []string `json:"candidates"`
}

// Claims that carry no meaning for a role mapping, or only noise, are left out.
var skipClaims = map[string]bool{"nonce": true, "at_hash": true, "c_hash": true, "jti": true, "exp": true, "iat": true, "nbf": true, "auth_time": true, "sid": true, "session_state": true}

const maxClaimBytes = 2000

func snapshot(idClaims, atClaims map[string]json.RawMessage, groups []string, groupsClaim string) []byte {
	out := ClaimsSnapshot{GroupsClaim: groupsClaim, Groups: groups, Claims: map[string]claimValue{}}
	if out.Groups == nil {
		out.Groups = []string{}
	}
	add := func(from string, m map[string]json.RawMessage) {
		for name, raw := range m {
			if skipClaims[name] {
				continue
			}
			if _, have := out.Claims[name]; have {
				continue
			}
			if len(raw) > maxClaimBytes {
				raw, _ = json.Marshal(fmt.Sprintf("(%d bytes, too long to show)", len(raw)))
			}
			out.Claims[name] = claimValue{from, raw}
		}
	}
	add("id", idClaims)
	add("access", atClaims)
	seen := map[string]bool{}
	for _, m := range []map[string]json.RawMessage{idClaims, atClaims} {
		for name, raw := range m {
			if skipClaims[name] {
				continue
			}
			if isStringList(raw) {
				seen[name] = true
			}
			var inner map[string]json.RawMessage
			if json.Unmarshal(raw, &inner) == nil {
				for k, v := range inner {
					if isStringList(v) {
						seen[name+"."+k] = true
					}
				}
			}
		}
	}
	for name := range seen {
		out.Candidates = append(out.Candidates, name)
	}
	sort.Strings(out.Candidates)
	if out.Candidates == nil {
		out.Candidates = []string{}
	}
	b, _ := json.Marshal(out)
	return b
}

func isStringList(raw json.RawMessage) bool {
	var v []string
	return json.Unmarshal(raw, &v) == nil && len(v) > 0
}
