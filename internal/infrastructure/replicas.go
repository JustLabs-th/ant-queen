package infrastructure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"ant-queen/internal/infrastructure/engines"
)

// ReplicaConfig is operator-owned. One engine belongs to one pool; never put the same
// actual engine behind multiple origins. Lifecycle executables are fixed remote paths.
type ReplicaConfig struct {
	ID         string `json:"id"`
	Node       string `json:"node"`
	Pool       string `json:"pool"`
	EngineURL  string `json:"engine_url,omitempty"`
	EngineType string `json:"engine,omitempty"`
	APIKeyEnv  string `json:"api_key_env,omitempty"`
	Start      string `json:"start_script,omitempty"`
	Stop       string `json:"stop_script,omitempty"`
	// Status prints a ServiceReport. With it Queen checks the service, its model revision and
	// its exact GPUs on the machine; without it a profile only has its endpoint as evidence.
	Status string `json:"status_script,omitempty"`
	Devices []string `json:"devices,omitempty"`
	ModelRevision string `json:"model_revision,omitempty"`
	// How long a command may take, and separately how long the model may take to load.
	CommandTimeout int `json:"command_timeout_seconds,omitempty"`
	LoadTimeout int `json:"load_timeout_seconds,omitempty"`
	BenchmarkModel string `json:"benchmark_model,omitempty"`
	BenchmarkMaxConcurrency int `json:"benchmark_max_concurrency,omitempty"`
	BenchmarkMaxPromptBytes int `json:"benchmark_max_prompt_bytes,omitempty"`
	BenchmarkMaxOutputTokens int `json:"benchmark_max_output_tokens,omitempty"`
	Weight int `json:"weight,omitempty"`
	MaxInFlight int `json:"max_in_flight,omitempty"`
}

var scriptPath = regexp.MustCompile(`^/[a-zA-Z0-9_./-]+$`)
var envName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func validateReplicas(c Config) error {
	if len(c.Replicas)+len(c.DeploymentProfiles) > 64 {
		return errors.New("at most 64 replicas are supported")
	}
	nodes := map[string]Node{}
	for _, n := range c.Nodes {
		nodes[n.ID] = n
	}
	ids, origins := map[string]bool{}, map[string]bool{}
	for _, r := range allReplicaSpecs(c) {
		n, ok := nodes[r.Node]
		if !ok || !nodeID.MatchString(r.ID) || !nodeID.MatchString(r.Pool) || ids[r.ID] {
			return fmt.Errorf("invalid replica id, pool or node: %q", r.ID)
		}
		ids[r.ID] = true
		if r.Weight < 0 || r.Weight > 100 || r.MaxInFlight < 0 || r.MaxInFlight > 10000 { return fmt.Errorf("invalid replica capacity for %s", r.ID) }
		if len(r.BenchmarkModel)>512 { return fmt.Errorf("invalid benchmark model for %s",r.ID) }
		if err:=validateCapacityLimits(r); err!=nil { return fmt.Errorf("invalid capacity benchmark limits for %s: %w",r.ID,err) }
		if !engines.Valid(replicaEngine(n, r)) { return fmt.Errorf("unknown engine for replica %s", r.ID) }
		u, err := Origin(replicaOrigin(n, r))
		if err != nil {
			return fmt.Errorf("invalid engine origin for replica %s", r.ID)
		}
		origin := strings.ToLower(u.String())
		if origins[origin] {
			return fmt.Errorf("duplicate engine origin for replica %s", r.ID)
		}
		origins[origin] = true
		if keyEnv := replicaKeyEnv(n, r); keyEnv != "" && !envName.MatchString(keyEnv) {
			return fmt.Errorf("invalid api_key_env for replica %s", r.ID)
		}
		for _, script := range []string{r.Start, r.Stop, r.Status} {
			if script != "" && (!scriptPath.MatchString(script) || path.Clean(script) != script || script == "/") {
				return fmt.Errorf("invalid lifecycle script path for replica %s", r.ID)
			}
		}
		if err := validateSupervision(c, r); err != nil { return fmt.Errorf("replica %s: %w", r.ID, err) }
	}
	return nil
}

func replicaOrigin(n Node, r ReplicaConfig) string {
	if r.EngineURL != "" {
		return r.EngineURL
	}
	return n.EngineURL
}

func replicaEngine(n Node, r ReplicaConfig) string {
	if r.EngineType != "" { return r.EngineType }
	return engines.Name(n.EngineType)
}

