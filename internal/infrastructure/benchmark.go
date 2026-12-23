package infrastructure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"ant-queen/internal/provider"
)

const benchmarkSamples=3
const benchmarkTokens=64

type BenchmarkSample struct {
	LatencyMS float64 `json:"latency_ms"`
	FirstOutputMS *float64 `json:"first_output_ms"`
	InputTokens *int64 `json:"input_tokens"`
	OutputTokens *int64 `json:"output_tokens"`
	TokensPerSecond *float64 `json:"tokens_per_second"`
	Error string `json:"error,omitempty"`
}
type Benchmark struct {
	Replica string `json:"replica"`
	Engine string `json:"engine"`
	Model string `json:"model"`
	State string `json:"state"`
	StartedAt time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Samples []BenchmarkSample `json:"samples"`
	Error string `json:"error,omitempty"`
}

// Benchmark reserves a single explicitly opted-in idle replica. Normal
// inference cannot enter this replica while reserved; Drain still waits for
// the admission and prevents any further benchmark sample from starting.
func (f *Fleet) reserveBenchmark(id string) (*replica,error) { return f.reserveBenchmarkSlots(id,1,nil) }

func (f *Fleet) reserveBenchmarkSlots(id string,slots int,plan *CapacityPlan) (*replica,error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.maintenanceLocked() {return nil,errors.New("maintenance step owns fleet lifecycle; finish or cancel it first")}
	for _,r:=range f.replicas {
		if r.view.ID!=id || !r.visible() { continue }
		v:=&r.view
		if slots<1 || slots>capacityMaxConcurrency {return nil,errors.New("invalid benchmark reservation")}
		p:=f.policy(v.Pool)
		if p.MaxInFlight>0 && f.poolInFlight(v.Pool)+slots>p.MaxInFlight { return nil,errors.New("pool admission limit reached") }
		if limit:=f.replicaTuning(r).MaxInFlight;limit>0 && slots>limit { return nil,errors.New("replica admission limit reached") }
		if plan!=nil && !capacityPlanAllowed(r.spec,*plan) {return nil,errors.New("capacity benchmark exceeds operator limits")}
		if why:=f.performanceGuardLocked(r,plan,time.Now());why!="" {return nil,errors.New(why)}
		if f.replicaRoutingReason(r,time.Now())!="" { return nil,errors.New("replica unavailable under routing policy") }
		if r.spec.BenchmarkModel=="" || f.cordoned[v.Node] || v.State!="active" || !ready(*v,time.Now()) || v.InFlight!=0 || v.Benchmarking || !v.Capabilities.Idle {
			return nil,errors.New("benchmark requires an opted-in, ready, idle replica with request gauges")
		}
		for _,m:=range v.Models {
			if m==r.spec.BenchmarkModel {
				v.Benchmarking=true
				r.benchmarkSlots=slots
				v.InFlight+=slots
				return r,nil
			}
		}
		return nil,errors.New("benchmark model is not discovered")
	}
	return nil,errors.New("replica not found")
}
func (f *Fleet) endBenchmark(r *replica) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.endBenchmarkLocked(r)
}
func (f *Fleet) endBenchmarkLocked(r *replica) {
	r.view.Benchmarking=false
	r.view.InFlight-=r.benchmarkSlots
	r.benchmarkSlots=0
	if f.cordoned[r.view.Node] && r.view.InFlight == 0 { clearIdleObservation(r) }
	if r.view.State=="draining" && r.view.InFlight==0 { r.view.State="drained" }
}
func (f *Fleet) benchmarkActive(r *replica) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return r.view.State=="active" && r.view.Benchmarking && ready(r.view,time.Now())
}
func (a *Analytics) StartBenchmark(f *Fleet,id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.config==nil || !a.config.Benchmark { return errors.New("benchmark is disabled") }
	if a.benchmarkRunning || time.Since(a.lastBenchmark)<time.Minute { return errors.New("benchmark already running or cooling down") }
	r,err:=f.reserveBenchmark(id)
	if err!=nil { return err }
	now:=time.Now().UTC()
	a.lastBenchmark=now
	a.benchmarkRunning=true
	a.benchmarks=append([]Benchmark{{Replica:id,Engine:r.adapter.Name(),Model:r.spec.BenchmarkModel,State:"running",StartedAt:now,Samples:[]BenchmarkSample{}}},a.benchmarks...)
	if len(a.benchmarks)>32 { a.benchmarks=a.benchmarks[:32] }
	go a.runBenchmark(f,r)
	return nil
}
func (a *Analytics) runBenchmark(f *Fleet,r *replica) {
	ctx,cancel:=context.WithTimeout(f.ctx,75*time.Second)
	defer cancel()
	defer func(){
		f.endBenchmark(r)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.benchmarkRunning=false
		now:=time.Now().UTC()
		a.benchmarks[0].FinishedAt=&now
		if a.benchmarks[0].Error!="" { a.benchmarks[0].State="failed" } else { a.benchmarks[0].State="completed" }
	}()
	for i:=0;i<benchmarkSamples;i++ {
		if !f.benchmarkActive(r) || !f.idle(ctx,r) || !f.benchmarkActive(r) {
			a.mu.Lock()
			a.benchmarks[0].Error="benchmark interrupted or engine busy; no further requests sent"
			a.mu.Unlock()
			return
		}
		s:=f.benchmarkRequest(ctx,r)
		a.mu.Lock()
		// Copy on append: concurrent view snapshots never observe a mutated backing array.
		a.benchmarks[0].Samples=append(append([]BenchmarkSample{},a.benchmarks[0].Samples...),s)
		if s.Error!="" { a.benchmarks[0].Error=s.Error }
		a.mu.Unlock()
		if s.Error!="" { return }
		f.awaitIdle(ctx,r)
	}
}
func (f *Fleet) benchmarkRequest(ctx context.Context,r *replica) BenchmarkSample {
	return f.benchmarkRequestWith(ctx,r,"List ten common fruits and describe each in a short phrase.",benchmarkTokens,20*time.Second)
}
func (f *Fleet) benchmarkRequestWith(ctx context.Context,r *replica,prompt string,maxTokens int,timeout time.Duration) (s BenchmarkSample) {
	ctx,cancel:=context.WithTimeout(ctx,timeout)
	defer cancel()
	start:=time.Now()
	defer func(){
		s.LatencyMS=float64(time.Since(start))/float64(time.Millisecond)
		if s.Error=="" && s.OutputTokens!=nil && s.LatencyMS>0 {
			v:=float64(*s.OutputTokens)/(s.LatencyMS/1000)
			s.TokensPerSecond=&v
		}
	}()
	// No user prompt, extra parameters, retries, or arbitrary URL. This
	// synthetic operator test never enters the customer request capture path.
	b:=benchmarkPayload(r.spec.BenchmarkModel,prompt,maxTokens)
	req,err:=http.NewRequestWithContext(ctx,http.MethodPost,r.origin.String()+"/v1/chat/completions",bytes.NewReader(b))
	if err!=nil { s.Error="benchmark request invalid"; return }
	req.Header.Set("Content-Type","application/json")
	req.Header.Set("Accept-Encoding","identity")
	if r.key!="" { req.Header.Set("Authorization","Bearer "+r.key) }
	client:=&http.Client{Transport:f.transport,CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}}
	res,err:=client.Do(req)
	if err!=nil { s.Error="benchmark request failed or timed out"; return }
	defer res.Body.Close()
	media,_,_:=mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode!=200 || media!="text/event-stream" { s.Error="engine did not return a successful SSE response"; return }
	reader:= &io.LimitedReader{R:res.Body,N:1<<20+1}
	done:=false
	err=provider.ReadSSE(reader,func(frame []byte)error{
		data:=bytes.TrimSpace(provider.SSEData(frame))
		if len(data)==0 { return nil }
		if bytes.Equal(data,[]byte("[DONE]")) { done=true; return nil }
		if done { return errors.New("unexpected data after completion") }
		var payload struct{
			Error json.RawMessage `json:"error"`
			Usage *struct{ Prompt *int64 `json:"prompt_tokens"`; Completion *int64 `json:"completion_tokens"` } `json:"usage"`
		}
		if json.Unmarshal(data,&payload)!=nil || (len(payload.Error)>0 && !bytes.Equal(payload.Error,[]byte("null"))) { return errors.New("invalid engine stream") }
		if s.FirstOutputMS==nil && provider.HasOutput(data) {
			v:=float64(time.Since(start))/float64(time.Millisecond); s.FirstOutputMS=&v
		}
		if payload.Usage!=nil {
			u:=provider.ParseUsage(data,"openai")
			if u.Known {
				if payload.Usage.Completion!=nil {v:=u.Output;s.OutputTokens=&v}
				if payload.Usage.Prompt!=nil {v:=u.Input;s.InputTokens=&v}
			}
		}
		return nil
	})
	if err!=nil || reader.N<=0 || !done || s.FirstOutputMS==nil { s.Error="incomplete, oversized, or invalid engine stream" }
	return
}

func benchmarkPayload(model,prompt string,maxTokens int) []byte {
	b,_:=json.Marshal(map[string]any{
		"model":model,"messages":[]map[string]string{{"role":"user","content":prompt}},
		"max_tokens":maxTokens,"temperature":0,"stream":true,"stream_options":map[string]bool{"include_usage":true},
	})
	return b
}
