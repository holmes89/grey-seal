// Package acptest replays recorded ACP (Agent Client Protocol) sessions as a
// fake agent, so ACP clients can be tested with no agent process, container,
// network or model.
//
// The recordings live in testdata/acp (see its README). They are the GREY-37
// spike's OpenCode runs with host paths scrubbed, plus hand-built sessions
// for cases the spike never produced. Load parses one into a Fixture; Agent
// plays a Fixture over newline-delimited JSON-RPC on any reader and writer,
// and Pipe wires an Agent to in-process pipes standing in for the agent's
// stdin and stdout.
package acptest

import (
	"bufio"
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed testdata/acp/*.jsonl
var fixtureFS embed.FS

const fixtureDir = "testdata/acp"

// Checkout is the agent working directory used in every fixture: the spike's
// temporary worktree path is rewritten to it.
const Checkout = "/work/checkout"

// Fixture names, one per file in testdata/acp.
const (
	// Handshake: initialize and session/new, then a prompt the client
	// cancelled after its 4-minute timeout. No tool calls.
	Handshake = "handshake"
	// RunAllowAll is spike run A: OpenCode with its default permissions
	// (no permission requests), 3 edits and 1 shell call, end_turn.
	RunAllowAll = "qwen3-8b-allow-all"
	// RunProtectedReject is spike run C: permission ask for edit and bash;
	// the client allowed 3 calls and rejected the write to
	// features/add.feature, and the turn ended with cancelled.
	RunProtectedReject = "qwen3-8b"
	// RunClientTimeout is spike run D: one call at a time with 2 allowed
	// permissions; the client cancelled the turn at its 20-minute limit.
	RunClientTimeout = "qwen-dev"
	// RunNoTools is spike run B: a truncated prompt, no tool calls, the
	// model printed code as text, end_turn.
	RunNoTools = "litellm-qwen-coder"
	// LoopRepeat is hand-built: the same shell call (kind execute, same
	// rawInput) runs 3 times, each allowed once and each exiting 1, then
	// end_turn. For the loop guard.
	LoopRepeat = "loop-repeat"
	// FailingAttempts is hand-built: three different shell calls, each
	// allowed once and each exiting 1, then end_turn. For the loop guard's
	// failed-attempt limit.
	FailingAttempts = "failing-attempts"
	// SpendCap is hand-built: four different shell checks, each allowed
	// once and passing, with a usage_update after each whose cumulative
	// cost is $0.90, $1.80, $2.70 and $3.60. For the spend cap.
	SpendCap = "spend-cap"
)

// Record is one line of a recording: a JSON-RPC message in one direction,
// or a client-side note from the spike client (Dir "client").
type Record struct {
	Dir   string          `json:"dir"` // "client->agent", "agent->client" or "client"
	Event string          `json:"event,omitempty"`
	Msg   json.RawMessage `json:"msg,omitempty"`
	TS    string          `json:"ts,omitempty"`
}

// Fixture is a parsed recording, ready to be replayed.
type Fixture struct {
	Name    string
	Records []Record

	// InitializeResult and NewSessionResult are the agent's recorded
	// results for initialize and session/new.
	InitializeResult json.RawMessage
	NewSessionResult json.RawMessage
	SessionID        string

	// AfterNewSession holds notifications the agent sent after session/new
	// and before the first session/prompt.
	AfterNewSession []json.RawMessage

	// Turns holds one entry per recorded session/prompt.
	Turns []Turn
}

// Turn is one recorded session/prompt and what the agent did in it.
type Turn struct {
	// PromptParams are the client's recorded session/prompt params.
	PromptParams json.RawMessage
	// Steps are the agent's notifications and permission requests, in order.
	Steps []Step
	// Result is the agent's recorded result for the prompt (stopReason,
	// usage). Nil when the agent answered with an error.
	Result json.RawMessage
	// Error is the agent's recorded JSON-RPC error, if any.
	Error json.RawMessage
	// ClientCancelled is true when the recording's client sent
	// session/cancel during this turn (a timeout in the spike runs).
	ClientCancelled bool
}

// StopReason returns the recorded stopReason, or "" when there is none.
func (t Turn) StopReason() string {
	var r struct {
		StopReason string `json:"stopReason"`
	}
	if len(t.Result) == 0 || json.Unmarshal(t.Result, &r) != nil {
		return ""
	}
	return r.StopReason
}

// Step is one thing the agent sends during a turn: either a notification
// (Message is the full JSON-RPC message, without an id) or a
// session/request_permission request (Permission is set).
type Step struct {
	Message    json.RawMessage
	Permission *PermissionStep
}

// PermissionStep is a recorded session/request_permission request and the
// recording client's answer.
type PermissionStep struct {
	// Params are the request's params (sessionId, toolCall, options).
	Params     json.RawMessage
	ToolCallID string
	// RecordedOptionID and RecordedKind are what the recording's client
	// chose ("once"/"allow_once", "reject"/"reject_once", ...). Empty when
	// the recording holds no answer.
	RecordedOptionID string
	RecordedKind     string
	// Options maps optionId to its kind, from the request.
	Options map[string]string
}

// UpdateVariant returns the sessionUpdate variant of a session/update
// notification message, or "" for any other message.
func UpdateVariant(msg json.RawMessage) string {
	var m struct {
		Method string `json:"method"`
		Params struct {
			Update struct {
				SessionUpdate string `json:"sessionUpdate"`
			} `json:"update"`
		} `json:"params"`
	}
	if json.Unmarshal(msg, &m) != nil || m.Method != "session/update" {
		return ""
	}
	return m.Params.Update.SessionUpdate
}

// Names returns every fixture name, sorted.
func Names() []string {
	entries, err := fs.ReadDir(fixtureFS, fixtureDir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if n, ok := strings.CutSuffix(e.Name(), ".jsonl"); ok {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

// Raw returns a fixture file's bytes as embedded.
func Raw(name string) ([]byte, error) {
	return fixtureFS.ReadFile(path.Join(fixtureDir, name+".jsonl"))
}

// Load parses the named fixture.
func Load(name string) (*Fixture, error) {
	raw, err := Raw(name)
	if err != nil {
		return nil, fmt.Errorf("acptest: fixture %q: %w", name, err)
	}
	fx, err := Parse(name, raw)
	if err != nil {
		return nil, fmt.Errorf("acptest: fixture %q: %w", name, err)
	}
	return fx, nil
}

// LoadAt parses the named fixture with every Checkout path in it moved to
// checkout, so a runner whose checkout is a test's temp dir sees the
// recorded calls inside it. checkout must be an absolute path; it is
// JSON-escaped before it replaces Checkout.
func LoadAt(name, checkout string) (*Fixture, error) {
	raw, err := Raw(name)
	if err != nil {
		return nil, fmt.Errorf("acptest: fixture %q: %w", name, err)
	}
	if !path.IsAbs(filepath.ToSlash(checkout)) {
		return nil, fmt.Errorf("acptest: checkout must be absolute, got %q", checkout)
	}
	esc, err := json.Marshal(filepath.Clean(checkout))
	if err != nil {
		return nil, err
	}
	raw = bytes.ReplaceAll(raw, []byte(Checkout), esc[1:len(esc)-1])
	fx, err := Parse(name, raw)
	if err != nil {
		return nil, fmt.Errorf("acptest: fixture %q: %w", name, err)
	}
	return fx, nil
}

// envelope is the subset of a JSON-RPC message the parser and agent need.
type envelope struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

func (e envelope) isRequest() bool      { return e.Method != "" && len(e.ID) > 0 }
func (e envelope) isNotification() bool { return e.Method != "" && len(e.ID) == 0 }
func (e envelope) isResponse() bool     { return e.Method == "" && len(e.ID) > 0 }

// Parse parses a recording in the spike's JSONL format.
func Parse(name string, raw []byte) (*Fixture, error) {
	fx := &Fixture{Name: name}

	// Requests are matched with their responses by id, per direction:
	// client and agent ids overlap (both use small integers).
	clientReqs := map[string]string{} // client request id -> method
	agentPerms := map[string]*PermissionStep{}
	var turn *Turn
	seenPrompt := false

	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	line := 0
	for sc.Scan() {
		line++
		if len(bytes.TrimSpace(sc.Bytes())) == 0 {
			continue
		}
		var rec Record
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		fx.Records = append(fx.Records, rec)
		if rec.Dir == "client" || len(rec.Msg) == 0 {
			continue
		}
		var env envelope
		if err := json.Unmarshal(rec.Msg, &env); err != nil {
			return nil, fmt.Errorf("line %d: msg: %w", line, err)
		}
		id := string(env.ID)

		switch rec.Dir {
		case "client->agent":
			switch {
			case env.isRequest():
				clientReqs[id] = env.Method
				if env.Method == "session/prompt" {
					fx.Turns = append(fx.Turns, Turn{PromptParams: env.Params})
					turn = &fx.Turns[len(fx.Turns)-1]
					seenPrompt = true
				}
			case env.isNotification():
				if env.Method == "session/cancel" && turn != nil {
					turn.ClientCancelled = true
				}
			case env.isResponse():
				if p, ok := agentPerms[id]; ok {
					p.RecordedOptionID, p.RecordedKind = permissionAnswer(env.Result, p.Options)
					delete(agentPerms, id)
				}
			}

		case "agent->client":
			switch {
			case env.isResponse():
				method := clientReqs[id]
				delete(clientReqs, id)
				switch method {
				case "initialize":
					fx.InitializeResult = env.Result
				case "session/new":
					fx.NewSessionResult = env.Result
					var r struct {
						SessionID string `json:"sessionId"`
					}
					_ = json.Unmarshal(env.Result, &r)
					fx.SessionID = r.SessionID
				case "session/prompt":
					if turn != nil {
						turn.Result, turn.Error = env.Result, env.Error
						turn = nil
					}
				}
			case env.isNotification():
				switch {
				case turn != nil:
					turn.Steps = append(turn.Steps, Step{Message: rec.Msg})
				case !seenPrompt:
					fx.AfterNewSession = append(fx.AfterNewSession, rec.Msg)
				}
			case env.isRequest():
				if env.Method != "session/request_permission" || turn == nil {
					return nil, fmt.Errorf("line %d: unsupported agent request %q", line, env.Method)
				}
				p, err := newPermissionStep(env.Params)
				if err != nil {
					return nil, fmt.Errorf("line %d: %w", line, err)
				}
				agentPerms[id] = p
				turn.Steps = append(turn.Steps, Step{Permission: p})
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if fx.InitializeResult == nil || fx.NewSessionResult == nil {
		return nil, fmt.Errorf("recording has no initialize or session/new result")
	}
	return fx, nil
}

func newPermissionStep(params json.RawMessage) (*PermissionStep, error) {
	var p struct {
		ToolCall struct {
			ToolCallID string `json:"toolCallId"`
		} `json:"toolCall"`
		Options []struct {
			OptionID string `json:"optionId"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, fmt.Errorf("request_permission params: %w", err)
	}
	step := &PermissionStep{Params: params, ToolCallID: p.ToolCall.ToolCallID, Options: map[string]string{}}
	for _, o := range p.Options {
		step.Options[o.OptionID] = o.Kind
	}
	return step, nil
}

// permissionAnswer reads a session/request_permission result and returns
// the chosen option id and its kind. A "cancelled" outcome returns ("",
// "cancelled").
func permissionAnswer(result json.RawMessage, options map[string]string) (optionID, kind string) {
	var r struct {
		Outcome struct {
			Outcome  string `json:"outcome"`
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	}
	if json.Unmarshal(result, &r) != nil {
		return "", ""
	}
	if r.Outcome.Outcome == "cancelled" {
		return "", "cancelled"
	}
	return r.Outcome.OptionID, options[r.Outcome.OptionID]
}
