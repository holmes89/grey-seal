package aiderrunner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests run the real docker/aider-runner/entrypoint.sh with bash,
// against a local bare repository (the file:// mode the entrypoint already
// supports) and a fake `aider` on PATH that records its arguments and makes
// one commit. Nothing touches the network or Docker.

const entrypointPath = "../../../docker/aider-runner/entrypoint.sh"

// fakeAider stands in for aider: it records its argv (one per line) and
// commits a change, which is all the entrypoint needs from it.
const fakeAider = `#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$@" > "$AIDER_ARGS_FILE"
echo "change" > agent-change.txt
git add agent-change.txt
git commit -q -m "agent change"
`

// passingMakefile defines vet, lint and test; FAIL_TARGET makes one fail.
const passingMakefile = `.PHONY: vet lint test
vet:
	@echo vet ran >> "$(CHECK_LOG)"; test "$(FAIL_TARGET)" != vet
lint:
	@echo lint ran >> "$(CHECK_LOG)"; test "$(FAIL_TARGET)" != lint
test:
	@echo test ran >> "$(CHECK_LOG)"; test "$(FAIL_TARGET)" != test
`

type entrypointRun struct {
	t        *testing.T
	dir      string
	bare     string
	argsFile string
	checkLog string
	env      []string
}

func newEntrypointRun(t *testing.T, files map[string]string) *entrypointRun {
	t.Helper()
	for _, bin := range []string{"bash", "git", "make"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s not available: %v", bin, err)
		}
	}
	dir := t.TempDir()
	r := &entrypointRun{
		t:        t,
		dir:      dir,
		bare:     filepath.Join(dir, "origin.git"),
		argsFile: filepath.Join(dir, "aider-args"),
		checkLog: filepath.Join(dir, "checks.log"),
	}
	home := filepath.Join(dir, "home")
	bin := filepath.Join(dir, "bin")
	require.NoError(t, os.MkdirAll(home, 0o755))
	require.NoError(t, os.MkdirAll(bin, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "aider"), []byte(fakeAider), 0o755))

	r.env = []string{
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@localhost",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@localhost",
	}

	// Seed the origin: a bare repo with one commit on main holding files.
	seed := filepath.Join(dir, "seed")
	r.git("", "init", "-q", "--bare", "-b", "main", r.bare)
	r.git("", "init", "-q", "-b", "main", seed)
	for name, body := range files {
		p := filepath.Join(seed, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	}
	require.NoError(t, os.WriteFile(filepath.Join(seed, "README.md"), []byte("seed\n"), 0o644))
	r.git(seed, "add", "-A")
	r.git(seed, "commit", "-q", "-m", "seed")
	r.git(seed, "push", "-q", r.bare, "main")
	return r
}

func (r *entrypointRun) git(dir string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = r.env
	out, err := cmd.CombinedOutput()
	require.NoError(r.t, err, "git %v: %s", args, out)
	return string(out)
}

// run executes the entrypoint and returns its combined output and exit code.
func (r *entrypointRun) run(extraEnv ...string) (string, int) {
	r.t.Helper()
	cmd := exec.Command("bash", entrypointPath)
	cmd.Env = append(append([]string{}, r.env...),
		"REPO_URL=file://"+r.bare,
		"REPO_DIR="+filepath.Join(r.dir, "work"),
		"PUSH_BRANCH=agent/test",
		"TASK_DESCRIPTION=do the thing",
		"OPENAI_API_BASE=http://127.0.0.1:1",
		"OPENAI_API_KEY=unused",
		"AIDER_MODEL=test-model",
		"AIDER_ARGS_FILE="+r.argsFile,
		"CHECK_LOG="+r.checkLog,
	)
	cmd.Env = append(cmd.Env, extraEnv...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		require.True(r.t, ok, "entrypoint did not run: %v\n%s", err, out)
		return string(out), exitErr.ExitCode()
	}
	return string(out), 0
}

