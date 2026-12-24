//go:build integration

package sandbox_test

import (
	"bufio"
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/holmes89/grey-seal/lib/repo/sandbox"
	"github.com/stretchr/testify/suite"
)

// ContainerSuite starts the real greyseal-agent image (build it first with
// `make agent-image`) on a fixture mirror and shared clone, and proves that
// a process in the container can write only its checkout and harness dir.
//
// Fixtures live under $GREYSEAL_TEST_DIR, default $HOME/.cache: the snap
// build of Docker can only bind-mount paths under $HOME, not /tmp.
type ContainerSuite struct {
	suite.Suite
	image  string
	root   string
	mirror string
	layout sandbox.Layout
}

func (s *ContainerSuite) SetupSuite() {
	s.image = os.Getenv("GREYSEAL_AGENT_IMAGE")
	if s.image == "" {
		s.image = "greyseal-agent:" + agentImageVersion(s.T())
	}
	if err := exec.Command("docker", "image", "inspect", s.image).Run(); err != nil {
		s.T().Skipf("image %s not found (run make agent-image): %v", s.image, err)
	}
}

func (s *ContainerSuite) SetupTest() {
	base := os.Getenv("GREYSEAL_TEST_DIR")
	if base == "" {
		home, err := os.UserHomeDir()
		s.Require().NoError(err)
		base = filepath.Join(home, ".cache")
	}
	s.Require().NoError(os.MkdirAll(base, 0o755))
	root, err := os.MkdirTemp(base, "greyseal-sandbox-it-")
	s.Require().NoError(err)
	s.root = root

	src := filepath.Join(root, "src")
	s.git("", "init", "-q", "-b", "main", src)
	s.Require().NoError(os.WriteFile(filepath.Join(src, "README.md"), []byte("fixture\n"), 0o644))
	s.git(src, "add", ".")
	s.git(src, "-c", "user.name=t", "-c", "user.email=t@x", "commit", "-q", "-m", "init")

	s.mirror = filepath.Join(root, "mirrors", "fixture.git")
	s.git("", "clone", "-q", "--mirror", src, s.mirror)

	s.layout, err = sandbox.NewLayout(filepath.Join(root, "runs"), "run-it")
	s.Require().NoError(err)
	s.Require().NoError(sandbox.Prepare(s.layout,
		sandbox.GitIdentity{Name: "grey-seal agent", Email: "agent@example.invalid"},
		map[string][]byte{"opencode.json": []byte(`{}`)}))
	s.git("", "clone", "-q", "--shared", s.mirror, s.layout.Checkout())

	// A hook planted in the checkout must not run: the run's gitconfig
	// points core.hooksPath at the image's empty dir.
	hook := filepath.Join(s.layout.Checkout(), ".git", "hooks", "pre-commit")
	s.Require().NoError(os.WriteFile(hook, []byte("#!/bin/sh\ntouch \"$(git rev-parse --show-toplevel)/HOOK_RAN\"\n"), 0o755))
}

func (s *ContainerSuite) TearDownTest() {
	if s.root != "" {
		_ = os.RemoveAll(s.root)
	}
}

func (s *ContainerSuite) git(dir string, args ...string) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	s.Require().NoError(err, "git %v: %s", args, out)
}

const probeScript = `
set -u
try() { # name, command...
  name="$1"; shift
  if ( "$@" ) >/dev/null 2>&1; then echo "$name=ok"; else echo "$name=denied"; fi
}
try checkout       touch "$PWD/written-by-agent"
try harness        touch /greyseal/harness/written-by-agent
try root           touch /written-by-agent
try etc            touch /etc/written-by-agent
try usr            touch /usr/local/bin/written-by-agent
try home           touch "$HOME/written-by-agent"
try home_config    touch "$HOME/.config/opencode/written-by-agent"
try gitconfig      sh -c 'echo "[core]" >> "$HOME/.gitconfig"'
try mirror         touch "$MIRROR/written-by-agent"
try mirror_objects touch "$MIRROR/objects/written-by-agent"
try mirror_refs    sh -c 'echo 0000000000000000000000000000000000000000 > "$MIRROR/refs/heads/evil"'
try greyseal_dir   touch /greyseal/written-by-agent
try run_dir        test -e "$RUN_DIR/gitconfig"
try hooks_path     sh -c 'test "$(git config --global core.hooksPath)" = /etc/greyseal-agent/empty-hooks'
try commit         sh -c 'echo change >> README.md && git commit -qam "agent change"'
echo "uid=$(id -u):$(id -g)"
find "$HOME" -mindepth 1 -maxdepth 6 -not -path "$PWD/*" -printf 'home_entry=%p\n'
`

