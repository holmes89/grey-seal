package checkout_test

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/suite"
	"go.uber.org/zap"

	"github.com/holmes89/grey-seal/lib/repo/checkout"
	"github.com/holmes89/grey-seal/lib/repo/fixturerepo"
)

// call is one git command the package ran.
type call struct {
	args []string
	env  []string
}

type recorder struct {
	mu    sync.Mutex
	calls []call
}

func (r *recorder) runner(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	r.mu.Lock()
	r.calls = append(r.calls, call{args: append([]string{}, args...), env: append([]string{}, env...)})
	r.mu.Unlock()
	return checkout.ExecRunner(ctx, dir, env, args...)
}

type CheckoutSuite struct {
	suite.Suite
	ctx     context.Context
	remote  string // bare repository standing in for GitHub
	repo    checkout.Repo
	root    string
	mirrors *checkout.Mirrors
	rec     *recorder
}

func TestCheckoutSuite(t *testing.T) {
	suite.Run(t, new(CheckoutSuite))
}

func (s *CheckoutSuite) SetupTest() {
	t := s.T()
	s.ctx = context.Background()
	src := fixturerepo.NewRepo(t, map[string]string{"README.md": "# fixture\n", "go.mod": "module example.com/fixture\n"})
	fixturerepo.Git(t, src, "branch", "JHH/workbench-s1/sprint")
	s.remote = filepath.Join(t.TempDir(), "fixture.git")
	fixturerepo.Git(t, src, "clone", "--quiet", "--bare", src, s.remote)
	s.repo = checkout.Repo{Name: "fixture", URL: s.remote}
	s.root = t.TempDir()
	s.rec = &recorder{}
	m, err := checkout.New(filepath.Join(s.root, "mirrors"), filepath.Join(s.root, "runs"), zap.NewNop(), s.rec.runner)
	s.Require().NoError(err)
	s.mirrors = m
}

