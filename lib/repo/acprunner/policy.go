package acprunner

import (
	"context"

	"github.com/holmes89/grey-seal/lib/greyseal/agent/policy"
)

// Policy decides what the agent may do. The runner consults it for every
// session/request_permission, fs/write_text_file and terminal/create. By
// default each run gets a policy.Gate over its role's RunPolicy (see
// WithPolicySource); WithPolicy replaces those decisions for every run.
// Reads are confined to the checkout whatever the policy says.
type Policy interface {
	// Permission decides a session/request_permission for a tool call.
	Permission(ctx context.Context, call ToolCall) Decision
	// Write decides an fs/write_text_file to a checkout-relative path.
	Write(ctx context.Context, relPath string) Decision
	// Command decides a terminal/create.
	Command(ctx context.Context, command string, args []string) Decision
}

// ToolCall is the part of a permission request a policy decides on.
type ToolCall = policy.ToolCall

// Decision is a policy answer. A refusal carries the reason recorded in the
// agent.policy event.
type Decision = policy.Decision

var _ Policy = (*policy.Gate)(nil)

// AllowAll allows everything. For tests and for callers that gate runs
// some other way; the run policy's diff check still applies.
type AllowAll struct{}

func (AllowAll) Permission(context.Context, ToolCall) Decision      { return Decision{Allow: true} }
func (AllowAll) Write(context.Context, string) Decision             { return Decision{Allow: true} }
func (AllowAll) Command(context.Context, string, []string) Decision { return Decision{Allow: true} }
