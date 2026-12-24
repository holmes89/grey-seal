// Package sandbox describes and starts the container a workbench agent run
// executes in (design-agent-workbench, component 1).
//
// OpenCode's own tools can reach the whole filesystem (acp-opencode-spike),
// so the container is the boundary: a run sees only the mounts in Spec.Mounts
// and can write only its checkout and its harness data dir. The root
// filesystem is read-only, $HOME stays the image's empty read-only directory,
// and secrets reach the container as environment variables, never as files.
package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Fixed paths inside the greyseal-agent image (docker/greyseal-agent).
const (
	// HarnessTarget is where the run's harness data dir is mounted. OpenCode's
	// data, state and cache dirs, the Go caches and TMPDIR all live under it.
	HarnessTarget = "/greyseal/harness"
	// EmptyHooksDir is an empty, root-owned dir baked into the image. The
	// run's gitconfig points core.hooksPath at it so no hook ever runs.
	EmptyHooksDir = "/etc/greyseal-agent/empty-hooks"
)

var runIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// Layout is one run's directory on the host, $GREYSEAL_RUNS/<run>:
//
//	checkout/   the run's shared clone (rw in the container)
//	harness/    per-run harness data (rw)
//	config/     rendered, secret-free harness config (ro)
//	gitconfig   name, email and core.hooksPath (ro)
//
// The run directory itself is never mounted.
type Layout struct {
	Root string
}

// NewLayout returns the layout for run runID under runsRoot. runsRoot must
// be absolute and runID a single path element.
func NewLayout(runsRoot, runID string) (Layout, error) {
	if !filepath.IsAbs(runsRoot) {
		return Layout{}, fmt.Errorf("runs root %q is not absolute", runsRoot)
	}
	if !runIDPattern.MatchString(runID) {
		return Layout{}, fmt.Errorf("run id %q is not a valid directory name", runID)
	}
	return Layout{Root: filepath.Join(filepath.Clean(runsRoot), runID)}, nil
}

func (l Layout) Checkout() string  { return filepath.Join(l.Root, "checkout") }
func (l Layout) Harness() string   { return filepath.Join(l.Root, "harness") }
func (l Layout) Config() string    { return filepath.Join(l.Root, "config") }
func (l Layout) GitConfig() string { return filepath.Join(l.Root, "gitconfig") }

// harnessDirs are created inside the harness dir so every writable path the
// container env points at exists before the container starts.
var harnessDirs = []string{"data", "state", "cache", "tmp", "go"}

// Prepare creates the run's harness and config dirs and writes its gitconfig
// and rendered config files. It does not create the checkout: that is the
// shared clone (lib/repo/checkout). config maps file names in the config dir
// to their contents; it must not hold secrets.
func Prepare(l Layout, git GitIdentity, config map[string][]byte) error {
	gitconfig, err := RenderGitConfig(git)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(l.Root, 0o700); err != nil {
		return fmt.Errorf("create run dir: %w", err)
	}
	for _, d := range harnessDirs {
		if err := os.MkdirAll(filepath.Join(l.Harness(), d), 0o700); err != nil {
			return fmt.Errorf("create harness dir: %w", err)
		}
	}
	if err := os.MkdirAll(l.Config(), 0o755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	for name, body := range config {
		if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
			return fmt.Errorf("config file name %q must be a plain file name", name)
		}
		if err := os.WriteFile(filepath.Join(l.Config(), name), body, 0o644); err != nil {
			return fmt.Errorf("write config %s: %w", name, err)
		}
	}
	if err := os.WriteFile(l.GitConfig(), gitconfig, 0o644); err != nil {
		return fmt.Errorf("write gitconfig: %w", err)
	}
	return nil
}

// GitIdentity is the author identity commits in the run are made with.
type GitIdentity struct {
	Name  string
	Email string
}

// RenderGitConfig renders the run's ~/.gitconfig: the author identity and
// core.hooksPath pointing at the image's empty hooks dir, so neither the
// repo's hooks nor ones the agent plants in the checkout run.
func RenderGitConfig(id GitIdentity) ([]byte, error) {
	name, err := gitConfigValue("user.name", id.Name)
	if err != nil {
		return nil, err
	}
	email, err := gitConfigValue("user.email", id.Email)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("# Rendered by grey-seal for one workbench run (lib/repo/sandbox).\n")
	b.WriteString("[user]\n")
	fmt.Fprintf(&b, "\tname = %s\n", name)
	fmt.Fprintf(&b, "\temail = %s\n", email)
	b.WriteString("[core]\n")
	fmt.Fprintf(&b, "\thooksPath = %s\n", EmptyHooksDir)
	b.WriteString("[advice]\n")
	b.WriteString("\tdetachedHead = false\n")
	return []byte(b.String()), nil
}

// gitConfigValue quotes v for a gitconfig file, refusing values that could
// end the line and inject another key.
func gitConfigValue(key, v string) (string, error) {
	if strings.TrimSpace(v) == "" {
		return "", fmt.Errorf("git %s is required", key)
	}
	if strings.ContainsAny(v, "\n\r\x00") {
		return "", fmt.Errorf("git %s must be a single line", key)
	}
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, `"`, `\"`)
	return `"` + v + `"`, nil
}
