package acprunner

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/coder/acp-go-sdk"
)

const defaultOutputLimit = 64 * 1024

// terminals runs terminal/* commands for one run through the launcher's
// CommandFunc, with a timeout and a bounded output buffer.
type terminals struct {
	command CommandFunc
	timeout time.Duration

	mu   sync.Mutex
	next int
	byID map[string]*term
}

type term struct {
	mu        sync.Mutex
	out       []byte
	limit     int
	truncated bool
	done      chan struct{}
	exitCode  *int64
	signal    *string
	cancel    context.CancelFunc
}

func (t *term) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.out = append(t.out, p...)
	if len(t.out) > t.limit {
		t.out = t.out[len(t.out)-t.limit:]
		t.truncated = true
	}
	return len(p), nil
}

func newTerminals(command CommandFunc, timeout time.Duration) *terminals {
	return &terminals{command: command, timeout: timeout, byID: map[string]*term{}}
}

// create starts the command in cwd (already confined to the checkout).
func (ts *terminals) create(p acp.CreateTerminalRequest, cwd string) (acp.CreateTerminalResponse, error) {
	limit := defaultOutputLimit
	if p.OutputByteLimit != nil && *p.OutputByteLimit > 0 && int(*p.OutputByteLimit) < limit {
		limit = int(*p.OutputByteLimit)
	}
	env := make([]string, 0, len(p.Env))
	for _, e := range p.Env {
		env = append(env, e.Name+"="+e.Value)
	}
	ctx, cancel := context.WithTimeout(context.Background(), ts.timeout)
	name, args := p.Command, p.Args
	if len(args) == 0 && strings.ContainsAny(name, " |&;><") {
		name, args = "sh", []string{"-c", p.Command}
	}
	cmd := ts.command(ctx, cwd, env, name, args...)
	t := &term{limit: limit, done: make(chan struct{}), cancel: cancel}
	cmd.Stdout, cmd.Stderr = t, t
	if err := cmd.Start(); err != nil {
		cancel()
		return acp.CreateTerminalResponse{}, acp.NewInternalError(map[string]any{"error": err.Error()})
	}

	ts.mu.Lock()
	ts.next++
	id := fmt.Sprintf("term-%d", ts.next)
	ts.byID[id] = t
	ts.mu.Unlock()

	go func() {
		err := cmd.Wait()
		t.mu.Lock()
		code := int64(cmd.ProcessState.ExitCode())
		t.exitCode = &code
		if err != nil && ctx.Err() != nil {
			s := "timeout"
			t.signal = &s
		}
		t.mu.Unlock()
		close(t.done)
	}()
	return acp.CreateTerminalResponse{TerminalId: acp.TerminalId(id)}, nil
}

func (ts *terminals) get(id acp.TerminalId) (*term, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	t, ok := ts.byID[string(id)]
	if !ok {
		return nil, acp.NewInvalidParams(map[string]any{"error": "unknown terminal " + string(id)})
	}
	return t, nil
}

func (ts *terminals) output(p acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	t, err := ts.get(p.TerminalId)
	if err != nil {
		return acp.TerminalOutputResponse{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	resp := acp.TerminalOutputResponse{Output: string(t.out), Truncated: t.truncated}
	if t.exitCode != nil {
		resp.ExitStatus = &acp.TerminalExitStatus{ExitCode: t.exitCode, Signal: t.signal}
	}
	return resp, nil
}

func (ts *terminals) wait(ctx context.Context, p acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	t, err := ts.get(p.TerminalId)
	if err != nil {
		return acp.WaitForTerminalExitResponse{}, err
	}
	select {
	case <-t.done:
	case <-ctx.Done():
		return acp.WaitForTerminalExitResponse{}, ctx.Err()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return acp.WaitForTerminalExitResponse{ExitCode: t.exitCode, Signal: t.signal}, nil
}

func (ts *terminals) kill(p acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	t, err := ts.get(p.TerminalId)
	if err != nil {
		return acp.KillTerminalResponse{}, err
	}
	t.cancel()
	return acp.KillTerminalResponse{}, nil
}

func (ts *terminals) release(p acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	t, err := ts.get(p.TerminalId)
	if err != nil {
		return acp.ReleaseTerminalResponse{}, err
	}
	t.cancel()
	ts.mu.Lock()
	delete(ts.byID, string(p.TerminalId))
	ts.mu.Unlock()
	return acp.ReleaseTerminalResponse{}, nil
}

// closeAll stops every terminal still running when the run ends.
func (ts *terminals) closeAll() {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	for id, t := range ts.byID {
		t.cancel()
		delete(ts.byID, id)
	}
}
