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
	"os/exec"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ReplicaConfig is operator-owned. One engine belongs to one pool; never put the same
// actual engine behind multiple origins. Lifecycle executables are fixed remote paths.
type ReplicaConfig struct {
	ID         string `json:"id"`
	Node       string `json:"node"`
	Pool       string `json:"pool"`
	EngineURL  string `json:"engine_url,omitempty"`
	APIKeyEnv  string `json:"api_key_env,omitempty"`
	Start      string `json:"start_script,omitempty"`
	Stop       string `json:"stop_script,omitempty"`
}

var scriptPath = regexp.MustCompile(`^/[a-zA-Z0-9_./-]+$`)
var envName = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func validateReplicas(c Config) error {
	if len(c.Replicas) > 64 {
		return errors.New("at most 64 replicas are supported")
	}
	nodes := map[string]Node{}
	for _, n := range c.Nodes {
		nodes[n.ID] = n
	}
	ids, origins := map[string]bool{}, map[string]bool{}
	for _, r := range c.Replicas {
		n, ok := nodes[r.Node]
		if !ok || !nodeID.MatchString(r.ID) || !nodeID.MatchString(r.Pool) || ids[r.ID] {
			return fmt.Errorf("invalid replica id, pool or node: %q", r.ID)
		}
		ids[r.ID] = true
		u, err := Origin(replicaOrigin(n, r))
		if err != nil {
			return fmt.Errorf("invalid engine origin for replica %s", r.ID)
		}
		origin := strings.ToLower(u.String())
		if origins[origin] {
			return fmt.Errorf("duplicate engine origin for replica %s", r.ID)
		}
		origins[origin] = true
		if r.APIKeyEnv != "" && !envName.MatchString(r.APIKeyEnv) {
			return fmt.Errorf("invalid api_key_env for replica %s", r.ID)
		}
		for _, script := range []string{r.Start, r.Stop} {
			if script != "" && (!scriptPath.MatchString(script) || path.Clean(script) != script || script == "/") {
				return fmt.Errorf("invalid lifecycle script path for replica %s", r.ID)
			}
		}
	}
	return nil
}

func replicaOrigin(n Node, r ReplicaConfig) string {
	if r.EngineURL != "" {
		return r.EngineURL
	}
	return n.EngineURL
}

type ReplicaView struct {
	ID         string    `json:"id"`
	Node       string    `json:"node"`
	Pool       string    `json:"pool"`
	State      string    `json:"state"`
	Ready      bool      `json:"ready"`
	Models     []string  `json:"models"`
	ObservedAt time.Time `json:"observed_at"`
	InFlight   int       `json:"in_flight"`
	CanStart   bool      `json:"can_start"`
	CanStop    bool      `json:"can_stop"`
	Error      string    `json:"error,omitempty"`
}

type replica struct {
	view   ReplicaView
	spec   ReplicaConfig
	node   Node
	origin *url.URL
	key    string
	epoch  uint64
	last   uint64
}

// Fleet is the optional internal transport and lifecycle controller. A request holds
// an admission until the entire upstream response (including an SSE stream) ends.
// All gateways using a pool must use the same Fleet instance.
type Fleet struct {
	mu       sync.Mutex
	replicas []*replica
	seq      uint64
	probe    *http.Client
	transport http.RoundTripper
	ctx      context.Context
	run      func(context.Context, Node, string) error
}

func NewFleet(ctx context.Context, c Config) (*Fleet, error) {
	if err := validateReplicas(c); err != nil {
		return nil, err
	}
	f := &Fleet{
		ctx: ctx,
		probe: Client(4 * time.Second),
		transport: &http.Transport{MaxIdleConns: 128, MaxIdleConnsPerHost: 32, IdleConnTimeout: 90 * time.Second},
		run: func(ctx context.Context, n Node, script string) error {
			// The remote path is validated at startup. No shell arguments, sudo, or
			// user-provided command fragments are accepted.
			cmd := exec.CommandContext(ctx, "ssh", "-F", "/dev/null", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
				"-o", "IdentitiesOnly=yes", "-o", "UserKnownHostsFile="+c.KnownHosts, "-o", "ConnectTimeout=4",
				"-i", c.SSHKey, "-l", n.User, "--", n.Host, script)
			return cmd.Run()
		},
	}
	nodes := map[string]Node{}
	for _, n := range c.Nodes {
		nodes[n.ID] = n
	}
	for _, spec := range c.Replicas {
		n := nodes[spec.Node]
		u, _ := Origin(replicaOrigin(n, spec))
		key := ""
		if spec.APIKeyEnv != "" {
			key = os.Getenv(spec.APIKeyEnv)
			if key == "" {
				return nil, fmt.Errorf("missing engine credential for replica %s", spec.ID)
			}
		}
		// Fail closed after a restart. An operator must explicitly resume an
		// existing engine or start a managed one before it accepts requests.
		f.replicas = append(f.replicas, &replica{
			spec: spec, node: n, origin: u, key: key,
			view: ReplicaView{ID: spec.ID, Node: spec.Node, Pool: spec.Pool,
				State: "drained", Models: []string{}, CanStart: spec.Start != "", CanStop: spec.Stop != ""},
		})
	}
	return f, nil
}

