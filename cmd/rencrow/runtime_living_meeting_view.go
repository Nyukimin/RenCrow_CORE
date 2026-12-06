package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/eventstore"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/security"
)

const runtimeLivingMeetingViewPath = "/viewer/living/meeting"

type runtimeLivingMeetingResponse struct {
	LatestOccurrence *runtimeLivingMeetingOccurrenceDTO   `json:"latest_occurrence"`
	Participants     []runtimeLivingMeetingParticipantDTO `json:"participants"`
}

type runtimeLivingMeetingOccurrenceDTO struct {
	Topic                    string                            `json:"topic,omitempty"`
	BookTitle                string                            `json:"book_title,omitempty"`
	Proposer                 string                            `json:"proposer,omitempty"`
	OccurrenceID             string                            `json:"occurrence_id"`
	Status                   string                            `json:"status"`
	FacilitatorID            string                            `json:"facilitator_id"`
	ParticipantIDs           []string                          `json:"participant_ids"`
	ScheduledAt              time.Time                         `json:"scheduled_at"`
	WorldSeatAssignments     []taskmeeting.WorldSeatAssignment `json:"world_seat_assignments,omitempty"`
	LivingSeatedAcknowledged *bool                             `json:"living_seated_acknowledged,omitempty"`
}

type runtimeLivingMeetingParticipantDTO struct {
	ParticipantID string                        `json:"participant_id"`
	Slots         []runtimeLivingMeetingSlotDTO `json:"slots"`
}

type runtimeLivingMeetingSlotDTO struct {
	SlotID               string     `json:"slot_id"`
	ScheduledAt          time.Time  `json:"scheduled_at"`
	OccurrenceID         *string    `json:"occurrence_id"`
	MeetingStatus        *string    `json:"meeting_status"`
	AttendanceStatus     string     `json:"attendance_status"`
	AttendanceObservedAt *time.Time `json:"attendance_observed_at"`
}

func registerRuntimeLivingMeetingViewRoute(mux *http.ServeMux, cfg *config.Config, deps *Dependencies) {
	if mux != nil {
		mux.HandleFunc(runtimeLivingMeetingViewPath, runtimeLivingMeetingViewHandler(cfg, deps))
	}
}

