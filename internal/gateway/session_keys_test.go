package gateway

import (
	"context"
	"errors"
	"testing"

	"ant-queen/internal/store"
)

type fakeSessions map[string]store.Key

func (f fakeSessions) KeyForSession(_ context.Context, token string) (store.Key, error) {
	if k, ok := f[token]; ok {
		return k, nil
	}
	return store.Key{}, store.ErrNotFound
}

func TestAWorkerSessionTokenRunsAsThePersonWhoOpenedTheSession(t *testing.T) {
	g := &Gateway{Sessions: fakeSessions{"ws_open": {ID: "sso_alice", Worker: "wk_build"}}}
	k, err := g.findKey(context.Background(), "ws_open")
	if err != nil || k.ID != "sso_alice" || k.Worker != "wk_build" {
		t.Fatalf("key = %+v, err = %v", k, err)
	}
	var r store.Request
	r.By(k)
	if r.KeyID == nil || *r.KeyID != "sso_alice" || r.Worker == nil || *r.Worker != "wk_build" {
		t.Fatalf("the request log names the person's key and the worker: %+v", r)
	}
	if _, err := g.findKey(context.Background(), "ws_closed"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a token whose session ended is refused: %v", err)
	}
	if _, err := (&Gateway{}).findKey(context.Background(), "ws_open"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("without the worker link no session token works: %v", err)
	}
}
