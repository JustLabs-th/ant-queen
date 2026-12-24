package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"ant-queen/internal/app"
	"ant-queen/internal/config"
	"ant-queen/internal/identity"
	"ant-queen/internal/jobs"
	"ant-queen/internal/store"
	"ant-queen/internal/telemetry"
	httptransport "ant-queen/internal/transport/http"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if e := run(); e != nil {
		slog.Error("gateway stopped", "error", e)
		os.Exit(1)
	}
}
func run() error {
	path := flag.String("config", "configs/local.yaml", "configuration file")
	flag.Parse()
	c, e := config.Load(*path)
	if e != nil {
		return e
	}
	shutdownTrace, e := telemetry.Start(context.Background())
	if e != nil {
		return e
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = shutdownTrace(ctx)
	}()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	startup, cancel := context.WithTimeout(ctx, 30*time.Second)
	rt, e := app.Open(startup, c)
	if e != nil {
		cancel()
		return e
	}
	defer rt.Close()
	if rt.Store != nil {
		interruptJobRuns(startup, rt.Store)
	}
	auth, e := identity.New(startup, c, rt.Store)
	cancel()
	if e != nil {
		return e
	}
	var draining atomic.Bool
	// Per-request deadlines belong to inference; a global WriteTimeout would cut off SSE.
	router, runner := httptransport.Router(c, rt.Store, rt.Quota, auth, rt.Archive)
	if runner != nil {
		go (&jobs.Scheduler{Store: rt.Store, Runner: runner}).Run(ctx)
	}
	server := &http.Server{Handler: httptransport.Draining(&draining)(router), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 64 << 10}
	listener, e := net.Listen("tcp", c.Listen)
	if e != nil {
		return e
	}
	slog.Info("gateway listening", "address", c.Listen, "auth_mode", c.Auth.Mode)
	if c.DeferredSettlement {
		slog.Info("experimental deferred settlement is on: spent budget follows each answer in the background")
	}
	if c.Auth.Mode == "disabled" && c.Auth.InsecureAllowRemote {
		slog.Warn("SSO is off and auth.insecure_allow_remote is set: anyone who reaches this port is an Owner and can read captured conversations; use this for a development container only")
	}
	drain := c.ShutdownTimeout
	if drain == 0 {
		drain = c.RequestTimeout + 10*time.Second
	}
	return serve(ctx, server, listener, &draining, drain)
}

// serve runs server on listener until stop is done, then drains: /readyz fails at once so load balancers stop
// sending, the listener closes, and requests already running, streams included, may finish within drain.
// Their contexts are cancelled only after that, so a deploy does not cut answers off mid-stream.
func serve(stop context.Context, server *http.Server, listener net.Listener, draining *atomic.Bool, drain time.Duration) error {
	base, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	server.BaseContext = func(net.Listener) context.Context { return base }
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case e := <-done:
		return e
	case <-stop.Done():
	}
	draining.Store(true)
	slog.Info("draining", "up_to", drain.String())
	shutdown, cancel := context.WithTimeout(context.Background(), drain)
	defer cancel()
	if e := server.Shutdown(shutdown); e != nil {
		// Cancel upstream work first. Keep the store open while handlers
		// finalize interrupted requests and release reservations.
		cancelRequests()
		cleanup, finish := context.WithTimeout(context.Background(), 5*time.Second)
		defer finish()
		if err := server.Shutdown(cleanup); err != nil {
			_ = server.Close()
		}
		return fmt.Errorf("requests still running after %s were cut off: %w", drain, e)
	}
	return nil
}

// interruptJobRuns closes the job runs a previous gateway left running: a restart ended every worker session, so
// none of them is still going.
func interruptJobRuns(ctx context.Context, s *store.Store) {
	n, e := s.InterruptJobRuns(ctx)
	switch {
	case e != nil:
		slog.Warn("job runs left running were not closed", "error", e)
	case n > 0:
		slog.Info("job runs interrupted by the restart", "runs", n)
	}
}
