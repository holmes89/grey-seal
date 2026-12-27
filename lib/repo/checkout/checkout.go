// Package checkout keeps a bare mirror per repository on the host and gives
// each agent run its own `git clone --shared` of it.
//
// The clone borrows the mirror's objects through objects/info/alternates, so
// a run costs only the objects it creates. Inside the sandbox the mirror is
// mounted read-only at the same path, and new commits land in the clone's
// own .git.
//
// The agent can write everything in its checkout, including .git/config and
// hooks, so the host never runs git with a used checkout as its working
// repository. Publish fetches the run's branch from the checkout into the
// mirror (only upload-pack reads the checkout) and pushes it from the mirror,
// with the token in the push process's environment only.
//
// Mirrors are never pruned while a run is live. A live run is any directory
// under the runs root; Cleanup removes it when the run ends.
package checkout

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"go.uber.org/zap"
)

// Environment variables naming the mirror and runs roots.
const (
	MirrorsEnv = "GREYSEAL_MIRRORS"
	RunsEnv    = "GREYSEAL_RUNS"
)

// CheckoutDir is the checkout's directory inside a run directory. It matches
// the sandbox's run layout.
const CheckoutDir = "checkout"

// ErrRunsLive is returned by Prune while any run directory exists.
var ErrRunsLive = errors.New("checkout: runs are live, mirrors are not pruned")

