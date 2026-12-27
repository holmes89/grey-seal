package acprunner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/coder/acp-go-sdk"
	"go.uber.org/zap"

	agentsvc "github.com/holmes89/grey-seal/lib/greyseal/agent"
	"github.com/holmes89/grey-seal/lib/greyseal/agent/guard"
)

// client answers one run's agent: it maps session/update notifications to
// AgentRunEvents, answers permission requests from the policy, and serves
// fs/* and terminal/* inside the checkout.
type client struct {
	s      *session
	policy Policy
	guard  *guard.Guard // nil disables the loop guard
	runID  string
	logger *zap.Logger

	root     string // the checkout, cleaned
	realRoot string // the checkout with symlinks resolved
	terms    *terminals
}

var _ acp.Client = (*client)(nil)

func newClient(s *session, policy Policy, checkout string, terms *terminals, logger *zap.Logger) (*client, error) {
	return newGuardedClient(s, policy, nil, "", checkout, terms, logger)
}

func newGuardedClient(s *session, policy Policy, g *guard.Guard, runID, checkout string, terms *terminals, logger *zap.Logger) (*client, error) {
	if !filepath.IsAbs(checkout) {
		return nil, fmt.Errorf("acprunner: checkout must be an absolute path, got %q", checkout)
	}
	root := filepath.Clean(checkout)
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("acprunner: checkout: %w", err)
	}
	return &client{s: s, policy: policy, guard: g, runID: runID, logger: logger, root: root, realRoot: realRoot, terms: terms}, nil
}

// SessionUpdate maps one update, per the spike's table (d):
// message chunks are buffered and flushed per message, thought chunks are
// dropped, tool calls and their status changes become agent.tool_use, plans
// become agent.plan, usage is kept on the run, and the rest is ignored.
func (c *client) SessionUpdate(ctx context.Context, n acp.SessionNotification) error {
	u := n.Update
	switch {
	case u.AgentMessageChunk != nil:
		id := ""
		if u.AgentMessageChunk.MessageId != nil {
			id = string(*u.AgentMessageChunk.MessageId)
		}
		if t := u.AgentMessageChunk.Content.Text; t != nil {
			c.s.appendMessage(id, t.Text)
		}
	case u.AgentThoughtChunk != nil:
		// Dropped: 600 to 800 per turn in the spike, too chatty to relay.
	case u.ToolCall != nil:
		tc := u.ToolCall
		c.s.toolCall(string(tc.ToolCallId), string(tc.Kind), tc.Title, string(tc.Status), "")
	case u.ToolCallUpdate != nil:
		tu := u.ToolCallUpdate
		kind, _ := tu.Kind.Value()
		title, _ := tu.Title.Value()
		status, _ := tu.Status.Value()
		detail := ""
		if status == acp.ToolCallStatusFailed {
			detail = failureText(tu)
		}
		c.s.toolCall(string(tu.ToolCallId), string(kind), title, string(status), detail)
		raw, _ := tu.RawInput.Value()
		var exit *int
		if out, ok := tu.RawOutput.Value(); ok {
			exit = exitCode(out)
		}
		c.checkGuard(ctx, string(tu.ToolCallId), raw, string(status), exit)
	case u.Plan != nil:
		lines := make([]string, 0, len(u.Plan.Entries))
		for _, e := range u.Plan.Entries {
			lines = append(lines, fmt.Sprintf("[%s] %s", e.Status, e.Content))
		}
		c.s.emit(agentsvc.AgentRunEvent{Type: agentsvc.EventPlan, Message: strings.Join(lines, "\n")})
	case u.UsageUpdate != nil:
		usage := Usage{Used: u.UsageUpdate.Used, Size: u.UsageUpdate.Size}
		if u.UsageUpdate.Cost != nil {
			usage.CostAmount, usage.CostCurrency = u.UsageUpdate.Cost.Amount, u.UsageUpdate.Cost.Currency
		}
		// ACP's usage cost is the session's cumulative spend: for an
		// opencode-go model, its draw on the Go allowance.
		if cancel := c.s.setUsage(usage, u.UsageUpdate.Cost != nil); cancel != nil {
			c.logger.Info("spend cap reached", zap.String("session_id", c.runID))
			go cancel()
		}
	}
	return nil
}

// exitCode reads rawOutput.metadata.exit, OpenCode's shell exit status.
func exitCode(rawOutput json.RawMessage) *int {
	var out struct {
		Metadata struct {
			Exit *int `json:"exit"`
		} `json:"metadata"`
	}
	if json.Unmarshal(rawOutput, &out) != nil {
		return nil
	}
	return out.Metadata.Exit
}

