package infrastructure

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A fake ssh records its arguments, so this covers what each path really runs.
func TestMonitoringAndLifecycleReachTheSameMachine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	for port, want := range map[int]string{0: "22", 2222: "2222"} {
		dir := t.TempDir()
		log := filepath.Join(dir, "calls")
		script := "#!/bin/sh\nprintf '%s|' \"$@\" >> " + log + "\nprintf '\\036' >> " + log + "\n"
		if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
		node := Node{ID: "gpu", Kind: "nvidia", Host: "192.0.2.10", User: "queen-infra", SSHPort: port, EngineURL: "http://192.0.2.10:8000"}
		c := Config{SSHKey: "/keys/id", KnownHosts: "/keys/known", Nodes: []Node{node}}
		New(c).collect(context.Background(), Node{ID: node.ID, Kind: node.Kind, Host: node.Host, User: node.User, SSHPort: port})
		f, err := NewFleet(context.Background(), c)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.run(context.Background(), node, "/opt/queen/bin/start"); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		calls := strings.Split(strings.TrimSuffix(string(b), "\x1e"), "\x1e")
		if len(calls) != 2 {
			t.Fatalf("got %d ssh calls", len(calls))
		}
		// Everything before "--|host|" is the connection; only the command may differ.
		monitor, _, _ := strings.Cut(calls[0], "|--|192.0.2.10|")
		lifecycle, command, found := strings.Cut(calls[1], "|--|192.0.2.10|")
		if !found || monitor != lifecycle || !strings.Contains(lifecycle, "|-p|"+want+"|") || command != "/opt/queen/bin/start|" {
			t.Fatalf("monitoring and lifecycle differ:\n%s\n%s", calls[0], calls[1])
		}
	}
}

func TestLoadConfigChecksSSHPort(t *testing.T) {
	for port, ok := range map[string]bool{"2222": true, "0": true, "-1": false, "65536": false} {
		path := filepath.Join(t.TempDir(), "config.json")
		body := `{"ssh_key":"/k","known_hosts":"/h","nodes":[{"id":"gpu","kind":"nvidia","host":"192.0.2.1","user":"queen","ssh_port":` + port + `}]}`
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(path); (err == nil) != ok {
			t.Errorf("ssh_port %s: %v", port, err)
		}
	}
}

func TestRegistryKeepsConfigAddressByPort(t *testing.T) {
	r := &NodeRegistry{config: Config{Nodes: []Node{{ID: "static", Host: "192.0.2.9", SSHPort: 2222}}}, nodes: map[string]*monitoredNode{}}
	if r.conflict(NodeDraft{ID: "new", Host: "192.0.2.9", Port: 2222}, false) == nil {
		t.Error("the operator's own address was accepted again")
	}
	if got := r.View().Nodes[0].Port; got != 2222 {
		t.Errorf("console shows port %d", got)
	}
}
