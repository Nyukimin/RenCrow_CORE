package scheduler

import (
	"errors"
	"time"

	domainmeeting "github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
	"github.com/google/uuid"
)

// ManualTaskMeetingSchedule records immutable admission metadata for one
// owner-created meeting request. It is carried by a separate one-shot
// scheduler row while OwnerScheduleID remains the frozen meeting registration.
type ManualTaskMeetingSchedule struct {
	OwnerScheduleID modulecore.ScheduleID `json:"owner_schedule_id"`
	RequestID       string                `json:"request_id"`
	Topic           string                `json:"topic"`
	RosterID        string                `json:"roster_id,omitempty"`
	BookTitle       string                `json:"book_title,omitempty"`
	BoardThreadID   string                `json:"board_thread_id,omitempty"`
	BoardChannelID  string                `json:"board_channel_id,omitempty"`
	FacilitatorID   string                `json:"facilitator_id,omitempty"`
}

const ManualTaskMeetingBookClubRosterID = "book_club_4"

type Schedule struct {
	ScheduleID          modulecore.ScheduleID      `json:"schedule_id"`
	Name                string                     `json:"name"`
	Schedule            string                     `json:"schedule"`
	Prompt              string                     `json:"prompt,omitempty"`
	Target              string                     `json:"target,omitempty"`
	Enabled             bool                       `json:"enabled"`
	CreatedAt           time.Time                  `json:"created_at"`
	UpdatedAt           time.Time                  `json:"updated_at"`
	LastRunAt           time.Time                  `json:"last_run_at,omitempty"`
	NextRunAt           time.Time                  `json:"next_run_at,omitempty"`
	PendingOccurrenceAt *time.Time                 `json:"pending_occurrence_at,omitempty"`
	DisabledAt          time.Time                  `json:"disabled_at,omitempty"`
	DisabledBy          string                     `json:"disabled_by,omitempty"`
	Description         string                     `json:"description,omitempty"`
	Timing              *modulecore.TaskTiming     `json:"timing,omitempty"`
	TaskMeetingManual   *ManualTaskMeetingSchedule `json:"taskmeeting_manual,omitempty"`
}

func (manual ManualTaskMeetingSchedule) Validate(schedule Schedule) error {
	parsed, err := uuid.Parse(manual.RequestID)
	if err != nil || parsed.String() != manual.RequestID || parsed.Version() != 4 || parsed.Variant() != uuid.RFC4122 {
		return errors.New("manual meeting request_id must be a canonical UUID v4")
	}
	if manual.OwnerScheduleID.Validate() != nil || !domainmeeting.ValidTopic(manual.Topic) {
		return errors.New("manual meeting schedule metadata is invalid")
	}
	if manual.RosterID != "" || manual.BookTitle != "" || manual.BoardThreadID != "" || manual.BoardChannelID != "" || manual.FacilitatorID != "" {
		if manual.RosterID != ManualTaskMeetingBookClubRosterID || !domainmeeting.ValidTopic(manual.BookTitle) || manual.Topic != manual.BookTitle ||
			!canonicalManualTaskMeetingBoardID(manual.BoardThreadID) || !canonicalManualTaskMeetingBoardID(manual.BoardChannelID) || !ValidManualTaskMeetingBookClubActorID(manual.FacilitatorID) {
			return errors.New("manual book meeting requires the fixed four actor roster, book title, BOARD thread and channel, and Mio facilitator")
		}
	}
	if schedule.Target != "taskmeeting.daily_report" || schedule.Timing == nil || schedule.Timing.Timezone == "" ||
		schedule.Timing.Recurrence == nil || schedule.Timing.Recurrence.Frequency != modulecore.TaskRecurrenceNone || schedule.Timing.ScheduledStartAt == nil {
		return errors.New("manual meeting requires an owner one-shot schedule")
	}
	if schedule.PendingOccurrenceAt != nil {
		if !schedule.PendingOccurrenceAt.Equal(*schedule.Timing.ScheduledStartAt) || schedule.NextRunAt.Before(*schedule.PendingOccurrenceAt) {
			return errors.New("manual meeting retry must preserve its original scheduled occurrence")
		}
	} else if schedule.Enabled && !schedule.NextRunAt.Equal(*schedule.Timing.ScheduledStartAt) {
		return errors.New("manual meeting initial schedule must match its scheduled start")
	}
	return nil
}

func ValidManualTaskMeetingBookClubActorID(actorID string) bool {
	switch actorID {
	case "mio", "shiro", "kuro", "midori":
		return true
	default:
		return false
	}
}

func canonicalManualTaskMeetingBoardID(value string) bool {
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

type RunLog struct {
	RunID      modulecore.RunID      `json:"run_id"`
	ScheduleID modulecore.ScheduleID `json:"schedule_id"`
	// TaskID is retained only for reading historical scheduler logs. New
	// scheduler executions do not create or claim TaskManager tasks.
	TaskID               modulecore.TaskID        `json:"task_id"`
	Trigger              string                   `json:"trigger"`
	OccurrenceKey        string                   `json:"occurrence_key,omitempty"`
	Status               string                   `json:"status"`
	StartedAt            time.Time                `json:"started_at"`
	CompletedAt          time.Time                `json:"completed_at,omitempty"`
	Summary              string                   `json:"summary,omitempty"`
	Error                string                   `json:"error,omitempty"`
	HistoricalCorrection *HistoricalRunCorrection `json:"historical_correction,omitempty"`
}

// HistoricalRunCorrection is an immutable effective-outcome receipt for an
// original legacy daily report. The canonical source row remains untouched.
type HistoricalRunCorrection struct {
	RunID                    modulecore.RunID      `json:"run_id"`
	ScheduleID               modulecore.ScheduleID `json:"schedule_id"`
	OccurrenceKey            string                `json:"occurrence_key"`
	OriginalSHA256           string                `json:"original_sha256"`
	OriginalStatus           string                `json:"original_status"`
	EffectiveStatus          string                `json:"effective_status"`
	Reason                   string                `json:"reason"`
	MinutesArtifactID        modulecore.ArtifactID `json:"minutes_artifact_id"`
	MinutesTranscriptSHA256  string                `json:"minutes_transcript_sha256"`
	PartialEvidenceID        modulecore.EvidenceID `json:"partial_evidence_id"`
	PartialMinutesEvidenceID modulecore.EvidenceID `json:"partial_minutes_evidence_id"`
	OwnerUserID              string                `json:"owner_user_id"`
	DeadlineAt               time.Time             `json:"deadline_at"`
	TerminalAt               time.Time             `json:"terminal_at"`
	RecordedAt               time.Time             `json:"recorded_at"`
}

type DueSchedule struct {
	Schedule      Schedule  `json:"schedule"`
	Scheduled     time.Time `json:"scheduled"`
	OccurrenceKey string    `json:"occurrence_key,omitempty"`
}

// ScheduledOccurrence is the immutable timing context delivered to capable
// executors. Its identity describes a schedule slot, not a TaskManager task.
type ScheduledOccurrence struct {
	OccurrenceKey string                `json:"occurrence_key"`
	ScheduledAt   time.Time             `json:"scheduled_at"`
	Timing        modulecore.TaskTiming `json:"timing"`
}
