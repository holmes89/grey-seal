package grpc_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"

	entity "github.com/holmes89/grey-seal/lib/greyseal/agent"
	grpchandler "github.com/holmes89/grey-seal/lib/greyseal/agent/grpc"
	"github.com/holmes89/grey-seal/lib/greyseal/agent/mocks"
	"github.com/holmes89/grey-seal/lib/greyseal/agent/modelprofile"
	v1 "github.com/holmes89/grey-seal/lib/schemas/greyseal/v1"
	services "github.com/holmes89/grey-seal/lib/schemas/greyseal/v1/services"
	"github.com/holmes89/grey-seal/lib/schemas/greyseal/v1/services/servicesv1connect"
)

const runID = "6f1c2c1e-1111-4a4a-9b9b-000000000001"

type AgentHandlerSuite struct {
	suite.Suite
	svc    *mocks.MockAgentService
	client servicesv1connect.AgentServiceClient
}

func TestAgentHandlerSuite(t *testing.T) {
	suite.Run(t, new(AgentHandlerSuite))
}

func (s *AgentHandlerSuite) SetupTest() {
	s.svc = mocks.NewMockAgentService(s.T())
	mux := http.NewServeMux()
	mux.Handle(servicesv1connect.NewAgentServiceHandler(grpchandler.NewAgentHandler(s.svc)))
	server := httptest.NewServer(mux)
	s.T().Cleanup(server.Close)
	s.client = servicesv1connect.NewAgentServiceClient(server.Client(), server.URL)
}

func (s *AgentHandlerSuite) code(err error) connect.Code {
	s.Require().Error(err)
	return connect.CodeOf(err)
}

func (s *AgentHandlerSuite) TestRunAgentTaskPassesTicket() {
	s.svc.On("RunAgentTask", mock.Anything, mock.MatchedBy(func(r entity.RunAgentTaskRequest) bool {
		return r.Provider == "acp:opencode" && r.TicketUUID == "ticket-49" && r.Model == "opencode-go/qwen3.8-max" && r.Role == "inspector"
	})).Return(&v1.AgentRun{Uuid: runID, TicketUuid: "ticket-49", Isolation: "container"}, nil)
	resp, err := s.client.RunAgentTask(context.Background(), connect.NewRequest(&services.RunAgentTaskRequest{
		Provider: "acp:opencode", TaskDescription: "brief", TicketUuid: "ticket-49", Model: "opencode-go/qwen3.8-max", Role: "inspector",
	}))
	s.Require().NoError(err)
	s.Equal("ticket-49", resp.Msg.GetData().GetTicketUuid())
	s.Equal("container", resp.Msg.GetData().GetIsolation())
}

func (s *AgentHandlerSuite) TestRunAgentTaskProfileRefusalIsFailedPrecondition() {
	s.svc.On("RunAgentTask", mock.Anything, mock.Anything).Return(nil, fmt.Errorf("%w: model x is not in the builder profile", modelprofile.ErrRefused)).Once()
	_, err := s.client.RunAgentTask(context.Background(), connect.NewRequest(&services.RunAgentTaskRequest{Provider: "acp:opencode", TaskDescription: "brief"}))
	s.Equal(connect.CodeFailedPrecondition, s.code(err))

	s.svc.On("RunAgentTask", mock.Anything, mock.Anything).Return(nil, fmt.Errorf("%w: no profile", entity.ErrInvalidRequest)).Once()
	_, err = s.client.RunAgentTask(context.Background(), connect.NewRequest(&services.RunAgentTaskRequest{Provider: "acp:opencode", TaskDescription: "brief"}))
	s.Equal(connect.CodeInvalidArgument, s.code(err))
}

func (s *AgentHandlerSuite) TestSteer() {
	s.svc.On("SteerAgentRun", mock.Anything, runID, "use the parser").Return(&v1.AgentRun{Uuid: runID, Status: "running"}, nil)
	resp, err := s.client.SteerAgentRun(context.Background(), connect.NewRequest(&services.SteerAgentRunRequest{RunUuid: runID, Message: "use the parser"}))
	s.Require().NoError(err)
	s.Equal(runID, resp.Msg.GetData().GetUuid())
}

