package infrastructure

import (
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestReadServedBy(t *testing.T) {
	want := ServedBy{Pool: "coding", Replica: "coding-a", Node: "gpu", Operation: strings.Repeat("A", 26), Devices: []string{gpuA, gpuB}}
	h := http.Header{}
	want.writeTo(h)
	if got, ok := ReadServedBy("coding", h); !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v %v", got, ok)
	}
	// Bad optional evidence is left out; the replica itself is still known.
	h.Set(servedOperationHeader, "<script>")
	h.Set(servedDevicesHeader, gpuA+",0")
	if got, ok := ReadServedBy("coding", h); !ok || got.Operation != "" || got.Devices != nil || got.Replica != "coding-a" {
		t.Fatalf("%+v %v", got, ok)
	}
	h.Set(servedReplicaHeader, "../etc")
	if _, ok := ReadServedBy("coding", h); ok {
		t.Fatal("invalid replica accepted")
	}
	if _, ok := ReadServedBy("coding", http.Header{}); ok {
		t.Fatal("an answer without evidence was accepted")
	}
}

func TestRequestNamesItsReplicaCommandAndGPUs(t *testing.T) {
	c, m := labConfig(t)
	engine := testEngine(t, "model", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(servedReplicaHeader, "forged")
		w.Header().Set(servedDevicesHeader, gpuB)
		_, _ = io.WriteString(w, "{}")
	}, func() string { return "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n" })
	c.Nodes[0].EngineURL = engine.URL
	f, _ := labFleet(t, c, m)
	id := ask(t, f, "start", ReplicaRequest{}, 202)
	waitOperation(t, f, id, operationSucceeded)
	ask(t, f, "resume", ReplicaRequest{}, 200)

	route := func() ServedBy {
		t.Helper()
		w := httptest.NewRecorder()
		f.Route(w, httptest.NewRequest("POST", "/", strings.NewReader(`{"model":"model"}`)), "pool")
		if w.Code != 200 || len(w.Header().Values(servedReplicaHeader)) != 1 {
			t.Fatal(w.Code, w.Header())
		}
		served, ok := ReadServedBy("pool", w.Header())
		if !ok {
			t.Fatal(w.Header())
		}
		return served
	}
	if got, want := route(), (ServedBy{Pool: "pool", Replica: "coding", Node: "gpu", Operation: id, Devices: []string{gpuA}}); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}

	// Somebody restarted the service on the machine: Queen's start did not start this process.
	m.set(func(m *labMachine) { m.pid++ })
	if _, err := f.observeService(f.replicas[0]); err != nil {
		t.Fatal(err)
	}
	if got := route(); got.Operation != "" || got.Replica != "coding" {
		t.Fatalf("%+v", got)
	}
	// Without proof of the placement no GPU is named.
	m.set(func(m *labMachine) { m.gpus = []string{gpuB} })
	if _, err := f.observeService(f.replicas[0]); err != nil {
		t.Fatal(err)
	}
	if got := route(); got.Devices != nil {
		t.Fatalf("%+v", got)
	}
}
