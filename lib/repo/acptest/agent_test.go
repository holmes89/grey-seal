package acptest_test

import (
	"bufio"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"

	"github.com/holmes89/grey-seal/lib/repo/acptest"
)

// rpc is a JSON-RPC message as the test client sees it.
type rpc struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
	raw    json.RawMessage
}

// client is a bare JSON-RPC client over a piped Agent. It uses no ACP SDK,
// so these tests check the harness against the wire format alone.
type client struct {
	t      *testing.T
	conn   *acptest.Conn
	in     chan rpc
	nextID int
}

func newClient(t *testing.T, fx *acptest.Fixture) *client {
	conn := acptest.Pipe(t, fx)
	c := &client{t: t, conn: conn, in: make(chan rpc, 64), nextID: 1}
	go func() {
		defer close(c.in)
		sc := bufio.NewScanner(conn.Stdout)
		sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
		for sc.Scan() {
			var m rpc
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Errorf("agent sent invalid JSON: %v", err)
				return
			}
			m.raw = append(json.RawMessage(nil), sc.Bytes()...)
			c.in <- m
		}
	}()
	return c
}

func (c *client) send(msg map[string]any) {
	c.t.Helper()
	msg["jsonrpc"] = "2.0"
	b, err := json.Marshal(msg)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := c.conn.Stdin.Write(append(b, '\n')); err != nil {
		c.t.Fatalf("write to agent: %v", err)
	}
}

func (c *client) request(method string, params any) string {
	c.t.Helper()
	id := c.nextID
	c.nextID++
	c.send(map[string]any{"id": id, "method": method, "params": params})
	return jsonID(id)
}

func jsonID(id int) string { b, _ := json.Marshal(id); return string(b) }

func (c *client) next() rpc {
	c.t.Helper()
	select {
	case m, ok := <-c.in:
		if !ok {
			c.t.Fatal("agent closed its output")
		}
		return m
	case <-time.After(10 * time.Second):
		c.t.Fatal("timed out waiting for the agent")
	}
	return rpc{}
}

// await reads until the response to id, returning everything before it.
func (c *client) await(id string) (rpc, []rpc) {
	c.t.Helper()
	var before []rpc
	for {
		m := c.next()
		if m.Method == "" && string(m.ID) == id {
			return m, before
		}
		before = append(before, m)
	}
}

