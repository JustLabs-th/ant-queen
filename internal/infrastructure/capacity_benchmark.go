package infrastructure

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"ant-queen/internal/infrastructure/engines"
)

const (
	capacityMaxConcurrency=8
	capacityMaxPromptBytes=256<<10
	capacityMaxOutputTokens=512
	capacityMaxWaveBytes=1<<20
	capacityWaves=2
	capacityHistoryLimit=16
	capacityResultFreshness=24*time.Hour
)
type CapacityPlan struct {
	MaxConcurrency int `json:"max_concurrency"`
	PromptBytes int `json:"prompt_bytes"`
	OutputTokens int `json:"output_tokens"`
	FirstOutputTargetMS int `json:"first_output_target_ms"`
	LatencyTargetMS int `json:"latency_target_ms"`
}
func ValidateCapacityPlan(p CapacityPlan) error {
	if p.MaxConcurrency<1 || p.MaxConcurrency>capacityMaxConcurrency || p.PromptBytes<256 || p.PromptBytes>capacityMaxPromptBytes ||
		p.OutputTokens<16 || p.OutputTokens>capacityMaxOutputTokens || p.MaxConcurrency*p.PromptBytes>capacityMaxWaveBytes ||
		p.FirstOutputTargetMS<100 || p.FirstOutputTargetMS>60000 || p.LatencyTargetMS<p.FirstOutputTargetMS || p.LatencyTargetMS>60000 {
		return errors.New("invalid capacity plan; check concurrency, prompt/output bounds and latency targets")
	}
	return nil
}
func validateCapacityLimits(r ReplicaConfig) error {
	if r.BenchmarkMaxConcurrency==0 && r.BenchmarkMaxPromptBytes==0 && r.BenchmarkMaxOutputTokens==0 {return nil}
	if r.BenchmarkModel=="" || r.BenchmarkMaxConcurrency<1 || r.BenchmarkMaxConcurrency>capacityMaxConcurrency ||
		r.BenchmarkMaxPromptBytes<256 || r.BenchmarkMaxPromptBytes>capacityMaxPromptBytes ||
		r.BenchmarkMaxOutputTokens<16 || r.BenchmarkMaxOutputTokens>capacityMaxOutputTokens {
		return errors.New("capacity benchmarks require an exact model and all three operator ceilings")
	}
	return nil
}
func capacityPlanAllowed(r ReplicaConfig,p CapacityPlan) bool {
	return ValidateCapacityPlan(p)==nil && r.BenchmarkMaxConcurrency>=p.MaxConcurrency &&
		r.BenchmarkMaxPromptBytes>=p.PromptBytes && r.BenchmarkMaxOutputTokens>=p.OutputTokens
}
type CapacityTarget struct {
	Replica string `json:"replica"`
	Node string `json:"node"`
	Pool string `json:"pool"`
	Engine string `json:"engine"`
	Model string `json:"model"`
	MaxConcurrency int `json:"max_concurrency"`
	MaxPromptBytes int `json:"max_prompt_bytes"`
	MaxOutputTokens int `json:"max_output_tokens"`
	AvailableSlots int `json:"available_slots"`
	Ready bool `json:"ready"`
	Reason string `json:"reason,omitempty"`
	definition string
	epoch uint64
	schedulerConfigured bool
	schedulerCapability *WorkloadCapability
	schedulerTuning SchedulingTuning
}
type CapacityStage struct {
	Concurrency int `json:"concurrency"`
	Waves int `json:"waves"`
	Samples []BenchmarkSample `json:"samples"`
	Succeeded int `json:"succeeded"`
	DurationMS float64 `json:"duration_ms"`
	WorstFirstOutputMS *float64 `json:"worst_first_output_ms"`
	WorstLatencyMS *float64 `json:"worst_latency_ms"`
	PromptTokensMin *int64 `json:"prompt_tokens_min"`
	PromptTokensMax *int64 `json:"prompt_tokens_max"`
	AggregateTokensPerSecond *float64 `json:"aggregate_tokens_per_second"`
	Passed bool `json:"passed"`
	Reason string `json:"reason,omitempty"`
}
type CapacityRun struct {
	ID string `json:"id"`
	Replica string `json:"replica"`
	Node string `json:"node"`
	Pool string `json:"pool"`
	Engine string `json:"engine"`
	Model string `json:"model"`
	Plan CapacityPlan `json:"plan"`
	State string `json:"state"`
	StartedAt time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Stages []CapacityStage `json:"stages"`
	StopReason string `json:"stop_reason,omitempty"`
	definition string
	epoch uint64
}
type CapacityRecommendation struct {
	RunID string `json:"run_id"`
	Replica string `json:"replica"`
	Pool string `json:"pool"`
	Model string `json:"model"`
	HighestPassing int `json:"highest_passing"`
	SuggestedMaxInFlight int `json:"suggested_max_in_flight"`
	MeasuredTokensPerSecond float64 `json:"measured_tokens_per_second"`
	PromptTokensMin int64 `json:"prompt_tokens_min"`
	PromptTokensMax int64 `json:"prompt_tokens_max"`
	SuggestedWeight *int `json:"suggested_weight"`
	ComparableReplicas int `json:"comparable_replicas"`
}
type CapacityView struct {
	Enabled bool `json:"enabled"`
	Running bool `json:"running"`
	CooldownSeconds int `json:"cooldown_seconds"`
	Targets []CapacityTarget `json:"targets"`
	Runs []CapacityRun `json:"runs"`
	Recommendations []CapacityRecommendation `json:"recommendations"`
	Profiles []PerformanceProfile `json:"profiles"`
	Performance []PerformanceMeasurement `json:"performance"`
	Comparisons []PerformanceComparison `json:"comparisons"`
}