func replicaKeyEnv(n Node, r ReplicaConfig) string {
	if r.APIKeyEnv != "" { return r.APIKeyEnv }
	// Do not send a node credential to a separately configured origin.
	if r.EngineURL == "" { return n.APIKeyEnv }
	return ""
}

type ReplicaView struct {
	ID         string    `json:"id"`
	Node       string    `json:"node"`
	Pool       string    `json:"pool"`
	Engine string `json:"engine"`
	Capabilities engines.Capabilities `json:"capabilities"`
	Metrics engines.Metrics `json:"metrics"`
	State      string    `json:"state"`
	Ready      bool      `json:"ready"`
	Models     []string  `json:"models"`
	ObservedAt time.Time `json:"observed_at"`
	InFlight   int       `json:"in_flight"`
	Weight int `json:"weight"`
	MaxInFlight int `json:"max_in_flight"`
	Cordoned bool `json:"cordoned"`
	CanStart   bool      `json:"can_start"`
	CanStop    bool      `json:"can_stop"`
	CanRestart bool `json:"can_restart"`
	ManagedProfile bool `json:"managed_profile,omitempty"`
	Origin string `json:"origin,omitempty"`
	BenchmarkModel string `json:"benchmark_model,omitempty"`
	Benchmarking bool `json:"benchmarking"`
	ActivationOwned bool `json:"activation_owned,omitempty"`
	LastInPool bool `json:"last_in_pool,omitempty"`
	Supervised bool `json:"supervised,omitempty"`
	// What the profile approves, which a start is checked against.
	Devices []string `json:"devices,omitempty"`
	ModelRevision string `json:"model_revision,omitempty"`
	Error      string    `json:"error,omitempty"`
}

type replica struct {
	view   ReplicaView
	spec   ReplicaConfig
	node   Node
	origin *url.URL
	key    string
	adapter engines.Adapter
	epoch  uint64
 qualificationEpoch uint64
	last   uint64
	profile bool
	registered bool
	definition string
	requireReady bool
	latencies map[latencyKey]latencySample
	prefixEpoch uint64
	prefixSample prefixCacheSample
	admissions uint64
	benchmarkSlots int
	activation *ActivationRun
	service *ServiceReport
	settling settling
}

// Fleet is the optional internal transport and lifecycle controller. A request holds
// an admission until the entire upstream response (including an SSE stream) ends.
// All gateways using a pool must use the same Fleet instance.
type Fleet struct {
	mu       sync.Mutex
	cluster *ClusterConfig
	nodes []Node
	cordoned map[string]bool
	replicas []*replica
	deploymentPath string
	routingPath string
	configurationPath string
	configJournal *configurationJournal
	configFileHash [32]byte
	policies map[string]RoutingPolicy
	overrides map[string]RoutingPolicy
	routingStats map[string]*poolRoutingStats
	nodePressure map[string]nodeRoutingPressure
	seq      uint64
	maintenanceRuns []*MaintenanceRun
	rollouts map[string]*RolloutRun
	scaling map[string]*ScalingRun
 scheduler map[string]*schedulingPool
 schedulerQueued,schedulerBytes int
 tokenizing int
 qualificationRunning bool
 lastQualification time.Time
 lastQualificationPool string
 demand demandHistory
	probe    *http.Client
	transport http.RoundTripper
	ctx      context.Context
	run      func(context.Context, Node, string) error
	readMachine func(node string) Sample
	query    func(context.Context, Node, string) (string, error)
	operations *operationJournal
	checkEvery time.Duration
}

