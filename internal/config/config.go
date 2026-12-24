package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"

	"ant-queen/internal/mailer"
)

type Config struct {
	Listen          string              `yaml:"listen" json:"listen"`
	PublicURL       string              `yaml:"public_url" json:"public_url"`
	DatabaseURL     string              `yaml:"database_url" json:"database_url"`
	RedisURL        string              `yaml:"redis_url" json:"redis_url"`
	EncryptionKey   string              `yaml:"encryption_key" json:"encryption_key"`
	WebURL          string              `yaml:"web_url" json:"web_url"`
	Auth            Auth                `yaml:"auth" json:"auth"`
	Providers       map[string]Provider `yaml:"providers" json:"providers"`
	Models          map[string]Model    `yaml:"models" json:"models"`
	Capture         Capture             `yaml:"capture" json:"capture"`
	Connectors      Connectors          `yaml:"connectors" json:"connectors"`
	MaxRequestBytes int64               `yaml:"max_request_bytes" json:"max_request_bytes"`
	RequestTimeout  time.Duration       `yaml:"request_timeout" json:"request_timeout"`
	UpstreamIdleTimeout time.Duration `yaml:"upstream_idle_timeout" json:"upstream_idle_timeout"`
	ProviderIdleTimeout map[string]time.Duration `yaml:"provider_idle_timeout" json:"provider_idle_timeout"`
	HeaderTimeout   time.Duration       `yaml:"upstream_header_timeout" json:"upstream_header_timeout"`
	// Per gateway process. Provider limits are shared across keys and model aliases.
	MaxInflight int `yaml:"max_inflight" json:"max_inflight"`
	ProviderInflight map[string]int `yaml:"provider_max_inflight" json:"provider_max_inflight"`
	RoutingGroup string `yaml:"routing_group" json:"routing_group"`
	RetryBudgetPerMinute int `yaml:"retry_budget_per_minute" json:"retry_budget_per_minute"`
	ShutdownTimeout time.Duration `yaml:"shutdown_timeout" json:"shutdown_timeout"`
	MaxRetries      int                 `yaml:"max_retries" json:"max_retries"`
	// DeferredSettlement records a non-streamed answer and what it used in one commit, and moves the amount to the
	// key's balance in the background (docs/gateway-settlement-proposal.md). Experimental; the archive worker must
	// be running, since it settles what a stopped gateway left.
	DeferredSettlement bool `yaml:"experimental_deferred_settlement" json:"experimental_deferred_settlement"`
	// Email turns on the built-in email__send tool; without it the tool does not exist.
	Email *mailer.Config `yaml:"email" json:"email"`
	// Link configures the worker link (docs/worker-link.md).
	Link Link `yaml:"link" json:"link"`
	// TrustForwarded takes a client's address from the X-Forwarded-For header the nearest proxy added: set it
	// when queen is behind a reverse proxy, never when clients reach it directly (they could then pick any
	// address). The address limits sign-in traffic (SignInPerMinute) and is shown as a worker's "last seen from".
	TrustForwarded bool `yaml:"trust_forwarded" json:"trust_forwarded"`
	// SignInPerMinute is how many requests one client address may make in a minute to each endpoint that works
	// before anyone is authenticated (sign-in, tokens, worker enrolment). Default 120.
	SignInPerMinute int `yaml:"sign_in_per_minute" json:"sign_in_per_minute"`
}

