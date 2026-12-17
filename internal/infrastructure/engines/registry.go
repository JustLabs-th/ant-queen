// Package engines isolates engine-specific control-plane contracts from Queen's
// existing OpenAI-compatible provider data plane.
package engines

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
)

type Metrics struct {
	Running         *float64 `json:"running_requests"`
	Waiting         *float64 `json:"waiting_requests"`
	KVCache         *float64 `json:"kv_cache_ratio"`
	GeneratedTokens *float64 `json:"generated_tokens_total"`
	// Additional outstanding work (e.g. older vLLM swapped requests or TensorFold HTTP admissions).
	outstanding *float64
	// Optional immutable vLLM counter pairs; labels are hashed and never exported.
	prefix *prefixMetricSet
}

func (m Metrics) IdleKnown() bool { return m.Running != nil && m.Waiting != nil }
func (m Metrics) Idle() bool {
	return m.IdleKnown() && *m.Running == 0 && *m.Waiting == 0 &&
		(m.outstanding == nil || *m.outstanding == 0)
}

// Capabilities are observations of this endpoint, not promises about the model
// (tools, context size, streaming usage etc. remain provider/model concerns).
type Capabilities struct {
	Health    bool `json:"health"`
	Discovery bool `json:"discovery"`
	Metrics   bool `json:"metrics"`
	Idle      bool `json:"idle_metrics"`
	KVCache   bool `json:"kv_cache"`
	Tokens    bool `json:"generated_tokens"`
}

func (c *Capabilities) Observe(m Metrics) {
	c.Metrics = true
	c.Idle = m.IdleKnown()
	c.KVCache = m.KVCache != nil
	c.Tokens = m.GeneratedTokens != nil
}

type Adapter interface {
	Name() string
	Health(context.Context) error
	Models(context.Context) ([]string, error)
	Metrics(context.Context) (Metrics, error)
}

// Discover checks engine health before requesting its model catalog. Capabilities
// record which steps succeeded, even when the engine cannot serve models yet.
func Discover(ctx context.Context, adapter Adapter) ([]string, Capabilities, error) {
	var capabilities Capabilities
	if err := adapter.Health(ctx); err != nil {
		return nil, capabilities, err
	}
	capabilities.Health = true
	models, err := adapter.Models(ctx)
	capabilities.Discovery = err == nil
	return models, capabilities, err
}

type Descriptor struct {
	Name string `json:"name"`
	Protocol string `json:"protocol"`
	MetricContract bool `json:"metric_contract"`
}

type contract struct {
	running, waiting, cache, tokens, outstanding string
	singleModel bool
}

// Explicit selection: never infer engine identity from untrusted response text.
// The generic adapter permits health/discovery but cannot certify idle.
var registry = map[string]contract{
	"vllm": {running:"vllm:num_requests_running", waiting:"vllm:num_requests_waiting", cache:"vllm:kv_cache_usage_perc", tokens:"vllm:generation_tokens_total", outstanding:"vllm:num_requests_swapped"},
	"tensorfold": {running:"tensorfold:requests_running", waiting:"tensorfold:requests_waiting", cache:"tensorfold:kv_cache_usage_ratio", tokens:"tensorfold:generation_tokens_total", outstanding:"tensorfold:http_requests_active"},
	"sglang": {running:"sglang:num_running_reqs", waiting:"sglang:num_queue_reqs", cache:"sglang:token_usage", tokens:"sglang:generation_tokens_total"},
	"llama.cpp": {running:"llamacpp:requests_processing", waiting:"llamacpp:requests_deferred", cache:"llamacpp:kv_cache_usage_ratio", tokens:"llamacpp:tokens_predicted_total", singleModel:true},
	"openai": {},
}

func Name(kind string) string {
	if kind == "" { return "vllm" }
	return kind
}
func Valid(kind string) bool {
	_, ok := registry[Name(kind)]
	return ok
}

func HasMetricContract(kind string) bool {
	return registry[Name(kind)].running != ""
}

func Registry() []Descriptor {
	out := make([]Descriptor, 0, len(registry))
	for kind := range registry {
		out = append(out, Descriptor{Name:kind, Protocol:"openai", MetricContract:HasMetricContract(kind)})
	}
	sort.Slice(out, func(i,j int) bool { return out[i].Name < out[j].Name })
	return out
}

func New(kind string, origin *url.URL, key string, client *http.Client) (Adapter, error) {
	kind = Name(kind)
	c, ok := registry[kind]
	if !ok { return nil, fmt.Errorf("unknown engine %q", kind) }
	if origin == nil || client == nil { return nil, fmt.Errorf("engine origin and client required") }
	return &httpAdapter{kind:kind, origin:origin.String(), key:key, client:client, contract:c}, nil
}