var (
	repoNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	runIDPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

// Repo names a repository: Name is its mirror's file name (<Name>.git) and
// URL the remote it mirrors and publishes to. URL must not carry
// credentials; tokens are passed per call.
type Repo struct {
	Name string
	URL  string
}

func (r Repo) validate() error {
	if !repoNamePattern.MatchString(r.Name) || strings.HasSuffix(r.Name, ".git") {
		return fmt.Errorf("repo name %q is not a valid mirror name", r.Name)
	}
	if r.URL == "" || strings.HasPrefix(r.URL, "-") {
		return fmt.Errorf("repo %s: invalid url", r.Name)
	}
	if strings.Contains(r.URL, "://") {
		u, err := url.Parse(r.URL)
		if err != nil {
			return fmt.Errorf("repo %s: invalid url: %w", r.Name, err)
		}
		if u.User != nil {
			return fmt.Errorf("repo %s: url must not carry credentials", r.Name)
		}
	}
	return nil
}

// Mirrors manages the bare mirrors under Root and the run checkouts under
// Runs. One Mirrors serializes its own mirror updates, clones and prunes, so
// a prune never races a clone from the same process.
type Mirrors struct {
	root   string
	runs   string
	logger *zap.Logger
	git    Runner
	mu     sync.Mutex
}

// New returns a Mirrors over absolute mirror and runs roots. A nil runner
// uses ExecRunner.
func New(mirrorsRoot, runsRoot string, logger *zap.Logger, runner Runner) (*Mirrors, error) {
	if !filepath.IsAbs(mirrorsRoot) || !filepath.IsAbs(runsRoot) {
		return nil, fmt.Errorf("checkout: mirrors root %q and runs root %q must be absolute", mirrorsRoot, runsRoot)
	}
	mirrorsRoot, runsRoot = filepath.Clean(mirrorsRoot), filepath.Clean(runsRoot)
	if within(mirrorsRoot, runsRoot) || within(runsRoot, mirrorsRoot) {
		return nil, fmt.Errorf("checkout: mirrors root and runs root must not contain each other")
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	if runner == nil {
		runner = ExecRunner
	}
	return &Mirrors{root: mirrorsRoot, runs: runsRoot, logger: logger, git: runner}, nil
}

// FromEnv returns a Mirrors over $GREYSEAL_MIRRORS and $GREYSEAL_RUNS.
func FromEnv(getenv func(string) string, logger *zap.Logger) (*Mirrors, error) {
	m, r := getenv(MirrorsEnv), getenv(RunsEnv)
	if m == "" || r == "" {
		return nil, fmt.Errorf("checkout: %s and %s must both be set", MirrorsEnv, RunsEnv)
	}
	return New(m, r, logger, nil)
}

// MirrorPath is the bare mirror for repo: <root>/<name>.git.
func (m *Mirrors) MirrorPath(repo Repo) (string, error) {
	if err := repo.validate(); err != nil {
		return "", err
	}
	return filepath.Join(m.root, repo.Name+".git"), nil
}

// RunDir is the directory of run runID: <runs>/<runID>.
func (m *Mirrors) RunDir(runID string) (string, error) {
	if !runIDPattern.MatchString(runID) {
		return "", fmt.Errorf("run id %q is not a valid directory name", runID)
	}
	return filepath.Join(m.runs, runID), nil
}

// LiveRuns lists the run directories under the runs root.
func (m *Mirrors) LiveRuns() ([]string, error) {
	entries, err := os.ReadDir(m.runs)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("checkout: list runs: %w", err)
	}
	var live []string
	for _, e := range entries {
		if e.IsDir() && runIDPattern.MatchString(e.Name()) {
			live = append(live, e.Name())
		}
	}
	return live, nil
}

func (m *Mirrors) run(ctx context.Context, dir string, extraEnv []string, args ...string) (string, error) {
	env := append(baseEnv(), extraEnv...)
	out, err := m.git(ctx, dir, env, append(append([]string{}, hardening...), args...)...)
	return strings.TrimSpace(string(out)), err
}

// Ensure creates repo's mirror on first use and fetches it otherwise. Refs
// deleted on the remote are pruned from the mirror only when no run is
// live. token, when set, authenticates HTTPS fetches and is kept off argv
// and out of every config file.
func (m *Mirrors) Ensure(ctx context.Context, repo Repo, token string) (string, error) {
	path, err := m.MirrorPath(repo)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return path, m.create(ctx, repo, path, token)
	} else if err != nil {
		return "", fmt.Errorf("checkout: stat mirror: %w", err)
	}

	got, err := m.run(ctx, path, nil, "config", "--get", "remote.origin.url")
	if err != nil {
		return "", fmt.Errorf("checkout: mirror %s: %w", repo.Name, err)
	}
	if got != repo.URL {
		return "", fmt.Errorf("checkout: mirror %s mirrors %q, not %q", repo.Name, got, repo.URL)
	}
	live, err := m.LiveRuns()
	if err != nil {
		return "", err
	}
	args := []string{"fetch", "--quiet", "--no-write-fetch-head"}
	if len(live) == 0 {
		args = append(args, "--prune")
	}
	args = append(args, "origin")
	if _, err := m.run(ctx, path, tokenEnv(token), args...); err != nil {
		return "", fmt.Errorf("checkout: fetch mirror %s: %w", repo.Name, err)
	}
	m.logger.Info("mirror fetched", zap.String("repo", repo.Name), zap.Bool("pruned", len(live) == 0))
	return path, nil
}

func (m *Mirrors) create(ctx context.Context, repo Repo, path, token string) error {
	if err := os.MkdirAll(m.root, 0o755); err != nil {
		return fmt.Errorf("checkout: create mirrors root: %w", err)
	}
	tmp := filepath.Join(m.root, ".tmp-"+repo.Name+"-"+randomSuffix())
	defer os.RemoveAll(tmp) //nolint:errcheck // best-effort removal of a failed clone; gone after the rename
	if _, err := m.run(ctx, m.root, tokenEnv(token), "clone", "--quiet", "--mirror", "--", repo.URL, tmp); err != nil {
		return fmt.Errorf("checkout: mirror %s: %w", repo.Name, err)
	}
	for _, kv := range [][2]string{{"gc.auto", "0"}, {"maintenance.auto", "false"}, {"core.logAllRefUpdates", "false"}} {
		if _, err := m.run(ctx, tmp, nil, "config", kv[0], kv[1]); err != nil {
			return fmt.Errorf("checkout: configure mirror %s: %w", repo.Name, err)
		}
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("checkout: place mirror %s: %w", repo.Name, err)
	}
	m.logger.Info("mirror created", zap.String("repo", repo.Name))
	return nil
}