// checkGuard feeds the loop guard: a call is hashed at its first
// tool_call_update carrying rawInput (tool_call itself arrives with an empty
// or partial input), and counted once as a failed attempt when it fails. A
// trip emits agent.guard and cancels the session.
func (c *client) checkGuard(ctx context.Context, id string, rawInput json.RawMessage, status string, exit *int) {
	if c.guard == nil {
		return
	}
	kind, input, hash, failed := c.s.guardStep(id, rawInput, status, exit)
	var trips []*guard.Trip
	if hash {
		t, err := c.guard.Call(ctx, c.runID, kind, input)
		if err != nil {
			c.logger.Warn("loop guard: recording a call", zap.String("session_id", c.runID), zap.Error(err))
		}
		trips = append(trips, t)
	}
	if failed {
		t, err := c.guard.Failure(ctx, c.runID, kind, input)
		if err != nil {
			c.logger.Warn("loop guard: recording a failure", zap.String("session_id", c.runID), zap.Error(err))
		}
		trips = append(trips, t)
	}
	for _, t := range trips {
		if t == nil {
			continue
		}
		if cancel := c.s.tripGuard(*t); cancel != nil {
			c.logger.Info("loop guard tripped", zap.String("session_id", c.runID), zap.String("reason", t.Reason), zap.String("kind", t.Kind))
			go cancel()
		}
		return
	}
}

// failureText is the error a failed tool call carries, e.g. OpenCode's "The
// user declined this tool call".
func failureText(tu *acp.SessionToolCallUpdate) string {
	if raw, ok := tu.RawOutput.Value(); ok && len(raw) > 0 {
		var out struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &out) == nil && out.Error != "" {
			return out.Error
		}
	}
	if content, ok := tu.Content.Value(); ok {
		for _, c := range content {
			if c.Content != nil && c.Content.Content.Text != nil {
				return c.Content.Content.Text.Text
			}
		}
	}
	return ""
}

// RequestPermission answers from the policy with allow_once or reject_once,
// never allow_always. A refusal is an agent.policy event; when the turn then
// ends cancelled, the run's stop reason is policy.
func (c *client) RequestPermission(ctx context.Context, p acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	call := ToolCall{ID: string(p.ToolCall.ToolCallId)}
	if v, ok := p.ToolCall.Kind.Value(); ok {
		call.Kind = string(v)
	}
	if v, ok := p.ToolCall.Title.Value(); ok {
		call.Title = v
	}
	if locs, ok := p.ToolCall.Locations.Value(); ok {
		for _, l := range locs {
			call.Locations = append(call.Locations, l.Path)
		}
	}
	if raw, ok := p.ToolCall.RawInput.Value(); ok {
		call.RawInput = raw
	}

	d := c.policy.Permission(ctx, call)
	if c.s.interrupted() {
		// A steer or cancel has cancelled the turn: per ACP, answer the
		// turn's pending permission requests with cancelled. Not a policy
		// refusal, and not a failed attempt.
		c.s.markRejected(call.ID)
		return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{
			Cancelled: &acp.RequestPermissionOutcomeCancelled{},
		}}, nil
	}
	if trip := c.s.tripped(); trip != nil {
		// The guard already stopped the run: nothing more runs.
		d = Decision{Reason: "loop guard: " + trip.Reason}
	}
	stopped := c.s.tripped() != nil
	if over := c.s.budgetStop(); over != "" {
		// Over budget: nothing more runs.
		d = Decision{Reason: "budget: " + over}
		stopped = true
	}
	if !d.Allow {
		c.s.markRejected(call.ID)
	}
	want := acp.PermissionOptionKindRejectOnce
	if d.Allow {
		want = acp.PermissionOptionKindAllowOnce
	}
	for _, o := range p.Options {
		if o.Kind == want {
			if !d.Allow && !stopped {
				c.s.refused(fmt.Sprintf("rejected %s %q: %s", call.Kind, call.Title, d.Reason))
			}
			return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{
				Selected: &acp.RequestPermissionOutcomeSelected{OptionId: o.OptionId},
			}}, nil
		}
	}
	// No allow_once (or reject_once) on offer: never fall back to "always".
	c.s.refused(fmt.Sprintf("cancelled %s %q: no %s option offered", call.Kind, call.Title, want))
	return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{
		Cancelled: &acp.RequestPermissionOutcomeCancelled{},
	}}, nil
}

// resolve confines an agent-supplied path to the checkout: it must be
// absolute and stay inside the checkout after cleaning and after resolving
// symlinks. Returns the cleaned path and its checkout-relative form.
func (c *client) resolve(p string) (string, string, error) {
	if !filepath.IsAbs(p) {
		return "", "", fmt.Errorf("path must be absolute: %s", p)
	}
	abs := filepath.Clean(p)
	rel, ok := within(c.root, abs)
	if !ok {
		return "", "", fmt.Errorf("path outside the checkout: %s", p)
	}
	real, err := realPath(abs)
	if err != nil {
		return "", "", err
	}
	if _, ok := within(c.realRoot, real); !ok {
		return "", "", fmt.Errorf("path leaves the checkout through a symlink: %s", p)
	}
	return abs, rel, nil
}

