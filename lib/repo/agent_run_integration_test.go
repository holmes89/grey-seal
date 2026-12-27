//go:build integration

package repo_test

import (
	"context"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/suite"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/holmes89/grey-seal/lib/repo"
	v1 "github.com/holmes89/grey-seal/lib/schemas/greyseal/v1"
)

type AgentRunRepoTestSuite struct {
	suite.Suite
	db   *repo.Conn
	runs *repo.AgentRunRepo
}

func TestAgentRunRepoTestSuite(t *testing.T) {
	suite.Run(t, new(AgentRunRepoTestSuite))
}

func (s *AgentRunRepoTestSuite) SetupTest() {
	db, err := repo.NewDatabase(integrationDSN)
	s.Require().NoError(err)
	s.db = db
	s.runs = &repo.AgentRunRepo{Conn: db}
}

func (s *AgentRunRepoTestSuite) TearDownTest() {
	_, _ = s.db.DB().Exec("DELETE FROM agent_runs")
	s.db.Close()
}

func newRun(id string) *v1.AgentRun {
	now := timestamppb.New(time.Now().UTC().Truncate(time.Millisecond))
	return &v1.AgentRun{
		Uuid:       id,
		Provider:   "acp:opencode",
		RepoUrl:    "https://example.com/r.git",
		Status:     "running",
		SessionId:  "s-" + id,
		TicketUuid: "ticket-1",
		Isolation:  "container",
		CreatedAt:  now,
		UpdatedAt:  now,
	}
}

func (s *AgentRunRepoTestSuite) TestWorkbenchFieldsRoundTrip() {
	ctx := context.Background()
	run := newRun("00000000-0000-0000-0000-0000000000a1")
	s.Require().NoError(s.runs.Create(ctx, run))

	got, err := s.runs.Get(ctx, run.Uuid)
	s.Require().NoError(err)
	s.Equal("ticket-1", got.GetTicketUuid())
	s.Equal("container", got.GetIsolation())
	s.Empty(got.GetStopReason())

	got.Status = "terminated"
	got.StopReason = "cancelled"
	got.StopDetail = "wrong ticket"
	got.Handoff = "# Handoff"
	got.HandoffStatus = "written"
	got.TicketUuid = "changed" // set at creation only
	got.UpdatedAt = timestamppb.Now()
	s.Require().NoError(s.runs.Update(ctx, run.Uuid, got))

	again, err := s.runs.Get(ctx, run.Uuid)
	s.Require().NoError(err)
	s.Equal("terminated", again.GetStatus())
	s.Equal("cancelled", again.GetStopReason())
	s.Equal("wrong ticket", again.GetStopDetail())
	s.Equal("# Handoff", again.GetHandoff())
	s.Equal("written", again.GetHandoffStatus())
	s.Equal("ticket-1", again.GetTicketUuid())

	list, err := s.runs.List(ctx, "", 0, map[string][]any{"status": {"terminated"}})
	s.Require().NoError(err)
	s.Require().Len(list, 1)
	s.Equal("cancelled", list[0].GetStopReason())
	s.Equal("container", list[0].GetIsolation())
}

// The workbench migration's down step removes its columns, and up adds them
// back with existing rows defaulting to "".
func (s *AgentRunRepoTestSuite) TestMigrationDownAndUp() {
	ctx := context.Background()
	db := s.db.DB()
	goose.SetBaseFS(repo.Migrations)
	s.Require().NoError(goose.SetDialect("postgres"))
	s.T().Cleanup(func() { _ = goose.Up(db, "migrations") })

	s.Require().NoError(goose.DownTo(db, "migrations", 5))
	s.False(s.hasColumn("stop_reason"))
	s.False(s.hasColumn("handoff_status"))
	_, err := db.ExecContext(ctx, `INSERT INTO agent_runs (uuid, provider, repo_url, status, session_id, created_at, updated_at)
		VALUES ('00000000-0000-0000-0000-0000000000a2', 'aider', '', 'terminated', 's', now(), now())`)
	s.Require().NoError(err)

	s.Require().NoError(goose.Up(db, "migrations"))
	for _, col := range []string{"ticket_uuid", "isolation", "stop_reason", "stop_detail", "handoff", "handoff_status"} {
		s.True(s.hasColumn(col), col)
	}
	got, err := s.runs.Get(ctx, "00000000-0000-0000-0000-0000000000a2")
	s.Require().NoError(err)
	s.Empty(got.GetStopReason())
	s.Empty(got.GetIsolation())
}

func (s *AgentRunRepoTestSuite) TestModelFieldsAndTicketFilter() {
	ctx := context.Background()
	builder := newRun("00000000-0000-0000-0000-0000000000b1")
	builder.Role, builder.Model, builder.ModelFamily = "builder", "opencode-go/qwen3.8-max", "qwen"
	other := newRun("00000000-0000-0000-0000-0000000000b2")
	other.TicketUuid = "ticket-2"
	s.Require().NoError(s.runs.Create(ctx, builder))
	s.Require().NoError(s.runs.Create(ctx, other))

	list, err := s.runs.List(ctx, "", 0, map[string][]any{"ticket_uuid": {"ticket-1"}})
	s.Require().NoError(err)
	s.Require().Len(list, 1)
	s.Equal("builder", list[0].GetRole())
	s.Equal("opencode-go/qwen3.8-max", list[0].GetModel())
	s.Equal("qwen", list[0].GetModelFamily())
}

// The model migration's down step removes role, model and model_family.
func (s *AgentRunRepoTestSuite) TestModelMigrationDownAndUp() {
	db := s.db.DB()
	goose.SetBaseFS(repo.Migrations)
	s.Require().NoError(goose.SetDialect("postgres"))
	s.T().Cleanup(func() { _ = goose.Up(db, "migrations") })

	s.Require().NoError(goose.DownTo(db, "migrations", 6))
	for _, col := range []string{"role", "model", "model_family"} {
		s.False(s.hasColumn(col), col)
	}
	s.True(s.hasColumn("handoff_status"))
	s.Require().NoError(goose.Up(db, "migrations"))
	for _, col := range []string{"role", "model", "model_family"} {
		s.True(s.hasColumn(col), col)
	}
}

func (s *AgentRunRepoTestSuite) hasColumn(name string) bool {
	var n int
	err := s.db.DB().QueryRow(`SELECT count(*) FROM information_schema.columns WHERE table_name = 'agent_runs' AND column_name = $1`, name).Scan(&n)
	s.Require().NoError(err)
	return n == 1
}