func (f *Fleet) capacityTargets() []CapacityTarget {
	f.mu.Lock();defer f.mu.Unlock()
	return f.capacityTargetsLocked(time.Now())
}

func (f *Fleet) capacityTargetsLocked(now time.Time) []CapacityTarget {
	out:=[]CapacityTarget{}
	for _,r:=range f.replicas {
		if !r.visible() || r.spec.BenchmarkMaxConcurrency==0 || r.spec.BenchmarkModel=="" {continue}
		v:=r.view
		t:=CapacityTarget{Replica:v.ID,Node:v.Node,Pool:v.Pool,Engine:v.Engine,Model:r.spec.BenchmarkModel,
			MaxConcurrency:r.spec.BenchmarkMaxConcurrency,MaxPromptBytes:r.spec.BenchmarkMaxPromptBytes,MaxOutputTokens:r.spec.BenchmarkMaxOutputTokens,
			AvailableSlots:r.spec.BenchmarkMaxConcurrency,definition:r.definition,epoch:r.epoch}
		if limit:=f.replicaTuning(r).MaxInFlight;limit>0 { t.AvailableSlots=min(t.AvailableSlots,limit) }
		if p:=f.policy(v.Pool);p.MaxInFlight>0 {t.AvailableSlots=min(t.AvailableSlots,max(0,p.MaxInFlight-f.poolInFlight(v.Pool)))}
		if scheduler:=f.scheduler[v.Pool];scheduler!=nil{t.schedulerConfigured=true;t.schedulerTuning=scheduler.policy.Tuning;if cap,ok:=scheduler.policy.Replicas[v.ID];ok{t.schedulerCapability=&cap}}
		t.Reason=f.replicaRoutingReason(r,now)
		if t.Reason=="" {t.Reason=f.performanceGuardLocked(r,nil,now)}
		if t.Reason=="" && (v.InFlight!=0 || !v.Capabilities.Idle || !v.Metrics.Idle()) {t.Reason="replica must be idle with observed request gauges"}
		if t.Reason=="" && !exactModel(v.Models,t.Model) {t.Reason="benchmark model not advertised"}
		if t.Reason=="" && t.AvailableSlots==0 {t.Reason="pool capacity reached"}
		t.Ready=t.Reason==""
		out=append(out,t)
	}
	return out
}

func (a *Analytics) CapacityView(f *Fleet) CapacityView {
	a.mu.Lock();defer a.mu.Unlock()
	now:=time.Now()
	v:=CapacityView{Enabled:a.config!=nil && a.config.Benchmark && a.config.CapacityBenchmark,Running:a.benchmarkRunning,
		Targets:[]CapacityTarget{},Runs:append([]CapacityRun{},a.capacityRuns...),Recommendations:[]CapacityRecommendation{},Profiles:performanceProfiles(),Performance:[]PerformanceMeasurement{},Comparisons:[]PerformanceComparison{}}
	if left:=time.Minute-now.Sub(a.lastBenchmark);left>0 {v.CooldownSeconds=int(math.Ceil(left.Seconds()))}
	if f!=nil {v.Targets=f.capacityTargets()}
	if v.Enabled {v.Recommendations=capacityRecommendations(v.Runs,v.Targets,now);v.Performance,v.Comparisons=performanceReport(v.Runs,v.Targets,now)}
	return v
}
func capacityStages(maximum int) []int {
	out:=[]int{}
	for n:=1;n<maximum;n*=2 {out=append(out,n)}
	return append(out,maximum)
}

