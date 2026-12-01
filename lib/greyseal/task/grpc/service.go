package grpc

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	entity "github.com/holmes89/grey-seal/lib/greyseal/task"
	services "github.com/holmes89/grey-seal/lib/schemas/greyseal/v1/services"
	"github.com/holmes89/grey-seal/lib/schemas/greyseal/v1/services/servicesv1connect"
)

type TaskHandler struct {
	servicesv1connect.UnimplementedTaskServiceHandler
	svc entity.Service
}

func NewTaskHandler(svc entity.Service) *TaskHandler {
	return &TaskHandler{svc: svc}
}

// RunTask streams a task's progress, its validated result and a completion
// summary. Domain errors map onto connect codes so callers can tell their
// own mistakes (NOT_FOUND, INVALID_ARGUMENT, PERMISSION_DENIED,
// UNIMPLEMENTED) from model trouble (UNAVAILABLE, INTERNAL).
func (h *TaskHandler) RunTask(ctx context.Context, req *connect.Request[services.RunTaskRequest], stream *connect.ServerStream[services.RunTaskEvent]) error {
	docs := make([]entity.ContextDoc, 0, len(req.Msg.GetContext()))
	for _, d := range req.Msg.GetContext() {
		docs = append(docs, entity.ContextDoc{Label: d.GetLabel(), Text: d.GetText(), SourceUUID: d.GetSourceUuid()})
	}
	err := h.svc.RunTask(ctx, entity.Request{
		Role:           req.Msg.GetRole(),
		Caller:         req.Msg.GetCaller(),
		Input:          req.Msg.GetInput(),
		Context:        docs,
		OutputSchema:   req.Msg.GetOutputSchema(),
		Images:         req.Msg.GetImages(),
		IdempotencyKey: req.Msg.GetIdempotencyKey(),
	}, func(ev entity.Event) error {
		return stream.Send(toProto(ev))
	})
	if err == nil {
		return nil
	}
	return toConnectError(err)
}

func toProto(ev entity.Event) *services.RunTaskEvent {
	switch {
	case ev.Progress != nil:
		return &services.RunTaskEvent{Payload: &services.RunTaskEvent_Progress{Progress: &services.TaskProgress{
			Stage:   ev.Progress.Stage,
			Message: ev.Progress.Message,
			Attempt: int32(ev.Progress.Attempt),
		}}}
	case ev.Complete != nil:
		return &services.RunTaskEvent{Payload: &services.RunTaskEvent_Complete{Complete: &services.TaskComplete{
			Role:             ev.Complete.Role,
			Model:            ev.Complete.Model,
			PromptTokens:     int32(ev.Complete.PromptTokens),
			CompletionTokens: int32(ev.Complete.CompletionTokens),
			DurationMs:       ev.Complete.Duration.Milliseconds(),
			Attempts:         int32(ev.Complete.Attempts),
		}}}
	default:
		return &services.RunTaskEvent{Payload: &services.RunTaskEvent_ResultJson{ResultJson: ev.ResultJSON}}
	}
}

func toConnectError(err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) {
		return err
	}
	switch {
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, err)
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, err)
	case errors.Is(err, entity.ErrUnknownRole):
		return connect.NewError(connect.CodeNotFound, err)
	case errors.Is(err, entity.ErrInvalidRequest):
		return connect.NewError(connect.CodeInvalidArgument, err)
	case errors.Is(err, entity.ErrCallerNotAllowed):
		return connect.NewError(connect.CodePermissionDenied, err)
	case errors.Is(err, entity.ErrUnsupported):
		return connect.NewError(connect.CodeUnimplemented, err)
	case errors.Is(err, entity.ErrModel):
		return connect.NewError(connect.CodeUnavailable, err)
	case errors.Is(err, entity.ErrInvalidReply):
		return connect.NewError(connect.CodeInternal, err)
	default:
		return connect.NewError(connect.CodeInternal, err)
	}
}
