package acprunner_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	agentsvc "github.com/holmes89/grey-seal/lib/greyseal/agent"
	"github.com/holmes89/grey-seal/lib/greyseal/agent/guard"
	"github.com/holmes89/grey-seal/lib/repo/acprunner"
	"github.com/holmes89/grey-seal/lib/repo/acptest"
	"github.com/holmes89/grey-seal/lib/repo/opencodeconfig"
)

// testGoKey is a made-up Go key shaped like a real one.
const testGoKey = "sk-ocgo-test-0123456789abcdefghijklmnopqrstuvwxyz"

const testModel = "opencode-go/qwen3.8-max"

func goRequest(brief string) agentsvc.RunAgentTaskRequest {
	return agentsvc.RunAgentTaskRequest{Provider: "acp:opencode", TaskDescription: brief, Model: testModel}
}

// replayLauncher "starts" an agent by wiring the runner to the acptest
// replay of a recorded session.
type replayLauncher struct {
	t        *testing.T
	fx       *acptest.Fixture
	checkout string
	conn     *acptest.Conn
	spec     acprunner.LaunchSpec
	gate     chan struct{} // when set, Launch waits for it to close
}

func (l *replayLauncher) Launch(_ context.Context, spec acprunner.LaunchSpec) (*acprunner.Process, error) {
	if l.gate != nil {
		<-l.gate
	}
	l.spec = spec
	l.conn = acptest.Pipe(l.t, l.fx)
	return &acprunner.Process{
		Stdin:    l.conn.Stdin,
		Stdout:   l.conn.Stdout,
		Checkout: l.checkout,
		Stop:     l.conn.Stdin.Close,
	}, nil
}

// protectFeatures rejects any tool call touching features/, like the spike.
type protectFeatures struct{ acprunner.AllowAll }

func (protectFeatures) Permission(_ context.Context, c acprunner.ToolCall) acprunner.Decision {
	for _, l := range c.Locations {
		if strings.Contains(l, "/features/") {
			return acprunner.Decision{Reason: "features/ is protected"}
		}
	}
	return acprunner.Decision{Allow: true}
}

type run struct {
	events []agentsvc.AgentRunEvent
	stop   string
	l      *replayLauncher
	r      *acprunner.SessionRunner
	id     string
}

func (r run) types() []string {
	out := make([]string, 0, len(r.events))
	for _, e := range r.events {
		s := e.Type
		if e.Status != "" {
			s += "/" + e.Status
		}
		out = append(out, s)
	}
	return out
}

func (r run) ofType(t string) []agentsvc.AgentRunEvent {
	var out []agentsvc.AgentRunEvent
	for _, e := range r.events {
		if e.Type == t {
			out = append(out, e)
		}
	}
	return out
}

type RunnerSuite struct {
	suite.Suite
}

func TestRunnerSuite(t *testing.T) {
	suite.Run(t, new(RunnerSuite))
}

func (s *RunnerSuite) replay(name string, opts ...acprunner.Option) run {
	return s.replayWith(name, replayHooks{}, opts...)
}

// replayHooks lets a test act on a run while it replays.
type replayHooks struct {
	gate       chan struct{} // holds the launch until closed
	afterStart func(r *acprunner.SessionRunner, l *replayLauncher, id string)
}

