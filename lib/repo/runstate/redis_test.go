package runstate_test

import (
	"testing"

	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"

	"github.com/holmes89/grey-seal/lib/greyseal/agent/guard"
	"github.com/holmes89/grey-seal/lib/repo/runstate"
)

func TestNewStoreFallsBackToMemory(t *testing.T) {
	assert.IsType(t, &guard.MemoryStore{}, runstate.NewStore(nil, 0))
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:0"})
	defer client.Close() //nolint:errcheck // test client, never connected
	assert.IsType(t, &runstate.Redis{}, runstate.NewStore(client, 0))
}

func TestKeys(t *testing.T) {
	assert.Equal(t, "greyseal:run:abc:calls", runstate.CallsKey("abc"))
	assert.Equal(t, "greyseal:run:abc:attempts", runstate.AttemptsKey("abc"))
}
