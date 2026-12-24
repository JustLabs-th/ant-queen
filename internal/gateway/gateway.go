package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"ant-queen/internal/config"
	"ant-queen/internal/provider"
	"ant-queen/internal/quota"
	"ant-queen/internal/store"
)

// TokenKeys resolves an IdP access token to an accounting key (see identity.Auth.KeyForToken).
type TokenKeys interface {
	KeyForToken(ctx context.Context, raw string) (store.Key, error)
}

// SessionKeys resolves a worker session's token to the accounting key of the person who opened the session, with
// the worker set (docs/worker-codex.md).
type SessionKeys interface {
	KeyForSession(ctx context.Context, token string) (store.Key, error)
}

// findKey authenticates a bearer credential: a worker session's token, an IdP token when SSO keys are enabled, else
// an API key.
func (g *Gateway) findKey(ctx context.Context, tok string) (store.Key, error) {
	if strings.HasPrefix(tok, store.SessionTokenPrefix) {
		if g.Sessions == nil {
			return store.Key{}, store.ErrNotFound
		}
		return g.Sessions.KeyForSession(ctx, tok)
	}
	if g.Tokens != nil && ((strings.Count(tok, ".") == 2 && strings.HasPrefix(tok, "ey")) || strings.HasPrefix(tok, store.AccessTokenPrefix)) {
		return g.Tokens.KeyForToken(ctx, tok)
	}
	return g.Store.FindKey(ctx, tok)
}

func authFailure(e error) (int, string, string) {
	if errors.Is(e, store.ErrNoPolicy) || errors.Is(e, store.ErrRevoked) {
		return 403, "no_access_policy", "This identity has no access policy for the gateway"
	}
	return 401, "invalid_api_key", "A valid gateway API key or access token is required"
}

type Gateway struct {
	stages       *prometheus.HistogramVec
	completions  *completionCache
	shared       *sharedRouting
	Tokens       TokenKeys
	TTFT         prometheus.Histogram
	firstContent prometheus.Histogram
	captureBatch prometheus.Histogram
	breaker      *circuitBreaker
	retries      *retryBudget
	inflight     chan struct{}
	overload     prometheus.Counter
	Config       config.Config
	Store        *store.Store
	Quota        *quota.Limiter
	// Sessions resolves worker session tokens; nil without the worker link.
	Sessions SessionKeys
	// PoolController is the infrastructure controller whose managed pools may say which replica answered; nil
	// without one.
	PoolController *url.URL
	// Connector (MCP) state: the cached tool lists and the SSRF-checked HTTP client.
	mcpTools      toolCache
	oauthMeta     oauthMetaCache
	mcpClient     *http.Client
	mcpClientOnce sync.Once
	Client        *http.Client
	// Mail says which mailer the built-in email__send tool uses: the configuration file's, or the one
	// saved in the Admin UI.
	Mail     *MailSource
	Requests *prometheus.CounterVec
	Latency  prometheus.Histogram
}

func New(c config.Config, s *store.Store, q *quota.Limiter, reg *prometheus.Registry) *Gateway {
	limit := c.MaxInflight
	if limit <= 0 {
		limit = 200
	}
	t := providerTransport(c, limit)
	g := &Gateway{Config: c, Store: s, Quota: q, Client: &http.Client{Transport: otelhttp.NewTransport(metadataGuard{t}), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if s != nil {
		s.RegisterBillingMetrics(reg)
	}
	g.completions = newCompletionCache(reg)
	g.breaker = newBreaker(reg)
	g.retries = newRetryBudget(c.RetryBudgetPerMinute, reg)
	if c.RoutingGroup != "" {
		g.shared = newSharedRouting(c, q.Client)
	} else {
		g.breaker.limits = c.ProviderInflight
	}
	g.inflight = make(chan struct{}, limit)
	g.overload = prometheus.NewCounter(prometheus.CounterOpts{Name: "gateway_overload_rejections_total", Help: "Inference requests rejected by global or provider capacity limits."})
	reg.MustRegister(g.overload, prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "gateway_inflight_requests", Help: "Inference requests holding a gateway slot."}, func() float64 { return float64(len(g.inflight)) }))
	g.Mail = NewMailSource(c.Email, s)
	g.Requests = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "gateway_requests_total", Help: "Inference requests by outcome."}, []string{"state"})
	g.Latency = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "gateway_request_duration_seconds", Help: "Total inference request duration.", Buckets: []float64{.1, .5, 1, 5, 15, 60, 180, 600}})
	g.TTFT = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "gateway_time_to_first_write_seconds", Help: "Time to first successful streamed write (includes role/metadata events).", Buckets: []float64{.1, .5, 1, 2, 5, 15, 60}})
	g.firstContent = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "gateway_time_to_first_output_seconds", Help: "Time to first flushed chat content or tool delta, excluding metadata.", Buckets: []float64{.01, .025, .05, .1, .25, .5, 1, 2, 5, 15, 60}})
	g.captureBatch = prometheus.NewHistogram(prometheus.HistogramOpts{Name: "gateway_stream_capture_frames", Help: "Upstream frames per successful stream capture statement.", Buckets: []float64{1, 2, 4, 8, maxBatchFrames}})
	g.stages = prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "gateway_inference_stage_seconds", Help: "Wall time per inference operation, including connection and lock waits.", Buckets: prometheus.ExponentialBuckets(0.000125, 2, 16)}, []string{"stage"})
	reg.MustRegister(g.stages, g.Requests, g.Latency, g.TTFT, g.firstContent, g.captureBatch)
	return g
}