// handshake runs initialize and session/new and returns the session id.
func (c *client) handshake() string {
	c.t.Helper()
	resp, _ := c.await(c.request("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}))
	if resp.Error != nil {
		c.t.Fatalf("initialize: %s", resp.Error)
	}
	resp, _ = c.await(c.request("session/new", map[string]any{"cwd": acptest.Checkout, "mcpServers": []any{}}))
	var r struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(resp.Result, &r); err != nil || r.SessionID == "" {
		c.t.Fatalf("session/new result %s", resp.Result)
	}
	return r.SessionID
}

// permissionRequest is the part of a session/request_permission the tests
// decide on.
type permissionRequest struct {
	ToolCall struct {
		ToolCallID string `json:"toolCallId"`
		Kind       string `json:"kind"`
		Locations  []struct {
			Path string `json:"path"`
		} `json:"locations"`
	} `json:"toolCall"`
}

// turnResult is what one replayed prompt produced.
type turnResult struct {
	stopReason string
	messages   []rpc // every agent->client message before the prompt's response
	updates    []rpc // the session/update notifications among them
}

// prompt sends session/prompt and answers each permission request with
// decide's option id. With cancelAfter > 0 it sends session/cancel once
// that many updates have arrived.
func (c *client) prompt(sid string, decide func(permissionRequest) string, cancelAfter int) turnResult {
	c.t.Helper()
	id := c.request("session/prompt", map[string]any{"sessionId": sid, "prompt": []any{map[string]any{"type": "text", "text": "replay"}}})
	var res turnResult
	cancelSent := false
	for {
		m := c.next()
		switch {
		case m.Method == "" && string(m.ID) == id:
			if m.Error != nil {
				c.t.Fatalf("session/prompt error: %s", m.Error)
			}
			var r struct {
				StopReason string `json:"stopReason"`
			}
			_ = json.Unmarshal(m.Result, &r)
			res.stopReason = r.StopReason
			return res
		case m.Method == "session/update":
			res.messages = append(res.messages, m)
			res.updates = append(res.updates, m)
			if cancelAfter > 0 && !cancelSent && len(res.updates) >= cancelAfter {
				c.send(map[string]any{"method": "session/cancel", "params": map[string]any{"sessionId": sid}})
				cancelSent = true
			}
		case m.Method == "session/request_permission":
			res.messages = append(res.messages, m)
			var p permissionRequest
			if err := json.Unmarshal(m.Params, &p); err != nil {
				c.t.Fatal(err)
			}
			c.send(map[string]any{"id": m.ID, "result": map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": decide(p)}}})
		default:
			c.t.Fatalf("unexpected message from agent: %s", m.raw)
		}
	}
}

func allowOnce(permissionRequest) string { return "once" }

// updateOf decodes a session/update notification's update.
type toolUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	ToolCallID    string          `json:"toolCallId"`
	Kind          string          `json:"kind"`
	Status        string          `json:"status"`
	RawInput      json.RawMessage `json:"rawInput"`
	RawOutput     struct {
		Error    string `json:"error"`
		Metadata struct {
			Exit *int `json:"exit"`
		} `json:"metadata"`
	} `json:"rawOutput"`
}

func updateOf(t *testing.T, m rpc) toolUpdate {
	var p struct {
		Update toolUpdate `json:"update"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		t.Fatal(err)
	}
	return p.Update
}

// lastStatus returns the final status of each tool call in updates.
func lastStatus(t *testing.T, updates []rpc) map[string]toolUpdate {
	out := map[string]toolUpdate{}
	for _, m := range updates {
		u := updateOf(t, m)
		if u.SessionUpdate == "tool_call" || u.SessionUpdate == "tool_call_update" {
			if u.Status != "" {
				out[u.ToolCallID] = u
			}
		}
	}
	return out
}

type AgentSuite struct {
	suite.Suite
}

func TestAgentSuite(t *testing.T) {
	suite.Run(t, new(AgentSuite))
}

func (s *AgentSuite) load(name string) *acptest.Fixture {
	fx, err := acptest.Load(name)
	s.Require().NoError(err)
	return fx
}

func (s *AgentSuite) TestEveryFixtureLoads() {
	s.Equal([]string{
		acptest.FailingAttempts, acptest.Handshake, acptest.RunNoTools, acptest.LoopRepeat,
		acptest.RunClientTimeout, acptest.RunProtectedReject, acptest.RunAllowAll, acptest.SpendCap,
	}, acptest.Names())
	for _, name := range acptest.Names() {
		fx := s.load(name)
		s.NotEmpty(fx.SessionID, name)
		s.Len(fx.Turns, 1, name)
		s.NotEmpty(fx.Turns[0].StopReason(), name)
	}
}

// Answering every permission as the recording did reproduces the recorded
// agent->client traffic exactly, and the recorded stop reason.
func (s *AgentSuite) TestReplayMatchesRecording() {
	for _, name := range acptest.Names() {
		s.Run(name, func() {
			t := s.T()
			fx := s.load(name)
			recorded := map[string]string{}
			var want []json.RawMessage
			want = append(want, fx.AfterNewSession...)
			for _, st := range fx.Turns[0].Steps {
				if st.Permission != nil {
					recorded[st.Permission.ToolCallID] = st.Permission.RecordedOptionID
					want = append(want, st.Permission.Params)
				} else {
					want = append(want, st.Message)
				}
			}

			c := newClient(t, fx)
			sid := c.handshake()
			s.Equal(fx.SessionID, sid)
			// Notifications sent right after session/new arrive before the
			// prompt's own traffic; prompt() collects both.
			res := c.prompt(sid, func(p permissionRequest) string { return recorded[p.ToolCall.ToolCallID] }, 0)

			s.Require().Len(res.messages, len(want))
			for i, m := range res.messages {
				got := m.raw
				if m.Method == "session/request_permission" {
					got = m.Params
				}
				s.JSONEq(string(want[i]), string(got), "message %d", i)
			}
			s.Equal(fx.Turns[0].StopReason(), res.stopReason)
			for _, a := range c.conn.Agent.Answers() {
				s.Equal(a.RecordedKind, a.Kind)
			}
		})
	}
}

// Run A: OpenCode's default permissions, so no requests; 4 tool calls
// complete and the turn ends with end_turn.
func (s *AgentSuite) TestRunAllowAllEndsTurn() {
	t := s.T()
	c := newClient(t, s.load(acptest.RunAllowAll))
	res := c.prompt(c.handshake(), allowOnce, 0)

	s.Equal("end_turn", res.stopReason)
	s.Empty(c.conn.Agent.Answers())
	calls := lastStatus(t, res.updates)
	s.Len(calls, 4)
	for id, u := range calls {
		s.Equal("completed", u.Status, id)
	}
}

// Run C with a protected-path policy: the write to features/add.feature is
// rejected, OpenCode marks it failed and cancels the turn, and the three
// allowed calls complete.
func (s *AgentSuite) TestRunProtectedPathRejectCancels() {
	t := s.T()
	c := newClient(t, s.load(acptest.RunProtectedReject))
	policy := func(p permissionRequest) string {
		for _, l := range p.ToolCall.Locations {
			if strings.HasPrefix(l.Path, acptest.Checkout+"/features/") {
				return "reject"
			}
		}
		return "once"
	}
	res := c.prompt(c.handshake(), policy, 0)

	s.Equal("cancelled", res.stopReason)
	answers := c.conn.Agent.Answers()
	s.Len(answers, 4)
	kinds := map[string]int{}
	for _, a := range answers {
		kinds[a.Kind]++
		s.NotEqual("allow_always", a.Kind)
	}
	s.Equal(map[string]int{"allow_once": 3, "reject_once": 1}, kinds)

	statuses := map[string]int{}
	for id, u := range lastStatus(t, res.updates) {
		statuses[u.Status]++
		if u.Status == "failed" {
			s.Equal("call_zgar2423", id)
		}
	}
	s.Equal(map[string]int{"completed": 3, "failed": 1}, statuses)
}

// Rejecting a call the recording allowed diverges from the recording: the
// agent fails that call with OpenCode's declined text, cancels the turn and
// sends nothing further.
func (s *AgentSuite) TestRejectWhereRecordingAllowed() {
	t := s.T()
	c := newClient(t, s.load(acptest.RunProtectedReject))
	res := c.prompt(c.handshake(), func(permissionRequest) string { return "reject" }, 0)

	s.Equal("cancelled", res.stopReason)
	s.Len(c.conn.Agent.Answers(), 1)
	last := updateOf(t, res.updates[len(res.updates)-1])
	s.Equal("tool_call_update", last.SessionUpdate)
	s.Equal("failed", last.Status)
	s.Equal(c.conn.Agent.Answers()[0].ToolCallID, last.ToolCallID)
	s.Equal(acptest.DeclinedText, last.RawOutput.Error)
}

// Allowing the call the recording rejected has no recorded continuation:
// the call completes and the turn ends.
func (s *AgentSuite) TestAllowWhereRecordingRejected() {
	t := s.T()
	c := newClient(t, s.load(acptest.RunProtectedReject))
	res := c.prompt(c.handshake(), allowOnce, 0)

	s.Equal("end_turn", res.stopReason)
	s.Len(c.conn.Agent.Answers(), 4)
	last := updateOf(t, res.updates[len(res.updates)-1])
	s.Equal("call_zgar2423", last.ToolCallID)
	s.Equal("completed", last.Status)
}

// session/cancel mid-turn stops the replay and ends the turn cancelled.
func (s *AgentSuite) TestClientCancelEndsTurn() {
	t := s.T()
	fx := s.load(acptest.RunAllowAll)
	c := newClient(t, fx)
	res := c.prompt(c.handshake(), allowOnce, 5)

	s.Equal("cancelled", res.stopReason)
	s.Equal(1, c.conn.Agent.Cancels())
	s.Less(len(res.updates), len(fx.Turns[0].Steps))
}

// A second prompt (a steer) past the recorded turns ends at once.
func (s *AgentSuite) TestPromptPastRecordingEndsTurn() {
	t := s.T()
	c := newClient(t, s.load(acptest.RunNoTools))
	sid := c.handshake()
	s.Equal("end_turn", c.prompt(sid, allowOnce, 0).stopReason)

	res := c.prompt(sid, allowOnce, 0)
	s.Equal("end_turn", res.stopReason)
	s.Empty(res.messages)
	s.Len(c.conn.Agent.Prompts(), 2)
}

func (s *AgentSuite) TestUnknownMethodIsAnError() {
	c := newClient(s.T(), s.load(acptest.Handshake))
	resp, _ := c.await(c.request("fs/unknown", map[string]any{}))
	s.JSONEq(`{"code":-32601,"message":"method not found"}`, string(resp.Error))
}

// The loop fixture: three distinct tool calls whose first update carrying
// rawInput has the same kind and rawInput, each allowed and each exiting 1.
func (s *AgentSuite) TestLoopFixtureRepeatsTheSameCall() {
	t := s.T()
	c := newClient(t, s.load(acptest.LoopRepeat))
	res := c.prompt(c.handshake(), allowOnce, 0)
	s.Equal("end_turn", res.stopReason)
	s.Len(c.conn.Agent.Answers(), 3)

	kinds := map[string]string{}
	firstInput := map[string]string{}
	var order []string
	for _, m := range res.updates {
		u := updateOf(t, m)
		if u.Kind != "" {
			kinds[u.ToolCallID] = u.Kind
		}
		if u.SessionUpdate != "tool_call_update" || len(u.RawInput) == 0 || string(u.RawInput) == "{}" {
			continue
		}
		if _, seen := firstInput[u.ToolCallID]; !seen {
			firstInput[u.ToolCallID] = kinds[u.ToolCallID] + " " + string(u.RawInput)
			order = append(order, u.ToolCallID)
		}
	}
	s.Require().Len(order, 3)
	for _, id := range order {
		s.Equal(`execute {"command":"go test ./...","workdir":"."}`, firstInput[id])
	}
	for id, u := range lastStatus(t, res.updates) {
		s.Require().NotNil(u.RawOutput.Metadata.Exit, id)
		s.Equal(1, *u.RawOutput.Metadata.Exit, id)
	}
}

// No fixture holds a host path or anything shaped like a credential.
func (s *AgentSuite) TestFixturesAreScrubbed() {
	hostPath := regexp.MustCompile(`/home/|/tmp/|/Users/|/root/`)
	secret := regexp.MustCompile(`sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_|AKIA[0-9A-Z]{16}|(?i)bearer [A-Za-z0-9._~+/=-]{16,}|PRIVATE KEY`)
	for _, name := range acptest.Names() {
		raw, err := acptest.Raw(name)
		s.Require().NoError(err)
		s.Empty(hostPath.FindAllString(string(raw), 3), name)
		s.Empty(secret.FindAllString(string(raw), 3), name)
	}
}
