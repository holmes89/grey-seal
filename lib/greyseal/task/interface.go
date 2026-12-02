// Package task runs one-shot, role-named, schema-constrained model calls:
// grey-seal's TaskService. A caller names a role and sends input and
// context; the role (loaded from YAML, keyed by the slug Honeybee will own
// later) supplies the system prompt, the LiteLLM model alias and limits.
// The reply must validate against the JSON Schema the caller (or the role)
// gives, or the call fails. Nothing is stored and the input is never logged
// above debug level.
package task

import (
	"context"
	"errors"
	"time"
)

// Service runs tasks.
type Service interface {
	// RunTask runs req and reports progress, the validated result and a
	// completion summary through emit, in that order. It returns an error
	// wrapping one of the Err* sentinels below when the task cannot finish;
	// nothing is swallowed. Returning an error from emit aborts the task.
	RunTask(ctx context.Context, req Request, emit func(Event) error) error
}

// Completer sends one chat completion with structured output. Implemented
// by the LiteLLM adapter in lib/repo/litellm.
type Completer interface {
	Complete(ctx context.Context, req Completion) (*CompletionResult, error)
}

// Roles looks roles up by slug.
type Roles interface {
	Get(slug string) (Role, bool)
	List() []Role
}

// Role is one entry of the role catalog.
type Role struct {
	// Slug names the role, e.g. "andre.briefing.compose".
	Slug string `yaml:"slug"`
	// Description says what the role is for (one line, for people).
	Description string `yaml:"description"`
	// ModelAlias is the LiteLLM alias the role's calls go to.
	ModelAlias string `yaml:"model_alias"`
	// System is the role's system prompt.
	System string `yaml:"system"`
	// OutputSchema is the default JSON Schema (as JSON text) used when a
	// request sends none.
	OutputSchema string `yaml:"output_schema"`
	// Callers, when set, is the only callers allowed to use the role.
	Callers []string `yaml:"callers"`
	// MaxTokens caps the reply; 0 leaves it to the gateway.
	MaxTokens int `yaml:"max_tokens"`
	// Temperature, when set, is sent with each call.
	Temperature *float64 `yaml:"temperature"`
	// Timeout bounds each model call, as a Go duration ("90s"). Empty uses
	// DefaultTimeout.
	Timeout string `yaml:"timeout"`
	// MaxAttempts is how many times a reply that does not match the schema
	// is retried (with the validation error fed back). 0 means
	// DefaultMaxAttempts. Gateway and model errors are never retried here:
	// callers own retries of failed calls.
	MaxAttempts int `yaml:"max_attempts"`

	timeout time.Duration
}

const (
	DefaultTimeout     = 5 * time.Minute
	DefaultMaxAttempts = 2
)

// Request is one task to run.
type Request struct {
	Role         string
	Caller       string
	Input        string
	Context      []ContextDoc
	OutputSchema string
	Images       [][]byte
	// IdempotencyKey is the caller's unit of work. RunTask stores nothing,
	// so it is used for tracing and debug logs only.
	IdempotencyKey string
}

// ContextDoc is labelled reference material sent with the input.
type ContextDoc struct {
	Label      string
	Text       string
	SourceUUID string
}

// Event is one streamed event; exactly one field is set.
type Event struct {
	Progress   *Progress
	ResultJSON string
	Complete   *Complete
}

// Progress reports a stage of the task.
type Progress struct {
	// Stage is "calling_model" or "invalid_reply" (a retry follows).
	Stage   string
	Message string
	Attempt int
}

// Complete summarizes a finished task.
type Complete struct {
	Role             string
	Model            string
	PromptTokens     int
	CompletionTokens int
	Duration         time.Duration
	Attempts         int
}

// Message is one chat message sent to the model.
type Message struct {
	Role    string // "system" | "user" | "assistant"
	Content string
}

// Completion is one structured-output request to the gateway.
type Completion struct {
	Model       string
	Messages    []Message
	SchemaName  string
	Schema      []byte
	MaxTokens   int
	Temperature *float64
	// Metadata is passed to the gateway for its logs (caller, role,
	// idempotency key). It never carries input text.
	Metadata map[string]string
}

// CompletionResult is the model's reply.
type CompletionResult struct {
	Content          string
	Model            string
	PromptTokens     int
	CompletionTokens int
}

var (
	// ErrUnknownRole: no role has the requested slug.
	ErrUnknownRole = errors.New("unknown task role")
	// ErrInvalidRequest: the request is malformed (no input, no or bad schema).
	ErrInvalidRequest = errors.New("invalid task request")
	// ErrCallerNotAllowed: the role does not allow this caller.
	ErrCallerNotAllowed = errors.New("caller not allowed for task role")
	// ErrUnsupported: the request uses something no role supports yet (images).
	ErrUnsupported = errors.New("unsupported task request")
	// ErrModel: the gateway or model failed.
	ErrModel = errors.New("model call failed")
	// ErrInvalidReply: the model's replies never matched the schema.
	ErrInvalidReply = errors.New("model reply did not match the output schema")
)