// Fixed ASCII synthetic workload, exactly the selected prompt byte length.
// A per-request nonce near the beginning discourages identical-prefix reuse.
func capacityPrompt(bytes int,run string,sequence int) string {
	prefix:=fmt.Sprintf("Capacity exercise %s-%d. Write a long numbered list of distinct everyday items with short descriptions. Continue until the output limit. Reference text: ",run,sequence)
	if len(prefix)>=bytes {return prefix[:bytes]}
	block:=" alpha river garden window paper clock bridge mountain cloud orange train ocean silver green road stone "
	body:=prefix+strings.Repeat(block,(bytes-len(prefix)+len(block)-1)/len(block))
	return body[:bytes]
}

func (a *Analytics) StartCapacityBenchmark(f *Fleet,id string,p CapacityPlan) error {
	if err:=ValidateCapacityPlan(p);err!=nil {return err}
	a.mu.Lock();defer a.mu.Unlock()
	if a.config==nil || !a.config.Benchmark || !a.config.CapacityBenchmark {return errors.New("capacity benchmark is disabled")}
	if a.benchmarkRunning || time.Since(a.lastBenchmark)<time.Minute {return errors.New("benchmark already running or cooling down")}
	r,err:=f.reserveBenchmarkSlots(id,p.MaxConcurrency,&p)
	if err!=nil {return err}
	now:=time.Now().UTC()
	f.mu.Lock()
	run:=CapacityRun{ID:fmt.Sprintf("%d",now.UnixNano()),Replica:r.view.ID,Node:r.view.Node,Pool:r.view.Pool,Engine:r.view.Engine,Model:r.spec.BenchmarkModel,
		Plan:p,State:"running",StartedAt:now,Stages:[]CapacityStage{},definition:r.definition,epoch:r.epoch}
	f.mu.Unlock()
	a.lastBenchmark=now
	a.benchmarkRunning=true
	a.capacityRuns=append([]CapacityRun{run},a.capacityRuns...)
	if len(a.capacityRuns)>capacityHistoryLimit {a.capacityRuns=a.capacityRuns[:capacityHistoryLimit]}
	go a.runCapacityBenchmark(f,r,run)
	return nil
}

// Check again immediately before committing each wave. The reservation already
// counts all planned slots in Fleet admission; drain blocks future waves and
// waits for every request in the committed wave to finish normally.
func (f *Fleet) capacityWaveAllowed(r *replica,m engines.Metrics,plan CapacityPlan) bool {
	f.mu.Lock();defer f.mu.Unlock()
	v:=r.view
	if !r.visible() || v.State!="active" || !v.Benchmarking || f.cordoned[v.Node] ||
		!ready(v,time.Now()) || !exactModel(v.Models,r.spec.BenchmarkModel) || !m.Idle() || r.benchmarkSlots<1 {return false}
	if f.performanceGuardLocked(r,&plan,time.Now())!="" {return false}
	p:=f.policy(v.Pool)
	if p.MaxInFlight>0 && f.poolInFlight(v.Pool)>p.MaxInFlight {return false}
	if limit:=f.replicaTuning(r).MaxInFlight;limit>0 && r.benchmarkSlots>limit {return false}
	if p.MaxWaiting>0 && (!validGauge(m.Waiting,false) || *m.Waiting>=float64(p.MaxWaiting)) {return false}
	if p.MaxKVRatio>0 && (!validGauge(m.KVCache,true) || *m.KVCache>=p.MaxKVRatio) {return false}
	return true
}

