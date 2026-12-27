// Command fixturegen rebuilds the recorded ACP fixtures in
// lib/repo/acptest/testdata/acp from the GREY-37 spike's JSONL runs, and
// writes the hand-built loop-repeat fixture.
//
// It is a maintenance tool, not part of any build:
//
//	go run ./lib/repo/acptest/internal/fixturegen -src <dir with spike runs> -dst lib/repo/acptest/testdata/acp
//
// Each spike run is copied line by line with host paths rewritten
// (the run's worktree becomes /work/checkout, anything else under /home or
// /tmp becomes /host/...) and anything that looks like a credential
// replaced with <redacted>. The command fails if a host path survives.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// spikeRuns are the GREY-37 recordings copied into the fixtures.
var spikeRuns = []string{
	"handshake",
	"qwen3-8b-allow-all",
	"qwen3-8b",
	"qwen-dev",
	"litellm-qwen-coder",
}

// Checkout is the path the fixtures use for the agent's working directory.
const Checkout = "/work/checkout"

var (
	worktreeRe = regexp.MustCompile(`/tmp/claude-\d+/s/\d+/scratchpad/acp-spike-\d+/wt`)
	spikeDirRe = regexp.MustCompile(`/home/[^/"\\]+/projects/wip/grey-seal/acp-spike/`)
	homeRe     = regexp.MustCompile(`/home/[^/"\\]+`)
	tmpRe      = regexp.MustCompile(`/tmp/[^/"\\]+`)
	usersRe    = regexp.MustCompile(`/Users/[^/"\\]+`)

	// secretPatterns are redacted wherever they appear. None matched the
	// spike recordings; they are here so a re-run can't copy one in.
	secretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`sk-[A-Za-z0-9_-]{16,}`),
		regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
		regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
		regexp.MustCompile(`(?i)bearer [A-Za-z0-9._~+/=-]{16,}`),
		regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	}

	// leftoverRe must not match a scrubbed line.
	leftoverRe = regexp.MustCompile(`/home/|/tmp/|/Users/`)
)

// Scrub rewrites host paths and redacts secrets in one recorded line.
func Scrub(line string) string {
	line = worktreeRe.ReplaceAllString(line, Checkout)
	line = spikeDirRe.ReplaceAllString(line, "/host/")
	line = homeRe.ReplaceAllString(line, "/host")
	line = tmpRe.ReplaceAllString(line, "/host/tmpdir")
	line = usersRe.ReplaceAllString(line, "/host")
	for _, re := range secretPatterns {
		line = re.ReplaceAllString(line, "<redacted>")
	}
	return line
}

func main() {
	src := flag.String("src", "", "directory holding the spike's <run>.jsonl files")
	dst := flag.String("dst", "lib/repo/acptest/testdata/acp", "fixture directory to write")
	flag.Parse()
	if *src == "" {
		fmt.Fprintln(os.Stderr, "fixturegen: -src is required")
		os.Exit(2)
	}
	for _, name := range spikeRuns {
		if err := scrubFile(filepath.Join(*src, name+".jsonl"), filepath.Join(*dst, name+".jsonl")); err != nil {
			fmt.Fprintf(os.Stderr, "fixturegen: %s: %v\n", name, err)
			os.Exit(1)
		}
	}
	same := []string{"go test ./...", "go test ./...", "go test ./..."}
	if err := writeShellFixture(filepath.Join(*dst, "loop-repeat.jsonl"), "ses_loopfixture00000000000", same); err != nil {
		fmt.Fprintf(os.Stderr, "fixturegen: loop-repeat: %v\n", err)
		os.Exit(1)
	}
	different := []string{"go test ./...", "go test -run TestAdd ./...", "go test -count=1 ./..."}
	if err := writeShellFixture(filepath.Join(*dst, "failing-attempts.jsonl"), "ses_failfixture00000000000", different); err != nil {
		fmt.Fprintf(os.Stderr, "fixturegen: failing-attempts: %v\n", err)
		os.Exit(1)
	}
	checks := []string{"go test ./...", "go vet ./...", "make lint", "make test"}
	spend := shellOpts{passing: true, costs: []float64{0.9, 1.8, 2.7, 3.6}}
	if err := writeShellFixtureWith(filepath.Join(*dst, "spend-cap.jsonl"), "ses_spendfixture0000000000", checks, spend); err != nil {
		fmt.Fprintf(os.Stderr, "fixturegen: spend-cap: %v\n", err)
		os.Exit(1)
	}
}

// shellOpts varies a hand-built shell fixture.
type shellOpts struct {
	// passing makes every command succeed (exit 0) instead of failing.
	passing bool
	// costs, when set, is the session's cumulative USD cost after each
	// command, sent as a usage_update.
	costs []float64
}

