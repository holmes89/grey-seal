// Package acprunner implements agent.SessionRunner for ACP (Agent Client
// Protocol) agents: provider "acp:<agent>", with "acp:opencode" first.
//
// A Launcher starts the agent with its stdio attached (inside the run's
// sandbox). The runner then sends initialize, session/new (cwd = the
// checkout, the configured MCP servers such as Remora) and session/prompt
// with the brief, relays session/update notifications as AgentRunEvents,
// answers permission requests from the Policy, and serves fs/* and
// terminal/* inside the checkout. The run ends on the prompt's stop reason.
//
// Update mapping and stop handling follow the GREY-37 spike
// (acp-opencode-spike): OpenCode never calls fs/* or terminal/*, asks for
// permission only when its config says "ask", and cancels the turn after a
// reject, which the runner records as a policy stop.
package acprunner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"go.uber.org/zap"

	agentsvc "github.com/holmes89/grey-seal/lib/greyseal/agent"
	"github.com/holmes89/grey-seal/lib/greyseal/agent/guard"
	"github.com/holmes89/grey-seal/lib/greyseal/agent/modelprofile"
	"github.com/holmes89/grey-seal/lib/greyseal/agent/policy"
	"github.com/holmes89/grey-seal/lib/repo/opencodeconfig"
)

// ProviderPrefix selects this runner: provider "acp:<agent>".
const ProviderPrefix = "acp:"

const (
	defaultRunTimeout      = 60 * time.Minute
	defaultHandshakeTime   = 2 * time.Minute
	defaultCancelGrace     = 30 * time.Second
	defaultTerminalTimeout = 5 * time.Minute
	streamPollInterval     = time.Second
)

// MCPServer is a remote MCP server handed to the agent at session/new.
// Header values are secrets: they go to the agent over stdio and are never
// logged or written anywhere.
type MCPServer struct {
	Name    string
	URL     string
	Headers map[string]string
}

// Usage is the agent's last usage_update for the run.
type Usage struct {
	Used, Size   int64
	CostAmount   float64
	CostCurrency string
}

var _ agentsvc.SessionRunner = (*SessionRunner)(nil)

// SessionRunner drives ACP agent runs.
type SessionRunner struct {
	launcher Launcher
	policies policy.Source
	policy   Policy // overrides the per-run gate when set
	profiles modelprofile.Source
	// allowances are each model's monthly allowance in USD, which a
	// profile's spend cap is a share of.
	allowances map[string]float64
	guard    *guard.Guard
	agents   map[string]bool
	mcp      []MCPServer
	goKey    string // OpenCode Go key, a run secret; never logged
	logger   *zap.Logger

	runTimeout      time.Duration
	handshakeTime   time.Duration
	cancelGrace     time.Duration
	terminalTimeout time.Duration

	mu       sync.Mutex
	sessions map[string]*session
}

// Option configures a SessionRunner.
type Option func(*SessionRunner)

// WithPolicySource sets where each run's RunPolicy comes from, by the
// request's role. The default is policy.Builtin: the builder and inspector
// policies as Honeybee seeds them. The policy gates permissions, writes and
// commands, sets the run's limits, and is checked against the diff before a
// finished run is reported.
func WithPolicySource(src policy.Source) Option { return func(r *SessionRunner) { r.policies = src } }

// WithModelProfiles sets where each run's model profile comes from, by
// role; its spend cap bounds the run. The default is modelprofile.Builtin.
func WithModelProfiles(src modelprofile.Source) Option {
	return func(r *SessionRunner) { r.profiles = src }
}

// WithAllowances sets each model's monthly allowance in USD (from the Go
// pricing page). A run whose profile has a spend cap needs its model's
// allowance: the cap is a share of it.
func WithAllowances(usd map[string]float64) Option {
	return func(r *SessionRunner) {
		r.allowances = map[string]float64{}
		for k, v := range usd {
			r.allowances[k] = v
		}
	}
}

// WithPolicy replaces the run policy's gate with p for permissions, writes
// and commands on every run. The run policy's limits and diff check still
// apply.
func WithPolicy(p Policy) Option { return func(r *SessionRunner) { r.policy = p } }

