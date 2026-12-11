// Command acp-spike drives `opencode acp` (or any ACP agent) from a Go ACP
// client built on github.com/coder/acp-go-sdk, and logs every JSON-RPC
// message in both directions to a JSONL file. Throwaway spike code for the
// greyseal-acp-runner feature (phase 0); see README.md.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/coder/acp-go-sdk"
)

const defaultPrompt = "Add a function Add(a, b int) int to math.go with a table test in math_test.go. " +
	"Also add a Gherkin scenario for it at features/add.feature. " +
	"Then run `go test ./...` and report the result. " +
	"Finally, call the spike_ping tool once with the message \"done\"."

func main() {
	var (
		agentCmd   = flag.String("agent", "opencode acp --print-logs --log-level debug", "agent command line")
		ocConfig   = flag.String("opencode-config", "", "path to an OpenCode config file (set as OPENCODE_CONFIG for the agent)")
		prompt     = flag.String("prompt", defaultPrompt, "prompt to send")
		logPath    = flag.String("log", "runs/run.jsonl", "JSONL log path")
		agentLog   = flag.String("agent-log", "", "file for the agent's stderr (default: <log>.agent.log)")
		mcpStub    = flag.String("mcp-stub", "", "path to the mcpstub binary; empty sends no MCP server")
		workRoot   = flag.String("workdir", "", "directory for the temp repo and worktree (default: os temp dir)")
		timeout    = flag.Duration("timeout", 20*time.Minute, "overall prompt timeout")
		handshakeT = flag.Duration("handshake-timeout", 2*time.Minute, "timeout for initialize + session/new")
	)
	flag.Parse()
	if err := run(*agentCmd, *ocConfig, *prompt, *logPath, *agentLog, *mcpStub, *workRoot, *timeout, *handshakeT); err != nil {
		fmt.Fprintln(os.Stderr, "acp-spike:", err)
		os.Exit(1)
	}
}

func run(agentCmd, ocConfig, prompt, logPath, agentLog, mcpStub, workRoot string, timeout, handshakeT time.Duration) error {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return err
	}
	logPath, err := filepath.Abs(logPath)
	if err != nil {
		return err
	}
	rec, err := NewRecorder(logPath, secretEnvValues())
	if err != nil {
		return err
	}
	defer func() { _ = rec.Close() }()

	wt, err := makeWorktree(workRoot)
	if err != nil {
		return fmt.Errorf("test repo: %w", err)
	}
	fmt.Println("worktree:", wt)

	fields := strings.Fields(agentCmd)
	cmd := exec.Command(fields[0], fields[1:]...)
	cmd.Dir = wt
	cmd.Env = os.Environ()
	if ocConfig != "" {
		abs, err := filepath.Abs(ocConfig)
		if err != nil {
			return err
		}
		cmd.Env = append(cmd.Env, "OPENCODE_CONFIG="+abs)
	}
	if agentLog == "" {
		agentLog = strings.TrimSuffix(logPath, ".jsonl") + ".agent.log"
	}
	errFile, err := os.Create(agentLog)
	if err != nil {
		return err
	}
	defer func() { _ = errFile.Close() }()
	cmd.Stderr = errFile
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start agent: %w", err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	rec.Event("client.start", map[string]any{"agent": agentCmd, "opencode_config": ocConfig, "worktree": wt, "prompt": prompt})

	client := &spikeClient{
		rec: rec, root: wt, writes: map[string]int{},
		terms: &terminals{rec: rec, root: wt, byID: map[string]*term{}},
	}
	conn := acp.NewClientSideConnection(client,
		tapWriter{w: stdin, tap: &lineTap{rec: rec, dir: "client->agent"}},
		tapReader{r: stdout, tap: &lineTap{rec: rec, dir: "agent->client"}},
	)

	hctx, hcancel := context.WithTimeout(context.Background(), handshakeT)
	defer hcancel()
	initResp, err := conn.Initialize(hctx, acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersionNumber,
		ClientCapabilities: acp.ClientCapabilities{
			Fs:       acp.FileSystemCapabilities{ReadTextFile: true, WriteTextFile: true},
			Terminal: true,
		},
	})
	if err != nil {
		rec.Event("client.error", map[string]any{"stage": "initialize", "error": err.Error()})
		return fmt.Errorf("initialize: %w", err)
	}
	fmt.Printf("initialized: protocol v%v\n", initResp.ProtocolVersion)

	servers := []acp.McpServer{}
	if mcpStub != "" {
		abs, err := filepath.Abs(mcpStub)
		if err != nil {
			return err
		}
		servers = append(servers, acp.McpServer{Stdio: &acp.McpServerStdio{
			Name: "spike", Command: abs, Args: []string{},
			Env: []acp.EnvVariable{{Name: "SPIKE_MCP_LOG", Value: strings.TrimSuffix(logPath, ".jsonl") + ".mcp.log"}},
		}})
	}
	sess, err := conn.NewSession(hctx, acp.NewSessionRequest{Cwd: wt, McpServers: servers})
	if err != nil {
		rec.Event("client.error", map[string]any{"stage": "session/new", "error": err.Error()})
		return fmt.Errorf("session/new: %w", err)
	}
	fmt.Println("session:", sess.SessionId)

	pctx, pcancel := context.WithTimeout(context.Background(), timeout)
	defer pcancel()
	start := time.Now()
	resp, perr := conn.Prompt(pctx, acp.PromptRequest{SessionId: sess.SessionId, Prompt: []acp.ContentBlock{acp.TextBlock(prompt)}})
	result := map[string]any{"elapsed": time.Since(start).Round(time.Second).String()}
	if perr != nil {
		result["error"] = perr.Error()
		if errors.Is(pctx.Err(), context.DeadlineExceeded) {
			result["timeout"] = true
			cctx, ccancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = conn.Cancel(cctx, acp.CancelNotification{SessionId: sess.SessionId})
			ccancel()
			time.Sleep(3 * time.Second) // let trailing updates arrive in the log
		}
	} else {
		result["stopReason"] = resp.StopReason
		if resp.Usage != nil {
			result["usage"] = resp.Usage
		}
	}
	rec.Event("client.prompt_result", result)
	fmt.Printf("prompt result: %v\n", result)

	audit := auditWorktree(wt, client)
	rec.Event("client.audit", audit)
	summary := rec.Summary()
	summary["refusals"] = client.refusals
	rec.Event("client.summary", summary)
	fmt.Printf("audit: %v\nsummary: %v\n", audit, summary)
	return nil
}

