package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/taskmeeting"
	domainscheduler "github.com/Nyukimin/RenCrow_CORE/internal/domain/scheduler"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	domainmeeting "github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/eventstore"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

const runtimeLivingMeetingRetryUnknownReportAction = "retry_unknown_report"

type runtimeLivingMeetingRetryUnknownReportResponse struct {
	OccurrenceKey string `json:"occurrence_key"`
	ActorID       string `json:"actor_id"`
	RequestID     string `json:"request_id"`
	Status        string `json:"status"`
}

func runtimeLivingMeetingRetryUnknownReport(w http.ResponseWriter, r *http.Request, cfg *config.Config, deps *Dependencies, executor *runtimeTaskMeetingOccurrenceExecutor, request runtimeLivingMeetingManualRequest) {
	if !validRuntimeLivingMeetingRetryUnknownReportRequest(request) {
		http.Error(w, "invalid report recovery request", http.StatusBadRequest)
		return
	}
	key, err := domainmeeting.ParseOccurrenceKey(request.OccurrenceKey)
	if err != nil || key.RequestID == "" || deps == nil || deps.schedulerStore == nil || executor == nil {
		http.Error(w, "invalid report recovery request", http.StatusBadRequest)
		return
	}
	if !runtimeLivingMeetingManualOwnerReady(cfg, deps, executor) {
		http.Error(w, "meeting recovery unavailable", http.StatusServiceUnavailable)
		return
	}
	schedule, found, err := findRuntimeLivingMeetingManualSchedule(r.Context(), deps.schedulerStore, key.RequestID)
	if err != nil || !found || schedule.TaskMeetingManual == nil || schedule.TaskMeetingManual.OwnerScheduleID != key.ScheduleID ||
		schedule.TaskMeetingManual.OwnerScheduleID != deps.taskMeetingScheduleID || schedule.TaskMeetingManual.RosterID != domainscheduler.ManualTaskMeetingBookClubRosterID {
		http.Error(w, "meeting recovery unavailable", http.StatusServiceUnavailable)
		return
	}
	dueAt := schedule.NextRunAt
	if schedule.PendingOccurrenceAt != nil {
		dueAt = *schedule.PendingOccurrenceAt
	}
	if dueAt.IsZero() || schedule.Timing == nil {
		http.Error(w, "meeting recovery unavailable", http.StatusServiceUnavailable)
		return
	}
	schedulerOccurrenceKey, err := domainscheduler.OccurrenceKey(schedule, dueAt, domainmeeting.TimezoneJST)
	if err != nil {
		http.Error(w, "meeting recovery unavailable", http.StatusServiceUnavailable)
		return
	}
	occurrence := domainscheduler.ScheduledOccurrence{OccurrenceKey: schedulerOccurrenceKey, ScheduledAt: dueAt, Timing: *schedule.Timing}
	expectedKey, err := taskmeeting.OccurrenceKeyFromScheduled(schedule, occurrence)
	if err != nil || expectedKey.String() != request.OccurrenceKey {
		http.Error(w, "report recovery request does not match the manual occurrence", http.StatusConflict)
		return
	}
	if err := validateTaskMeetingScheduledOccurrence(schedule, occurrence); err != nil {
		http.Error(w, "meeting recovery unavailable", http.StatusServiceUnavailable)
		return
	}
	snapshot, err := resolveRuntimeTaskMeetingOccurrence(r.Context(), cfg, deps, schedule, occurrence, executor.actors, executor.coders...)
	if err != nil || snapshot.Key.String() != request.OccurrenceKey {
		http.Error(w, "meeting recovery unavailable", http.StatusServiceUnavailable)
		return
	}
	ownerCtx, err := executor.withOwnerScope(r.Context(), snapshot.meetingCoordinatorActorID(), snapshot.Key.String())
	if err != nil {
		http.Error(w, "meeting recovery unavailable", http.StatusServiceUnavailable)
		return
	}
	current, found, err := executor.findCurrentOccurrence(ownerCtx, snapshot)
	if err != nil || !found || current.CurrentTurn == nil || current.Status != domainmeeting.StatusReporting || current.CurrentTurn.Kind != domainmeeting.TurnReport ||
		current.CurrentTurn.ActorID != request.ActorID || current.CurrentTurn.GenerationRequestID != request.ExpectedRequestID {
		http.Error(w, "report recovery request conflicts with the current meeting", http.StatusConflict)
		return
	}
	root, rootRun, rootProof, authorizeReceipt, authorizeState, err := runtimeLivingMeetingRetryRoot(ownerCtx, executor, snapshot, schedule, occurrence)
	if err != nil || current.TaskRef == nil || current.RunRef == nil || *current.TaskRef != root.TaskID || *current.RunRef != rootRun.RunID || current.TaskManagerEvidenceID != rootProof.AdmissionEvidenceID {
		http.Error(w, "meeting recovery unavailable", http.StatusServiceUnavailable)
		return
	}
	authorizeSource := func(authCtx context.Context, source domaintask.Task, sourceRun domaintask.Run, shared domaintask.SharedRoleContext) error {
		if err := authorizeState(authCtx, source, sourceRun, shared); err != nil {
			return err
		}
		if source.Assignee != request.ActorID || source.TaskMeetingInvocation == nil || source.TaskMeetingInvocation.Purpose != domaintask.TaskMeetingPurposeRecipientContext ||
			source.ParentTaskID != root.TaskID || sourceRun.TaskID != source.TaskID {
			return eventstore.ErrTaskMeetingForbidden
		}
		return nil
	}
	task, run, err := deps.taskManager.FindTaskMeetingGenerationInvocation(ownerCtx, request.OccurrenceKey, domaintask.TaskMeetingPurposeReport,
		request.ActorID, modulecore.RequestID(request.ExpectedRequestID), authorizeReceipt, authorizeState, authorizeSource)
	if err != nil || task.Assignee != request.ActorID || run.Assignee != request.ActorID || task.Status != domaintask.StatusFailed || run.Status != domaintask.RunStatusFailed ||
		task.TaskMeetingInvocation == nil || task.TaskMeetingInvocation.GenerationRequestID != modulecore.RequestID(request.ExpectedRequestID) {
		http.Error(w, "no matching failed report generation is available", http.StatusConflict)
		return
	}
	actor := executor.agents[request.ActorID]
	if actor == nil || current.CurrentTurn.GenerationInputSHA256 == "" {
		http.Error(w, "failed report input cannot be restored", http.StatusConflict)
		return
	}
	if _, err := actor.RestoreTaskMeetingPreparedGeneration(task, run, current.CurrentTurn.GenerationInputSHA256); err != nil {
		http.Error(w, "failed report input does not match the current turn", http.StatusConflict)
		return
	}
	receipt, err := deps.taskManager.GetTaskMeetingGenerationUnknown(ownerCtx, task.TaskID, run.RunID, authorizeState)
	if err != nil || receipt.ValidateRun(task, run) != nil || receipt.Purpose != domaintask.TaskMeetingPurposeReport || receipt.ActorID != request.ActorID ||
		receipt.GenerationRequestID != modulecore.RequestID(request.ExpectedRequestID) || receipt.Reason != domaintask.TaskMeetingGenerationUnknownReasonEffectReturned {
		http.Error(w, "no matching terminal unknown report receipt is available", http.StatusConflict)
		return
	}
	if err := deps.taskManager.RecoverTaskMeetingUnknownGenerationFence(ownerCtx, task.TaskID, run.RunID, receipt, authorizeState); err != nil {
		http.Error(w, "failed report execution fence is still active", http.StatusConflict)
		return
	}
	store, ok := deps.workstreamStore.(interface {
		LoadOrCreateMeetingOccurrence(context.Context, domainmeeting.StoreAccess, domainmeeting.OccurrenceKey, domainmeeting.Meeting) (domainmeeting.OccurrenceRecord, error)
		SaveMeetingOccurrence(context.Context, domainmeeting.StoreAccess, domainmeeting.OccurrenceKey, domainmeeting.Guard, string, domainmeeting.Meeting) (domainmeeting.OccurrenceRecord, error)
		FindMeetingOccurrence(context.Context, domainmeeting.StoreAccess, domainmeeting.OccurrenceKey) (domainmeeting.Meeting, bool, error)
	})
	if !ok || store == nil {
		http.Error(w, "meeting recovery unavailable", http.StatusServiceUnavailable)
		return
	}
	coordinator := taskmeeting.NewCoordinator(runtimeTaskMeetingConfiguration{snapshot: snapshot, scheduledAt: occurrence.ScheduledAt},
		runtimeTaskMeetingAuthority{snapshot: snapshot}, store, nil, nil, nil, executor.clock)
	opened, err := coordinator.RetryUnknownReportGeneration(ownerCtx, taskmeeting.ScheduledInput{Schedule: schedule, Occurrence: occurrence}, request.ActorID,
		request.ExpectedRequestID, request.RequestID, receipt)
	if err != nil || opened.Created {
		http.Error(w, "report recovery lost its current-state check", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(runtimeLivingMeetingRetryUnknownReportResponse{OccurrenceKey: request.OccurrenceKey, ActorID: request.ActorID,
		RequestID: request.RequestID, Status: "pending"})
}

func validRuntimeLivingMeetingRetryUnknownReportRequest(request runtimeLivingMeetingManualRequest) bool {
	if request.Action != runtimeLivingMeetingRetryUnknownReportAction || !domainscheduler.ValidManualTaskMeetingBookClubActorID(request.ActorID) || request.OccurrenceKey == "" ||
		request.OccurrenceID != "" || len(request.Seats) != 0 ||
		request.Topic != "" || request.RosterID != "" || request.BookTitle != "" || request.BoardThreadID != "" || request.BoardChannelID != "" || request.FacilitatorID != "" {
		return false
	}
	newRequestID := modulecore.RequestID(request.RequestID)
	oldRequestID := modulecore.RequestID(request.ExpectedRequestID)
	if newRequestID.Validate() != nil || oldRequestID.Validate() != nil || newRequestID == oldRequestID {
		return false
	}
	key, err := domainmeeting.ParseOccurrenceKey(request.OccurrenceKey)
	return err == nil && key.RequestID != ""
}

func runtimeLivingMeetingRetryRoot(ctx context.Context, executor *runtimeTaskMeetingOccurrenceExecutor, snapshot runtimeTaskMeetingOccurrenceSnapshot, schedule domainscheduler.Schedule, occurrence domainscheduler.ScheduledOccurrence) (domaintask.Task, domaintask.Run, domaintask.TaskMeetingRootProof, domaintask.TaskMeetingInvocationOperationAuthorizer, domaintask.TaskMeetingReadAuthorizationCheck, error) {
	if executor == nil || executor.deps == nil || executor.deps.taskManager == nil {
		return domaintask.Task{}, domaintask.Run{}, domaintask.TaskMeetingRootProof{}, nil, nil, taskmeeting.ErrUnavailable
	}
	authorizeReceipt := func(authCtx context.Context) error {
		if authCtx == nil || authCtx.Err() != nil || executor.deps.taskCenterUserID != snapshot.Declaration.OwnerUserID {
			return eventstore.ErrTaskMeetingForbidden
		}
		return executor.authorizeCurrentTaskMeetingEffect(snapshot)
	}
	authorizeState := executor.authorizeTaskState(snapshot)
	timing, err := taskMeetingOccurrenceTaskTiming(snapshot.Declaration.Timing, occurrence.ScheduledAt)
	if err != nil {
		return domaintask.Task{}, domaintask.Run{}, domaintask.TaskMeetingRootProof{}, nil, nil, err
	}
	rootInput, err := json.Marshal(struct {
		Schema        string                `json:"schema"`
		OccurrenceKey string                `json:"occurrence_key"`
		DueAt         time.Time             `json:"due_at"`
		ScheduleID    modulecore.ScheduleID `json:"schedule_id"`
	}{"task_meeting.root.v1", snapshot.Key.String(), occurrence.ScheduledAt.UTC(), schedule.ScheduleID})
	if err != nil {
		return domaintask.Task{}, domaintask.Run{}, domaintask.TaskMeetingRootProof{}, nil, nil, err
	}
	request := domaintask.TaskMeetingInvocationRequest{
		OccurrenceKey: snapshot.Key.String(), Purpose: domaintask.TaskMeetingPurposeRoot,
		RosterID: snapshot.meetingRosterID(), BookDiscussion: snapshot.bookDiscussion(),
		CoordinatorActorID: snapshot.meetingCoordinatorActorID(), ActorID: snapshot.meetingCoordinatorActorID(),
		ConfiguredOwnerUserID: snapshot.Declaration.OwnerUserID, ConfigRevision: snapshot.Declaration.Revision,
		RegistrationEvidenceID: snapshot.Registration.RegistrationEvidenceID, FrozenConfig: append(json.RawMessage(nil), snapshot.Registration.FrozenDeclaration...),
		Audience: snapshot.meetingAudience(), FrozenInput: rootInput, Timing: timing,
	}
	root, run, proof, err := executor.deps.taskManager.FindTaskMeetingRootInvocation(ctx, request, authorizeReceipt, authorizeState)
	return root, run, proof, authorizeReceipt, authorizeState, err
}