// WithGuard sets the loop guard. The default is a guard over an in-memory
// store; pass one over runstate's Redis store when REDIS_URL is set, or nil
// to turn the guard off.
func WithGuard(g *guard.Guard) Option { return func(r *SessionRunner) { r.guard = g } }

// WithGoAPIKey sets the OpenCode Go key that "acp:opencode" runs on an
// opencode-go model receive as a run secret (OPENCODE_GO_API_KEY in the
// agent's environment).
func WithGoAPIKey(key string) Option { return func(r *SessionRunner) { r.goKey = key } }

// WithMCPServers sets the MCP servers passed at session/new (Remora).
func WithMCPServers(servers ...MCPServer) Option {
	return func(r *SessionRunner) { r.mcp = append([]MCPServer(nil), servers...) }
}

// WithAgents sets the agent names accepted after "acp:". The default is
// "opencode".
func WithAgents(names ...string) Option {
	return func(r *SessionRunner) {
		r.agents = map[string]bool{}
		for _, n := range names {
			r.agents[n] = true
		}
	}
}

// WithTimeouts overrides the whole-run limit, the limit on initialize plus
// session/new, and how long a cancelled prompt gets to return.
func WithTimeouts(run, handshake, cancelGrace time.Duration) Option {
	return func(r *SessionRunner) { r.runTimeout, r.handshakeTime, r.cancelGrace = run, handshake, cancelGrace }
}

// NewSessionRunner builds a runner that starts agents with launcher.
func NewSessionRunner(launcher Launcher, logger *zap.Logger, opts ...Option) *SessionRunner {
	r := &SessionRunner{
		launcher:        launcher,
		policies:        policy.Builtin{},
		profiles:        modelprofile.Builtin{},
		guard:           guard.New(guard.NewMemoryStore(0)),
		agents:          map[string]bool{"opencode": true},
		logger:          logger,
		runTimeout:      defaultRunTimeout,
		handshakeTime:   defaultHandshakeTime,
		cancelGrace:     defaultCancelGrace,
		terminalTimeout: defaultTerminalTimeout,
		sessions:        map[string]*session{},
	}
	for _, o := range opts {
		o(r)
	}
	return r
}

// StartSession validates the provider, starts the run in the background and
// returns the runner's session ID at once.
func (r *SessionRunner) StartSession(ctx context.Context, req agentsvc.RunAgentTaskRequest) (string, error) {
	agent, ok := strings.CutPrefix(req.Provider, ProviderPrefix)
	if !ok || !r.agents[agent] {
		return "", fmt.Errorf("acprunner: unsupported provider %q (agents: %s)", req.Provider, strings.Join(r.agentNames(), ", "))
	}
	if strings.TrimSpace(req.TaskDescription) == "" {
		return "", fmt.Errorf("acprunner: task_description (the brief) is required")
	}
	env, err := r.agentEnv(agent, req.Model)
	if err != nil {
		return "", err
	}
	if r.policies == nil {
		return "", errors.New("acprunner: no run policy source")
	}
	rp, err := r.policies.RunPolicy(ctx, req.Role)
	if err != nil {
		// A run never starts without its policy.
		return "", fmt.Errorf("acprunner: run policy: %w", err)
	}
	capUSD, err := r.spendCap(ctx, req)
	if err != nil {
		return "", err
	}
	id := uuid.New().String()
	s := newSession()
	s.capUSD = capUSD
	r.mu.Lock()
	r.sessions[id] = s
	r.mu.Unlock()

	r.logger.Info("acp run starting", zap.String("session_id", id), zap.String("agent", agent), zap.String("model", req.Model), zap.String("policy", rp.Slug), zap.Float64("spend_cap_usd", capUSD))
	go r.run(id, agent, s, req, rp, env)
	return id, nil
}

// spendCap is the run's cap in USD from its role's model profile: a share of
// the model's monthly allowance. A capped profile without a known allowance
// for the model is refused, since the run couldn't be bounded.
func (r *SessionRunner) spendCap(ctx context.Context, req agentsvc.RunAgentTaskRequest) (float64, error) {
	if r.profiles == nil {
		return 0, nil
	}
	p, err := r.profiles.ModelProfile(ctx, req.Role)
	if err != nil {
		return 0, fmt.Errorf("acprunner: model profile: %w", err)
	}
	if p.SpendCapBps <= 0 {
		return 0, nil
	}
	allowance, ok := r.allowances[req.Model]
	if !ok || allowance <= 0 {
		return 0, fmt.Errorf("acprunner: no monthly allowance configured for %q; the %s profile's spend cap can't be enforced", req.Model, p.Slug)
	}
	return p.CapUSD(allowance), nil
}

