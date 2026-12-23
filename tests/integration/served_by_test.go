package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"ant-queen/internal/config"
	"ant-queen/internal/infrastructure"
	"ant-queen/internal/store"
)

// A request can be followed from its ID to the replica, the command that started it and its GPUs, and only Queen's
// own controller is believed about that.
func TestAttemptNamesTheReplicaThatAnswered(t *testing.T) {
	const operation, gpu = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "GPU-aaaa1111-2222-3333-4444-555566667777"
	answer := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Queen-Replica", "coding-a")
		w.Header().Set("X-Queen-Node", "gpu-lab")
		w.Header().Set("X-Queen-Operation", operation)
		w.Header().Set("X-Queen-Devices", gpu)
		if strings.Contains(string(body), `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"hi"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	})
	controller, stranger := httptest.NewServer(answer), httptest.NewServer(answer)
	defer controller.Close()
	defer stranger.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL", controller.URL)
	f := newFixture(t, func(c *config.Config) {
		for name, origin := range map[string]string{"managed": controller.URL, "stranger": stranger.URL} {
			c.Providers[name] = config.Provider{Type: "openai", BaseURL: origin + "/pools/coding/v1", APIKey: "routing"}
			m := c.Models["fast"]
			m.Provider = name
			c.Models[name] = m
		}
	})
	_, key, err := f.rt.Store.CreateKey(t.Context(), store.Key{Name: "lab", Models: []string{"managed", "stranger"}, RPM: 100, Concurrency: 5})
	if err != nil {
		t.Fatal(err)
	}
	servedBy := func(model string, stream bool) *infrastructure.ServedBy {
		t.Helper()
		status, b, h := f.call("POST", "/v1/chat/completions", key, chat(model, stream), false)
		if status != 200 {
			t.Fatalf("%d %s", status, b)
		}
		for name := range h {
			if strings.HasPrefix(name, "X-Queen-") {
				t.Fatal("the caller was told about the infrastructure", name)
			}
		}
		id := h.Get("X-Request-ID")
		f.waitRequest(id, "completed")
		_, b, _ = f.call("GET", "/admin/api/requests/"+id, "", "", true)
		var detail struct {
			Attempts []struct {
				ServedBy *infrastructure.ServedBy `json:"served_by"`
			} `json:"attempts"`
		}
		if json.Unmarshal(b, &detail) != nil || len(detail.Attempts) != 1 {
			t.Fatalf("%s", b)
		}
		return detail.Attempts[0].ServedBy
	}
	want := &infrastructure.ServedBy{Pool: "coding", Replica: "coding-a", Node: "gpu-lab", Operation: operation, Devices: []string{gpu}}
	for _, stream := range []bool{false, true} {
		if got := servedBy("managed", stream); !reflect.DeepEqual(got, want) {
			t.Fatalf("%+v", got)
		}
	}
	if got := servedBy("stranger", false); got != nil {
		t.Fatalf("%+v", got)
	}
}
