// Package runstate stores agent run state in Redis: the loop guard's call
// hashes and failed attempts (design-agent-workbench, component 5).
package runstate

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/holmes89/grey-seal/lib/greyseal/agent/guard"
)

var _ guard.Store = (*Redis)(nil)

// Redis keeps each run's state under two keys, both carrying the TTL:
//
//	greyseal:run:<uuid>:calls     hash of call hash -> count
//	greyseal:run:<uuid>:attempts  failed-attempt counter
type Redis struct {
	client *redis.Client
	ttl    time.Duration
}

// NewRedis returns a Redis store whose keys expire ttl after the run's last
// write (guard.DefaultTTL when ttl <= 0).
func NewRedis(client *redis.Client, ttl time.Duration) *Redis {
	if ttl <= 0 {
		ttl = guard.DefaultTTL
	}
	return &Redis{client: client, ttl: ttl}
}

// NewStore returns the Redis store when client is set, and an in-memory
// store when it is nil (REDIS_URL unset).
func NewStore(client *redis.Client, ttl time.Duration) guard.Store {
	if client == nil {
		return guard.NewMemoryStore(ttl)
	}
	return NewRedis(client, ttl)
}

// CallsKey and AttemptsKey are the run's Redis keys.
func CallsKey(runID string) string    { return "greyseal:run:" + runID + ":calls" }
func AttemptsKey(runID string) string { return "greyseal:run:" + runID + ":attempts" }

func (r *Redis) AddCall(ctx context.Context, runID, hash string) (int, error) {
	var n *redis.IntCmd
	_, err := r.client.TxPipelined(ctx, func(p redis.Pipeliner) error {
		n = p.HIncrBy(ctx, CallsKey(runID), hash, 1)
		p.Expire(ctx, CallsKey(runID), r.ttl)
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("runstate: record call: %w", err)
	}
	return int(n.Val()), nil
}

func (r *Redis) AddFailure(ctx context.Context, runID string) (int, error) {
	var n *redis.IntCmd
	_, err := r.client.TxPipelined(ctx, func(p redis.Pipeliner) error {
		n = p.Incr(ctx, AttemptsKey(runID))
		p.Expire(ctx, AttemptsKey(runID), r.ttl)
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("runstate: record failure: %w", err)
	}
	return int(n.Val()), nil
}

func (r *Redis) Clear(ctx context.Context, runID string) error {
	if err := r.client.Del(ctx, CallsKey(runID), AttemptsKey(runID)).Err(); err != nil {
		return fmt.Errorf("runstate: clear: %w", err)
	}
	return nil
}
