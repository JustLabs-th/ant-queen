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
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"ant-queen/internal/infrastructure/engines"
)

type Node struct {
	ID string `json:"id"`
	Cluster string `json:"cluster,omitempty"`
	Kind string `json:"kind"` // gb10 (unified memory) or nvidia (discrete GPU)
	Host string `json:"host"`
	User string `json:"user"`
	SSHPort int `json:"ssh_port,omitempty"` // 22 when omitted
	EngineURL string `json:"engine_url,omitempty"` // server origin, without /v1
	EngineType string `json:"engine,omitempty"`
	APIKeyEnv string `json:"api_key_env,omitempty"`
}

type Config struct {
	SSHKey string `json:"ssh_key"`
	KnownHosts string `json:"known_hosts"`
	Nodes []Node `json:"nodes"`
	Replicas []ReplicaConfig `json:"replicas,omitempty"`
	DeploymentProfiles []ReplicaConfig `json:"deployment_profiles,omitempty"`
	DeploymentRegistryPath string `json:"deployment_registry_path,omitempty"`
	SchedulingPolicies map[string]SchedulingPolicy `json:"scheduling_policies,omitempty"`
 RoutingPolicies map[string]RoutingPolicy `json:"routing_policies,omitempty"`
	RoutingPolicyPath string `json:"routing_policy_path,omitempty"`
	ConfigurationManagementPath string `json:"configuration_management_path,omitempty"`
	Analytics *AnalyticsConfig `json:"analytics,omitempty"`
	ClusterManagement *ClusterConfig `json:"cluster_management,omitempty"`
	NodeRegistryPath string `json:"node_registry_path,omitempty"`
	OperationJournalPath string `json:"operation_journal_path,omitempty"`
	NodeRegistryCIDRs []string `json:"node_registry_cidrs,omitempty"`
}

// A node whose last sample is older than this is reported as stale.
const sampleStaleAfter = 45 * time.Second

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
	if c.SSHKey == "" || c.KnownHosts == "" || (len(c.Nodes) == 0 && c.NodeRegistryPath == "") || len(c.Nodes) > 64 {
		return c, errors.New("ssh_key, known_hosts and 1–64 nodes or an enabled node registry required")
	}
	seen := map[string]bool{}
	for _, n := range c.Nodes {
		if !nodeID.MatchString(n.ID) || seen[n.ID] || !sshHost.MatchString(n.Host) ||
			!sshUser.MatchString(n.User) || (n.Kind != "gb10" && n.Kind != "nvidia") {
			return c, fmt.Errorf("invalid or duplicate node: %q", n.ID)
		}
		if n.SSHPort < 0 || n.SSHPort > 65535 { return c, fmt.Errorf("invalid ssh_port for node %s", n.ID) }
		seen[n.ID] = true
		if !engines.Valid(n.EngineType) || (n.APIKeyEnv != "" && (!envName.MatchString(n.APIKeyEnv) || os.Getenv(n.APIKeyEnv) == "")) {
			return c, fmt.Errorf("invalid engine or missing credential for node %s", n.ID)
		}
		if n.EngineURL != "" {
			if _, err := Origin(n.EngineURL); err != nil { return c, fmt.Errorf("invalid engine origin for %s", n.ID) }
		}
	}
	if _, err := registrySettings(c); err != nil { return c, err }
	if err := validateCluster(c); err != nil { return c, err }
	if err := validateReplicas(c); err != nil { return c, err }
	if err := validateDeploymentPath(c); err != nil { return c, err }
	if err := validateScheduling(c); err != nil { return c, err }
 if err := validateRoutingSettings(c); err != nil { return c, err }
	if err := validateConfigurationPath(c); err != nil { return c, err }
	if err := validateOperationJournal(c); err != nil { return c, err }
	if abs,err:=filepath.Abs(path); err==nil && (c.DeploymentRegistryPath==abs || c.RoutingPolicyPath==abs || c.ConfigurationManagementPath==abs || c.OperationJournalPath==abs) { return c,errors.New("registry must not overwrite config") }
	if err := c.Analytics.defaults(); err != nil { return c, err }
	return c, nil
}

