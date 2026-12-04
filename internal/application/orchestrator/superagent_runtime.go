package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/domain/routing"
	domainsuperagent "github.com/Nyukimin/RenCrow_CORE/internal/domain/superagent"
	"github.com/Nyukimin/RenCrow_CORE/internal/turntiming"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

// LeadAgentRunInput is the request context the SuperAgent ledger records for
// one Lead Agent run. It is a plain value so every Lead Agent entry point (the
// message orchestrators and the authenticated OPS ingress) records its run
// through RecordLeadAgentRunStarted/Finished without having to fabricate a
// ProcessMessageRequest.
type LeadAgentRunInput struct {
	TraceID   string
	SessionID string
	Channel   string
	ChatID    string
	// Goal is stored verbatim as AgentRun.Goal and in the ContextPack summary.
	Goal string

	// The Resume fields mirror ProcessMessageRequest. They apply together only
	// when the revision is positive and both texts are non-blank; otherwise a
	// fresh checkpoint is issued.
	ResumeCheckpointRevision int
	ResumeCheckpointSummary  string
	ResumeNextAction         string
	ResumeCheckpointID       modulecore.CheckpointID
}

func leadAgentRunInputFromRequest(req ProcessMessageRequest) LeadAgentRunInput {
	return LeadAgentRunInput{
		TraceID:                  req.TraceID,
		SessionID:                req.SessionID,
		Channel:                  req.Channel,
		ChatID:                   req.ChatID,
		Goal:                     req.UserMessage,
		ResumeCheckpointRevision: req.ResumeCheckpointRevision,
		ResumeCheckpointSummary:  req.ResumeCheckpointSummary,
		ResumeNextAction:         req.ResumeNextAction,
		ResumeCheckpointID:       req.ResumeCheckpointID,
	}
}

// LeadAgentRunRecord is what RecordLeadAgentRunStarted returns: the identity
// that RecordLeadAgentRunFinished and the Subagent runtime context correlate on.
type LeadAgentRunRecord struct {
	StartedAt      time.Time
	TraceID        modulecore.TraceID
	StartedEventID modulecore.EventID
}

// resolveLeadAgentRun consumes the exact identity already verified and bound
// by this turn's activation, before the Lead Agent or its subagents start.
func (a *taskLifecycleActivation) resolveLeadAgentRun(taskID modulecore.TaskID, actor string, recorder SuperAgentRuntimeRecorder, controller SuperAgentRunController) (modulecore.RunID, error) {
	if a.lifecycle == nil {
		if recorder != nil || controller != nil {
			return "", fmt.Errorf("active run for task %s is unavailable", taskID)
		}
		return "", nil
	}
	canonicalActor, err := canonicalCoreActor(actor)
	if err != nil {
		return "", fmt.Errorf("resolve active run for lead agent: %w", err)
	}
	execution := a.actorTasks[canonicalActor]
	if execution.taskID != taskID || execution.runID == "" {
		return "", fmt.Errorf("resolve active run for lead agent: no bound execution for task %s and actor %s", taskID, canonicalActor)
	}
	return execution.runID, nil
}

func validateLeadAgentIdentity(taskID modulecore.TaskID, runID modulecore.RunID, actor string) (string, error) {
	if err := taskID.Validate(); err != nil {
		return "", fmt.Errorf("lead agent task identity is invalid: %w", err)
	}
	if err := runID.Validate(); err != nil {
		return "", fmt.Errorf("lead agent run identity is invalid: %w", err)
	}
	actorID, err := canonicalCoreActor(actor)
	if err != nil {
		return "", fmt.Errorf("lead agent actor identity is invalid: %w", err)
	}
	if err := domainsuperagent.ValidateActorID(actor); err != nil {
		return "", fmt.Errorf("lead agent actor identity is invalid: %w", err)
	}
	return actorID, nil
}

