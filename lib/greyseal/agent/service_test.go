package agent_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/suite"
	"go.uber.org/zap"

	"github.com/holmes89/grey-seal/lib/greyseal/agent"
	"github.com/holmes89/grey-seal/lib/greyseal/agent/mocks"
	greysealv1 "github.com/holmes89/grey-seal/lib/schemas/greyseal/v1"
)

type AgentServiceTestSuite struct {
	suite.Suite
	runner       *mocks.MockSessionRunner
	ollamaRunner *mocks.MockSessionRunner
	repo         *mocks.MockAgentRunRepository
	prOpener     *mocks.MockPullRequestOpener
	svc          agent.AgentService
}

func (s *AgentServiceTestSuite) SetupTest() {
	s.runner = mocks.NewMockSessionRunner(s.T())
	s.ollamaRunner = mocks.NewMockSessionRunner(s.T())
	s.repo = mocks.NewMockAgentRunRepository(s.T())
	s.prOpener = mocks.NewMockPullRequestOpener(s.T())
	s.svc = agent.NewAgentService(s.runner, s.ollamaRunner, s.repo, s.prOpener, "", zap.NewNop())
}

func TestRunAgentServiceTestSuite(t *testing.T) {
	suite.Run(t, new(AgentServiceTestSuite))
}

func (s *AgentServiceTestSuite) TestRunAgentTask_RejectsUnimplementedProvider() {
	_, err := s.svc.RunAgentTask(context.Background(), agent.RunAgentTaskRequest{
		Provider: "claude",
	})
	s.Require().Error(err)
	s.Contains(err.Error(), "not yet implemented")
}

