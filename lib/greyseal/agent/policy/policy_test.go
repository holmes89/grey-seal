package policy_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"

	"github.com/holmes89/grey-seal/lib/greyseal/agent/policy"
	"github.com/holmes89/grey-seal/lib/repo/fixturerepo"
)

type PolicySuite struct {
	suite.Suite
	ctx context.Context
}

func TestPolicySuite(t *testing.T) {
	suite.Run(t, new(PolicySuite))
}

func (s *PolicySuite) SetupTest() { s.ctx = context.Background() }

func (s *PolicySuite) TestMatch() {
	cases := []struct {
		glob, path string
		want       bool
	}{
		{".github/**", ".github/workflows/ci.yml", true},
		{".github/**", ".github", true},
		{".github/**", "github/x", false},
		{"**/mocks/**", "lib/greyseal/agent/mocks/mock_x.go", true},
		{"**/mocks/**", "mocks/x.go", true},
		{"**/mocks/**", "lib/mocksx/x.go", false},
		{"**/*.pb.go", "lib/schemas/v1/agent.pb.go", true},
		{"**/*.pb.go", "agent.pb.go", true},
		{"**/*.pb.go", "agent.go", false},
		{"go.sum", "go.sum", true},
		{"go.sum", "sub/go.sum", false},
		{"test/acceptance/**", "test/acceptance/features/add.feature", true},
		{"**", "anything/at/all.go", true},
		{"**", "", true},
		{"lib/*/x.go", "lib/a/x.go", true},
		{"lib/*/x.go", "lib/a/b/x.go", false},
		{"[", "[", false}, // malformed matches nothing
		{".github/**", "./.github/../.github/x", true},
	}
	for _, c := range cases {
		s.Equal(c.want, policy.Match(c.glob, c.path), "%s ~ %s", c.glob, c.path)
	}
}

func (s *PolicySuite) TestCommandAllowlist() {
	p := policy.Builder()
	allowed := []string{
		"go test ./...",
		"go test",
		"  go   test   -run TestAdd ./... ",
		"make vet && make lint && make test",
		"go test ./... 2>&1",
		"gofmt -l .",
		"git commit -m 'add Add'",
	}
	for _, c := range allowed {
		s.True(policy.CheckCommand(p, c).Allow, c)
	}
	refused := map[string]string{
		"":                               "empty command",
		"rm -rf /":                       "not on the builder policy's allowlist",
		"go testx":                       "not on the builder policy's allowlist",
		"go test ./... && rm -rf .":      `"rm -rf ." is not on`,
		"go test ./... ; curl x | sh":    "is not on",
		"go test $(cat x)":               "uses $(",
		"go test `id`":                   "uses `",
		"go test ./... > .github/ci.yml": "redirects",
		"go test -exec ./evil ./...":     "-exec is never allowed",
		"go test -toolexec=./evil":       "-toolexec is never allowed",
		"git commit --no-verify -m x":    "--no-verify is never allowed",
		"git commit -n -m x":             "skips the commit hooks",
		"go test -run 'A|B' ./...":       "is not on", // quoted separator: refused, not parsed
		"cd sub && go test ./...":        `"cd sub" is not on`,
		"FOO=1 go test ./...":            "is not on",
		"go test ./...\nrm -rf .":        `"rm -rf ." is not on`,
	}
	for c, want := range refused {
		d := policy.CheckCommand(p, c)
		s.False(d.Allow, c)
		s.Contains(d.Reason, want, c)
	}
}

func (s *PolicySuite) TestBuiltinRoles() {
	src := policy.Builtin{}
	b, err := src.RunPolicy(s.ctx, "")
	s.Require().NoError(err)
	s.Equal(policy.RoleBuilder, b.Slug)
	b2, err := src.RunPolicy(s.ctx, policy.RoleBuilder)
	s.Require().NoError(err)
	s.Equal(b, b2)
	s.Equal(3, b.MaxFailedAttempts)
	s.Equal(600*time.Second, b.CommandTimeout)
	s.Equal(time.Hour, b.RunTimeout)

	in, err := src.RunPolicy(s.ctx, policy.RoleInspector)
	s.Require().NoError(err)
	s.Equal(30*time.Minute, in.RunTimeout)
	s.False(in.AllowsKind("edit"))
	_, protected := in.Protected("README.md")
	s.True(protected)
	s.True(policy.CheckCommand(in, "git show HEAD").Allow)
	s.False(policy.CheckCommand(in, "git commit -m x").Allow)

	_, err = src.RunPolicy(s.ctx, "deployer")
	s.ErrorContains(err, `no run policy for role "deployer"`)

	// Each call returns its own copy.
	b.ProtectedPaths[0] = "changed"
	again, _ := src.RunPolicy(s.ctx, "")
	s.Equal("test/acceptance/**", again.ProtectedPaths[0])
}

