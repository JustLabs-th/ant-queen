package integration

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ant-queen/internal/infrastructure"
)

// The browser names its intent; the gateway adds who it was and lets nothing else through.
func TestServiceOperationsAdminProxy(t *testing.T) {
	token, id := strings.Repeat("m", 32), strings.Repeat("A", 26)
	var commands []string
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected credentials for %s", r.URL.Path)
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/replicas":
			_, _ = io.WriteString(w, `[{"id":"coding","origin":"http://192.0.2.10:8000"}]`)
		case r.Method == "GET" && r.URL.Path == "/operations/"+id:
			_, _ = io.WriteString(w, `{"id":"`+id+`","state":"unknown"}`)
		case r.Method == "POST":
			body, _ := io.ReadAll(r.Body)
			if actor := r.Header.Get(infrastructure.ActorHeader); actor == "" || actor == "forged" {
				t.Errorf("actor %q for %s", actor, r.URL.Path)
			}
			commands = append(commands, r.URL.Path+" "+string(body))
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"accepted":true,"operation_id":"`+id+`"}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	}))
	defer controller.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL", controller.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN", token)
	f := newFixture(t, nil)
	base := "/admin/api/infrastructure"
	start := `{"key":"kkkkkkkkkkkkkkkkkkkk"}`

	if status, b, _ := f.call("GET", base+"/operations/"+id, "", "", false); status != 200 || !strings.Contains(string(b), "unknown") {
		t.Fatalf("read: %d %s", status, b)
	}
	for path, body := range map[string]string{"/replicas/coding/start": start, "/operations/" + id + "/recheck": "", "/operations/" + id + "/close": ""} {
		if status, _, _ := f.call("POST", base+path, "", body, false); status != 403 {
			t.Errorf("%s without the console's own header: %d", path, status)
		}
	}
	if len(commands) != 0 {
		t.Fatalf("a refused request reached the controller: %v", commands)
	}
	if status, b, _ := f.call("POST", base+"/replicas/coding/start", "", start, true); status != 202 || !strings.Contains(string(b), id) {
		t.Fatalf("start: %d %s", status, b)
	}
	if status, _, _ := f.call("POST", base+"/replicas/coding/start", "", `{"script":"/bin/sh"}`, true); status != 400 {
		t.Errorf("an unknown field was accepted: %d", status)
	}
	if status, _, _ := f.call("POST", base+"/operations/"+id+"/close", "", "", true); status != 202 {
		t.Errorf("close: %d", status)
	}
	if status, _, _ := f.call("POST", base+"/operations/"+id+"/start", "", "", true); status != 400 {
		t.Errorf("an unknown settlement was accepted: %d", status)
	}
	if len(commands) != 2 || commands[0] != "/replicas/coding/start "+start {
		t.Fatalf("%v", commands)
	}
}