// Link settings for the relay between ant-drones and ant-worker.
type Link struct {
	// TrustForwarded is the older place of the top-level trust_forwarded, still read: either turns it on.
	TrustForwarded bool `yaml:"trust_forwarded" json:"trust_forwarded"`
}
type Auth struct {
	Mode            string   `yaml:"mode" json:"mode"`
	Issuer          string   `yaml:"issuer" json:"issuer"`
	ClientID        string   `yaml:"client_id" json:"client_id"`
	ClientSecret    string   `yaml:"client_secret" json:"client_secret"`
	OwnerSubjects   []string `yaml:"owner_subjects" json:"owner_subjects"`
	AdminSubjects   []string `yaml:"admin_subjects" json:"admin_subjects"`
	PayloadSubjects []string `yaml:"payload_subjects" json:"payload_subjects"`
	// GroupsClaim names the ID/access-token claim that lists the user's groups
	// (Keycloak "Group Membership" mapper). Leading "/" of group paths is ignored.
	GroupsClaim string `yaml:"groups_claim" json:"groups_claim"`
	// OwnerGroups / AdminGroups / PayloadGroups grant Owner, Admin and payload-read
	// from IdP groups. When any is set the IdP is authoritative: roles are
	// re-derived on every login. With no owner_groups or owner_subjects, the
	// admin groups and subjects grant Owner, as before the roles were split.
	OwnerGroups   []string `yaml:"owner_groups" json:"owner_groups"`
	AdminGroups   []string `yaml:"admin_groups" json:"admin_groups"`
	PayloadGroups []string `yaml:"payload_groups" json:"payload_groups"`
	// ServiceAudience is the "aud" a bearer access token must carry (default: client_id).
	ServiceAudience string `yaml:"service_audience" json:"service_audience"`
	// DeviceClientID is the public Keycloak client desktop and CLI tools sign in with (device
	// code). It is published at /.well-known/ant-queen so those tools need only the gateway URL.
	DeviceClientID string `yaml:"device_client_id" json:"device_client_id"`
	// ServiceClients lists OAuth clients (token "azp") whose client-credentials
	// tokens act as Admin (not Owner) on /admin/api, e.g. ai-service or provisioning jobs.
	ServiceClients []string `yaml:"service_clients" json:"service_clients"`
	// AllowUnverifiedEmail lets an e-mail address the identity provider has not marked verified
	// (email_verified: true) count where the gateway relies on it: linking a personal connector
	// account is matched by e-mail. Leave it off unless the provider does not send the claim at all.
	AllowUnverifiedEmail bool `yaml:"allow_unverified_email" json:"allow_unverified_email"`
	// InsecureAllowRemote lets mode "disabled" listen or be reached beyond this machine. Without sign-in every
	// caller is an Owner who can read captured conversations, so it is for a development container whose port
	// is published only on loopback, never for a server others can reach.
	InsecureAllowRemote bool `yaml:"insecure_allow_remote" json:"insecure_allow_remote"`
}
// UnauthenticatedEngineKey is the saved credential marker for registered engines without authentication.
const UnauthenticatedEngineKey = "none"

type Provider struct {
	Type    string `yaml:"type" json:"type"`
	BaseURL string `yaml:"base_url" json:"base_url"`
	APIKey  string `yaml:"api_key" json:"api_key"`
	// Set by the provider store for registered engines only.
	Unauthenticated bool `yaml:"-" json:"-"`
}
type Fallback struct {
	Alias string `yaml:"alias" json:"alias"`
	Provider string `yaml:"provider" json:"provider"`
}

