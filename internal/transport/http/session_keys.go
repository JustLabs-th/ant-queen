package httptransport

import (
	"context"

	"ant-queen/internal/identity"
	"ant-queen/internal/link"
	"ant-queen/internal/store"
)

// sessionKeys serves a worker session's model and connector calls as the person who opened the session: the link
// knows who that was and on which worker, identity knows what their roles and policy give (docs/worker-codex.md).
type sessionKeys struct {
	link *link.Handler
	auth *identity.Auth
}

func (s sessionKeys) KeyForSession(ctx context.Context, token string) (store.Key, error) {
	who, worker, ok := s.link.SessionPrincipal(token)
	if !ok {
		return store.Key{}, store.ErrNotFound
	}
	k, e := s.auth.KeyForPrincipal(ctx, who)
	k.Worker = worker
	return k, e
}
