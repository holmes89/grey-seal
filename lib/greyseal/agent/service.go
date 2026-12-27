package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/holmes89/grey-seal/lib/greyseal/agent/modelprofile"
	greysealv1 "github.com/holmes89/grey-seal/lib/schemas/greyseal/v1"
	"go.uber.org/zap"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var _ AgentService = (*agentService)(nil)

const (
	defaultWatchPollInterval = 20 * time.Second
	defaultWatchTimeout      = time.Hour
)

// terminalOutcomeResults are the Managed Agents outcome-evaluation results
// that mean the run is done and no further polling is useful.
var terminalOutcomeResults = map[string]bool{
	"satisfied":              true,
	"failed":                 true,
	"max_iterations_reached": true,
	"interrupted":            true,
}

type agentService struct {
	runner       SessionRunner // "aider" provider (code-editing runs)
	ollamaRunner SessionRunner // "ollama:<model>" provider (in-process tool-calling); nil when unconfigured
	acpRunner    SessionRunner // "acp:<agent>" provider (ACP agents in the run's sandbox); nil when unconfigured
	repo         AgentRunRepository
	prOpener     PullRequestOpener
	logger       *zap.Logger

	// profiles and visibility decide whether an ACP run may start on its
	// role's model profile (WithModelProfiles, WithRepoVisibility).
	profiles   modelprofile.Source
	visibility modelprofile.Visibility
	now        func() time.Time

	// systemGithubToken is used for a run whose request leaves GithubToken
	// empty — same "configure once, reuse every run" pattern as beaver's
	// own GITHUB_TOKEN handling. "" disables the fallback (the request must
	// supply its own token, same as before this existed).
	systemGithubToken string

	pollInterval time.Duration
	watchTimeout time.Duration

	// prRetryDelays is the wait before each retry of OpenPullRequest after a
	// transient network failure (the run's branch is already pushed, so one
	// DNS blip should not cost the run its PR). nil disables retries.
	prRetryDelays []time.Duration
}

var defaultPRRetryDelays = []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second}

// Option configures optional parts of the agent service.
type Option func(*agentService)

// WithACPRunner enables the "acp:<agent>" provider. Without it, acp runs
// are refused.
func WithACPRunner(r SessionRunner) Option {
	return func(srv *agentService) { srv.acpRunner = r }
}

// WithModelProfiles sets where an ACP run's model profile comes from, by
// role. The default is modelprofile.Builtin: the builder and inspector
// profiles as Honeybee seeds them.
func WithModelProfiles(src modelprofile.Source) Option {
	return func(srv *agentService) { srv.profiles = src }
}

// WithRepoVisibility sets how a run's repository is found to be private.
// The default, modelprofile.AssumePrivate, holds every run to the private
// rule (zero-day retention).
func WithRepoVisibility(v modelprofile.Visibility) Option {
	return func(srv *agentService) { srv.visibility = v }
}

func NewAgentService(runner, ollamaRunner SessionRunner, repo AgentRunRepository, prOpener PullRequestOpener, systemGithubToken string, logger *zap.Logger, opts ...Option) AgentService {
	srv := &agentService{
		runner:            runner,
		ollamaRunner:      ollamaRunner,
		repo:              repo,
		prOpener:          prOpener,
		systemGithubToken: systemGithubToken,
		logger:            logger,
		pollInterval:      defaultWatchPollInterval,
		watchTimeout:      defaultWatchTimeout,
		prRetryDelays:     defaultPRRetryDelays,
		profiles:          modelprofile.Builtin{},
		visibility:        modelprofile.AssumePrivate{},
		now:               time.Now,
	}
	for _, o := range opts {
		o(srv)
	}
	return srv
}

// runnerFor selects the SessionRunner for a provider string.
func (srv *agentService) runnerFor(provider string) SessionRunner {
	switch {
	case strings.HasPrefix(provider, "ollama:"):
		return srv.ollamaRunner
	case strings.HasPrefix(provider, acpProviderPrefix):
		return srv.acpRunner
	}
	return srv.runner
}

