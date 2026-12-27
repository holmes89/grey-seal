package sandbox_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/holmes89/grey-seal/lib/repo/sandbox"
	"github.com/stretchr/testify/suite"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

const secretValue = "ghp_not-a-real-token-but-shaped-like-one"

type SpecSuite struct {
	suite.Suite
	spec sandbox.Spec
}

func (s *SpecSuite) SetupTest() {
	layout, err := sandbox.NewLayout("/srv/greyseal/runs", "run-1")
	s.Require().NoError(err)
	s.spec = sandbox.Spec{
		Image:   "greyseal-agent:0.1.0",
		RunID:   "run-1",
		Layout:  layout,
		Mirror:  "/srv/greyseal/mirrors/grey-seal.git",
		User:    sandbox.User{UID: 1000, GID: 1000, Home: "/home/agent"},
		Network: "none",
		Env:     map[string]string{"OPENCODE_LOG_LEVEL": "info"},
		Secrets: []string{"GITHUB_TOKEN", "LITELLM_API_KEY"},
	}
}

func (s *SpecSuite) TestMountTableForSampleRun() {
	s.Equal([]sandbox.Mount{
		{Source: "/srv/greyseal/runs/run-1/checkout", Target: "/srv/greyseal/runs/run-1/checkout", Purpose: "checkout"},
		{Source: "/srv/greyseal/mirrors/grey-seal.git", Target: "/srv/greyseal/mirrors/grey-seal.git", ReadOnly: true, Purpose: "mirror"},
		{Source: "/srv/greyseal/runs/run-1/harness", Target: "/greyseal/harness", Purpose: "harness"},
		{Source: "/srv/greyseal/runs/run-1/config", Target: "/home/agent/.config/opencode", ReadOnly: true, Purpose: "config"},
		{Source: "/srv/greyseal/runs/run-1/gitconfig", Target: "/home/agent/.gitconfig", ReadOnly: true, Purpose: "gitconfig"},
	}, s.spec.Mounts())
}

func (s *SpecSuite) TestRunArgs() {
	args, err := s.spec.RunArgs()
	s.Require().NoError(err)
	joined := strings.Join(args, " ")

	for _, want := range []string{
		"run --rm -i --init",
		"--read-only",
		"--tmpfs /tmp:rw,nosuid,nodev,size=512m",
		"--cap-drop ALL",
		"--user 1000:1000",
		"--workdir /srv/greyseal/runs/run-1/checkout",
		"--network none",
		"--label io.greyseal.run=run-1",
		"--mount type=bind,src=/srv/greyseal/runs/run-1/checkout,dst=/srv/greyseal/runs/run-1/checkout ",
		"--mount type=bind,src=/srv/greyseal/mirrors/grey-seal.git,dst=/srv/greyseal/mirrors/grey-seal.git,readonly",
		"--mount type=bind,src=/srv/greyseal/runs/run-1/harness,dst=/greyseal/harness ",
		"--mount type=bind,src=/srv/greyseal/runs/run-1/config,dst=/home/agent/.config/opencode,readonly",
		"--mount type=bind,src=/srv/greyseal/runs/run-1/gitconfig,dst=/home/agent/.gitconfig,readonly",
		"-e HOME=/home/agent",
		"-e XDG_DATA_HOME=/greyseal/harness/data",
		"-e GOCACHE=/greyseal/harness/cache/go-build",
		"-e TMPDIR=/greyseal/harness/tmp",
		"-e OPENCODE_LOG_LEVEL=info",
		"-e GITHUB_TOKEN -e LITELLM_API_KEY greyseal-agent:0.1.0",
	} {
		s.Contains(joined, want)
	}
	s.Equal(5, strings.Count(joined, "--mount "), "exactly the five documented mounts")
	s.NotContains(joined, "no-new-privileges")
	s.Equal("greyseal-agent:0.1.0", args[len(args)-1], "no command override: image default (opencode acp)")
}

func (s *SpecSuite) TestCommandKeepsSecretsOffArgv() {
	cmd, err := s.spec.Command(context.Background(), map[string]string{
		"GITHUB_TOKEN": secretValue, "LITELLM_API_KEY": "sk-also-not-real",
	})
	s.Require().NoError(err)
	s.Equal("docker", filepath.Base(cmd.Path))
	for _, a := range cmd.Args {
		s.NotContains(a, secretValue)
		s.NotContains(a, "sk-also-not-real")
	}
	s.Contains(cmd.Env, "GITHUB_TOKEN="+secretValue)
	for _, e := range cmd.Env {
		name := strings.SplitN(e, "=", 2)[0]
		s.Contains([]string{"PATH", "HOME", "XDG_RUNTIME_DIR", "DOCKER_HOST", "DOCKER_CONFIG", "DOCKER_CONTEXT", "CONTAINER_HOST", "GITHUB_TOKEN", "LITELLM_API_KEY"}, name,
			"only the runtime's own env and declared secrets reach the runtime process")
	}
}

func (s *SpecSuite) TestCommandRequiresExactlyTheDeclaredSecrets() {
	_, err := s.spec.Command(context.Background(), map[string]string{"GITHUB_TOKEN": "x"})
	s.ErrorContains(err, "LITELLM_API_KEY has no value")

	_, err = s.spec.Command(context.Background(), map[string]string{"GITHUB_TOKEN": "x", "LITELLM_API_KEY": "y", "AWS_SECRET": "z"})
	s.ErrorContains(err, "AWS_SECRET is not declared")
}

func (s *SpecSuite) TestLogFieldsCarryNoSecretValues() {
	core, logs := observer.New(zap.InfoLevel)
	zap.New(core).Info("sandbox", s.spec.LogFields()...)
	s.Require().Equal(1, logs.Len())
	fields := logs.All()[0].ContextMap()
	s.Len(fields["mounts"], 5)
	s.ElementsMatch([]any{"GITHUB_TOKEN", "LITELLM_API_KEY"}, fields["secret_names"])
}