func summarizeCapacity(stage CapacityStage,p CapacityPlan) CapacityStage {
	stage.Succeeded=0
	stage.Passed=false
	stage.Reason=""
	var total int64
	completeUsage:=true
	minOutput:=(int64(p.OutputTokens)*8+9)/10
	targetMet:=true
	sufficientOutput:=true
	for _,s:=range stage.Samples {
		if s.Error!="" {continue}
		stage.Succeeded++
		if stage.WorstLatencyMS==nil || s.LatencyMS>*stage.WorstLatencyMS {v:=s.LatencyMS;stage.WorstLatencyMS=&v}
		if s.FirstOutputMS!=nil && (stage.WorstFirstOutputMS==nil || *s.FirstOutputMS>*stage.WorstFirstOutputMS) {v:=*s.FirstOutputMS;stage.WorstFirstOutputMS=&v}
		if s.FirstOutputMS==nil || *s.FirstOutputMS>float64(p.FirstOutputTargetMS) || s.LatencyMS>float64(p.LatencyTargetMS) {targetMet=false}
		if s.InputTokens==nil || *s.InputTokens<=0 || s.OutputTokens==nil || *s.OutputTokens<=0 || *s.OutputTokens>int64(p.OutputTokens) {completeUsage=false;continue}
		if *s.OutputTokens<minOutput {sufficientOutput=false}
		if stage.PromptTokensMin==nil || *s.InputTokens<*stage.PromptTokensMin {v:=*s.InputTokens;stage.PromptTokensMin=&v}
		if stage.PromptTokensMax==nil || *s.InputTokens>*stage.PromptTokensMax {v:=*s.InputTokens;stage.PromptTokensMax=&v}
		total+=*s.OutputTokens
	}
	switch {
	case stage.Succeeded!=len(stage.Samples):stage.Reason="one or more requests failed"
	case stage.Waves!=capacityWaves || len(stage.Samples)!=capacityWaves*stage.Concurrency:stage.Reason="stage incomplete"
	case !completeUsage:stage.Reason="complete valid engine-reported token usage unavailable"
	case !sufficientOutput:stage.Reason="output shorter than 80% of requested tokens"
	case !targetMet:stage.Reason="first output or latency target exceeded"
	default:stage.Passed=true
	}
	if completeUsage && stage.Succeeded==len(stage.Samples) && len(stage.Samples)>0 && stage.DurationMS>0 {
		v:=float64(total)*1000/stage.DurationMS;stage.AggregateTokensPerSecond=&v
	}
	return stage
}

func (a *Analytics) runCapacityBenchmark(f *Fleet,r *replica,run CapacityRun) {
	ctx,cancel:=context.WithTimeout(f.ctx,8*time.Minute)
	defer cancel()
	defer func(){
		f.endBenchmark(r)
		now:=time.Now().UTC()
		run.FinishedAt=&now
		a.mu.Lock();defer a.mu.Unlock()
		a.capacityRuns[0]=run
		a.benchmarkRunning=false
		a.lastBenchmark=now
	}()
	sequence:=0
	run.State="completed"
	for _,n:=range capacityStages(run.Plan.MaxConcurrency) {
		stage:=CapacityStage{Concurrency:n,Samples:[]BenchmarkSample{}}
		for wave:=0;wave<capacityWaves;wave++ {
			if ctx.Err()!=nil || !f.benchmarkActive(r) {
				run.State="interrupted";run.StopReason="benchmark interrupted or replica draining";break
			}
			m,err:=r.adapter.Metrics(ctx)
			if err!=nil || !f.capacityWaveAllowed(r,m,run.Plan) {
				run.State="interrupted";run.StopReason="idle, health or routing capacity check failed; no further waves sent";break
			}
			start:=time.Now()
			samples:=make([]BenchmarkSample,n)
			var wg sync.WaitGroup
			for i:=0;i<n;i++ {
				sequence++
				prompt:=capacityPrompt(run.Plan.PromptBytes,run.ID,sequence)
				wg.Add(1)
				go func(i int,prompt string){defer wg.Done();samples[i]=f.benchmarkRequestWith(ctx,r,prompt,run.Plan.OutputTokens,60*time.Second)}(i,prompt)
			}
			wg.Wait()
			stage.DurationMS+=float64(time.Since(start))/float64(time.Millisecond)
			stage.Waves++
			f.awaitIdle(ctx,r)
			stage.Samples=append(stage.Samples,samples...)
			if ctx.Err()!=nil || !f.benchmarkActive(r) {run.State="interrupted";run.StopReason="benchmark interrupted or replica draining";break}
			failed:=false
			for _,s:=range samples {if s.Error!="" {failed=true;break}}
			if failed {run.State="failed";run.StopReason="request failed; inspect engine before retrying";break}
			// Do not repeat a wave that already violated the latency targets.
			for _,s:=range samples {
				if s.FirstOutputMS==nil || *s.FirstOutputMS>float64(run.Plan.FirstOutputTargetMS) || s.LatencyMS>float64(run.Plan.LatencyTargetMS) {
					run.StopReason="first output or latency target exceeded";break
				}
			}
			if run.StopReason!="" {break}
		}
		stage=summarizeCapacity(stage,run.Plan)
		run.Stages=append(append([]CapacityStage{},run.Stages...),stage)
		// Publish immutable stage slices; the current run stays running until
		// the reservation is released, even when a stage has failed.
		a.mu.Lock();progress:=run;progress.State="running";a.capacityRuns[0]=progress;a.mu.Unlock()
		if run.State!="completed" || !stage.Passed {
			if run.StopReason=="" {run.StopReason=stage.Reason}
			return
		}
	}
	if !f.benchmarkActive(r) || ctx.Err()!=nil {run.State="interrupted";run.StopReason="replica changed before benchmark completion"}
}

