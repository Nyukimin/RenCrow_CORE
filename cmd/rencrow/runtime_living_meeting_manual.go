package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/scheduler"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
	"github.com/Nyukimin/RenCrow_CORE/modules/core"
	"github.com/google/uuid"
)

const runtimeLivingMeetingManualScheduleBatchLimit = 128
const runtimeLivingMeetingManualIdentityScanLimit = 1000

var runtimeLivingMeetingManualAdmissionMu sync.Mutex

type runtimeLivingMeetingManualRequest struct {
	Action                    string            `json:"action,omitempty"`
	RequestID                 string            `json:"request_id"`
	OccurrenceID              string            `json:"occurrence_id,omitempty"`
	OccurrenceKey             string            `json:"occurrence_key,omitempty"`
	Seats                     map[string]string `json:"seats,omitempty"`
	ActorID                   string            `json:"actor_id,omitempty"`
	ExpectedRequestID         string            `json:"expected_request_id,omitempty"`
	ExpectedRunID             string            `json:"expected_run_id,omitempty"`
	ExpectedOriginalSHA256    string            `json:"expected_original_sha256,omitempty"`
	ExpectedMinutesArtifactID string            `json:"expected_minutes_artifact_id,omitempty"`
	Topic                     string            `json:"topic,omitempty"`
	RosterID                  string            `json:"roster_id,omitempty"`
	BookTitle                 string            `json:"book_title,omitempty"`
	BoardThreadID             string            `json:"board_thread_id,omitempty"`
	BoardChannelID            string            `json:"board_channel_id,omitempty"`
	FacilitatorID             string            `json:"facilitator_id,omitempty"`
}

