package acptest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"testing"
)

// DeclinedText is the text OpenCode puts on a tool call the client rejected.
const DeclinedText = "The user declined this tool call"

// PermissionAnswer is one answer the client gave to a replayed
// session/request_permission request.
type PermissionAnswer struct {
	ToolCallID string
	// OptionID and Kind are the client's choice. Kind is the option's kind
	// from the request ("allow_once", "allow_always", "reject_once"), or
	// "cancelled" for a cancelled outcome.
	OptionID string
	Kind     string
	// RecordedKind is what the recording's client chose for this request.
	RecordedKind string
}

// Allowed reports whether the answer lets the tool call run.
func (a PermissionAnswer) Allowed() bool { return isAllow(a.Kind) }

func isAllow(kind string) bool { return kind == "allow_once" || kind == "allow_always" }

// Agent plays a Fixture as an ACP agent. Use one Agent per connection.
//
// It answers initialize, session/new and session/prompt with the client's
// request ids and the recorded results. For each prompt it sends the next
// recorded turn's notifications and permission requests in order, waiting
// for the client's answer to each permission request, then returns the
// recorded result. Like OpenCode:
//
//   - When the client rejects (or cancels) a permission the recording
//     allowed, the agent marks that tool call failed with DeclinedText and
//     ends the turn with stopReason "cancelled".
//   - When the client sends session/cancel, the agent stops sending and ends
//     the turn with "cancelled".
//
// When the client allows a permission the recording rejected, the replay
// has nothing recorded to follow: the agent marks the call completed and
// ends the turn with "end_turn". A session/prompt beyond the recorded turns
// ends at once with "end_turn".
type Agent struct {
	fx *Fixture

	mu       sync.Mutex
	answers  []PermissionAnswer
	sessions []json.RawMessage
	prompts  []json.RawMessage
	cancels  int
	turnNext int

	wmu sync.Mutex
	w   io.Writer

	requests  chan envelope
	responses chan envelope
	cancel    chan struct{}
	done      chan struct{}
	readErr   error
}

// NewAgent returns an Agent that replays fx.
func NewAgent(fx *Fixture) *Agent {
	return &Agent{fx: fx}
}

// Answers returns the client's permission answers so far, in order.
func (a *Agent) Answers() []PermissionAnswer {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]PermissionAnswer(nil), a.answers...)
}

// NewSessions returns the params of every session/new the client sent.
func (a *Agent) NewSessions() []json.RawMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]json.RawMessage(nil), a.sessions...)
}

// Prompts returns the params of every session/prompt the client sent.
func (a *Agent) Prompts() []json.RawMessage {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]json.RawMessage(nil), a.prompts...)
}

// Cancels returns how many session/cancel notifications the client sent.
func (a *Agent) Cancels() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cancels
}

// Serve reads the client's messages from r and writes the agent's to w until
// r reaches EOF (nil error) or ctx ends.
func (a *Agent) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	a.w = w
	a.requests = make(chan envelope, 16)
	a.responses = make(chan envelope, 16)
	a.cancel = make(chan struct{}, 1)
	a.done = make(chan struct{})

	go a.readLoop(r)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-a.done:
			return a.readErr
		case req := <-a.requests:
			if err := a.handle(ctx, req); err != nil {
				if errors.Is(err, errClosed) {
					return nil
				}
				return err
			}
		}
	}
}

var errClosed = errors.New("acptest: client closed the connection")