func (r *entrypointRun) aiderArgs() []string {
	r.t.Helper()
	b, err := os.ReadFile(r.argsFile)
	require.NoError(r.t, err)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (r *entrypointRun) pushed() bool {
	cmd := exec.Command("git", "--git-dir", r.bare, "rev-parse", "--verify", "--quiet", "refs/heads/agent/test")
	cmd.Env = r.env
	return cmd.Run() == nil
}

func (r *entrypointRun) checksRan() []string {
	b, err := os.ReadFile(r.checkLog)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(r.t, err)
	return strings.Fields(strings.ReplaceAll(string(b), " ran", ""))
}

// readArgs returns the files passed with --read, in order.
func readArgs(args []string) []string {
	var files []string
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "--read" {
			files = append(files, args[i+1])
		}
	}
	return files
}

func TestEntrypoint_PassesGuidanceFilesWithRead(t *testing.T) {
	r := newEntrypointRun(t, map[string]string{
		"AGENTS.md":           "# rules\n",
		"CLAUDE.md":           "@AGENTS.md\n",
		"docs/CONVENTIONS.md": "# conventions\n",
	})
	out, code := r.run()
	require.Equal(t, 0, code, out)
	assert.Equal(t, []string{"AGENTS.md", "CLAUDE.md", "docs/CONVENTIONS.md"}, readArgs(r.aiderArgs()))
	args := r.aiderArgs()
	assert.Equal(t, "--message", args[len(args)-2], "--read flags come before --message")
	assert.Equal(t, "do the thing", args[len(args)-1])
	assert.True(t, r.pushed())
}

func TestEntrypoint_OnlyExistingGuidanceFilesArePassed(t *testing.T) {
	r := newEntrypointRun(t, map[string]string{"AGENTS.md": "# rules\n"})
	out, code := r.run()
	require.Equal(t, 0, code, out)
	assert.Equal(t, []string{"AGENTS.md"}, readArgs(r.aiderArgs()))
}

func TestEntrypoint_NoGuidanceFilesMeansNoRead(t *testing.T) {
	r := newEntrypointRun(t, nil)
	out, code := r.run()
	require.Equal(t, 0, code, out)
	assert.Empty(t, readArgs(r.aiderArgs()))
	assert.NotContains(t, r.aiderArgs(), "--read")
	assert.True(t, r.pushed())
}

func TestEntrypoint_RunsChecksInOrderThenPushes(t *testing.T) {
	r := newEntrypointRun(t, map[string]string{"Makefile": passingMakefile})
	out, code := r.run()
	require.Equal(t, 0, code, out)
	assert.Equal(t, []string{"vet", "lint", "test"}, r.checksRan())
	assert.True(t, r.pushed())
}

func TestEntrypoint_FailingCheckBlocksPush(t *testing.T) {
	for _, target := range []string{"vet", "lint", "test"} {
		t.Run(target, func(t *testing.T) {
			r := newEntrypointRun(t, map[string]string{"Makefile": passingMakefile})
			out, code := r.run("FAIL_TARGET=" + target)
			assert.Equal(t, 3, code, out)
			assert.Contains(t, out, "aider-runner: check failed: make "+target+"; branch not pushed")
			assert.False(t, r.pushed(), "a failed check must not push the branch")
			ran := r.checksRan()
			require.NotEmpty(t, ran)
			assert.Equal(t, target, ran[len(ran)-1], "checks stop at the first failure")
		})
	}
}

func TestEntrypoint_MissingTargetsAreSkipped(t *testing.T) {
	r := newEntrypointRun(t, map[string]string{"Makefile": ".PHONY: build\nbuild:\n\t@true\n"})
	out, code := r.run()
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "no make vet target, skipping")
	assert.Contains(t, out, "no make test target, skipping")
	assert.True(t, r.pushed())
}

func TestEntrypoint_NoCommitsFails(t *testing.T) {
	r := newEntrypointRun(t, nil)
	// Replace the fake aider with one that changes nothing.
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, "bin", "aider"), []byte("#!/usr/bin/env bash\nprintf '%s\\n' \"$@\" > \"$AIDER_ARGS_FILE\"\n"), 0o755))
	out, code := r.run()
	assert.Equal(t, 1, code, out)
	assert.Contains(t, out, "aider-runner: aider made no commits")
	assert.False(t, r.pushed())
}
