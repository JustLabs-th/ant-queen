package integration

import "testing"

const extraModel = `{"provider":"openai","model":"extra","max_input_tokens":10000,"max_output_tokens":1000,"input_usd_per_million":1,"output_usd_per_million":2}`

func TestAModelAliasAddedInTheUIcanBeDeletedUnlessAPolicyListsIt(t *testing.T) {
	f := newFixture(t, nil)
	if status, b, _ := f.call("PUT", "/admin/api/models/extra", "", extraModel, true); status != 200 {
		t.Fatalf("add: %d %s", status, b)
	}
	if status, b, _ := f.call("PUT", "/admin/api/policies", "", `{"name":"uses-extra","allowed_models":["extra"],"rpm":10,"concurrency":1}`, true); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}
	if status, b, _ := f.call("DELETE", "/admin/api/models/extra", "", "", true); status != 409 {
		t.Fatalf("a policy still lists it: %d %s", status, b)
	}
	if status, b, _ := f.call("PUT", "/admin/api/policies", "", `{"name":"uses-extra","allowed_models":["fast"],"rpm":10,"concurrency":1}`, true); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}
	if status, b, _ := f.call("DELETE", "/admin/api/models/extra", "", "", true); status != 204 {
		t.Fatalf("delete: %d %s", status, b)
	}
	if status, _, _ := f.call("DELETE", "/admin/api/models/extra", "", "", true); status != 404 {
		t.Fatalf("already gone: %d", status)
	}
}

func TestAModelAliasTheConfigFileDefinesCannotBeDeleted(t *testing.T) {
	f := newFixture(t, nil)
	if status, b, _ := f.call("DELETE", "/admin/api/models/fast", "", "", true); status != 409 {
		t.Fatalf("%d %s", status, b)
	}
}
