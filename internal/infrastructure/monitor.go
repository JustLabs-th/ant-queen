// Package infrastructure collects read-only telemetry independently of the inference gateway.
package infrastructure

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Node struct {
	ID string `json:"id"`
	Kind string `json:"kind"` // gb10 (unified memory) or nvidia (discrete GPU)
	Host string `json:"host"`
	User string `json:"user"`
	EngineURL string `json:"engine_url,omitempty"` // vLLM server origin, without /v1
}

type Config struct {
	SSHKey string `json:"ssh_key"`
	KnownHosts string `json:"known_hosts"`
	Nodes []Node `json:"nodes"`
	Replicas []ReplicaConfig `json:"replicas,omitempty"`
}

var nodeID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
var sshHost = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.:-]{0,252}$`)
var sshUser = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]{0,63}$`)

func Origin(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("expected an HTTP(S) origin")
	}
	u.Path = ""
	return u, nil
}

func LoadConfig(path string) (Config, error) {
	var c Config
	f, err := os.Open(path)
	if err != nil { return c, err }
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 1<<20))
	d.DisallowUnknownFields()
	if err = d.Decode(&c); err != nil { return c, err }
	if err = d.Decode(new(any)); err != io.EOF { return c, errors.New("expected exactly one JSON config") }
	if c.SSHKey == "" || c.KnownHosts == "" || len(c.Nodes) == 0 || len(c.Nodes) > 64 {
		return c, errors.New("ssh_key, known_hosts and 1–64 nodes required")
	}
	seen := map[string]bool{}
	for _, n := range c.Nodes {
		if !nodeID.MatchString(n.ID) || seen[n.ID] || !sshHost.MatchString(n.Host) ||
			!sshUser.MatchString(n.User) || (n.Kind != "gb10" && n.Kind != "nvidia") {
			return c, fmt.Errorf("invalid or duplicate node: %q", n.ID)
		}
		seen[n.ID] = true
		if n.EngineURL != "" {
			if _, err := Origin(n.EngineURL); err != nil { return c, fmt.Errorf("invalid engine origin for %s", n.ID) }
		}
	}
	if err := validateReplicas(c); err != nil { return c, err }
	return c, nil
}

type GPU struct {
	Name string `json:"name"`
	Utilization *float64 `json:"utilization_pct"`
	Temperature *float64 `json:"temperature_c"`
	Power *float64 `json:"power_w"`
	MemoryTotal *float64 `json:"memory_total_mib"`
	MemoryUsed *float64 `json:"memory_used_mib"`
}

type Engine struct {
	Status string `json:"status"`
	Running *float64 `json:"running_requests"`
	Waiting *float64 `json:"waiting_requests"`
	KVCache *float64 `json:"kv_cache_ratio"`
	GeneratedTokens *float64 `json:"generated_tokens_total"`
}

type Sample struct {
	ID string `json:"id"`
	Kind string `json:"kind"`
	Status string `json:"status"`
	ObservedAt time.Time `json:"observed_at"`
	CPU *float64 `json:"cpu_pct"`
	MemoryTotal *float64 `json:"memory_total_mib"`
	MemoryUsed *float64 `json:"memory_used_mib"`
	GPUs []GPU `json:"gpus"`
	Engine *Engine `json:"engine,omitempty"`
}

type Snapshot struct {
	Enabled bool `json:"enabled"`
	Nodes []Sample `json:"nodes"`
}

const sampleScript = `LC_ALL=C
export LC_ALL
echo CPU_START
head -n 1 /proc/stat
sleep 1
echo CPU_END
head -n 1 /proc/stat
echo MEMORY
grep -E '^(MemTotal|MemAvailable):' /proc/meminfo
echo GPU
nvidia-smi --query-gpu=name,utilization.gpu,temperature.gpu,power.draw,memory.total,memory.used --format=csv,noheader,nounits 2>/dev/null || true
`

func number(s string) *float64 {
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 { return nil }
	return &n
}

func cpu(line string) (total, idle float64, ok bool) {
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "cpu" { return 0, 0, false }
	// guest/guest_nice are already included in user/nice.
	for i, v := range f[1:] {
		if i >= 8 { break }
		n := number(v)
		if n == nil { return 0, 0, false }
		total += *n
		if i == 3 || i == 4 { idle += *n }
	}
	return total, idle, true
}

func ParseSample(n Node, output string, at time.Time) Sample {
	s := Sample{ID:n.ID, Kind:n.Kind, Status:"degraded", ObservedAt:at, GPUs:[]GPU{}}
	mode := ""
	var first, second string
	var total, available *float64
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		switch line {
		case "CPU_START", "CPU_END", "MEMORY", "GPU":
			mode = line
			continue
		}
		switch mode {
		case "CPU_START": first = line
		case "CPU_END": second = line
		case "MEMORY":
			f := strings.Fields(line)
			if len(f) < 2 { continue }
			switch f[0] {
			case "MemTotal:": total = number(f[1])
			case "MemAvailable:": available = number(f[1])
			}
		case "GPU":
			if line == "" { continue }
			record, err := csv.NewReader(strings.NewReader(line)).Read()
			if err != nil || len(record) != 6 { continue }
			g := GPU{Name:strings.TrimSpace(record[0]), Utilization:number(record[1]), Temperature:number(record[2]), Power:number(record[3])}
			if n.Kind == "nvidia" {
				g.MemoryTotal, g.MemoryUsed = number(record[4]), number(record[5])
			}
			s.GPUs = append(s.GPUs, g)
		}
	}
	t1, i1, ok1 := cpu(first)
	t2, i2, ok2 := cpu(second)
	if ok1 && ok2 && t2 > t1 && i2 >= i1 && i2-i1 <= t2-t1 {
		v := 100 * (1 - (i2-i1)/(t2-t1))
		s.CPU = &v
	}
	if total != nil && available != nil && *total >= *available {
		t, u := *total/1024, (*total-*available)/1024
		s.MemoryTotal, s.MemoryUsed = &t, &u
	}
	if s.CPU != nil && s.MemoryTotal != nil && len(s.GPUs) > 0 { s.Status = "online" }
	return s
}

