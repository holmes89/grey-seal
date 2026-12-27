package acprunner

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/suite"
	"go.uber.org/zap"

	agentsvc "github.com/holmes89/grey-seal/lib/greyseal/agent"
	"github.com/holmes89/grey-seal/lib/greyseal/agent/policy"
)

// denyPolicy refuses writes under protected/ and any command but "echo".
type denyPolicy struct{ AllowAll }

func (denyPolicy) Write(_ context.Context, rel string) Decision {
	if strings.HasPrefix(rel, "protected/") {
		return Decision{Reason: "protected path"}
	}
	return Decision{Allow: true}
}

func (denyPolicy) Command(_ context.Context, command string, _ []string) Decision {
	if command == "echo" || strings.HasPrefix(command, "echo ") {
		return Decision{Allow: true}
	}
	return Decision{Reason: "not on the allowlist"}
}

// localCommand runs terminal commands on the test host, in cwd.
func localCommand(ctx context.Context, cwd string, env []string, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), env...)
	return cmd
}

type ClientSuite struct {
	suite.Suite
	root    string
	outside string
	s       *session
	c       *client
	ctx     context.Context
}

func TestClientSuite(t *testing.T) {
	suite.Run(t, new(ClientSuite))
}

func (s *ClientSuite) SetupTest() {
	s.root = s.T().TempDir()
	s.outside = s.T().TempDir()
	s.ctx = context.Background()
	s.s = newSession()
	c, err := newClient(s.s, denyPolicy{}, s.root, newTerminals(localCommand, 10*time.Second), zap.NewNop())
	s.Require().NoError(err)
	s.c = c
	s.Require().NoError(os.WriteFile(filepath.Join(s.root, "a.txt"), []byte("one\ntwo\nthree\nfour"), 0o644))
	s.Require().NoError(os.WriteFile(filepath.Join(s.outside, "secret.txt"), []byte("no"), 0o644))
}

func (s *ClientSuite) policyEvents() []string {
	s.s.mu.Lock()
	defer s.s.mu.Unlock()
	var out []string
	for _, e := range s.s.events {
		if e.Type == agentsvc.EventPolicy {
			out = append(out, e.Message)
		}
	}
	return out
}

func (s *ClientSuite) TestReadInsideCheckout() {
	resp, err := s.c.ReadTextFile(s.ctx, acp.ReadTextFileRequest{Path: filepath.Join(s.root, "a.txt")})
	s.Require().NoError(err)
	s.Equal("one\ntwo\nthree\nfour", resp.Content)

	line, limit := int64(2), int64(2)
	resp, err = s.c.ReadTextFile(s.ctx, acp.ReadTextFileRequest{Path: filepath.Join(s.root, "a.txt"), Line: &line, Limit: &limit})
	s.Require().NoError(err)
	s.Equal("two\nthree", resp.Content)
}

func (s *ClientSuite) TestReadsOutsideCheckoutAreRefused() {
	for _, p := range []string{
		filepath.Join(s.outside, "secret.txt"),
		filepath.Join(s.root, "..", filepath.Base(s.outside), "secret.txt"),
		"a.txt", // relative
	} {
		_, err := s.c.ReadTextFile(s.ctx, acp.ReadTextFileRequest{Path: p})
		s.Error(err, p)
	}
	s.Len(s.policyEvents(), 3)
}

func (s *ClientSuite) TestSymlinkOutOfCheckoutIsRefused() {
	s.Require().NoError(os.Symlink(s.outside, filepath.Join(s.root, "escape")))
	_, err := s.c.ReadTextFile(s.ctx, acp.ReadTextFileRequest{Path: filepath.Join(s.root, "escape", "secret.txt")})
	s.ErrorContains(err, "symlink")
	_, err = s.c.WriteTextFile(s.ctx, acp.WriteTextFileRequest{Path: filepath.Join(s.root, "escape", "new.txt"), Content: "x"})
	s.Error(err)
	s.NoFileExists(filepath.Join(s.outside, "new.txt"))
}

