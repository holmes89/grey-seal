package task

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/zap"
)

var _ Service = (*taskService)(nil)

type taskService struct {
	roles     Roles
	completer Completer
	logger    *zap.Logger
	now       func() time.Time
}

// NewTaskService returns a stateless Service over a role catalog and a
// gateway client.
func NewTaskService(roles Roles, completer Completer, logger *zap.Logger) Service {
	return &taskService{roles: roles, completer: completer, logger: logger, now: time.Now}
}

func (s *taskService) RunTask(ctx context.Context, req Request, emit func(Event) error) error {
	start := s.now()
	role, ok := s.roles.Get(strings.TrimSpace(req.Role))
	if !ok {
		return fmt.Errorf("%w: %q", ErrUnknownRole, req.Role)
	}
	if len(role.Callers) > 0 && !slices.Contains(role.Callers, req.Caller) {
		return fmt.Errorf("%w: role %s does not allow caller %q", ErrCallerNotAllowed, role.Slug, req.Caller)
	}
	if len(req.Images) > 0 {
		return fmt.Errorf("%w: images need a vision role, and role %s is not one", ErrUnsupported, role.Slug)
	}
	if strings.TrimSpace(req.Input) == "" {
		return fmt.Errorf("%w: input is required", ErrInvalidRequest)
	}
	schemaText := strings.TrimSpace(req.OutputSchema)
	if schemaText == "" {
		schemaText = role.OutputSchema
	}
	if schemaText == "" {
		return fmt.Errorf("%w: output_schema is required (role %s has no default)", ErrInvalidRequest, role.Slug)
	}
	sch, err := compileSchema(schemaText)
	if err != nil {
		return fmt.Errorf("%w: output_schema: %v", ErrInvalidRequest, err)
	}
	var compactSchema bytes.Buffer
	if err := compactJSON(&compactSchema, schemaText); err != nil {
		return fmt.Errorf("%w: output_schema: %v", ErrInvalidRequest, err)
	}

	trace.SpanFromContext(ctx).SetAttributes(
		attribute.String("task.role", role.Slug),
		attribute.String("task.caller", req.Caller),
		attribute.String("task.idempotency_key", req.IdempotencyKey),
	)
	// Input and context are never logged above debug, and then only sizes.
	s.logger.Debug("task: run",
		zap.String("role", role.Slug),
		zap.String("caller", req.Caller),
		zap.String("idempotency_key", req.IdempotencyKey),
		zap.Int("input_bytes", len(req.Input)),
		zap.Int("context_docs", len(req.Context)),
	)

	messages := []Message{
		{Role: "system", Content: systemPrompt(role.System, compactSchema.String())},
		{Role: "user", Content: userPrompt(req.Input, req.Context)},
	}
	completion := Completion{
		Model:       role.ModelAlias,
		SchemaName:  schemaName(role.Slug),
		Schema:      compactSchema.Bytes(),
		MaxTokens:   role.MaxTokens,
		Temperature: role.Temperature,
		Metadata: map[string]string{
			"task_role":       role.Slug,
			"task_caller":     req.Caller,
			"idempotency_key": req.IdempotencyKey,
		},
	}

	var promptTokens, completionTokens int
	model := role.ModelAlias
	var lastErr error
	for attempt := 1; attempt <= role.MaxAttempts; attempt++ {
		if err := emit(Event{Progress: &Progress{Stage: "calling_model", Message: "calling " + role.ModelAlias, Attempt: attempt}}); err != nil {
			return err
		}
		completion.Messages = messages
		callCtx, cancel := context.WithTimeout(ctx, role.CallTimeout())
		res, err := s.completer.Complete(callCtx, completion)
		cancel()
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			s.logger.Warn("task: model call failed",
				zap.String("role", role.Slug), zap.String("model", role.ModelAlias),
				zap.Int("attempt", attempt), zap.Error(err))
			return fmt.Errorf("%w: role %s, model %s: %v", ErrModel, role.Slug, role.ModelAlias, err)
		}
		promptTokens += res.PromptTokens
		completionTokens += res.CompletionTokens
		if res.Model != "" {
			model = res.Model
		}

		result, verr := validateReply(sch, res.Content)
		if verr == nil {
			if err := emit(Event{ResultJSON: result}); err != nil {
				return err
			}
			return emit(Event{Complete: &Complete{
				Role:             role.Slug,
				Model:            role.ModelAlias,
				PromptTokens:     promptTokens,
				CompletionTokens: completionTokens,
				Duration:         s.now().Sub(start),
				Attempts:         attempt,
			}})
		}

		lastErr = verr
		s.logger.Warn("task: reply did not match the output schema",
			zap.String("role", role.Slug), zap.String("model", model),
			zap.Int("attempt", attempt), zap.Int("reply_bytes", len(res.Content)), zap.Error(verr))
		if attempt < role.MaxAttempts {
			if err := emit(Event{Progress: &Progress{Stage: "invalid_reply", Message: verr.Error(), Attempt: attempt}}); err != nil {
				return err
			}
			messages = append(messages,
				Message{Role: "assistant", Content: res.Content},
				Message{Role: "user", Content: "That reply does not match the required JSON Schema: " + verr.Error() + "\nReply again with only the corrected JSON."},
			)
		}
	}
	return fmt.Errorf("%w: role %s after %d attempt(s): %v", ErrInvalidReply, role.Slug, role.MaxAttempts, lastErr)
}

func systemPrompt(system, schema string) string {
	return strings.TrimSpace(system) +
		"\n\nReply with a single JSON value and nothing else: no prose, no code fence. It must match this JSON Schema:\n" +
		schema
}

func userPrompt(input string, docs []ContextDoc) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(input))
	for i, d := range docs {
		if strings.TrimSpace(d.Text) == "" {
			continue
		}
		label := strings.TrimSpace(d.Label)
		if label == "" {
			label = fmt.Sprintf("Context %d", i+1)
		}
		b.WriteString("\n\n## ")
		b.WriteString(label)
		b.WriteString("\n\n")
		b.WriteString(strings.TrimSpace(d.Text))
	}
	return b.String()
}

var nonSchemaName = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// schemaName turns a role slug into a structured-output schema name
// (OpenAI allows [a-zA-Z0-9_-], up to 64 characters).
func schemaName(slug string) string {
	name := nonSchemaName.ReplaceAllString(slug, "_")
	if len(name) > 64 {
		name = name[:64]
	}
	if name == "" {
		name = "task_output"
	}
	return name
}

func compactJSON(buf *bytes.Buffer, text string) error {
	return json.Compact(buf, []byte(strings.TrimSpace(text)))
}