const freshness = 20 * time.Second

func ready(v ReplicaView, now time.Time) bool {
	return v.Ready && !v.ObservedAt.IsZero() && now.Sub(v.ObservedAt) <= freshness
}

func (f *Fleet) Views() []ReplicaView {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]ReplicaView, 0, len(f.replicas))
	for _, r := range f.replicas {
		v := r.view
		v.Ready = ready(v, time.Now())
		v.Models = append([]string{}, v.Models...)
		out = append(out, v)
	}
	return out
}

func (f *Fleet) get(ctx context.Context, r *replica, route string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.origin.String()+route, nil)
	if err != nil {
		return nil, err
	}
	if r.key != "" {
		req.Header.Set("Authorization", "Bearer "+r.key)
	}
	res, err := f.probe.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("engine probe failed")
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil || int64(len(b)) > max {
		return nil, errors.New("engine probe exceeded limit or failed")
	}
	return b, nil
}

func (f *Fleet) discover(ctx context.Context, r *replica) ([]string, bool) {
	if _, err := f.get(ctx, r, "/health", 64<<10); err != nil {
		return []string{}, false
	}
	b, err := f.get(ctx, r, "/v1/models", 1<<20)
	if err != nil {
		return []string{}, false
	}
	var list struct {
		Data []struct{ ID string `json:"id"` } `json:"data"`
	}
	if json.Unmarshal(b, &list) != nil || len(list.Data) > 1024 {
		return []string{}, false
	}
	ids := []string{}
	seen := map[string]bool{}
	for _, m := range list.Data {
		if m.ID == "" || len(m.ID) > 512 || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		ids = append(ids, m.ID)
	}
	return ids, len(ids) > 0
}

func (f *Fleet) poll(ctx context.Context, r *replica) {
	f.mu.Lock()
	epoch := r.epoch
	f.mu.Unlock()
	models, ok := f.discover(ctx, r)
	f.mu.Lock()
	defer f.mu.Unlock()
	// Do not publish a result from before a lifecycle transition or failure.
	if r.epoch == epoch {
		r.view.Models, r.view.Ready, r.view.ObservedAt = models, ok, time.Now().UTC()
	}
}

func (f *Fleet) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, r := range f.replicas {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				f.poll(ctx, r)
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
	f.mu.Lock()
	defer f.mu.Unlock()
	var best *replica
	for _, r := range f.replicas {
		v := r.view
		if v.Pool != pool || v.State != "active" || !ready(v, time.Now()) {
			continue
		}
		found := false
		for _, m := range v.Models {
			if m == model {
				found = true
				break
			}
		}
		if !found {
			continue
		}
		if best == nil || v.InFlight < best.view.InFlight || (v.InFlight == best.view.InFlight && r.last < best.last) {
			best = r
		}
	}
	if best != nil {
		f.seq++
		best.last = f.seq
		best.view.InFlight++
	}
	return best
}

func (f *Fleet) release(r *replica) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r.view.InFlight--
	if r.view.State == "draining" && r.view.InFlight == 0 {
		r.view.State = "drained"
	}
}

func (f *Fleet) unhealthy(r *replica) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r.epoch++
	r.view.Ready = false
}