func (s *ClientSuite) TestWriteInsideCheckout() {
	p := filepath.Join(s.root, "pkg", "new.go")
	_, err := s.c.WriteTextFile(s.ctx, acp.WriteTextFileRequest{Path: p, Content: "package pkg\n"})
	s.Require().NoError(err)
	b, err := os.ReadFile(p)
	s.Require().NoError(err)
	s.Equal("package pkg\n", string(b))
	s.Empty(s.policyEvents())
}

func (s *ClientSuite) TestWriteRefusedByPolicy() {
	p := filepath.Join(s.root, "protected", "x.feature")
	_, err := s.c.WriteTextFile(s.ctx, acp.WriteTextFileRequest{Path: p, Content: "x"})
	s.ErrorContains(err, "protected path")
	s.NoFileExists(p)
	s.Require().Len(s.policyEvents(), 1)
	s.Contains(s.policyEvents()[0], "protected/x.feature")
	s.True(s.s.wasRefused())
}

func (s *ClientSuite) TestTerminalRunsInCheckout() {
	resp, err := s.c.CreateTerminal(s.ctx, acp.CreateTerminalRequest{Command: "echo", Args: []string{"hello"}})
	s.Require().NoError(err)
	exit, err := s.c.WaitForTerminalExit(s.ctx, acp.WaitForTerminalExitRequest{TerminalId: resp.TerminalId})
	s.Require().NoError(err)
	s.Require().NotNil(exit.ExitCode)
	s.Equal(int64(0), *exit.ExitCode)
	out, err := s.c.TerminalOutput(s.ctx, acp.TerminalOutputRequest{TerminalId: resp.TerminalId})
	s.Require().NoError(err)
	s.Equal("hello\n", out.Output)
	_, err = s.c.ReleaseTerminal(s.ctx, acp.ReleaseTerminalRequest{TerminalId: resp.TerminalId})
	s.Require().NoError(err)
	_, err = s.c.TerminalOutput(s.ctx, acp.TerminalOutputRequest{TerminalId: resp.TerminalId})
	s.Error(err)
}

func (s *ClientSuite) TestTerminalCwdConfinedToCheckout() {
	cwd := s.outside
	_, err := s.c.CreateTerminal(s.ctx, acp.CreateTerminalRequest{Command: "echo", Args: []string{"x"}, Cwd: &cwd})
	s.ErrorContains(err, "outside the checkout")
}

func (s *ClientSuite) TestTerminalRefusedByPolicy() {
	_, err := s.c.CreateTerminal(s.ctx, acp.CreateTerminalRequest{Command: "touch", Args: []string{"refused.txt"}})
	s.ErrorContains(err, "not on the allowlist")
	s.Len(s.policyEvents(), 1)
	time.Sleep(50 * time.Millisecond)
	s.NoFileExists(filepath.Join(s.root, "refused.txt"))
}

func (s *ClientSuite) TestNoTerminalsWithoutCommandFunc() {
	c, err := newClient(s.s, AllowAll{}, s.root, nil, zap.NewNop())
	s.Require().NoError(err)
	_, err = c.CreateTerminal(s.ctx, acp.CreateTerminalRequest{Command: "echo"})
	s.Error(err)
}

func permissionRequest(s *ClientSuite, kinds ...acp.PermissionOptionKind) acp.RequestPermissionRequest {
	var req acp.RequestPermissionRequest
	opts := make([]map[string]any, 0, len(kinds))
	for _, k := range kinds {
		opts = append(opts, map[string]any{"optionId": string(k) + "-id", "kind": k, "name": string(k)})
	}
	b, err := json.Marshal(map[string]any{
		"sessionId": "ses",
		"options":   opts,
		"toolCall": map[string]any{
			"toolCallId": "call_1", "kind": "edit", "title": "x.go",
			"locations": []any{map[string]any{"path": filepath.Join(s.root, "x.go")}},
			"rawInput":  map[string]any{"path": "x.go", "content": "package x"},
		},
	})
	s.Require().NoError(err)
	s.Require().NoError(json.Unmarshal(b, &req))
	return req
}

