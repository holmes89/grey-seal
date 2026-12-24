package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"go.uber.org/zap"
)

// Mount purposes, used in logs and in the mount table.
const (
	PurposeCheckout  = "checkout"
	PurposeMirror    = "mirror"
	PurposeHarness   = "harness"
	PurposeConfig    = "config"
	PurposeGitConfig = "gitconfig"
)

const (
	defaultRuntime = "docker"
	defaultTmpSize = "512m"
	defaultPids    = 1024
)

var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// User is the identity the greyseal-agent image was built with: the host's
// user ID, group ID and home path (make agent-image).
type User struct {
	UID  int
	GID  int
	Home string
}

// Mount is one bind mount of the run's container.
type Mount struct {
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only"`
	Purpose  string `json:"purpose"`
}

// Spec is everything needed to start one run's container. It renders to a
// `docker run` (or `podman run`) argument list; see RunArgs.
type Spec struct {
	// Image is the greyseal-agent image, e.g. greyseal-agent:0.1.0.
	Image string
	// Runtime is the container CLI: "docker" (default) or "podman".
	Runtime string
	// Name is the container name; empty lets the runtime pick one.
	Name string
	// RunID labels the container (io.greyseal.run) so it can be found later.
	RunID string
	// Layout is the run's directory under $GREYSEAL_RUNS.
	Layout Layout
	// Mirror is the host path of the bare mirror the checkout borrows
	// objects from. It is mounted read-only at the same path so the clone's
	// objects/info/alternates resolves inside the container.
	Mirror string
	// User must match the image's build args.
	User User
	// Network is passed as --network when set (e.g. "none" or a compose
	// network); empty uses the runtime's default.
	Network string
	// Env holds non-secret environment variables. They appear on the
	// runtime's command line, so never put a secret here.
	Env map[string]string
	// Secrets names the environment variables whose values are secret.
	// Only the names reach the command line (`-e NAME`); Command passes the
	// values in the runtime process's environment, so they never reach
	// argv, a mount or a log.
	Secrets []string
	// Args overrides the image's command (default `opencode acp`).
	Args []string
	// TmpSize caps the in-memory /tmp (default 512m).
	TmpSize string
	// NoNewPrivileges adds --security-opt no-new-privileges. Off by default:
	// the snap Docker on holmes-server refuses to exec any process with it
	// set. The image has no setuid or setgid binaries either way.
	NoNewPrivileges bool
}

// Validate checks the spec is complete and its mounts are safe: absolute,
// distinct paths, the mirror outside the run dir, and no mount of $HOME or
// of a directory that contains it.
func (s Spec) Validate() error {
	var errs []error
	if s.Image == "" {
		errs = append(errs, errors.New("image is required"))
	}
	if s.Runtime != "" && s.Runtime != "docker" && s.Runtime != "podman" {
		errs = append(errs, fmt.Errorf("runtime %q is not docker or podman", s.Runtime))
	}
	if s.Layout.Root == "" || !filepath.IsAbs(s.Layout.Root) {
		errs = append(errs, fmt.Errorf("run layout root %q is not absolute", s.Layout.Root))
	}
	if s.Mirror == "" || !filepath.IsAbs(s.Mirror) {
		errs = append(errs, fmt.Errorf("mirror %q is not absolute", s.Mirror))
	} else if s.Layout.Root != "" && within(s.Layout.Root, s.Mirror) {
		errs = append(errs, fmt.Errorf("mirror %q must be outside the run dir", s.Mirror))
	}
	if s.User.UID <= 0 || s.User.GID <= 0 {
		errs = append(errs, fmt.Errorf("user %d:%d must be a non-root host user", s.User.UID, s.User.GID))
	}
	if s.User.Home == "" || !filepath.IsAbs(s.User.Home) {
		errs = append(errs, fmt.Errorf("user home %q is not absolute", s.User.Home))
	}
	if s.RunID != "" && !runIDPattern.MatchString(s.RunID) {
		errs = append(errs, fmt.Errorf("run id %q is not valid", s.RunID))
	}
	for _, m := range s.Mounts() {
		if strings.ContainsAny(m.Source+m.Target, ",\n\x00") {
			errs = append(errs, fmt.Errorf("%s mount path contains a comma or control character", m.Purpose))
		}
		for _, home := range homes(s.User.Home) {
			if within(m.Source, home) {
				errs = append(errs, fmt.Errorf("%s mount %q would expose home dir %q", m.Purpose, m.Source, home))
			}
		}
	}
	seen := map[string]bool{}
	for k := range s.Env {
		if !envNamePattern.MatchString(k) {
			errs = append(errs, fmt.Errorf("env name %q is not valid", k))
		}
		seen[k] = true
	}
	for _, k := range s.Secrets {
		if !envNamePattern.MatchString(k) {
			errs = append(errs, fmt.Errorf("secret name %q is not valid", k))
		}
		if seen[k] {
			errs = append(errs, fmt.Errorf("%s is both a secret and a plain env var", k))
		}
		seen[k] = true
	}
	for k := range s.baseEnv() {
		if _, ok := s.Env[k]; ok {
			errs = append(errs, fmt.Errorf("env %s is set by the sandbox and cannot be overridden", k))
		}
	}
	return errors.Join(errs...)
}

// homes returns the container user's home and, when it differs, the home of
// the process building the spec: neither may be mounted.
func homes(userHome string) []string {
	out := []string{}
	if userHome != "" {
		out = append(out, filepath.Clean(userHome))
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" && filepath.Clean(h) != filepath.Clean(userHome) {
		out = append(out, filepath.Clean(h))
	}
	return out
}

// within reports whether path is dir or inside it.
func within(dir, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, "../")))
}

