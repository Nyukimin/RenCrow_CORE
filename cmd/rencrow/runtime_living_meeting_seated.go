package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/worldread"
	taskmeetingapp "github.com/Nyukimin/RenCrow_CORE/internal/application/taskmeeting"
	domainscheduler "github.com/Nyukimin/RenCrow_CORE/internal/domain/scheduler"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/eventstore"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

const runtimeLivingMeetingConfirmLivingSeatedAction = "confirm_living_seated"

type runtimeLivingMeetingSeatedResponse struct {
	OccurrenceID string `json:"occurrence_id"`
	Acknowledged bool   `json:"acknowledged"`
}

func runtimeLivingMeetingConfirmLivingSeated(w http.ResponseWriter, r *http.Request, cfg *config.Config, deps *Dependencies,
	executor *runtimeTaskMeetingOccurrenceExecutor, request runtimeLivingMeetingManualRequest) {
	if request.RequestID != "" || request.OccurrenceKey != "" || request.ActorID != "" || request.ExpectedRequestID != "" ||
		request.Topic != "" || request.RosterID != "" || request.BookTitle != "" || request.BoardThreadID != "" ||
		request.BoardChannelID != "" || request.FacilitatorID != "" || request.OccurrenceID == "" || len(request.Seats) == 0 {
		http.Error(w, "invalid living seating confirmation", http.StatusBadRequest)
		return
	}
	key, err := taskmeeting.ParseOccurrenceKey(request.OccurrenceID)
	if err != nil || key.RequestID == "" {
		http.Error(w, "invalid living seating confirmation", http.StatusBadRequest)
		return
	}
	owner, ok := deps.canonicalEventStore.(taskMeetingOccurrenceRegistrationOwner)
	if !ok || owner == nil {
		http.Error(w, "living seating confirmation unavailable", http.StatusServiceUnavailable)
		return
	}
	pin, found, err := findRuntimeTaskMeetingOccurrencePin(r.Context(), cfg, deps, owner, key)
	if err != nil || !found {
		http.Error(w, "living seating confirmation unavailable", http.StatusServiceUnavailable)
		return
	}
	meeting, declaration, err := runtimeLivingMeetingReadOccurrenceFromPin(r.Context(), executor, owner, key, pin)
	if err != nil {
		http.Error(w, "living seating confirmation unavailable", http.StatusServiceUnavailable)
		return
	}
	if meeting.BookDiscussion == nil || len(meeting.WorldSeatAssignments) != len(meeting.Participants) {
		http.Error(w, "living seating confirmation does not match an active book-club occurrence", http.StatusConflict)
		return
	}
	if meeting.LivingSeatedAcknowledgement != nil {
		if runtimeLivingMeetingSeatedRequestMatchesAssignments(request.Seats, meeting.LivingSeatedAcknowledgement.Assignments) {
			writeRuntimeLivingMeetingSeatedAccepted(w, request.OccurrenceID)
			return
		}
		http.Error(w, "living seating confirmation conflicts with the persisted acknowledgement", http.StatusConflict)
		return
	}
	if meeting.Status != taskmeeting.StatusGathering || !runtimeLivingMeetingSeatedRequestMatchesAssignments(request.Seats, meeting.WorldSeatAssignments) {
		http.Error(w, "living seating confirmation does not match the active canonical assignments", http.StatusConflict)
		return
	}
	now := time.Now
	if executor.clock != nil {
		now = executor.clock
	}
	if meeting.ScopeEvidence == nil || !now().Before(meeting.DeadlineAt) {
		http.Error(w, "living seating confirmation is not available for this occurrence", http.StatusConflict)
		return
	}
	var reader interface {
		Snapshot(context.Context) (worldread.Snapshot, error)
		ReadScope() worldread.ReadScope
	}
	if executor.worldSnapshotReader != nil {
		reader, _ = executor.worldSnapshotReader.(interface {
			Snapshot(context.Context) (worldread.Snapshot, error)
			ReadScope() worldread.ReadScope
		})
	} else {
		pinnedReader, readerErr := newRuntimeTaskMeetingPinnedWorldReader(cfg, declaration)
		if readerErr != nil {
			http.Error(w, "living seating confirmation unavailable", http.StatusServiceUnavailable)
			return
		}
		reader = pinnedReader
	}
	if reader == nil || !runtimeLivingMeetingReadScopeMatches(reader.ReadScope(), declaration) {
		http.Error(w, "living seating confirmation WORLD scope mismatch", http.StatusConflict)
		return
	}
	snapshot, err := reader.Snapshot(r.Context())
	if err != nil {
		http.Error(w, "living seating confirmation WORLD read unavailable", http.StatusServiceUnavailable)
		return
	}
	observedAt := now().UTC()
	if !observedAt.Before(meeting.DeadlineAt) {
		http.Error(w, "living seating confirmation is not available for this occurrence", http.StatusConflict)
		return
	}
	if snapshot.WorldID != declaration.WorldID || snapshot.TimelineID != declaration.TimelineID || snapshot.TimelineEpoch != declaration.TimelineEpoch ||
		!runtimeLivingMeetingSnapshotHasCanonicalSeats(snapshot.Actors, declaration, meeting, request.Seats) {
		http.Error(w, "living seating confirmation does not match the live WORLD snapshot", http.StatusConflict)
		return
	}
	acknowledgement := taskmeeting.LivingSeatedAcknowledgement{
		OccurrenceKey: key,
		Snapshot: taskmeeting.LivingSeatedSnapshotEvidence{WorldID: snapshot.WorldID, TimelineID: snapshot.TimelineID, TimelineEpoch: snapshot.TimelineEpoch,
			StateSeq: snapshot.StateSeq, StateHash: snapshot.StateHash},
		ObservedAt: observedAt, Assignments: append([]taskmeeting.WorldSeatAssignment(nil), meeting.WorldSeatAssignments...),
	}
	var wakeScheduleID modulecore.ScheduleID
	var wakeOccurrenceID string
	if deps.schedulerRuntimeWake != nil {
		manualSchedule, found, lookupErr := findRuntimeLivingMeetingManualSchedule(r.Context(), deps.schedulerStore, key.RequestID)
		if lookupErr == nil && found && manualSchedule.TaskMeetingManual != nil && manualSchedule.TaskMeetingManual.OwnerScheduleID == key.ScheduleID && manualSchedule.Timing != nil {
			due := domainscheduler.ScheduledOccurrence{ScheduledAt: meeting.ScheduledAt, Timing: *cloneRuntimeTaskTiming(manualSchedule.Timing)}
			due.OccurrenceKey, lookupErr = domainscheduler.OccurrenceKey(manualSchedule, due.ScheduledAt, taskmeeting.TimezoneJST)
			if lookupErr == nil {
				validatedKey, validateErr := taskmeetingapp.OccurrenceKeyFromScheduled(manualSchedule, due)
				if validateErr == nil && validatedKey == key {
					wakeScheduleID = manualSchedule.ScheduleID
					wakeOccurrenceID = due.OccurrenceKey
				}
			}
		}
	}
	if err := runtimeLivingMeetingPersistSeatedAcknowledgement(r, cfg, deps, executor, owner, pin, declaration, meeting, acknowledgement); err != nil {
		if errors.Is(err, taskmeeting.ErrConflict) {
			http.Error(w, "living seating acknowledgement changed concurrently", http.StatusConflict)
			return
		}
		http.Error(w, "living seating confirmation unavailable", http.StatusServiceUnavailable)
		return
	}
	if deps.schedulerRuntimeWake != nil && wakeScheduleID != "" && wakeOccurrenceID != "" {
		deps.schedulerRuntimeWake(wakeScheduleID, wakeOccurrenceID, func(ctx context.Context) bool {
			return runtimeLivingMeetingSeatedWakeReady(ctx, executor, owner, pin, key)
		})
	}
	writeRuntimeLivingMeetingSeatedAccepted(w, request.OccurrenceID)
}

