package policy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// ErrNotARepo is returned by StartCommit for a checkout that isn't a git
// work tree (or has no commit yet).
var ErrNotARepo = errors.New("policy: checkout is not a git work tree with a commit")

// StartCommit returns the commit the checkout is at. The runner records it
// before the agent starts, as the base the diff check compares against.
func StartCommit(ctx context.Context, checkout string) (string, error) {
	if _, err := os.Stat(filepath.Join(checkout, ".git")); err != nil {
		return "", ErrNotARepo
	}
	out, err := git(ctx, checkout, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrNotARepo, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// ChangedPaths lists every path that differs between base and the checkout
// as it is now: commits made since base, staged and unstaged changes, and
// untracked files that aren't ignored. Renames count as a delete and an add,
// so both paths are listed. Paths are checkout-relative and sorted.
func ChangedPaths(ctx context.Context, checkout, base string) ([]string, error) {
	if base == "" {
		return nil, errors.New("policy: diff check needs a base commit")
	}
	tracked, err := git(ctx, checkout, "diff", "--name-only", "--no-renames", "-z", base, "--")
	if err != nil {
		return nil, err
	}
	untracked, err := git(ctx, checkout, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, b := range [][]byte{tracked, untracked} {
		for _, p := range bytes.Split(b, []byte{0}) {
			if len(p) > 0 {
				seen[string(p)] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

// ProtectedChange is a changed path that a protected glob covers.
type ProtectedChange struct {
	Path string
	Glob string
}

// CheckDiff is the pre-push backstop: it returns every path changed since
// base that the policy protects. It catches what reached the disk without a
// permission request. Run it before pushing; a non-empty result fails the
// run with stop_reason policy.
func CheckDiff(ctx context.Context, p RunPolicy, checkout, base string) ([]ProtectedChange, error) {
	paths, err := ChangedPaths(ctx, checkout, base)
	if err != nil {
		return nil, err
	}
	var out []ProtectedChange
	for _, path := range paths {
		if glob, ok := p.Protected(path); ok {
			out = append(out, ProtectedChange{Path: path, Glob: glob})
		}
	}
	return out, nil
}

// DescribeChanges is the one-line refusal for a failed diff check.
func DescribeChanges(changes []ProtectedChange) string {
	parts := make([]string, 0, len(changes))
	for _, c := range changes {
		parts = append(parts, fmt.Sprintf("%s (%s)", c.Path, c.Glob))
	}
	return "protected paths changed: " + strings.Join(parts, ", ")
}

func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "-c", "core.quotepath=off"}, args...)...)
	// GIT_* from the server's environment are dropped so they can't point
	// git at another repository. diff and ls-files run no hooks.
	cmd.Env = cleanGitEnv(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func cleanGitEnv(env []string) []string {
	out := env[:0:0]
	for _, e := range env {
		if !strings.HasPrefix(e, "GIT_") {
			out = append(out, e)
		}
	}
	return out
}