func runtimeLivingMeetingViewHandler(cfg *config.Config, deps *Dependencies) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r == nil {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path != runtimeLivingMeetingViewPath || r.URL.EscapedPath() != runtimeLivingMeetingViewPath {
			http.NotFound(w, r)
			return
		}
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			http.Error(w, "query parameters are not supported", http.StatusBadRequest)
			return
		}
		if r.Header.Get("X-RenCrow-Client") != "RenCrow_PORTAL" || r.Header.Get(interactionProfileHeader) != "portal-living" || !security.IsDirectLoopbackRequest(r) {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost {
			runtimeLivingMeetingManualAdmissionHandler(cfg, deps).ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET, POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if cfg == nil || !cfg.Heartbeat.Routine.DailyReportMeetings.Enabled || deps == nil || deps.taskMeetingOccurrenceExecutor == nil {
			http.Error(w, "meeting view unavailable", http.StatusServiceUnavailable)
			return
		}
		executor, ok := deps.taskMeetingOccurrenceExecutor.(*runtimeTaskMeetingOccurrenceExecutor)
		if !ok || executor == nil {
			http.Error(w, "meeting view unavailable", http.StatusServiceUnavailable)
			return
		}
		response, err := runtimeLivingMeetingProject(r.Context(), executor, time.Now())
		if err != nil {
			http.Error(w, "meeting view unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(response)
	}
}

func runtimeLivingMeetingProject(ctx context.Context, executor *runtimeTaskMeetingOccurrenceExecutor, now time.Time) (runtimeLivingMeetingResponse, error) {
	if ctx == nil || executor == nil || executor.cfg == nil || executor.deps == nil || now.IsZero() {
		return runtimeLivingMeetingResponse{}, errors.New("meeting view scope unavailable")
	}
	meetingCfg := executor.cfg.Heartbeat.Routine.DailyReportMeetings
	if !meetingCfg.Enabled || len(meetingCfg.Actors) != 8 || len(meetingCfg.Times) != 3 || executor.deps.taskMeetingScheduleID == "" {
		return runtimeLivingMeetingResponse{}, errors.New("meeting view configuration incomplete")
	}
	owner, ok := executor.deps.canonicalEventStore.(taskMeetingOccurrenceRegistrationOwner)
	if !ok || owner == nil {
		return runtimeLivingMeetingResponse{}, errors.New("meeting registration owner unavailable")
	}
	location, err := time.LoadLocation(meetingCfg.Timezone)
	if err != nil {
		return runtimeLivingMeetingResponse{}, err
	}
	localNow := now.In(location)
	date := localNow.Format("2006-01-02")
	response := runtimeLivingMeetingResponse{Participants: make([]runtimeLivingMeetingParticipantDTO, 0, len(meetingCfg.Actors))}
	meetings := make(map[string]taskmeeting.Meeting, len(meetingCfg.Times))
	ownerID := executor.cfg.LocalAgentOps.UserID
	scope, err := tool.NewToolExecutionScope("portal-living-meeting-view", tool.ActorKindAgent, meetingCfg.CoordinatorActorID, ownerID, []string{tool.DataScopeUser}, tool.AuthenticationSourceAgentOrchestrator)
	if err != nil {
		return runtimeLivingMeetingResponse{}, err
	}
	ctx = tool.WithToolExecutionScope(ctx, scope)
	occurrenceState := readTaskMeetingOccurrenceSummaries(ctx, executor.deps, scope, ownerID, executor.deps.taskMeetingScheduleID, taskMeetingDailyRegisteredActors(meetingCfg), true)
	if occurrenceState.err != nil {
		return runtimeLivingMeetingResponse{}, occurrenceState.err
	}
	if len(occurrenceState.occurrences) > 0 {
		latest := occurrenceState.occurrences[0]
		meeting, declaration, err := runtimeLivingMeetingReadOccurrence(ctx, executor, owner, latest.Key)
		if err != nil {
			return runtimeLivingMeetingResponse{}, err
		}
		facilitatorID := declaration.CoordinatorActorID
		proposer := taskmeeting.TopicProposer
		bookTitle := ""
		if meeting.BookDiscussion != nil {
			facilitatorID = meeting.BookDiscussion.FacilitatorID
			proposer = meeting.BookDiscussion.FacilitatorID
			bookTitle = meeting.BookDiscussion.BookTitle
		}
		response.LatestOccurrence = &runtimeLivingMeetingOccurrenceDTO{BookTitle: bookTitle, OccurrenceID: latest.Key.String(), Status: meeting.Status,
			FacilitatorID: facilitatorID, ParticipantIDs: append([]string(nil), meeting.Participants...), ScheduledAt: meeting.ScheduledAt}
		if meeting.BookDiscussion != nil {
			response.LatestOccurrence.WorldSeatAssignments = append([]taskmeeting.WorldSeatAssignment(nil), meeting.WorldSeatAssignments...)
			acknowledged := meeting.LivingSeatedAcknowledgement != nil
			response.LatestOccurrence.LivingSeatedAcknowledged = &acknowledged
		}
		if meeting.Topic != "" {
			response.LatestOccurrence.Topic = meeting.Topic
			response.LatestOccurrence.Proposer = proposer
		}
	}
	for _, slot := range meetingCfg.Times {
		key := taskmeeting.OccurrenceKey{ScheduleID: executor.deps.taskMeetingScheduleID, LocalDate: date, Slot: slot, Timezone: meetingCfg.Timezone}
		if err := key.Validate(); err != nil {
			return runtimeLivingMeetingResponse{}, err
		}
		meeting, _, found, err := runtimeLivingMeetingTryReadOccurrence(ctx, executor, owner, key)
		if err != nil {
			return runtimeLivingMeetingResponse{}, err
		}
		if found {
			meetings[slot] = meeting
		}
	}
	for _, actor := range meetingCfg.Actors {
		participant := runtimeLivingMeetingParticipantDTO{ParticipantID: actor.CoreActorID, Slots: make([]runtimeLivingMeetingSlotDTO, 0, len(meetingCfg.Times))}
		for _, slot := range meetingCfg.Times {
			clock, _ := time.Parse("15:04", slot)
			scheduledAt := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), clock.Hour(), clock.Minute(), 0, 0, location)
			projection := runtimeLivingMeetingSlotDTO{SlotID: slot, ScheduledAt: scheduledAt, AttendanceStatus: "unknown"}
			if meeting, found := meetings[slot]; found {
				id := meeting.Key.String()
				status := meeting.Status
				projection.OccurrenceID = &id
				projection.MeetingStatus = &status
				if meeting.ScopeEvidence != nil {
					for _, attendance := range append(append([]taskmeeting.Attendance(nil), meeting.AttendanceHistory...), meeting.Attendance...) {
						if attendance.Evidence.ScopeEvidenceID != meeting.ScopeEvidence.EvidenceID || attendance.Evidence.ActorID != actor.CoreActorID {
							continue
						}
						if attendance.Evidence.Present {
							projection.AttendanceStatus = "present"
						} else {
							projection.AttendanceStatus = "absent"
						}
						observed := attendance.Evidence.ObservedAt
						projection.AttendanceObservedAt = &observed
					}
				}
			}
			participant.Slots = append(participant.Slots, projection)
		}
		response.Participants = append(response.Participants, participant)
	}
	return response, nil
}