func runtimeLivingMeetingSeatedWakeReady(ctx context.Context, executor *runtimeTaskMeetingOccurrenceExecutor,
	owner taskMeetingOccurrenceRegistrationOwner,
	pin eventstore.TaskMeetingOccurrenceRegistrationReceipt, key taskmeeting.OccurrenceKey) bool {
	if ctx == nil || key.Validate() != nil || pin.OccurrenceKey != key.String() {
		return false
	}
	meeting, _, err := runtimeLivingMeetingReadOccurrenceFromPin(ctx, executor, owner, key, pin)
	return err == nil && meeting.BookDiscussion != nil && meeting.Status == taskmeeting.StatusGathering &&
		meeting.LivingSeatedAcknowledgement != nil && meeting.LivingSeatedAcknowledgement.OccurrenceKey == key &&
		meeting.CurrentTurn == nil && len(meeting.Reports) == 0 && len(meeting.Answers) == 0
}

func runtimeLivingMeetingSeatedRequestMatchesAssignments(seats map[string]string, assignments []taskmeeting.WorldSeatAssignment) bool {
	if len(seats) == 0 || len(seats) != len(assignments) {
		return false
	}
	for _, assignment := range assignments {
		if seats[assignment.ActorID] != assignment.SlotID {
			return false
		}
	}
	return true
}