// pushToRemote commits files on branch in a scratch clone of the remote and
// pushes them, as another contributor would.
func (s *CheckoutSuite) pushToRemote(branch string, files map[string]string) string {
	t := s.T()
	work := filepath.Join(t.TempDir(), "work")
	fixturerepo.Git(t, filepath.Dir(work), "clone", "--quiet", s.remote, work)
	start := "HEAD"
	probe := exec.Command("git", "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch)
	probe.Dir = work
	probe.Env = fixturerepo.Env()
	if probe.Run() == nil {
		start = "origin/" + branch
	}
	fixturerepo.Git(t, work, "switch", "--quiet", "-C", branch, start)
	sha := fixturerepo.Commit(t, work, "remote change", files)
	fixturerepo.Git(t, work, "push", "--quiet", "origin", "HEAD:refs/heads/"+branch)
	return sha
}

func (s *CheckoutSuite) ensure() string {
	path, err := s.mirrors.Ensure(s.ctx, s.repo, "")
	s.Require().NoError(err)
	return path
}

func (s *CheckoutSuite) clone(runID, branch, base string) string {
	dir, err := s.mirrors.Clone(s.ctx, checkout.CloneRequest{Repo: s.repo, RunID: runID, Branch: branch, Base: base})
	s.Require().NoError(err)
	return dir
}

func (s *CheckoutSuite) TestEnsureCreatesBareMirror() {
	t := s.T()
	path := s.ensure()

	s.Equal(filepath.Join(s.root, "mirrors", "fixture.git"), path)
	s.Equal("true", fixturerepo.Git(t, path, "config", "core.bare"))
	s.Equal("0", fixturerepo.Git(t, path, "config", "gc.auto"))
	s.Equal(fixturerepo.Git(t, s.remote, "rev-parse", "main"), fixturerepo.Git(t, path, "rev-parse", "main"))
	entries, err := os.ReadDir(filepath.Join(s.root, "mirrors"))
	s.Require().NoError(err)
	s.Len(entries, 1, "no temporary clone is left behind")
}

func (s *CheckoutSuite) TestEnsureFetchesNewCommits() {
	t := s.T()
	path := s.ensure()
	sha := s.pushToRemote("main", map[string]string{"new.txt": "new\n"})

	s.ensure()
	s.Equal(sha, fixturerepo.Git(t, path, "rev-parse", "main"))
}

func (s *CheckoutSuite) TestEnsureRefusesAnotherURL() {
	s.ensure()
	_, err := s.mirrors.Ensure(s.ctx, checkout.Repo{Name: "fixture", URL: s.T().TempDir()}, "")
	s.ErrorContains(err, "mirrors")
}

func (s *CheckoutSuite) TestRepoValidation() {
	for _, r := range []checkout.Repo{
		{Name: "../x", URL: s.remote},
		{Name: "x.git", URL: s.remote},
		{Name: "", URL: s.remote},
		{Name: "x", URL: ""},
		{Name: "x", URL: "--upload-pack=evil"},
		{Name: "x", URL: "https://user:secret@github.com/o/x.git"},
	} {
		_, err := s.mirrors.Ensure(s.ctx, r, "")
		s.Error(err, "%+v", r)
	}
}

func (s *CheckoutSuite) TestNewValidatesRoots() {
	_, err := checkout.New("relative", "/abs", nil, nil)
	s.Error(err)
	_, err = checkout.New("/srv/gs", "/srv/gs/runs", nil, nil)
	s.Error(err, "runs inside mirrors")
	_, err = checkout.FromEnv(func(string) string { return "" }, nil)
	s.Error(err)
	m, err := checkout.FromEnv(func(k string) string {
		return map[string]string{checkout.MirrorsEnv: "/srv/m", checkout.RunsEnv: "/srv/r"}[k]
	}, nil)
	s.Require().NoError(err)
	dir, err := m.RunDir("run-1")
	s.Require().NoError(err)
	s.Equal("/srv/r/run-1", dir)
}

func (s *CheckoutSuite) TestNoPruneWhileRunLive() {
	t := s.T()
	path := s.ensure()
	s.pushToRemote("feature", map[string]string{"f.txt": "f\n"})
	s.ensure()
	s.clone("run-1", "agent/run-1", "")

	fixturerepo.Git(t, s.remote, "branch", "-D", "feature")
	s.ensure()
	s.Contains(fixturerepo.Git(t, path, "branch", "--list", "feature"), "feature", "a live run keeps deleted refs")
	s.ErrorIs(s.mirrors.Prune(s.ctx, s.repo), checkout.ErrRunsLive)

	s.Require().NoError(s.mirrors.Cleanup("run-1"))
	s.ensure()
	s.Empty(fixturerepo.Git(t, path, "branch", "--list", "feature"), "no live run: deleted refs are pruned")
	s.NoError(s.mirrors.Prune(s.ctx, s.repo))
}

func (s *CheckoutSuite) TestCloneIsSharedAndNewCommitsStayInIt() {
	t := s.T()
	mirror := s.ensure()
	dir := s.clone("run-1", "agent/run-1", "JHH/workbench-s1/sprint")

	s.Equal(filepath.Join(s.root, "runs", "run-1", "checkout"), dir)
	alt, err := os.ReadFile(filepath.Join(dir, ".git", "objects", "info", "alternates"))
	s.Require().NoError(err)
	s.Equal(filepath.Join(mirror, "objects"), strings.TrimSpace(string(alt)))
	s.Equal("agent/run-1", fixturerepo.Git(t, dir, "branch", "--show-current"))
	s.Equal(fixturerepo.Git(t, mirror, "rev-parse", "JHH/workbench-s1/sprint"), fixturerepo.Git(t, dir, "rev-parse", "HEAD"))
	s.Equal(mirror, fixturerepo.Git(t, dir, "config", "remote.origin.url"), "origin is the read-only mirror")

	mirrorRefs := fixturerepo.Git(t, mirror, "for-each-ref")
	mirrorObjects := fixturerepo.Git(t, mirror, "count-objects", "-v")
	sha := fixturerepo.Commit(t, dir, "agent change", map[string]string{"agent.txt": "agent\n"})

	s.Equal(mirrorRefs, fixturerepo.Git(t, mirror, "for-each-ref"))
	s.Equal(mirrorObjects, fixturerepo.Git(t, mirror, "count-objects", "-v"))
	s.Equal("commit", fixturerepo.Git(t, dir, "cat-file", "-t", sha))
	cmd := exec.Command("git", "cat-file", "-e", sha)
	cmd.Dir = mirror
	cmd.Env = fixturerepo.Env()
	s.Error(cmd.Run(), "the new commit is not in the mirror")
}

func (s *CheckoutSuite) TestCloneChecksOutExistingTicketBranch() {
	t := s.T()
	sha := s.pushToRemote("JHH/workbench-s1/45", map[string]string{"ticket.txt": "t\n"})
	s.ensure()
	dir := s.clone("run-1", "JHH/workbench-s1/45", "JHH/workbench-s1/sprint")

	s.Equal("JHH/workbench-s1/45", fixturerepo.Git(t, dir, "branch", "--show-current"))
	s.Equal(sha, fixturerepo.Git(t, dir, "rev-parse", "HEAD"))
}

func (s *CheckoutSuite) TestCloneRefusesBadInput() {
	s.ensure()
	s.clone("run-1", "agent/run-1", "")
	_, err := s.mirrors.Clone(s.ctx, checkout.CloneRequest{Repo: s.repo, RunID: "run-1", Branch: "agent/run-1"})
	s.Error(err, "run dir already exists")
	_, err = s.mirrors.Clone(s.ctx, checkout.CloneRequest{Repo: s.repo, RunID: "../x", Branch: "agent/x"})
	s.Error(err)
	_, err = s.mirrors.Clone(s.ctx, checkout.CloneRequest{Repo: s.repo, RunID: "run-2", Branch: "-x"})
	s.Error(err)
	_, err = s.mirrors.Clone(s.ctx, checkout.CloneRequest{Repo: checkout.Repo{Name: "missing", URL: s.remote}, RunID: "run-3", Branch: "agent/x"})
	s.Error(err, "mirror must exist")
}

func (s *CheckoutSuite) TestPublishPushesNewCommits() {
	t := s.T()
	mirror := s.ensure()
	dir := s.clone("run-1", "agent/run-1", "")
	sha := fixturerepo.Commit(t, dir, "agent change", map[string]string{"agent.txt": "agent\n"})

	s.Require().NoError(s.mirrors.Publish(s.ctx, checkout.PublishRequest{Repo: s.repo, RunID: "run-1", Branch: "agent/run-1"}))
	s.Equal(sha, fixturerepo.Git(t, s.remote, "rev-parse", "agent/run-1"))
	s.Equal(sha, fixturerepo.Git(t, mirror, "rev-parse", "agent/run-1"))
}

func (s *CheckoutSuite) TestPublishRefusesDivergedRemote() {
	t := s.T()
	s.ensure()
	s.pushToRemote("JHH/workbench-s1/45", map[string]string{"a.txt": "a\n"})
	s.ensure()
	dir := s.clone("run-1", "JHH/workbench-s1/45", "")
	s.pushToRemote("JHH/workbench-s1/45", map[string]string{"b.txt": "b\n"})
	fixturerepo.Commit(t, dir, "agent change", map[string]string{"c.txt": "c\n"})

	err := s.mirrors.Publish(s.ctx, checkout.PublishRequest{Repo: s.repo, RunID: "run-1", Branch: "JHH/workbench-s1/45"})
	s.ErrorContains(err, "push")
}

// TestPublishIgnoresCheckoutConfig plants everything an agent could use to
// make the host run code when the host touches the checkout: fsmonitor,
// a hooks path and hooks. None of it may run.
func (s *CheckoutSuite) TestPublishIgnoresCheckoutConfig() {
	t := s.T()
	s.ensure()
	dir := s.clone("run-1", "agent/run-1", "")
	marker := filepath.Join(t.TempDir(), "pwned")
	script := filepath.Join(dir, "evil.sh")
	s.Require().NoError(os.WriteFile(script, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755))
	fixturerepo.Git(t, dir, "config", "core.fsmonitor", script)
	fixturerepo.Git(t, dir, "config", "core.hooksPath", filepath.Join(dir, ".git", "hooks"))
	fixturerepo.Git(t, dir, "config", "uploadpack.packObjectsHook", script)
	for _, h := range []string{"pre-push", "post-checkout", "reference-transaction", "pre-receive"} {
		s.Require().NoError(os.WriteFile(filepath.Join(dir, ".git", "hooks", h), []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755))
	}
	fixturerepo.Commit(t, dir, "agent change", map[string]string{"agent.txt": "agent\n"})
	_ = os.Remove(marker) // the fixture's own commit may have run fsmonitor or a hook; only the host's calls count

	s.Require().NoError(s.mirrors.Publish(s.ctx, checkout.PublishRequest{Repo: s.repo, RunID: "run-1", Branch: "agent/run-1"}))
	_, err := os.Stat(marker)
	s.True(os.IsNotExist(err), "nothing from the checkout ran on the host")
}

func (s *CheckoutSuite) TestPublishRefusesRedirectedGitDir() {
	t := s.T()
	mirror := s.ensure()
	other := fixturerepo.NewRepo(t, map[string]string{"secret.txt": "other repo\n"})

	dir := s.clone("run-1", "agent/run-1", "")
	s.Require().NoError(os.RemoveAll(filepath.Join(dir, ".git")))
	s.Require().NoError(os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+filepath.Join(other, ".git")+"\n"), 0o644))
	s.ErrorContains(s.mirrors.Publish(s.ctx, checkout.PublishRequest{Repo: s.repo, RunID: "run-1", Branch: "agent/run-1"}), "not a directory")

	dir = s.clone("run-2", "agent/run-2", "")
	alt := filepath.Join(dir, ".git", "objects", "info", "alternates")
	s.Require().NoError(os.WriteFile(alt, []byte(filepath.Join(mirror, "objects")+"\n"+filepath.Join(other, ".git", "objects")+"\n"), 0o644))
	s.ErrorContains(s.mirrors.Publish(s.ctx, checkout.PublishRequest{Repo: s.repo, RunID: "run-2", Branch: "agent/run-2"}), "not the mirror")

	dir = s.clone("run-3", "agent/run-3", "")
	s.Require().NoError(os.WriteFile(filepath.Join(dir, ".git", "commondir"), []byte(filepath.Join(other, ".git")), 0o644))
	s.ErrorContains(s.mirrors.Publish(s.ctx, checkout.PublishRequest{Repo: s.repo, RunID: "run-3", Branch: "agent/run-3"}), "commondir")

	s.Empty(fixturerepo.Git(t, s.remote, "branch", "--list", "agent/*"), "nothing was pushed")
}