type Model struct {
	CacheTTLSeconds int `yaml:"cache_ttl_seconds,omitempty" json:"cache_ttl_seconds,omitempty"`
	Adaptive bool `yaml:"adaptive,omitempty" json:"adaptive,omitempty"`
	Free bool `yaml:"free,omitempty" json:"free,omitempty"`
	Fallbacks []Fallback `yaml:"fallbacks,omitempty" json:"fallbacks,omitempty"`
	// Operator-declared deployment metadata, not model discovery or enforcement.
	ContextWindowTokens int64  `yaml:"context_window_tokens,omitempty" json:"context_window_tokens,omitempty"`
	Quantization string `yaml:"quantization,omitempty" json:"quantization,omitempty"`
	Provider            string  `yaml:"provider" json:"provider"`
	Model               string  `yaml:"model" json:"model"`
	MaxInputTokens      int64   `yaml:"max_input_tokens" json:"max_input_tokens"`
	MaxOutputTokens     int64   `yaml:"max_output_tokens" json:"max_output_tokens"`
	InputUSDPerMillion  float64 `yaml:"input_usd_per_million" json:"input_usd_per_million"`
	OutputUSDPerMillion float64 `yaml:"output_usd_per_million" json:"output_usd_per_million"`
	// What the model accepts, for clients such as Ant Code (published on /v1/models).
	// Nil means not stated, so the client keeps its own default.
	Images   *bool `yaml:"images,omitempty" json:"images,omitempty"`
	PDF      *bool `yaml:"pdf,omitempty" json:"pdf,omitempty"`
	Thinking *bool `yaml:"thinking,omitempty" json:"thinking,omitempty"`
	// ThinkingBudget and DefaultMaxTokens are client defaults in tokens; 0 means not stated.
	ThinkingBudget   int64 `yaml:"thinking_budget,omitempty" json:"thinking_budget,omitempty"`
	DefaultMaxTokens int64 `yaml:"default_max_tokens,omitempty" json:"default_max_tokens,omitempty"`
	// DisableThinking makes the gateway ask the engine to skip reasoning on every request that does not say
	// otherwise. For reasoning models behind vLLM or TensorFold, where a caller with a short time limit would
	// otherwise be cut off while the model is still thinking. Unlike Thinking, it changes what is sent upstream.
	DisableThinking bool `yaml:"disable_thinking,omitempty" json:"disable_thinking,omitempty"`
}

// Connectors limits how the gateway reaches connector servers (POST /v1/mcp).
type Connectors struct {
	// Timeout bounds each upstream MCP request; MaxResponseBytes each upstream response.
	Timeout          time.Duration `yaml:"timeout" json:"timeout"`
	MaxResponseBytes int64         `yaml:"max_response_bytes" json:"max_response_bytes"`
	// AllowedCIDRs lists private networks connectors may live in, e.g. "192.168.100.0/24".
	// Without an entry, private, loopback, link-local and metadata addresses are refused.
	AllowedCIDRs []string `yaml:"allowed_cidrs" json:"allowed_cidrs"`
	// AllowInsecureLocalhost permits http:// to localhost, for development only.
	AllowInsecureLocalhost bool `yaml:"allow_insecure_localhost" json:"allow_insecure_localhost"`
}

// neverAllowed are the addresses connectors.allowed_cidrs may not cover: this machine, link-local
// space (which holds the cloud metadata services that hand out credentials) and the metadata
// addresses that sit elsewhere. A range for a private network is meant to open that network, not
// these, and a range such as 0.0.0.0/0 or 169.254.0.0/16 would switch the SSRF policy off.
var neverAllowed = append(prefixes(
	"0.0.0.0/8", "127.0.0.0/8", "::/128", "::1/128",
	"169.254.0.0/16", "fe80::/10", // link-local, including 169.254.169.254 and the ECS task endpoint
), cloudMetadata...)

// cloudMetadata are the metadata services that hand out a cloud machine's credentials and sit outside
// link-local space.
var cloudMetadata = prefixes(
	"fd00:ec2::/32",      // AWS IPv6 metadata
	"168.63.129.16/32",   // Azure WireServer / metadata
	"100.100.100.200/32", // Alibaba Cloud metadata
	"192.0.0.192/32",     // Oracle Cloud metadata (older)
)

func prefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(cidrs))
	for i, c := range cidrs {
		out[i] = netip.MustParsePrefix(c)
	}
	return out
}

