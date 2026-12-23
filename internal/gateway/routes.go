package gateway

import (
	"context"
	"slices"

	"ant-queen/internal/config"
	"ant-queen/internal/provider"
	"ant-queen/internal/store"
)

type route struct {
	model    config.Model
	provider config.Provider
	body     []byte
	unit     int64
}

// Explicit routes replace same-provider retries. Never traverse a backup's own list.
func (g *Gateway) planRoutes(ctx context.Context, req provider.Request, key store.Key, primary route) []route {
	return planRoutes(ctx, req, key, primary, g.Config.MaxRetries, g.Store.Model, g.lookupProvider)
}

func planRoutes(ctx context.Context, req provider.Request, key store.Key, primary route, retries int,
	lookup func(context.Context, string) (config.Model, error), connect func(context.Context, string) (config.Provider, error)) []route {
	routes := []route{primary}
	if len(primary.model.Fallbacks) == 0 {
		for range retries {
			routes = append(routes, primary)
		}
		return routes
	}
	for _, f := range primary.model.Fallbacks {
		if !slices.Contains(key.Models, f.Alias) {
			continue
		}
		m, err := lookup(ctx, f.Alias)
		if err != nil || m.Provider != f.Provider || req.MaxTokens > m.MaxOutputTokens || provider.EstimateInputTokens(req) > m.MaxInputTokens {
			continue
		}
		if m.Images != nil && !*m.Images && provider.HasImages(req) {
			continue
		}
		unit := Cost(m, m.MaxInputTokens, req.MaxTokens)
		if key.Budget > 0 && !m.PricingReady() {
			continue
		}
		p, err := connect(ctx, m.Provider)
		if err != nil || p.APIKey == "" {
			continue
		}
		body, err := provider.Build(req, m, p)
		if err != nil {
			continue
		}
		routes = append(routes, route{m, p, body, unit})
	}
	return routes
}