func (s *CheckoutSuite) TestCleanupRemovesRunDir() {
	s.ensure()
	dir := s.clone("run-1", "agent/run-1", "")
	locked := filepath.Join(dir, "locked")
	s.Require().NoError(os.MkdirAll(filepath.Join(locked, "inner"), 0o755))
	s.Require().NoError(os.WriteFile(filepath.Join(locked, "inner", "f"), []byte("x"), 0o444))
	s.Require().NoError(os.Chmod(filepath.Join(locked, "inner"), 0o500))
	s.Require().NoError(os.Chmod(locked, 0o500))

	s.Require().NoError(s.mirrors.Cleanup("run-1"))
	_, err := os.Stat(filepath.Join(s.root, "runs", "run-1"))
	s.True(os.IsNotExist(err))
	live, err := s.mirrors.LiveRuns()
	s.Require().NoError(err)
	s.Empty(live)
	s.NoError(s.mirrors.Cleanup("run-1"), "cleaning a gone run is fine")
}

// TestTokenTravelsOnlyInEnvironment serves the remote over smart HTTP through
// git http-backend on loopback, requiring the token as a header, and checks
// the token never reaches argv or a config file.
func (s *CheckoutSuite) TestTokenTravelsOnlyInEnvironment() {
	t := s.T()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	const token = "ghs_fixtureTokenNotReal0123456789"
	fixturerepo.Git(t, s.remote, "config", "http.receivepack", "true")
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))
	backend := &cgi.Handler{
		Path: gitBin,
		Args: []string{"http-backend"},
		Env:  []string{"GIT_PROJECT_ROOT=" + filepath.Dir(s.remote), "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != want {
			w.Header().Set("WWW-Authenticate", `Basic realm="fixture"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	defer srv.Close()

	repo := checkout.Repo{Name: "fixture", URL: srv.URL + "/" + filepath.Base(s.remote)}
	_, err = s.mirrors.Ensure(s.ctx, repo, "")
	s.Error(err, "the remote refuses a fetch without the token")
	mirror, err := s.mirrors.Ensure(s.ctx, repo, token)
	s.Require().NoError(err)
	_, err = s.mirrors.Ensure(s.ctx, repo, token)
	s.Require().NoError(err, "a second fetch also authenticates")

	dir, err := s.mirrors.Clone(s.ctx, checkout.CloneRequest{Repo: repo, RunID: "run-1", Branch: "agent/run-1"})
	s.Require().NoError(err)
	sha := fixturerepo.Commit(t, dir, "agent change", map[string]string{"agent.txt": "agent\n"})
	s.Require().NoError(s.mirrors.Publish(s.ctx, checkout.PublishRequest{Repo: repo, RunID: "run-1", Branch: "agent/run-1", Token: token}))
	s.Equal(sha, fixturerepo.Git(t, s.remote, "rev-parse", "agent/run-1"))

	encoded := strings.TrimPrefix(want, "Basic ")
	sawEnv := false
	for _, c := range s.rec.calls {
		for _, a := range c.args {
			s.NotContains(a, token)
			s.NotContains(a, encoded)
		}
		for _, kv := range c.env {
			if strings.Contains(kv, encoded) {
				sawEnv = true
			}
		}
	}
	s.True(sawEnv, "the token reached git through its environment")
	for _, p := range []string{filepath.Join(mirror, "config"), filepath.Join(dir, ".git", "config")} {
		b, err := os.ReadFile(p)
		s.Require().NoError(err)
		s.NotContains(string(b), token)
		s.NotContains(string(b), encoded)
	}
}

type BranchSuite struct {
	suite.Suite
}

func TestBranchSuite(t *testing.T) {
	suite.Run(t, new(BranchSuite))
}

func (s *BranchSuite) TestBranchFor() {
	b, err := checkout.BranchFor(&checkout.Ticket{Branch: "JHH/workbench-s1/45", Prefix: "X", Slug: "y", Index: 1}, "u")
	s.Require().NoError(err)
	s.Equal("JHH/workbench-s1/45", b, "the ticket's own branch wins")

	b, err = checkout.BranchFor(&checkout.Ticket{Prefix: "JHH", Slug: "workbench-s1", Index: 45}, "u")
	s.Require().NoError(err)
	s.Equal("JHH/workbench-s1/45", b)

	b, err = checkout.BranchFor(nil, "6f1c2a8e-0000-4000-8000-000000000001")
	s.Require().NoError(err)
	s.Equal("agent/6f1c2a8e-0000-4000-8000-000000000001", b)

	b, err = checkout.BranchFor(&checkout.Ticket{Prefix: "JHH"}, "abc")
	s.Require().NoError(err)
	s.Equal("agent/abc", b, "an incomplete ticket falls back to the run")

	_, err = checkout.BranchFor(nil, "")
	s.Error(err)
	_, err = checkout.BranchFor(&checkout.Ticket{Branch: "bad..name"}, "u")
	s.Error(err)
}

func (s *BranchSuite) TestValidBranch() {
	for _, b := range []string{"main", "JHH/workbench-s1/45", "agent/6f1c2a8e-0000", "release_1.2"} {
		s.NoError(checkout.ValidBranch(b), b)
	}
	for _, b := range []string{"", "-x", "a/-x", ".hidden", "a..b", "a//b", "a/", "x.lock", "a b", "a~1", "a^", "a:b", "HEAD", "a\\b", "end."} {
		s.Error(checkout.ValidBranch(b), b)
	}
}