func runtimeLivingMeetingTryReadOccurrence(ctx context.Context, executor *runtimeTaskMeetingOccurrenceExecutor, owner taskMeetingOccurrenceRegistrationOwner, key taskmeeting.OccurrenceKey) (taskmeeting.Meeting, taskmeeting.TaskMeetingDeclaration, bool, error) {
	pin, found, err := findRuntimeTaskMeetingOccurrencePin(ctx, executor.cfg, executor.deps, owner, key)
	if err != nil && !errors.Is(err, task.ErrTaskMeetingNotFound) {
		return taskmeeting.Meeting{}, taskmeeting.TaskMeetingDeclaration{}, false, err
	}
	if !found {
		return taskmeeting.Meeting{}, taskmeeting.TaskMeetingDeclaration{}, false, nil
	}
	meeting, declaration, err := runtimeLivingMeetingReadOccurrenceFromPin(ctx, executor, owner, key, pin)
	return meeting, declaration, err == nil, err
}

func runtimeLivingMeetingReadOccurrence(ctx context.Context, executor *runtimeTaskMeetingOccurrenceExecutor, owner taskMeetingOccurrenceRegistrationOwner, key taskmeeting.OccurrenceKey) (taskmeeting.Meeting, taskmeeting.TaskMeetingDeclaration, error) {
	meeting, declaration, found, err := runtimeLivingMeetingTryReadOccurrence(ctx, executor, owner, key)
	if err != nil {
		return taskmeeting.Meeting{}, taskmeeting.TaskMeetingDeclaration{}, err
	}
	if !found {
		return taskmeeting.Meeting{}, taskmeeting.TaskMeetingDeclaration{}, task.ErrTaskMeetingNotFound
	}
	return meeting, declaration, nil
}

func runtimeLivingMeetingReadOccurrenceFromPin(ctx context.Context, executor *runtimeTaskMeetingOccurrenceExecutor, owner taskMeetingOccurrenceRegistrationOwner, key taskmeeting.OccurrenceKey, pin eventstore.TaskMeetingOccurrenceRegistrationReceipt) (taskmeeting.Meeting, taskmeeting.TaskMeetingDeclaration, error) {
	registration, declaration, err := readRuntimeTaskMeetingRegistrationByPin(ctx, executor.cfg, executor.deps, owner, pin)
	if err != nil {
		return taskmeeting.Meeting{}, taskmeeting.TaskMeetingDeclaration{}, err
	}
	cfgSnapshot := runtimeTaskMeetingConfigSnapshot(registration, declaration, executor.cfg, executor.actors, executor.coders...)
	if key.RequestID != "" {
		manualSchedule, found, err := findRuntimeLivingMeetingManualSchedule(ctx, executor.deps.schedulerStore, key.RequestID)
		if err != nil {
			return taskmeeting.Meeting{}, taskmeeting.TaskMeetingDeclaration{}, err
		}
		if !found || manualSchedule.Target != taskMeetingScheduledTarget || manualSchedule.TaskMeetingManual == nil ||
			manualSchedule.TaskMeetingManual.OwnerScheduleID != key.ScheduleID || manualSchedule.TaskMeetingManual.RequestID != key.RequestID {
			return taskmeeting.Meeting{}, taskmeeting.TaskMeetingDeclaration{}, task.ErrTaskMeetingNotFound
		}
		cfgSnapshot, _, err = applyRuntimeTaskMeetingManualSchedule(cfgSnapshot, declaration, manualSchedule)
		if err != nil {
			return taskmeeting.Meeting{}, taskmeeting.TaskMeetingDeclaration{}, err
		}
	}
	occurrenceScope, err := tool.NewToolExecutionScope("portal-living-meeting-view", tool.ActorKindAgent, cfgSnapshot.CoordinatorActorID,
		declaration.OwnerUserID, []string{tool.DataScopeUser}, tool.AuthenticationSourceAgentOrchestrator)
	if err != nil {
		return taskmeeting.Meeting{}, taskmeeting.TaskMeetingDeclaration{}, err
	}
	occurrenceCtx := tool.WithToolExecutionScope(ctx, occurrenceScope)
	access, err := (runtimeTaskMeetingAuthority{snapshot: runtimeTaskMeetingOccurrenceSnapshot{Key: key, Pin: pin, Registration: registration, Declaration: declaration, Config: cfgSnapshot}}).AuthorizeOccurrence(occurrenceCtx, key, cfgSnapshot)
	if err != nil {
		return taskmeeting.Meeting{}, taskmeeting.TaskMeetingDeclaration{}, fmt.Errorf("authorize persisted meeting projection: %w", err)
	}
	store, ok := executor.deps.workstreamStore.(interface {
		FindMeetingOccurrence(context.Context, taskmeeting.StoreAccess, taskmeeting.OccurrenceKey) (taskmeeting.Meeting, bool, error)
	})
	if !ok || store == nil {
		return taskmeeting.Meeting{}, taskmeeting.TaskMeetingDeclaration{}, errors.New("meeting occurrence reader unavailable")
	}
	meeting, found, err := store.FindMeetingOccurrence(occurrenceCtx, access, key)
	if err != nil {
		return taskmeeting.Meeting{}, taskmeeting.TaskMeetingDeclaration{}, fmt.Errorf("read persisted meeting projection: %w", err)
	}
	if !found {
		return taskmeeting.Meeting{}, taskmeeting.TaskMeetingDeclaration{}, task.ErrTaskMeetingNotFound
	}
	return meeting, declaration, nil
}