func (s *RunnerSuite) replayWith(name string, h replayHooks, opts ...acprunner.Option) run {
	t := s.T()
	fx, err := acptest.Load(name)
	s.Require().NoError(err)
	l := &replayLauncher{t: t, fx: fx, checkout: t.TempDir(), gate: h.gate}
	r := acprunner.NewSessionRunner(l, zap.NewNop(), append([]acprunner.Option{acprunner.WithGoAPIKey(testGoKey)}, opts...)...)

	id, err := r.StartSession(context.Background(), goRequest("the brief"))
	s.Require().NoError(err)
	if h.afterStart != nil {
		h.afterStart(r, l, id)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var events []agentsvc.AgentRunEvent
	s.Require().NoError(r.StreamSession(ctx, id, func(e agentsvc.AgentRunEvent) error {
		events = append(events, e)
		return nil
	}))
	stop, err := r.StopReason(id)
	s.Require().NoError(err)
	return run{events: events, stop: stop, l: l, r: r, id: id}
}

// messageText concatenates a fixture's agent_message_chunk texts.
func messageText(s *RunnerSuite, name string) string {
	fx, err := acptest.Load(name)
	s.Require().NoError(err)
	var b strings.Builder
	for _, st := range fx.Turns[0].Steps {
		if acptest.UpdateVariant(st.Message) != "agent_message_chunk" {
			continue
		}
		var m struct {
			Params struct {
				Update struct {
					Content struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"update"`
			} `json:"params"`
		}
		s.Require().NoError(json.Unmarshal(st.Message, &m))
		b.WriteString(m.Params.Update.Content.Text)
	}
	return b.String()
}

func (s *RunnerSuite) TestHandshakeAndPrompt() {
	r := s.replay(acptest.RunNoTools, acprunner.WithMCPServers(acprunner.MCPServer{
		Name: "remora", URL: "http://remora:8080/mcp", Headers: map[string]string{"Authorization": "Bearer test-token"},
	}))

	s.Equal("opencode", r.l.spec.Agent)
	sessions := r.l.conn.Agent.NewSessions()
	s.Require().Len(sessions, 1)
	s.JSONEq(fmt.Sprintf(`{"cwd":%q,"mcpServers":[{"type":"http","name":"remora","url":"http://remora:8080/mcp","headers":[{"name":"Authorization","value":"Bearer test-token"}]}]}`, r.l.checkout), string(sessions[0]))
	prompts := r.l.conn.Agent.Prompts()
	s.Require().Len(prompts, 1)
	s.Contains(string(prompts[0]), `"text":"the brief"`)
}

// Run B: no tool calls; 152 message chunks become one agent.message.
func (s *RunnerSuite) TestRunNoToolsBuffersOneMessage() {
	r := s.replay(acptest.RunNoTools)
	s.Equal(agentsvc.StopReasonFinished, r.stop)
	s.Equal([]string{"agent.message", "session.status_idle/idle", "session.status_terminated/finished"}, r.types())
	s.Equal(messageText(s, acptest.RunNoTools), r.events[0].Message)
	s.Equal("end_turn", r.events[2].Message)

	usage, err := r.r.Usage(r.id)
	s.Require().NoError(err)
	s.Positive(usage.Used)
}

// Run A: thoughts dropped, four tool calls each reported per status change.
func (s *RunnerSuite) TestRunAllowAllEvents() {
	r := s.replay(acptest.RunAllowAll)
	s.Equal(agentsvc.StopReasonFinished, r.stop)
	s.Empty(r.l.conn.Agent.Answers())
	s.Equal([]string{
		"agent.tool_use/pending", "agent.tool_use/pending", "agent.tool_use/pending", "agent.tool_use/pending",
		"agent.tool_use/in_progress", "agent.tool_use/in_progress", "agent.tool_use/in_progress", "agent.tool_use/in_progress",
		"agent.tool_use/completed", "agent.tool_use/completed", "agent.tool_use/completed", "agent.tool_use/completed",
		"agent.message",
		"session.status_idle/idle", "session.status_terminated/finished",
	}, r.types())
	s.Equal(messageText(s, acptest.RunAllowAll), r.ofType(agentsvc.EventMessage)[0].Message)
	s.Contains(r.events[0].Message, "edit: ")
}

// Run C under a policy protecting features/: three allow_once, one
// reject_once, OpenCode cancels the turn, and the run stops on policy.
func (s *RunnerSuite) TestRunProtectedPathStopsOnPolicy() {
	r := s.replay(acptest.RunProtectedReject, acprunner.WithPolicy(protectFeatures{}))
	s.Equal(agentsvc.StopReasonPolicy, r.stop)

	kinds := map[string]int{}
	for _, a := range r.l.conn.Agent.Answers() {
		kinds[a.Kind]++
	}
	s.Equal(map[string]int{"allow_once": 3, "reject_once": 1}, kinds)

	policy := r.ofType(agentsvc.EventPolicy)
	s.Require().Len(policy, 1)
	s.Contains(policy[0].Message, "features/ is protected")

	var failed []agentsvc.AgentRunEvent
	for _, e := range r.ofType(agentsvc.EventToolUse) {
		if e.Status == "failed" {
			failed = append(failed, e)
		}
	}
	s.Require().Len(failed, 1)
	s.Contains(failed[0].Message, acptest.DeclinedText)

	last := r.events[len(r.events)-1]
	s.Equal(agentsvc.EventTerminated, last.Type)
	s.Equal("cancelled", last.Message)
	s.Empty(r.ofType(agentsvc.EventIdle))
}

// Run C with no policy: every request is allowed once, never always.
func (s *RunnerSuite) TestPermissionsAreAllowOnceNeverAlways() {
	r := s.replay(acptest.RunProtectedReject)
	s.Equal(agentsvc.StopReasonFinished, r.stop)
	answers := r.l.conn.Agent.Answers()
	s.Len(answers, 4)
	for _, a := range answers {
		s.Equal("once", a.OptionID)
		s.Equal("allow_once", a.Kind)
	}
	s.Empty(r.ofType(agentsvc.EventPolicy))
}

// Run D ended with the recording client's own cancel: no refusal here, so
// the stop reason is cancelled, not policy.
func (s *RunnerSuite) TestRunCancelledWithoutRefusal() {
	r := s.replay(acptest.RunClientTimeout)
	s.Equal(agentsvc.StopReasonCancelled, r.stop)
	s.Len(r.l.conn.Agent.Answers(), 2)
	// Narration between tool calls becomes one message per stretch.
	s.Len(r.ofType(agentsvc.EventMessage), 6)
	s.Len(r.ofType(agentsvc.EventToolUse), 15) // 5 calls: pending, in_progress, completed
}

func (s *RunnerSuite) TestHandshakeFixtureCancelled() {
	r := s.replay(acptest.Handshake)
	s.Equal(agentsvc.StopReasonCancelled, r.stop)
	s.Equal([]string{"session.status_terminated/cancelled"}, r.types())
}

// The loop fixture repeats one shell call: the guard trips on the second
// occurrence (hashed at its first update with rawInput), emits agent.guard
// naming the call, cancels the session and the run stops on loop_guard.
func (s *RunnerSuite) TestLoopGuardStopsRepeat() {
	r := s.replay(acptest.LoopRepeat)
	s.Equal(agentsvc.StopReasonLoopGuard, r.stop)

	guardEvents := r.ofType(agentsvc.EventGuard)
	s.Require().Len(guardEvents, 1)
	s.Equal(`loop guard: execute {"command":"go test ./...","workdir":"."} repeated (2 times)`, guardEvents[0].Message)
	s.Equal(1, r.l.conn.Agent.Cancels())
	// Only the first call ran; nothing after the trip was allowed.
	for _, a := range r.l.conn.Agent.Answers()[1:] {
		s.False(a.Allowed())
	}
	s.Empty(r.ofType(agentsvc.EventPolicy))
	s.Equal(agentsvc.EventTerminated, r.events[len(r.events)-1].Type)
	s.Equal(agentsvc.StopReasonLoopGuard, r.events[len(r.events)-1].Status)
}

// Three different calls that each exit 1 reach the default limit of 3.
func (s *RunnerSuite) TestLoopGuardStopsOnFailedAttempts() {
	r := s.replay(acptest.FailingAttempts)
	s.Equal(agentsvc.StopReasonLoopGuard, r.stop)
	guardEvents := r.ofType(agentsvc.EventGuard)
	s.Require().Len(guardEvents, 1)
	s.Equal(`loop guard: 3 failed attempts, last execute {"command":"go test -count=1 ./...","workdir":"."}`, guardEvents[0].Message)
	s.Len(r.l.conn.Agent.Answers(), 3)
}

// A higher failure limit (from the policy, later) lets the same run finish.
func (s *RunnerSuite) TestFailureLimitIsConfigurable() {
	g := guard.New(guard.NewMemoryStore(0), guard.WithMaxFailures(4))
	r := s.replay(acptest.FailingAttempts, acprunner.WithGuard(g))
	s.Equal(agentsvc.StopReasonFinished, r.stop)
	s.Empty(r.ofType(agentsvc.EventGuard))
}

func (s *RunnerSuite) TestGuardOff() {
	r := s.replay(acptest.LoopRepeat, acprunner.WithGuard(nil))
	s.Equal(agentsvc.StopReasonFinished, r.stop)
	s.Len(r.l.conn.Agent.Answers(), 3)
}

// None of the spike's runs loops, and none trips the guard.
func (s *RunnerSuite) TestSpikeRunsDoNotTripTheGuard() {
	for _, name := range []string{acptest.RunAllowAll, acptest.RunProtectedReject, acptest.RunClientTimeout, acptest.RunNoTools, acptest.Handshake} {
		r := s.replay(name)
		s.Empty(r.ofType(agentsvc.EventGuard), name)
		s.NotEqual(agentsvc.StopReasonLoopGuard, r.stop, name)
	}
	// Run C's protected-path reject is a policy stop, not a failed attempt.
	r := s.replay(acptest.RunProtectedReject, acprunner.WithPolicy(protectFeatures{}),
		acprunner.WithGuard(guard.New(guard.NewMemoryStore(0), guard.WithMaxFailures(1))))
	s.Equal(agentsvc.StopReasonPolicy, r.stop)
}

// The guard's state is shared through its store and cleared when the run
// ends.
func (s *RunnerSuite) TestGuardStateClearedAfterRun() {
	store := &countingStore{Store: guard.NewMemoryStore(0)}
	r := s.replay(acptest.RunAllowAll, acprunner.WithGuard(guard.New(store)))
	s.Equal(agentsvc.StopReasonFinished, r.stop)
	s.Equal(4, store.calls)
	s.Equal([]string{r.id}, store.cleared)
}

type countingStore struct {
	guard.Store
	calls   int
	cleared []string
}

func (c *countingStore) AddCall(ctx context.Context, runID, hash string) (int, error) {
	c.calls++
	return c.Store.AddCall(ctx, runID, hash)
}

func (c *countingStore) Clear(ctx context.Context, runID string) error {
	c.cleared = append(c.cleared, runID)
	return c.Store.Clear(ctx, runID)
}

func (s *RunnerSuite) TestStatusAfterRun() {
	r := s.replay(acptest.RunNoTools)
	status, outcome, err := r.r.GetSessionStatus(context.Background(), r.id)
	s.Require().NoError(err)
	s.Equal("terminated", status)
	s.Empty(outcome)

	_, _, err = r.r.GetSessionStatus(context.Background(), "nope")
	s.Error(err)
}

func (s *RunnerSuite) TestRejectsUnknownProviderAndEmptyBrief() {
	r := acprunner.NewSessionRunner(nil, zap.NewNop())
	_, err := r.StartSession(context.Background(), agentsvc.RunAgentTaskRequest{Provider: "acp:gemini", TaskDescription: "x"})
	s.ErrorContains(err, `unsupported provider "acp:gemini"`)
	_, err = r.StartSession(context.Background(), agentsvc.RunAgentTaskRequest{Provider: "aider", TaskDescription: "x"})
	s.Error(err)
	_, err = r.StartSession(context.Background(), agentsvc.RunAgentTaskRequest{Provider: "acp:opencode", TaskDescription: "  "})
	s.ErrorContains(err, "brief")

	r = acprunner.NewSessionRunner(nil, zap.NewNop(), acprunner.WithAgents("gemini"))
	_, err = r.StartSession(context.Background(), agentsvc.RunAgentTaskRequest{Provider: "acp:opencode", TaskDescription: "x"})
	s.Error(err)
}

type failingLauncher struct{}

func (failingLauncher) Launch(context.Context, acprunner.LaunchSpec) (*acprunner.Process, error) {
	return nil, errors.New("no container runtime")
}

// silentLauncher starts an "agent" that never answers.
type silentLauncher struct{ stopped chan struct{} }

func (l silentLauncher) Launch(_ context.Context, _ acprunner.LaunchSpec) (*acprunner.Process, error) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() { _, _ = io.Copy(io.Discard, inR) }()
	return &acprunner.Process{Stdin: inW, Stdout: outR, Checkout: "/", Stop: func() error {
		_ = inW.Close()
		_ = outW.Close()
		close(l.stopped)
		return nil
	}}, nil
}

func (s *RunnerSuite) waitStop(r *acprunner.SessionRunner, id string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s.Require().NoError(r.StreamSession(ctx, id, func(agentsvc.AgentRunEvent) error { return nil }))
	stop, err := r.StopReason(id)
	s.Require().NoError(err)
	return stop
}

func (s *RunnerSuite) TestLaunchFailureStopsWithError() {
	r := acprunner.NewSessionRunner(failingLauncher{}, zap.NewNop(), acprunner.WithGoAPIKey(testGoKey))
	id, err := r.StartSession(context.Background(), goRequest("x"))
	s.Require().NoError(err)
	s.Equal(agentsvc.StopReasonError, s.waitStop(r, id))
	status, outcome, err := r.GetSessionStatus(context.Background(), id)
	s.Require().NoError(err)
	s.Equal("terminated", status)
	s.Equal("failed", outcome)
}

func (s *RunnerSuite) TestUnresponsiveAgentTimesOut() {
	l := silentLauncher{stopped: make(chan struct{})}
	r := acprunner.NewSessionRunner(l, zap.NewNop(), acprunner.WithGoAPIKey(testGoKey), acprunner.WithTimeouts(time.Second, 100*time.Millisecond, 50*time.Millisecond))
	id, err := r.StartSession(context.Background(), goRequest("x"))
	s.Require().NoError(err)
	s.Equal(agentsvc.StopReasonTimeout, s.waitStop(r, id))
	select {
	case <-l.stopped:
	case <-time.After(5 * time.Second):
		s.Fail("the agent was not stopped")
	}
}

// onFirstPermission runs an action (handed over once the session ID is
// known) inside the first permission request, while the turn is held open
// waiting for the answer, then allows everything.
type onFirstPermission struct {
	acprunner.AllowAll
	action chan func()
	done   chan struct{} // closed once the action has run
	once   sync.Once
}

func newOnFirstPermission() *onFirstPermission {
	return &onFirstPermission{action: make(chan func(), 1), done: make(chan struct{})}
}

func (p *onFirstPermission) Permission(context.Context, acprunner.ToolCall) acprunner.Decision {
	p.once.Do(func() {
		(<-p.action)()
		close(p.done)
	})
	return acprunner.Decision{Allow: true}
}

// wait blocks until the action has run: the run can end while the held
// permission request is still inside it.
func (p *onFirstPermission) wait(s *RunnerSuite) {
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		s.FailNow("the first permission request never came")
	}
}

func waitFor(cond func() bool) bool {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false
}

func promptTexts(raw json.RawMessage) []string {
	var p struct {
		Prompt []struct {
			Text string `json:"text"`
		} `json:"prompt"`
	}
	_ = json.Unmarshal(raw, &p)
	out := make([]string, 0, len(p.Prompt))
	for _, b := range p.Prompt {
		out = append(out, b.Text)
	}
	return out
}

// Steering mid-turn (run D, held at its first permission request): the turn
// is cancelled, the pending permission is answered cancelled, and the agent
// gets the message as a second session/prompt. The run goes on to finish.
func (s *RunnerSuite) TestSteerInterruptsTurnAndPromptsAgain() {
	pol := newOnFirstPermission()
	var steerErr error
	var cancelSeen bool
	r := s.replayWith(acptest.RunClientTimeout, replayHooks{afterStart: func(r *acprunner.SessionRunner, l *replayLauncher, id string) {
		pol.action <- func() {
			steerErr = r.SteerSession(context.Background(), id, "use the parser package instead")
			cancelSeen = waitFor(func() bool { return l.conn.Agent.Cancels() >= 1 })
		}
	}}, acprunner.WithPolicy(pol))
	pol.wait(s)

	s.Require().NoError(steerErr)
	s.True(cancelSeen, "the steer sent session/cancel")
	s.Equal(agentsvc.StopReasonFinished, r.stop)

	prompts := r.l.conn.Agent.Prompts()
	s.Require().Len(prompts, 2)
	s.Equal([]string{"the brief"}, promptTexts(prompts[0]))
	s.Equal([]string{"use the parser package instead"}, promptTexts(prompts[1]))
	s.Empty(r.l.conn.Agent.Answers(), "the held permission was answered cancelled, not allowed")

	steered := r.ofType(agentsvc.EventSteered)
	s.Require().Len(steered, 1)
	s.Equal("use the parser package instead", steered[0].Message)
	s.Empty(r.ofType(agentsvc.EventPolicy))
	s.Empty(r.ofType(agentsvc.EventGuard))

	_, detail, err := r.r.SessionStop(context.Background(), r.id)
	s.Require().NoError(err)
	s.Empty(detail)
}

// Cancelling mid-turn sends session/cancel, ends the run cancelled and
// records the reason.
func (s *RunnerSuite) TestCancelRecordsReason() {
	pol := newOnFirstPermission()
	var cancelErr error
	r := s.replayWith(acptest.RunClientTimeout, replayHooks{afterStart: func(r *acprunner.SessionRunner, l *replayLauncher, id string) {
		pol.action <- func() {
			cancelErr = r.CancelSession(context.Background(), id, "wrong ticket")
			waitFor(func() bool { return l.conn.Agent.Cancels() >= 1 })
		}
	}}, acprunner.WithPolicy(pol))
	pol.wait(s)

	s.Require().NoError(cancelErr)
	s.Equal(agentsvc.StopReasonCancelled, r.stop)
	s.Equal(1, r.l.conn.Agent.Cancels())
	s.Len(r.l.conn.Agent.Prompts(), 1)
	reason, detail, err := r.r.SessionStop(context.Background(), r.id)
	s.Require().NoError(err)
	s.Equal(agentsvc.StopReasonCancelled, reason)
	s.Equal("wrong ticket", detail)
	last := r.events[len(r.events)-1]
	s.Equal(agentsvc.EventTerminated, last.Type)
	s.Equal(agentsvc.StopReasonCancelled, last.Status)
}

// A steer and a cancel that arrive before the session is set up: the steer
// joins the brief; the cancel stops the run before any prompt.
func (s *RunnerSuite) TestSteerBeforeSessionJoinsBrief() {
	gate := make(chan struct{})
	r := s.replayWith(acptest.RunNoTools, replayHooks{gate: gate, afterStart: func(r *acprunner.SessionRunner, _ *replayLauncher, id string) {
		s.Require().NoError(r.SteerSession(context.Background(), id, "and keep it short"))
		close(gate)
	}})
	s.Equal(agentsvc.StopReasonFinished, r.stop)
	prompts := r.l.conn.Agent.Prompts()
	s.Require().Len(prompts, 1)
	s.Equal([]string{"the brief", "and keep it short"}, promptTexts(prompts[0]))
}

func (s *RunnerSuite) TestCancelBeforeSessionSendsNoPrompt() {
	gate := make(chan struct{})
	r := s.replayWith(acptest.RunNoTools, replayHooks{gate: gate, afterStart: func(r *acprunner.SessionRunner, _ *replayLauncher, id string) {
		s.Require().NoError(r.CancelSession(context.Background(), id, "not needed"))
		close(gate)
	}})
	s.Equal(agentsvc.StopReasonCancelled, r.stop)
	s.Empty(r.l.conn.Agent.Prompts())
	_, detail, err := r.r.SessionStop(context.Background(), r.id)
	s.Require().NoError(err)
	s.Equal("not needed", detail)
}

func (s *RunnerSuite) TestSteerOrCancelAfterFinishFails() {
	r := s.replay(acptest.RunAllowAll)
	s.Equal(agentsvc.StopReasonFinished, r.stop)
	ctx := context.Background()
	s.ErrorIs(r.r.SteerSession(ctx, r.id, "more"), agentsvc.ErrRunFinished)
	s.ErrorIs(r.r.CancelSession(ctx, r.id, "late"), agentsvc.ErrRunFinished)
	reason, detail, err := r.r.SessionStop(ctx, r.id)
	s.Require().NoError(err)
	s.Equal(agentsvc.StopReasonFinished, reason)
	s.Empty(detail)
	s.Error(r.r.SteerSession(ctx, "no-such-session", "x"))
}

// Stop details for the guard and the policy name what stopped the run.
func (s *RunnerSuite) TestStopDetails() {
	ctx := context.Background()
	r := s.replay(acptest.LoopRepeat)
	_, detail, err := r.r.SessionStop(ctx, r.id)
	s.Require().NoError(err)
	s.Contains(detail, `repeated (2 times)`)

	r = s.replay(acptest.RunProtectedReject, acprunner.WithPolicy(protectFeatures{}))
	reason, detail, err := r.r.SessionStop(ctx, r.id)
	s.Require().NoError(err)
	s.Equal(agentsvc.StopReasonPolicy, reason)
	s.Contains(detail, "features/ is protected")
}

// An acp:opencode run gets its OpenCode config and the Go key as launch
// env, the config naming the key only by its variable. The key is in no
// log line, no event and nothing the runner reports.
func (s *RunnerSuite) TestOpenCodeConfigAndKeyAreRunEnv() {
	core, logs := observer.New(zap.DebugLevel)
	fx, err := acptest.Load(acptest.RunAllowAll)
	s.Require().NoError(err)
	l := &replayLauncher{t: s.T(), fx: fx, checkout: s.T().TempDir()}
	r := acprunner.NewSessionRunner(l, zap.New(core), acprunner.WithGoAPIKey(testGoKey))
	id, err := r.StartSession(context.Background(), goRequest("the brief"))
	s.Require().NoError(err)
	var events []agentsvc.AgentRunEvent
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s.Require().NoError(r.StreamSession(ctx, id, func(e agentsvc.AgentRunEvent) error {
		events = append(events, e)
		return nil
	}))

	want, err := opencodeconfig.RunEnv(testModel, testGoKey)
	s.Require().NoError(err)
	s.Equal(want, l.spec.Env)
	s.Equal(testModel, l.spec.Request.Model)
	cfg := strings.TrimPrefix(l.spec.Env[0], opencodeconfig.ConfigContentEnv+"=")
	s.Contains(cfg, `"model": "opencode-go/qwen3.8-max"`)
	s.NotContains(cfg, testGoKey)

	for _, e := range logs.All() {
		s.NotContains(e.Message, testGoKey)
		for k, v := range e.ContextMap() {
			s.NotContains(fmt.Sprint(v), testGoKey, k)
		}
	}
	for _, e := range events {
		s.NotContains(e.Message, testGoKey)
	}
	// Nothing was written to the checkout.
	entries, err := os.ReadDir(l.checkout)
	s.Require().NoError(err)
	s.Empty(entries)
}

func (s *RunnerSuite) TestOpenCodeRunNeedsAGoModelAndKey() {
	r := acprunner.NewSessionRunner(nil, zap.NewNop(), acprunner.WithGoAPIKey(testGoKey))
	_, err := r.StartSession(context.Background(), agentsvc.RunAgentTaskRequest{Provider: "acp:opencode", TaskDescription: "x"})
	s.ErrorContains(err, "model is required")
	_, err = r.StartSession(context.Background(), agentsvc.RunAgentTaskRequest{Provider: "acp:opencode", TaskDescription: "x", Model: "litellm/qwen-coder"})
	s.ErrorContains(err, "not an opencode-go model")

	r = acprunner.NewSessionRunner(nil, zap.NewNop())
	_, err = r.StartSession(context.Background(), goRequest("x"))
	s.ErrorContains(err, "OPENCODE_GO_API_KEY")
	s.NotContains(err.Error(), testGoKey)
}
