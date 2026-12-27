package acprunner

import (
	"fmt"
	"encoding/json"
	"strings"
	"sync"

	agentsvc "github.com/holmes89/grey-seal/lib/greyseal/agent"
	"github.com/holmes89/grey-seal/lib/greyseal/agent/guard"
)

// session is one run's state: events relayed so far, the message being
// buffered, the tool calls seen, and how the run ended.
type session struct {
	mu            sync.Mutex
	status        string // "running" | "terminated"
	stopReason    string // agent.StopReason*, set when terminated
	acpStopReason string // the prompt's ACP stopReason, if any
	acpSessionID  string
	events        []agentsvc.AgentRunEvent
	changed       chan struct{} // closed and replaced on every change
	usage         Usage
	refusals      []string        // every agent.policy message, for the handoff
	rejected      map[string]bool // tool calls this client rejected
	trip          *guard.Trip     // set when the loop guard stopped the run
	capUSD        float64         // the run's spend cap; 0 means none
	overBudget    string          // set when the spend cap stopped the run
	cancel        func()          // sends session/cancel; set after session/new
	stopDetail    string          // a line explaining stopReason
	lastRefusal   string          // the last agent.policy message

	// Steering and cancelling (SteerSession, CancelSession).
	steers       []string // messages waiting for the next turn
	interrupt    bool     // a steer or cancel cancelled the turn in progress
	cancelReq    bool     // CancelSession was called
	cancelReason string
	closed       bool // the run is stopping: no more steers or cancels

	msg   strings.Builder
	msgID string
	tools map[string]*toolState
}

type toolState struct {
	kind, title, status string
	input               []byte // first non-empty rawInput, as hashed
	hashed, failed      bool
}

func newSession() *session {
	return &session{status: "running", changed: make(chan struct{}), tools: map[string]*toolState{}, rejected: map[string]bool{}}
}

// notifyLocked wakes StreamSession; s.mu must be held.
func (s *session) notifyLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *session) emit(e agentsvc.AgentRunEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushLocked()
	s.events = append(s.events, e)
	s.notifyLocked()
}

// appendMessage buffers a message chunk. A chunk with a different message
// ID starts a new message.
func (s *session) appendMessage(id, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id != s.msgID {
		s.flushLocked()
		s.msgID = id
	}
	s.msg.WriteString(text)
}

func (s *session) flushMessage() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushLocked()
}

// flushLocked turns the buffered message into one agent.message event.
func (s *session) flushLocked() {
	if s.msg.Len() == 0 {
		return
	}
	s.events = append(s.events, agentsvc.AgentRunEvent{Type: agentsvc.EventMessage, Message: s.msg.String()})
	s.msg.Reset()
	s.notifyLocked()
}

// toolCall records a tool_call or tool_call_update and emits agent.tool_use
// when the call is new or its status changed.
func (s *session) toolCall(id, kind, title, status, detail string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, seen := s.tools[id]
	if !seen {
		t = &toolState{}
		s.tools[id] = t
	}
	if kind != "" {
		t.kind = kind
	}
	if title != "" {
		t.title = title
	}
	if seen && (status == "" || status == t.status) {
		return
	}
	if status != "" {
		t.status = status
	}
	s.flushLocked()
	msg := t.kind + ": " + t.title
	if detail != "" {
		msg += ": " + detail
	}
	s.events = append(s.events, agentsvc.AgentRunEvent{Type: agentsvc.EventToolUse, Message: msg, Status: t.status})
	s.notifyLocked()
}

// refused records a policy refusal as an agent.policy event.
func (s *session) refused(msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refusals = append(s.refusals, msg)
	s.lastRefusal = msg
	s.flushLocked()
	s.events = append(s.events, agentsvc.AgentRunEvent{Type: agentsvc.EventPolicy, Message: msg})
	s.notifyLocked()
}

func (s *session) wasRefused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.refusals) > 0
}

