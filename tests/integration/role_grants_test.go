package integration

import (
	"context"
	"testing"

	"ant-queen/internal/store"
)

// A role the operator's config granted follows the config, so removing someone from owner_subjects or
// admin_subjects takes the role away at their next sign-in. A role an Owner set by hand on the Users page
// is not the config's to change.
func TestConfigGrantedRolesFollowTheConfigButManualOnesDoNot(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	const issuer = "https://idp.test"

	signIn := func(subject, role string, payload, managed bool) store.User {
		t.Helper()
		u, e := f.rt.Store.UpsertSSOUser(ctx, issuer, subject, subject+"@corp.test", role, payload, managed, true)
		if e != nil {
			t.Fatal(e)
		}
		return u
	}
	// What the Users page does.
	byHand := func(id, role string, payload bool) {
		t.Helper()
		if _, e := f.rt.Store.DB.Exec(ctx, `UPDATE users SET role=$2,can_read_payload=$3 WHERE id=$1`, id, role, payload); e != nil {
			t.Fatal(e)
		}
	}
	expect := func(what string, u store.User, role string, payload bool) {
		t.Helper()
		if u.Role != role || u.CanReadPayload != payload {
			t.Errorf("%s: got %s/payload=%v, want %s/payload=%v", what, u.Role, u.CanReadPayload, role, payload)
		}
	}

	// Granted by the config, then removed from it: the role goes at the next sign-in.
	a := signIn("alice", "owner", true, false)
	expect("first sign-in as a configured owner", a, "owner", true)
	expect("signing in again changes nothing", signIn("alice", "owner", true, false), "owner", true)
	expect("removed from owner_subjects", signIn("alice", "viewer", false, false), "viewer", false)
	expect("added again", signIn("alice", "admin", true, false), "admin", true)

	// Promoted by hand, not in the config: signing in leaves it alone, however often.
	b := signIn("bob", "viewer", false, false)
	byHand(b.ID, "admin", true)
	expect("promoted on the Users page", signIn("bob", "viewer", false, false), "admin", true)
	expect("and again", signIn("bob", "viewer", false, false), "admin", true)

	// Lowered by hand although the config grants more: the Owner's decision stands.
	c := signIn("carol", "owner", true, false)
	byHand(c.ID, "viewer", false)
	expect("demoted on the Users page", signIn("carol", "owner", true, false), "viewer", false)

	// With group-managed permissions the IdP is authoritative and rewrites hand-set roles.
	d := signIn("dave", "admin", true, true)
	byHand(d.ID, "owner", true)
	expect("managed mode overrides the page", signIn("dave", "viewer", false, true), "viewer", false)

	// The payload permission is tracked on its own.
	e := signIn("erin", "viewer", true, false)
	expect("payload granted by payload_subjects", e, "viewer", true)
	expect("payload removed from the config", signIn("erin", "viewer", false, false), "viewer", false)
	g := signIn("frank", "viewer", false, false)
	byHand(g.ID, "viewer", true)
	expect("payload given by hand", signIn("frank", "viewer", false, false), "viewer", true)
	h := signIn("heidi", "admin", true, false)
	byHand(h.ID, "admin", false)
	expect("payload taken away by hand, role still follows the config", signIn("heidi", "viewer", false, false), "viewer", false)

	// A person who signed in before the grants were recorded: where the role came from is unknown, so it
	// is treated as set by hand until their next sign-in records it.
	i := signIn("ivan", "owner", true, false)
	if _, e := f.rt.Store.DB.Exec(ctx, `UPDATE users SET granted_role=NULL,granted_payload=NULL WHERE id=$1`, i.ID); e != nil {
		t.Fatal(e)
	}
	expect("legacy row, config now grants less", signIn("ivan", "viewer", false, false), "owner", true)
	expect("and it stays that way", signIn("ivan", "viewer", false, false), "owner", true)
	var granted string
	if e := f.rt.Store.DB.QueryRow(ctx, `SELECT granted_role FROM users WHERE id=$1`, i.ID).Scan(&granted); e != nil || granted != "viewer" {
		t.Errorf("the sign-in must record what the config granted: %q %v", granted, e)
	}
}
