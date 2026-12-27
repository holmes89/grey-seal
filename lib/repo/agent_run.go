package repo

import (
	"context"
	"time"

	sq "github.com/Masterminds/squirrel"
	agentsvc "github.com/holmes89/grey-seal/lib/greyseal/agent"
	greysealv1 "github.com/holmes89/grey-seal/lib/schemas/greyseal/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type AgentRunRepo struct {
	*Conn
}

var _ agentsvc.AgentRunRepository = (*AgentRunRepo)(nil)

// agentRunColumns is the column order of every insert and select; scanRun
// and Create follow it.
var agentRunColumns = []string{
	"uuid", "provider", "repo_url", "status", "session_id", "pr_url", "error", "created_at", "updated_at",
	"ticket_uuid", "isolation", "stop_reason", "stop_detail", "handoff", "handoff_status",
	"role", "model", "model_family",
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanRun(row rowScanner) (*greysealv1.AgentRun, error) {
	run := &greysealv1.AgentRun{}
	var createdAt, updatedAt time.Time
	if err := row.Scan(
		&run.Uuid,
		&run.Provider,
		&run.RepoUrl,
		&run.Status,
		&run.SessionId,
		&run.PrUrl,
		&run.Error,
		&createdAt,
		&updatedAt,
		&run.TicketUuid,
		&run.Isolation,
		&run.StopReason,
		&run.StopDetail,
		&run.Handoff,
		&run.HandoffStatus,
		&run.Role,
		&run.Model,
		&run.ModelFamily,
	); err != nil {
		return nil, err
	}
	run.CreatedAt = timestamppb.New(createdAt)
	run.UpdatedAt = timestamppb.New(updatedAt)
	return run, nil
}

func (r *AgentRunRepo) Create(ctx context.Context, run *greysealv1.AgentRun) error {
	_, err := sq.StatementBuilder.PlaceholderFormat(sq.Dollar).Insert("agent_runs").
		Columns(agentRunColumns...).
		Values(
			run.Uuid,
			run.Provider,
			run.RepoUrl,
			run.Status,
			run.SessionId,
			run.PrUrl,
			run.Error,
			run.CreatedAt.AsTime(),
			run.UpdatedAt.AsTime(),
			run.TicketUuid,
			run.Isolation,
			run.StopReason,
			run.StopDetail,
			run.Handoff,
			run.HandoffStatus,
			run.Role,
			run.Model,
			run.ModelFamily,
		).
		RunWith(r.conn).Exec()
	return err
}

func (r *AgentRunRepo) Update(ctx context.Context, id string, run *greysealv1.AgentRun) error {
	query, args, err := sq.Update("agent_runs").
		Set("status", run.Status).
		Set("pr_url", run.PrUrl).
		Set("error", run.Error).
		Set("stop_reason", run.StopReason).
		Set("stop_detail", run.StopDetail).
		Set("handoff", run.Handoff).
		Set("handoff_status", run.HandoffStatus).
		Set("updated_at", run.UpdatedAt.AsTime()).
		Where(sq.Eq{"uuid": id}).
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return err
	}
	_, err = r.conn.ExecContext(ctx, query, args...)
	return err
}

// List returns agent runs newest-first. filter["status"], if present,
// restricts the result to those status values (e.g. ["running", "idle"] to
// find in-flight runs), and filter["ticket_uuid"] to runs on those tickets
// (the model-profile check reads a ticket's earlier runs). No other filter
// is supported.
func (r *AgentRunRepo) List(ctx context.Context, cursor string, limit uint, filter map[string][]any) ([]*greysealv1.AgentRun, error) {
	q := sq.StatementBuilder.
		PlaceholderFormat(sq.Dollar).
		Select(agentRunColumns...).
		From("agent_runs").
		OrderBy("created_at DESC")

	if statuses, ok := filter["status"]; ok && len(statuses) > 0 {
		q = q.Where(sq.Eq{"status": statuses})
	}
	if tickets, ok := filter["ticket_uuid"]; ok && len(tickets) > 0 {
		q = q.Where(sq.Eq{"ticket_uuid": tickets})
	}
	if limit > 0 {
		q = q.Limit(uint64(limit))
	}

	rows, err := q.RunWith(r.conn).Query()
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck

	var runs []*greysealv1.AgentRun
	for rows.Next() {
		run, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

func (r *AgentRunRepo) Get(ctx context.Context, id string) (*greysealv1.AgentRun, error) {
	return scanRun(sq.StatementBuilder.
		PlaceholderFormat(sq.Dollar).
		Select(agentRunColumns...).
		From("agent_runs").
		Where(sq.Eq{"uuid": id}).
		RunWith(r.conn).
		QueryRowContext(ctx))
}