// Route is reachable only from Queen's configured OpenAI provider. The service
// credential never reaches engines; only operator-configured engine keys do.
func (f *Fleet) Route(w http.ResponseWriter, req *http.Request, pool string) {
	if !nodeID.MatchString(pool) {
		http.Error(w, "invalid pool", 400)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 32<<20))
	if err != nil {
		http.Error(w, "invalid or oversized request", 400)
		return
	}
	var in struct{ Model string `json:"model"` }
	if json.Unmarshal(body, &in) != nil || in.Model == "" {
		http.Error(w, "model required", 400)
		return
	}
	r := f.admit(pool, in.Model)
	if r == nil {
		http.Error(w, "no ready replica for model", 503)
		return
	}
	defer f.release(r)
	ctx, cancel := context.WithTimeout(req.Context(), 30*time.Minute)
	defer cancel()
	up := req.Clone(ctx)
	up.Body = io.NopCloser(bytes.NewReader(body))
	up.ContentLength = int64(len(body))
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
			if res.StatusCode == 502 || res.StatusCode == 503 || res.StatusCode == 504 {
				f.unhealthy(r)
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			f.unhealthy(r)
			// A connection error may have executed inference. Queen does not retry
			// HTTP 500; returning a retryable 502 here could duplicate generation.
			http.Error(w, "replica transport failed", 500)
		},
	}
	proxy.ServeHTTP(w, up)
}

func ValidReplicaAction(id, action string) bool {
	return nodeID.MatchString(id) && (action == "drain" || action == "resume" || action == "start" || action == "stop")
}

// Action changes admission atomically. Start/stop are asynchronous, bounded
// operations. A stop is never implicit in drain and never forcibly cancels a request.
func (f *Fleet) Action(id, action string) (int, error) {
	if !ValidReplicaAction(id, action) {
		return 400, errors.New("invalid replica action")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var r *replica
	for _, candidate := range f.replicas {
		if candidate.view.ID == id {
			r = candidate
			break
		}
	}
	if r == nil {
		return 404, errors.New("replica not found")
	}
	v := &r.view
	switch action {
	case "drain":
		if v.State != "active" && v.State != "draining" && v.State != "drained" {
			return 409, errors.New("replica not active or draining")
		}
		v.State = "draining"
		if v.InFlight == 0 {
			v.State = "drained"
		}
	case "resume":
		if v.State != "drained" {
			return 409, errors.New("replica must be drained")
		}
		v.State = "active"
	case "start", "stop":
		if (v.State != "drained" && !(action == "start" && v.State == "stopped")) || v.InFlight != 0 {
			return 409, errors.New("replica must be drained with no active requests")
		}
		script := r.spec.Start
		if action == "stop" {
			script = r.spec.Stop
		}
		if script == "" {
			return 409, errors.New("lifecycle script is not configured")
		}
		if action == "start" {
			v.State = "starting"
		} else {
			v.State = "stopping"
		}
		r.epoch++
		v.Ready, v.Error = false, ""
		go f.lifecycle(r, action, script)
		return 202, nil
	}
	v.Error = ""
	return 200, nil
}

func (f *Fleet) idle(ctx context.Context, r *replica) bool {
	b, err := f.get(ctx, r, "/metrics", 2<<20)
	if err != nil {
		return false
	}
	// Both complete request gauges must be present and all their series must
	// report zero. Missing/malformed metrics fail closed, never imply zero.
	var running, waiting bool
	for _, line := range strings.Split(string(b), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		name := strings.SplitN(fields[0], "{", 2)[0]
		if name != "vllm:num_requests_running" && name != "vllm:num_requests_waiting" {
			continue
		}
		if len(fields) != 2 {
			return false
		}
		n := number(fields[1])
		if n == nil || *n != 0 {
			return false
		}
		if name == "vllm:num_requests_running" {
			running = true
		} else {
			waiting = true
		}
	}
	return running && waiting
}

func (f *Fleet) lifecycle(r *replica, action, script string) {
	ctx, cancel := context.WithTimeout(f.ctx, 90*time.Second)
	defer cancel()
	msg := ""
	if action == "stop" {
		// Check the engine itself as well as Queen's admissions. Cancelled streams
		// can remain active upstream briefly. Unknown or busy engine: refuse stop.
		if !f.idle(ctx, r) {
			msg = "stop refused: engine busy or request metrics unavailable"
		} else {
			select {
			case <-ctx.Done():
				msg = "stop cancelled"
			case <-time.After(2 * time.Second):
				if !f.idle(ctx, r) {
					msg = "stop refused: engine busy or request metrics unavailable"
				}
			}
		}
	}
	if msg == "" && f.run(ctx, r.node, script) != nil {
		msg = "lifecycle script failed or timed out; inspect the node"
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	r.epoch++
	r.view.Ready = false
	r.view.Models = []string{}
	r.view.Error = msg
	r.view.State = "drained"
	if msg == "" {
		if action == "start" {
			r.view.State = "active"
		} else {
			r.view.State = "stopped"
		}
	}
}