func Client(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// ProbeEngine only accesses fixed paths at operator-configured origins.
func ProbeEngine(ctx context.Context, client *http.Client, raw string) *Engine {
	u, err := Origin(raw)
	e := &Engine{Status:"unavailable"}
	if err != nil { return e }
	get := func(path string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String()+path, nil)
		if err != nil { return nil, err }
		return client.Do(req)
	}
	res, err := get("/health")
	if err != nil { return e }
	res.Body.Close()
	if res.StatusCode != http.StatusOK { return e }
	e.Status = "ready"
	res, err = get("/metrics")
	if err != nil { return e }
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK {
		body, err := io.ReadAll(io.LimitReader(res.Body, 2<<20))
		if err == nil { ParseEngineMetrics(e, string(body)) }
	}
	return e
}

func ParseEngineMetrics(e *Engine, body string) {
	// Sum replica/model label series for request gauges and token counters; cache utilization uses max.
	for _, line := range strings.Split(body, "\n") {
		f := strings.Fields(line)
		if len(f) != 2 || strings.HasPrefix(f[0], "#") { continue }
		name := strings.SplitN(f[0], "{", 2)[0]
		v := number(f[1])
		if v == nil { continue }
		var dest **float64
		switch name {
		case "vllm:num_requests_running": dest = &e.Running
		case "vllm:num_requests_waiting": dest = &e.Waiting
		case "vllm:generation_tokens_total": dest = &e.GeneratedTokens
		case "vllm:kv_cache_usage_perc":
			if *v <= 1 && (e.KVCache == nil || *v > *e.KVCache) { e.KVCache = v }
			continue
		default: continue
		}
		if *dest != nil { *v += **dest }
		*dest = v
	}
}

type Collector struct {
	Config Config
	Client *http.Client
	mu sync.RWMutex
	samples []Sample
}

func New(c Config) *Collector {
	s := &Collector{Config:c, Client:Client(4*time.Second)}
	for _, n := range c.Nodes {
		s.samples = append(s.samples, Sample{ID:n.ID, Kind:n.Kind, Status:"pending", GPUs:[]GPU{}})
	}
	return s
}

func (c *Collector) Snapshot() Snapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	samples := append([]Sample{}, c.samples...)
	for i := range samples {
		if !samples[i].ObservedAt.IsZero() && time.Since(samples[i].ObservedAt) > 45*time.Second {
			samples[i].Status = "stale"
		}
	}
	return Snapshot{Enabled:true, Nodes:samples}
}

// boundOutput prevents an unexpectedly verbose or broken remote command from growing memory without limit.
type boundOutput struct { buf bytes.Buffer }

func (b *boundOutput) String() string { return b.buf.String() }

func (b *boundOutput) Write(p []byte) (int, error) {
	if len(p) > (128<<10)-b.buf.Len() {
		return 0, errors.New("SSH sample exceeds limit")
	}
	return b.buf.Write(p)
}

func (c *Collector) collect(ctx context.Context, n Node) Sample {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	s := Sample{ID:n.ID, Kind:n.Kind, Status:"offline", ObservedAt:time.Now().UTC(), GPUs:[]GPU{}}
	// Never use sudo or pass browser input into the remote command. Strictly verify the host key.
	cmd := exec.CommandContext(ctx, "ssh", "-F", "/dev/null", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
		"-o", "IdentitiesOnly=yes", "-o", "UserKnownHostsFile="+c.Config.KnownHosts, "-o", "ConnectTimeout=4",
		"-i", c.Config.SSHKey, "-l", n.User, "--", n.Host, sampleScript)
	var out boundOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err == nil { s = ParseSample(n, out.String(), time.Now().UTC()) }
	if n.EngineURL != "" { s.Engine = ProbeEngine(ctx, c.Client, n.EngineURL) }
	return s
}

// Each node has a cancellable independent poll loop; slow nodes do not block other nodes.
func (c *Collector) Run(ctx context.Context) {
	var wg sync.WaitGroup
	limit := make(chan struct{}, 8)
	for i, n := range c.Config.Nodes {
		wg.Add(1)
		go func(i int, n Node) {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done(): return
				case limit <- struct{}{}:
				}
				s := c.collect(ctx, n)
				<-limit
				c.mu.Lock()
				c.samples[i] = s
				c.mu.Unlock()
				select {
				case <-ctx.Done(): return
				case <-time.After(5*time.Second):
				}
			}
		}(i,n)
	}
	wg.Wait()
}