// Recommend only a measured, passing stage. For headroom, choose the next
// lower measured passing level if one exists. A failed/interrupted run cannot
// recommend capacity; a stopped escalation on SLO/usage may retain a lower
// fully measured passing stage.
func capacityRecommendations(runs []CapacityRun,targets []CapacityTarget,now time.Time) []CapacityRecommendation {
	type measured struct {rec CapacityRecommendation;plan CapacityPlan}
	latest:=map[string]bool{}
	current:=map[string]CapacityTarget{}
	for _,t:=range targets {current[t.Replica]=t}
	entries:=[]measured{}
	for _,run:=range runs {
		if latest[run.Replica] {continue};latest[run.Replica]=true
		t,ok:=current[run.Replica]
		if !ok || t.definition!=run.definition || t.epoch!=run.epoch || run.State!="completed" || run.FinishedAt==nil ||
			!freshAt(*run.FinishedAt,now,capacityResultFreshness) || t.Model!=run.Model || t.Pool!=run.Pool {continue}
		passing:=[]CapacityStage{}
		for _,s:=range run.Stages {
			if !s.Passed || s.AggregateTokensPerSecond==nil || *s.AggregateTokensPerSecond<=0 || s.PromptTokensMin==nil || s.PromptTokensMax==nil {break}
			passing=append(passing,s)
		}
		if len(passing)==0 {continue}
		highest:=passing[len(passing)-1]
		s:=highest
		if len(passing)>1 {s=passing[len(passing)-2]}
		entries=append(entries,measured{CapacityRecommendation{RunID:run.ID,Replica:run.Replica,Pool:run.Pool,Model:run.Model,
			HighestPassing:highest.Concurrency,SuggestedMaxInFlight:s.Concurrency,MeasuredTokensPerSecond:*s.AggregateTokensPerSecond,
			PromptTokensMin:*s.PromptTokensMin,PromptTokensMax:*s.PromptTokensMax},run.Plan})
	}
	out:=[]CapacityRecommendation{}
	for _,entry:=range entries {
		r:=entry.rec
		// Compare identical workload and targets, allowing different tested
		// concurrency ceilings; actual prompt token counts must be within 5%.
		minTPS:=r.MeasuredTokensPerSecond
		lo,hi:=r.PromptTokensMin,r.PromptTokensMax
		for _,other:=range entries {
			o:=other.rec
			if o.Pool!=r.Pool || o.Model!=r.Model || entry.plan.PromptBytes!=other.plan.PromptBytes ||
				entry.plan.OutputTokens!=other.plan.OutputTokens || entry.plan.FirstOutputTargetMS!=other.plan.FirstOutputTargetMS || entry.plan.LatencyTargetMS!=other.plan.LatencyTargetMS {continue}
			lo,hi=min(lo,o.PromptTokensMin),max(hi,o.PromptTokensMax)
			r.ComparableReplicas++
			minTPS=math.Min(minTPS,o.MeasuredTokensPerSecond)
		}
		if lo<=0 || float64(hi)>1.05*float64(lo) {r.ComparableReplicas=0}
		if r.ComparableReplicas>=2 {w:=int(math.Round(math.Min(100,r.MeasuredTokensPerSecond/minTPS)));r.SuggestedWeight=&w}
		out=append(out,r)
	}
	sort.Slice(out,func(i,j int)bool{return out[i].Replica<out[j].Replica})
	return out
}
