package policy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Gate answers one run's permission requests, fs/write_text_file calls and
// terminal/create calls from its RunPolicy. For acp:opencode the permission
// request is the only point where the client can say no (the agent never
// routes file or shell I/O through the client), so Permission carries the
// policy; Write and Command are the thin fs/* and terminal/* checks for
// agents that do.
type Gate struct {
	policy   RunPolicy
	root     string // the checkout, cleaned
	realRoot string // the checkout with symlinks resolved
}

// NewGate returns the gate for a run in checkout, an absolute path.
func NewGate(p RunPolicy, checkout string) (*Gate, error) {
	if !filepath.IsAbs(checkout) {
		return nil, fmt.Errorf("policy: checkout must be an absolute path, got %q", checkout)
	}
	root := filepath.Clean(checkout)
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("policy: checkout: %w", err)
	}
	return &Gate{policy: clone(p), root: root, realRoot: realRoot}, nil
}

// Policy returns the policy the gate enforces.
func (g *Gate) Policy() RunPolicy { return clone(g.policy) }

// editKinds are tool kinds that write the paths they name.
var editKinds = map[string]bool{"edit": true, "delete": true, "move": true}

// pathKeys are rawInput fields that name a file a tool writes (OpenCode
// sends "path" or "filePath"; others use the snake_case forms).
var pathKeys = []string{"path", "filePath", "file_path", "oldPath", "newPath", "old_path", "new_path", "source", "destination"}

// Permission decides a session/request_permission. The answer is allow once
// or reject once; a policy can't express "always".
//
//   - The tool kind must be one the policy allows once.
//   - Every location must be inside the checkout.
//   - An edit, delete or move must name its target (in locations or
//     rawInput), and no target may match a protected glob.
//   - A shell call (execute) must carry rawInput.command, run in the
//     checkout, and pass the command allowlist.
func (g *Gate) Permission(_ context.Context, call ToolCall) Decision {
	if !g.policy.AllowsKind(call.Kind) {
		return refuse("tool kind %q is not allowed by the %s", call.Kind, policyName(g.policy)+" permissions")
	}
	for _, l := range call.Locations {
		if _, _, err := g.relative(l); err != nil {
			return refuse("%v", err)
		}
	}
	input := map[string]any{}
	if len(call.RawInput) > 0 {
		// A non-object input has no fields to check; the kind rules below
		// still apply.
		_ = json.Unmarshal(call.RawInput, &input) //nolint:errcheck // see above
	}
	switch {
	case editKinds[call.Kind]:
		targets := append([]string(nil), call.Locations...)
		for _, k := range pathKeys {
			if s, ok := input[k].(string); ok && s != "" {
				targets = append(targets, s)
			}
		}
		if len(targets) == 0 {
			return refuse("%s %q names no path", call.Kind, call.Title)
		}
		for _, t := range targets {
			rel, real, err := g.relative(t)
			if err != nil {
				return refuse("%v", err)
			}
			for _, r := range []string{rel, real} {
				if d := g.Write(context.Background(), r); !d.Allow {
					return d
				}
			}
		}
	case call.Kind == "execute":
		cmd, _ := input["command"].(string)
		if strings.TrimSpace(cmd) == "" {
			return refuse("shell call %q carries no command", call.Title)
		}
		if wd, ok := input["workdir"].(string); ok && wd != "" {
			if _, _, err := g.relative(wd); err != nil {
				return refuse("%v", err)
			}
		}
		return CheckCommand(g.policy, cmd)
	}
	return allow()
}

// Write decides a write to a checkout-relative, slash-separated path.
func (g *Gate) Write(_ context.Context, rel string) Decision {
	if glob, ok := g.policy.Protected(rel); ok {
		return refuse("%s is protected (%s)", rel, glob)
	}
	return allow()
}

// Command decides a terminal/create.
func (g *Gate) Command(_ context.Context, command string, args []string) Decision {
	return CheckCommand(g.policy, strings.Join(append([]string{command}, args...), " "))
}

// relative returns p's checkout-relative, slash-separated form, and the
// same for the file it reaches through symlinks. A relative p is taken from
// the checkout. p must stay in the checkout lexically and after resolving
// symlinks in its longest existing prefix.
func (g *Gate) relative(p string) (string, string, error) {
	abs := p
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(g.root, abs)
	}
	abs = filepath.Clean(abs)
	rel, ok := within(g.root, abs)
	if !ok {
		return "", "", fmt.Errorf("%s is outside the checkout", p)
	}
	real, err := realPath(abs)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", p, err)
	}
	realRel, ok := within(g.realRoot, real)
	if !ok {
		return "", "", fmt.Errorf("%s leaves the checkout through a symlink", p)
	}
	return filepath.ToSlash(rel), filepath.ToSlash(realRel), nil
}

func within(root, p string) (string, bool) {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	if rel == "." {
		rel = ""
	}
	return rel, true
}

// realPath resolves symlinks in the longest existing prefix of p.
func realPath(p string) (string, error) {
	rest := ""
	for dir := p; ; dir = filepath.Dir(dir) {
		real, err := filepath.EvalSymlinks(dir)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if parent := filepath.Dir(dir); parent == dir {
			return "", err
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}
