package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
	ds "github.com/Nyukimin/RenCrow_CORE/internal/domain/scheduler"
	dm "github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
	ps "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/scheduler"
	ws "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/workstream"
	core "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

const runtimeLivingMeetingCorrectHistoricalDailyRunAction = "correct_historical_daily_run"

func validHistoricalDailyCorrectionRequest(req runtimeLivingMeetingManualRequest) bool {
	h, e := hex.DecodeString(req.ExpectedOriginalSHA256)
	k, ke := dm.ParseOccurrenceKey(req.OccurrenceKey)
	return req.Action == runtimeLivingMeetingCorrectHistoricalDailyRunAction && ke == nil && k.RequestID == "" && k.Timezone == dm.TimezoneJST &&
		core.RunID(req.ExpectedRunID).Validate() == nil && core.ArtifactID(req.ExpectedMinutesArtifactID).Validate() == nil && e == nil && len(h) == 32 && req.ExpectedOriginalSHA256 == strings.ToLower(req.ExpectedOriginalSHA256) &&
		req.RequestID == "" && req.OccurrenceID == "" && len(req.Seats) == 0 && req.ActorID == "" && req.ExpectedRequestID == "" && req.Topic == "" && req.RosterID == "" && req.BookTitle == "" && req.BoardThreadID == "" && req.BoardChannelID == "" && req.FacilitatorID == ""
}

