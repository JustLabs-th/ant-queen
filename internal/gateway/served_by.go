package gateway

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"

	"ant-queen/internal/config"
	"ant-queen/internal/infrastructure"
)

// recordServedBy keeps which replica answered an attempt. Only a provider that is a managed pool of our own
// controller is believed. Losing this evidence never fails the caller's request.
func (g *Gateway) recordServedBy(ctx context.Context, attempt string, p config.Provider, h http.Header) {
	pool, ok := infrastructure.PoolRoute(g.PoolController, p.BaseURL)
	if !ok {
		return
	}
	served, ok := infrastructure.ReadServedBy(pool, h)
	if !ok {
		return
	}
	body, err := json.Marshal(served)
	if err == nil {
		err = g.Store.AttemptServedBy(ctx, attempt, body)
	}
	if err != nil {
		slog.Error("replica evidence was not recorded", "attempt_id", attempt, "error", err)
	}
}