func runtimeLivingMeetingSnapshotHasCanonicalSeats(actors []worldread.Actor, declaration taskmeeting.TaskMeetingDeclaration,
	meeting taskmeeting.Meeting, seats map[string]string) bool {
	worldActors := make(map[string]worldread.Actor, len(actors))
	for _, actor := range actors {
		if _, duplicate := worldActors[actor.ActorID]; duplicate {
			return false
		}
		worldActors[actor.ActorID] = actor
	}
	bindings := make(map[string]string, len(meeting.WorldActorBindings))
	for _, binding := range meeting.WorldActorBindings {
		bindings[binding.CoreActorID] = binding.WorldActorID
	}
	for _, assignment := range meeting.WorldSeatAssignments {
		worldID, found := bindings[assignment.ActorID]
		actor, present := worldActors[worldID]
		if !found || !present || !actor.Present || actor.RoomID != declaration.Rooms.Living || actor.SlotID != assignment.SlotID ||
			actor.ActivityID != "" || actor.ActivityKind != "" || actor.MovePhase != "" || seats[assignment.ActorID] != actor.SlotID {
			return false
		}
	}
	return true
}

func runtimeLivingMeetingReadScopeMatches(scope worldread.ReadScope, declaration taskmeeting.TaskMeetingDeclaration) bool {
	if scope.BaseURL != declaration.WorldBaseURL || scope.WorldID != declaration.WorldID || scope.TimelineID != declaration.TimelineID ||
		scope.TimelineEpoch != declaration.TimelineEpoch || len(scope.ActorIDs) != len(declaration.WorldActorBindings) {
		return false
	}
	want := make([]string, 0, len(declaration.WorldActorBindings))
	for _, binding := range declaration.WorldActorBindings {
		want = append(want, binding.WorldActorID)
	}
	sort.Strings(want)
	for index := range want {
		if scope.ActorIDs[index] != want[index] {
			return false
		}
	}
	return true
}

func runtimeLivingMeetingPersistSeatedAcknowledgement(r *http.Request, cfg *config.Config, deps *Dependencies,
	executor *runtimeTaskMeetingOccurrenceExecutor, owner taskMeetingOccurrenceRegistrationOwner,
	pin eventstore.TaskMeetingOccurrenceRegistrationReceipt, declaration taskmeeting.TaskMeetingDeclaration, meeting taskmeeting.Meeting,
	acknowledgement taskmeeting.LivingSeatedAcknowledgement) error {
	registration, _, err := readRuntimeTaskMeetingRegistrationByPin(r.Context(), cfg, deps, owner, pin)
	if err != nil {
		return err
	}
	configSnapshot := runtimeTaskMeetingConfigSnapshot(registration, declaration, cfg, executor.actors, executor.coders...)
	manualSchedule, found, err := findRuntimeLivingMeetingManualSchedule(r.Context(), deps.schedulerStore, meeting.Key.RequestID)
	if err != nil || !found || manualSchedule.TaskMeetingManual == nil {
		return taskmeeting.ErrConflict
	}
	configSnapshot, _, err = applyRuntimeTaskMeetingManualSchedule(configSnapshot, declaration, manualSchedule)
	if err != nil {
		return err
	}
	scope, err := tool.NewToolExecutionScope("portal-living-meeting-seated-confirmation", tool.ActorKindAgent,
		configSnapshot.CoordinatorActorID, declaration.OwnerUserID, []string{tool.DataScopeUser}, tool.AuthenticationSourceAgentOrchestrator)
	if err != nil {
		return err
	}
	ctx := tool.WithToolExecutionScope(r.Context(), scope)
	snapshot := runtimeTaskMeetingOccurrenceSnapshot{Key: meeting.Key, Pin: pin, Registration: registration, Declaration: declaration, Config: configSnapshot}
	access, err := (runtimeTaskMeetingAuthority{snapshot: snapshot}).AuthorizeOccurrence(ctx, meeting.Key, configSnapshot)
	if err != nil {
		return err
	}
	store, ok := deps.workstreamStore.(interface {
		LoadOrCreateMeetingOccurrence(context.Context, taskmeeting.StoreAccess, taskmeeting.OccurrenceKey, taskmeeting.Meeting) (taskmeeting.OccurrenceRecord, error)
		SaveMeetingOccurrence(context.Context, taskmeeting.StoreAccess, taskmeeting.OccurrenceKey, taskmeeting.Guard, string, taskmeeting.Meeting) (taskmeeting.OccurrenceRecord, error)
	})
	if !ok || store == nil {
		return errors.New("meeting occurrence writer unavailable")
	}
	initial, err := taskmeeting.NewOccurrence(configSnapshot, meeting.Key)
	if err != nil {
		return err
	}
	current, err := store.LoadOrCreateMeetingOccurrence(ctx, access, meeting.Key, initial)
	if err != nil {
		return err
	}
	if current.Meeting.Guard() != meeting.Guard() {
		return taskmeeting.ErrConflict
	}
	updated, err := current.Meeting.ConfirmLivingSeated(current.Meeting.Guard(), acknowledgement)
	if err != nil {
		return err
	}
	_, err = store.SaveMeetingOccurrence(ctx, access, meeting.Key, current.Meeting.Guard(), current.PayloadHash, updated)
	return err
}

func writeRuntimeLivingMeetingSeatedAccepted(w http.ResponseWriter, occurrenceID string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(runtimeLivingMeetingSeatedResponse{OccurrenceID: occurrenceID, Acknowledged: true})
}
