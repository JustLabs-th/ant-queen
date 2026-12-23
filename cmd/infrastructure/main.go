// infrastructure is Queen's optional GPU monitoring and model replica controller.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"ant-queen/internal/infrastructure"
)

func main() {
	path := flag.String("config", "configs/infrastructure.example.json", "operator-owned node configuration")
	listen := flag.String("listen", "127.0.0.1:4190", "private HTTP listener")
	check := flag.Bool("check", false, "validate the configuration, contact nothing and exit")
	flag.Parse()
	if *check {
		if _, err := infrastructure.LoadConfig(*path); err != nil {
			log.Fatal(err)
		}
		log.Printf("%s is valid", *path)
		return
	}
	token := os.Getenv("QUEEN_INFRASTRUCTURE_TOKEN")
	if len(token) < 32 {
		log.Fatal("QUEEN_INFRASTRUCTURE_TOKEN must contain at least 32 characters")
	}
	config, err := infrastructure.LoadConfig(*path)
	if err != nil {
		log.Fatal(err)
	}
	routingToken := os.Getenv("QUEEN_INFRASTRUCTURE_ROUTING_TOKEN")
	if len(config.Replicas)+len(config.DeploymentProfiles) > 0 && (len(routingToken) < 32 || routingToken == token) {
		log.Fatal("replicas require a distinct QUEEN_INFRASTRUCTURE_ROUTING_TOKEN of at least 32 characters")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	collector := infrastructure.New(config)
	registry, err := infrastructure.NewNodeRegistry(config)
	if err != nil { log.Fatal(err) }
	collector.Registry = registry
	fleet, err := infrastructure.NewFleet(ctx, config)
	if err != nil {
		log.Fatal(err)
	}
	fleet.ReadMachinesFrom(collector)
	analytics, err := infrastructure.NewAnalytics(config, registry)
	if err != nil { log.Fatal(err) }
	go analytics.Run(ctx, collector, fleet)
	go collector.Run(ctx)
	go fleet.Run(ctx)
	go fleet.RunRoutingTelemetry(ctx,collector)
	server := &http.Server{
		Addr: *listen, Handler: infrastructure.Handler(collector, fleet, token, routingToken, analytics),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second,
		// SSE generation may last minutes. Route has its own request deadline.
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		drain, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		_ = server.Shutdown(drain)
	}()
	log.Printf("infrastructure controller listening on %s", *listen)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-done
}
