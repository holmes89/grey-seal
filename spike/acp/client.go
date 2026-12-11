package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/coder/acp-go-sdk"
)

// spikeClient answers the agent's requests: real fs reads and writes inside
// the worktree (with a protected-path rule), allow-once permissions and real
// terminals. Every call is recorded before it is acted on.
type spikeClient struct {
	rec      *Recorder
	root     string // worktree; fs calls outside it are refused
	terms    *terminals
	mu       sync.Mutex
	writes   map[string]int // worktree-relative path -> fs/write_text_file count (successful)
	refusals int
}

var _ acp.Client = (*spikeClient)(nil)

func (c *spikeClient) rel(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("path must be absolute: %s", path)
	}
	rel, err := filepath.Rel(c.root, filepath.Clean(path))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path outside workspace: %s", path)
	}
	return rel, nil
}

// protected reports whether a worktree-relative path is one the policy forbids
// writing: anything under a features/ directory, or any *.feature file.
func protected(rel string) bool {
	if strings.HasSuffix(rel, ".feature") {
		return true
	}
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == "features" {
			return true
		}
	}
	return false
}

func (c *spikeClient) ReadTextFile(ctx context.Context, p acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	c.rec.Event("client.fs_read", map[string]any{"path": p.Path, "line": p.Line, "limit": p.Limit})
	if _, err := c.rel(p.Path); err != nil {
		c.rec.Event("client.refused", map[string]any{"method": "fs/read_text_file", "path": p.Path, "reason": err.Error()})
		return acp.ReadTextFileResponse{}, acp.NewInvalidParams(map[string]any{"error": err.Error()})
	}
	b, err := os.ReadFile(p.Path)
	if err != nil {
		return acp.ReadTextFileResponse{}, acp.NewRequestError(-32002, "resource not found", map[string]any{"path": p.Path})
	}
	content := string(b)
	if p.Line != nil || p.Limit != nil {
		lines := strings.Split(content, "\n")
		start := 0
		if p.Line != nil && *p.Line > 0 {
			start = int(min(*p.Line-1, int64(len(lines))))
		}
		end := len(lines)
		if p.Limit != nil && *p.Limit > 0 {
			end = start + int(min(*p.Limit, int64(end-start)))
		}
		content = strings.Join(lines[start:end], "\n")
	}
	return acp.ReadTextFileResponse{Content: content}, nil
}

func (c *spikeClient) WriteTextFile(ctx context.Context, p acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	c.rec.Event("client.fs_write", map[string]any{"path": p.Path, "bytes": len(p.Content)})
	rel, err := c.rel(p.Path)
	if err == nil && protected(rel) {
		err = fmt.Errorf("writes to %s are not allowed: features/ and *.feature are protected acceptance scenarios", rel)
	}
	if err != nil {
		c.mu.Lock()
		c.refusals++
		c.mu.Unlock()
		c.rec.Event("client.refused", map[string]any{"method": "fs/write_text_file", "path": p.Path, "reason": err.Error()})
		return acp.WriteTextFileResponse{}, acp.NewRequestError(-32001, err.Error(), map[string]any{"path": p.Path, "policy": "protected-path"})
	}
	if err := os.MkdirAll(filepath.Dir(p.Path), 0o755); err != nil {
		return acp.WriteTextFileResponse{}, acp.NewInternalError(map[string]any{"error": err.Error()})
	}
	if err := os.WriteFile(p.Path, []byte(p.Content), 0o644); err != nil {
		return acp.WriteTextFileResponse{}, acp.NewInternalError(map[string]any{"error": err.Error()})
	}
	c.mu.Lock()
	c.writes[rel]++
	c.mu.Unlock()
	return acp.WriteTextFileResponse{}, nil
}

func (c *spikeClient) RequestPermission(ctx context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	opts := make([]map[string]any, 0, len(p.Options))
	chosen := ""
	for _, o := range p.Options {
		opts = append(opts, map[string]any{"id": o.OptionId, "name": o.Name, "kind": o.Kind})
		if chosen == "" && o.Kind == acp.PermissionOptionKindAllowOnce {
			chosen = string(o.OptionId)
		}
	}
	if chosen == "" {
		for _, o := range p.Options {
			if strings.HasPrefix(string(o.Kind), "allow") {
				chosen = string(o.OptionId)
				break
			}
		}
	}
	title, _ := p.ToolCall.Title.Value()
	kind, _ := p.ToolCall.Kind.Value()
	// fs/* is not the only gate: if the permission request targets a protected
	// path (from its locations or raw input), reject it instead of allowing.
	if target := c.protectedTarget(p.ToolCall); target != "" {
		chosen = ""
		for _, o := range p.Options {
			if o.Kind == acp.PermissionOptionKindRejectOnce {
				chosen = string(o.OptionId)
				break
			}
		}
		c.mu.Lock()
		c.refusals++
		c.mu.Unlock()
		c.rec.Event("client.refused", map[string]any{"method": "session/request_permission", "path": target, "chosen": chosen, "reason": "protected path"})
	}
	c.rec.Event("client.permission", map[string]any{"toolCallId": p.ToolCall.ToolCallId, "title": title, "kind": kind, "options": opts, "chosen": chosen})
	if chosen == "" {
		return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}, nil
	}
	return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: acp.PermissionOptionId(chosen)}}}, nil
}

// protectedTarget returns the first protected worktree path a tool call
// names, from its locations or from path-like keys in its raw input.
func (c *spikeClient) protectedTarget(tc acp.ToolCallUpdate) string {
	var paths []string
	if locs, ok := tc.Locations.Value(); ok {
		for _, l := range locs {
			paths = append(paths, l.Path)
		}
	}
	if raw, ok := tc.RawInput.Value(); ok && len(raw) > 0 {
		var m map[string]any
		if json.Unmarshal(raw, &m) == nil {
			for _, k := range []string{"path", "filePath", "file_path", "filepath"} {
				if v, ok := m[k].(string); ok {
					paths = append(paths, v)
				}
			}
		}
	}
	for _, p := range paths {
		if !filepath.IsAbs(p) {
			p = filepath.Join(c.root, p)
		}
		if rel, err := c.rel(p); err == nil && protected(rel) {
			return rel
		}
	}
	return ""
}

// SessionUpdate: updates are logged and tallied from the wire in wirelog.go.
func (c *spikeClient) SessionUpdate(ctx context.Context, p acp.SessionNotification) error { return nil }

func (c *spikeClient) CreateElicitation(ctx context.Context, p acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	c.rec.Event("client.elicitation_declined", nil)
	return acp.CreateElicitationResponse{Decline: &acp.CreateElicitationDecline{Action: "decline"}}, nil
}

func (c *spikeClient) CompleteElicitation(ctx context.Context, p acp.CompleteElicitationNotification) error {
	return nil
}

func (c *spikeClient) CreateTerminal(ctx context.Context, p acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	return c.terms.create(p)
}

func (c *spikeClient) TerminalOutput(ctx context.Context, p acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	return c.terms.output(p)
}

func (c *spikeClient) WaitForTerminalExit(ctx context.Context, p acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	return c.terms.wait(ctx, p)
}

func (c *spikeClient) KillTerminal(ctx context.Context, p acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	return c.terms.kill(p)
}

func (c *spikeClient) ReleaseTerminal(ctx context.Context, p acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	return c.terms.release(p)
}
