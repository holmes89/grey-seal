package grpc

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	entity "github.com/holmes89/grey-seal/lib/greyseal/agent"
	"github.com/holmes89/grey-seal/lib/greyseal/agent/modelprofile"
	services "github.com/holmes89/grey-seal/lib/schemas/greyseal/v1/services"
	"github.com/holmes89/grey-seal/lib/schemas/greyseal/v1/services/servicesv1connect"
)

type AgentHandler struct {
	servicesv1connect.UnimplementedAgentServiceHandler
	svc entity.AgentService
}

func NewAgentHandler(svc entity.AgentService) *AgentHandler {
	return &AgentHandler{svc: svc}
}

func (h *AgentHandler) RunAgentTask(ctx context.Context, req *connect.Request[services.RunAgentTaskRequest]) (*connect.Response[services.RunAgentTaskResponse], error) {
	run, err := h.svc.RunAgentTask(ctx, entity.RunAgentTaskRequest{
		Provider:        req.Msg.GetProvider(),
		RepoURL:         req.Msg.GetRepoUrl(),
		GithubToken:     req.Msg.GetGithubToken(),
		Branch:          req.Msg.GetBranch(),
		TaskDescription: req.Msg.GetTaskDescription(),
		Rubric:          req.Msg.GetRubric(),
		ProjectUUID:     req.Msg.GetProjectUuid(),
		PushBranchHint:  req.Msg.GetPushBranch(),
		TicketUUID:      req.Msg.GetTicketUuid(),
		Model:           req.Msg.GetModel(),
		Role:            req.Msg.GetRole(),
	})
	if err != nil {
		return nil, runError(err)
	}
	return connect.NewResponse(&services.RunAgentTaskResponse{Data: run}), nil
}

func (h *AgentHandler) GetAgentRun(ctx context.Context, req *connect.Request[services.GetAgentRunRequest]) (*connect.Response[services.GetAgentRunResponse], error) {
	run, err := h.svc.GetAgentRun(ctx, req.Msg.GetUuid())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&services.GetAgentRunResponse{Data: run}), nil
}

func (h *AgentHandler) ListAgentRuns(ctx context.Context, req *connect.Request[services.ListAgentRunsRequest]) (*connect.Response[services.ListAgentRunsResponse], error) {
	runs, err := h.svc.ListAgentRuns(ctx, req.Msg.GetStatus(), uint(req.Msg.GetCount()))
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&services.ListAgentRunsResponse{
		Data:  runs,
		Count: int32(len(runs)),
	}), nil
}

// StreamAgentRun relays events for a run as they occur.
func (h *AgentHandler) StreamAgentRun(ctx context.Context, req *connect.Request[services.StreamAgentRunRequest], stream *connect.ServerStream[services.AgentRunEvent]) error {
	return h.svc.StreamAgentRun(ctx, req.Msg.GetUuid(), func(event entity.AgentRunEvent) error {
		return stream.Send(&services.AgentRunEvent{
			Type:    event.Type,
			Message: event.Message,
			Status:  event.Status,
		})
	})
}

// SteerAgentRun sends a running run's agent another prompt.
func (h *AgentHandler) SteerAgentRun(ctx context.Context, req *connect.Request[services.SteerAgentRunRequest]) (*connect.Response[services.SteerAgentRunResponse], error) {
	if err := validRunUUID(req.Msg.GetRunUuid()); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Msg.GetMessage()) == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("message is required"))
	}
	run, err := h.svc.SteerAgentRun(ctx, req.Msg.GetRunUuid(), req.Msg.GetMessage())
	if err != nil {
		return nil, controlError(err)
	}
	return connect.NewResponse(&services.SteerAgentRunResponse{Data: run}), nil
}

// CancelAgentRun stops a running run, recording the reason.
func (h *AgentHandler) CancelAgentRun(ctx context.Context, req *connect.Request[services.CancelAgentRunRequest]) (*connect.Response[services.CancelAgentRunResponse], error) {
	if err := validRunUUID(req.Msg.GetRunUuid()); err != nil {
		return nil, err
	}
	run, err := h.svc.CancelAgentRun(ctx, req.Msg.GetRunUuid(), req.Msg.GetReason())
	if err != nil {
		return nil, controlError(err)
	}
	return connect.NewResponse(&services.CancelAgentRunResponse{Data: run}), nil
}

// GetAgentRunHandoff returns a run's handoff and its status.
func (h *AgentHandler) GetAgentRunHandoff(ctx context.Context, req *connect.Request[services.GetAgentRunHandoffRequest]) (*connect.Response[services.GetAgentRunHandoffResponse], error) {
	if err := validRunUUID(req.Msg.GetRunUuid()); err != nil {
		return nil, err
	}
	run, err := h.svc.GetAgentRunHandoff(ctx, req.Msg.GetRunUuid())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&services.GetAgentRunHandoffResponse{
		RunUuid:       run.GetUuid(),
		Handoff:       run.GetHandoff(),
		HandoffStatus: run.GetHandoffStatus(),
	}), nil
}

func validRunUUID(id string) error {
	if _, err := uuid.Parse(id); err != nil {
		return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("run_uuid %q is not a UUID", id))
	}
	return nil
}

// runError maps a refused start: a model profile refusal is
// FAILED_PRECONDITION, a bad request INVALID_ARGUMENT.
func runError(err error) error {
	switch {
	case errors.Is(err, modelprofile.ErrRefused):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, entity.ErrInvalidRequest):
		return connect.NewError(connect.CodeInvalidArgument, err)
	}
	return err
}

// controlError maps the service's steer and cancel errors to status codes.
func controlError(err error) error {
	switch {
	case errors.Is(err, entity.ErrRunFinished):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	case errors.Is(err, entity.ErrControlUnsupported):
		return connect.NewError(connect.CodeUnimplemented, err)
	case errors.Is(err, entity.ErrInvalidRequest):
		return connect.NewError(connect.CodeInvalidArgument, err)
	}
	return err
}