func (s *AgentServiceTestSuite) TestRunAgentTask_OllamaProvider() {
	s.ollamaRunner.On("StartSession", mock.Anything, mock.MatchedBy(func(got agent.RunAgentTaskRequest) bool {
		return got.Provider == "ollama:qwen3:8b" && got.TaskDescription == "decompose this design"
	})).Return("sess-ollama-1", nil)
	s.repo.On("Create", mock.Anything, mock.MatchedBy(func(run *greysealv1.AgentRun) bool {
		return run.GetProvider() == "ollama:qwen3:8b" &&
			run.GetRepoUrl() == "" &&
			run.GetStatus() == "running" &&
			run.GetSessionId() == "sess-ollama-1"
	})).Return(nil)
	// watchForCompletion runs detached and races the assertions.
	s.ollamaRunner.On("GetSessionStatus", mock.Anything, "sess-ollama-1").
		Return("terminated", "satisfied", nil).Maybe()
	s.repo.On("Get", mock.Anything, mock.Anything).Return(&greysealv1.AgentRun{Uuid: "x"}, nil).Maybe()
	s.repo.On("Update", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

	run, err := s.svc.RunAgentTask(context.Background(), agent.RunAgentTaskRequest{
		Provider:        "ollama:qwen3:8b",
		TaskDescription: "decompose this design",
	})
	s.Require().NoError(err)
	s.Equal("ollama:qwen3:8b", run.GetProvider())
	s.Equal("running", run.GetStatus())
	s.Empty(run.GetRepoUrl())
}

func (s *AgentServiceTestSuite) TestRunAgentTask_Success() {
	req := agent.RunAgentTaskRequest{
		Provider:        "aider",
		RepoURL:         "https://github.com/holmes89/firefly",
		TaskDescription: "fill in the TODO(agent) markers",
		Rubric:          "go build ./... succeeds",
	}
	// The augmented task description (branch instructions appended) is what
	// actually reaches StartSession — match on that, not the raw request.
	s.runner.On("StartSession", mock.Anything, mock.MatchedBy(func(got agent.RunAgentTaskRequest) bool {
		return got.Provider == "aider" &&
			got.RepoURL == req.RepoURL &&
			got.TaskDescription != req.TaskDescription &&
			got.TaskDescription[:len(req.TaskDescription)] == req.TaskDescription
	})).Return("session-123", nil)
	s.repo.On("Create", mock.Anything, mock.MatchedBy(func(run *greysealv1.AgentRun) bool {
		return run.GetProvider() == "aider" &&
			run.GetRepoUrl() == req.RepoURL &&
			run.GetStatus() == "running" &&
			run.GetSessionId() == "session-123" &&
			run.GetUuid() != ""
	})).Return(nil)
	// RunAgentTask also spawns a background watcher goroutine (real
	// NewAgentService, default ~20s poll interval); it races against this
	// test and may or may not get scheduled before the test returns. These
	// are .Maybe() so either outcome passes — watcher behavior itself is
	// tested directly, synchronously, and without any generated mocks (to
	// avoid an agent<->mocks import cycle) in service_internal_test.go.
	s.runner.On("GetSessionStatus", mock.Anything, "session-123").Maybe().Return("terminated", "", nil)
	s.repo.On("Get", mock.Anything, mock.Anything).Maybe().Return(&greysealv1.AgentRun{}, nil)
	s.repo.On("Update", mock.Anything, mock.Anything, mock.Anything).Maybe().Return(nil)

	run, err := s.svc.RunAgentTask(context.Background(), req)
	s.Require().NoError(err)
	s.Equal("running", run.GetStatus())
	s.Equal("session-123", run.GetSessionId())
}

func (s *AgentServiceTestSuite) TestRunAgentTask_UsesSystemGithubTokenFallback() {
	svc := agent.NewAgentService(s.runner, s.ollamaRunner, s.repo, s.prOpener, "system-token", zap.NewNop())
	req := agent.RunAgentTaskRequest{
		Provider: "aider",
		RepoURL:  "https://github.com/holmes89/firefly",
		// GithubToken deliberately left empty.
	}
	s.runner.On("StartSession", mock.Anything, mock.MatchedBy(func(got agent.RunAgentTaskRequest) bool {
		return got.GithubToken == "system-token"
	})).Return("session-123", nil)
	s.repo.On("Create", mock.Anything, mock.Anything).Return(nil)
	s.runner.On("GetSessionStatus", mock.Anything, "session-123").Maybe().Return("terminated", "", nil)
	s.repo.On("Get", mock.Anything, mock.Anything).Maybe().Return(&greysealv1.AgentRun{}, nil)
	s.repo.On("Update", mock.Anything, mock.Anything, mock.Anything).Maybe().Return(nil)

	_, err := svc.RunAgentTask(context.Background(), req)
	s.Require().NoError(err)
}

func (s *AgentServiceTestSuite) TestRunAgentTask_RequestTokenTakesPriorityOverSystemFallback() {
	svc := agent.NewAgentService(s.runner, s.ollamaRunner, s.repo, s.prOpener, "system-token", zap.NewNop())
	req := agent.RunAgentTaskRequest{
		Provider:    "aider",
		RepoURL:     "https://github.com/holmes89/firefly",
		GithubToken: "request-token",
	}
	s.runner.On("StartSession", mock.Anything, mock.MatchedBy(func(got agent.RunAgentTaskRequest) bool {
		return got.GithubToken == "request-token"
	})).Return("session-123", nil)
	s.repo.On("Create", mock.Anything, mock.Anything).Return(nil)
	s.runner.On("GetSessionStatus", mock.Anything, "session-123").Maybe().Return("terminated", "", nil)
	s.repo.On("Get", mock.Anything, mock.Anything).Maybe().Return(&greysealv1.AgentRun{}, nil)
	s.repo.On("Update", mock.Anything, mock.Anything, mock.Anything).Maybe().Return(nil)

	_, err := svc.RunAgentTask(context.Background(), req)
	s.Require().NoError(err)
}

func (s *AgentServiceTestSuite) TestRunAgentTask_PushBranchHint_SanitizedAndUsed() {
	req := agent.RunAgentTaskRequest{
		Provider:       "aider",
		RepoURL:        "https://github.com/holmes89/firefly",
		PushBranchHint: "FOX-7",
	}
	s.runner.On("StartSession", mock.Anything, mock.MatchedBy(func(got agent.RunAgentTaskRequest) bool {
		return got.PushBranch == "agent/fox-7"
	})).Return("session-123", nil)
	s.repo.On("Create", mock.Anything, mock.Anything).Return(nil)
	s.runner.On("GetSessionStatus", mock.Anything, "session-123").Maybe().Return("terminated", "", nil)
	s.repo.On("Get", mock.Anything, mock.Anything).Maybe().Return(&greysealv1.AgentRun{}, nil)
	s.repo.On("Update", mock.Anything, mock.Anything, mock.Anything).Maybe().Return(nil)

	_, err := s.svc.RunAgentTask(context.Background(), req)
	s.Require().NoError(err)
}

func (s *AgentServiceTestSuite) TestRunAgentTask_StartSessionError() {
	req := agent.RunAgentTaskRequest{Provider: "aider", RepoURL: "https://github.com/holmes89/firefly"}
	s.runner.On("StartSession", mock.Anything, mock.Anything).Return("", errors.New("boom"))

	_, err := s.svc.RunAgentTask(context.Background(), req)
	s.Require().Error(err)
}

func (s *AgentServiceTestSuite) TestGetAgentRun_RefreshesLiveStatus() {
	existing := &greysealv1.AgentRun{Uuid: "run-1", Status: "running", SessionId: "session-123"}
	s.repo.On("Get", mock.Anything, "run-1").Return(existing, nil)
	s.runner.On("GetSessionStatus", mock.Anything, "session-123").Return("idle", "", nil)
	s.repo.On("Update", mock.Anything, "run-1", mock.MatchedBy(func(run *greysealv1.AgentRun) bool {
		return run.GetStatus() == "idle"
	})).Return(nil)

	run, err := s.svc.GetAgentRun(context.Background(), "run-1")
	s.Require().NoError(err)
	s.Equal("idle", run.GetStatus())
}

func (s *AgentServiceTestSuite) TestGetAgentRun_SkipsRefreshWhenTerminated() {
	existing := &greysealv1.AgentRun{Uuid: "run-1", Status: "terminated", SessionId: "session-123"}
	s.repo.On("Get", mock.Anything, "run-1").Return(existing, nil)
	// No GetSessionStatus/Update expectation set — must not be called for a terminated run.

	run, err := s.svc.GetAgentRun(context.Background(), "run-1")
	s.Require().NoError(err)
	s.Equal("terminated", run.GetStatus())
}

func (s *AgentServiceTestSuite) TestGetAgentRun_DoesNotOpenPullRequestItself() {
	// GetAgentRun's opportunistic refresh must never call the PR opener —
	// that's exclusively the watcher's job. No OpenPullRequest expectation
	// is set on s.prOpener; the mock panics on an unexpected call, so this
	// fails loudly if that ever changes.
	existing := &greysealv1.AgentRun{Uuid: "run-1", Status: "running", SessionId: "session-123"}
	s.repo.On("Get", mock.Anything, "run-1").Return(existing, nil)
	s.runner.On("GetSessionStatus", mock.Anything, "session-123").Return("idle", "satisfied", nil)
	s.repo.On("Update", mock.Anything, "run-1", mock.Anything).Return(nil)

	_, err := s.svc.GetAgentRun(context.Background(), "run-1")
	s.Require().NoError(err)
}

func (s *AgentServiceTestSuite) TestStreamAgentRun_RelaysEvents() {
	existing := &greysealv1.AgentRun{Uuid: "run-1", SessionId: "session-123"}
	s.repo.On("Get", mock.Anything, "run-1").Return(existing, nil)
	s.runner.On("StreamSession", mock.Anything, "session-123", mock.AnythingOfType("func(agent.AgentRunEvent) error")).
		Run(func(args mock.Arguments) {
			cb := args.Get(2).(func(agent.AgentRunEvent) error)
			s.Require().NoError(cb(agent.AgentRunEvent{Type: "agent.message", Message: "hello"}))
		}).
		Return(nil)

	var got []agent.AgentRunEvent
	err := s.svc.StreamAgentRun(context.Background(), "run-1", func(event agent.AgentRunEvent) error {
		got = append(got, event)
		return nil
	})
	s.Require().NoError(err)
	s.Require().Len(got, 1)
	s.Equal("hello", got[0].Message)
}

func (s *AgentServiceTestSuite) TestRunAgentTask_ACPProviderNeedsRunner() {
	_, err := s.svc.RunAgentTask(context.Background(), agent.RunAgentTaskRequest{
		Provider:        "acp:opencode",
		TaskDescription: "the brief",
	})
	s.Require().Error(err)
	s.Contains(err.Error(), "ACP runner is not configured")
}

func (s *AgentServiceTestSuite) TestRunAgentTask_ACPProvider() {
	acpRunner := mocks.NewMockSessionRunner(s.T())
	svc := agent.NewAgentService(s.runner, s.ollamaRunner, s.repo, s.prOpener, "", zap.NewNop(), agent.WithACPRunner(acpRunner))

	acpRunner.On("StartSession", mock.Anything, mock.MatchedBy(func(got agent.RunAgentTaskRequest) bool {
		return got.Provider == "acp:opencode" && got.TaskDescription == "the brief"
	})).Return("sess-acp-1", nil)
	s.repo.On("Create", mock.Anything, mock.MatchedBy(func(run *greysealv1.AgentRun) bool {
		return run.GetProvider() == "acp:opencode" &&
			run.GetRepoUrl() == "https://github.com/holmes89/firefly" &&
			run.GetStatus() == "running" &&
			run.GetSessionId() == "sess-acp-1"
	})).Return(nil)
	// The watcher runs detached; it must never open a PR for an acp run.
	acpRunner.On("GetSessionStatus", mock.Anything, "sess-acp-1").Return("terminated", "", nil).Maybe()
	s.repo.On("Get", mock.Anything, mock.Anything).Return(&greysealv1.AgentRun{Uuid: "x"}, nil).Maybe()
	s.repo.On("Update", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()

	run, err := svc.RunAgentTask(context.Background(), agent.RunAgentTaskRequest{
		Provider:        "acp:opencode",
		RepoURL:         "https://github.com/holmes89/firefly",
		TaskDescription: "the brief",
	})
	s.Require().NoError(err)
	s.Equal("acp:opencode", run.GetProvider())
	s.Equal("sess-acp-1", run.GetSessionId())
	s.runner.AssertNotCalled(s.T(), "StartSession", mock.Anything, mock.Anything)
	s.prOpener.AssertNotCalled(s.T(), "OpenPullRequest", mock.Anything, mock.Anything)
}

func (s *AgentServiceTestSuite) TestStreamAgentRun_ACPUsesACPRunner() {
	acpRunner := mocks.NewMockSessionRunner(s.T())
	svc := agent.NewAgentService(s.runner, s.ollamaRunner, s.repo, s.prOpener, "", zap.NewNop(), agent.WithACPRunner(acpRunner))
	s.repo.On("Get", mock.Anything, "run-1").Return(&greysealv1.AgentRun{Uuid: "run-1", Provider: "acp:opencode", SessionId: "sess-acp-1"}, nil)
	acpRunner.On("StreamSession", mock.Anything, "sess-acp-1", mock.Anything).
		Run(func(args mock.Arguments) {
			stream := args.Get(2).(func(agent.AgentRunEvent) error)
			_ = stream(agent.AgentRunEvent{Type: agent.EventPlan, Message: "[pending] step"})
		}).Return(nil)

	var got []agent.AgentRunEvent
	err := svc.StreamAgentRun(context.Background(), "run-1", func(e agent.AgentRunEvent) error {
		got = append(got, e)
		return nil
	})
	s.Require().NoError(err)
	s.Equal([]agent.AgentRunEvent{{Type: agent.EventPlan, Message: "[pending] step"}}, got)
}