// Mounts is the run's mount table, in a fixed order. Nothing else from the
// host is visible in the container.
func (s Spec) Mounts() []Mount {
	home := filepath.Clean(s.User.Home)
	return []Mount{
		{Source: s.Layout.Checkout(), Target: s.Layout.Checkout(), Purpose: PurposeCheckout},
		{Source: filepath.Clean(s.Mirror), Target: filepath.Clean(s.Mirror), ReadOnly: true, Purpose: PurposeMirror},
		{Source: s.Layout.Harness(), Target: HarnessTarget, Purpose: PurposeHarness},
		{Source: s.Layout.Config(), Target: filepath.Join(home, ".config", "opencode"), ReadOnly: true, Purpose: PurposeConfig},
		{Source: s.Layout.GitConfig(), Target: filepath.Join(home, ".gitconfig"), ReadOnly: true, Purpose: PurposeGitConfig},
	}
}

// LogFields describes the container for a log line: image, mounts and the
// names (never the values) of its secrets.
func (s Spec) LogFields() []zap.Field {
	mounts := make([]string, 0, 5)
	for _, m := range s.Mounts() {
		mode := "rw"
		if m.ReadOnly {
			mode = "ro"
		}
		mounts = append(mounts, fmt.Sprintf("%s:%s→%s:%s", m.Purpose, m.Source, m.Target, mode))
	}
	secrets := append([]string(nil), s.Secrets...)
	sort.Strings(secrets)
	return []zap.Field{
		zap.String("image", s.Image),
		zap.String("run_id", s.RunID),
		zap.Strings("mounts", mounts),
		zap.Strings("secret_names", secrets),
	}
}

// baseEnv routes every path the harness and toolchain write to into the
// harness mount, so the only host-visible writes are the checkout and the
// harness dir. $HOME stays the image's read-only, empty home.
func (s Spec) baseEnv() map[string]string {
	h := HarnessTarget
	return map[string]string{
		"HOME":             filepath.Clean(s.User.Home),
		"XDG_CONFIG_HOME":  filepath.Join(filepath.Clean(s.User.Home), ".config"),
		"XDG_DATA_HOME":    h + "/data",
		"XDG_STATE_HOME":   h + "/state",
		"XDG_CACHE_HOME":   h + "/cache",
		"TMPDIR":           h + "/tmp",
		"GOPATH":           h + "/go",
		"GOMODCACHE":       h + "/go/pkg/mod",
		"GOCACHE":          h + "/cache/go-build",
		"npm_config_cache": h + "/cache/npm",
	}
}

// RunArgs renders the container runtime's arguments (without the runtime
// binary itself). Secret values never appear in them.
func (s Spec) RunArgs() ([]string, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	tmp := s.TmpSize
	if tmp == "" {
		tmp = defaultTmpSize
	}
	args := []string{
		"run", "--rm", "-i", "--init",
		"--read-only",
		"--tmpfs", "/tmp:rw,nosuid,nodev,size=" + tmp,
		"--cap-drop", "ALL",
		"--pids-limit", strconv.Itoa(defaultPids),
		"--user", fmt.Sprintf("%d:%d", s.User.UID, s.User.GID),
		"--workdir", s.Layout.Checkout(),
	}
	if s.NoNewPrivileges {
		args = append(args, "--security-opt", "no-new-privileges")
	}
	if s.Name != "" {
		args = append(args, "--name", s.Name)
	}
	if s.RunID != "" {
		args = append(args, "--label", "io.greyseal.run="+s.RunID)
	}
	if s.Network != "" {
		args = append(args, "--network", s.Network)
	}
	for _, m := range s.Mounts() {
		spec := "type=bind,src=" + m.Source + ",dst=" + m.Target
		if m.ReadOnly {
			spec += ",readonly"
		}
		args = append(args, "--mount", spec)
	}
	env := s.baseEnv()
	for k, v := range s.Env {
		env[k] = v
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "-e", k+"="+env[k])
	}
	secrets := append([]string(nil), s.Secrets...)
	sort.Strings(secrets)
	for _, k := range secrets {
		args = append(args, "-e", k) // value comes from the runtime process env
	}
	args = append(args, s.Image)
	return append(args, s.Args...), nil
}

// runtimeEnv is what the container CLI process itself needs from the host
// environment. Nothing else from Grey Seal's environment reaches it, so no
// unrelated secret can leak into the container through `-e NAME`.
var runtimeEnv = []string{"PATH", "HOME", "XDG_RUNTIME_DIR", "DOCKER_HOST", "DOCKER_CONFIG", "DOCKER_CONTEXT", "CONTAINER_HOST"}

// Command returns the *exec.Cmd that starts the container, with stdin and
// stdout left for the caller (the ACP runner speaks JSON-RPC over them).
// secrets must hold a value for every name in Spec.Secrets and nothing
// else; the values are passed only through the runtime process's env.
func (s Spec) Command(ctx context.Context, secrets map[string]string) (*exec.Cmd, error) {
	args, err := s.RunArgs()
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, k := range s.Secrets {
		want[k] = true
		if _, ok := secrets[k]; !ok {
			return nil, fmt.Errorf("secret %s has no value", k)
		}
	}
	for k := range secrets {
		if !want[k] {
			return nil, fmt.Errorf("secret %s is not declared in the spec", k)
		}
	}
	rt := s.Runtime
	if rt == "" {
		rt = defaultRuntime
	}
	cmd := exec.CommandContext(ctx, rt, args...)
	env := make([]string, 0, len(runtimeEnv)+len(secrets))
	for _, k := range runtimeEnv {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	for k, v := range secrets {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	return cmd, nil
}