func (s *ClientSuite) TestPermissionNeverAlways() {
	all := []acp.PermissionOptionKind{acp.PermissionOptionKindAllowAlways, acp.PermissionOptionKindAllowOnce, acp.PermissionOptionKindRejectOnce}
	resp, err := s.c.RequestPermission(s.ctx, permissionRequest(s, all...))
	s.Require().NoError(err)
	s.Require().NotNil(resp.Outcome.Selected)
	s.Equal(acp.PermissionOptionId("allow_once-id"), resp.Outcome.Selected.OptionId)

	// Only "always" on offer: the client cancels instead.
	resp, err = s.c.RequestPermission(s.ctx, permissionRequest(s, acp.PermissionOptionKindAllowAlways, acp.PermissionOptionKindRejectAlways))
	s.Require().NoError(err)
	s.Nil(resp.Outcome.Selected)
	s.NotNil(resp.Outcome.Cancelled)
	s.Len(s.policyEvents(), 1)
}

// The policy sees the call's kind, title, locations and raw input.
type recordingPolicy struct {
	AllowAll
	calls []ToolCall
}

func (p *recordingPolicy) Permission(_ context.Context, c ToolCall) Decision {
	p.calls = append(p.calls, c)
	return Decision{Reason: "no"}
}

func (s *ClientSuite) TestPermissionRejectFromPolicy() {
	pol := &recordingPolicy{}
	c, err := newClient(s.s, pol, s.root, nil, zap.NewNop())
	s.Require().NoError(err)
	resp, err := c.RequestPermission(s.ctx, permissionRequest(s, acp.PermissionOptionKindAllowOnce, acp.PermissionOptionKindRejectOnce))
	s.Require().NoError(err)
	s.Require().NotNil(resp.Outcome.Selected)
	s.Equal(acp.PermissionOptionId("reject_once-id"), resp.Outcome.Selected.OptionId)

	s.Require().Len(pol.calls, 1)
	got := pol.calls[0]
	s.Equal("call_1", got.ID)
	s.Equal("edit", got.Kind)
	s.Equal("x.go", got.Title)
	s.Equal([]string{filepath.Join(s.root, "x.go")}, got.Locations)
	s.JSONEq(`{"path":"x.go","content":"package x"}`, string(got.RawInput))
	s.True(s.s.wasRefused())
}

func (s *ClientSuite) TestPlanBecomesEvent() {
	var n acp.SessionNotification
	s.Require().NoError(json.Unmarshal([]byte(`{"sessionId":"ses","update":{"sessionUpdate":"plan","entries":[
		{"content":"write the test","priority":"high","status":"completed"},
		{"content":"make it pass","priority":"high","status":"in_progress"}]}}`), &n))
	s.Require().NoError(s.c.SessionUpdate(s.ctx, n))
	s.Require().Len(s.s.events, 1)
	s.Equal(agentsvc.EventPlan, s.s.events[0].Type)
	s.Equal("[completed] write the test\n[in_progress] make it pass", s.s.events[0].Message)
}

func (s *ClientSuite) TestMessagesSplitOnMessageID() {
	for _, raw := range []string{
		`{"sessionId":"ses","update":{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"Hel"}}}`,
		`{"sessionId":"ses","update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"hmm"}}}`,
		`{"sessionId":"ses","update":{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"lo"}}}`,
		`{"sessionId":"ses","update":{"sessionUpdate":"agent_message_chunk","messageId":"m2","content":{"type":"text","text":"Bye"}}}`,
	} {
		var n acp.SessionNotification
		s.Require().NoError(json.Unmarshal([]byte(raw), &n))
		s.Require().NoError(s.c.SessionUpdate(s.ctx, n))
	}
	s.s.flushMessage()
	s.Require().Len(s.s.events, 2)
	s.Equal("Hello", s.s.events[0].Message)
	s.Equal("Bye", s.s.events[1].Message)
}