// RecordLeadAgentRunStarted saves the running AgentRun, its lead_agent.started
// event and its ContextPack. A nil recorder records nothing and still returns a
// start time.
func RecordLeadAgentRunStarted(ctx context.Context, recorder SuperAgentRuntimeRecorder, req LeadAgentRunInput, taskID modulecore.TaskID, runID modulecore.RunID, actor string, route routing.Route) (LeadAgentRunRecord, error) {
	startedAt := time.Now().UTC()
	if recorder == nil {
		return LeadAgentRunRecord{StartedAt: startedAt}, nil
	}
	actorID, err := validateLeadAgentIdentity(taskID, runID, actor)
	if err != nil {
		return LeadAgentRunRecord{}, err
	}
	traceID := modulecore.TraceID(req.TraceID)
	if err := traceID.Validate(); err != nil {
		return LeadAgentRunRecord{}, fmt.Errorf("lead agent trace identity is invalid: %w", err)
	}
	checkpointRevision, checkpointSummary, nextAction, checkpointAt, checkpointID := resumeCheckpoint(req, route, startedAt)
	run := domainsuperagent.AgentRun{
		RunID:              runID,
		TaskID:             taskID,
		WorkstreamID:       req.SessionID,
		ActorID:            actorID,
		Goal:               req.Goal,
		Status:             "running",
		StartedAt:          startedAt,
		Summary:            fmt.Sprintf("route=%s", route),
		ResumePolicy:       "checkpoint",
		CheckpointID:       checkpointID,
		CheckpointRevision: checkpointRevision,
		CheckpointSummary:  checkpointSummary,
		NextAction:         nextAction,
		LastCheckpointAt:   checkpointAt,
	}
	if err := recorder.SaveAgentRun(ctx, run); err != nil {
		return LeadAgentRunRecord{}, fmt.Errorf("failed to save lead agent run start: %w", err)
	}
	turntiming.Mark(ctx, turntiming.PointLeadAgentRunSaved)
	event := modulecore.NewEventEnvelope(traceID, "", nil, "superagent", "lead_agent.started", startedAt, map[string]any{
		"route": string(route), "status": "running",
	})
	event.TaskID = taskID
	event.RunID = runID
	event.ActorKind = "agent"
	event.ActorID = actorID
	if err := recorder.Append(ctx, event); err != nil {
		return LeadAgentRunRecord{}, fmt.Errorf("failed to save lead agent start event: %w", err)
	}
	turntiming.Mark(ctx, turntiming.PointLeadAgentStartEventAppended)
	pack := domainsuperagent.ContextPack{
		ArtifactID:      modulecore.NewArtifactID(),
		Kind:            modulecore.ArtifactKindContextPack,
		TaskID:          taskID,
		RunID:           runID,
		WorkstreamID:    req.SessionID,
		Summary:         fmt.Sprintf("route=%s channel=%s chat_id=%s user_message=%s", route, req.Channel, req.ChatID, req.Goal),
		IncludedSources: []string{"session:" + req.SessionID, "channel:" + req.Channel, "route:" + string(route)},
		TokenEstimate:   estimateRuntimeContextTokens(req.Goal),
		CreatedAt:       startedAt,
	}
	// The content digest is stamped from the body of the pack built above, so the
	// persisted row always carries the digest of the summary, sources and token
	// estimate that were actually saved. The body layout is declared once by the
	// superagent domain and the hash form by modules/core; the producer copies
	// neither, and a supersession reference stays empty until a real supersede
	// operation appends one.
	pack.ContentHash = domainsuperagent.ComputeContextPackContentHash(pack)
	if err := recorder.SaveContextPack(ctx, pack); err != nil {
		return LeadAgentRunRecord{}, fmt.Errorf("failed to save lead agent context pack: %w", err)
	}
	turntiming.Mark(ctx, turntiming.PointLeadContextPackSaved)
	return LeadAgentRunRecord{StartedAt: startedAt, TraceID: traceID, StartedEventID: event.EventID}, nil
}

// RecordLeadAgentRunFinished saves the terminal AgentRun and its
// lead_agent.<status> event, correlated to the record returned by
// RecordLeadAgentRunStarted.
func RecordLeadAgentRunFinished(ctx context.Context, recorder SuperAgentRuntimeRecorder, req LeadAgentRunInput, taskID modulecore.TaskID, runID modulecore.RunID, actor string, route routing.Route, record LeadAgentRunRecord, status string, summary string) error {
	if recorder == nil {
		return nil
	}
	actorID, err := validateLeadAgentIdentity(taskID, runID, actor)
	if err != nil {
		return err
	}
	if record.StartedAt.IsZero() {
		record.StartedAt = time.Now().UTC()
	}
	completedAt := time.Now().UTC()
	checkpointRevision, checkpointSummary, nextAction, checkpointAt, checkpointID := resumeCheckpoint(req, route, record.StartedAt)
	run := domainsuperagent.AgentRun{
		RunID:              runID,
		TaskID:             taskID,
		WorkstreamID:       req.SessionID,
		ActorID:            actorID,
		Goal:               req.Goal,
		Status:             status,
		StartedAt:          record.StartedAt,
		CompletedAt:        completedAt,
		Summary:            summary,
		ResumePolicy:       "checkpoint",
		CheckpointID:       checkpointID,
		CheckpointRevision: checkpointRevision,
		CheckpointSummary:  checkpointSummary,
		NextAction:         nextAction,
		LastCheckpointAt:   checkpointAt,
	}
	if err := recorder.SaveAgentRun(ctx, run); err != nil {
		return fmt.Errorf("failed to save lead agent run %s: %w", status, err)
	}
	if record.TraceID == "" || record.StartedEventID == "" {
		return fmt.Errorf("lead agent event context is missing")
	}
	event := modulecore.NewEventEnvelope(record.TraceID, record.StartedEventID, nil, "superagent", "lead_agent."+status, completedAt, map[string]any{
		"route":  string(route),
		"status": status, "summary": summary,
	})
	event.TaskID = taskID
	event.RunID = runID
	event.ActorKind = "agent"
	event.ActorID = actorID
	if err := recorder.Append(ctx, event); err != nil {
		return fmt.Errorf("failed to save lead agent %s event: %w", status, err)
	}
	return nil
}

func resumeCheckpoint(req LeadAgentRunInput, route routing.Route, fallbackAt time.Time) (int, string, string, time.Time, modulecore.CheckpointID) {
	if req.ResumeCheckpointRevision > 0 && strings.TrimSpace(req.ResumeCheckpointSummary) != "" && strings.TrimSpace(req.ResumeNextAction) != "" {
		if err := req.ResumeCheckpointID.Validate(); err != nil {
			panic(fmt.Errorf("resume checkpoint requires canonical checkpoint_id: %w", err))
		}
		return req.ResumeCheckpointRevision, strings.TrimSpace(req.ResumeCheckpointSummary), strings.TrimSpace(req.ResumeNextAction), fallbackAt, req.ResumeCheckpointID
	}
	return 1, fmt.Sprintf("request accepted; route=%s", route), "dispatch with the same task_id", fallbackAt, modulecore.NewCheckpointID()
}

func estimateRuntimeContextTokens(text string) int {
	if text == "" {
		return 1
	}
	estimate := len([]rune(text)) / 4
	if estimate < 1 {
		return 1
	}
	return estimate
}