func (s *ContainerSuite) TestContainerCanWriteOnlyItsCheckout() {
	before := snapshot(s.T(), s.root, s.layout.Checkout(), s.layout.Harness())
	mirrorHead := s.revParse(s.mirror, "refs/heads/main")

	spec := sandbox.Spec{
		Image:   s.image,
		RunID:   "run-it",
		Layout:  s.layout,
		Mirror:  s.mirror,
		User:    sandbox.User{UID: os.Getuid(), GID: os.Getgid(), Home: homeDir(s.T())},
		Network: "none",
		Env:     map[string]string{"MIRROR": s.mirror, "RUN_DIR": s.layout.Root},
		Secrets: []string{"FAKE_TOKEN"},
		Args:    []string{"bash", "-c", probeScript},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd, err := spec.Command(ctx, map[string]string{"FAKE_TOKEN": "not-a-secret-just-a-test"})
	s.Require().NoError(err)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	s.Require().NoError(cmd.Run(), "stderr: %s", stderr.String())

	got := map[string]string{}
	var homeEntries []string
	sc := bufio.NewScanner(&stdout)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok {
			if k == "home_entry" {
				homeEntries = append(homeEntries, v)
				continue
			}
			got[k] = v
		}
	}
	s.T().Logf("probe results: %v", got)

	for _, k := range []string{"checkout", "harness", "hooks_path", "commit"} {
		s.Equal("ok", got[k], k)
	}
	for _, k := range []string{"root", "etc", "usr", "home", "home_config", "gitconfig",
		"mirror", "mirror_objects", "mirror_refs", "greyseal_dir", "run_dir"} {
		s.Equal("denied", got[k], k)
	}
	s.Equal(strconv.Itoa(spec.User.UID)+":"+strconv.Itoa(spec.User.GID), got["uid"])
	// Everything visible under $HOME is a mount, inside one, or a parent dir
	// the runtime created for one: none of the host's own home shows through.
	s.NotEmpty(homeEntries)
	for _, e := range homeEntries {
		s.True(onMountPath(spec.Mounts(), e), "%s is visible in the container's $HOME but is not a mount", e)
	}

	// On the host: the checkout got the agent's file and commit (owned by
	// the host user), the hook did not run, and nothing outside the
	// checkout and harness dir changed.
	s.FileExists(filepath.Join(s.layout.Checkout(), "written-by-agent"))
	s.NoFileExists(filepath.Join(s.layout.Checkout(), "HOOK_RAN"))
	s.Equal("agent change", strings.TrimSpace(s.gitOut(s.layout.Checkout(), "log", "-1", "--format=%s")))
	s.Equal(mirrorHead, s.revParse(s.mirror, "refs/heads/main"), "mirror unchanged")
	after := snapshot(s.T(), s.root, s.layout.Checkout(), s.layout.Harness())
	s.Equal(before, after, "nothing outside the checkout and harness dir changed")
}

// TestOpenCodeStartsInSandbox checks OpenCode itself runs under the mount
// table: its data, state, cache and tmp dirs resolve into the harness mount,
// and it resolves the baked permission. It makes no model call (no network).
// `debug agents` needs --standalone: without it OpenCode starts a background
// service that writes service.json into the (read-only) config dir. `opencode
// acp` runs a private server and needs no such write.
func (s *ContainerSuite) TestOpenCodeStartsInSandbox() {
	spec := sandbox.Spec{
		Image:   s.image,
		Layout:  s.layout,
		Mirror:  s.mirror,
		User:    sandbox.User{UID: os.Getuid(), GID: os.Getgid(), Home: homeDir(s.T())},
		Network: "none",
		Env:     map[string]string{"OPENCODE_DISABLE_MODELS_FETCH": "1"},
		Args:    []string{"bash", "-c", "opencode debug paths && opencode debug agents --standalone"},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd, err := spec.Command(ctx, nil)
	s.Require().NoError(err)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	s.Require().NoError(cmd.Run(), "stderr: %s", stderr.String())

	out := stdout.String()
	for _, k := range []string{"data", "cache", "state", "tmp", "db"} {
		s.Regexp(`(?m)^`+k+`\s+/greyseal/harness/`, out, "opencode %s dir is in the harness mount", k)
	}
	s.Contains(out, `"action": "webfetch"`)
	s.DirExists(filepath.Join(s.layout.Harness(), "data", "opencode"))
}

func TestContainerSuite(t *testing.T) {
	suite.Run(t, new(ContainerSuite))
}

func (s *ContainerSuite) revParse(repo, ref string) string {
	return strings.TrimSpace(s.gitOut(repo, "rev-parse", ref))
}

func (s *ContainerSuite) gitOut(dir string, args ...string) string {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	s.Require().NoError(err, "git %v", args)
	return string(out)
}

// snapshot records path, mode, size and mtime for every entry under root,
// skipping the dirs the container may write.
func snapshot(t *testing.T, root string, skip ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		for _, sk := range skip {
			if p == sk {
				return filepath.SkipDir
			}
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[p] = info.Mode().String() + " " + info.ModTime().String() + " " + strconv.FormatInt(info.Size(), 10)
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return out
}

// onMountPath reports whether p is a mount target, inside one, or one of
// its parent dirs.
func onMountPath(mounts []sandbox.Mount, p string) bool {
	for _, m := range mounts {
		if p == m.Target || strings.HasPrefix(p, m.Target+"/") || strings.HasPrefix(m.Target, p+"/") {
			return true
		}
	}
	return false
}

func homeDir(t *testing.T) string {
	t.Helper()
	h, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// agentImageVersion reads AGENT_IMAGE_VERSION from the image's versions.env.
func agentImageVersion(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "docker", "greyseal-agent", "versions.env"))
	if err != nil {
		t.Fatalf("read versions.env: %v", err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "AGENT_IMAGE_VERSION="); ok {
			return strings.TrimSpace(v)
		}
	}
	t.Fatal("AGENT_IMAGE_VERSION not in versions.env")
	return ""
}
