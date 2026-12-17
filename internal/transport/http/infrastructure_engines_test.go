package httptransport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"ant-queen/internal/config"
	"ant-queen/internal/infrastructure"
)

func TestEngineDraftOnlyRegisteredLiteralNode(t *testing.T) {
	nodes:=[]infrastructure.NodeRecord{
		{NodeDraft:infrastructure.NodeDraft{ID:"gpu",Host:"192.0.2.20",Fingerprint:"SHA256:pinned"},Source:"registry"},
		{NodeDraft:infrastructure.NodeDraft{ID:"metadata",Host:"169.254.169.254"},Source:"config"},
		{NodeDraft:infrastructure.NodeDraft{ID:"local",Host:"127.0.0.1"},Source:"config"},
		{NodeDraft:infrastructure.NodeDraft{ID:"dns",Host:"engine.lan"},Source:"config"},
		{NodeDraft:infrastructure.NodeDraft{ID:"unverified",Host:"192.0.2.21"},Source:"registry"},
	}
	d:=engineDraft{Name:"coding",Node:"gpu",Kind:"vllm",Scheme:"http",Port:8000,Key:"secret"}
	p,u,err:=draftEngine(d,nodes)
	if err!=nil || u.String()!="http://192.0.2.20:8000" || p.BaseURL!=u.String()+"/v1" || p.Fingerprint!="SHA256:pinned" {t.Fatalf("draft %+v %v %v",p,u,err)}
	for _,node:=range []string{"metadata","local","dns","unverified","other"} {x:=d;x.Node=node;if _,_,err:=draftEngine(x,nodes);err==nil {t.Fatal("accepted "+node)}}
	x:=d;x.Key="a\r\nheader";if _,_,err:=draftEngine(x,nodes);err==nil {t.Fatal("bad credential")}
	x=d;x.Kind="guessed";if _,_,err:=draftEngine(x,nodes);err==nil {t.Fatal("bad engine")}
	if _,ok:=currentEngine(p,nodes);!ok {t.Fatal("valid identity refused")}
	nodes[0].Fingerprint="SHA256:changed"
	if _,ok:=currentEngine(p,nodes);ok {t.Fatal("changed node identity accepted")}
	p.Fingerprint=nodes[0].Fingerprint
	p.BaseURL="http://192.0.2.21:8000/v1"
	if _,ok:=currentEngine(p,nodes);ok {t.Fatal("changed origin accepted")}
}

func TestEngineObservationExactReadOnlyContract(t *testing.T) {
	s:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.Method!="GET" || r.Header.Get("Authorization")!="Bearer fixture-key" {t.Error("unexpected probe")}
		switch r.URL.Path {
		case "/health": w.WriteHeader(200)
		case "/v1/models": _,_=w.Write([]byte(`{"data":[{"id":"local-model"}]}`))
		case "/metrics": _,_=w.Write([]byte("vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n"))
		default: t.Error("unexpected path");http.NotFound(w,r)
		}
	}))
	defer s.Close()
	u,_:=infrastructure.Origin(s.URL)
	v:=observeEngine(context.Background(),"vllm",u,"fixture-key",infrastructure.Client(4e9))
	if !v.Ready || len(v.Models)!=1 || v.Models[0]!="local-model" || !v.Capabilities.Idle || !v.Metrics.Idle() {t.Fatalf("probe %+v",v)}
	v=observeEngine(context.Background(),"openai",u,"fixture-key",infrastructure.Client(4e9))
	if !v.Ready || v.Capabilities.Idle || v.Capabilities.Metrics {t.Fatal("generic adapter inferred metrics")}
	// Redirects must not forward the key to a different origin.
	redirect:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){http.Redirect(w,r,s.URL+"/health",302)}))
	defer redirect.Close()
	u,_=infrastructure.Origin(redirect.URL)
	v=observeEngine(context.Background(),"vllm",u,"fixture-key",infrastructure.Client(4e9))
	if v.Ready || v.Capabilities.Health || !strings.Contains(v.Error,"health") {t.Fatal("redirect accepted")}
}

func TestUnauthenticatedEngineObservation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			http.Error(w, "unexpected authorization header", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(http.StatusOK)
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"local-model"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	origin, err := infrastructure.Origin(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if view := observeEngine(context.Background(), "openai", origin, config.UnauthenticatedEngineKey, server.Client()); !view.Ready {
		t.Fatalf("unauthenticated engine probe failed: %+v", view)
	}
}

func TestEngineInventoryRequiresNodeList(t *testing.T) {
	for _, tc := range []struct {
		payload string
		wantError bool
	}{
		{payload: "null", wantError: true},
		{payload: `{"enabled":true,"nodes":null}`, wantError: true},
		{payload: `{"enabled":true,"nodes":[]}`},
	} {
		t.Run(tc.payload, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.payload))
			}))
			defer server.Close()
			t.Setenv("QUEEN_INFRASTRUCTURE_URL", server.URL)
			t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN", strings.Repeat("t", 32))
			if _, err := engineInventory(context.Background()); (err != nil) != tc.wantError {
				t.Fatalf("inventory returned %v, want error=%v", err, tc.wantError)
			}
		})
	}
}

func TestDirectOnboardingRejectsFleetOrigins(t *testing.T) {
	var empty, invalid atomic.Bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+strings.Repeat("m", 32) {
			t.Error("unexpected inventory request")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/deployment-profiles":
			if empty.Load() {
				_, _ = w.Write([]byte(`{"enabled":false,"profiles":[]}`))
			} else {
				_, _ = w.Write([]byte(`{"enabled":true,"profiles":[{"id":"reserved","origin":"http://192.0.2.20:8000"}]}`))
			}
		case "/replicas":
			if invalid.Load() {
				_, _ = w.Write([]byte(`null`))
			} else if empty.Load() {
				_, _ = w.Write([]byte(`[]`))
			} else {
				_, _ = w.Write([]byte(`[{"id":"static","origin":"http://192.0.2.21:8000"}]`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL", s.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN", strings.Repeat("m", 32))
	check := func(origin string, wantStatus int) {
		t.Helper()
		u, err := infrastructure.Origin(origin)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		ok := checkDirectEngineOrigin(w, r, u)
		if ok != (wantStatus == 200) || w.Code != wantStatus {
			t.Fatalf("%s: allowed=%v, status=%d; want %d", origin, ok, w.Code, wantStatus)
		}
	}
	check("https://192.0.2.20:8000", 409)
	check("http://192.0.2.21:8000", 409)
	check("http://192.0.2.20:8001", 200)
	empty.Store(true)
	check("http://192.0.2.20:8000", 200)
	invalid.Store(true)
	check("http://192.0.2.20:8000", 503)
}
