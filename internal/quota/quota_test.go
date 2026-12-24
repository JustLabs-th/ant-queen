package quota

import (
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestShortLeaseCannotExpireLongLease(t *testing.T) {
	server := miniredis.RunT(t)
	l := &Limiter{redis.NewClient(&redis.Options{Addr: server.Addr()})}
	defer l.Client.Close()
	ctx := t.Context()
	take := func(id string, ttl time.Duration) error {
		_, err := l.Acquire(ctx, "shared", id, 3, 2, ttl)
		return err
	}
	for _, id := range []string{"long", "long", "short"} {
		ttl := time.Minute
		if id == "short" {
			ttl = time.Second
		}
		if err := take(id, ttl); err != nil {
			t.Fatal(err)
		}
	}
	server.FastForward(2 * time.Second)
	if ttl := server.TTL("quota:{shared}:active"); ttl < 57*time.Second {
		t.Fatalf("active TTL %v", ttl)
	}
	server.SetTime(time.Now().Add(2 * time.Second))
	if err := take("third", time.Second); err != nil {
		t.Fatal(err)
	}
	if err := take("fourth", time.Second); !errors.Is(err, ErrLimit) {
		t.Fatalf("fourth request: %v", err)
	}
}