func NewFleet(ctx context.Context, c Config) (*Fleet, error) {
	if err := validateCluster(c); err != nil { return nil, err }
	if err := validateDeploymentPath(c); err != nil { return nil, err }
	if err := validateScheduling(c); err != nil { return nil, err }
 if err := validateRoutingSettings(c); err != nil { return nil, err }
	if err := validateConfigurationPath(c); err != nil { return nil, err }
	if err := validateReplicas(c); err != nil {
		return nil, err
	}
	f := &Fleet{
		ctx: ctx, deploymentPath:c.DeploymentRegistryPath, configurationPath:c.ConfigurationManagementPath,
		cluster: c.ClusterManagement, nodes: append([]Node(nil), c.Nodes...), cordoned: map[string]bool{},
		probe: Client(4 * time.Second),
		transport: &http.Transport{MaxIdleConns: 128, MaxIdleConnsPerHost: 32, IdleConnTimeout: 90 * time.Second},
		run: func(ctx context.Context, n Node, script string) error {
			// The remote path is validated at startup. No shell arguments, sudo, or
			// user-provided command fragments are accepted.
			_, err := runRemote(ctx, nodeConnection(c, n), script)
			return err
		},
		query: func(ctx context.Context, n Node, script string) (string, error) {
			return runRemote(ctx, nodeConnection(c, n), script)
		},
		checkEvery: 2 * time.Second,
	}
	nodes := map[string]Node{}
	for _, n := range c.Nodes {
		nodes[n.ID] = n
	}
	for i, spec := range allReplicaSpecs(c) {
		profile := i >= len(c.Replicas)
		n := nodes[spec.Node]
		u, _ := Origin(replicaOrigin(n, spec))
		key := ""
		if keyEnv := replicaKeyEnv(n, spec); keyEnv != "" {
			key = os.Getenv(keyEnv)
			if key == "" {
				return nil, fmt.Errorf("missing engine credential for replica %s", spec.ID)
			}
		}
		benchmarkModel := ""
		if c.Analytics != nil && c.Analytics.Benchmark { benchmarkModel = spec.BenchmarkModel }
		adapter, err := engines.New(replicaEngine(n, spec), u, key, f.probe)
		if err != nil { return nil, err }
		// Fail closed after a restart. An operator must explicitly resume an
		// existing engine or start a managed one before it accepts requests.
		canStop := spec.Stop != "" && engines.HasMetricContract(adapter.Name())
		f.replicas = append(f.replicas, &replica{
			spec: spec, node: n, origin: u, key: key, adapter:adapter, profile:profile, definition:deploymentDefinition(c,n,spec),
			view: ReplicaView{ID: spec.ID, Node: spec.Node, Pool: spec.Pool, Engine:adapter.Name(),
				Weight: weight(spec), MaxInFlight: spec.MaxInFlight, State: "drained", Models: []string{}, CanStart: spec.Start != "", CanStop: canStop, CanRestart: spec.Start != "" && canStop, ManagedProfile:profile, Supervised:spec.supervised(), Devices:spec.Devices, ModelRevision:spec.ModelRevision, Origin:u.String(), BenchmarkModel:benchmarkModel},
		})
	}
	if err := f.loadDeployments(); err != nil { return nil, err }
	if err := f.initRouting(c); err != nil { return nil, err }
	if err := f.initConfiguration(c); err != nil { return nil, err }
 f.initScheduling(c)
	now := time.Now().UTC()
	journal, err := loadOperationJournal(c.OperationJournalPath, now)
	if err != nil { return nil, err }
	f.operations = journal
	f.releaseOrphans(now)
	return f, nil
}

const freshness = 20 * time.Second

func ready(v ReplicaView, now time.Time) bool {
	return v.Ready && freshAt(v.ObservedAt, now, freshness)
}

func (f *Fleet) Views() []ReplicaView {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := time.Now()
	out := make([]ReplicaView, 0, len(f.replicas))
	for _, r := range f.replicas {
		if !r.visible() { continue }
		v := r.view
		v.Cordoned = f.cordoned[v.Node]
		v.ActivationOwned=f.workflowOwned(r)
		v.LastInPool=f.lastInPool(r,now)
		v.Ready = ready(v, now)
		if !freshAt(v.ObservedAt, now, freshness) {
			v.Capabilities, v.Metrics = engines.Capabilities{}, engines.Metrics{}
		}
		v.Models = append([]string{}, v.Models...)
		out = append(out, v)
	}
	return out
}

