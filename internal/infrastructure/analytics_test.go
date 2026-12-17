package infrastructure

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func ptr(v float64) *float64 { return &v }
func TestAnalyticsHistoryAlertsAndPersistence(t *testing.T) {
	cfg:=Config{Nodes:[]Node{{ID:"gpu"}}, Replicas:[]ReplicaConfig{{ID:"engine"}},Analytics:&AnalyticsConfig{HistoryPath:filepath.Join(t.TempDir(),"history.json")}}
	a,err:=NewAnalytics(cfg)
	if err!=nil { t.Fatal(err) }
	now:=time.Now().UTC().Add(-5*time.Minute)
	n:=Sample{ID:"gpu",Status:"online",CPU:ptr(21),MemoryTotal:ptr(100),MemoryUsed:ptr(50),GPUs:[]GPU{{Temperature:ptr(90),Utilization:ptr(30)}}}
	a.record(now,[]Sample{n},nil)
	if len(a.View().Alerts)!=0 { t.Fatal("alert fired too early") }
	a.record(now.Add(time.Minute),[]Sample{n},nil)
	if alerts:=a.View().Alerts; len(alerts)!=1 || alerts[0].State!="firing" { t.Fatalf("missing alert %+v",alerts) }
	n.Status="stale"
	a.record(now.Add(2*time.Minute),[]Sample{n},nil)
	p,ok:=a.History("node","gpu")
	if !ok || len(p)!=3 || p[0].Memory==nil || *p[0].Memory!=50 || p[2].Temperature!=nil { t.Fatalf("bad history %+v",p) }
	if a.View().Alerts[0].State!="firing" { t.Fatal("unknown reading falsely resolved temperature") }
	n.Status="online"
	n.GPUs[0].Temperature=ptr(60)
	a.record(now.Add(3*time.Minute),[]Sample{n},nil)
	if alerts:=a.View().Alerts; len(alerts)!=1 || alerts[0].State!="resolved" { t.Fatalf("missing resolution %+v",alerts) }
	a.save()
	if a.View().StorageError!="" { t.Fatal(a.View().StorageError) }
	b,err:=NewAnalytics(cfg)
	if err!=nil { t.Fatal(err) }
	q,_:=b.History("node","gpu")
	if len(q)!=4 || q[2].Temperature!=nil { t.Fatalf("history did not survive restart %+v",q) }
	if _,ok:=b.History("node","unknown");ok { t.Fatal("unknown series accepted") }
}

func TestHistoryRejectsNullFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	cfg := Config{Analytics: &AnalyticsConfig{HistoryPath: path}}
	for _, tc := range []struct {
		name      string
		json      string
		wantError  bool
	}{
		{name: "null", json: "null", wantError: true},
		{name: "empty object", json: "{}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.json), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := NewAnalytics(cfg)
			if (err != nil) != tc.wantError {
				t.Fatalf("NewAnalytics returned %v, want error=%v", err, tc.wantError)
			}
		})
	}
}

func TestHistoryBounded(t *testing.T) {
	a,err:=NewAnalytics(Config{Nodes:[]Node{{ID:"gpu"}},Analytics:&AnalyticsConfig{}})
	if err!=nil { t.Fatal(err) }
	now:=time.Now().UTC().Add(-25*time.Hour)
	for i:=0;i<1501;i++ { a.record(now.Add(time.Duration(i)*time.Minute),[]Sample{{ID:"gpu",Status:"offline"}},nil) }
	p,_:=a.History("node","gpu")
	if len(p)!=historyLimit || p[len(p)-1].At.Sub(p[0].At)>historyRetention { t.Fatalf("unbounded history: %d",len(p)) }
}