// lookupProvider prefers operator config; otherwise it uses a provider added in the Admin UI.
func (g *Gateway) lookupProvider(ctx context.Context, name string) (config.Provider, error) {
	if p, ok := g.Config.Providers[name]; ok {
		return p, nil
	}
	p, _, e := g.Store.UIProvider(ctx, name)
	return p, e
}
func Cost(m config.Model, input, output int64) int64 {
	return int64(math.Ceil(float64(input)*m.InputUSDPerMillion + float64(output)*m.OutputUSDPerMillion))
}
func token(r *http.Request) string {
	p := strings.SplitN(r.Header.Get("Authorization"), " ", 2)
	if len(p) == 2 && strings.EqualFold(p[0], "Bearer") {
		return p[1]
	}
	return ""
}

func (g *Gateway) Models(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	rid := store.ID()
	w.Header().Set("X-Request-ID", rid)
	w.Header().Set("Cache-Control", "no-store")
	record := store.Request{ID: rid, Model: "catalog", Operation: "model.list", State: "rejected", UsageStatus: "not_started"}
	k, keyErr := g.findKey(ctx, token(r))
	if keyErr == nil {
		record.By(k)
	}
	if e := g.Store.Start(ctx, record, nil, g.Config.Capture.RetentionDays); e != nil {
		writeError(w, 503, "capture_unavailable", "Request logging is unavailable")
		return
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if e := g.Store.Finish(c, record); e != nil {
			slog.Error("catalog request finalization failed", "request_id", rid)
		}
	}()
	status := 200
	var body []byte
	if keyErr != nil {
		var message string
		status, record.Error, message = authFailure(keyErr)
		body = errorBody(record.Error, message)
	} else {
		models, e := g.Store.Models(ctx)
		if e != nil {
			status = 503
			record.Error = "catalog_unavailable"
			body = errorBody(record.Error, "Model catalog unavailable")
		} else {
			names := []string{}
			for n := range models {
				names = append(names, n)
			}
			slices.Sort(names)
			list := []any{}
			for _, n := range names {
				if slices.Contains(k.Models, n) {
					// context_window and max_output_tokens let clients size their prompts from the
					// gateway instead of repeating the numbers in their own settings.
					m := models[n]
					entry := map[string]any{"id": n, "object": "model", "owned_by": "gateway", "context_window": m.MaxInputTokens, "max_output_tokens": m.MaxOutputTokens}
					if k.Budget > 0 && !m.PricingReady() {
						entry["pricing_required"] = true
					}
					// Capabilities and client defaults, only when the alias states them.
					for k, v := range map[string]*bool{"images": m.Images, "pdf": m.PDF, "thinking": m.Thinking} {
						if v != nil {
							entry[k] = *v
						}
					}
					if m.ThinkingBudget > 0 {
						entry["thinking_budget"] = m.ThinkingBudget
					}
					if m.DefaultMaxTokens > 0 {
						entry["default_max_tokens"] = m.DefaultMaxTokens
					}
					list = append(list, entry)
				}
			}
			body, _ = json.Marshal(map[string]any{"object": "list", "data": list})
			record.State = "completed"
		}
	}
	meta, _ := json.Marshal(map[string]string{"method": r.Method, "path": r.URL.Path})
	if e := g.Store.Capture(ctx, rid, "", "client_request_metadata", meta); e != nil {
		record.State = "capture_failed"
		record.Status = 503
		writeError(w, 503, "capture_unavailable", "Logging unavailable")
		return
	}
	if e := g.Store.Capture(ctx, rid, "", "client_response", body); e != nil {
		record.State = "capture_failed"
		record.Status = 503
		writeError(w, 503, "capture_unavailable", "Logging unavailable")
		return
	}
	record.Status = status
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// ClientConfig gives Ant Code the company's settings for the caller (see store.ClientSettings),
// plus how conversations are kept so the app can tell people. It is authenticated like
// /v1/models and is not captured: it carries no conversation.
func (g *Gateway) ClientConfig(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	w.Header().Set("Cache-Control", "no-store")
	k, e := g.findKey(ctx, token(r))
	if e != nil {
		status, code, message := authFailure(e)
		writeError(w, status, code, message)
		return
	}
	s, e := g.Store.Settings(ctx)
	if e != nil {
		writeError(w, 503, "settings_unavailable", "Settings are unavailable")
		return
	}
	// The tool set of the person's roles (docs/worker-roles.md) narrows what the company already says. A key with
	// no person behind it gets the company settings alone.
	var access *store.RoleAccess
	if k.Owner != nil {
		acc, e := g.Store.AccessOf(ctx, *k.Owner)
		if e != nil {
			writeError(w, 503, "roles_unavailable", "Roles are unavailable")
			return
		}
		access = &acc
	}
	config := store.BuildClientConfig(s, g.Config.Capture.RetentionDays, k.Models, access)
	if config.CodexError != "" {
		slog.Warn("Drones policy unresolved", "key_id", k.ID, "error", config.CodexError)
	}
	b, _ := json.Marshal(config)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

// unstatedMaxTokens is the output budget for a request that names none: the model's default_max_tokens when the
// operator set one, else 1024. Codex never names one, and a thinking model can spend 1024 tokens before it answers.
func unstatedMaxTokens(model config.Model) int64 {
	if model.DefaultMaxTokens > 0 {
		return min(model.DefaultMaxTokens, model.MaxOutputTokens)
	}
	return min(int64(1024), model.MaxOutputTokens)
}

func errorBody(code, message string) []byte {
	b, _ := json.Marshal(map[string]any{"error": map[string]string{"type": "gateway_error", "code": code, "message": message}})
	return b
}
func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(errorBody(code, message))
}

// Admit before buffering the body. Responses translates into chat internally
// and holds this same slot through the final response conversion.
func (g *Gateway) admit(w http.ResponseWriter) bool {
	select {
	case g.inflight <- struct{}{}:
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(30 * time.Second))
		return true
	default:
		g.overload.Inc()
		w.Header().Set("Retry-After", "1")
		w.Header().Set("Cache-Control", "no-store")
		writeError(w, 503, "gateway_busy", "Gateway capacity reached. Retry shortly.")
		return false
	}
}

