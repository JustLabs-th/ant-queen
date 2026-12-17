package engines

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestContracts(t *testing.T) {
	for _, spec := range []struct{ kind, running, waiting, cache, tokens string }{
		{"vllm","vllm:num_requests_running","vllm:num_requests_waiting","vllm:kv_cache_usage_perc","vllm:generation_tokens_total"},
		{"tensorfold","tensorfold:requests_running","tensorfold:requests_waiting","tensorfold:kv_cache_usage_ratio","tensorfold:generation_tokens_total"},
		{"sglang","sglang:num_running_reqs","sglang:num_queue_reqs","sglang:token_usage","sglang:generation_tokens_total"},
		{"llama.cpp","llamacpp:requests_processing","llamacpp:requests_deferred","llamacpp:kv_cache_usage_ratio","llamacpp:tokens_predicted_total"},
	} {
		t.Run(spec.kind, func(t *testing.T) {
			body := fmt.Sprintf("%s{model=\"a b\"} 0\n%s{model=\"other\"} 1\n%s 0\n%s{pool=\"a\"} 0.2\n%s{pool=\"b\"} 0.7\n%s 12\n", spec.running,spec.running,spec.waiting,spec.cache,spec.cache,spec.tokens)
			m, err := Parse(spec.kind,body)
			if err != nil || !m.IdleKnown() || m.Idle() || *m.Running != 1 || *m.KVCache != .7 || *m.GeneratedTokens != 12 { t.Fatalf("bad normalization: %+v %v",m,err) }
			for _, value := range []string{"NaN", "-1", "0.5", "0 100", "bad"} {
				if m, err := Parse(spec.kind, spec.running+" "+value+"\n"+spec.waiting+" 0\n"); err == nil || m.Idle() { t.Fatalf("unsafe metric accepted %q",value) }
			}
			for _, body := range []string{spec.running+" 0\n", "different:running 0\ndifferent:waiting 0\n", spec.running+" 0\n"+spec.waiting+" 1\n"} {
				if m, _ := Parse(spec.kind,body); m.Idle() { t.Fatalf("unsafe idle %q",body) }
			}
			m, err = Parse(spec.kind,spec.running+" 0\n"+spec.waiting+" 0\n")
			if err != nil || !m.Idle() { t.Fatalf("idle not detected: %v %+v",err,m) }
		})
	}
	m, err := Parse("vllm","vllm:num_requests_running 0\nvllm:num_requests_waiting 0\nvllm:num_requests_swapped 1\n")
	if err != nil || m.Idle() { t.Fatal("swapped work was ignored") }
	m, err = Parse("tensorfold", "tensorfold:requests_running 0\ntensorfold:requests_waiting 0\ntensorfold:http_requests_active{route=\"chat_completions\"} 1\n")
	if err != nil || m.Idle() { t.Fatal("active TensorFold HTTP request was ignored") }
	if _,err := Parse("openai","vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n"); err == nil { t.Fatal("generic adapter must not infer idle") }
}

func TestRegistryAuthenticatedProbe(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		if r.Header.Get("Authorization") != "Bearer engine-secret" { t.Error("missing engine credential"); w.WriteHeader(401); return }
		switch r.URL.Path {
		case "/health": w.WriteHeader(200)
		case "/v1/models": fmt.Fprint(w,`{"data":[{"id":"qwen"}]}`)
		case "/metrics": fmt.Fprint(w,"tensorfold:requests_running 0\ntensorfold:requests_waiting 0\n")
		default: t.Error("unexpected endpoint"); w.WriteHeader(404)
		}
	}))
	defer s.Close()
	u,_ := url.Parse(s.URL)
	client:= &http.Client{Timeout:time.Second}
	for _, d := range Registry() {
		a,err:=New(d.Name,u,"engine-secret",client)
		if err != nil || a.Name()!=d.Name { t.Fatalf("invalid registration %v",err) }
		if err := a.Health(context.Background()); err != nil { t.Fatal(err) }
		if models,err:=a.Models(context.Background()); err != nil || len(models)!=1 || models[0]!="qwen" { t.Fatalf("invalid discovery %v %v",models,err) }
		m,err:=a.Metrics(context.Background())
		if d.Name=="tensorfold" && (err!=nil || !m.Idle()) { t.Fatalf("tensorfold metrics: %v",err) }
		if d.Name!="tensorfold" && m.Idle() { t.Fatal("wrong contract certified idle") }
	}
	if Valid("unknown") || !Valid("") || Name("")!="vllm" { t.Fatal("invalid defaults") }
}

func TestLlamaMultipleModelsRejected(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"a"},{"id":"b"}]}`)
		case "/metrics":
			fmt.Fprint(w, "llamacpp:requests_processing 0\nllamacpp:requests_deferred 0\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	origin, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := New("llama.cpp", origin, "", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.Models(context.Background()); err == nil {
		t.Fatal("router mode not supported")
	}
	if metrics, err := adapter.Metrics(context.Background()); err == nil || metrics.IdleKnown() {
		t.Fatal("multiple-model engine must not report idle gauges")
	}
}
