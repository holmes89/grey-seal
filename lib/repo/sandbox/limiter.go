package sandbox

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// MaxRunsEnv raises the number of sandboxed runs allowed at once.
const MaxRunsEnv = "GREYSEAL_MAX_RUNS"

// MaxRunsFromEnv reads GREYSEAL_MAX_RUNS through getenv. Unset or empty
// means one run at a time; anything else must be a positive integer.
func MaxRunsFromEnv(getenv func(string) string) (int, error) {
	v := strings.TrimSpace(getenv(MaxRunsEnv))
	if v == "" {
		return 1, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s=%q must be a positive integer", MaxRunsEnv, v)
	}
	return n, nil
}

// Limiter bounds how many sandboxed runs execute at once.
type Limiter struct {
	slots chan struct{}
}

// NewLimiter allows max concurrent runs; max below 1 is treated as 1.
func NewLimiter(max int) *Limiter {
	if max < 1 {
		max = 1
	}
	return &Limiter{slots: make(chan struct{}, max)}
}

// Acquire waits for a free slot or for ctx to end. Call the returned
// release when the run's container has exited; extra calls are no-ops.
func (l *Limiter) Acquire(ctx context.Context) (release func(), err error) {
	select {
	case l.slots <- struct{}{}:
		return l.releaser(), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// TryAcquire takes a slot only if one is free right now.
func (l *Limiter) TryAcquire() (release func(), ok bool) {
	select {
	case l.slots <- struct{}{}:
		return l.releaser(), true
	default:
		return nil, false
	}
}

// Cap is the number of runs allowed at once.
func (l *Limiter) Cap() int { return cap(l.slots) }

func (l *Limiter) releaser() func() {
	var once sync.Once
	return func() { once.Do(func() { <-l.slots }) }
}
