// Package guard is the loop guard for agent runs (design-agent-workbench,
// component 5). It hashes each tool call (kind plus normalized input) into
// the run's state, and trips on a repeated call or when failed attempts
// reach the limit. The runner then cancels the session and records the run
// with stop_reason loop_guard.
//
// The run state lives in a Store: Redis keys greyseal:run:<uuid>:calls and
// greyseal:run:<uuid>:attempts (lib/repo/runstate), or memory when
// REDIS_URL is unset (NewMemoryStore).
package guard

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// DefaultMaxFailures is the failed-attempt limit until the run policy
// supplies one.
const DefaultMaxFailures = 3

// Store keeps a run's loop-guard state.
type Store interface {
	// AddCall records one occurrence of a call hash and returns how many
	// times the run has now made that call.
	AddCall(ctx context.Context, runID, hash string) (int, error)
	// AddFailure records one failed attempt and returns the run's count.
	AddFailure(ctx context.Context, runID string) (int, error)
	// Clear drops the run's state.
	Clear(ctx context.Context, runID string) error
}

// Hash is a tool call's identity: sha256 over the kind and the input as
// canonical JSON (object keys sorted, insignificant whitespace removed), so
// the same call with its keys in another order hashes the same.
func Hash(kind string, rawInput json.RawMessage) (string, error) {
	norm, err := Normalize(rawInput)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(kind + "\x00" + norm))
	return hex.EncodeToString(sum[:]), nil
}

// Normalize returns rawInput as canonical JSON. Empty input is "{}".
func Normalize(rawInput json.RawMessage) (string, error) {
	if len(bytes.TrimSpace(rawInput)) == 0 {
		return "{}", nil
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(rawInput))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return "", fmt.Errorf("guard: tool input is not JSON: %w", err)
	}
	// encoding/json writes map keys sorted, so a decode and re-encode is
	// canonical.
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// IsEmptyInput reports whether a tool input carries nothing to hash yet:
// OpenCode sends {} on tool_call and fills the input on the first
// tool_call_update.
func IsEmptyInput(rawInput json.RawMessage) bool {
	t := bytes.TrimSpace(rawInput)
	return len(t) == 0 || bytes.Equal(t, []byte("{}")) || bytes.Equal(t, []byte("null"))
}

// Trip says why the guard stopped a run.
type Trip struct {
	// Reason is "repeat" or "failures".
	Reason string
	// Kind and Input name the offending call (Input normalized).
	Kind  string
	Input string
	// Count is how many times the call was made (repeat) or how many
	// attempts failed (failures).
	Count int
}

// Message is the agent.guard event text.
func (t Trip) Message() string {
	if t.Reason == "repeat" {
		return fmt.Sprintf("loop guard: %s %s repeated (%d times)", t.Kind, t.Input, t.Count)
	}
	return fmt.Sprintf("loop guard: %d failed attempts, last %s %s", t.Count, t.Kind, t.Input)
}

// Guard applies the loop rules to one store.
type Guard struct {
	store       Store
	maxFailures int
}

// Option configures a Guard.
type Option func(*Guard)

// WithMaxFailures sets the failed-attempt limit (from the run policy).
func WithMaxFailures(n int) Option {
	return func(g *Guard) {
		if n > 0 {
			g.maxFailures = n
		}
	}
}

// New returns a Guard over store.
func New(store Store, opts ...Option) *Guard {
	g := &Guard{store: store, maxFailures: DefaultMaxFailures}
	for _, o := range opts {
		o(g)
	}
	return g
}

// WithLimit returns a guard over the same store whose failed-attempt limit
// is n, the run policy's max_failed_attempts. n <= 0 keeps g's limit.
func (g *Guard) WithLimit(n int) *Guard {
	if g == nil || n <= 0 {
		return g
	}
	c := *g
	c.maxFailures = n
	return &c
}

// Call records a tool call with its filled-in input and returns a Trip when
// the run has made the same call before.
func (g *Guard) Call(ctx context.Context, runID, kind string, rawInput json.RawMessage) (*Trip, error) {
	norm, err := Normalize(rawInput)
	if err != nil {
		return nil, err
	}
	hash, err := Hash(kind, rawInput)
	if err != nil {
		return nil, err
	}
	n, err := g.store.AddCall(ctx, runID, hash)
	if err != nil {
		return nil, err
	}
	if n > 1 {
		return &Trip{Reason: "repeat", Kind: kind, Input: norm, Count: n}, nil
	}
	return nil, nil
}

// Failure records a failed attempt and returns a Trip once failures reach
// the limit.
func (g *Guard) Failure(ctx context.Context, runID, kind string, rawInput json.RawMessage) (*Trip, error) {
	n, err := g.store.AddFailure(ctx, runID)
	if err != nil {
		return nil, err
	}
	if n >= g.maxFailures {
		norm, _ := Normalize(rawInput)
		return &Trip{Reason: "failures", Kind: kind, Input: norm, Count: n}, nil
	}
	return nil, nil
}

// Clear drops the run's state once the run has ended.
func (g *Guard) Clear(ctx context.Context, runID string) error {
	return g.store.Clear(ctx, runID)
}
