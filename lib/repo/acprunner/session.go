package acprunner

import (
	"strings"
	"sync"

	agentsvc "github.com/holmes89/grey-seal/lib/greyseal/agent"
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

	msg   strings.Builder
	msgID string
	tools map[string]*toolState
}

type toolState struct {
	kind, title, status string
}

func newSession() *session {
	return &session{status: "running", changed: make(chan struct{}), tools: map[string]*toolState{}}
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
