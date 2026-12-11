package main

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/coder/acp-go-sdk"
)

const (
	terminalTimeout  = 5 * time.Minute
	defaultByteLimit = 64 * 1024
)

// terminals runs commands for terminal/* requests in the worktree, with a
// timeout and a bounded output buffer.
type terminals struct {
	rec  *Recorder
	root string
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

func (ts *terminals) create(p acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	cwd := ts.root
	if p.Cwd != nil && *p.Cwd != "" {
		cwd = *p.Cwd
	}
	ts.rec.Event("client.terminal_create", map[string]any{"command": p.Command, "args": p.Args, "cwd": cwd, "envNames": envNames(p.Env)})

	limit := defaultByteLimit
	if p.OutputByteLimit != nil && *p.OutputByteLimit > 0 {
		limit = int(*p.OutputByteLimit)
	}
	ctx, cancel := context.WithTimeout(context.Background(), terminalTimeout)
	var cmd *exec.Cmd
	if len(p.Args) == 0 && strings.ContainsAny(p.Command, " |&;><") {
		cmd = exec.CommandContext(ctx, "sh", "-c", p.Command)
	} else {
		cmd = exec.CommandContext(ctx, p.Command, p.Args...)
	}
	cmd.Dir = cwd
	if len(p.Env) > 0 {
		cmd.Env = cmd.Environ()
		for _, e := range p.Env {
			cmd.Env = append(cmd.Env, e.Name+"="+e.Value)
		}
	}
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
		ts.rec.Event("client.terminal_exit", map[string]any{"terminalId": id, "exitCode": code, "outputTail": tail(t, 2000)})
	}()
	return acp.CreateTerminalResponse{TerminalId: acp.TerminalId(id)}, nil
}

func tail(t *term, n int) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.out) > n {
		return string(t.out[len(t.out)-n:])
	}
	return string(t.out)
}

func envNames(env []acp.EnvVariable) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		out = append(out, e.Name)
	}
	return out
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
	ts.rec.Event("client.terminal_output", map[string]any{"terminalId": p.TerminalId})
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
	ts.rec.Event("client.terminal_wait", map[string]any{"terminalId": p.TerminalId})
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
	ts.rec.Event("client.terminal_kill", map[string]any{"terminalId": p.TerminalId})
	t, err := ts.get(p.TerminalId)
	if err != nil {
		return acp.KillTerminalResponse{}, err
	}
	t.cancel()
	return acp.KillTerminalResponse{}, nil
}

func (ts *terminals) release(p acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	ts.rec.Event("client.terminal_release", map[string]any{"terminalId": p.TerminalId})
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
