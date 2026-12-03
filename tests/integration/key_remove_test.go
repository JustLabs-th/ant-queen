package integration

import (
	"encoding/json"
	"strings"
	"testing"
)

func keyListed(t *testing.T, f *fixture, path, id string) bool {
	t.Helper()
	status, b, _ := f.call("GET", path, "", "", true)
	if status != 200 {
		t.Fatalf("%s: %d %s", path, status, b)
	}
	var keys []struct {
		ID string `json:"id"`
	}
	if e := json.Unmarshal(b, &keys); e != nil {
		t.Fatal(e)
	}
	for _, k := range keys {
		if k.ID == id {
			return true
		}
	}
	return false
}

func TestARevokedKeyCanBeRemovedFromTheListButAnActiveOneCannot(t *testing.T) {
	f := newFixture(t, nil)
	id := f.key.ID
	if status, b, _ := f.call("POST", "/admin/api/keys/"+id+"/remove", "", "", true); status != 409 || !strings.Contains(string(b), "revoke") {
		t.Fatalf("an active key: %d %s", status, b)
	}
	if status, b, _ := f.call("DELETE", "/admin/api/keys/"+id, "", "", true); status != 204 {
		t.Fatalf("revoke: %d %s", status, b)
	}
	if status, b, _ := f.call("POST", "/admin/api/keys/"+id+"/remove", "", "", true); status != 204 {
		t.Fatalf("remove: %d %s", status, b)
	}
	if keyListed(t, f, "/admin/api/keys", id) {
		t.Error("a removed key is still in the list")
	}
	if !keyListed(t, f, "/admin/api/keys?include_removed=1", id) {
		t.Error("the request filters can no longer find the key")
	}
	if status, _, _ := f.call("POST", "/admin/api/keys/"+id+"/remove", "", "", true); status != 404 {
		t.Errorf("removed twice: %d", status)
	}
}