func (f *Fleet) poll(ctx context.Context, r *replica) {
	f.mu.Lock()
	epoch := r.epoch
	if !r.visible() || changingLifecycle(r.view.State) {
		f.mu.Unlock()
		return
	}
	f.mu.Unlock()
	metrics := engines.Metrics{}
	// A single bounded probe cycle, not three unbounded calls.
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	models, caps, err := engines.Discover(ctx, r.adapter)
	if err != nil {
		models = []string{}
	}
	if caps.Health {
		if m, err := r.adapter.Metrics(ctx); err == nil {
			metrics = m
			caps.Observe(m)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.visible() && r.epoch == epoch {
		if !caps.Health || !caps.Discovery { r.latencies=nil }
  now:=time.Now().UTC()
  if r.view.Ready&&(!caps.Health||!caps.Discovery||len(models)!=1||len(r.view.Models)!=1||models[0]!=r.view.Models[0]||now.Sub(r.view.ObservedAt)>freshness){r.qualificationEpoch++}
  r.observePrefix(metrics,models,caps.Health&&caps.Discovery,now)
		r.view.Models, r.view.Ready, r.view.ObservedAt = models, caps.Health && caps.Discovery, now
		r.view.Capabilities, r.view.Metrics = caps, metrics
	}
}

func (f *Fleet) Run(ctx context.Context) {
	var wg sync.WaitGroup
	if len(f.replicas)>0 {
		wg.Add(1)
		go func(){
			defer wg.Done()
			ticker:=time.NewTicker(5*time.Second);defer ticker.Stop()
			for {select {case <-ctx.Done():return;case <-ticker.C:f.reconcileScaling(time.Time{});f.reconcileQualification();f.recordDemand(time.Now().UTC())}}
		}()
	}
	for _, r := range f.replicas {
		if r.spec.supervised() {
			wg.Add(1)
			go func() { defer wg.Done(); f.superviseService(ctx, r) }()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				f.poll(ctx, r)
				if !r.spec.supervised() { f.settleUnknown(r) }
				select {
				case <-ctx.Done():
					return
				case <-time.After(5 * time.Second):
				}
			}
		}()
	}
	wg.Wait()
}

func (f *Fleet) admit(pool, model string) *replica {
	return f.admitMode(pool,model,false)
}

func (f *Fleet) release(r *replica) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releaseLocked(r)
}
func (f *Fleet) releaseLocked(r *replica) {
	r.view.InFlight--
	if f.cordoned[r.view.Node] && r.view.InFlight == 0 { clearIdleObservation(r) }
	if r.view.State == "draining" && r.view.InFlight == 0 {
		r.view.State = "drained"
	}
}

func (f *Fleet) unhealthy(r *replica) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r.epoch++
	r.view.Ready = false
	r.latencies=nil
	r.view.Capabilities, r.view.Metrics = engines.Capabilities{}, engines.Metrics{}
}

// Route is reachable only from Queen's configured OpenAI provider. The service
// credential never reaches engines; only operator-configured engine keys do.
func (f *Fleet) Route(w http.ResponseWriter, req *http.Request, pool string) {
	if !nodeID.MatchString(pool) {
		http.Error(w, "invalid pool", 400)
		return
	}
	limit:=int64(32<<20)
 f.mu.Lock();if f.scheduler[pool]!=nil{limit=schedulingMaxRequest};f.mu.Unlock()
 body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, limit))
	if err != nil {
		http.Error(w, "invalid or oversized request", 400)
		return
	}
	var in struct { Model string `json:"model"`; Stream json.RawMessage `json:"stream"` }
	if json.Unmarshal(body, &in) != nil || in.Model == "" {
		http.Error(w, "model required", 400)
		return
	}
	stream:=bytes.Equal(bytes.TrimSpace(in.Stream),[]byte("true"))
	r,rolloutTicket,status := f.scheduledAdmission(req.Context(),pool,in.Model,stream,body)
	if r == nil {
		http.Error(w, SchedulingError(status),status)
		return
	}
	defer f.release(r)
	f.mu.Lock(); epoch:=r.epoch; f.mu.Unlock()
	started:=time.Now()
	// A reverse proxy may receive successful headers and later fail during
	// streaming. Count only the initial HTTP header/transport outcome once.
	observed:=false
	recordOutcome:=func(status int,callerEnded bool) {
		if observed {return}
		observed=true
		elapsed,now:=time.Since(started),time.Now()
		f.recordRouteOutcome(pool,status,callerEnded,elapsed,now)
		f.recordRolloutOutcome(rolloutTicket,status,callerEnded,elapsed,now)
	}
	defer func(){if !observed {f.recordRolloutOutcome(rolloutTicket,0,req.Context().Err()!=nil,time.Since(started),time.Now())}}()
	ctx, cancel := context.WithTimeout(req.Context(), 30*time.Minute)
	defer cancel()
	up := req.Clone(ctx)
	up.Body = io.NopCloser(bytes.NewReader(body))
	up.ContentLength = int64(len(body))
	f.servedBy(r, started).writeTo(w.Header())
	proxy := &httputil.ReverseProxy{
		Transport: f.transport,
		FlushInterval: -1,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(r.origin)
			p.Out.URL.Path = "/v1/chat/completions"
			p.Out.URL.RawPath, p.Out.URL.RawQuery = "", ""
			p.Out.Header = make(http.Header)
			p.Out.Header.Set("Content-Type", "application/json")
			p.Out.Header.Set("Accept-Encoding", "identity")
			if r.key != "" {
				p.Out.Header.Set("Authorization", "Bearer "+r.key)
			}
		},
		ModifyResponse: func(res *http.Response) error {
			removeServedBy(res.Header)
			recordOutcome(res.StatusCode,false)
			if res.StatusCode>=200 && res.StatusCode<300 { f.recordHeaderLatency(r,epoch,in.Model,stream,time.Since(started),time.Now()) }
			if res.StatusCode == 502 || res.StatusCode == 503 || res.StatusCode == 504 {
				f.unhealthy(r)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			callerEnded := req.Context().Err() != nil
			recordOutcome(0, callerEnded)
			// A caller that went away says nothing about the replica's health.
			if !callerEnded {
				f.unhealthy(r)
			}
			// A connection error may have executed inference. Queen does not retry
			// HTTP 500; returning a retryable 502 here could duplicate generation.
			http.Error(w, "replica transport failed", 500)
		},
	}
	proxy.ServeHTTP(w, up)
}

