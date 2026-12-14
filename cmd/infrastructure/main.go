// infrastructure is an optional, read-only GPU monitoring process; it never runs in the inference path.
package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"ant-queen/internal/infrastructure"
)

func main() {
	path := flag.String("config", "configs/infrastructure.example.json", "operator-owned node configuration")
	listen := flag.String("listen", "127.0.0.1:4190", "private HTTP listener")
	flag.Parse()
	token := os.Getenv("QUEEN_INFRASTRUCTURE_TOKEN")
	if len(token) < 32 { log.Fatal("QUEEN_INFRASTRUCTURE_TOKEN must contain at least 32 characters") }
	config, err := infrastructure.LoadConfig(*path)
	if err != nil { log.Fatal(err) }
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	collector := infrastructure.New(config)
	go collector.Run(ctx)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /nodes", func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")), []byte(token)) != 1 ||
			!strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(collector.Snapshot())
	})
	server := &http.Server{
		Addr:*listen, Handler:mux, ReadHeaderTimeout:5*time.Second,
		WriteTimeout:10*time.Second, IdleTimeout:30*time.Second,
	}
	go func() {
		<-ctx.Done()
		done, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(done)
	}()
	log.Printf("read-only infrastructure collector listening on %s", *listen)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) { log.Fatal(err) }
}
