package app

import (
	"context"
	"errors"
	"fmt"

	"ant-queen/db"
	"ant-queen/internal/capture"
	"ant-queen/internal/config"
	"ant-queen/internal/quota"
	"ant-queen/internal/store"
)

// The store asks for a Sealer; the gateway's cipher is what it is given.
var _ store.Sealer = (*capture.Cipher)(nil)

type Runtime struct {
	Store   *store.Store
	Quota   *quota.Limiter
	Archive capture.Archive
}

func Open(ctx context.Context, c config.Config) (*Runtime, error) {
	// A gateway or worker built ahead of the migrate job would read and write a schema it does not match.
	behind, e := db.Pending(ctx, c.DatabaseURL)
	if e != nil {
		return nil, fmt.Errorf("checking the database schema: %w", e)
	}
	if behind {
		return nil, errors.New("the database schema is behind this build: run the migrate command (cmd/migrate) first")
	}
	cipher, e := capture.NewCipher(c.EncryptionKey)
	if e != nil {
		return nil, e
	}
	s, e := store.New(ctx, c.DatabaseURL, cipher)
	if e != nil {
		return nil, e
	}
	q, e := quota.New(c.RedisURL)
	if e != nil {
		s.DB.Close()
		return nil, e
	}
	r := &Runtime{Store: s, Quota: q}
	if e = q.Client.Ping(ctx).Err(); e != nil {
		r.Close()
		return nil, e
	}
	archive, e := capture.NewArchive(c.Capture)
	if e != nil {
		r.Close()
		return nil, e
	}
	r.Archive = archive
	if e = s.SeedModels(ctx, c.Models); e != nil {
		r.Close()
		return nil, e
	}
	return r, nil
}
func (r *Runtime) Close() {
	r.Store.WaitForSettling()
	r.Quota.Client.Close()
	r.Store.DB.Close()
}