func (a *Agent) readLoop(r io.Reader) {
	defer close(a.done)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	for sc.Scan() {
		var env envelope
		if err := json.Unmarshal(sc.Bytes(), &env); err != nil {
			a.readErr = fmt.Errorf("acptest: client sent invalid JSON: %w", err)
			return
		}
		switch {
		case env.isRequest():
			a.requests <- env
		case env.isNotification():
			if env.Method == "session/cancel" {
				a.mu.Lock()
				a.cancels++
				a.mu.Unlock()
				select {
				case a.cancel <- struct{}{}:
				default:
				}
			}
		case env.isResponse():
			a.responses <- env
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.ErrClosedPipe) {
		a.readErr = err
	}
}

func (a *Agent) handle(ctx context.Context, req envelope) error {
	switch req.Method {
	case "initialize":
		return a.respond(req.ID, a.fx.InitializeResult, nil)
	case "session/new":
		a.mu.Lock()
		a.sessions = append(a.sessions, req.Params)
		a.mu.Unlock()
		if err := a.respond(req.ID, a.fx.NewSessionResult, nil); err != nil {
			return err
		}
		for _, msg := range a.fx.AfterNewSession {
			if err := a.writeRaw(msg); err != nil {
				return err
			}
		}
		return nil
	case "session/prompt":
		a.mu.Lock()
		a.prompts = append(a.prompts, req.Params)
		idx := a.turnNext
		a.turnNext++
		a.mu.Unlock()
		// A cancel sent while no turn was running does not carry over.
		select {
		case <-a.cancel:
		default:
		}
		if idx >= len(a.fx.Turns) {
			return a.respond(req.ID, stopResult("end_turn"), nil)
		}
		result, rpcErr, err := a.play(ctx, a.fx.Turns[idx])
		if err != nil {
			return err
		}
		return a.respond(req.ID, result, rpcErr)
	default:
		return a.respond(req.ID, nil, json.RawMessage(`{"code":-32601,"message":"method not found"}`))
	}
}

// play sends one turn's steps and returns the prompt's result or error.
func (a *Agent) play(ctx context.Context, turn Turn) (json.RawMessage, json.RawMessage, error) {
	permID := 0
	for _, st := range turn.Steps {
		if a.cancelled() {
			return stopResult("cancelled"), nil, nil
		}
		if st.Permission == nil {
			if err := a.writeRaw(st.Message); err != nil {
				return nil, nil, err
			}
			continue
		}

		p := st.Permission
		id := json.RawMessage(strconv.Itoa(permID))
		permID++
		if err := a.writeMsg(map[string]any{"jsonrpc": "2.0", "id": id, "method": "session/request_permission", "params": p.Params}); err != nil {
			return nil, nil, err
		}
		ans, cancelled, err := a.awaitAnswer(ctx, id, p)
		if err != nil {
			return nil, nil, err
		}
		if cancelled {
			return stopResult("cancelled"), nil, nil
		}
		recordedAllow := isAllow(p.RecordedKind)
		switch {
		case !ans.Allowed() && (recordedAllow || p.RecordedKind == ""):
			if err := a.toolUpdate(p.ToolCallID, "failed", DeclinedText); err != nil {
				return nil, nil, err
			}
			return stopResult("cancelled"), nil, nil
		case ans.Allowed() && !recordedAllow && p.RecordedKind != "":
			if err := a.toolUpdate(p.ToolCallID, "completed", ""); err != nil {
				return nil, nil, err
			}
			return stopResult("end_turn"), nil, nil
		}
	}
	if turn.Result == nil && turn.Error == nil {
		return stopResult("end_turn"), nil, nil
	}
	return turn.Result, turn.Error, nil
}

func (a *Agent) awaitAnswer(ctx context.Context, id json.RawMessage, p *PermissionStep) (PermissionAnswer, bool, error) {
	for {
		select {
		case <-ctx.Done():
			return PermissionAnswer{}, false, ctx.Err()
		case <-a.done:
			return PermissionAnswer{}, false, errClosed
		case <-a.cancel:
			return PermissionAnswer{}, true, nil
		case resp := <-a.responses:
			if string(resp.ID) != string(id) {
				continue // a stray response; only one request is ever pending
			}
			optionID, kind := permissionAnswer(resp.Result, p.Options)
			ans := PermissionAnswer{ToolCallID: p.ToolCallID, OptionID: optionID, Kind: kind, RecordedKind: p.RecordedKind}
			a.mu.Lock()
			a.answers = append(a.answers, ans)
			a.mu.Unlock()
			return ans, false, nil
		}
	}
}

func (a *Agent) cancelled() bool {
	select {
	case <-a.cancel:
		return true
	default:
		return false
	}
}

func (a *Agent) toolUpdate(toolCallID, status, text string) error {
	update := map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": toolCallID, "status": status}
	if text != "" {
		update["content"] = []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": text}}}
		update["rawOutput"] = map[string]any{"error": text}
	}
	return a.writeMsg(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": a.fx.SessionID, "update": update}})
}

func (a *Agent) respond(id, result, rpcErr json.RawMessage) error {
	msg := map[string]any{"jsonrpc": "2.0", "id": id}
	if rpcErr != nil {
		msg["error"] = rpcErr
	} else {
		if result == nil {
			result = json.RawMessage(`{}`)
		}
		msg["result"] = result
	}
	return a.writeMsg(msg)
}

func (a *Agent) writeMsg(msg map[string]any) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return a.writeRaw(b)
}

func (a *Agent) writeRaw(b []byte) error {
	a.wmu.Lock()
	defer a.wmu.Unlock()
	line := make([]byte, 0, len(b)+1)
	line = append(append(line, b...), '\n')
	if _, err := a.w.Write(line); err != nil {
		if errors.Is(err, io.ErrClosedPipe) {
			return errClosed
		}
		return err
	}
	return nil
}

func stopResult(reason string) json.RawMessage {
	return json.RawMessage(`{"stopReason":"` + reason + `"}`)
}

// Conn is the client side of a piped Agent: write the client's messages to
// Stdin and read the agent's from Stdout, as with an agent process's stdio.
type Conn struct {
	Agent  *Agent
	Stdin  io.WriteCloser
	Stdout io.ReadCloser
}

// Pipe starts an Agent for fx on in-process pipes and returns the client
// side. The agent stops when the test ends or Stdin is closed; an error
// from it fails the test.
func Pipe(t testing.TB, fx *Fixture) *Conn {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	agent := NewAgent(fx)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		err := agent.Serve(ctx, inR, outW)
		_ = outW.Close()
		_ = inR.Close()
		errc <- err
	}()
	t.Cleanup(func() {
		_ = inW.Close()
		_ = outR.Close()
		cancel()
		if err := <-errc; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("acptest: replay of %s: %v", fx.Name, err)
		}
	})
	return &Conn{Agent: agent, Stdin: inW, Stdout: outR}
}