// setUsage records the agent's usage. When the run has a spend cap and the
// session's cumulative cost reaches it (or is reported in a currency the cap
// can't be compared with), the run is over budget: agent.budget is emitted
// and the returned func, when not nil, sends session/cancel.
func (s *session) setUsage(u Usage, hasCost bool) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.usage = u
	if s.capUSD <= 0 || !hasCost || s.overBudget != "" {
		return nil
	}
	switch {
	case u.CostCurrency != "" && !strings.EqualFold(u.CostCurrency, "USD"):
		s.overBudget = fmt.Sprintf("spend is reported in %s; the cap of $%.2f is in USD, so it can't be enforced", u.CostCurrency, s.capUSD)
	case u.CostAmount >= s.capUSD:
		s.overBudget = fmt.Sprintf("spent $%.2f of the run's $%.2f cap", u.CostAmount, s.capUSD)
	default:
		return nil
	}
	s.flushLocked()
	s.events = append(s.events, agentsvc.AgentRunEvent{Type: agentsvc.EventBudget, Message: s.overBudget})
	s.notifyLocked()
	return s.cancel
}

func (s *session) budgetStop() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.overBudget
}

func (s *session) setACPSession(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.acpSessionID = id
}

func (s *session) finish(stop, acpStop, detail string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushLocked()
	s.status = "terminated"
	s.closed = true
	s.stopReason = stop
	s.acpStopReason = acpStop
	s.stopDetail = detail
	s.notifyLocked()
}

// guardStep records what a tool_call_update means for the loop guard and
// returns what to feed it: the call's kind and input, whether to hash it now
// (its first update carrying rawInput) and whether it newly failed (status
// failed, or a non-zero exit). Calls this client rejected are not failed
// attempts: the policy stopped them.
func (s *session) guardStep(id string, rawInput json.RawMessage, status string, exit *int) (kind string, input json.RawMessage, hash, failed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tools[id]
	if !ok {
		t = &toolState{}
		s.tools[id] = t
	}
	if !t.hashed && !guard.IsEmptyInput(rawInput) {
		t.hashed = true
		t.input = append([]byte(nil), rawInput...)
		hash = true
	}
	if !t.failed && !s.rejected[id] && (status == "failed" || (exit != nil && *exit != 0)) {
		t.failed = true
		failed = true
	}
	return t.kind, t.input, hash, failed
}

// tripGuard records the first guard trip as an agent.guard event and returns
// the cancel func to call, or nil when the run already tripped.
func (s *session) tripGuard(t guard.Trip) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.trip != nil {
		return nil
	}
	s.trip = &t
	s.flushLocked()
	s.events = append(s.events, agentsvc.AgentRunEvent{Type: agentsvc.EventGuard, Message: t.Message()})
	s.notifyLocked()
	return s.cancel
}

func (s *session) tripped() *guard.Trip {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.trip
}

// setCancel installs the session/cancel sender once session/new has
// answered. It returns the steer messages queued before then, which join the
// first prompt, and whether the run was cancelled before it started.
func (s *session) setCancel(f func()) (steers []string, cancelled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancel = f
	steers, s.steers = s.steers, nil
	s.interrupt = false
	if s.cancelReq {
		s.closed = true
	}
	return steers, s.cancelReq
}

// requestSteer queues a steer message and returns the func that cancels
// the turn in progress (nil before session/new).
func (s *session) requestSteer(msg string) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.cancelReq {
		return nil, agentsvc.ErrRunFinished
	}
	s.steers = append(s.steers, msg)
	if s.cancel == nil {
		return nil, nil
	}
	s.interrupt = true
	return s.cancel, nil
}

// requestCancel marks the run cancelled with reason and returns the func
// that cancels the turn in progress (nil before session/new, or when a
// cancel is already under way).
func (s *session) requestCancel(reason string) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, agentsvc.ErrRunFinished
	}
	if s.cancelReq {
		return nil, nil
	}
	s.cancelReq = true
	s.cancelReason = reason
	s.interrupt = true
	return s.cancel, nil
}

// nextTurn runs when a turn has ended. When steering may continue the run
// and messages are queued, it returns them joined as the next prompt.
// Otherwise it closes the session to steering, in the same step, so no
// steer can be accepted and then dropped.
func (s *session) nextTurn(mayContinue bool) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mayContinue && !s.cancelReq && len(s.steers) > 0 {
		msg := strings.Join(s.steers, "\n\n")
		s.steers = nil
		s.interrupt = false
		return msg, true
	}
	s.closed = true
	return "", false
}

// interrupted reports whether a steer or cancel has cancelled the turn in
// progress.
func (s *session) interrupted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.interrupt
}

func (s *session) cancelState() (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cancelReq, s.cancelReason
}

func (s *session) refusalList() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.refusals...)
}

func (s *session) refusalDetail() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastRefusal
}

func (s *session) markRejected(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rejected[id] = true
}