func (g *Gateway) Chat(w http.ResponseWriter, r *http.Request) {
	if !g.admit(w) {
		return
	}
	defer func() { <-g.inflight }()
	g.chat(w, r)
}

func (g *Gateway) chat(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	measureStage := func(name string) *prometheus.Timer { return prometheus.NewTimer(g.stages.WithLabelValues(name)) }
	ctx, cancel := context.WithTimeout(r.Context(), g.Config.RequestTimeout)
	defer cancel()
	rid := store.ID()
	w.Header().Set("X-Request-ID", rid)
	w.Header().Set("Cache-Control", "no-store")
	record := store.Request{ID: rid, State: "rejected", UsageStatus: "not_started"}
	// Body size is bounded at admission; rejected oversized bodies retain the received prefix.
	raw, readErr := io.ReadAll(io.LimitReader(r.Body, g.Config.MaxRequestBytes+1))
	if int64(len(raw)) > g.Config.MaxRequestBytes {
		raw = raw[:g.Config.MaxRequestBytes]
		readErr = errors.New("body too large")
	}
	request, parseErr := provider.Decode(raw)
	// Both lookups read live state. Join before evaluating access or routing.
	var k store.Key
	var keyErr error
	authDone := make(chan struct{})
	go func() {
		defer close(authDone)
		authTimer := measureStage("auth")
		k, keyErr = g.findKey(ctx, token(r))
		authTimer.ObserveDuration()
	}()
	modelTimer := measureStage("model")
	model, modelErr := g.Store.Model(ctx, request.Model)
	modelTimer.ObserveDuration()
	<-authDone
	if keyErr == nil {
		record.By(k)
	}
	if parseErr == nil {
		record.Model = request.Model
		record.Stream = request.Stream
	}

	found := modelErr == nil
	if found {
		record.Provider = model.Provider
	}
	// A caller without a valid key gets its refusal on record, not its body: no quota applies before the key is
	// known, so keeping what anyone sends would let anyone fill the capture store.
	kept := raw
	if keyErr != nil {
		kept = nil
	}
	meta, _ := json.Marshal(map[string]string{"method": r.Method, "path": r.URL.Path})
	// Rejections and cache hits still need a standalone request journal.
	recorded := false
	ensureRecorded := func() bool {
		if recorded {
			return true
		}
		journalCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer stop()
		startTimer := measureStage("start")
		startErr := g.Store.StartWithMetadata(journalCtx, &record, kept, meta, g.Config.Capture.RetentionDays)
		startTimer.ObserveDuration()
		if startErr != nil {
			writeError(w, 503, "capture_unavailable", "Request logging is unavailable")
			return false
		}
		recorded = true
		return true
	}
	var aid string
	var pending bool
	// answerRecorded: the request was to be closed together with its answer, its reservation settled later.
	var answerRecorded bool
	var upstreamStatus int
	var cacheKey completionKey
	var cacheBody []byte
	var cacheTTL time.Duration
	var releaseDone chan struct{}
	defer func() {
		if releaseDone != nil {
			defer func() { <-releaseDone }()
		}
		if !recorded {
			return
		}
		finishCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		finishTimer := measureStage("finish")
		lastAttempt := ""
		if pending {
			lastAttempt = aid
		}
		var finishErr error
		if !answerRecorded {
			finishErr = g.Store.FinishWithAttempt(finishCtx, record, lastAttempt, upstreamStatus)
		} else if record.State != "completed" {
			finishErr = g.finishUndelivered(finishCtx, record, lastAttempt, upstreamStatus)
		}
		if answerRecorded {
			g.Store.SettleSoon(k.ID)
		}
		finishTimer.ObserveDuration()
		if finishErr != nil {
			slog.Error("request finalization failed", "request_id", rid)
			record.State = "finalization_failed"
		} else if len(cacheBody) > 0 && record.State == "completed" && record.UsageStatus == "reported" {
			g.completions.put(cacheKey, cacheBody, cacheTTL)
		}
		g.Requests.WithLabelValues(record.State).Inc()
		g.Latency.Observe(time.Since(started).Seconds())
	}()
	localFailure := false
	capture := func(attempt, stage string, payload []byte) error {
		captureCtx := ctx
		// The request deadline must not prevent recording its own timeout.
		if stage == "client_response" && attempt == "" && ctx.Err() == context.DeadlineExceeded {
			var stop context.CancelFunc
			captureCtx, stop = context.WithTimeout(r.Context(), 2*time.Second)
			defer stop()
		}
		captureTimer := measureStage("capture")
		err := g.Store.CaptureEvents(captureCtx, rid, attempt, record.Encrypted, store.CaptureEvent{Stage: stage, Payload: payload})
		captureTimer.ObserveDuration()
		if err != nil {
			localFailure = true
		}
		return err
	}
	fail := func(status int, code, message string) {
		if !ensureRecorded() {
			return
		}
		record.Status = status
		record.Error = code
		b := errorBody(code, message)
		if e := capture("", "client_response", b); e != nil {
			record.State = "capture_failed"
			writeError(w, 503, "capture_unavailable", "Response logging is unavailable")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(b)
	}

	if readErr != nil {
		fail(413, "request_body_rejected", "Body unreadable or exceeds configured size limit")
		return
	}
	if keyErr != nil {
		status, code, message := authFailure(keyErr)
		fail(status, code, message)
		return
	}
	if parseErr != nil {
		fail(400, "invalid_request", parseErr.Error())
		return
	}
	if !found || !slices.Contains(k.Models, request.Model) {
		fail(403, "model_not_allowed", "Model alias is unavailable for this key")
		return
	}
	if request.MaxTokens == 0 {
		request.MaxTokens = unstatedMaxTokens(model)
	}
	if request.MaxTokens > model.MaxOutputTokens {
		// Clients such as coding agents ask for a fixed large budget; clamp it to the model's
		// cap instead of failing. The captured client request keeps the original value.
		w.Header().Set("X-Gateway-Max-Tokens-Clamped", fmt.Sprintf("%d->%d", request.MaxTokens, model.MaxOutputTokens))
		request.MaxTokens = model.MaxOutputTokens
	}
	if model.Images != nil && !*model.Images && provider.HasImages(request) {
		fail(400, "images_unsupported", "This model does not accept images")
		return
	}
	// A high estimate, not a tokenizer: it refuses only prompts that clearly do not fit, and
	// the provider remains the authority on its exact context.
	if est := provider.EstimateInputTokens(request); est > model.MaxInputTokens {
		fail(400, "input_limit", fmt.Sprintf("Request is about %d input tokens, above this model's limit of %d", est, model.MaxInputTokens))
		return
	}
	p, e := g.lookupProvider(ctx, model.Provider)
	if e != nil {
		fail(503, "provider_unavailable", "Provider configuration could not be loaded")
		return
	}
	body, e := provider.Build(request, model, p)
	if e != nil {
		fail(400, "unsupported_request", e.Error())
		return
	}
	if p.APIKey == "" {
		fail(503, "provider_unconfigured", "Provider credentials have not been configured")
		return
	}
	quotaTimer := measureStage("quota")
	release, e := g.Quota.Acquire(ctx, k.ID, rid, k.RPM, k.Concurrency, g.Config.RequestTimeout+30*time.Second)
	quotaTimer.ObserveDuration()
	if e != nil {
		if errors.Is(e, quota.ErrLimit) {
			w.Header().Set("Retry-After", "60")
			fail(429, "rate_limit", "Rate or concurrency limit exceeded")
		} else {
			fail(503, "quota_unavailable", "Quota service is unavailable")
		}
		return
	}
	// Redis release and settlement are independent. Await both before returning.
	releaseDone = make(chan struct{})
	defer func() {
		go func() {
			defer close(releaseDone)
			timer := measureStage("quota_release")
			release()
			timer.ObserveDuration()
		}()
	}()
	unit := Cost(model, model.MaxInputTokens, request.MaxTokens)
	if k.Budget > 0 && !model.PricingReady() {
		fail(400, "pricing_required", "Configure model pricing before using a budget-limited key")
		return
	}
	reserveBudget := func(amount int64) bool {
		reserveTimer := measureStage("reserve")
		reserve := func() error { return g.Store.Reserve(ctx, rid, k.ID, amount) }
		err := g.settleAndRetry(ctx, k.ID, reserve(), reserve)
		reserveTimer.ObserveDuration()
		if err != nil {
			if errors.Is(err, store.ErrBudget) {
				fail(402, "budget_exceeded", "Monthly budget cannot cover request reservation")
			} else {
				fail(503, "budget_unavailable", "Budget service is unavailable")
			}
			return false
		}
		return true
	}
	cacheKey, cacheable := cacheIdentity(r, request, k, model, p, raw)
	if r.Header.Get("X-Gateway-Cache") == "use" {
		w.Header().Set("X-Gateway-Cache", "BYPASS")
	}
	primary := deploymentOf(model, p)
	if cacheable {
		cacheTTL = time.Duration(model.CacheTTLSeconds) * time.Second
		if answer := g.completions.get(cacheKey); answer != nil {
			if !ensureRecorded() || !reserveBudget(0) {
				return
			}
			record.UsageStatus = "cache_hit"
			if err := capture("", "client_response", answer); err != nil {
				record.State = "capture_failed"
				fail(503, "capture_unavailable", "Response logging is unavailable")
				return
			}
			w.Header().Set("X-Gateway-Cache", "HIT")
			w.Header().Set("Content-Type", "application/json")
			record.Status = 200
			record.State = "completed"
			if _, err := w.Write(answer); err != nil {
				record.State = "incomplete"
				record.Error = "response_interrupted"
			}
			return
		}
		w.Header().Set("X-Gateway-Cache", "MISS")
	}
	routes := g.planRoutes(ctx, request, k, route{model, p, body, unit})
	routes, retryAfter, busy, routeErr := g.available(ctx, routes)
	if routeErr != nil {
		fail(503, "routing_unavailable", "Shared routing state is unavailable")
		return
	}
	paused := func() {
		if busy {
			g.overload.Inc()
			w.Header().Set("Retry-After", "1")
			fail(503, "providers_busy", "Eligible providers are at capacity. Retry shortly.")
			return
		}
		w.Header().Set("Retry-After", fmt.Sprintf("%.0f", math.Max(1, math.Ceil(retryAfter.Seconds()))))
		fail(503, "routes_paused", "All eligible model routes are temporarily paused. Retry after the indicated delay.")
	}
	if len(routes) == 0 {
		paused()
		return
	}
	var reserve int64
	for _, target := range routes {
		reserve += target.unit
	}
	record.UsageStatus = "unknown"
	record.State = "failed"
	var responseMeta []byte
	var resp *http.Response
	uncertainCost := int64(0)
	settleRejected := func() {
		record.Cost = uncertainCost
		record.UsageStatus = "provider_rejected"
		if uncertainCost > 0 {
			record.UsageStatus = "estimated_unknown"
		}
	}
	var ticket *permit
	attempts := 0
	adaptive := model.Adaptive
	for attempt := range routes {
		pass, wait := g.breaker.choose(routes[attempt:], adaptive, request.Stream)
		target := routes[attempt]
		if pass == nil {
			if wait == 0 {
				busy = true
				continue
			}
			if retryAfter == 0 || wait < retryAfter {
				retryAfter = wait
			}
			continue
		}
		status, wait, claimErr := g.claim(ctx, pass, attempts > 0)
		if claimErr != nil || status != admitted {
			pass.finish(ignored, 0)
			if claimErr != nil {
				settleRejected()
				fail(503, "routing_unavailable", "Shared routing state is unavailable")
				return
			}
			switch status {
			case outOfRetries:
				settleRejected()
				fail(502, "retry_budget_exhausted", "Provider rejected the request and the gateway retry budget is exhausted")
				return
			case atCapacity:
				busy = true
			case pausedRoute:
				if retryAfter == 0 || wait < retryAfter {
					retryAfter = wait
				}
			}
			continue
		}
		ticket = pass
		// An early return due to local work must release a probe without
		// penalizing the provider. finish is idempotent on this goroutine.
		defer pass.finish(ignored, 0)
		attempts++
		model, p, body, unit = target.model, target.provider, target.body, target.unit
		record.Provider = model.Provider
		if attempts == 1 {
			timer := measureStage("reserve_attempt")
			aid, recorded, e = g.Store.AdmitAttempt(ctx, &record, model.Model, reserve, body, kept, meta, g.Config.Capture.RetentionDays)
			if e == nil && !recorded {
				if !ensureRecorded() {
					timer.ObserveDuration()
					return
				}
				aid, e = g.Store.ReserveAttempt(ctx, &record, k.ID, model.Model, reserve, body)
			}
			// A refused admission still recorded the request, so only the reservation is tried again.
			e = g.settleAndRetry(ctx, k.ID, e, func() (err error) {
				aid, err = g.Store.ReserveAttempt(ctx, &record, k.ID, model.Model, reserve, body)
				return err
			})
			timer.ObserveDuration()
			if errors.Is(e, store.ErrBudget) {
				record.State = "rejected"
				record.UsageStatus = "not_started"
				fail(402, "budget_exceeded", "Monthly budget cannot cover request reservation")
				return
			}
		} else {
			timer := measureStage("attempt")
			aid, e = g.Store.StartAttempt(ctx, &record, model.Model, attempts, body)
			timer.ObserveDuration()
		}
		if e != nil {
			settleRejected()
			if attempts == 1 {
				record.UsageStatus = "not_started"
			}
			fail(503, "capture_unavailable", "Attempt logging is unavailable")
			return
		}
		pending, upstreamStatus = true, 0
		path := "/chat/completions"
		if p.Type == "anthropic" {
			path = "/messages"
		}
		req, e := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.BaseURL, "/")+path, bytes.NewReader(body))
		if e != nil {
			settleRejected()
			if attempts == 1 {
				record.UsageStatus = "not_started"
			}
			fail(500, "upstream_request_invalid", "Provider request could not be constructed")
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept-Encoding", "identity")
		if p.Type == "anthropic" {
			req.Header.Set("x-api-key", p.APIKey)
			req.Header.Set("anthropic-version", "2023-06-01")
		} else if !p.Unauthenticated {
			req.Header.Set("Authorization", "Bearer "+p.APIKey)
		}
		upstreamCtx, stopUpstream := context.WithCancel(ctx)
		defer stopUpstream()
		ticket.started = time.Now()
		upstreamHeadersTimer := measureStage("upstream_headers")
		resp, e = g.Client.Do(req.WithContext(upstreamCtx))
		upstreamHeadersTimer.ObserveDuration()
		if e != nil {
			if r.Context().Err() == nil {
				ticket.finish(unhealthy, 0)
			}
			attemptCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
			pending = g.Store.FinishAttempt(attemptCtx, aid, "transport_error", 0) != nil
			stop()
			if ctx.Err() == context.DeadlineExceeded {
				fail(504, "request_timeout", "Request timed out")
				return
			}
			var timeout interface{ Timeout() bool }
			if errors.As(e, &timeout) && timeout.Timeout() && ctx.Err() == nil {
				fail(504, "upstream_timeout", "Provider did not respond in time")
				return
			}
			fail(502, "upstream_unavailable", "Provider request failed")
			return
		}
		resp.Body = &idleBody{ReadCloser: resp.Body, timeout: idleTimeout(g.Config, model.Provider), cancel: stopUpstream}
		upstreamStatus = resp.StatusCode
		g.recordServedBy(ctx, aid, p, resp.Header)
		meta, _ := json.Marshal(map[string]any{"status": resp.StatusCode, "content_type": resp.Header.Get("Content-Type"), "request_id": resp.Header.Get("X-Request-ID")})
		// Journal a bounded response in one commit before its first write.
		// Unknown/large bodies keep incremental logging and immediate headers.
		if resp.StatusCode == 200 && resp.ContentLength > 0 && resp.ContentLength <= maxBatchBytes && (!request.Stream || strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream")) {
			responseMeta = meta
		} else if e = capture(aid, "upstream_response_metadata", meta); e != nil {
			resp.Body.Close()
			fail(503, "capture_unavailable", "Response logging is unavailable")
			return
		}
		retryable := resp.StatusCode == 429 || resp.StatusCode == 502 || resp.StatusCode == 503 || resp.StatusCode == 504
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			break
		}
		// Bound and capture provider errors without forwarding their body to the caller.
		n, copyErr := io.Copy(&captureWriter{capture: capture, aid: aid}, io.LimitReader(resp.Body, 32<<20+1))
		e = copyErr
		if e == nil && n > 32<<20 {
			e = errors.New("upstream error body exceeds limit")
		}
		resp.Body.Close()
		ticket.reject(upstreamStatus, resp.Header.Get("Retry-After"))
		if e != nil {
			attemptCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
			pending = g.Store.FinishAttempt(attemptCtx, aid, "capture_or_read_failed", resp.StatusCode) != nil
			stop()
			if ctx.Err() == context.DeadlineExceeded && !localFailure {
				fail(504, "request_timeout", "Request timed out")
				return
			}
			if errors.Is(e, errUpstreamIdle) {
				fail(504, "upstream_timeout", "Provider stopped sending data")
				return
			}
			fail(502, "upstream_read_failed", "Provider response could not be captured")
			return
		}
		if e = g.Store.FinishAttempt(ctx, aid, "upstream_error", resp.StatusCode); e != nil {
			fail(503, "capture_unavailable", "Attempt finalization is unavailable")
			return
		}
		pending = false
		if resp.StatusCode >= 500 {
			uncertainCost += unit
		}
		if !retryable || attempt == len(routes)-1 {
			settleRejected()
			fail(502, "upstream_error", fmt.Sprintf("Provider returned HTTP %d", resp.StatusCode))
			return
		}
		select {
		case <-ctx.Done():
			settleRejected()
			fail(504, "request_timeout", "Request timed out")
			return
		case <-time.After(time.Duration(attempts) * (150*time.Millisecond + rand.N(100*time.Millisecond))):
		}
	}
	// A candidate can open between planning and dispatch. Never reuse a
	// rejected response or charge the reservation for skipped attempts.
	if resp == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		settleRejected()
		paused()
		return
	}
	defer resp.Body.Close()
	var u provider.Usage
	var streamDone bool
	if request.Stream {
		if !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
			ticket.finish(unhealthy, 0)
			fail(502, "invalid_upstream_response", "Provider did not return an event stream")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Accel-Buffering", "no")
		firstWrite := true
		aliasJSON, _ := json.Marshal(request.Model)
		converter := provider.AnthropicStream{Model: request.Model, IncludeUsage: request.StreamOptions != nil && request.StreamOptions.IncludeUsage}
		// convert turns one upstream frame into what the client is sent (nothing for some frames), noting usage
		// and the end of the stream on the way.
		convert := func(frame []byte) ([]byte, error) {
			if p.Type == "anthropic" {
				out, err := converter.Convert(frame)
				if err != nil {
					return nil, err
				}
				u = provider.Usage{Input: converter.Input, Output: converter.Output, Known: converter.Known}
				streamDone = converter.Done
				return out, nil
			}
			data := provider.SSEData(frame)
			if bytes.Equal(data, []byte("[DONE]")) {
				streamDone = true
				return frame, nil
			}
			if len(data) == 0 {
				return frame, nil
			}
			var v map[string]json.RawMessage
			if json.Unmarshal(data, &v) != nil {
				return nil, errors.New("invalid upstream SSE JSON")
			}
			if _, ok := v["error"]; ok {
				return nil, errors.New("upstream SSE error")
			}
			if _, ok := v["usage"]; ok {
				if parsed := provider.ParseUsage(data, "openai"); parsed.Known {
					u = parsed
				}
			}
			if original, ok := v["model"]; !ok || bytes.Equal(original, aliasJSON) {
				return frame, nil
			}
			v["model"] = aliasJSON
			normalized, err := json.Marshal(v)
			if err != nil {
				return nil, err
			}
			return append(append([]byte("data: "), normalized...), []byte("\n\n")...), nil
		}
		streamReader := &io.LimitedReader{R: resp.Body, N: 32<<20 + 1}
		rc := http.NewResponseController(w)
		e = captureStream(streamReader, convert, func(events []store.CaptureEvent, frames int) error {
			if responseMeta != nil {
				events = append([]store.CaptureEvent{{Stage: "upstream_response_metadata", Payload: responseMeta}}, events...)
				responseMeta = nil
			}
			streamCaptureTimer := measureStage("stream_capture")
			err := g.Store.CaptureEvents(ctx, rid, aid, record.Encrypted, events...)
			streamCaptureTimer.ObserveDuration()
			if err != nil {
				return err
			}
			g.captureBatch.Observe(float64(frames))
			return nil
		}, func(out []byte) error {
			_ = rc.SetWriteDeadline(time.Now().Add(30 * time.Second))
			record.Status = http.StatusOK
			localFailure = true
			n, err := w.Write(out)
			if err != nil {
				return err
			}
			if n != len(out) {
				return io.ErrShortWrite
			}
			if firstWrite {
				g.TTFT.Observe(time.Since(started).Seconds())
				firstWrite = false
			}
			if err := rc.Flush(); err != nil {
				return err
			}
			_ = rc.SetWriteDeadline(time.Time{})
			localFailure = false
			if record.FirstOutputAt == nil && provider.HasOutput(provider.SSEData(out)) {
				now := time.Now()
				ticket.elapsed = now.Sub(ticket.started)
				record.FirstOutputAt = &now
				g.firstContent.Observe(now.Sub(started).Seconds())
			}
			return nil
		})
		if responseMeta != nil {
			if err := capture(aid, "upstream_response_metadata", responseMeta); err != nil {
				e = errCaptureStream
			}
		}
		if e == nil && streamReader.N == 0 {
			e = errors.New("upstream stream exceeds 32 MiB limit")
		}
		if e == nil && !streamDone {
			e = errors.New("stream ended without terminal event")
		}
	} else {
		var b []byte
		// Journal the raw upstream in chunks before assembling the bounded compatibility response.
		var events []store.CaptureEvent
		if responseMeta != nil {
			b, e = io.ReadAll(io.LimitReader(resp.Body, maxBatchBytes+1))
			events = []store.CaptureEvent{{Stage: "upstream_response_metadata", Payload: responseMeta}, {Stage: "upstream_response", Payload: b}}
			if len(b) > maxBatchBytes {
				e = errors.New("provider exceeded declared response size")
			}
		} else {
			b, e = io.ReadAll(io.LimitReader(io.TeeReader(resp.Body, &captureWriter{capture: capture, aid: aid}), 32<<20+1))
		}
		if e == nil && len(b) > 32<<20 {
			e = errors.New("upstream response exceeds 32 MiB limit")
		}
		if e == nil {
			ticket.elapsed = time.Since(ticket.started)
			u = provider.ParseUsage(b, p.Type)
			if p.Type == "anthropic" {
				b, e = provider.ConvertResponse(b, request.Model)
			} else {
				var v map[string]json.RawMessage
				if json.Unmarshal(b, &v) != nil || v == nil {
					e = errors.New("invalid upstream JSON")
				} else {
					v["model"], _ = json.Marshal(request.Model)
					b, e = json.Marshal(v)
				}
			}
		}
		if events != nil {
			if e == nil {
				events = append(events, store.CaptureEvent{Stage: "client_response", Payload: b})
			}
			timer := measureStage("capture")
			journalCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			var err error
			if e == nil && g.Config.DeferredSettlement {
				// Record the outcome in the commit that keeps the answer. record changes only once that is
				// durable, so a failure is still reported to the caller as one.
				answered := record
				answered.Status = http.StatusOK
				complete(&answered, u, model, uncertainCost)
				answerRecorded = true
				if err = g.Store.RecordAnswer(journalCtx, answered, aid, upstreamStatus, events...); err == nil {
					record = answered
				}
			} else {
				err = g.Store.CaptureEvents(journalCtx, rid, aid, record.Encrypted, events...)
			}
			stop()
			timer.ObserveDuration()
			if err != nil {
				e = errCaptureStream
				localFailure = true
			}
		} else if e == nil {
			e = capture(aid, "client_response", b)
		}
		if e == nil {
			record.Status = 200
			w.Header().Set("Content-Type", "application/json")
			_, e = w.Write(b)
			localFailure = e != nil
			if e == nil && cacheable && attempts == 1 && ticket.key == primary && !forbidsCache(resp.Header) && resp.StatusCode == http.StatusOK {
				cacheBody = b
			}
		}
	}
	if e == nil {
		ticket.finish(healthy, 0)
	} else if !localFailure && !errors.Is(e, errCaptureStream) && r.Context().Err() == nil {
		ticket.finish(unhealthy, 0)
	}
	if e != nil {
		record.State = "incomplete"
		record.Error = "response_interrupted"
		record.UsageStatus = "unknown"
		if ctx.Err() == context.DeadlineExceeded && !localFailure && !errors.Is(e, errCaptureStream) {
			record.Error = "request_timeout"
			if record.Status == 0 {
				fail(504, record.Error, "Request timed out")
			}
		} else if errors.Is(e, errUpstreamIdle) {
			record.Error = "upstream_timeout"
			if record.Status == 0 {
				fail(504, record.Error, "Provider stopped sending data")
			}
		} else if errors.Is(e, errCaptureStream) {
			record.Error = "capture_unavailable"
			if record.Status == 0 {
				record.Status = http.StatusServiceUnavailable
				writeError(w, record.Status, record.Error, "Response logging is unavailable")
			}
		} else if record.Status == 0 {
			fail(502, "response_interrupted", "Provider response could not be completed")
		}
	} else {
		complete(&record, u, model, uncertainCost)
	}
}

type captureWriter struct {
	capture func(string, string, []byte) error
	aid     string
}

func (w *captureWriter) Write(b []byte) (int, error) {
	if e := w.capture(w.aid, "upstream_response", b); e != nil {
		return 0, e
	}
	return len(b), nil
}
