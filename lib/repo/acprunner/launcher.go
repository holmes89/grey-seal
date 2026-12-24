package acprunner

import (
	"context"
	"io"
	"os/exec"

	agentsvc "github.com/holmes89/grey-seal/lib/greyseal/agent"
)

// Launcher starts an ACP agent for one run and hands back its stdio. The
// sandbox (GREY-46) implements it by starting the run's container with stdio
// attached; tests implement it with the acptest replay harness.
type Launcher interface {
	Launch(ctx context.Context, spec LaunchSpec) (*Process, error)
}

// LaunchSpec says what to start.
type LaunchSpec struct {
	// RunID is the runner's session ID for the run.
	RunID string
	// Agent is the part of the provider after "acp:", e.g. "opencode".
	Agent string
	// Request is the run request (repo, branch, ticket hint).
	Request agentsvc.RunAgentTaskRequest
	// Env is added to the agent's environment: for OpenCode, the rendered
	// config (OPENCODE_CONFIG_CONTENT) and the Go key. It carries run
	// secrets: the launcher passes it as process or container env only,
	// never writes it to a file or a mount, and never logs it.
	Env []string
}

// CommandFunc builds a command that runs inside the run's sandbox, in cwd,
// with env added to the sandbox's environment.
type CommandFunc func(ctx context.Context, cwd string, env []string, name string, args ...string) *exec.Cmd

// Process is a started agent.
type Process struct {
	// Stdin and Stdout are the agent's standard input and output, carrying
	// newline-delimited JSON-RPC.
	Stdin  io.WriteCloser
	Stdout io.Reader
	// Checkout is the absolute path of the run's checkout. The sandbox
	// mounts it at the same path, so it is valid on both sides. fs/* and
	// terminal/* requests are confined to it, and it is the session's cwd.
	Checkout string
	// Command runs terminal/* commands inside the sandbox. Nil means the
	// launcher can't, and the client doesn't advertise the terminal
	// capability.
	Command CommandFunc
	// Stop ends the agent and releases what Launch set up. Called once,
	// when the run ends.
	Stop func() error
}