func runtimeLivingMeetingManualScheduleIDs(ctx context.Context, store interface {
	ListSchedules(context.Context, int) ([]scheduler.Schedule, error)
}, ownerScheduleID core.ScheduleID, now time.Time) ([]core.ScheduleID, error) {
	if ctx == nil || store == nil {
		return nil, errors.New("manual meeting scheduler reader unavailable")
	}
	if ownerScheduleID == "" || ownerScheduleID.Validate() != nil || now.IsZero() {
		return nil, errors.New("manual meeting owner occurrence is unavailable")
	}
	var schedules []scheduler.Schedule
	if filtered, ok := store.(taskMeetingFilteredScheduleReader); ok {
		var err error
		schedules, _, err = filtered.ListSchedulesFiltered(ctx, runtimeLivingMeetingManualScheduleBatchLimit, func(candidate scheduler.Schedule) bool {
			return candidate.Enabled && candidate.NextRunAt.After(time.Time{}) && !candidate.NextRunAt.After(now) &&
				strings.TrimSpace(candidate.Target) == taskMeetingScheduledTarget && candidate.TaskMeetingManual != nil &&
				candidate.TaskMeetingManual.OwnerScheduleID == ownerScheduleID && candidate.TaskMeetingManual.Validate(candidate) == nil
		})
		if err != nil {
			return nil, err
		}
	} else {
		var err error
		schedules, err = store.ListSchedules(ctx, runtimeLivingMeetingManualScheduleBatchLimit)
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(schedules, func(i, j int) bool {
		if schedules[i].NextRunAt.Equal(schedules[j].NextRunAt) {
			return schedules[i].ScheduleID < schedules[j].ScheduleID
		}
		return schedules[i].NextRunAt.Before(schedules[j].NextRunAt)
	})
	ids := make([]core.ScheduleID, 0, len(schedules))
	for _, candidate := range schedules {
		if !candidate.Enabled || candidate.NextRunAt.IsZero() || candidate.NextRunAt.After(now) || candidate.TaskMeetingManual == nil ||
			candidate.TaskMeetingManual.OwnerScheduleID != ownerScheduleID || strings.TrimSpace(candidate.Target) != taskMeetingScheduledTarget {
			continue
		}
		if err := candidate.TaskMeetingManual.Validate(candidate); err != nil {
			return nil, errors.New("persisted manual meeting schedule is invalid")
		}
		ids = append(ids, candidate.ScheduleID)
	}
	return ids, nil
}

type runtimeLivingMeetingManualResponse struct {
	RequestID      string `json:"request_id"`
	Topic          string `json:"topic"`
	Proposer       string `json:"proposer"`
	RosterID       string `json:"roster_id,omitempty"`
	BookTitle      string `json:"book_title,omitempty"`
	BoardThreadID  string `json:"board_thread_id,omitempty"`
	BoardChannelID string `json:"board_channel_id,omitempty"`
	FacilitatorID  string `json:"facilitator_id,omitempty"`
}

func runtimeLivingMeetingManualAdmissionHandler(cfg *config.Config, deps *Dependencies) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r == nil || r.Body == nil {
			http.Error(w, "invalid meeting request", http.StatusBadRequest)
			return
		}
		if cfg == nil || !cfg.Heartbeat.Enabled || !cfg.Heartbeat.Routine.DailyReportMeetings.Enabled || deps == nil || deps.taskMeetingOccurrenceExecutor == nil || deps.schedulerStore == nil {
			http.Error(w, "meeting admission unavailable", http.StatusServiceUnavailable)
			return
		}
		executor, ok := deps.taskMeetingOccurrenceExecutor.(*runtimeTaskMeetingOccurrenceExecutor)
		if !ok || executor == nil || !deps.taskMeetingBindingsReady || deps.taskMeetingScheduleID == "" || deps.taskMeetingScheduleID.Validate() != nil {
			http.Error(w, "meeting admission unavailable", http.StatusServiceUnavailable)
			return
		}
		request, err := decodeRuntimeLivingMeetingManualRequest(w, r)
		if err != nil {
			http.Error(w, "invalid meeting request", http.StatusBadRequest)
			return
		}
		if request.Action == runtimeLivingMeetingCorrectHistoricalDailyRunAction {
			runtimeLivingMeetingCorrectHistoricalDailyRun(w, r, cfg, deps, executor, request)
			return
		}
		if request.ExpectedRunID != "" || request.ExpectedOriginalSHA256 != "" || request.ExpectedMinutesArtifactID != "" {
			http.Error(w, "invalid meeting request", http.StatusBadRequest)
			return
		}
		if request.Action == runtimeLivingMeetingRetryUnknownReportAction {
			runtimeLivingMeetingRetryUnknownReport(w, r, cfg, deps, executor, request)
			return
		}
		if request.Action == runtimeLivingMeetingConfirmLivingSeatedAction {
			runtimeLivingMeetingConfirmLivingSeated(w, r, cfg, deps, executor, request)
			return
		}
		if request.Action != "" || request.OccurrenceID != "" || len(request.Seats) != 0 || request.OccurrenceKey != "" || request.ActorID != "" || request.ExpectedRequestID != "" {
			http.Error(w, "invalid meeting request", http.StatusBadRequest)
			return
		}
		request, valid := normalizeRuntimeLivingMeetingManualRequest(request)
		if !valid {
			http.Error(w, "invalid meeting request", http.StatusBadRequest)
			return
		}

		runtimeLivingMeetingManualAdmissionMu.Lock()
		defer runtimeLivingMeetingManualAdmissionMu.Unlock()
		existing, found, err := findRuntimeLivingMeetingManualSchedule(r.Context(), deps.schedulerStore, request.RequestID)
		if err != nil {
			http.Error(w, "meeting admission unavailable", http.StatusServiceUnavailable)
			return
		}
		if found {
			if existing.TaskMeetingManual.OwnerScheduleID != deps.taskMeetingScheduleID || !runtimeLivingMeetingManualMatchesRequest(existing.TaskMeetingManual, request) {
				http.Error(w, "request_id conflicts with an existing meeting request", http.StatusConflict)
				return
			}
			writeRuntimeLivingMeetingManualAccepted(w, request)
			return
		}
		if !runtimeLivingMeetingManualOwnerReady(cfg, deps, executor) {
			http.Error(w, "meeting admission unavailable", http.StatusServiceUnavailable)
			return
		}
		if !runtimeLivingMeetingManualOwnerScheduleActive(r.Context(), deps.schedulerStore, deps.taskMeetingScheduleID) {
			http.Error(w, "meeting admission unavailable", http.StatusServiceUnavailable)
			return
		}
		now := time.Now().UTC()
		if executor.clock != nil {
			now = executor.clock().UTC()
		}
		location, err := time.LoadLocation(cfg.Heartbeat.Routine.DailyReportMeetings.Timezone)
		if err != nil {
			http.Error(w, "meeting admission unavailable", http.StatusServiceUnavailable)
			return
		}
		dueAt := now.In(location).Truncate(time.Minute).UTC()
		timing := core.TaskTiming{
			Timezone:         cfg.Heartbeat.Routine.DailyReportMeetings.Timezone,
			ScheduledStartAt: &dueAt,
			AllowedWindows:   []core.TaskTimeWindow{},
			Recurrence:       &core.TaskRecurrence{Frequency: core.TaskRecurrenceNone, Times: []string{}, Weekdays: []time.Weekday{}},
		}
		schedule := scheduler.Schedule{
			ScheduleID: core.NewScheduleID(), Name: "Manual living meeting", Schedule: "",
			Target: taskMeetingScheduledTarget, Enabled: true, CreatedAt: now, UpdatedAt: now,
			NextRunAt: dueAt, Timing: &timing,
			TaskMeetingManual: &scheduler.ManualTaskMeetingSchedule{OwnerScheduleID: deps.taskMeetingScheduleID, RequestID: request.RequestID,
				Topic: request.Topic, RosterID: request.RosterID, BookTitle: request.BookTitle, BoardThreadID: request.BoardThreadID,
				BoardChannelID: request.BoardChannelID, FacilitatorID: request.FacilitatorID},
		}
		if err := deps.schedulerStore.SaveSchedule(r.Context(), schedule); err != nil {
			existing, found, lookupErr := findRuntimeLivingMeetingManualSchedule(r.Context(), deps.schedulerStore, request.RequestID)
			if lookupErr == nil && found && existing.TaskMeetingManual.OwnerScheduleID == deps.taskMeetingScheduleID && runtimeLivingMeetingManualMatchesRequest(existing.TaskMeetingManual, request) {
				writeRuntimeLivingMeetingManualAccepted(w, request)
				return
			}
			http.Error(w, "meeting admission unavailable", http.StatusServiceUnavailable)
			return
		}
		writeRuntimeLivingMeetingManualAccepted(w, request)
	}
}