// The run policy's gate behind fs/write_text_file and terminal/create, for
// agents that route file and shell I/O through the client.
func (s *ClientSuite) gateClient() *client {
	gate, err := policy.NewGate(policy.Builder(), s.root)
	s.Require().NoError(err)
	c, err := newClient(s.s, gate, s.root, newTerminals(localCommand, 10*time.Second), zap.NewNop())
	s.Require().NoError(err)
	return c
}

func (s *ClientSuite) TestGateAllowsUnprotectedWrite() {
	c := s.gateClient()
	p := filepath.Join(s.root, "lib", "add.go")
	_, err := c.WriteTextFile(s.ctx, acp.WriteTextFileRequest{Path: p, Content: "package lib\n"})
	s.Require().NoError(err)
	s.FileExists(p)
	s.Empty(s.policyEvents())
}

func (s *ClientSuite) TestGateRefusesProtectedWrite() {
	c := s.gateClient()
	p := filepath.Join(s.root, ".github", "workflows", "ci.yml")
	_, err := c.WriteTextFile(s.ctx, acp.WriteTextFileRequest{Path: p, Content: "on: push\n"})
	s.ErrorContains(err, ".github/workflows/ci.yml is protected (.github/**)")
	s.NoFileExists(p)
	s.Len(s.policyEvents(), 1)
}

func (s *ClientSuite) TestGateRefusesCommandOffTheAllowlist() {
	c := s.gateClient()
	_, err := c.CreateTerminal(s.ctx, acp.CreateTerminalRequest{Command: "touch", Args: []string{"x"}})
	s.ErrorContains(err, "touch x")
	s.ErrorContains(err, "is not on the builder policy's allowlist")
	s.NoFileExists(filepath.Join(s.root, "x"))
	s.Len(s.policyEvents(), 1)
}

func (s *ClientSuite) TestGateRunsAllowedCommand() {
	c := s.gateClient()
	resp, err := c.CreateTerminal(s.ctx, acp.CreateTerminalRequest{Command: "git", Args: []string{"status"}})
	s.Require().NoError(err)
	_, err = c.WaitForTerminalExit(s.ctx, acp.WaitForTerminalExitRequest{TerminalId: resp.TerminalId})
	s.Require().NoError(err)
	s.Empty(s.policyEvents())
}

// Spend in another currency can't be held to a USD cap: the run stops.
func (s *ClientSuite) TestSpendInAnotherCurrencyStopsTheRun() {
	sess := newSession()
	sess.capUSD = 2
	s.Nil(sess.setUsage(Usage{CostAmount: 1, CostCurrency: "USD"}, true))
	s.Empty(sess.budgetStop())
	s.Nil(sess.setUsage(Usage{}, false), "no cost reported: nothing to compare")
	sess.setUsage(Usage{CostAmount: 0.5, CostCurrency: "EUR"}, true)
	s.Contains(sess.budgetStop(), "spend is reported in EUR")
}

// A permission asked after the cap is reached is rejected, and not as a
// policy refusal.
func (s *ClientSuite) TestPermissionRejectedOverBudget() {
	s.s.capUSD = 1
	s.s.setUsage(Usage{CostAmount: 1.5, CostCurrency: "USD"}, true)
	resp, err := s.c.RequestPermission(s.ctx, permissionRequest(s, acp.PermissionOptionKindAllowOnce, acp.PermissionOptionKindRejectOnce))
	s.Require().NoError(err)
	s.Require().NotNil(resp.Outcome.Selected)
	s.Equal(acp.PermissionOptionId("reject_once-id"), resp.Outcome.Selected.OptionId)
	s.Empty(s.policyEvents())
}
