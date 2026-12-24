package httptransport

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"ant-queen/internal/capture"
	"ant-queen/internal/config"
	"ant-queen/internal/gateway"
	"ant-queen/internal/identity"
	"ant-queen/internal/infrastructure"
	"ant-queen/internal/jobs"
	"ant-queen/internal/link"
	"ant-queen/internal/mailer"
	"ant-queen/internal/quota"
	"ant-queen/internal/store"
)

// Router serves queen, and returns the runner of worker jobs (nil without a database or sign-in), which the gateway
// gives to its scheduler (docs/worker-jobs.md).
func Router(c config.Config, s *store.Store, q *quota.Limiter, auth *identity.Auth, archive capture.Archive) (http.Handler, *jobs.Runner) {
	r := chi.NewRouter()
	var runner *jobs.Runner
	reg := prometheus.NewRegistry()
	reg.MustRegister(prometheus.NewGoCollector(), prometheus.NewProcessCollector(prometheus.ProcessCollectorOpts{}))
	g := gateway.New(c, s, q, reg)
	if controller, e := infrastructure.Origin(os.Getenv("QUEEN_INFRASTRUCTURE_URL")); e == nil {
		g.PoolController = controller
	}
	if c.Auth.Mode == "oidc" && auth != nil {
		g.Tokens = auth // /v1 also accepts IdP access tokens, limited by group policies
	}
	// The worker link (docs/worker-link.md). It needs the database, so tests that pass none get no link.
	var lk *link.Handler
	if s != nil {
		var people link.People
		if c.Auth.Mode == "oidc" && auth != nil {
			people = auth
		}
		lk = link.New(s, people)
		lk.TrustForwarded = c.TrustForwarded
		if g.Tokens != nil {
			g.Sessions = sessionKeys{lk, auth} // a worker session's calls run as the person who opened it
		}
	}
	a := Admin{s, c, archive, g.Mail, lk, auth}
	r.Use(middleware.Recoverer)
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			id := store.ID()
			req.Header.Set("X-Request-ID", id)
			w.Header().Set("X-Request-ID", id)
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Referrer-Policy", "same-origin")
			started := time.Now()
			next.ServeHTTP(w, req)
			slog.Info("http request", "request_id", w.Header().Get("X-Request-ID"), "method", req.Method, "route", chi.RouteContext(req.Context()).RoutePattern(), "duration_ms", time.Since(started).Milliseconds())
		})
	})
	r.Use(hostGuard(c)) // admin surface only, and only without SSO: see hostguard.go
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) { respond(w, map[string]string{"status": "ok"}) })
	r.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		// Bounded, so a probe gets its answer before its own timeout even when a dependency hangs.
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if s.DB.Ping(ctx) != nil || q.Client.Ping(ctx).Err() != nil || archive.Ready(ctx) != nil {
			http.Error(w, "not ready", 503)
			return
		}
		respond(w, map[string]string{"status": "ready"})
	})
	r.Get("/", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/admin", http.StatusSeeOther) })
	// Public discovery for desktop/CLI tools: where to sign in and where the API lives.
	discovery := func(w http.ResponseWriter, r *http.Request) {
		if c.Auth.Mode != "oidc" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=300")
		eff := c.Auth
		if auth != nil {
			eff = auth.Effective(r.Context())
		}
		base := strings.TrimRight(c.PublicURL, "/")
		respond(w, map[string]string{"issuer": eff.Issuer, "client_id": eff.DeviceClientID, "api_base": base + "/v1", "audience": eff.ServiceAudience,
			// Tools that know these sign in through queen; older ones use the issuer directly.
			"device_authorization_endpoint": base + "/auth/device", "token_endpoint": base + "/auth/token", "revocation_endpoint": base + "/auth/revoke"})
	}
	r.Get("/.well-known/ant-queen", discovery)
	// The same document under /v1, for deployments whose proxies forward only /v1/* to the gateway.
	r.Get("/v1/discovery", discovery)
	// Endpoints that work before anyone is authenticated get a per-address limit. Back-channel logout is left
	// out: it comes from the identity provider, which may send many at once.
	limited := r.With(signInLimit(q, c.SignInPerMinute, c.TrustForwarded))
	limited.Get("/auth/login", auth.Login)
	limited.Get("/auth/callback", auth.Callback)
	r.Post("/auth/backchannel-logout", auth.BackchannelLogout)
	// Signing in a tool (ant-drones, ant-worker) through queen: see docs/login-broker.md.
	limited.Post("/auth/device", auth.DeviceStart)
	limited.Get("/auth/device/verify", auth.DeviceVerify)
	limited.Post("/auth/device/decision", auth.DeviceDecision)
	limited.Post("/auth/token", auth.Token)
	limited.Post("/auth/revoke", auth.Revoke)
	r.With(auth.Middleware, auth.CSRF).Post("/auth/logout", auth.Logout)
	// Workers enrol and dial in, ant-drones drives them. Each authenticates inside its own handler, so none
	// of these sits behind the browser session middleware.
	if lk != nil {
		limited.Post("/v1/link/enroll", lk.Enroll)
		r.Get("/v1/link/worker", lk.Worker)
		r.Get("/v1/link/control", lk.Control)
		r.Get("/v1/link/workers", lk.Drivable)
		if auth != nil {
			runner = &jobs.Runner{Store: s, Auth: auth, Link: lk, Mail: mailWith(g.Mail)}
			api := jobsAPI{store: s, auth: auth, runner: runner}
			r.Get("/v1/jobs", api.List)
			r.Post("/v1/jobs", api.Create)
			r.Put("/v1/jobs/{id}", api.Update)
			r.Delete("/v1/jobs/{id}", api.Delete)
			r.Post("/v1/jobs/{id}/pause", api.Pause)
			r.Post("/v1/jobs/{id}/resume", api.Resume)
			r.Get("/v1/jobs/{id}/runs", api.Runs)
			r.Post("/v1/jobs/{id}/run", api.RunNow)
			r.Post("/v1/jobs/{id}/webhook-secret", api.WebhookSecret)
			// Other systems call this; the rate limit holds back someone guessing at signatures.
			limited.Post("/v1/jobs/{id}/hook", api.Hook)
		}
	}
	r.Get("/v1/models", g.Models)
	r.Get("/v1/client-config", g.ClientConfig)
	r.HandleFunc("/v1/mcp", g.MCP)
	r.Get("/v1/connectors", g.Connections)
	r.Delete("/v1/connectors/{name}/connection", g.Disconnect)
	// Browser steps of connecting a person's account to a per_user connector (no session needed:
	// the connect link is sealed and names the person; see gateway/connector_oauth.go).
	r.Get("/connectors/connect", g.ConnectorConnect)
	r.Get("/connectors/oauth/callback", g.ConnectorCallback)
	r.Post("/v1/chat/completions", g.Chat)
	r.Post("/v1/responses", g.Responses)
	r.With(auth.Middleware, identity.Admin).Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	r.Route("/admin/api", func(r chi.Router) {
		r.Use(auth.Middleware, identity.Console, auth.CSRF)
		r.Get("/me", func(w http.ResponseWriter, r *http.Request) { respond(w, identity.From(r.Context())) })
		r.Get("/overview", a.Overview)
		r.Get("/analytics", a.Analytics)
		r.Get("/models", func(w http.ResponseWriter, r *http.Request) { a.Models(w, r, g) })
		r.Get("/connectors", a.Connectors)
		r.Get("/builtin-connectors", a.BuiltinConnectors)
		r.Get("/requests", a.Requests)
		r.Get("/requests/{id}", a.Request)
		r.Get("/requests/{id}/payload", a.Payload)
		r.Group(func(r chi.Router) {
			r.Use(identity.Admin)
			r.Get("/impact", a.ChangeImpact)
			r.Get("/setup-status", a.SetupStatus)
			r.Patch("/models/{name}/pricing", a.ModelPricing)
			r.Get("/keys", a.Keys)
			r.Post("/keys", a.CreateKey)
			r.Delete("/keys/{id}", a.RevokeKey)
			r.Post("/keys/{id}/rotate", a.RotateKey)
			r.Post("/keys/{id}/remove", a.RemoveKey)
			r.Put("/models/{name}", a.PutModel)
			r.Delete("/models/{name}", a.DeleteModel)
			r.Get("/policies", a.Policies)
			r.Post("/policies/preview", a.PreviewPolicy)
			r.Put("/policies", a.PutPolicy)
			r.Delete("/policies", a.DeletePolicy)
			r.Get("/audit", a.Audit)
			r.Get("/users", a.Users)
			r.Get("/settings", a.Settings)
			r.Get("/me/claims", a.MyClaims)
			r.Get("/roles", a.Roles)
			r.Post("/role-preview", a.PreviewRoles)
			r.Get("/users/{id}/roles", a.PersonRoles)
			r.Get("/email", a.Email)
			r.Get("/workers", a.Workers)
			r.Get("/infrastructure/nodes", infrastructureHandler())
			r.Get("/infrastructure/node-registry", infrastructureNodeRegistry)
			r.Get("/infrastructure/capabilities", a.infrastructureCapabilities)
			r.Get("/infrastructure/nodes/{id}/capabilities", a.infrastructureNodeCapabilities)
			r.Get("/infrastructure/topology", infrastructureTopology)
			r.Get("/infrastructure/replicas", infrastructureReplicas())
			r.Get("/infrastructure/activation", infrastructureActivation)
			r.Get("/infrastructure/rollouts", infrastructureRollouts)
			r.Get("/infrastructure/autoscaling", infrastructureScaling)
			r.Get("/infrastructure/warm-standby", infrastructureWarmStandby)
 r.Get("/infrastructure/scheduling", infrastructureScheduling)
			r.Get("/infrastructure/routing", infrastructureRouting)
			r.Get("/infrastructure/readiness", a.infrastructureReadiness)
			r.Get("/infrastructure/model-inventory", a.infrastructureModelInventory)
			r.Get("/infrastructure/placement-options", a.infrastructurePlacementOptions)
			r.Post("/infrastructure/placement-plan", a.infrastructurePlacementPlan)
			r.Post("/infrastructure/deployment-wizard/preview", a.infrastructureDeploymentWizardPreview)
			r.Get("/infrastructure/configuration", infrastructureConfiguration)
			r.Get("/infrastructure/configuration/versions/{revision}", infrastructureConfigurationVersion)
			r.Get("/infrastructure/routing/{pool}/preview", infrastructureRoutingPreview)
			r.Get("/infrastructure/deployment-profiles", infrastructureDeployments)
			r.Get("/infrastructure/engines", infrastructureEngines())
			r.Get("/infrastructure/engine-providers", a.engineManagement)
			r.Get("/infrastructure/analytics", infrastructureAnalytics)
			r.Get("/infrastructure/operations", infrastructureOperations)
			r.Get("/infrastructure/operations/{id}", infrastructureServiceOperation)
			r.Get("/infrastructure/maintenance", infrastructureMaintenance)
			r.Get("/infrastructure/capacity-benchmarks", infrastructureCapacity)
			r.Get("/infrastructure/history/{kind}/{id}", infrastructureHistory)
			r.Get("/worker-access", a.WorkerAccess)
			r.Delete("/worker-access/{id}", a.rechecking(a.RevokeWorkerAccess))
			r.Put("/workers/{id}/instructions", a.rechecking(a.PutWorkerInstructions))
			r.Get("/jobs", a.Jobs)
			r.Post("/jobs/{id}/pause", a.PauseJob)
			r.Delete("/jobs/{id}", a.DeleteJob)
			r.Group(func(r chi.Router) {
				r.Use(identity.Owner)
				r.Post("/infrastructure/nodes/{id}/{action}", a.infrastructureNodeAction)
				r.Post("/infrastructure/node-registry/test", a.infrastructureNodeRegistryWrite)
				r.Put("/infrastructure/node-registry/{id}", a.infrastructureNodeRegistryWrite)
				r.Delete("/infrastructure/node-registry/{id}", a.infrastructureNodeRegistryWrite)
				r.Post("/infrastructure/replicas/{id}/{action}", a.infrastructureAction)
				r.Post("/infrastructure/activation/{id}/{action}", a.infrastructureActivationAction)
				r.Post("/infrastructure/operations/{id}/{action}", a.infrastructureServiceOperationSettle)
				r.Post("/infrastructure/rollouts/{id}/{action}", a.infrastructureRolloutAction)
				r.Post("/infrastructure/autoscaling/{pool}/{action}", a.infrastructureScalingAction)
 r.Put("/infrastructure/scheduling/{pool}", a.infrastructureSchedulingUpdate)
 r.Post("/infrastructure/scheduling/{pool}/qualification", a.infrastructureQualificationStart)
				r.Put("/infrastructure/routing/{pool}", a.infrastructureRoutingUpdate)
				r.Post("/infrastructure/configuration/preview", infrastructureConfigurationPreview)
				r.Put("/infrastructure/configuration", a.infrastructureConfigurationApply)
				r.Post("/infrastructure/configuration/rollback", a.infrastructureConfigurationRollback)
				r.Put("/infrastructure/deployment-profiles/{id}", a.infrastructureDeploymentWrite)
				r.Post("/infrastructure/deployment-wizard/register", a.infrastructureDeploymentWizardRegister)
				r.Delete("/infrastructure/deployment-profiles/{id}", a.infrastructureDeploymentWrite)
				r.Put("/infrastructure/pool-providers/{name}", a.infrastructurePoolProvider)
				r.Post("/infrastructure/pool-model-aliases", a.infrastructurePoolModelAlias)
				r.Post("/infrastructure/benchmarks/{id}", a.infrastructureBenchmark)
				r.Post("/infrastructure/incidents/{id}/acknowledge", a.infrastructureIncidentAcknowledge)
				r.Post("/infrastructure/maintenance", a.infrastructureMaintenanceCreate)
				r.Post("/infrastructure/maintenance/{id}/steps/{replica}/{action}", a.infrastructureMaintenanceStep)
				r.Post("/infrastructure/maintenance/{id}/cancel", a.infrastructureMaintenanceCancel)
				r.Post("/infrastructure/capacity-benchmarks/{id}", a.infrastructureCapacityBenchmark)
				r.Post("/infrastructure/engine-providers/test", a.engineOnboard)
				r.Put("/infrastructure/engine-providers/{name}", a.engineOnboard)
				r.Post("/infrastructure/engine-providers/{name}/discover", a.engineDiscover)
				r.Post("/infrastructure/engine-providers/{name}/aliases", a.engineImportAlias)
				r.Get("/settings/drones-policy-preview", a.DronesPolicyPreview)
				r.Put("/settings/drones-policy-draft", a.PutDronesPolicyDraft)
				r.Post("/settings/drones-policy-draft/review", a.ConfirmDronesPolicyDraft)
				r.Post("/settings/drones-policy-release", a.rechecking(a.PublishDronesPolicy))
				r.Get("/settings/codex-requirements", a.CodexRequirements)
				r.Get("/settings/queen-file", a.QueenFile)
				r.Put("/settings", a.rechecking(a.PutSettings))
				r.Put("/tool-sets/{name}", a.rechecking(a.PutToolSet))
				r.Delete("/tool-sets/{name}", a.rechecking(a.DeleteToolSet))
				r.Put("/roles/{name}", a.rechecking(a.PutRole))
				r.Delete("/roles/{name}", a.rechecking(a.DeleteRole))
				r.Put("/role-groups", a.rechecking(a.PutRoleGroup))
				r.Put("/role-default", a.rechecking(a.PutRoleDefault))
				r.Put("/users/{id}/roles", a.rechecking(a.PutPersonRoles))
				r.Put("/settings/sso", a.PutSSO)
				r.Delete("/settings/sso", a.DeleteSSO)
				r.Post("/settings/sso/test", a.TestSSO)
				r.Put("/email", a.PutEmail)
				r.Delete("/email", a.DeleteEmail)
				r.Post("/email/test", a.TestEmail)
				r.Post("/providers/discover", a.discoverProvider(g.Client))
				r.Put("/providers/{name}", a.PutProvider)
				r.Delete("/providers/{name}", a.DeleteProvider)
				r.Put("/connectors/{name}", a.PutConnector)
				r.Delete("/connectors/{name}", a.DeleteConnector)
				r.Patch("/users/{id}", a.UpdateUser)
				r.Post("/users/{id}/sign-out", a.SignOutUser)
				r.Post("/workers/enrollments", a.CreateEnrollment)
				r.Post("/workers/{id}/revoke", a.RevokeWorker)
				r.Post("/worker-access", a.rechecking(a.GrantWorkerAccess))
			})
		})
	})
	if c.WebURL != "" {
		target, _ := url.Parse(c.WebURL)
		proxy := httputil.NewSingleHostReverseProxy(target)
		proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, e error) {
			http.Error(w, "Admin UI unavailable; start the web service", 503)
		}
		r.Handle("/admin", proxy)
		r.Handle("/admin/*", proxy)
	}
	return otelhttp.NewHandler(r, "gateway.http"), runner
}

// mailWith sends a job's e-mail through the mail settings in force (Settings -> Email, or the configuration file).
func mailWith(source *gateway.MailSource) func(ctx context.Context, to, subject, body string) error {
	return func(ctx context.Context, to, subject, body string) error {
		state := source.Current(ctx)
		if state.Mailer == nil {
			return errors.New("e-mail is off on this queen")
		}
		_, err := state.Mailer.Send(ctx, mailer.Message{To: []string{to}, Subject: subject, Body: body})
		return err
	}
}