func (srv *agentService) RunAgentTask(ctx context.Context, req RunAgentTaskRequest) (*greysealv1.AgentRun, error) {
	switch {
	case req.Provider == "aider":
		return srv.runAiderTask(ctx, req)
	case strings.HasPrefix(req.Provider, "ollama:"):
		return srv.runOllamaTask(ctx, req)
	case strings.HasPrefix(req.Provider, acpProviderPrefix):
		return srv.runACPTask(ctx, req)
	default:
		return nil, fmt.Errorf("provider %q is not yet implemented", req.Provider)
	}
}

// runAiderTask starts a code-editing run: an Aider container on a branch,
// followed by a PR once the outcome is satisfied.
func (srv *agentService) runAiderTask(ctx context.Context, req RunAgentTaskRequest) (*greysealv1.AgentRun, error) {
	runUUID := uuid.New().String()
	branchName := "agent/" + runUUID
	if hint := sanitizeBranchHint(req.PushBranchHint); hint != "" {
		branchName = "agent/" + hint
	}

	githubToken := req.GithubToken
	if githubToken == "" {
		githubToken = srv.systemGithubToken
	}

	srv.logger.Info("starting agent run",
		zap.String("provider", req.Provider),
		zap.String("repo_url", req.RepoURL),
		zap.String("branch", branchName),
	)

	startReq := req
	startReq.GithubToken = githubToken
	startReq.PushBranch = branchName
	startReq.TaskDescription = withBranchInstructions(req.TaskDescription, branchName)

	sessionID, err := srv.runner.StartSession(ctx, startReq)
	if err != nil {
		srv.logger.Error("failed to start agent session", zap.Error(err))
		return nil, fmt.Errorf("failed to start agent session: %w", err)
	}

	now := timestamppb.New(time.Now())
	run := &greysealv1.AgentRun{
		Uuid:       runUUID,
		Provider:   req.Provider,
		RepoUrl:    req.RepoURL,
		Status:     "running",
		SessionId:  sessionID,
		TicketUuid: req.TicketUUID,
		Isolation:  IsolationContainer, // Aider runs in a disposable container
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := srv.repo.Create(ctx, run); err != nil {
		srv.logger.Error("failed to persist agent run", zap.Error(err))
		return nil, fmt.Errorf("failed to persist agent run: %w", err)
	}

	srv.logger.Info("agent run started", zap.String("uuid", run.Uuid), zap.String("session_id", sessionID))

	go srv.watchForCompletion(context.Background(), watchParams{
		runUUID:     runUUID,
		sessionID:   sessionID,
		runner:      srv.runner,
		githubToken: githubToken,
		repoURL:     req.RepoURL,
		branch:      branchName,
		title:       prTitle(req.TaskDescription),
		body:        req.TaskDescription,
	})

	return run, nil
}

// runOllamaTask starts an in-process "ollama:<model>" run: a tool-calling
// loop against a local model, no repo and no PR. Used for orchestration
// tasks such as decomposing a design into draft tickets.
func (srv *agentService) runOllamaTask(ctx context.Context, req RunAgentTaskRequest) (*greysealv1.AgentRun, error) {
	if srv.ollamaRunner == nil {
		return nil, fmt.Errorf("provider %q requested but the ollama agent runner is not configured", req.Provider)
	}

	runUUID := uuid.New().String()
	srv.logger.Info("starting agent run", zap.String("provider", req.Provider), zap.String("uuid", runUUID))

	sessionID, err := srv.ollamaRunner.StartSession(ctx, req)
	if err != nil {
		srv.logger.Error("failed to start agent session", zap.Error(err))
		return nil, fmt.Errorf("failed to start agent session: %w", err)
	}

	now := timestamppb.New(time.Now())
	run := &greysealv1.AgentRun{
		Uuid:      runUUID,
		Provider:  req.Provider,
		RepoUrl:    "", // no repo — orchestration run
		Status:     "running",
		SessionId:  sessionID,
		TicketUuid: req.TicketUUID,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := srv.repo.Create(ctx, run); err != nil {
		srv.logger.Error("failed to persist agent run", zap.Error(err))
		return nil, fmt.Errorf("failed to persist agent run: %w", err)
	}

	srv.logger.Info("agent run started", zap.String("uuid", run.Uuid), zap.String("session_id", sessionID))

	go srv.watchForCompletion(context.Background(), watchParams{
		runUUID:   runUUID,
		sessionID: sessionID,
		runner:    srv.ollamaRunner,
		// no repoURL/branch/token — applyStatus skips PR opening for these
	})

	return run, nil
}

// IsolationContainer and IsolationHost are AgentRun.isolation values.
const (
	IsolationContainer = "container"
	IsolationHost      = "host"
)

// acpProviderPrefix selects the ACP runner: "acp:<agent>", e.g. "acp:opencode".
const acpProviderPrefix = "acp:"

// runACPTask starts an "acp:<agent>" run: the agent works in the run's
// sandbox and the runner relays its session. The run ends on the agent's
// stop reason; pushing and the PR are not part of it yet (the checkout and
// handoff tickets add them), so no PR is opened here.
func (srv *agentService) runACPTask(ctx context.Context, req RunAgentTaskRequest) (*greysealv1.AgentRun, error) {
	if srv.acpRunner == nil {
		return nil, fmt.Errorf("provider %q requested but the ACP runner is not configured", req.Provider)
	}

	model, err := srv.checkModelProfile(ctx, &req)
	if err != nil {
		return nil, err
	}

	runUUID := uuid.New().String()
	srv.logger.Info("starting agent run", zap.String("provider", req.Provider), zap.String("uuid", runUUID),
		zap.String("role", req.Role), zap.String("model", model.ID))

	sessionID, err := srv.acpRunner.StartSession(ctx, req)
	if err != nil {
		srv.logger.Error("failed to start agent session", zap.Error(err))
		return nil, fmt.Errorf("failed to start agent session: %w", err)
	}

	now := timestamppb.New(time.Now())
	run := &greysealv1.AgentRun{
		Uuid:       runUUID,
		Provider:   req.Provider,
		RepoUrl:    req.RepoURL,
		Status:     "running",
		SessionId:  sessionID,
		TicketUuid: req.TicketUUID,
		// The ACP agent runs in the run's sandbox container (GREY-46).
		Isolation:   IsolationContainer,
		Role:        req.Role,
		Model:       model.ID,
		ModelFamily: model.Family,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := srv.repo.Create(ctx, run); err != nil {
		srv.logger.Error("failed to persist agent run", zap.Error(err))
		return nil, fmt.Errorf("failed to persist agent run: %w", err)
	}

	srv.logger.Info("agent run started", zap.String("uuid", run.Uuid), zap.String("session_id", sessionID))

	go srv.watchForCompletion(context.Background(), watchParams{
		runUUID:   runUUID,
		sessionID: sessionID,
		runner:    srv.acpRunner,
		// no repoURL/branch/token: applyStatus opens no PR for acp runs yet
	})

	return run, nil
}

// checkModelProfile applies the role's model profile before an ACP run
// starts. It fills in the role (builder when empty) and the model (the
// profile's preferred one when empty), and refuses, with an error wrapping
// modelprofile.ErrRefused, a model outside the profile, a family the
// profile doesn't allow, retention too loose for the repository, or an
// inspector on the same family as the builder run on the ticket.
func (srv *agentService) checkModelProfile(ctx context.Context, req *RunAgentTaskRequest) (modelprofile.Model, error) {
	if req.Role == "" {
		req.Role = modelprofile.RoleBuilder
	}
	profile, err := srv.profiles.ModelProfile(ctx, req.Role)
	if err != nil {
		return modelprofile.Model{}, fmt.Errorf("%w: %v", ErrInvalidRequest, err)
	}
	model, err := profile.Choose(req.Model)
	if err != nil {
		return modelprofile.Model{}, err
	}
	req.Model = model.ID

	private, err := srv.visibility.Private(ctx, req.RepoURL)
	if err != nil {
		// Unknown visibility: hold the run to the private rule.
		srv.logger.Warn("repository visibility unknown; treating it as private", zap.Error(err))
		private = true
	}
	var prior []modelprofile.Prior
	if req.TicketUUID != "" && len(profile.IndependentOf) > 0 {
		runs, err := srv.repo.List(ctx, "", 0, map[string][]any{"ticket_uuid": {req.TicketUUID}})
		if err != nil {
			return modelprofile.Model{}, fmt.Errorf("reading the ticket's earlier runs: %w", err)
		}
		for _, r := range runs {
			prior = append(prior, modelprofile.Prior{Role: r.GetRole(), Model: r.GetModel(), Family: r.GetModelFamily()})
		}
	}
	check := modelprofile.Check{Profile: profile, Model: model, Private: private, Prior: prior, Day: srv.now()}
	if err := check.Allow(); err != nil {
		srv.logger.Info("agent run refused by its model profile", zap.String("role", req.Role), zap.String("model", model.ID), zap.Error(err))
		return modelprofile.Model{}, err
	}
	return model, nil
}

// withBranchInstructions appends the branch/PR instructions every agent run
// needs, regardless of provider: push to a specific, grey-seal-assigned
// branch, and don't open a pull request — grey-seal does that once the
// outcome is satisfied (see watchForCompletion), since no GitHub MCP
// integration is wired up yet.
func withBranchInstructions(taskDescription, branchName string) string {
	return fmt.Sprintf(
		"%s\n\nWhen your changes satisfy the rubric, commit them and push to a new branch named exactly %q on the \"origin\" remote. Do not open a pull request yourself — that is handled separately.",
		taskDescription, branchName,
	)
}

// sanitizeBranchHint turns free text (e.g. a ticket key like "FOX-7") into a
// valid, predictable git branch-name component: lowercase, runs of
// non-alphanumeric characters collapsed to a single "-", and leading/
// trailing "-" trimmed. Same shape as the frontend's serviceSlug helper.
func sanitizeBranchHint(s string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		case !lastDash && b.Len() > 0:
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.TrimSuffix(b.String(), "-")
}

// prTitle derives a short PR title from a (possibly long, multi-line) task
// description — the first line, truncated.
func prTitle(taskDescription string) string {
	title := taskDescription
	for i, r := range title {
		if r == '\n' {
			title = title[:i]
			break
		}
	}
	const maxLen = 72
	const ellipsis = "…" // 3 bytes in UTF-8
	if len(title) > maxLen {
		title = title[:maxLen-len(ellipsis)] + ellipsis
	}
	if title == "" {
		title = "Automated agent run"
	}
	return title
}

type watchParams struct {
	runUUID     string
	sessionID   string
	runner      SessionRunner
	githubToken string
	repoURL     string
	branch      string
	title       string
	body        string
}

// watchForCompletion polls the session until it reaches a terminal state,
// keeping the persisted AgentRun's status current, and opens a pull request
// the moment the outcome is satisfied. Runs detached from the originating
// request (its own background context + bounded timeout) so it isn't
// contingent on a client staying connected — but it also doesn't survive a
// process restart; see the plan doc for the accepted tradeoff.
func (srv *agentService) watchForCompletion(ctx context.Context, p watchParams) {
	ctx, cancel := context.WithTimeout(ctx, srv.watchTimeout)
	defer cancel()

	runner := p.runner
	if runner == nil {
		runner = srv.runner
	}

	ticker := time.NewTicker(srv.pollInterval)
	defer ticker.Stop()

	for {
		status, outcomeResult, err := runner.GetSessionStatus(ctx, p.sessionID)
		if err != nil {
			srv.logger.Warn("agent run watcher: failed to get session status",
				zap.String("uuid", p.runUUID), zap.Error(err))
		} else {
			srv.applyStatus(ctx, p, status, outcomeResult)
			if status == "terminated" || terminalOutcomeResults[outcomeResult] {
				return
			}
		}

		select {
		case <-ctx.Done():
			srv.logger.Warn("agent run watcher: timed out", zap.String("uuid", p.runUUID))
			return
		case <-ticker.C:
		}
	}
}

// applyStatus persists the latest status and, on a first-seen satisfied
// outcome, opens the pull request. Safe to call repeatedly — it only opens
// a PR once per run (guarded by the persisted PrUrl being empty).
func (srv *agentService) applyStatus(ctx context.Context, p watchParams, status, outcomeResult string) {
	run, err := srv.repo.Get(ctx, p.runUUID)
	if err != nil {
		srv.logger.Warn("agent run watcher: failed to load run", zap.String("uuid", p.runUUID), zap.Error(err))
		return
	}

	run.Status = status
	run.UpdatedAt = timestamppb.New(time.Now())
	srv.recordStop(ctx, p.runner, run)

	// A PR is opened only for a real GitHub repo run. Skipped when:
	//   - repoURL is empty — an "ollama:<model>" orchestration run has no repo;
	//   - repoURL is file:// — beaver's local-only mode (no GitHub remote), where
	//     the caller reads success by cloning the agent's branch directly.
	if outcomeResult == "satisfied" && run.PrUrl == "" && p.repoURL != "" && !strings.HasPrefix(p.repoURL, "file://") {
		prURL, err := srv.openPullRequestWithRetry(ctx, OpenPullRequestRequest{
			RepoURL: p.repoURL,
			Branch:  p.branch,
			Base:    "main",
			Title:   p.title,
			Body:    p.body,
			Token:   p.githubToken,
		})
		if err != nil {
			srv.logger.Error("agent run watcher: failed to open pull request",
				zap.String("uuid", p.runUUID), zap.Error(err))
			run.Error = err.Error()
		} else {
			srv.logger.Info("agent run watcher: opened pull request",
				zap.String("uuid", p.runUUID), zap.String("pr_url", prURL))
			run.PrUrl = prURL
		}
	} else if outcomeResult == "failed" && run.Error == "" {
		run.Error = "agent run did not produce a satisfying result"
	}

	if err := srv.repo.Update(ctx, p.runUUID, run); err != nil {
		srv.logger.Warn("agent run watcher: failed to persist run", zap.String("uuid", p.runUUID), zap.Error(err))
	}
}

// openPullRequestWithRetry retries OpenPullRequest only for transient network
// errors (DNS, connection, timeout). API-level failures such as a 422 for an
// existing PR are returned immediately.
func (srv *agentService) openPullRequestWithRetry(ctx context.Context, req OpenPullRequestRequest) (string, error) {
	for attempt := 0; ; attempt++ {
		prURL, err := srv.prOpener.OpenPullRequest(ctx, req)
		if err == nil || !isTransientNetworkError(err) || attempt >= len(srv.prRetryDelays) {
			return prURL, err
		}
		srv.logger.Warn("agent run watcher: transient error opening pull request, retrying",
			zap.Int("attempt", attempt+1), zap.Duration("wait", srv.prRetryDelays[attempt]), zap.Error(err))
		select {
		case <-ctx.Done():
			return "", err
		case <-time.After(srv.prRetryDelays[attempt]):
		}
	}
}

func isTransientNetworkError(err error) bool {
	var netErr net.Error
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) || errors.As(err, &netErr)
}

// GetAgentRun refreshes the run's status from the live provider session
// before returning it, since the provider is the source of truth while a
// session is still active.
func (srv *agentService) GetAgentRun(ctx context.Context, runUUID string) (*greysealv1.AgentRun, error) {
	run, err := srv.repo.Get(ctx, runUUID)
	if err != nil {
		srv.logger.Error("failed to get agent run", zap.String("uuid", runUUID), zap.Error(err))
		return nil, err
	}

	if run.Status == "terminated" || run.SessionId == "" {
		return run, nil
	}

	runner := srv.runnerFor(run.Provider)
	if runner == nil {
		return run, nil
	}
	status, outcomeResult, err := runner.GetSessionStatus(ctx, run.SessionId)
	if err != nil {
		srv.logger.Warn("failed to refresh agent run status from provider",
			zap.String("uuid", runUUID), zap.String("session_id", run.SessionId), zap.Error(err),
		)
		return run, nil
	}
	if status == run.Status && (outcomeResult != "satisfied" || run.PrUrl != "") {
		return run, nil
	}

	run.Status = status
	run.UpdatedAt = timestamppb.New(time.Now())
	srv.recordStop(ctx, runner, run)
	if err := srv.repo.Update(ctx, runUUID, run); err != nil {
		srv.logger.Warn("failed to persist refreshed agent run status", zap.String("uuid", runUUID), zap.Error(err))
	}
	return run, nil
}

func (srv *agentService) ListAgentRuns(ctx context.Context, status string, limit uint) ([]*greysealv1.AgentRun, error) {
	filter := map[string][]any{}
	if status != "" {
		filter["status"] = []any{status}
	}
	runs, err := srv.repo.List(ctx, "", limit, filter)
	if err != nil {
		srv.logger.Error("failed to list agent runs", zap.Error(err))
		return nil, err
	}
	return runs, nil
}

func (srv *agentService) StreamAgentRun(ctx context.Context, runUUID string, stream func(event AgentRunEvent) error) error {
	run, err := srv.repo.Get(ctx, runUUID)
	if err != nil {
		return fmt.Errorf("failed to load agent run: %w", err)
	}
	runner := srv.runnerFor(run.Provider)
	if runner == nil {
		return fmt.Errorf("no runner configured for provider %q", run.Provider)
	}
	return runner.StreamSession(ctx, run.SessionId, stream)
}

// recordStop copies a terminated session's stop reason and detail onto the
// run, for runners that report them.
func (srv *agentService) recordStop(ctx context.Context, runner SessionRunner, run *greysealv1.AgentRun) {
	ctl, ok := runner.(SessionController)
	if !ok || run.Status != "terminated" {
		return
	}
	reason, detail, err := ctl.SessionStop(ctx, run.SessionId)
	if err != nil {
		srv.logger.Warn("failed to read agent run stop reason", zap.String("uuid", run.Uuid), zap.Error(err))
		return
	}
	if reason != "" {
		run.StopReason = reason
	}
	if detail != "" {
		run.StopDetail = detail
	}
}

// runFinished reports whether a persisted run has ended.
func runFinished(run *greysealv1.AgentRun) bool {
	return run.Status == "terminated" || run.Status == "error"
}

// controllable loads a run that can still be steered or cancelled, and its
// runner's controller.
func (srv *agentService) controllable(ctx context.Context, runUUID string) (*greysealv1.AgentRun, SessionController, error) {
	run, err := srv.repo.Get(ctx, runUUID)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load agent run: %w", err)
	}
	if runFinished(run) {
		return nil, nil, fmt.Errorf("run %s (stop reason %q): %w", runUUID, run.StopReason, ErrRunFinished)
	}
	ctl, ok := srv.runnerFor(run.Provider).(SessionController)
	if !ok {
		return nil, nil, fmt.Errorf("provider %q: %w", run.Provider, ErrControlUnsupported)
	}
	return run, ctl, nil
}

func (srv *agentService) SteerAgentRun(ctx context.Context, runUUID, message string) (*greysealv1.AgentRun, error) {
	if strings.TrimSpace(message) == "" {
		return nil, fmt.Errorf("%w: message is required", ErrInvalidRequest)
	}
	run, ctl, err := srv.controllable(ctx, runUUID)
	if err != nil {
		return nil, err
	}
	if err := ctl.SteerSession(ctx, run.SessionId, message); err != nil {
		if errors.Is(err, ErrRunFinished) {
			return nil, fmt.Errorf("run %s: %w", runUUID, ErrRunFinished)
		}
		srv.logger.Error("failed to steer agent run", zap.String("uuid", runUUID), zap.Error(err))
		return nil, fmt.Errorf("failed to steer agent run: %w", err)
	}
	// The message itself is not logged: it may carry private content.
	srv.logger.Info("agent run steered", zap.String("uuid", runUUID))
	return run, nil
}

func (srv *agentService) CancelAgentRun(ctx context.Context, runUUID, reason string) (*greysealv1.AgentRun, error) {
	run, ctl, err := srv.controllable(ctx, runUUID)
	if err != nil {
		return nil, err
	}
	if err := ctl.CancelSession(ctx, run.SessionId, reason); err != nil {
		if errors.Is(err, ErrRunFinished) {
			return nil, fmt.Errorf("run %s: %w", runUUID, ErrRunFinished)
		}
		srv.logger.Error("failed to cancel agent run", zap.String("uuid", runUUID), zap.Error(err))
		return nil, fmt.Errorf("failed to cancel agent run: %w", err)
	}
	srv.logger.Info("agent run cancel requested", zap.String("uuid", runUUID))
	// The run's watcher records stop_reason "cancelled" and the reason as
	// stop_detail once the session has ended. Writing the run here would
	// race the watcher and could overwrite its terminal status.
	return run, nil
}

func (srv *agentService) GetAgentRunHandoff(ctx context.Context, runUUID string) (*greysealv1.AgentRun, error) {
	run, err := srv.repo.Get(ctx, runUUID)
	if err != nil {
		return nil, fmt.Errorf("failed to load agent run: %w", err)
	}
	return run, nil
}
