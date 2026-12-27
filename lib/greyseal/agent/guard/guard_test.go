package guard_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"

	"github.com/holmes89/grey-seal/lib/greyseal/agent/guard"
)

type GuardSuite struct {
	suite.Suite
	ctx context.Context
}

func TestGuardSuite(t *testing.T) {
	suite.Run(t, &GuardSuite{ctx: context.Background()})
}

func (s *GuardSuite) hash(kind, input string) string {
	h, err := guard.Hash(kind, json.RawMessage(input))
	s.Require().NoError(err)
	return h
}

func (s *GuardSuite) TestHashIgnoresKeyOrderAndWhitespace() {
	a := s.hash("execute", `{"command":"go test ./...","workdir":"."}`)
	b := s.hash("execute", "{ \"workdir\": \".\",\n  \"command\": \"go test ./...\" }")
	s.Equal(a, b)
	s.Len(a, 64)
}

func (s *GuardSuite) TestHashSeparatesKindAndInput() {
	in := `{"path":"math.go","content":"package math"}`
	s.NotEqual(s.hash("edit", in), s.hash("read", in))
	s.NotEqual(s.hash("edit", in), s.hash("edit", `{"path":"math.go","content":"package mathx"}`))
	// Nested objects normalize too; numbers keep their text.
	s.Equal(s.hash("x", `{"a":{"c":1,"b":2.50}}`), s.hash("x", `{"a":{"b":2.50,"c":1}}`))
	s.NotEqual(s.hash("x", `{"n":2.5}`), s.hash("x", `{"n":2.50}`))
}

func (s *GuardSuite) TestEmptyInput() {
	s.Equal(s.hash("edit", ``), s.hash("edit", `{}`))
	s.True(guard.IsEmptyInput(nil))
	s.True(guard.IsEmptyInput(json.RawMessage(` {} `)))
	s.True(guard.IsEmptyInput(json.RawMessage(`null`)))
	s.False(guard.IsEmptyInput(json.RawMessage(`{"cwd":"/work/checkout"}`)))
	_, err := guard.Hash("edit", json.RawMessage(`{not json`))
	s.Error(err)
}

func (s *GuardSuite) TestRepeatTripsOnSecondCall() {
	g := guard.New(guard.NewMemoryStore(0))
	in := json.RawMessage(`{"command":"go test ./...","workdir":"."}`)

	trip, err := g.Call(s.ctx, "run-1", "execute", in)
	s.Require().NoError(err)
	s.Nil(trip)
	trip, err = g.Call(s.ctx, "run-2", "execute", in)
	s.Require().NoError(err)
	s.Nil(trip, "runs don't share state")

	trip, err = g.Call(s.ctx, "run-1", "execute", json.RawMessage(`{"workdir":".","command":"go test ./..."}`))
	s.Require().NoError(err)
	s.Require().NotNil(trip)
	s.Equal(guard.Trip{Reason: "repeat", Kind: "execute", Input: `{"command":"go test ./...","workdir":"."}`, Count: 2}, *trip)
	s.Contains(trip.Message(), "repeated (2 times)")
}

func (s *GuardSuite) TestFailuresTripAtLimit() {
	g := guard.New(guard.NewMemoryStore(0))
	for i := 1; i <= 2; i++ {
		trip, err := g.Failure(s.ctx, "run-1", "execute", json.RawMessage(`{"command":"make test"}`))
		s.Require().NoError(err)
		s.Nil(trip, "attempt %d", i)
	}
	trip, err := g.Failure(s.ctx, "run-1", "execute", json.RawMessage(`{"command":"make test"}`))
	s.Require().NoError(err)
	s.Require().NotNil(trip)
	s.Equal("failures", trip.Reason)
	s.Equal(guard.DefaultMaxFailures, trip.Count)
	s.Equal(`loop guard: 3 failed attempts, last execute {"command":"make test"}`, trip.Message())

	g = guard.New(guard.NewMemoryStore(0), guard.WithMaxFailures(1))
	trip, err = g.Failure(s.ctx, "run-1", "edit", nil)
	s.Require().NoError(err)
	s.NotNil(trip)
}

func (s *GuardSuite) TestClear() {
	g := guard.New(guard.NewMemoryStore(0))
	in := json.RawMessage(`{"a":1}`)
	_, _ = g.Call(s.ctx, "run-1", "x", in)
	s.Require().NoError(g.Clear(s.ctx, "run-1"))
	trip, err := g.Call(s.ctx, "run-1", "x", in)
	s.Require().NoError(err)
	s.Nil(trip)
}

func (s *GuardSuite) TestMemoryStoreExpires() {
	store := guard.NewMemoryStore(time.Minute)
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	guard.SetClock(store, func() time.Time { return now })

	n, _ := store.AddCall(s.ctx, "run-1", "h")
	s.Equal(1, n)
	now = now.Add(30 * time.Second)
	n, _ = store.AddCall(s.ctx, "run-1", "h")
	s.Equal(2, n, "a write refreshes the TTL")
	now = now.Add(2 * time.Minute)
	n, _ = store.AddCall(s.ctx, "run-1", "h")
	s.Equal(1, n, "expired state is gone")
	f, _ := store.AddFailure(s.ctx, "run-1")
	s.Equal(1, f)
}
