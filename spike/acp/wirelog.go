package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Recorder writes one JSONL record per JSON-RPC message (in both directions)
// and per client decision, and keeps the tallies printed in the run summary.
type Recorder struct {
	mu      sync.Mutex
	out     *os.File
	secrets []string

	methods  map[string]int // "<dir> <method>" -> count
	updates  map[string]int // session/update variant -> count
	kinds    map[string]int // tool_call kind -> count
	toolSeen map[string]toolState
	hashes   map[string]int
	repeats  int
}

type toolState struct {
	kind   string
	title  string
	hashed bool
}

func NewRecorder(path string, secrets []string) (*Recorder, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	var s []string
	for _, v := range secrets {
		if len(v) >= 6 {
			s = append(s, v)
		}
	}
	return &Recorder{
		out: f, secrets: s,
		methods: map[string]int{}, updates: map[string]int{}, kinds: map[string]int{},
		toolSeen: map[string]toolState{}, hashes: map[string]int{},
	}, nil
}

func (r *Recorder) Close() error { return r.out.Close() }

func (r *Recorder) redact(b []byte) []byte {
	for _, s := range r.secrets {
		b = bytes.ReplaceAll(b, []byte(s), []byte("<redacted>"))
	}
	return b
}

func (r *Recorder) write(rec map[string]any) {
	rec["ts"] = time.Now().UTC().Format(time.RFC3339Nano)
	b, err := json.Marshal(rec)
	if err != nil {
		return
	}
	b = r.redact(b)
	r.mu.Lock()
	defer r.mu.Unlock()
	_, _ = r.out.Write(append(b, '\n'))
}

// Event records a client-side decision (refusal, permission choice, audit...).
func (r *Recorder) Event(event string, data map[string]any) {
	rec := map[string]any{"dir": "client", "event": event}
	for k, v := range data {
		rec[k] = v
	}
	r.write(rec)
}

// wireLine logs one raw JSON-RPC line and updates tallies.
func (r *Recorder) wireLine(dir string, line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	var msg map[string]any
	if err := json.Unmarshal(line, &msg); err != nil {
		r.write(map[string]any{"dir": dir, "raw": string(line)})
		return
	}
	r.write(map[string]any{"dir": dir, "msg": msg})

	method, _ := msg["method"].(string)
	r.mu.Lock()
	if method != "" {
		r.methods[dir+" "+method]++
	} else {
		r.methods[dir+" (response)"]++
	}
	r.mu.Unlock()
	if dir == "agent->client" && method == "session/update" {
		r.observeUpdate(msg)
	}
}

func (r *Recorder) observeUpdate(msg map[string]any) {
	params, _ := msg["params"].(map[string]any)
	upd, _ := params["update"].(map[string]any)
	variant, _ := upd["sessionUpdate"].(string)

	r.mu.Lock()
	r.updates[variant]++
	var repeat map[string]any
	if variant == "tool_call" || variant == "tool_call_update" {
		id, _ := upd["toolCallId"].(string)
		st := r.toolSeen[id]
		if k, ok := upd["kind"].(string); ok && k != "" {
			if st.kind == "" && variant == "tool_call" {
				r.kinds[k]++
			}
			st.kind = k
		}
		if t, ok := upd["title"].(string); ok && t != "" {
			st.title = t
		}
		// Hash once per tool call, as soon as it carries a non-empty raw input.
		if raw, ok := upd["rawInput"]; ok && !st.hashed && !isEmpty(raw) {
			st.hashed = true
			canon, _ := json.Marshal(raw) // map keys are sorted by encoding/json
			sum := sha256.Sum256(append([]byte(st.kind+"\x00"), canon...))
			h := hex.EncodeToString(sum[:8])
			r.hashes[h]++
			if n := r.hashes[h]; n > 1 {
				r.repeats++
				repeat = map[string]any{"hash": h, "count": n, "kind": st.kind, "title": st.title, "toolCallId": id, "rawInput": raw}
			}
		}
		r.toolSeen[id] = st
	}
	r.mu.Unlock()
	if repeat != nil {
		r.Event("client.repeat_tool_call", repeat)
	}
}

func isEmpty(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case map[string]any:
		return len(t) == 0
	case string:
		return t == ""
	}
	return false
}

// Summary returns the tallies, sorted for stable output.
func (r *Recorder) Summary() map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	return map[string]any{
		"methods":         sortedCopy(r.methods),
		"session_updates": sortedCopy(r.updates),
		"tool_kinds":      sortedCopy(r.kinds),
		"tool_calls":      len(r.toolSeen),
		"unique_hashes":   len(r.hashes),
		"repeats":         r.repeats,
	}
}

func sortedCopy(m map[string]int) map[string]int {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(map[string]int, len(m))
	for _, k := range keys {
		out[k] = m[k]
	}
	return out
}

// lineTap splits a byte stream into lines and hands each to the recorder.
type lineTap struct {
	rec *Recorder
	dir string
	buf []byte
	mu  sync.Mutex
}

func (t *lineTap) feed(p []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	for {
		i := bytes.IndexByte(t.buf, '\n')
		if i < 0 {
			return
		}
		t.rec.wireLine(t.dir, t.buf[:i])
		t.buf = t.buf[i+1:]
	}
}

type tapWriter struct {
	w   io.Writer
	tap *lineTap
}

func (t tapWriter) Write(p []byte) (int, error) {
	t.tap.feed(p)
	return t.w.Write(p)
}

type tapReader struct {
	r   io.Reader
	tap *lineTap
}

func (t tapReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if n > 0 {
		t.tap.feed(p[:n])
	}
	return n, err
}

// secretEnvValues collects values of env vars that look like credentials so
// the recorder can scrub them if they ever appear on the wire.
func secretEnvValues() []string {
	var out []string
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		u := strings.ToUpper(k)
		if strings.Contains(u, "KEY") || strings.Contains(u, "TOKEN") || strings.Contains(u, "SECRET") || strings.Contains(u, "PASSWORD") {
			out = append(out, v)
		}
	}
	return out
}