func scrubFile(in, out string) error {
	f, err := os.Open(in)
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck // read-only file

	var buf bytes.Buffer
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	n := 0
	for sc.Scan() {
		n++
		line := Scrub(sc.Text())
		if !json.Valid([]byte(line)) {
			return fmt.Errorf("line %d is not valid JSON after scrubbing", n)
		}
		if loc := leftoverRe.FindStringIndex(line); loc != nil {
			return fmt.Errorf("line %d still holds a host path near %q", n, line[loc[0]:min(len(line), loc[1]+20)])
		}
		buf.WriteString(line)
		buf.WriteByte('\n')
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return os.WriteFile(out, buf.Bytes(), 0o644)
}

// writeShellFixture writes a session in which the agent runs one shell call
// per command (kind execute, rawInput {"command":<command>,"workdir":"."}),
// each after an allow-once permission and each exiting 1, then ends its
// turn. loop-repeat runs the same command three times; failing-attempts
// runs three different ones. Message shapes follow the spike's run C.
func writeShellFixture(out, sid string, commands []string) error {
	return writeShellFixtureWith(out, sid, commands, shellOpts{})
}

func writeShellFixtureWith(out, sid string, commands []string, opts shellOpts) error {
	base := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	var recs []map[string]any
	add := func(rec map[string]any) {
		rec["ts"] = base.Add(time.Duration(len(recs)) * time.Millisecond).Format(time.RFC3339Nano)
		recs = append(recs, rec)
	}
	update := func(u map[string]any) {
		add(map[string]any{"dir": "agent->client", "msg": map[string]any{
			"jsonrpc": "2.0", "method": "session/update",
			"params": map[string]any{"sessionId": sid, "update": u},
		}})
	}
	message := func(text string) {
		update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text}})
	}
	options := []map[string]any{
		{"kind": "allow_once", "name": "Allow once", "optionId": "once"},
		{"kind": "allow_always", "name": "Always allow", "optionId": "always"},
		{"kind": "reject_once", "name": "Reject", "optionId": "reject"},
	}
	locations := []map[string]any{{"path": Checkout}}
	failOutput := "--- FAIL: TestAdd (0.00s)\n    math_test.go:12: Add(2, 3) = 6, expected 5\nFAIL\nFAIL\texample.com/mathx\t0.002s\nFAIL\n"

	add(map[string]any{"dir": "client", "event": "client.start", "agent": "hand-built (fixturegen)", "prompt": "Make the failing test in math_test.go pass.", "worktree": Checkout})
	add(map[string]any{"dir": "client->agent", "msg": map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{"fs": map[string]any{"readTextFile": true, "writeTextFile": true}, "terminal": true},
	}}})
	add(map[string]any{"dir": "agent->client", "msg": map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{
		"protocolVersion": 1,
		"agentCapabilities": map[string]any{
			"loadSession":        true,
			"mcpCapabilities":    map[string]any{"http": true, "sse": false},
			"promptCapabilities": map[string]any{"embeddedContext": true, "image": true},
		},
		"agentInfo":   map[string]any{"name": "OpenCode", "version": "2.2.7"},
		"authMethods": []any{},
	}}})
	add(map[string]any{"dir": "client->agent", "msg": map[string]any{"jsonrpc": "2.0", "id": 2, "method": "session/new", "params": map[string]any{"cwd": Checkout, "mcpServers": []any{}}}})
	add(map[string]any{"dir": "agent->client", "msg": map[string]any{"jsonrpc": "2.0", "id": 2, "result": map[string]any{"sessionId": sid}}})
	add(map[string]any{"dir": "client->agent", "msg": map[string]any{"jsonrpc": "2.0", "id": 3, "method": "session/prompt", "params": map[string]any{
		"sessionId": sid,
		"prompt":    []map[string]any{{"type": "text", "text": "Make the failing test in math_test.go pass."}},
	}}})

	message("I'll run the tests to see what fails.")
	for i, command := range commands {
		i++
		rawInput := map[string]any{"command": command, "workdir": "."}
		id := fmt.Sprintf("call_shell%04d", i)
		update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": id, "kind": "execute", "name": "shell", "title": "shell", "status": "pending", "locations": locations, "rawInput": map[string]any{}})
		update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "kind": "execute", "title": command, "status": "in_progress", "locations": locations, "rawInput": rawInput})
		add(map[string]any{"dir": "agent->client", "msg": map[string]any{"jsonrpc": "2.0", "id": i - 1, "method": "session/request_permission", "params": map[string]any{
			"sessionId": sid,
			"options":   options,
			"toolCall":  map[string]any{"toolCallId": id, "kind": "execute", "name": "shell", "title": command, "status": "pending", "locations": locations, "rawInput": rawInput},
		}}})
		add(map[string]any{"dir": "client", "event": "client.permission", "chosen": "once", "kind": "execute", "title": command, "toolCallId": id})
		add(map[string]any{"dir": "client->agent", "msg": map[string]any{"jsonrpc": "2.0", "id": i - 1, "result": map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "once"}}}})
		output, exit, next := failOutput, 1, "The test still fails. Let me run it again."
		if opts.passing {
			output, exit, next = "ok  \texample.com/mathx\t0.002s\n", 0, "That passed. Running the next check."
		}
		update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": id, "status": "completed", "locations": locations,
			"content":   []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": output}}},
			"rawOutput": map[string]any{"metadata": map[string]any{"exit": exit, "status": "completed", "truncated": false}},
		})
		if i <= len(opts.costs) {
			update(map[string]any{"sessionUpdate": "usage_update", "size": 16384, "used": 1280 * i, "cost": map[string]any{"amount": opts.costs[i-1], "currency": "USD"}})
		}
		message(next)
	}
	finalCost := 0.0
	if len(opts.costs) > 0 {
		finalCost = opts.costs[len(opts.costs)-1]
	}
	update(map[string]any{"sessionUpdate": "usage_update", "size": 16384, "used": 5120, "cost": map[string]any{"amount": finalCost, "currency": "USD"}})
	add(map[string]any{"dir": "agent->client", "msg": map[string]any{"jsonrpc": "2.0", "id": 3, "result": map[string]any{
		"stopReason": "end_turn",
		"usage":      map[string]any{"inputTokens": 4800, "outputTokens": 320, "totalTokens": 5120},
	}}})
	add(map[string]any{"dir": "client", "event": "client.prompt_result", "stopReason": "end_turn"})

	var buf bytes.Buffer
	for _, r := range recs {
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return os.WriteFile(out, buf.Bytes(), 0o644)
}