type GPU struct {
	Name string `json:"name"`
	// Identity of the physical device. The index can differ inside a container, so
	// only the UUID may be used to say which device a service runs on.
	Index *int `json:"index,omitempty"`
	UUID string `json:"uuid,omitempty"`
	PCIBusID string `json:"pci_bus_id,omitempty"`
	Utilization *float64 `json:"utilization_pct"`
	Temperature *float64 `json:"temperature_c"`
	Power *float64 `json:"power_w"`
	MemoryTotal *float64 `json:"memory_total_mib"`
	MemoryUsed *float64 `json:"memory_used_mib"`
}

type Engine struct {
	Status string `json:"status"`
	Type string `json:"type,omitempty"`
	Capabilities engines.Capabilities `json:"capabilities"`
	Running *float64 `json:"running_requests"`
	Waiting *float64 `json:"waiting_requests"`
	KVCache *float64 `json:"kv_cache_ratio"`
	GeneratedTokens *float64 `json:"generated_tokens_total"`
}

type Sample struct {
	ID string `json:"id"`
	Kind string `json:"kind"`
	Diagnostics *Diagnostics `json:"diagnostics,omitempty"`
	Status string `json:"status"`
	Error string `json:"error,omitempty"`
	registryRevision string // Internal history lineage; not exposed over telemetry.
	ObservedAt time.Time `json:"observed_at"`
	CPU *float64 `json:"cpu_pct"`
	MemoryTotal *float64 `json:"memory_total_mib"`
	MemoryUsed *float64 `json:"memory_used_mib"`
	GPUs []GPU `json:"gpus"`
	Engine *Engine `json:"engine,omitempty"`
	// The last reading that worked, kept while the machine cannot be read. It is separate
	// from the current values so that history and placement never count it as current.
	Last *Sample `json:"last,omitempty"`
}

// reached reports whether this sample came from the machine, complete or not.
func (s Sample) reached() bool { return s.Status == "online" || s.Status == "degraded" }