func normalizeRuntimeLivingMeetingManualRequest(request runtimeLivingMeetingManualRequest) (runtimeLivingMeetingManualRequest, bool) {
	request.Topic = strings.TrimSpace(request.Topic)
	request.BookTitle = strings.TrimSpace(request.BookTitle)
	if request.BookTitle != "" {
		if request.RosterID == "" {
			request.RosterID = scheduler.ManualTaskMeetingBookClubRosterID
		}
		if request.Topic != "" && request.Topic != request.BookTitle {
			return request, false
		}
		request.Topic = request.BookTitle
	}
	return request, validRuntimeLivingMeetingManualRequest(request)
}

func runtimeLivingMeetingManualOwnerScheduleActive(ctx context.Context, store interface {
	ListSchedules(context.Context, int) ([]scheduler.Schedule, error)
}, ownerScheduleID core.ScheduleID) bool {
	if ctx == nil || store == nil || ownerScheduleID == "" || ownerScheduleID.Validate() != nil {
		return false
	}
	if exact, ok := store.(taskMeetingExactScheduleReader); ok {
		schedule, found, err := exact.FindScheduleByID(ctx, string(ownerScheduleID))
		return err == nil && found && schedule.ScheduleID == ownerScheduleID && schedule.Enabled &&
			schedule.Target == taskMeetingScheduledTarget && schedule.TaskMeetingManual == nil
	}
	schedules, err := store.ListSchedules(ctx, runtimeLivingMeetingManualIdentityScanLimit)
	if err != nil || len(schedules) >= runtimeLivingMeetingManualIdentityScanLimit {
		return false
	}
	for _, schedule := range schedules {
		if schedule.ScheduleID == ownerScheduleID {
			return schedule.Enabled && schedule.Target == taskMeetingScheduledTarget && schedule.TaskMeetingManual == nil
		}
	}
	return false
}

func decodeRuntimeLivingMeetingManualRequest(w http.ResponseWriter, r *http.Request) (runtimeLivingMeetingManualRequest, error) {
	if r == nil || r.Body == nil {
		return runtimeLivingMeetingManualRequest{}, errors.New("meeting request body is required")
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8*1024)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request runtimeLivingMeetingManualRequest
	if err := decoder.Decode(&request); err != nil {
		return runtimeLivingMeetingManualRequest{}, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return runtimeLivingMeetingManualRequest{}, errors.New("meeting request must contain one JSON value")
	}
	return request, nil
}

