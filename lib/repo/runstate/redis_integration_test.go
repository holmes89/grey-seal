//go:build integration

package runstate_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/ory/dockertest/v3"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/holmes89/grey-seal/lib/greyseal/agent/guard"
	"github.com/holmes89/grey-seal/lib/repo/runstate"
)

var redisAddr string

func TestMain(m *testing.M) {
	pool, err := dockertest.NewPool("")
	if err != nil {
		fmt.Fprintln(os.Stderr, "dockertest:", err)
		os.Exit(1)
	}
	res, err := pool.Run("redis", "7-alpine", nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "start redis:", err)
		os.Exit(1)
	}
	redisAddr = res.GetHostPort("6379/tcp")
	if err := pool.Retry(func() error {
		c := redis.NewClient(&redis.Options{Addr: redisAddr})
		defer c.Close() //nolint:errcheck
		return c.Ping(context.Background()).Err()
	}); err != nil {
		_ = pool.Purge(res)
		fmt.Fprintln(os.Stderr, "redis not ready:", err)
		os.Exit(1)
	}
	code := m.Run()
	_ = pool.Purge(res)
	os.Exit(code)
}

func TestRedisStore(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: redisAddr})
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()
	store := runstate.NewRedis(client, time.Hour)

	n, err := store.AddCall(ctx, "run-1", "h1")
	require.NoError(t, err)
	require.Equal(t, 1, n)
	n, err = store.AddCall(ctx, "run-1", "h1")
	require.NoError(t, err)
	require.Equal(t, 2, n)
	n, err = store.AddCall(ctx, "run-2", "h1")
	require.NoError(t, err)
	require.Equal(t, 1, n)

	f, err := store.AddFailure(ctx, "run-1")
	require.NoError(t, err)
	require.Equal(t, 1, f)

	for _, key := range []string{runstate.CallsKey("run-1"), runstate.AttemptsKey("run-1")} {
		ttl, err := client.TTL(ctx, key).Result()
		require.NoError(t, err)
		require.Greater(t, ttl, 59*time.Minute, key)
	}

	require.NoError(t, store.Clear(ctx, "run-1"))
	exists, err := client.Exists(ctx, runstate.CallsKey("run-1"), runstate.AttemptsKey("run-1")).Result()
	require.NoError(t, err)
	require.Zero(t, exists)
}

func TestRedisStoreBehindGuard(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: redisAddr})
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()
	g := guard.New(runstate.NewRedis(client, time.Hour))
	in := json.RawMessage(`{"command":"go test ./...","workdir":"."}`)

	trip, err := g.Call(ctx, "run-g", "execute", in)
	require.NoError(t, err)
	require.Nil(t, trip)
	trip, err = g.Call(ctx, "run-g", "execute", in)
	require.NoError(t, err)
	require.NotNil(t, trip)
	require.Equal(t, "repeat", trip.Reason)
	require.NoError(t, g.Clear(ctx, "run-g"))
}

func TestRedisKeysExpire(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: redisAddr})
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()
	store := runstate.NewRedis(client, 1500*time.Millisecond)
	_, err := store.AddCall(ctx, "run-x", "h")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		n, err := client.Exists(ctx, runstate.CallsKey("run-x")).Result()
		return err == nil && n == 0
	}, 5*time.Second, 100*time.Millisecond)
}
