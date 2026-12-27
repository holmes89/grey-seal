package fixturerepo_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"

	"github.com/holmes89/grey-seal/lib/repo/fixturerepo"
)

type FixtureRepoSuite struct {
	suite.Suite
}

func TestFixtureRepoSuite(t *testing.T) {
	suite.Run(t, new(FixtureRepoSuite))
}

func (s *FixtureRepoSuite) TestNewRepoCommitsFilesOnMain() {
	t := s.T()
	repo := fixturerepo.NewRepo(t, map[string]string{"go.mod": "module example.com/x\n", "pkg/a.go": "package pkg\n"})

	s.Equal(fixturerepo.DefaultBranch, fixturerepo.Git(t, repo, "branch", "--show-current"))
	s.Equal("", fixturerepo.Git(t, repo, "status", "--porcelain"))
	files := fixturerepo.Git(t, repo, "ls-files")
	s.Equal([]string{"go.mod", "pkg/a.go"}, strings.Split(files, "\n"))
	s.Equal("Fixture <fixture@example.invalid>", fixturerepo.Git(t, repo, "log", "-1", "--format=%an <%ae>"))
}

func (s *FixtureRepoSuite) TestNewRepoDefaultsToReadme() {
	t := s.T()
	repo := fixturerepo.NewRepo(t, nil)
	s.Equal("README.md", fixturerepo.Git(t, repo, "ls-files"))
}

func (s *FixtureRepoSuite) TestCommitIsDeterministic() {
	t := s.T()
	a := fixturerepo.NewRepo(t, map[string]string{"x.txt": "x\n"})
	b := fixturerepo.NewRepo(t, map[string]string{"x.txt": "x\n"})
	s.Equal(fixturerepo.Git(t, a, "rev-parse", "HEAD"), fixturerepo.Git(t, b, "rev-parse", "HEAD"),
		"fixed identity and dates should give identical commits")
}

func (s *FixtureRepoSuite) TestMirrorIsBareAndHasTheBranch() {
	t := s.T()
	repo := fixturerepo.NewRepo(t, nil)
	head := fixturerepo.Git(t, repo, "rev-parse", "HEAD")

	mirror := fixturerepo.NewMirror(t, repo)

	s.Equal("repo.git", filepath.Base(mirror))
	s.Equal("true", fixturerepo.Git(t, mirror, "rev-parse", "--is-bare-repository"))
	s.Equal(head, fixturerepo.Git(t, mirror, "rev-parse", "refs/heads/"+fixturerepo.DefaultBranch))
}

// A shared clone borrows the mirror's objects through alternates, and new
// commits land in the clone, not the mirror: what per-run checkouts rely on.
func (s *FixtureRepoSuite) TestSharedCloneOfMirror() {
	t := s.T()
	repo := fixturerepo.NewRepo(t, map[string]string{"a.txt": "a\n"})
	mirror := fixturerepo.NewMirror(t, repo)
	checkout := filepath.Join(t.TempDir(), "checkout")

	fixturerepo.Git(t, filepath.Dir(checkout), "clone", "--quiet", "--shared", mirror, checkout)

	alternates, err := os.ReadFile(filepath.Join(checkout, ".git", "objects", "info", "alternates"))
	s.Require().NoError(err)
	s.Contains(string(alternates), filepath.Join(mirror, "objects"))

	before := fixturerepo.Git(t, mirror, "count-objects")
	commit := fixturerepo.Commit(t, checkout, "work in the clone", map[string]string{"b.txt": "b\n"})
	s.Equal(before, fixturerepo.Git(t, mirror, "count-objects"), "the mirror must not gain objects")
	s.Equal("commit", fixturerepo.Git(t, checkout, "cat-file", "-t", commit))
}
