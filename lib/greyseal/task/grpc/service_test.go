package grpc_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/holmes89/grey-seal/lib/greyseal/task"
	grpchandler "github.com/holmes89/grey-seal/lib/greyseal/task/grpc"
	"github.com/holmes89/grey-seal/lib/greyseal/task/mocks"
	services "github.com/holmes89/grey-seal/lib/schemas/greyseal/v1/services"
	"github.com/holmes89/grey-seal/lib/schemas/greyseal/v1/services/servicesv1connect"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"
)

type TaskGRPCHandlerTestSuite struct {
	suite.Suite
	svc    *mocks.MockService
	client servicesv1connect.TaskServiceClient
	server *httptest.Server
}

func TestTaskGRPCHandlerTestSuite(t *testing.T) {
	suite.Run(t, new(TaskGRPCHandlerTestSuite))
}

func (s *TaskGRPCHandlerTestSuite) SetupTest() {
	s.svc = mocks.NewMockService(s.T())
	mux := http.NewServeMux()
	mux.Handle(servicesv1connect.NewTaskServiceHandler(grpchandler.NewTaskHandler(s.svc)))
	s.server = httptest.NewServer(mux)
	s.client = servicesv1connect.NewTaskServiceClient(s.server.Client(), s.server.URL)
}

func (s *TaskGRPCHandlerTestSuite) TearDownTest() {
	s.server.Close()
}

func (s *TaskGRPCHandlerTestSuite) TestMapsRequestAndStreamsEvents() {
	want := task.Request{
		Role: "andre.briefing.compose", Caller: "sealion", Input: "packet",
		Context:        []task.ContextDoc{{Label: "Threads", Text: "t", SourceUUID: "u1"}},
		OutputSchema:   `{"type":"object"}`,
		IdempotencyKey: "briefing:7",
	}
	s.svc.On("RunTask", mock.Anything, mock.MatchedBy(func(r task.Request) bool {
		return r.Role == want.Role && r.Caller == want.Caller && r.Input == want.Input &&
			r.OutputSchema == want.OutputSchema && r.IdempotencyKey == want.IdempotencyKey &&
			len(r.Context) == 1 && r.Context[0] == want.Context[0] && len(r.Images) == 0
	}), mock.Anything).Run(func(args mock.Arguments) {
		emit := args.Get(2).(func(task.Event) error)
		s.Require().NoError(emit(task.Event{Progress: &task.Progress{Stage: "calling_model", Message: "calling andre-small", Attempt: 1}}))
		s.Require().NoError(emit(task.Event{ResultJSON: `{"greeting":"hi","items":[]}`}))
		s.Require().NoError(emit(task.Event{Complete: &task.Complete{Role: want.Role, Model: "andre-small", PromptTokens: 9, CompletionTokens: 4, Duration: 1500 * time.Millisecond, Attempts: 1}}))
	}).Return(nil)

	stream, err := s.client.RunTask(context.Background(), connect.NewRequest(&services.RunTaskRequest{
		Role: want.Role, Caller: want.Caller, Input: want.Input,
		Context:        []*services.TaskContextDoc{{Label: "Threads", Text: "t", SourceUuid: "u1"}},
		OutputSchema:   want.OutputSchema,
		IdempotencyKey: want.IdempotencyKey,
	}))
	s.Require().NoError(err)
	var events []*services.RunTaskEvent
	for stream.Receive() {
		events = append(events, stream.Msg())
	}
	s.Require().NoError(stream.Err())
	s.Require().Len(events, 3)
	s.Equal("calling_model", events[0].GetProgress().GetStage())
	s.EqualValues(1, events[0].GetProgress().GetAttempt())
	s.Equal(`{"greeting":"hi","items":[]}`, events[1].GetResultJson())
	c := events[2].GetComplete()
	s.Equal("andre-small", c.GetModel())
	s.EqualValues(9, c.GetPromptTokens())
	s.EqualValues(4, c.GetCompletionTokens())
	s.EqualValues(1500, c.GetDurationMs())
	s.EqualValues(1, c.GetAttempts())
}

func (s *TaskGRPCHandlerTestSuite) TestErrorCodes() {
	cases := []struct {
		err  error
		code connect.Code
	}{
		{fmt.Errorf("%w: x", task.ErrUnknownRole), connect.CodeNotFound},
		{fmt.Errorf("%w: x", task.ErrInvalidRequest), connect.CodeInvalidArgument},
		{fmt.Errorf("%w: x", task.ErrCallerNotAllowed), connect.CodePermissionDenied},
		{fmt.Errorf("%w: x", task.ErrUnsupported), connect.CodeUnimplemented},
		{fmt.Errorf("%w: x", task.ErrModel), connect.CodeUnavailable},
		{fmt.Errorf("%w: x", task.ErrInvalidReply), connect.CodeInternal},
		{errors.New("other"), connect.CodeInternal},
	}
	for _, tc := range cases {
		s.Run(tc.code.String(), func() {
			s.svc.On("RunTask", mock.Anything, mock.MatchedBy(func(r task.Request) bool { return r.Input == tc.err.Error() }), mock.Anything).
				Return(tc.err).Once()
			stream, err := s.client.RunTask(context.Background(), connect.NewRequest(&services.RunTaskRequest{Role: "r", Input: tc.err.Error()}))
			s.Require().NoError(err)
			for stream.Receive() {
			}
			s.Equal(tc.code, connect.CodeOf(stream.Err()), tc.err.Error())
			s.Contains(stream.Err().Error(), tc.err.Error())
		})
	}
}