// IsMetadataAddress says whether ip is link-local (where most cloud metadata services sit) or another known
// metadata address. Nothing the gateway sends credentials to, a provider or a connector, belongs there.
func IsMetadataAddress(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	for _, p := range cloudMetadata {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// ForbiddenCIDR says why p may not be listed in connectors.allowed_cidrs, or returns "".
func ForbiddenCIDR(p netip.Prefix) string {
	p = p.Masked()
	if p.Addr().Is4In6() {
		return "is an IPv4-mapped IPv6 range, which never matches; write it as an IPv4 range"
	}
	for _, f := range neverAllowed {
		if p.Overlaps(f) {
			return "covers " + f.String() + " (this machine, link-local or a cloud metadata address)"
		}
	}
	return ""
}

// WithDefaults fills unset limits: 30s and 1 MiB.
func (c Connectors) WithDefaults() Connectors {
	if c.Timeout == 0 {
		c.Timeout = 30 * time.Second
	}
	if c.MaxResponseBytes == 0 {
		c.MaxResponseBytes = 1 << 20
	}
	return c
}

type Capture struct {
	RetentionDays int           `yaml:"retention_days" json:"retention_days"`
	ArchiveAfter  time.Duration `yaml:"archive_after" json:"archive_after"`
	Storage       string        `yaml:"storage" json:"storage"`
	Directory     string        `yaml:"directory" json:"directory"`
	Endpoint      string        `yaml:"endpoint" json:"endpoint"`
	Bucket        string        `yaml:"bucket" json:"bucket"`
	AccessKey     string        `yaml:"access_key" json:"access_key"`
	SecretKey     string        `yaml:"secret_key" json:"secret_key"`
	Secure        bool          `yaml:"secure" json:"secure"`
}

func Load(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	// Config is trusted operator input; environment references are expanded before YAML decoding.
	b = []byte(os.ExpandEnv(string(b)))
	if err = yaml.Unmarshal(b, &c); err != nil {
		return c, err
	}
	if value := os.Getenv("GATEWAY_LISTEN"); value != "" {
		c.Listen = value
	}
	if value := os.Getenv("GATEWAY_WEB_URL"); value != "" {
		c.WebURL = value
	}
	if value := os.Getenv("GATEWAY_PUBLIC_URL"); value != "" {
		c.PublicURL = value
	}
	if c.Listen == "" {
		c.Listen = "127.0.0.1:8080"
	}
	c.TrustForwarded = c.TrustForwarded || c.Link.TrustForwarded
	if c.SignInPerMinute == 0 {
		c.SignInPerMinute = 120
	}
	if c.Auth.GroupsClaim == "" {
		c.Auth.GroupsClaim = "groups"
	}
	if c.Auth.DeviceClientID == "" {
		c.Auth.DeviceClientID = "ant-code"
	}
	if c.Auth.ServiceAudience == "" {
		c.Auth.ServiceAudience = c.Auth.ClientID
	}
	if c.Auth.Mode == "" {
		c.Auth.Mode = "disabled"
	}
	if c.MaxRequestBytes == 0 {
		c.MaxRequestBytes = 2 << 20
	}
	if c.RequestTimeout == 0 {
		c.RequestTimeout = 10 * time.Minute
	}
	if c.HeaderTimeout == 0 {
		c.HeaderTimeout = 60 * time.Second
	}
	if c.Capture.RetentionDays == 0 {
		c.Capture.RetentionDays = 30
	}
	c.Connectors = c.Connectors.WithDefaults()
	if c.Capture.ArchiveAfter == 0 {
		c.Capture.ArchiveAfter = time.Minute
	}
	return c, c.Validate()
}

// listenHost is the host part of a listen address; "" (every interface) when it names none.
func listenHost(listen string) string {
	host, _, e := net.SplitHostPort(listen)
	if e != nil {
		return ""
	}
	return host
}

// isLoopbackHost says whether host names this machine only: localhost or a loopback IP address.
func isLoopbackHost(host string) bool {
	if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
		return true
	}
	ip, e := netip.ParseAddr(host)
	return e == nil && ip.IsLoopback()
}

func (c Config) Validate() error {
	if c.RoutingGroup != "" && (strings.TrimSpace(c.RoutingGroup) != c.RoutingGroup || len(c.RoutingGroup)>128) {
		return errors.New("routing_group must be at most 128 bytes without surrounding whitespace")
	}
	if c.RetryBudgetPerMinute < 0 || c.RetryBudgetPerMinute > 1000000 {
		return errors.New("retry_budget_per_minute must be 0 (default 60) or 1 to 1000000")
	}
	if c.ShutdownTimeout < 0 {
		return errors.New("shutdown_timeout cannot be negative")
	}
	if c.UpstreamIdleTimeout < 0 {
		return errors.New("upstream_idle_timeout cannot be negative")
	}
	for name, timeout := range c.ProviderIdleTimeout {
		if strings.TrimSpace(name) == "" || timeout <= 0 {
			return errors.New("provider_idle_timeout requires provider names and positive durations")
		}
	}
	if c.MaxInflight < 0 || c.MaxInflight > 100000 {
		return errors.New("max_inflight must be 0 (default 200) or 1 to 100000")
	}
	for name, limit := range c.ProviderInflight {
		if strings.TrimSpace(name) == "" || limit < 1 || limit > 100000 {
			return errors.New("provider_max_inflight requires provider names and limits from 1 to 100000")
		}
	}
	if c.Email != nil {
		if e := c.Email.Validate(); e != nil {
			return e
		}
	}
	if c.Connectors.Timeout < 0 || c.Connectors.Timeout > 10*time.Minute || c.Connectors.MaxResponseBytes < 0 || c.Connectors.MaxResponseBytes > 64<<20 {
		return errors.New("connectors: timeout up to 10m and max_response_bytes up to 64 MiB")
	}
	for _, cidr := range c.Connectors.AllowedCIDRs {
		p, e := netip.ParsePrefix(cidr)
		if e != nil {
			return fmt.Errorf("connectors.allowed_cidrs: %q is not a CIDR", cidr)
		}
		if why := ForbiddenCIDR(p); why != "" {
			return fmt.Errorf("connectors.allowed_cidrs: %q %s; list a narrower range that excludes it", cidr, why)
		}
	}
	if c.Auth.Mode != "disabled" && c.Auth.Mode != "oidc" {
		return errors.New("auth.mode must be disabled or oidc")
	}
	u, e := url.Parse(c.PublicURL)
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.Path != "" {
		return errors.New("public_url must be an HTTP origin without path")
	}
	if c.Auth.Mode == "disabled" && !c.Auth.InsecureAllowRemote && (!isLoopbackHost(listenHost(c.Listen)) || !isLoopbackHost(u.Hostname())) {
		return errors.New("auth.mode disabled makes every caller an Owner who can read captured conversations, so listen and public_url must be loopback addresses; turn on SSO (auth.mode oidc), or for a development container only set auth.insecure_allow_remote: true")
	}
	if c.WebURL != "" {
		web, e := url.Parse(c.WebURL)
		if e != nil || web.Host == "" || (web.Scheme != "http" && web.Scheme != "https") || web.User != nil || web.RawQuery != "" || web.Fragment != "" {
			return errors.New("invalid web_url")
		}
	}
	if c.Auth.Mode == "oidc" && (c.Auth.Issuer == "" || c.Auth.ClientID == "" || c.Auth.ClientSecret == "") {
		return errors.New("OIDC issuer, client_id and client_secret required")
	}
	if c.Auth.Mode != "oidc" && (len(c.Auth.ServiceClients) > 0 || len(c.Auth.OwnerGroups) > 0 || len(c.Auth.AdminGroups) > 0 || len(c.Auth.PayloadGroups) > 0) {
		return errors.New("auth groups and service_clients require auth.mode oidc")
	}
	if c.DatabaseURL == "" || c.RedisURL == "" {
		return errors.New("database_url and redis_url required")
	}
	k, e := base64.StdEncoding.DecodeString(c.EncryptionKey)
	if e != nil || len(k) != 32 {
		return errors.New("encryption_key must be base64 encoded 32 bytes")
	}
	if c.SignInPerMinute < 1 {
		return errors.New("sign_in_per_minute must be at least 1")
	}
	if c.MaxRequestBytes < 1 || c.RequestTimeout < time.Second || c.HeaderTimeout < time.Second || c.MaxRetries < 0 || c.MaxRetries > 2 {
		return errors.New("invalid request limits")
	}
	if c.Capture.RetentionDays < 1 || c.Capture.ArchiveAfter < 0 {
		return errors.New("invalid capture retention")
	}
	if c.Capture.Storage != "filesystem" && c.Capture.Storage != "s3" {
		return errors.New("capture.storage must be filesystem or s3")
	}
	if c.Capture.Storage == "filesystem" && c.Capture.Directory == "" {
		return errors.New("capture.directory required")
	}
	if c.Capture.Storage == "s3" && (c.Capture.Endpoint == "" || c.Capture.Bucket == "") {
		return errors.New("S3 endpoint and bucket required")
	}
	for name, m := range c.Models {
		if e := ValidateModel(name, m, c.Providers); e != nil {
			return e
		}
	}
	return nil
}

// ValidateModel checks one model alias against the providers it may use, at start-up and when one is saved in
// the Admin UI.
func (m Model) PricingReady() bool {
	return m.Free || m.InputUSDPerMillion > 0 || m.OutputUSDPerMillion > 0
}

func ValidateModel(name string, m Model, providers map[string]Provider) error {
	if m.CacheTTLSeconds < 0 || m.CacheTTLSeconds > 3600 || (m.CacheTTLSeconds > 0 && m.Adaptive) {
		return errors.New("cache TTL must be 0 to 3600 seconds and disabled for adaptive routing")
	}
	if m.Free && (m.InputUSDPerMillion != 0 || m.OutputUSDPerMillion != 0) {
		return fmt.Errorf("free model %s must have zero rates", name)
	}
	if len(m.Fallbacks) > 2 {
		return fmt.Errorf("choose at most two fallbacks")
	}
	seen := map[string]bool{name: true}
	for _, f := range m.Fallbacks {
		if _, exists := providers[f.Provider]; !exists || f.Alias == "" || seen[f.Alias] {
			return fmt.Errorf("invalid or duplicate fallback for %s", name)
		}
		seen[f.Alias] = true
	}
	p, ok := providers[m.Provider]
	if !ok {
		return fmt.Errorf("model %s references missing provider", name)
	}
	if p.Type != "openai" && p.Type != "anthropic" {
		return fmt.Errorf("unknown provider type for %s", name)
	}
	u, e := url.Parse(p.BaseURL)
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("invalid provider URL for %s", name)
	}
	if m.Model == "" || m.MaxInputTokens < 1 || m.MaxOutputTokens < 1 || m.InputUSDPerMillion < 0 || m.OutputUSDPerMillion < 0 || math.IsNaN(m.InputUSDPerMillion) || math.IsNaN(m.OutputUSDPerMillion) || math.IsInf(m.InputUSDPerMillion, 0) || math.IsInf(m.OutputUSDPerMillion, 0) || m.MaxInputTokens > 10000000 || m.MaxOutputTokens > 1000000 || m.InputUSDPerMillion > 1000000 || m.OutputUSDPerMillion > 1000000 {
		return fmt.Errorf("invalid model %s", name)
	}
	if m.ContextWindowTokens > 0 && m.MaxInputTokens+m.MaxOutputTokens > m.ContextWindowTokens {
		return fmt.Errorf("max_input_tokens + max_output_tokens must not exceed context_window_tokens for %s", name)
	}
	if m.ContextWindowTokens < 0 || m.ContextWindowTokens > 11000000 ||
		len(m.Quantization) > 64 || strings.TrimSpace(m.Quantization) != m.Quantization ||
		strings.IndexFunc(m.Quantization, func(r rune) bool {return !unicode.IsPrint(r)}) >= 0 {
		return fmt.Errorf("invalid operator-declared model metadata for %s", name)
	}
	if m.ThinkingBudget < 0 || m.ThinkingBudget >= m.MaxOutputTokens || m.DefaultMaxTokens < 0 || m.DefaultMaxTokens > m.MaxOutputTokens || (m.ThinkingBudget > 0 && m.Thinking != nil && !*m.Thinking) {
		return fmt.Errorf("invalid client defaults for model %s", name)
	}
	return nil
}