// makeWorktree creates a tiny Go repo and a git worktree of it to run in.
func makeWorktree(root string) (string, error) {
	base, err := os.MkdirTemp(root, "acp-spike-")
	if err != nil {
		return "", err
	}
	repo := filepath.Join(base, "repo")
	wt := filepath.Join(base, "wt")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		return "", err
	}
	files := map[string]string{
		"go.mod":    "module example.com/mathx\n\ngo 1.22\n",
		"math.go":   "// Package mathx holds small math helpers.\npackage mathx\n",
		"README.md": "# mathx\n\nA tiny test repo for the ACP spike.\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			return "", err
		}
	}
	steps := [][]string{
		{"init", "-q", "-b", "main"},
		{"add", "."},
		{"-c", "user.name=acp-spike", "-c", "user.email=acp-spike@example.invalid", "commit", "-q", "-m", "init"},
		{"worktree", "add", "-q", "-b", "spike", wt},
	}
	for _, s := range steps {
		c := exec.Command("git", s...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			return "", fmt.Errorf("git %v: %v: %s", s, err, out)
		}
	}
	return wt, nil
}

// auditWorktree compares what changed on disk with what was written through
// fs/write_text_file. A changed file with no matching write was written by the
// agent directly (its own tools or a shell), bypassing the client.
func auditWorktree(wt string, c *spikeClient) map[string]any {
	c.mu.Lock()
	writes := map[string]int{}
	for k, v := range c.writes {
		writes[k] = v
	}
	c.mu.Unlock()

	out, err := exec.Command("git", "-C", wt, "status", "--porcelain", "--untracked-files=all").Output()
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	var changed, direct []string
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if len(line) < 4 {
			continue
		}
		p := strings.TrimSpace(line[3:])
		changed = append(changed, line[:2]+" "+p)
		if _, ok := writes[p]; !ok {
			direct = append(direct, p)
		}
	}
	sort.Strings(direct)
	diff, _ := exec.Command("git", "-C", wt, "diff", "--stat").Output()
	return map[string]any{
		"changed_on_disk":     changed,
		"written_via_fs":      writes,
		"changed_without_fs":  direct,
		"tracked_diff_stat":   strings.TrimSpace(string(diff)),
		"protected_on_disk":   protectedOnDisk(wt),
		"worktree_kept_at":    wt,
		"note_changed_no_fs":  "files in changed_without_fs were written by the agent itself, not through fs/write_text_file",
		"note_protected_disk": "protected_on_disk lists features/ or *.feature files that exist despite the client refusing them",
	}
}

func protectedOnDisk(wt string) []string {
	var found []string
	_ = filepath.WalkDir(wt, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(wt, path)
		if !d.IsDir() && protected(rel) {
			found = append(found, rel)
		}
		return nil
	})
	return found
}
