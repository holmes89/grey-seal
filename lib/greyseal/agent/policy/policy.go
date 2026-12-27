// Package policy is the run policy an agent run is held to: which paths it
// may not write, which commands it may run, which tool kinds it may be
// allowed once, and its limits. Honeybee owns the policies (RunPolicy in
// design-agent-workbench, component 4); grey-seal enforces them.
//
// Until grey-seal calls Honeybee's ResolveRole, Builtin serves the effective
// builder and inspector policies as Honeybee seeds them
// (catalog/run_policies/{default-safety,builder,inspector}.yaml). The types
// here carry only what the gate needs, so a Honeybee-backed Source can fill
// them from the RunPolicy proto without grey-seal importing Honeybee.
package policy

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// Role slugs with a built-in policy.
const (
	RoleBuilder   = "builder"
	RoleInspector = "inspector"
)

// RunPolicy is an effective run policy: already merged with the policies it
// extends, so nothing here can be loosened by a policy further down.
type RunPolicy struct {
	// Slug names the policy, e.g. "builder".
	Slug string
	// ProtectedPaths are globs, relative to the checkout, that the run may
	// not write. "**" matches any number of path segments.
	ProtectedPaths []string
	// CommandAllowlist holds command prefixes the run may execute: an entry
	// allows itself and itself followed by more arguments.
	CommandAllowlist []string
	// AllowOnceKinds are the ACP tool kinds a permission request may be
	// allowed once for. Anything else is rejected; "always" is never given.
	AllowOnceKinds []string
	// MaxFailedAttempts stops the run after this many failed tool calls.
	// Zero leaves the guard's default.
	MaxFailedAttempts int
	// CommandTimeout bounds one terminal command; RunTimeout the whole run.
	// Zero leaves the runner's default.
	CommandTimeout time.Duration
	RunTimeout     time.Duration
}

// AllowsKind reports whether a permission request of kind may be allowed.
func (p RunPolicy) AllowsKind(kind string) bool {
	return slices.Contains(p.AllowOnceKinds, kind)
}

// Protected reports whether the checkout-relative path rel matches a
// protected glob, and which one.
func (p RunPolicy) Protected(rel string) (string, bool) {
	for _, g := range p.ProtectedPaths {
		if Match(g, rel) {
			return g, true
		}
	}
	return "", false
}

// Source gives the policy for a run's role.
type Source interface {
	RunPolicy(ctx context.Context, role string) (RunPolicy, error)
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

// Decision is a policy answer. A refusal carries the reason recorded in the
// agent.policy event.
type Decision struct {
	Allow  bool
	Reason string
}

func allow() Decision { return Decision{Allow: true} }

func refuse(format string, args ...any) Decision {
	return Decision{Reason: fmt.Sprintf(format, args...)}
}

// defaultSafety mirrors Honeybee's git-owned default-safety policy, which
// builder and inspector extend.
var defaultSafety = RunPolicy{
	Slug: "default-safety",
	ProtectedPaths: []string{
		"test/acceptance/**",
		".github/**",
		".woodpecker/**",
		".githooks/**",
		"lib/schemas/**",
		"**/mocks/**",
		"**/*.pb.go",
		"go.sum",
		"package-lock.json",
		"yarn.lock",
		"pnpm-lock.yaml",
	},
	AllowOnceKinds:    []string{"read", "search", "think", "edit", "delete", "move", "execute"},
	MaxFailedAttempts: 3,
	CommandTimeout:    600 * time.Second,
	RunTimeout:        3600 * time.Second,
}

var checkCommands = []string{
	"make vet", "make lint", "make test", "make test-integration",
	"go test", "go vet", "npm test", "npm run lint", "npm run typecheck",
	"git status", "git diff", "git log",
}

// Builder is the effective builder policy.
func Builder() RunPolicy {
	p := clone(defaultSafety)
	p.Slug = RoleBuilder
	p.CommandAllowlist = append(slices.Clone(checkCommands), "make build", "go build", "gofmt", "git add", "git commit")
	return p
}

// Inspector is the effective inspector policy: it may read and run checks
// but write nothing.
func Inspector() RunPolicy {
	p := clone(defaultSafety)
	p.Slug = RoleInspector
	p.ProtectedPaths = append(p.ProtectedPaths, "**")
	p.CommandAllowlist = append(slices.Clone(checkCommands), "git show")
	p.AllowOnceKinds = []string{"read", "search", "think", "execute"}
	p.RunTimeout = 1800 * time.Second
	return p
}

func clone(p RunPolicy) RunPolicy {
	p.ProtectedPaths = slices.Clone(p.ProtectedPaths)
	p.CommandAllowlist = slices.Clone(p.CommandAllowlist)
	p.AllowOnceKinds = slices.Clone(p.AllowOnceKinds)
	return p
}

// Builtin serves Builder and Inspector. An empty role is a builder run.
type Builtin struct{}

var _ Source = Builtin{}

func (Builtin) RunPolicy(_ context.Context, role string) (RunPolicy, error) {
	switch role {
	case "", RoleBuilder:
		return Builder(), nil
	case RoleInspector:
		return Inspector(), nil
	default:
		return RunPolicy{}, fmt.Errorf("policy: no run policy for role %q", role)
	}
}

// Static serves one policy for every role.
type Static RunPolicy

func (s Static) RunPolicy(context.Context, string) (RunPolicy, error) {
	return clone(RunPolicy(s)), nil
}
