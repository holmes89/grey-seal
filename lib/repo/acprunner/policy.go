package acprunner

import (
	"context"
	"encoding/json"
)

// Policy decides what the agent may do. The runner consults it for every
// session/request_permission, fs/write_text_file and terminal/create.
// GREY-51 supplies the run policy from Honeybee; until then runs use
// AllowAll. Reads are confined to the checkout whatever the policy says.
type Policy interface {
	// Permission decides a session/request_permission for a tool call.
	Permission(ctx context.Context, call ToolCall) Decision
	// Write decides an fs/write_text_file to a checkout-relative path.
	Write(ctx context.Context, relPath string) Decision
	// Command decides a terminal/create.
	Command(ctx context.Context, command string, args []string) Decision
}

// Decision is a policy answer. A refusal carries the reason recorded in the
// agent.policy event.
type Decision struct {
	Allow  bool
	Reason string
}

// ToolCall is the part of a permission request a policy decides on.
type ToolCall struct {
	ID    string
	Kind  string // ACP tool kind: edit, execute, read, search, fetch, ...
	Title string
	// Locations are the paths the call touches, as the agent sent them
	// (absolute; the cwd for shell calls).
	Locations []string
	// RawInput is the tool's input: {path, content} for OpenCode writes,
	// {command, workdir} for shell calls.
	RawInput json.RawMessage
}

// AllowAll allows everything. Policy hooks are no-ops until GREY-51.
type AllowAll struct{}

func (AllowAll) Permission(context.Context, ToolCall) Decision       { return Decision{Allow: true} }
func (AllowAll) Write(context.Context, string) Decision              { return Decision{Allow: true} }
func (AllowAll) Command(context.Context, string, []string) Decision { return Decision{Allow: true} }