func (s *AgentHandlerSuite) TestSteerFinishedRunIsFailedPrecondition() {
	s.svc.On("SteerAgentRun", mock.Anything, runID, "more").Return(nil, fmt.Errorf("run %s: %w", runID, entity.ErrRunFinished))
	_, err := s.client.SteerAgentRun(context.Background(), connect.NewRequest(&services.SteerAgentRunRequest{RunUuid: runID, Message: "more"}))
	s.Equal(connect.CodeFailedPrecondition, s.code(err))
}

func (s *AgentHandlerSuite) TestSteerUnsupportedProviderIsUnimplemented() {
	s.svc.On("SteerAgentRun", mock.Anything, runID, "more").Return(nil, fmt.Errorf("provider %q: %w", "aider", entity.ErrControlUnsupported))
	_, err := s.client.SteerAgentRun(context.Background(), connect.NewRequest(&services.SteerAgentRunRequest{RunUuid: runID, Message: "more"}))
	s.Equal(connect.CodeUnimplemented, s.code(err))
}

func (s *AgentHandlerSuite) TestSteerValidatesInput() {
	ctx := context.Background()
	_, err := s.client.SteerAgentRun(ctx, connect.NewRequest(&services.SteerAgentRunRequest{RunUuid: "not-a-uuid", Message: "x"}))
	s.Equal(connect.CodeInvalidArgument, s.code(err))
	_, err = s.client.SteerAgentRun(ctx, connect.NewRequest(&services.SteerAgentRunRequest{RunUuid: runID, Message: " "}))
	s.Equal(connect.CodeInvalidArgument, s.code(err))
	s.svc.AssertNotCalled(s.T(), "SteerAgentRun", mock.Anything, mock.Anything, mock.Anything)
}

func (s *AgentHandlerSuite) TestCancel() {
	s.svc.On("CancelAgentRun", mock.Anything, runID, "wrong ticket").Return(&v1.AgentRun{Uuid: runID, Status: "running"}, nil)
	resp, err := s.client.CancelAgentRun(context.Background(), connect.NewRequest(&services.CancelAgentRunRequest{RunUuid: runID, Reason: "wrong ticket"}))
	s.Require().NoError(err)
	s.Equal(runID, resp.Msg.GetData().GetUuid())
}

func (s *AgentHandlerSuite) TestCancelErrors() {
	ctx := context.Background()
	s.svc.On("CancelAgentRun", mock.Anything, runID, "late").Return(nil, entity.ErrRunFinished).Once()
	_, err := s.client.CancelAgentRun(ctx, connect.NewRequest(&services.CancelAgentRunRequest{RunUuid: runID, Reason: "late"}))
	s.Equal(connect.CodeFailedPrecondition, s.code(err))

	s.svc.On("CancelAgentRun", mock.Anything, runID, "boom").Return(nil, errors.New("pipe closed")).Once()
	_, err = s.client.CancelAgentRun(ctx, connect.NewRequest(&services.CancelAgentRunRequest{RunUuid: runID, Reason: "boom"}))
	s.Equal(connect.CodeUnknown, s.code(err))

	_, err = s.client.CancelAgentRun(ctx, connect.NewRequest(&services.CancelAgentRunRequest{RunUuid: ""}))
	s.Equal(connect.CodeInvalidArgument, s.code(err))
}

func (s *AgentHandlerSuite) TestGetHandoff() {
	s.svc.On("GetAgentRunHandoff", mock.Anything, runID).Return(&v1.AgentRun{Uuid: runID, Handoff: "# Handoff", HandoffStatus: "written"}, nil)
	resp, err := s.client.GetAgentRunHandoff(context.Background(), connect.NewRequest(&services.GetAgentRunHandoffRequest{RunUuid: runID}))
	s.Require().NoError(err)
	s.Equal(runID, resp.Msg.GetRunUuid())
	s.Equal("# Handoff", resp.Msg.GetHandoff())
	s.Equal("written", resp.Msg.GetHandoffStatus())

	_, err = s.client.GetAgentRunHandoff(context.Background(), connect.NewRequest(&services.GetAgentRunHandoffRequest{RunUuid: "x"}))
	s.Equal(connect.CodeInvalidArgument, s.code(err))
}