func TestBenchmarkBoundedAndAuthorized(t *testing.T) {
	var calls atomic.Int32
	s:=testEngine(t,"qwen",func(w http.ResponseWriter,r *http.Request){
		calls.Add(1)
		var body struct { Model string `json:"model"`; MaxTokens int `json:"max_tokens"`; Stream bool `json:"stream"` }
		if json.NewDecoder(r.Body).Decode(&body)!=nil || body.Model!="qwen" || body.MaxTokens!=benchmarkTokens || !body.Stream { t.Error("invalid benchmark workload") }
		// Wait beyond coarse clock resolution so the fixture has a measurable rate.
		time.Sleep(25 * time.Millisecond)
		w.Header().Set("Content-Type","text/event-stream")
		fmt.Fprint(w,"data: {\"choices\":[{\"delta\":{\"content\":\"fruit\"}}]}\n\ndata: {\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5}}\n\ndata: [DONE]\n\n")
	},func()string{return "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n"})
	f:=testFleet(t,s.URL)
	f.replicas[0].spec.BenchmarkModel="qwen"
	a,_:=NewAnalytics(Config{Analytics:&AnalyticsConfig{Benchmark:true}})
	action(t,f,"r0","resume",200)
	management,routing:=strings.Repeat("m",32),strings.Repeat("r",32)
	h:=Handler(New(Config{}),f,management,routing,a)
	check:=func(method,path,token string,want int) {
		t.Helper()
		req:=httptest.NewRequest(method,path,nil);req.Header.Set("Authorization","Bearer "+token)
		w:=httptest.NewRecorder();h.ServeHTTP(w,req)
		if w.Code!=want { t.Fatalf("%s: got %d want %d: %s",path,w.Code,want,w.Body.String()) }
	}
	check("GET","/analytics",routing,401)
	check("GET","/history/node/gpu",routing,401)
	check("POST","/benchmarks/r0",routing,401)
	check("POST","/benchmarks/r0",management,202)
	check("POST","/benchmarks/r0",management,409)
	deadline:=time.Now().Add(4*time.Second)
	for time.Now().Before(deadline) {
		v:=a.View()
		if len(v.Benchmarks)>0 && v.Benchmarks[0].State!="running" {
			b:=v.Benchmarks[0]
			if b.State!="completed" || len(b.Samples)!=3 || calls.Load()!=3 { t.Fatalf("invalid benchmark %+v",b) }
			for _,sample:=range b.Samples { if sample.FirstOutputMS==nil || sample.OutputTokens==nil || *sample.OutputTokens!=5 || sample.TokensPerSecond==nil { t.Fatalf("missing benchmark measurement %+v",sample) } }
			if f.Views()[0].Benchmarking || f.Views()[0].InFlight!=0 { t.Fatal("admission leaked") }
			return
		}
		time.Sleep(10*time.Millisecond)
	}
	t.Fatal("benchmark timed out")
}

func TestBenchmarkReservationDrain(t *testing.T) {
	entered,finish:=make(chan struct{}),make(chan struct{})
	defer func(){select {case <-finish:default:close(finish)}}()
	var calls atomic.Int32
	s:=testEngine(t,"qwen",func(w http.ResponseWriter,r *http.Request){
		calls.Add(1)
		w.Header().Set("Content-Type","text/event-stream")
		fmt.Fprint(w,"data: {\"choices\":[{\"delta\":{\"content\":\"fruit\"}}]}\n\n")
		w.(http.Flusher).Flush()
		close(entered)
		select {case <-finish:fmt.Fprint(w,"data: [DONE]\n\n");case <-r.Context().Done():}
	},func()string{return "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n"})
	f:=testFleet(t,s.URL)
	f.replicas[0].spec.BenchmarkModel="qwen"
	a,_:=NewAnalytics(Config{Analytics:&AnalyticsConfig{Benchmark:true}})
	action(t,f,"r0","resume",200)
	if err:=a.StartBenchmark(f,"r0");err!=nil {t.Fatal(err)}
	select {case <-entered:case <-time.After(3*time.Second): t.Fatal("benchmark failed to enter")}
	if f.admit("pool","qwen")!=nil {t.Fatal("production admitted to benchmark replica")}
	action(t,f,"r0","drain",200)
	action(t,f,"r0","stop",409)
	close(finish)
	waitState(t,f,"drained")
	if calls.Load()!=1 {t.Fatal("benchmark continued after drain")}
}

func TestBenchmarkDisabledAndBusy(t *testing.T) {
	a,_:=NewAnalytics(Config{})
	if a.StartBenchmark(nil,"r0")==nil {t.Fatal("disabled benchmark accepted")}
	ctx,cancel:=context.WithCancel(context.Background());defer cancel()
	f,_:=NewFleet(ctx,Config{})
	b,_:=NewAnalytics(Config{Analytics:&AnalyticsConfig{Benchmark:true}})
	if b.StartBenchmark(f,"missing")==nil {t.Fatal("unknown replica accepted")}
}