func within(root, p string) (string, bool) {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// realPath resolves symlinks in the longest existing prefix of p.
func realPath(p string) (string, error) {
	rest := ""
	for dir := p; ; dir = filepath.Dir(dir) {
		real, err := filepath.EvalSymlinks(dir)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if parent := filepath.Dir(dir); parent == dir {
			return "", err
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}

func (c *client) ReadTextFile(_ context.Context, p acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	abs, _, err := c.resolve(p.Path)
	if err != nil {
		c.s.refused("refused read: " + err.Error())
		return acp.ReadTextFileResponse{}, acp.NewInvalidParams(map[string]any{"error": err.Error()})
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return acp.ReadTextFileResponse{}, acp.NewRequestError(-32002, "resource not found", map[string]any{"path": p.Path})
	}
	content := string(b)
	if p.Line != nil || p.Limit != nil {
		lines := strings.Split(content, "\n")
		start := 0
		if p.Line != nil && *p.Line > 0 {
			start = int(min(*p.Line-1, int64(len(lines))))
		}
		end := len(lines)
		if p.Limit != nil && *p.Limit > 0 {
			end = start + int(min(*p.Limit, int64(end-start)))
		}
		content = strings.Join(lines[start:end], "\n")
	}
	return acp.ReadTextFileResponse{Content: content}, nil
}

func (c *client) WriteTextFile(ctx context.Context, p acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	abs, rel, err := c.resolve(p.Path)
	if err == nil {
		if d := c.policy.Write(ctx, filepath.ToSlash(rel)); !d.Allow {
			err = fmt.Errorf("write to %s refused: %s", filepath.ToSlash(rel), d.Reason)
		}
	}
	if err != nil {
		c.s.refused("refused write: " + err.Error())
		return acp.WriteTextFileResponse{}, acp.NewRequestError(-32001, err.Error(), map[string]any{"path": p.Path})
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return acp.WriteTextFileResponse{}, acp.NewInternalError(map[string]any{"error": err.Error()})
	}
	if err := os.WriteFile(abs, []byte(p.Content), 0o644); err != nil {
		return acp.WriteTextFileResponse{}, acp.NewInternalError(map[string]any{"error": err.Error()})
	}
	return acp.WriteTextFileResponse{}, nil
}

func (c *client) CreateTerminal(ctx context.Context, p acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	if c.terms == nil {
		return acp.CreateTerminalResponse{}, acp.NewMethodNotFound("terminal/create")
	}
	cwd := c.root
	if p.Cwd != nil && *p.Cwd != "" {
		abs, _, err := c.resolve(*p.Cwd)
		if err != nil {
			c.s.refused("refused terminal: " + err.Error())
			return acp.CreateTerminalResponse{}, acp.NewInvalidParams(map[string]any{"error": err.Error()})
		}
		cwd = abs
	}
	if d := c.policy.Command(ctx, p.Command, p.Args); !d.Allow {
		msg := fmt.Sprintf("command %q refused: %s", strings.TrimSpace(p.Command+" "+strings.Join(p.Args, " ")), d.Reason)
		c.s.refused("refused terminal: " + msg)
		return acp.CreateTerminalResponse{}, acp.NewRequestError(-32001, msg, nil)
	}
	return c.terms.create(p, cwd)
}

func (c *client) TerminalOutput(_ context.Context, p acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	if c.terms == nil {
		return acp.TerminalOutputResponse{}, acp.NewMethodNotFound("terminal/output")
	}
	return c.terms.output(p)
}

func (c *client) WaitForTerminalExit(ctx context.Context, p acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	if c.terms == nil {
		return acp.WaitForTerminalExitResponse{}, acp.NewMethodNotFound("terminal/wait_for_exit")
	}
	return c.terms.wait(ctx, p)
}

func (c *client) KillTerminal(_ context.Context, p acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	if c.terms == nil {
		return acp.KillTerminalResponse{}, acp.NewMethodNotFound("terminal/kill")
	}
	return c.terms.kill(p)
}

func (c *client) ReleaseTerminal(_ context.Context, p acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	if c.terms == nil {
		return acp.ReleaseTerminalResponse{}, acp.NewMethodNotFound("terminal/release")
	}
	return c.terms.release(p)
}

// Elicitations are declined: runs are unattended.
func (c *client) CreateElicitation(context.Context, acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error) {
	return acp.CreateElicitationResponse{Decline: &acp.CreateElicitationDecline{Action: "decline"}}, nil
}

func (c *client) CompleteElicitation(context.Context, acp.CompleteElicitationNotification) error {
	return nil
}