// The server derives the correction from the exact owner-pinned regular
// occurrence and the already-verified canonical terminal minutes reference.
// No arbitrary status, target, schedule creation, or report regeneration is
// allowed by this action.
func historicalDailyCorrectionProof(req runtimeLivingMeetingManualRequest, ownerID string, schedule ds.Schedule, meeting dm.Meeting, declaration dm.TaskMeetingDeclaration, minutes ws.TaskMeetingMinutesReference, now time.Time) (ds.HistoricalRunCorrection, error) {
	k, e := dm.ParseOccurrenceKey(req.OccurrenceKey)
	if !validHistoricalDailyCorrectionRequest(req) || e != nil || ownerID == "" || declaration.OwnerUserID != ownerID || schedule.ScheduleID != k.ScheduleID ||
		schedule.Target != taskMeetingScheduledTarget || schedule.TaskMeetingManual != nil || meeting.Key != k || meeting.Status != dm.StatusPartial ||
		meeting.PartialEvidence == nil || meeting.PartialMinutes == nil || meeting.PartialEvidence.ReasonCode != "deadline_elapsed" || meeting.DeadlineAt.IsZero() ||
		meeting.PartialEvidence.ObservedAt.Before(meeting.DeadlineAt) || now.Before(meeting.PartialEvidence.ObservedAt) || len(meeting.Participants) != 8 ||
		minutes.OwnerUserID != ownerID || minutes.OccurrenceKey != k.String() || string(minutes.ArtifactID) != req.ExpectedMinutesArtifactID {
		return ds.HistoricalRunCorrection{}, ps.ErrHistoricalCorrectionConflict
	}
	receipt := meeting.PartialMinutes.Reference
	if receipt.Key != k || receipt.OwnerUserID != ownerID || receipt.ArtifactID != minutes.ArtifactID || receipt.TranscriptSHA256 != minutes.TranscriptSHA256 ||
		receipt.RegistrationEvidenceID != minutes.RegistrationEvidenceID || receipt.Guard != minutes.Guard || receipt.ConfigSHA256 != minutes.ConfigSHA256 ||
		receipt.WorkstreamID != minutes.WorkstreamID || receipt.AudienceSHA256 != minutes.AudienceSHA256 {
		return ds.HistoricalRunCorrection{}, ps.ErrHistoricalCorrectionConflict
	}
	// Derive the scheduler identity with the frozen occurrence timing, not from
	// user-supplied strings or today's potentially changed recurrence.
	schedule.Timing = &meeting.Timing
	schedKey, e := ds.OccurrenceKey(schedule, meeting.ScheduledAt, k.Timezone)
	if e != nil || schedKey == "" {
		return ds.HistoricalRunCorrection{}, ps.ErrHistoricalCorrectionConflict
	}
	return ds.HistoricalRunCorrection{RunID: core.RunID(req.ExpectedRunID), ScheduleID: schedule.ScheduleID, OccurrenceKey: schedKey,
		OriginalSHA256: req.ExpectedOriginalSHA256, OriginalStatus: "completed", EffectiveStatus: "failed", Reason: "canonical_taskmeeting_partial",
		MinutesArtifactID: minutes.ArtifactID, MinutesTranscriptSHA256: minutes.TranscriptSHA256, PartialEvidenceID: meeting.PartialEvidence.EvidenceID,
		PartialMinutesEvidenceID: meeting.PartialMinutes.EvidenceID, OwnerUserID: ownerID, DeadlineAt: meeting.DeadlineAt, TerminalAt: meeting.PartialEvidence.ObservedAt, RecordedAt: now}, nil
}
func runtimeLivingMeetingCorrectHistoricalDailyRun(w http.ResponseWriter, r *http.Request, cfg *config.Config, deps *Dependencies, executor *runtimeTaskMeetingOccurrenceExecutor, req runtimeLivingMeetingManualRequest) {
	if !validHistoricalDailyCorrectionRequest(req) {
		http.Error(w, "invalid historical daily meeting correction", http.StatusBadRequest)
		return
	}
	if !runtimeLivingMeetingManualOwnerReady(cfg, deps, executor) {
		http.Error(w, "meeting correction unavailable", http.StatusServiceUnavailable)
		return
	}
	// The normal Living Meeting ingress also permits the configured LAN
	// view. Mutation of historical outcomes additionally requires exactly
	// the existing owner Bearer used by TaskCenter, not only a PORTAL header.
	if !viewer.OwnerBearerAuthorized(r, deps.taskCenterUserToken) {
		http.Error(w, "owner authorization required", http.StatusUnauthorized)
		return
	}
	key, _ := dm.ParseOccurrenceKey(req.OccurrenceKey)
	if key.ScheduleID != deps.taskMeetingScheduleID {
		http.Error(w, "meeting correction unavailable", http.StatusConflict)
		return
	}
	owner, ok := deps.canonicalEventStore.(taskMeetingOccurrenceRegistrationOwner)
	store, storeOK := deps.workstreamStore.(*ws.SQLiteStore)
	schedulerStore, saveOK := deps.schedulerStore.(*ps.JSONLStore)
	if !ok || owner == nil || !storeOK || store == nil || !saveOK || schedulerStore == nil {
		http.Error(w, "meeting correction unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx := r.Context()
	ownerID := deps.taskCenterUserID
	now := time.Now().UTC()
	if executor.clock != nil {
		now = executor.clock().UTC()
	}
	// Re-use the same owner-pinned occurrence read path as the existing living
	// view. Both before and inside the native append fence re-prove the exact
	// persisted terminal evidence.
	resolve := func(ctx context.Context) (ds.HistoricalRunCorrection, error) {
		schedule, found, e := schedulerStore.FindScheduleByID(ctx, string(key.ScheduleID))
		if e != nil || !found {
			return ds.HistoricalRunCorrection{}, ps.ErrHistoricalCorrectionConflict
		}
		meeting, declaration, e := runtimeLivingMeetingReadOccurrence(ctx, executor, owner, key)
		if e != nil || meeting.Status != dm.StatusPartial || meeting.PartialEvidence == nil || meeting.PartialMinutes == nil {
			return ds.HistoricalRunCorrection{}, ps.ErrHistoricalCorrectionConflict
		}
		if declaration.OwnerUserID != ownerID {
			return ds.HistoricalRunCorrection{}, ps.ErrHistoricalCorrectionConflict
		}
		scoped, e := executor.withOwnerScope(ctx, declaration.CoordinatorActorID, key.String())
		if e != nil {
			return ds.HistoricalRunCorrection{}, e
		}
		ref, found, e := store.FindTerminalTaskMeetingMinutes(scoped, ownerID, key, meeting.TranscriptRequestID, meeting.Guard(),
			func(auth context.Context, requestedOwner string, requestedKey dm.OccurrenceKey, requestID string, guard dm.Guard, actual *ws.TaskMeetingMinutesReference) error {
				if requestedOwner != ownerID || requestedKey != key || requestID != meeting.TranscriptRequestID || guard != meeting.Guard() {
					return ps.ErrHistoricalCorrectionConflict
				}
				if actual != nil && (string(actual.ArtifactID) != req.ExpectedMinutesArtifactID || actual.OwnerUserID != ownerID || actual.OccurrenceKey != key.String()) {
					return ps.ErrHistoricalCorrectionConflict
				}
				return auth.Err()
			})
		if e != nil || !found {
			return ds.HistoricalRunCorrection{}, ps.ErrHistoricalCorrectionConflict
		}
		return historicalDailyCorrectionProof(req, ownerID, schedule, meeting, declaration, ref, now)
	}
	proof, e := resolve(ctx)
	if e != nil {
		http.Error(w, "no matching terminal evidence for correction", http.StatusConflict)
		return
	}
	applied, e := schedulerStore.CorrectHistoricalDailyRun(ctx, proof, func(auth context.Context, c ds.HistoricalRunCorrection) error {
		current, e := resolve(auth)
		if e != nil {
			return e
		}
		if current != c {
			return ps.ErrHistoricalCorrectionConflict
		}
		return nil
	})
	if e != nil {
		status := http.StatusServiceUnavailable
		if errors.Is(e, ps.ErrHistoricalCorrectionConflict) {
			status = http.StatusConflict
		}
		http.Error(w, "historical correction not confirmed", status)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(struct {
		RunID         core.RunID `json:"run_id"`
		OccurrenceKey string     `json:"occurrence_key"`
		Status        string     `json:"status"`
		RecordedAt    time.Time  `json:"recorded_at"`
	}{applied.RunID, key.String(), applied.EffectiveStatus, applied.RecordedAt})
}