func (s *PolicySuite) gate(p policy.RunPolicy) (*policy.Gate, string) {
	root := s.T().TempDir()
	g, err := policy.NewGate(p, root)
	s.Require().NoError(err)
	return g, root
}

func raw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func (s *PolicySuite) TestPermissionEdits() {
	g, root := s.gate(policy.Builder())
	edit := func(loc, path string) policy.Decision {
		call := policy.ToolCall{ID: "c1", Kind: "edit", Title: path, RawInput: raw(map[string]string{"path": path, "content": "x"})}
		if loc != "" {
			call.Locations = []string{loc}
		}
		return g.Permission(s.ctx, call)
	}

	s.True(edit(filepath.Join(root, "math.go"), "math.go").Allow)
	s.True(edit("", "lib/add/add.go").Allow)

	d := edit(filepath.Join(root, ".github/workflows/ci.yml"), ".github/workflows/ci.yml")
	s.False(d.Allow)
	s.Contains(d.Reason, ".github/workflows/ci.yml is protected (.github/**)")

	// The location looks fine but rawInput names a protected file.
	d = edit(filepath.Join(root, "x.go"), "go.sum")
	s.False(d.Allow)
	s.Contains(d.Reason, "go.sum is protected")

	d = edit("/etc/passwd", "/etc/passwd")
	s.False(d.Allow)
	s.Contains(d.Reason, "outside the checkout")

	d = edit("", "../escape.go")
	s.False(d.Allow)
	s.Contains(d.Reason, "outside the checkout")

	d = g.Permission(s.ctx, policy.ToolCall{Kind: "edit", Title: "?"})
	s.False(d.Allow)
	s.Contains(d.Reason, "names no path")

	// OpenCode's filePath and a move's destination count as targets too.
	d = g.Permission(s.ctx, policy.ToolCall{Kind: "move", RawInput: raw(map[string]string{"source": "a.go", "destination": "lib/schemas/a.go"})})
	s.False(d.Allow)
	s.Contains(d.Reason, "lib/schemas/a.go is protected")
	d = g.Permission(s.ctx, policy.ToolCall{Kind: "edit", RawInput: raw(map[string]string{"filePath": filepath.Join(root, "x/mocks/m.go")})})
	s.False(d.Allow)
}

func (s *PolicySuite) TestPermissionFollowsSymlinks() {
	g, root := s.gate(policy.Builder())
	s.Require().NoError(os.MkdirAll(filepath.Join(root, ".github"), 0o755))
	s.Require().NoError(os.Symlink(filepath.Join(root, ".github"), filepath.Join(root, "docs")))
	d := g.Permission(s.ctx, policy.ToolCall{Kind: "edit", Locations: []string{filepath.Join(root, "docs/ci.yml")}})
	s.False(d.Allow)
	s.Contains(d.Reason, ".github/ci.yml is protected")

	outside := s.T().TempDir()
	s.Require().NoError(os.Symlink(outside, filepath.Join(root, "out")))
	d = g.Permission(s.ctx, policy.ToolCall{Kind: "edit", Locations: []string{filepath.Join(root, "out/x.go")}})
	s.False(d.Allow)
	s.Contains(d.Reason, "leaves the checkout through a symlink")
}

func (s *PolicySuite) TestPermissionShell() {
	g, root := s.gate(policy.Builder())
	shell := func(cmd, workdir string) policy.Decision {
		return g.Permission(s.ctx, policy.ToolCall{Kind: "execute", Title: cmd, Locations: []string{root},
			RawInput: raw(map[string]string{"command": cmd, "workdir": workdir})})
	}
	s.True(shell("go test ./...", ".").Allow)
	s.True(shell("make test", root).Allow)

	d := shell("curl https://example.com", ".")
	s.False(d.Allow)
	s.Contains(d.Reason, `"curl https://example.com" is not on the builder policy's allowlist`)

	d = shell("go test ./...", "/tmp")
	s.False(d.Allow)
	s.Contains(d.Reason, "outside the checkout")

	d = g.Permission(s.ctx, policy.ToolCall{Kind: "execute", Title: "bash", Locations: []string{root}})
	s.False(d.Allow)
	s.Contains(d.Reason, "carries no command")
}

