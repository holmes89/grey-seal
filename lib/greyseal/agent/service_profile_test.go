package agent_test

import (
	"context"

	"github.com/stretchr/testify/mock"
	"go.uber.org/zap"

	"github.com/holmes89/grey-seal/lib/greyseal/agent"
	"github.com/holmes89/grey-seal/lib/greyseal/agent/mocks"
	"github.com/holmes89/grey-seal/lib/greyseal/agent/modelprofile"
	greysealv1 "github.com/holmes89/grey-seal/lib/schemas/greyseal/v1"
)

// visibility answers a fixed privacy for every repository.
type visibility bool

func (v visibility) Private(context.Context, string) (bool, error) { return bool(v), nil }

func (s *AgentServiceTestSuite) profileService(opts ...agent.Option) (agent.AgentService, *acpRunner) {
	r := &acpRunner{mocks.NewMockSessionRunner(s.T()), mocks.NewMockSessionController(s.T())}
	opts = append([]agent.Option{agent.WithACPRunner(r)}, opts...)
	return agent.NewAgentService(s.runner, s.ollamaRunner, s.repo, s.prOpener, "", zap.NewNop(), opts...), r
}

// expectStart lets a run start and keeps its detached watcher quiet.
func (s *AgentServiceTestSuite) expectStart(r *acpRunner, created func(*greysealv1.AgentRun) bool) {
	r.MockSessionRunner.On("StartSession", mock.Anything, mock.Anything).Return("sess-acp-1", nil)
	s.repo.On("Create", mock.Anything, mock.MatchedBy(created)).Return(nil)
	r.MockSessionRunner.On("GetSessionStatus", mock.Anything, "sess-acp-1").Return("running", "", nil).Maybe()
	s.repo.On("Get", mock.Anything, mock.Anything).Return(runningACP(), nil).Maybe()
	s.repo.On("Update", mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
}

func acpReq(role, model, ticket string) agent.RunAgentTaskRequest {
	return agent.RunAgentTaskRequest{Provider: "acp:opencode", TaskDescription: "the brief", Role: role, Model: model, TicketUUID: ticket}
}

// A run with no role or model is a builder run on the builder's preferred
// model, and the run records both and the family.
func (s *AgentServiceTestSuite) TestRunAgentTask_ACPDefaultsToBuilderProfile() {
	svc, r := s.profileService()
	r.MockSessionRunner.On("StartSession", mock.Anything, mock.MatchedBy(func(req agent.RunAgentTaskRequest) bool {
		return req.Role == "builder" && req.Model == "opencode-go/qwen3.8-max"
	})).Return("sess-acp-1", nil)
	s.expectStart(r, func(run *greysealv1.AgentRun) bool {
		return run.GetRole() == "builder" && run.GetModel() == "opencode-go/qwen3.8-max" && run.GetModelFamily() == "qwen"
	})

	run, err := svc.RunAgentTask(context.Background(), acpReq("", "", ""))
	s.Require().NoError(err)
	s.Equal("qwen", run.GetModelFamily())
}

// An inspector whose family matches the builder run's family on the same
// ticket is refused; on a different family it starts.
func (s *AgentServiceTestSuite) TestRunAgentTask_InspectorSameFamilyAsBuilderRefused() {
	svc, r := s.profileService()
	s.repo.On("List", mock.Anything, "", uint(0), map[string][]any{"ticket_uuid": {"ticket-58"}}).Return([]*greysealv1.AgentRun{
		{Uuid: "b1", Role: "builder", Model: "opencode-go/glm-5.3", ModelFamily: "glm", TicketUuid: "ticket-58"},
	}, nil)

	_, err := svc.RunAgentTask(context.Background(), acpReq("inspector", "", "ticket-58"))
	s.Require().ErrorIs(err, modelprofile.ErrRefused)
	s.Contains(err.Error(), `family "glm", the same as the builder run on this ticket`)
	r.MockSessionRunner.AssertNotCalled(s.T(), "StartSession", mock.Anything, mock.Anything)

	s.expectStart(r, func(run *greysealv1.AgentRun) bool {
		return run.GetRole() == "inspector" && run.GetModelFamily() == "kimi"
	})
	run, err := svc.RunAgentTask(context.Background(), acpReq("inspector", "opencode-go/kimi-k3", "ticket-58"))
	s.Require().NoError(err)
	s.Equal("opencode-go/kimi-k3", run.GetModel())
}

// The default inspector (GLM) after the default builder (Qwen) starts.
func (s *AgentServiceTestSuite) TestRunAgentTask_InspectorAfterQwenBuilderStarts() {
	svc, r := s.profileService()
	s.repo.On("List", mock.Anything, "", uint(0), mock.Anything).Return([]*greysealv1.AgentRun{
		{Uuid: "b1", Role: "builder", Model: "opencode-go/qwen3.8-max", ModelFamily: "qwen", TicketUuid: "ticket-58"},
	}, nil)
	s.expectStart(r, func(run *greysealv1.AgentRun) bool { return run.GetModelFamily() == "glm" })
	_, err := svc.RunAgentTask(context.Background(), acpReq("inspector", "", "ticket-58"))
	s.Require().NoError(err)
}

func standardRetentionProfile() modelprofile.Profile {
	p := modelprofile.Builder()
	p.Preferred = modelprofile.Model{ID: "opencode-go/deepseek-v4-pro", Family: "deepseek", Retention: modelprofile.RetentionStandard}
	p.Alternate = &modelprofile.Model{ID: "opencode-go/deepseek-v4.1-flash", Family: "deepseek", Retention: modelprofile.RetentionAgreement, RetentionUntil: "2020-01-01"}
	p.PublicRepoRetention = modelprofile.RetentionAgreement
	return p
}

// A private-repo run on a model without zero-day retention is refused,
// and a repository of unknown visibility counts as private.
func (s *AgentServiceTestSuite) TestRunAgentTask_PrivateRepoNeedsZeroDayRetention() {
	svc, r := s.profileService(agent.WithModelProfiles(modelprofile.Static(standardRetentionProfile())))
	_, err := svc.RunAgentTask(context.Background(), acpReq("", "", ""))
	s.Require().ErrorIs(err, modelprofile.ErrRefused)
	s.Contains(err.Error(), "standard retention; a private repository needs zero_day")
	r.MockSessionRunner.AssertNotCalled(s.T(), "StartSession", mock.Anything, mock.Anything)

	svc, _ = s.profileService(agent.WithModelProfiles(modelprofile.Static(standardRetentionProfile())), agent.WithRepoVisibility(visibility(true)))
	_, err = svc.RunAgentTask(context.Background(), acpReq("", "opencode-go/deepseek-v4.1-flash", ""))
	s.Require().ErrorIs(err, modelprofile.ErrRefused)
}

// On a public repository the profile's looser rule applies, and an
// agreement past its last day counts as standard.
func (s *AgentServiceTestSuite) TestRunAgentTask_PublicRepoRetention() {
	p := standardRetentionProfile()
	svc, _ := s.profileService(agent.WithModelProfiles(modelprofile.Static(p)), agent.WithRepoVisibility(visibility(false)))
	_, err := svc.RunAgentTask(context.Background(), acpReq("", "", ""))
	s.Require().ErrorIs(err, modelprofile.ErrRefused)
	s.Contains(err.Error(), "a public repository needs agreement")

	// The alternate's agreement ended 2020-01-01: it counts as standard.
	_, err = svc.RunAgentTask(context.Background(), acpReq("", "opencode-go/deepseek-v4.1-flash", ""))
	s.Require().ErrorIs(err, modelprofile.ErrRefused)

	p.Alternate.RetentionUntil = "2999-12-31"
	svc, r := s.profileService(agent.WithModelProfiles(modelprofile.Static(p)), agent.WithRepoVisibility(visibility(false)))
	s.expectStart(r, func(run *greysealv1.AgentRun) bool { return run.GetModel() == "opencode-go/deepseek-v4.1-flash" })
	_, err = svc.RunAgentTask(context.Background(), acpReq("", "opencode-go/deepseek-v4.1-flash", ""))
	s.Require().NoError(err)
}

func (s *AgentServiceTestSuite) TestRunAgentTask_ModelOutsideProfileRefused() {
	svc, r := s.profileService()
	_, err := svc.RunAgentTask(context.Background(), acpReq("builder", "opencode-go/glm-5.3", ""))
	s.Require().ErrorIs(err, modelprofile.ErrRefused)
	s.Contains(err.Error(), `model "opencode-go/glm-5.3" is not in the builder profile`)
	r.MockSessionRunner.AssertNotCalled(s.T(), "StartSession", mock.Anything, mock.Anything)
}

func (s *AgentServiceTestSuite) TestRunAgentTask_UnknownRoleIsInvalid() {
	svc, _ := s.profileService()
	_, err := svc.RunAgentTask(context.Background(), acpReq("deployer", "", ""))
	s.Require().ErrorIs(err, agent.ErrInvalidRequest)
}