// withLastReading carries the last working reading into a failed one.
func (s Sample) withLastReading(previous Sample) Sample {
	if s.reached() { return s }
	if previous.reached() {
		previous.Last = nil
		s.Last = &previous
		return s
	}
	s.Last = previous.Last
	return s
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
nvidia-smi --query-gpu=name,utilization.gpu,temperature.gpu,power.draw,memory.total,memory.used,index,uuid,pci.bus_id --format=csv,noheader,nounits 2>/dev/null || true
`

var gpuUUID = regexp.MustCompile(`^(GPU|MIG)-[A-Za-z0-9/-]{1,120}$`)
var pciBusID = regexp.MustCompile(`^[0-9A-Fa-f]{4,8}:[0-9A-Fa-f]{2}:[0-9A-Fa-f]{2}\.[0-7]$`)

// identify keeps only well-formed values: "[N/A]" is an unknown identity, not a name.
func (g *GPU) identify(index, uuid, bus string) {
	if i, err := strconv.Atoi(strings.TrimSpace(index)); err == nil && i >= 0 { g.Index = &i }
	if uuid = strings.TrimSpace(uuid); gpuUUID.MatchString(uuid) { g.UUID = uuid }
	if bus = strings.TrimSpace(bus); pciBusID.MatchString(bus) { g.PCIBusID = bus }
}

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
		case "CPU_START", "CPU_END", "MEMORY", "GPU", "DIAGNOSTICS":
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
		case "DIAGNOSTICS":
			if s.Diagnostics == nil { s.Diagnostics = &Diagnostics{Interfaces: []NetworkInterface{}, RDMA: []string{}} }
			s.Diagnostics.parse(line)
		case "GPU":
			if line == "" { continue }
			record, err := csv.NewReader(strings.NewReader(line)).Read()
			if err != nil || len(record) < 6 { continue }
			g := GPU{Name:strings.TrimSpace(record[0]), Utilization:number(record[1]), Temperature:number(record[2]), Power:number(record[3])}
			if n.Kind == "nvidia" {
				g.MemoryTotal, g.MemoryUsed = number(record[4]), number(record[5])
			}
			if len(record) == 9 { g.identify(record[6], record[7], record[8]) }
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

// ProbeEngine preserves the original vLLM monitoring API.
func ProbeEngine(ctx context.Context, client *http.Client, raw string) *Engine {
	return probeEngine(ctx, client, raw, "", "")
}

func probeEngine(ctx context.Context, client *http.Client, raw, kind, key string) *Engine {
	e := &Engine{Status:"unavailable", Type:engines.Name(kind)}
	u, err := Origin(raw)
	if err != nil { return e }
	a, err := engines.New(kind, u, key, client)
	if err != nil || a.Health(ctx) != nil { return e }
	e.Status = "ready"
	e.Capabilities.Health = true
	if m, err := a.Metrics(ctx); err == nil {
		e.Capabilities.Observe(m)
		e.Running, e.Waiting, e.KVCache, e.GeneratedTokens = m.Running, m.Waiting, m.KVCache, m.GeneratedTokens
	}
	return e
}

// ParseEngineMetrics is retained for callers of the original vLLM parser.
func ParseEngineMetrics(e *Engine, body string) {
	if m, err := engines.Parse("vllm", body); err == nil {
		e.Running, e.Waiting, e.KVCache, e.GeneratedTokens = m.Running, m.Waiting, m.KVCache, m.GeneratedTokens
	}
}

type Collector struct {
	Config Config
	Client *http.Client
	mu sync.RWMutex
	samples []Sample
	Registry *NodeRegistry
}

func New(c Config) *Collector {
	s := &Collector{Config:c, Client:Client(4*time.Second)}
	for _, n := range c.Nodes {
		s.samples = append(s.samples, Sample{ID:n.ID, Kind:n.Kind, Status:"pending", GPUs:[]GPU{}})
	}
	return s
}

// reading is the current sample of one machine; an unknown machine was never read.
func (c *Collector) reading(id string) Sample {
	for _, s := range c.Snapshot().Nodes { if s.ID == id { return s } }
	return Sample{ID:id, Status:"pending"}
}

func (c *Collector) Snapshot() Snapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	samples := append([]Sample{}, c.samples...)
	samples = append(samples, c.Registry.Samples()...)
	for i := range samples {
		if !samples[i].ObservedAt.IsZero() && time.Since(samples[i].ObservedAt) > sampleStaleAfter {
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
	script := sampleScript
	if c.Config.ClusterManagement != nil && c.Config.ClusterManagement.Diagnostics { script += diagnosticsScript }
	cmd := exec.CommandContext(ctx, "ssh", nodeConnection(c.Config, n).args(script)...)
	var out, stderr boundOutput
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err == nil { s = ParseSample(n, out.String(), time.Now().UTC()); if s.Status == "degraded" { s.Error = "SSH connected, but CPU, memory or GPU readings are incomplete" } } else { s.Error = sshFailure(ctx, stderr.String()).Error() }
	if n.EngineURL != "" { s.Engine = probeEngine(ctx, c.Client, n.EngineURL, n.EngineType, os.Getenv(n.APIKeyEnv)) }
	return s
}

// Each node has a cancellable independent poll loop; slow nodes do not block other nodes.
func (c *Collector) Run(ctx context.Context) {
	var wg sync.WaitGroup
	limit := make(chan struct{}, 8)
	// Registry nodes poll with their own slots so many unreachable nodes cannot
	// starve (or be starved by) the operator-configured ones.
	if c.Registry.enabled() { wg.Add(1); go func(){ defer wg.Done(); c.Registry.Run(ctx,make(chan struct{},registryProbeConcurrency)) }() }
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
				c.samples[i] = s.withLastReading(c.samples[i])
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
