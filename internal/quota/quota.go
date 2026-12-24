package quota

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

var ErrLimit = errors.New("rate or concurrency limit exceeded")

type Limiter struct{ Client *redis.Client }

func New(raw string) (*Limiter, error) {
	o, e := redis.ParseURL(raw)
	if e != nil {
		return nil, e
	}
	return &Limiter{redis.NewClient(o)}, nil
}

var acquire = redis.NewScript(`
local clock=redis.call('TIME')
local now=tonumber(clock[1])*1000+math.floor(tonumber(clock[2])/1000)
redis.call('ZREMRANGEBYSCORE',KEYS[2],'-inf',now)
local used=tonumber(redis.call('GET',KEYS[1]) or '0')
if redis.call('ZSCORE',KEYS[2],ARGV[1]) then return 1 end
if used>=tonumber(ARGV[2]) or redis.call('ZCARD',KEYS[2])>=tonumber(ARGV[3]) then return 0 end
local n=redis.call('INCR',KEYS[1])
if n==1 then redis.call('PEXPIRE',KEYS[1],60000) end
redis.call('ZADD',KEYS[2],now+tonumber(ARGV[4]),ARGV[1])
if redis.call('PTTL',KEYS[2]) < tonumber(ARGV[4]) then redis.call('PEXPIRE',KEYS[2],ARGV[4]) end
return 1
`)

var count = redis.NewScript(`
local n=redis.call('INCR',KEYS[1])
if n==1 then redis.call('PEXPIRE',KEYS[1],60000) end
return n
`)

// Allow counts one request against key and says whether it is within perMinute. The minute starts at the key's
// first request, so a burst across its end can see up to twice perMinute; that bounds abuse, not fair use.
func (l *Limiter) Allow(ctx context.Context, key string, perMinute int) (bool, error) {
	n, e := count.Run(ctx, l.Client, []string{"limit:{" + key + "}"}).Int()
	if e != nil {
		return false, e
	}
	return n <= perMinute, nil
}

func (l *Limiter) Acquire(ctx context.Context, key, id string, rpm, concurrency int, ttl time.Duration) (func(), error) {
	keys := []string{"quota:{" + key + "}:rpm", "quota:{" + key + "}:active"}
	v, e := acquire.Run(ctx, l.Client, keys, id, rpm, concurrency, ttl.Milliseconds()).Int()
	if e != nil {
		return nil, e
	}
	if v != 1 {
		return nil, ErrLimit
	}
	return func() {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = l.Client.ZRem(c, keys[1], id).Err()
	}, nil
}