// Prune removes unreachable objects from repo's mirror. It refuses with
// ErrRunsLive while any run exists, because a run's clone borrows the
// mirror's objects.
func (m *Mirrors) Prune(ctx context.Context, repo Repo) error {
	path, err := m.MirrorPath(repo)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	live, err := m.LiveRuns()
	if err != nil {
		return err
	}
	if len(live) > 0 {
		return ErrRunsLive
	}
	if _, err := m.run(ctx, path, nil, "gc", "--quiet", "--prune=now"); err != nil {
		return fmt.Errorf("checkout: prune mirror %s: %w", repo.Name, err)
	}
	return nil
}

// CloneRequest asks for one run's checkout.
type CloneRequest struct {
	Repo   Repo
	RunID  string
	Branch string // the run's branch, from BranchFor
	Base   string // branch to start from when Branch is new; empty means the mirror's HEAD
}

// Clone creates <runs>/<run>/checkout as a shared clone of repo's mirror and
// checks out the run's branch: the remote's branch when it exists, otherwise
// a new branch from Base. The mirror must exist (call Ensure first). The
// clone's origin is the mirror, which is read-only in the sandbox, so the
// agent cannot push; Publish does.
func (m *Mirrors) Clone(ctx context.Context, req CloneRequest) (string, error) {
	mirror, err := m.MirrorPath(req.Repo)
	if err != nil {
		return "", err
	}
	runDir, err := m.RunDir(req.RunID)
	if err != nil {
		return "", err
	}
	if err := ValidBranch(req.Branch); err != nil {
		return "", err
	}
	if req.Base != "" {
		if err := ValidBranch(req.Base); err != nil {
			return "", fmt.Errorf("base: %w", err)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, err := os.Stat(mirror); err != nil {
		return "", fmt.Errorf("checkout: mirror %s: %w", req.Repo.Name, err)
	}
	if err := os.MkdirAll(m.runs, 0o755); err != nil {
		return "", fmt.Errorf("checkout: create runs root: %w", err)
	}
	if err := os.Mkdir(runDir, 0o755); err != nil {
		return "", fmt.Errorf("checkout: run %s: %w", req.RunID, err)
	}
	dir := filepath.Join(runDir, CheckoutDir)
	if _, err := m.run(ctx, runDir, nil, "clone", "--quiet", "--shared", "--no-checkout", "--", mirror, dir); err != nil {
		return "", fmt.Errorf("checkout: clone %s: %w", req.Repo.Name, err)
	}

	if _, err := m.run(ctx, dir, nil, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+req.Branch+"^{commit}"); err == nil {
		_, err = m.run(ctx, dir, nil, "switch", "--quiet", "--track", "-c", req.Branch, "origin/"+req.Branch)
		if err != nil {
			return "", fmt.Errorf("checkout: switch to %s: %w", req.Branch, err)
		}
	} else {
		start := "origin/HEAD"
		if req.Base != "" {
			start = "origin/" + req.Base
		}
		if _, err := m.run(ctx, dir, nil, "switch", "--quiet", "--no-track", "-c", req.Branch, start); err != nil {
			return "", fmt.Errorf("checkout: create %s from %s: %w", req.Branch, start, err)
		}
	}
	m.logger.Info("run checkout ready", zap.String("repo", req.Repo.Name), zap.String("run_id", req.RunID), zap.String("branch", req.Branch))
	return dir, nil
}

// PublishRequest asks to push a run's branch to the repo's remote.
type PublishRequest struct {
	Repo   Repo
	RunID  string
	Branch string
	Token  string // authenticates the push; only ever in the git process's environment
}

// Publish pushes the run's branch to the remote the mirror tracks. It first
// checks that the checkout's .git still is a plain repository borrowing only
// from the mirror, fetches the branch into the mirror, then pushes from the
// mirror. The push is a fast-forward; a diverged remote branch fails.
func (m *Mirrors) Publish(ctx context.Context, req PublishRequest) error {
	mirror, err := m.MirrorPath(req.Repo)
	if err != nil {
		return err
	}
	runDir, err := m.RunDir(req.RunID)
	if err != nil {
		return err
	}
	if err := ValidBranch(req.Branch); err != nil {
		return err
	}
	gitDir := filepath.Join(runDir, CheckoutDir, ".git")
	if err := checkGitDir(gitDir, filepath.Join(mirror, "objects")); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	remote, err := m.run(ctx, mirror, nil, "config", "--get", "remote.origin.url")
	if err != nil {
		return fmt.Errorf("checkout: mirror %s: %w", req.Repo.Name, err)
	}
	if remote != req.Repo.URL {
		return fmt.Errorf("checkout: mirror %s mirrors %q, not %q", req.Repo.Name, remote, req.Repo.URL)
	}
	ref := "refs/heads/" + req.Branch
	if _, err := m.run(ctx, mirror, nil, "fetch", "--quiet", "--no-write-fetch-head", "--no-tags", "--", gitDir, "+"+ref+":"+ref); err != nil {
		return fmt.Errorf("checkout: collect %s from run %s: %w", req.Branch, req.RunID, err)
	}
	if _, err := m.run(ctx, mirror, tokenEnv(req.Token), "push", "--quiet", "--no-verify", "--", remote, ref+":"+ref); err != nil {
		return fmt.Errorf("checkout: push %s: %w", req.Branch, err)
	}
	m.logger.Info("run branch published", zap.String("repo", req.Repo.Name), zap.String("run_id", req.RunID), zap.String("branch", req.Branch))
	return nil
}

// checkGitDir refuses a checkout .git that the agent has turned into a
// pointer to another repository: .git and its objects must be real
// directories, there must be no commondir redirect, and alternates may name
// only the mirror's objects.
func checkGitDir(gitDir, mirrorObjects string) error {
	for _, p := range []string{gitDir, filepath.Join(gitDir, "objects"), filepath.Join(gitDir, "refs")} {
		fi, err := os.Lstat(p)
		if err != nil {
			return fmt.Errorf("checkout: %s: %w", p, err)
		}
		if !fi.IsDir() {
			return fmt.Errorf("checkout: %s is not a directory", p)
		}
	}
	if _, err := os.Lstat(filepath.Join(gitDir, "commondir")); err == nil {
		return fmt.Errorf("checkout: %s has a commondir redirect", gitDir)
	}
	alt := filepath.Join(gitDir, "objects", "info", "alternates")
	fi, err := os.Lstat(alt)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("checkout: %s: %w", alt, err)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("checkout: %s is not a regular file", alt)
	}
	b, err := os.ReadFile(alt)
	if err != nil {
		return fmt.Errorf("checkout: %s: %w", alt, err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if line != "" && filepath.Clean(line) != filepath.Clean(mirrorObjects) {
			return fmt.Errorf("checkout: %s borrows from %q, not the mirror", alt, line)
		}
	}
	if _, err := os.Lstat(filepath.Join(gitDir, "objects", "info", "http-alternates")); err == nil {
		return fmt.Errorf("checkout: %s has http-alternates", gitDir)
	}
	return nil
}

// Cleanup removes the run's directory, checkout included. Directories the
// agent made read-only are made writable first. A missing run is not an
// error.
func (m *Mirrors) Cleanup(runID string) error {
	runDir, err := m.RunDir(runID)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(runDir); err == nil {
		return nil
	}
	_ = filepath.WalkDir(runDir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Type()&fs.ModeSymlink == 0 {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	if err := os.RemoveAll(runDir); err != nil {
		return fmt.Errorf("checkout: remove run %s: %w", runID, err)
	}
	return nil
}

func within(parent, p string) bool {
	rel, err := filepath.Rel(parent, p)
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
}

func randomSuffix() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
