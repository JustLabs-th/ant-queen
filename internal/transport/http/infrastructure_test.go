package httptransport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ant-queen/internal/infrastructure"
)

func TestInfrastructureDisabled(t *testing.T) {
	t.Setenv("QUEEN_INFRASTRUCTURE_URL", "")
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN", "")
	w := httptest.NewRecorder()
	infrastructureHandler()(w, httptest.NewRequest(http.MethodGet, "/nodes", nil))
	var result infrastructure.Snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Enabled || w.Code != 200 {
		t.Fatalf("unexpected response: %d %s", w.Code, w.Body.String())
	}
}

func TestInfrastructureProxy(t *testing.T) {
	token := strings.Repeat("x", 32)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/nodes" || r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Cookie") != "" {
			t.Error("unexpected upstream request")
		}
		_, _ = w.Write([]byte("{\"enabled\":true,\"nodes\":[]}"))
	}))
	defer s.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL", s.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN", token)
	r := httptest.NewRequest(http.MethodGet, "/nodes", nil)
	r.Header.Set("Authorization", "Bearer browser")
	r.Header.Set("Cookie", "private=value")
	w := httptest.NewRecorder()
	infrastructureHandler()(w,r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "\"enabled\":true") { t.Fatalf("unexpected response: %d %s", w.Code, w.Body.String()) }
}


func TestReplicaControlProxy(t *testing.T) {
	token := strings.Repeat("m", 32)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/replicas/test/drain" ||
			r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Cookie") != "" ||
			r.Header.Get("X-Gateway-Admin") != "" {
			t.Error("unexpected control request")
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":true}`))
	}))
	defer s.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL", s.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN", token)
	req := httptest.NewRequest(http.MethodPost, "/replicas/test/drain", nil)
	req.Header.Set("Cookie", "browser-secret")
	req.Header.Set("X-Gateway-Admin", "1")
	w := httptest.NewRecorder()
	infrastructureControlProxy(w, req, "/replicas/test/drain")
	if w.Code != http.StatusAccepted || w.Body.String() != `{"accepted":true}` {
		t.Fatalf("unexpected response %d %s", w.Code, w.Body.String())
	}
}

func TestInfrastructureNodeRegistryTypedProxy(t *testing.T) {
	token:=strings.Repeat("m",32)
	s:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		var d infrastructure.NodeDraft
		if r.Method!="POST" || r.URL.Path!="/node-registry/test" ||
			r.Header.Get("Authorization")!="Bearer "+token || r.Header.Get("Cookie")!="" ||
			r.Header.Get("Content-Type")!="application/json" || infrastructure.DecodeNodeJSON(r.Body,&d)!=nil || d.ID!="gpu" {
			t.Error("invalid proxied request")
		}
		_,_=w.Write([]byte(`{"verified":false}`))
	}))
	defer s.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL",s.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN",token)
	req:=httptest.NewRequest("POST","/infrastructure/node-registry/test",nil)
	req.Header.Set("Cookie","secret")
	req.Header.Set("Authorization","Bearer browser")
	w:=httptest.NewRecorder()
	infrastructureProxy(w,req,"/node-registry/test",strings.NewReader(`{"id":"gpu"}`),time.Second)
	if w.Code!=200 || w.Body.String()!=`{"verified":false}` {t.Fatalf("bad response %d %s",w.Code,w.Body.String())}
}