func ValidReplicaAction(id, action string) bool {
	return nodeID.MatchString(id) && (action == "drain" || action == "resume" || action == "start" || action == "stop" || action == "restart")
}

// Action changes admission atomically. Start/stop are asynchronous, bounded
// operations. A stop is never implicit in drain and never forcibly cancels a request.
func (f *Fleet) Action(id, action string) (int, error) {
	if !ValidReplicaAction(id, action) {
		return 400, errors.New("invalid replica action")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.consoleActionLocked(id, action, OperationOrigin{Source: "controller"})
}

// consoleActionLocked is an action outside any workflow. Caller holds f.mu.
func (f *Fleet) consoleActionLocked(id, action string, origin OperationOrigin) (int, error) {
	if f.maintenanceLocked() { return 409, maintenanceBlock.err() }
	var r *replica
	for _, candidate := range f.replicas {
		if candidate.view.ID == id && candidate.visible() {
			r = candidate
			break
		}
	}
	if r == nil {
		return 404, errors.New("replica not found")
	}
	if f.workflowOwned(r) { return 409, workflowBlock.err() }
	status,err:=f.actionLocked(r,action,origin)
	if err==nil {r.activation=nil}
	return status,err
}

// Shared legacy and maintenance transition. Caller holds f.mu and has checked ownership.
func (f *Fleet) actionLocked(r *replica,action string,origin OperationOrigin) (int,error) {
	v := &r.view
	if block := f.transitionBlock(r, action, time.Now()); block.blocked() { return 409, block.err() }
	switch action {
	case "drain":
		if v.State=="active"{r.qualificationEpoch++}
		v.State = "draining"
		if v.InFlight == 0 {
			v.State = "drained"
		}
	case "resume":
		if open := f.operations.open(r.spec.ID); open != nil && ready(*v, time.Now()) {
			f.operations.advance(open, operationSucceeded, "ready, and taking requests again", time.Now().UTC())
		}
		r.requireReady=false
		r.qualificationEpoch++
		v.State = "active"
	case "start", "stop", "restart":
		return f.dispatchLocked(r, action, origin)
	}
	v.Error = ""
	return 200, nil
}

// An engine may count a finished request for a moment longer: TensorFold on a GB10 took about a
// quarter of a second after the end of its answer.
const (
	settleLimit = 5 * time.Second
	settleStep  = 100 * time.Millisecond
)

// awaitIdle gives the engine that moment after a request of Queen's own. It decides nothing: the
// idle check that follows does, and still refuses an engine that stays busy.
func (f *Fleet) awaitIdle(ctx context.Context, r *replica) {
	ctx, cancel := context.WithTimeout(ctx, settleLimit)
	defer cancel()
	for !f.idle(ctx, r) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(settleStep):
		}
	}
}

func (f *Fleet) idle(ctx context.Context, r *replica) bool {
	m, err := r.adapter.Metrics(ctx)
	return err == nil && m.Idle()
}