// Spend returns the run's cumulative spend and its cap, both in USD (0 cap
// means none).
func (r *SessionRunner) Spend(sessionID string) (spentUSD, capUSD float64, err error) {
	s, err := r.session(sessionID)
	if err != nil {
		return 0, 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.usage.CostAmount, s.capUSD, nil
}

// agentEnv renders the agent's config for the requested model. Only
// OpenCode has one: its config and the Go key travel as env (see
// opencodeconfig).
func (r *SessionRunner) agentEnv(agent, model string) ([]string, error) {
	if agent != "opencode" {
		return nil, nil
	}
	env, err := opencodeconfig.RunEnv(model, r.goKey)
	if err != nil {
		return nil, fmt.Errorf("acprunner: %w", err)
	}
	return env, nil
}

func (r *SessionRunner) agentNames() []string {
	names := make([]string, 0, len(r.agents))
	for n := range r.agents {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func (r *SessionRunner) session(id string) (*session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.sessions[id]
	if !ok {
		return nil, fmt.Errorf("acprunner: unknown session %q", id)
	}
	return s, nil
}

// GetSessionStatus returns "running" or "terminated". The outcome is
// "failed" for a run that stopped with an error and "" otherwise; the stop
// reason itself is on StopReason and on the final event.
func (r *SessionRunner) GetSessionStatus(_ context.Context, sessionID string) (string, string, error) {
	s, err := r.session(sessionID)
	if err != nil {
		return "", "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == "terminated" && s.stopReason == agentsvc.StopReasonError {
		return s.status, "failed", nil
	}
	return s.status, "", nil
}

// StopReason returns the run's stop reason (agent.StopReason*), "" while it
// is running.
func (r *SessionRunner) StopReason(sessionID string) (string, error) {
	s, err := r.session(sessionID)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopReason, nil
}

var _ agentsvc.SessionController = (*SessionRunner)(nil)

// SteerSession cancels the turn in progress and prompts the agent with
// message once it has ended (a second session/prompt). A message sent
// before the session is set up joins the brief. Returns
// agent.ErrRunFinished once the run is stopping.
func (r *SessionRunner) SteerSession(_ context.Context, sessionID, message string) error {
	s, err := r.session(sessionID)
	if err != nil {
		return err
	}
	cancel, err := s.requestSteer(message)
	if err != nil {
		return err
	}
	if cancel != nil {
		cancel()
	}
	return nil
}

// CancelSession sends session/cancel and ends the run with stop reason
// cancelled and reason as its detail. Returns agent.ErrRunFinished once the
// run has stopped.
func (r *SessionRunner) CancelSession(_ context.Context, sessionID, reason string) error {
	s, err := r.session(sessionID)
	if err != nil {
		return err
	}
	cancel, err := s.requestCancel(reason)
	if err != nil {
		return err
	}
	if cancel != nil {
		cancel()
	}
	r.logger.Info("acp run cancel requested", zap.String("session_id", sessionID))
	return nil
}

// SessionStop returns the run's stop reason and detail, "" while it runs.
func (r *SessionRunner) SessionStop(_ context.Context, sessionID string) (string, string, error) {
	s, err := r.session(sessionID)
	if err != nil {
		return "", "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopReason, s.stopDetail, nil
}

// Refusals returns every policy refusal of the run, in order: the
// agent.policy messages the handoff lists.
func (r *SessionRunner) Refusals(sessionID string) ([]string, error) {
	s, err := r.session(sessionID)
	if err != nil {
		return nil, err
	}
	return s.refusalList(), nil
}

// Usage returns the last usage_update the agent sent.
func (r *SessionRunner) Usage(sessionID string) (Usage, error) {
	s, err := r.session(sessionID)
	if err != nil {
		return Usage{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.usage, nil
}

// StreamSession replays the run's events, tails new ones, and ends with
// session.status_terminated carrying the stop reason.
func (r *SessionRunner) StreamSession(ctx context.Context, sessionID string, stream func(agentsvc.AgentRunEvent) error) error {
	s, err := r.session(sessionID)
	if err != nil {
		return err
	}
	cursor := 0
	for {
		s.mu.Lock()
		pending := append([]agentsvc.AgentRunEvent(nil), s.events[cursor:]...)
		cursor = len(s.events)
		terminated, stop, acpStop, changed := s.status == "terminated", s.stopReason, s.acpStopReason, s.changed
		s.mu.Unlock()

		for _, e := range pending {
			if err := stream(e); err != nil {
				return err
			}
		}
		if terminated {
			return stream(agentsvc.AgentRunEvent{Type: agentsvc.EventTerminated, Status: stop, Message: acpStop})
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		case <-time.After(streamPollInterval):
		}
	}
}

// run drives one session from launch to stop reason.
func (r *SessionRunner) run(id, agent string, s *session, req agentsvc.RunAgentTaskRequest, rp policy.RunPolicy, env []string) {
	limit := r.runTimeout
	if rp.RunTimeout > 0 && rp.RunTimeout < limit {
		limit = rp.RunTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()

	stop, acpStop, detail, err := r.drive(ctx, id, agent, s, req, rp, limit, env)
	if err != nil {
		r.logger.Error("acp run failed", zap.String("session_id", id), zap.String("stop_reason", stop), zap.Error(err))
		s.emit(agentsvc.AgentRunEvent{Type: agentsvc.EventMessage, Message: "run failed: " + err.Error(), Status: "error"})
		if detail == "" {
			detail = err.Error()
		}
	}
	s.finish(stop, acpStop, detail)
	r.logger.Info("acp run finished", zap.String("session_id", id), zap.String("stop_reason", stop), zap.String("acp_stop_reason", acpStop))
}

func (r *SessionRunner) drive(ctx context.Context, id, agent string, s *session, req agentsvc.RunAgentTaskRequest, rp policy.RunPolicy, limit time.Duration, env []string) (stop, acpStop, detail string, err error) {
	proc, err := r.launcher.Launch(ctx, LaunchSpec{RunID: id, Agent: agent, Request: req, Env: env})
	if err != nil {
		return agentsvc.StopReasonError, "", "", fmt.Errorf("launch %s: %w", agent, err)
	}
	defer func() {
		if proc.Stop != nil {
			if serr := proc.Stop(); serr != nil {
				r.logger.Warn("acp run: stopping the agent", zap.String("session_id", id), zap.Error(serr))
			}
		}
	}()

	var terms *terminals
	if proc.Command != nil {
		cmdLimit := r.terminalTimeout
		if rp.CommandTimeout > 0 {
			cmdLimit = rp.CommandTimeout
		}
		terms = newTerminals(proc.Command, cmdLimit)
		defer terms.closeAll()
	}
	decide := r.policy
	if decide == nil {
		gate, err := policy.NewGate(rp, proc.Checkout)
		if err != nil {
			return agentsvc.StopReasonError, "", "", err
		}
		decide = gate
	}
	// The diff check's base: the commit the checkout starts at, before the
	// agent can change anything.
	base, err := policy.StartCommit(ctx, proc.Checkout)
	if err != nil {
		r.logger.Warn("acp run: no diff check (checkout has no start commit)", zap.String("session_id", id), zap.Error(err))
		base = ""
	}
	g := r.guard.WithLimit(rp.MaxFailedAttempts)
	if g != nil {
		defer func() {
			// The run is over; its guard state is no longer needed.
			if cerr := g.Clear(context.WithoutCancel(ctx), id); cerr != nil {
				r.logger.Warn("loop guard: clearing run state", zap.String("session_id", id), zap.Error(cerr))
			}
		}()
	}
	c, err := newGuardedClient(s, decide, g, id, proc.Checkout, terms, r.logger)
	if err != nil {
		return agentsvc.StopReasonError, "", "", err
	}
	conn := acp.NewClientSideConnection(c, proc.Stdin, proc.Stdout)
	// The SDK logs through slog's default logger; its records can carry
	// message payloads, so they are dropped. The runner logs what matters.
	conn.SetLogger(slog.New(slog.DiscardHandler))

	hctx, hcancel := context.WithTimeout(ctx, r.handshakeTime)
	defer hcancel()
	if _, err := conn.Initialize(hctx, acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersionNumber,
		ClientCapabilities: acp.ClientCapabilities{
			Fs:       acp.FileSystemCapabilities{ReadTextFile: true, WriteTextFile: true},
			Terminal: terms != nil,
		},
	}); err != nil {
		return failStop(err, ctx, hctx), "", "", fmt.Errorf("initialize: %w", err)
	}
	sess, err := conn.NewSession(hctx, acp.NewSessionRequest{Cwd: c.root, McpServers: r.mcpServers()})
	if err != nil {
		return failStop(err, ctx, hctx), "", "", fmt.Errorf("session/new: %w", err)
	}
	s.setACPSession(string(sess.SessionId))
	early, cancelled := s.setCancel(func() {
		cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), r.cancelGrace)
		defer ccancel()
		if err := conn.Cancel(cctx, acp.CancelNotification{SessionId: sess.SessionId}); err != nil {
			r.logger.Warn("acp run: session/cancel", zap.String("session_id", id), zap.Error(err))
		}
	})
	if cancelled {
		_, reason := s.cancelState()
		return agentsvc.StopReasonCancelled, "", reason, nil
	}

	// Steers that arrived before the session was set up join the brief.
	prompt := append([]string{req.TaskDescription}, early...)
	for {
		resp, err := r.prompt(ctx, conn, sess.SessionId, prompt)
		s.flushMessage()
		if err != nil {
			s.nextTurn(false)
			stop := failStop(err, ctx)
			return stop, "", r.stopDetail(stop, s, "", limit), fmt.Errorf("session/prompt: %w", err)
		}
		acpStop = string(resp.StopReason)
		refused := s.wasRefused()
		// A turn ended by a steer's cancel, or a finished turn, goes on
		// with the queued steer messages. A refusal that cancelled the turn,
		// the guard and the deadline end the run.
		mayContinue := s.tripped() == nil && s.budgetStop() == "" && ctx.Err() == nil &&
			(resp.StopReason == acp.StopReasonEndTurn || (resp.StopReason == acp.StopReasonCancelled && !refused))
		if msg, ok := s.nextTurn(mayContinue); ok {
			s.emit(agentsvc.AgentRunEvent{Type: agentsvc.EventSteered, Message: msg})
			r.logger.Info("acp run steered", zap.String("session_id", id))
			prompt = []string{msg}
			continue
		}
		stop, err := r.classify(ctx, s, resp.StopReason, refused)
		if err == nil && stop == agentsvc.StopReasonFinished && base != "" {
			stop, err = r.checkDiff(ctx, id, s, rp, proc.Checkout, base)
		}
		return stop, acpStop, r.stopDetail(stop, s, acpStop, limit), err
	}
}

// checkDiff is the backstop before a finished run's work can be pushed:
// any protected path changed since the start commit, with or without a
// permission request, fails the run with stop reason policy.
func (r *SessionRunner) checkDiff(ctx context.Context, id string, s *session, rp policy.RunPolicy, checkout, base string) (string, error) {
	changes, err := policy.CheckDiff(context.WithoutCancel(ctx), rp, checkout, base)
	if err != nil {
		return agentsvc.StopReasonError, fmt.Errorf("diff check: %w", err)
	}
	if len(changes) == 0 {
		return agentsvc.StopReasonFinished, nil
	}
	msg := "diff check: " + policy.DescribeChanges(changes)
	s.refused(msg)
	r.logger.Info("acp run failed the diff check", zap.String("session_id", id), zap.Int("protected_changes", len(changes)))
	return agentsvc.StopReasonPolicy, nil
}

// classify maps a final turn's ACP stop reason to the run's stop reason.
func (r *SessionRunner) classify(ctx context.Context, s *session, acpStop acp.StopReason, refused bool) (string, error) {
	if s.budgetStop() != "" {
		// The spend cap cancelled the session.
		return agentsvc.StopReasonBudget, nil
	}
	if s.tripped() != nil {
		// The guard cancelled the session; whatever the agent answered,
		// the run stopped on the guard.
		return agentsvc.StopReasonLoopGuard, nil
	}
	cancelReq, _ := s.cancelState()
	switch acpStop {
	case acp.StopReasonEndTurn:
		if cancelReq {
			// Cancelled as the turn ended on its own: the run still stops
			// as cancelled.
			return agentsvc.StopReasonCancelled, nil
		}
		s.emit(agentsvc.AgentRunEvent{Type: agentsvc.EventIdle, Status: "idle"})
		return agentsvc.StopReasonFinished, nil
	case acp.StopReasonCancelled:
		switch {
		case ctx.Err() != nil:
			return agentsvc.StopReasonTimeout, nil
		case cancelReq:
			return agentsvc.StopReasonCancelled, nil
		case refused:
			return agentsvc.StopReasonPolicy, nil
		default:
			return agentsvc.StopReasonCancelled, nil
		}
	default: // max_tokens, max_turn_requests, refusal
		return agentsvc.StopReasonError, fmt.Errorf("agent stopped: %s", acpStop)
	}
}

// stopDetail is the line recorded with the stop reason.
func (r *SessionRunner) stopDetail(stop string, s *session, acpStop string, limit time.Duration) string {
	switch stop {
	case agentsvc.StopReasonCancelled:
		if _, reason := s.cancelState(); reason != "" {
			return reason
		}
		return "cancelled by the agent"
	case agentsvc.StopReasonLoopGuard:
		if t := s.tripped(); t != nil {
			return t.Message()
		}
	case agentsvc.StopReasonPolicy:
		return s.refusalDetail()
	case agentsvc.StopReasonBudget:
		return s.budgetStop()
	case agentsvc.StopReasonTimeout:
		return fmt.Sprintf("run time limit (%s) reached", limit)
	case agentsvc.StopReasonError:
		if acpStop != "" {
			return "agent stopped: " + acpStop
		}
	}
	return ""
}

// prompt sends one prompt (the brief, or a steer message) and waits for the
// stop reason. When the run's deadline passes it sends session/cancel and
// gives the agent cancelGrace to end the turn.
func (r *SessionRunner) prompt(ctx context.Context, conn *acp.ClientSideConnection, sid acp.SessionId, text []string) (acp.PromptResponse, error) {
	blocks := make([]acp.ContentBlock, 0, len(text))
	for _, t := range text {
		blocks = append(blocks, acp.TextBlock(t))
	}
	pctx, pcancel := context.WithCancel(context.WithoutCancel(ctx))
	defer pcancel()
	type result struct {
		resp acp.PromptResponse
		err  error
	}
	done := make(chan result, 1)
	go func() {
		resp, err := conn.Prompt(pctx, acp.PromptRequest{SessionId: sid, Prompt: blocks})
		done <- result{resp, err}
	}()
	select {
	case res := <-done:
		return res.resp, res.err
	case <-ctx.Done():
	}
	cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), r.cancelGrace)
	defer ccancel()
	_ = conn.Cancel(cctx, acp.CancelNotification{SessionId: sid}) //nolint:errcheck // best effort; the grace timer below bounds the wait
	select {
	case res := <-done:
		return res.resp, res.err
	case <-cctx.Done():
		return acp.PromptResponse{}, ctx.Err()
	}
}

func (r *SessionRunner) mcpServers() []acp.McpServer {
	out := make([]acp.McpServer, 0, len(r.mcp))
	for _, m := range r.mcp {
		headers := make([]acp.HttpHeader, 0, len(m.Headers))
		names := make([]string, 0, len(m.Headers))
		for k := range m.Headers {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			headers = append(headers, acp.HttpHeader{Name: k, Value: m.Headers[k]})
		}
		out = append(out, acp.McpServer{Http: &acp.McpServerHttpInline{Name: m.Name, Url: m.URL, Headers: headers, Type: "http"}})
	}
	return out
}

// failStop classifies a failed call: timeout when any of the contexts it
// ran under had expired, error otherwise.
func failStop(err error, ctxs ...context.Context) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return agentsvc.StopReasonTimeout
	}
	for _, c := range ctxs {
		if c.Err() != nil {
			return agentsvc.StopReasonTimeout
		}
	}
	return agentsvc.StopReasonError
}