func (s *SpecSuite) TestValidateRejectsUnsafeSpecs() {
	cases := map[string]func(*sandbox.Spec){
		"mirror inside run dir": func(sp *sandbox.Spec) { sp.Mirror = sp.Layout.Root + "/mirror.git" },
		"home mounted":          func(sp *sandbox.Spec) { sp.Mirror = "/home/agent" },
		"ancestor of home":      func(sp *sandbox.Spec) { sp.Mirror = "/home" },
		"root user":             func(sp *sandbox.Spec) { sp.User.UID = 0 },
		"relative mirror":       func(sp *sandbox.Spec) { sp.Mirror = "mirrors/x.git" },
		"comma in path":         func(sp *sandbox.Spec) { sp.Mirror = "/srv/a,b.git" },
		"secret also plain env": func(sp *sandbox.Spec) { sp.Env["GITHUB_TOKEN"] = "x" },
		"override HOME":         func(sp *sandbox.Spec) { sp.Env["HOME"] = "/" },
		"bad secret name":       func(sp *sandbox.Spec) { sp.Secrets = append(sp.Secrets, "A=B") },
		"no image":              func(sp *sandbox.Spec) { sp.Image = "" },
		"unknown runtime":       func(sp *sandbox.Spec) { sp.Runtime = "lxc" },
	}
	for name, mutate := range cases {
		s.Run(name, func() {
			sp := s.spec
			sp.Env = map[string]string{"OPENCODE_LOG_LEVEL": "info"}
			sp.Secrets = append([]string(nil), s.spec.Secrets...)
			mutate(&sp)
			s.Error(sp.Validate())
			_, err := sp.RunArgs()
			s.Error(err)
		})
	}
	s.NoError(s.spec.Validate())
}

func (s *SpecSuite) TestNewLayoutRejectsBadIDs() {
	for _, id := range []string{"", "../x", "a/b", ".hidden"} {
		_, err := sandbox.NewLayout("/srv/runs", id)
		s.Error(err, id)
	}
	_, err := sandbox.NewLayout("relative", "run-1")
	s.Error(err)
}

func (s *SpecSuite) TestPrepareWritesLayout() {
	root := s.T().TempDir()
	layout, err := sandbox.NewLayout(root, "run-2")
	s.Require().NoError(err)
	s.Require().NoError(sandbox.Prepare(layout,
		sandbox.GitIdentity{Name: `grey "seal" agent`, Email: "agent@example.invalid"},
		map[string][]byte{"opencode.json": []byte(`{"provider":{}}`)}))

	for _, d := range []string{"data", "state", "cache", "tmp", "go"} {
		s.DirExists(filepath.Join(layout.Harness(), d))
	}
	body, err := os.ReadFile(filepath.Join(layout.Config(), "opencode.json"))
	s.Require().NoError(err)
	s.JSONEq(`{"provider":{}}`, string(body))

	gc, err := os.ReadFile(layout.GitConfig())
	s.Require().NoError(err)
	s.Contains(string(gc), "\thooksPath = /etc/greyseal-agent/empty-hooks\n")
	s.Contains(string(gc), `name = "grey \"seal\" agent"`)
	s.NoDirExists(layout.Checkout(), "the checkout is the shared clone's job")

	s.Error(sandbox.Prepare(layout, sandbox.GitIdentity{Name: "a", Email: "b"}, map[string][]byte{"../x": nil}))
}

func (s *SpecSuite) TestRenderGitConfigRefusesInjection() {
	_, err := sandbox.RenderGitConfig(sandbox.GitIdentity{Name: "a\n[core]\n\thooksPath = /tmp", Email: "e@x"})
	s.Error(err)
	_, err = sandbox.RenderGitConfig(sandbox.GitIdentity{Name: "", Email: "e@x"})
	s.Error(err)
}

func TestSpecSuite(t *testing.T) {
	suite.Run(t, new(SpecSuite))
}

type LimiterSuite struct {
	suite.Suite
}

func (s *LimiterSuite) TestMaxRunsFromEnv() {
	env := func(v string) func(string) string { return func(string) string { return v } }
	n, err := sandbox.MaxRunsFromEnv(env(""))
	s.NoError(err)
	s.Equal(1, n, "one run at a time by default")
	n, err = sandbox.MaxRunsFromEnv(env("3"))
	s.NoError(err)
	s.Equal(3, n)
	for _, bad := range []string{"0", "-1", "two"} {
		_, err = sandbox.MaxRunsFromEnv(env(bad))
		s.Error(err, bad)
	}
}

func (s *LimiterSuite) TestOneRunAtATime() {
	l := sandbox.NewLimiter(1)
	release, err := l.Acquire(context.Background())
	s.Require().NoError(err)

	_, ok := l.TryAcquire()
	s.False(ok, "second run must wait")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = l.Acquire(ctx)
	s.ErrorIs(err, context.DeadlineExceeded)

	release()
	release() // idempotent
	r2, ok := l.TryAcquire()
	s.True(ok)
	_, ok = l.TryAcquire()
	s.False(ok, "a double release must not free two slots")
	r2()
}

func (s *LimiterSuite) TestRaisedLimit() {
	l := sandbox.NewLimiter(2)
	s.Equal(2, l.Cap())
	r1, ok1 := l.TryAcquire()
	r2, ok2 := l.TryAcquire()
	_, ok3 := l.TryAcquire()
	s.True(ok1)
	s.True(ok2)
	s.False(ok3)
	r1()
	r2()
}

func TestLimiterSuite(t *testing.T) {
	suite.Run(t, new(LimiterSuite))
}