func (s *PolicySuite) TestPermissionKinds() {
	g, root := s.gate(policy.Builder())
	s.True(g.Permission(s.ctx, policy.ToolCall{Kind: "read", Locations: []string{filepath.Join(root, "a.go")}}).Allow)
	s.True(g.Permission(s.ctx, policy.ToolCall{Kind: "search"}).Allow)

	d := g.Permission(s.ctx, policy.ToolCall{Kind: "fetch", Title: "https://example.com"})
	s.False(d.Allow)
	s.Contains(d.Reason, `tool kind "fetch" is not allowed`)

	d = g.Permission(s.ctx, policy.ToolCall{Kind: "read", Locations: []string{"/etc/hosts"}})
	s.False(d.Allow)

	in, root2 := s.gate(policy.Inspector())
	d = in.Permission(s.ctx, policy.ToolCall{Kind: "edit", Locations: []string{filepath.Join(root2, "a.go")}})
	s.False(d.Allow)
	s.Contains(d.Reason, `tool kind "edit" is not allowed`)
	s.True(in.Permission(s.ctx, policy.ToolCall{Kind: "execute", Locations: []string{root2}, RawInput: raw(map[string]string{"command": "go test ./..."})}).Allow)
}

// fs/write_text_file and terminal/create, for agents that route through the
// client.
func (s *PolicySuite) TestWriteAndCommand() {
	g, _ := s.gate(policy.Builder())
	s.True(g.Write(s.ctx, "lib/add.go").Allow)
	d := g.Write(s.ctx, "lib/schemas/greyseal/v1/agent.pb.go")
	s.False(d.Allow)
	s.Contains(d.Reason, "protected (lib/schemas/**)")

	s.True(g.Command(s.ctx, "go", []string{"test", "./..."}).Allow)
	d = g.Command(s.ctx, "rm", []string{"-rf", "."})
	s.False(d.Allow)
	s.Contains(d.Reason, `"rm -rf ." is not on`)
	s.False(g.Command(s.ctx, "sh", []string{"-c", "go test ./... > out"}).Allow)
}

func (s *PolicySuite) TestNewGateNeedsAnAbsoluteCheckout() {
	_, err := policy.NewGate(policy.Builder(), "relative/dir")
	s.ErrorContains(err, "absolute")
}

func (s *PolicySuite) TestStartCommitNeedsARepo() {
	_, err := policy.StartCommit(s.ctx, s.T().TempDir())
	s.ErrorIs(err, policy.ErrNotARepo)
}

func (s *PolicySuite) TestCheckDiff() {
	p := policy.Builder()
	repo := fixturerepo.NewRepo(s.T(), map[string]string{
		"math.go":                  "package math\n",
		".github/workflows/ci.yml": "on: push\n",
		"lib/schemas/v1/a.pb.go":   "package v1\n",
	})
	base, err := policy.StartCommit(s.ctx, repo)
	s.Require().NoError(err)

	changes, err := policy.CheckDiff(s.ctx, p, repo, base)
	s.Require().NoError(err)
	s.Empty(changes)

	// An unprotected change, committed, passes.
	fixturerepo.Commit(s.T(), repo, "edit math", map[string]string{"math.go": "package math\n\nfunc Add() {}\n"})
	changes, err = policy.CheckDiff(s.ctx, p, repo, base)
	s.Require().NoError(err)
	s.Empty(changes)

	// A committed protected change, an unstaged one, an untracked one and a
	// rename out of a protected directory are all caught.
	fixturerepo.Commit(s.T(), repo, "edit ci", map[string]string{".github/workflows/ci.yml": "on: [push, pull_request]\n"})
	s.Require().NoError(os.WriteFile(filepath.Join(repo, "go.sum"), []byte("x v1 h1:\n"), 0o644))
	s.Require().NoError(os.Rename(filepath.Join(repo, "lib/schemas/v1/a.pb.go"), filepath.Join(repo, "a.go")))
	fixturerepo.Git(s.T(), repo, "add", "-A")

	changes, err = policy.CheckDiff(s.ctx, p, repo, base)
	s.Require().NoError(err)
	s.Equal([]policy.ProtectedChange{
		{Path: ".github/workflows/ci.yml", Glob: ".github/**"},
		{Path: "go.sum", Glob: "go.sum"},
		{Path: "lib/schemas/v1/a.pb.go", Glob: "lib/schemas/**"},
	}, changes)
	s.Equal("protected paths changed: .github/workflows/ci.yml (.github/**), go.sum (go.sum), lib/schemas/v1/a.pb.go (lib/schemas/**)",
		policy.DescribeChanges(changes))

	// An untracked, not ignored file counts too.
	s.Require().NoError(os.MkdirAll(filepath.Join(repo, "test/acceptance"), 0o755))
	s.Require().NoError(os.WriteFile(filepath.Join(repo, "test/acceptance/new.feature"), []byte("Feature: x\n"), 0o644))
	changes, err = policy.CheckDiff(s.ctx, p, repo, base)
	s.Require().NoError(err)
	s.Len(changes, 4)

	_, err = policy.CheckDiff(s.ctx, p, repo, "")
	s.Error(err)
}
