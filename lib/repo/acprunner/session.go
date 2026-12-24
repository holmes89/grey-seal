package acprunner

import (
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
	refusals      int
	rejected      map[string]bool // tool calls this client rejected
	trip          *guard.Trip     // set when the loop guard stopped the run
	cancel        func()          // sends session/cancel; set after session/new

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
	s.refusals++
	s.flushLocked()
	s.events = append(s.events, agentsvc.AgentRunEvent{Type: agentsvc.EventPolicy, Message: msg})
	s.notifyLocked()
}

func (s *session) wasRefused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refusals > 0
}

func (s *session) setUsage(u Usage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.usage = u
}

func (s *session) setACPSession(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.acpSessionID = id
}

func (s *session) finish(stop, acpStop string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushLocked()
	s.status = "terminated"
	s.stopReason = stop
	s.acpStopReason = acpStop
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

func (s *session) setCancel(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancel = f
}

func (s *session) markRejected(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rejected[id] = true
}
