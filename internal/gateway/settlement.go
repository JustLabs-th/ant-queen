package gateway

import (
	"context"
	"errors"

	"ant-queen/internal/config"
	"ant-queen/internal/provider"
	"ant-queen/internal/store"
)

// complete marks an answered request and, when the provider reported its usage, what it cost. uncertainCost is
// what earlier attempts may have used.
func complete(record *store.Request, u provider.Usage, model config.Model, uncertainCost int64) {
	record.State = "completed"
	if !u.Known {
		return
	}
	record.Input = u.Input
	record.Output = u.Output
	record.Cost = Cost(model, u.Input, u.Output) + uncertainCost
	record.UsageStatus = "reported"
	if uncertainCost > 0 {
		record.UsageStatus = "partially_estimated"
	}
}

// finishUndelivered closes a request whose answer was to be recorded but did not reach the client. The recording
// may have been committed, even when it reported an error; then only how the request ended is corrected.
func (g *Gateway) finishUndelivered(ctx context.Context, record store.Request, aid string, status int) error {
	if err := g.Store.FinishWithAttempt(ctx, record, aid, status); err != nil {
		return err
	}
	return g.Store.SetClosedState(ctx, record, aid)
}

// settleAndRetry tries a refused reservation once more after settling the key. With deferred settlement a
// recorded request still holds its whole reservation, far above what it used, so a refusal may be out of date.
func (g *Gateway) settleAndRetry(ctx context.Context, key string, refused error, reserve func() error) error {
	if !g.Config.DeferredSettlement || !errors.Is(refused, store.ErrBudget) {
		return refused
	}
	if _, err := g.Store.SettlePending(ctx, key); err != nil {
		return err
	}
	return reserve()
}
