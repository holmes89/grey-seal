// Package fixturerepo builds throwaway git repositories and bare mirrors in
// a test's temp dir, for testing checkout, mirror and sandbox code with no
// network. It drives the git CLI with a fixed identity and no user or
// system git config, so results don't depend on the machine.
package fixturerepo

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// DefaultBranch is the branch NewRepo creates.
const DefaultBranch = "main"

// Git runs git in dir and returns its trimmed stdout. A failure fails the
// test. It skips the test when no git binary is on PATH.
func Git(t testing.TB, dir string, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("fixturerepo: git not found on PATH")
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = Env()
	out, err := cmd.Output()
	if err != nil {
		stderr := ""
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("fixturerepo: git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, stderr)
	}
	return strings.TrimSpace(string(out))
}

// Env returns the environment fixturerepo runs git with: the process
// environment minus GIT_* variables, with user and system config disabled
// and a fixed author and committer. Use it for any git command a test runs
// against a fixture repo.
func Env() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return append(env,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Fixture",
		"GIT_AUTHOR_EMAIL=fixture@example.invalid",
		"GIT_COMMITTER_NAME=Fixture",
		"GIT_COMMITTER_EMAIL=fixture@example.invalid",
		"GIT_AUTHOR_DATE=2026-12-24T12:00:00Z",
		"GIT_COMMITTER_DATE=2026-12-24T12:00:00Z",
	)
}

// NewRepo creates a non-bare repository in a new temp dir with files
// committed on DefaultBranch, and returns its path. files maps
// slash-separated paths to contents; with no files it commits a README.
func NewRepo(t testing.TB, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("fixturerepo: %v", err)
	}
	Git(t, dir, "init", "--quiet", "--initial-branch="+DefaultBranch)
	Git(t, dir, "config", "commit.gpgsign", "false")
	if len(files) == 0 {
		files = map[string]string{"README.md": "# fixture\n"}
	}
	Commit(t, dir, "initial commit", files)
	return dir
}

// Commit writes files into the work tree of repo, commits them all with msg
// and returns the new commit's hash.
func Commit(t testing.TB, repo, msg string, files map[string]string) string {
	t.Helper()
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		full := filepath.Join(repo, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("fixturerepo: %v", err)
		}
		if err := os.WriteFile(full, []byte(files[p]), 0o644); err != nil {
			t.Fatalf("fixturerepo: %v", err)
		}
	}
	Git(t, repo, "add", "--all")
	Git(t, repo, "commit", "--quiet", "--no-verify", "-m", msg)
	return Git(t, repo, "rev-parse", "HEAD")
}

// NewMirror creates a bare mirror of src (git clone --mirror) in a new temp
// dir and returns its path, named <base of src>.git.
func NewMirror(t testing.TB, src string) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), filepath.Base(src)+".git")
	Git(t, filepath.Dir(src), "clone", "--quiet", "--mirror", src, dst)
	return dst
}
