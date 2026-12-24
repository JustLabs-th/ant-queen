package gateway

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"ant-queen/internal/config"
	"ant-queen/internal/store"
	"github.com/redis/go-redis/v9"
)

//go:embed routing.lua
var routingLua string
var routingScript = redis.NewScript(routingLua)

type sharedRouting struct {
	client *redis.Client
	prefix string
	ttl    int64
}

func newSharedRouting(c config.Config, client *redis.Client) *sharedRouting {
	return &sharedRouting{client: client, prefix: fmt.Sprintf("routing:{%x}:", sha256.Sum256([]byte(c.RoutingGroup))), ttl: (c.RequestTimeout + 30*time.Second).Milliseconds()}
}

func (s *sharedRouting) keys(d deployment, id string) []string {
	data, _ := json.Marshal([4]string{d.provider, d.endpoint, d.kind, d.model})
	return []string{s.prefix + fmt.Sprintf("health:%x", sha256.Sum256(data)), s.prefix + "slots:" + d.provider, s.prefix + "retry", s.prefix + "lease:" + id}
}

const (
	admitted int64 = iota
	pausedRoute
	atCapacity
	outOfRetries
)

// Check before budget reservation. The script checks again at dispatch.
func (g *Gateway) available(ctx context.Context, routes []route) ([]route, time.Duration, bool, error) {
	if g.shared == nil {
		r, w, b := g.breaker.filter(routes)
		return r, w, b, nil
	}
	available := routes[:0]
	var wait time.Duration
	busy := false
	for _, r := range routes {
		d := deploymentOf(r.model, r.provider)
		v, err := routingScript.Run(ctx, g.shared.client, g.shared.keys(d, ""), "check", g.Config.ProviderInflight[d.provider]).Int64Slice()
		if err != nil {
			return nil, 0, false, err
		}
		switch v[0] {
		case admitted:
			available = append(available, r)
		case atCapacity:
			busy = true
			g.breaker.events.WithLabelValues("capacity_skipped").Inc()
		case pausedRoute:
			t := time.Duration(v[1]) * time.Millisecond
			if wait == 0 || t < wait {
				wait = t
			}
			g.breaker.events.WithLabelValues("skipped").Inc()
		}
	}
	return available, wait, busy, nil
}

func (g *Gateway) claim(ctx context.Context, p *permit, retry bool) (int64, time.Duration, error) {
	if g.shared == nil {
		if retry && !g.retries.take(time.Now()) {
			return outOfRetries, 0, nil
		}
		return admitted, 0, nil
	}
	rate := 0
	if retry {
		rate = int(g.retries.capacity)
	}
	id := store.ID()
	keys := g.shared.keys(p.key, id)
	v, err := routingScript.Run(ctx, g.shared.client, keys, "claim", g.Config.ProviderInflight[p.key.provider], id, g.shared.ttl, rate).Int64Slice()
	if err != nil {
		return 0, 0, err
	}
	if v[0] == outOfRetries {
		g.retries.events.WithLabelValues("denied").Inc()
	}
	if v[0] != admitted {
		return v[0], time.Duration(v[1]) * time.Millisecond, nil
	}
	if retry {
		g.retries.events.WithLabelValues("allowed").Inc()
	}
	if v[1] == 1 {
		g.breaker.events.WithLabelValues("probe").Inc()
	}
	p.releaseShared = func(result outcome, delay time.Duration) {
		finish, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		event, err := routingScript.Run(finish, g.shared.client, keys, "finish", 0, id, [...]string{"ignored", "healthy", "unhealthy"}[result], delay.Milliseconds(), failureLimit, pauseDuration.Milliseconds()).Text()
		if err != nil {
			g.breaker.events.WithLabelValues("release_error").Inc()
			slog.Warn("shared route release failed; lease will expire")
		} else if event == "opened" || event == "recovered" {
			g.breaker.events.WithLabelValues(event).Inc()
		}
	}
	return admitted, 0, nil
}

func (g *Gateway) CatalogHealth(ctx context.Context, models map[string]config.Model, providers map[string]config.Provider) (map[string]RouteHealth, error) {
	if g.shared == nil {
		return g.RouteHealth(models, providers), nil
	}
	s := g.shared
	pipe := s.client.Pipeline()
	clock := pipe.Time(ctx)
	reads := map[string]*redis.SliceCmd{}
	for name, m := range models {
		key := s.keys(deploymentOf(m, providers[m.Provider]), "")[0]
		reads[name] = pipe.HMGet(ctx, key, "resume", "probe_end")
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, err
	}
	out := map[string]RouteHealth{}
	for name, cmd := range reads {
		values := cmd.Val()
		if values[0] == nil {
			continue
		}
		var resume, probe int64
		fmt.Sscan(fmt.Sprint(values[0]), &resume)
		fmt.Sscan(fmt.Sprint(values[1]), &probe)
		state := "paused"
		if probe > clock.Val().UnixMilli() {
			state = "probing"
		} else if resume <= clock.Val().UnixMilli() {
			state = "awaiting_probe"
		}
		out[name] = RouteHealth{state, time.UnixMilli(resume)}
	}
	return out, nil
}
