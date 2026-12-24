package acprunner_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
	"go.uber.org/zap"

	agentsvc "github.com/holmes89/grey-seal/lib/greyseal/agent"
	"github.com/holmes89/grey-seal/lib/repo/acprunner"
	"github.com/holmes89/grey-seal/lib/repo/acptest"
)

// replayLauncher "starts" an agent by wiring the runner to the acptest
// replay of a recorded session.
type replayLauncher struct {
	t        *testing.T
	fx       *acptest.Fixture
	checkout string
	conn     *acptest.Conn
	spec     acprunner.LaunchSpec
}

func (l *replayLauncher) Launch(_ context.Context, spec acprunner.LaunchSpec) (*acprunner.Process, error) {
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
	t := s.T()
	fx, err := acptest.Load(name)
	s.Require().NoError(err)
	l := &replayLauncher{t: t, fx: fx, checkout: t.TempDir()}
	r := acprunner.NewSessionRunner(l, zap.NewNop(), opts...)

	id, err := r.StartSession(context.Background(), agentsvc.RunAgentTaskRequest{Provider: "acp:opencode", TaskDescription: "the brief"})
	s.Require().NoError(err)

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

func (s *RunnerSuite) TestLoopFixtureRunsToEndWithoutGuard() {
	r := s.replay(acptest.LoopRepeat)
	s.Equal(agentsvc.StopReasonFinished, r.stop)
	s.Len(r.l.conn.Agent.Answers(), 3)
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
	r := acprunner.NewSessionRunner(failingLauncher{}, zap.NewNop())
	id, err := r.StartSession(context.Background(), agentsvc.RunAgentTaskRequest{Provider: "acp:opencode", TaskDescription: "x"})
	s.Require().NoError(err)
	s.Equal(agentsvc.StopReasonError, s.waitStop(r, id))
	status, outcome, err := r.GetSessionStatus(context.Background(), id)
	s.Require().NoError(err)
	s.Equal("terminated", status)
	s.Equal("failed", outcome)
}

func (s *RunnerSuite) TestUnresponsiveAgentTimesOut() {
	l := silentLauncher{stopped: make(chan struct{})}
	r := acprunner.NewSessionRunner(l, zap.NewNop(), acprunner.WithTimeouts(time.Second, 100*time.Millisecond, 50*time.Millisecond))
	id, err := r.StartSession(context.Background(), agentsvc.RunAgentTaskRequest{Provider: "acp:opencode", TaskDescription: "x"})
	s.Require().NoError(err)
	s.Equal(agentsvc.StopReasonTimeout, s.waitStop(r, id))
	select {
	case <-l.stopped:
	case <-time.After(5 * time.Second):
		s.Fail("the agent was not stopped")
	}
}