func validRuntimeLivingMeetingManualRequest(request runtimeLivingMeetingManualRequest) bool {
	parsed, err := uuid.Parse(request.RequestID)
	if err != nil || parsed.String() != request.RequestID || parsed.Version() != 4 || parsed.Variant() != uuid.RFC4122 || !taskmeeting.ValidTopic(request.Topic) {
		return false
	}
	if request.RosterID == "" && request.BookTitle == "" && request.BoardThreadID == "" && request.BoardChannelID == "" && request.FacilitatorID == "" {
		return true
	}
	return request.RosterID == scheduler.ManualTaskMeetingBookClubRosterID && request.BookTitle == request.Topic &&
		scheduler.ValidManualTaskMeetingBookClubActorID(request.FacilitatorID) && validRuntimeLivingMeetingBoardID(request.BoardThreadID) && validRuntimeLivingMeetingBoardID(request.BoardChannelID)
}

func validRuntimeLivingMeetingBoardID(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for index, char := range value {
		if char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || index > 0 && (char == '_' || char == '-') {
			continue
		}
		return false
	}
	return true
}

func runtimeLivingMeetingManualMatchesRequest(manual *scheduler.ManualTaskMeetingSchedule, request runtimeLivingMeetingManualRequest) bool {
	return manual != nil && manual.RequestID == request.RequestID && manual.Topic == request.Topic && manual.RosterID == request.RosterID &&
		manual.BookTitle == request.BookTitle && manual.BoardThreadID == request.BoardThreadID && manual.BoardChannelID == request.BoardChannelID &&
		manual.FacilitatorID == request.FacilitatorID
}

func runtimeLivingMeetingManualOwnerReady(cfg *config.Config, deps *Dependencies, executor *runtimeTaskMeetingOccurrenceExecutor) bool {
	if cfg == nil || deps == nil || executor == nil || !cfg.LocalAgentOps.Enabled || cfg.LocalAgentOps.UserID == "" ||
		cfg.LocalAgentOps.UserID != cfg.Heartbeat.Routine.DailyReportMeetings.OwnerUserID || deps.taskCenterUserID != cfg.LocalAgentOps.UserID || len(deps.taskCenterUserToken) == 0 {
		return false
	}
	return taskMeetingRuntimeBindingsReady(cfg, executor.actors, executor.coders...)
}

func findRuntimeLivingMeetingManualSchedule(ctx context.Context, store interface {
	ListSchedules(context.Context, int) ([]scheduler.Schedule, error)
}, requestID string) (scheduler.Schedule, bool, error) {
	if ctx == nil || store == nil || requestID == "" {
		return scheduler.Schedule{}, false, errors.New("manual meeting schedule read unavailable")
	}
	if filtered, ok := store.(taskMeetingFilteredScheduleReader); ok {
		schedules, _, err := filtered.ListSchedulesFiltered(ctx, 2, func(candidate scheduler.Schedule) bool {
			return candidate.TaskMeetingManual != nil && candidate.TaskMeetingManual.RequestID == requestID
		})
		if err != nil {
			return scheduler.Schedule{}, false, err
		}
		if len(schedules) > 1 {
			return scheduler.Schedule{}, false, errors.New("duplicate manual meeting request identity")
		}
		if len(schedules) == 1 {
			return schedules[0], true, nil
		}
		return scheduler.Schedule{}, false, nil
	}
	schedules, err := store.ListSchedules(ctx, runtimeLivingMeetingManualIdentityScanLimit)
	if err != nil {
		return scheduler.Schedule{}, false, err
	}
	if len(schedules) >= runtimeLivingMeetingManualIdentityScanLimit {
		return scheduler.Schedule{}, false, errors.New("manual meeting identity scan reached its bound")
	}
	var match *scheduler.Schedule
	for index := range schedules {
		candidate := &schedules[index]
		if candidate.TaskMeetingManual == nil || candidate.TaskMeetingManual.RequestID != requestID {
			continue
		}
		if match != nil {
			return scheduler.Schedule{}, false, errors.New("duplicate manual meeting request identity")
		}
		copy := *candidate
		match = &copy
	}
	if match == nil {
		return scheduler.Schedule{}, false, nil
	}
	return *match, true, nil
}

func writeRuntimeLivingMeetingManualAccepted(w http.ResponseWriter, request runtimeLivingMeetingManualRequest) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusAccepted)
	proposer := taskmeeting.TopicProposer
	if request.FacilitatorID != "" {
		proposer = request.FacilitatorID
	}
	_ = json.NewEncoder(w).Encode(runtimeLivingMeetingManualResponse{RequestID: request.RequestID, Topic: request.Topic, Proposer: proposer,
		RosterID: request.RosterID, BookTitle: request.BookTitle, BoardThreadID: request.BoardThreadID,
		BoardChannelID: request.BoardChannelID, FacilitatorID: request.FacilitatorID})
}
