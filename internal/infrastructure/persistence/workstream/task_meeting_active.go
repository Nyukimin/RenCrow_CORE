package workstream

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	domainworkstream "github.com/Nyukimin/RenCrow_CORE/internal/domain/workstream"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
	"strings"
	"time"
)

// Partial expression index: final/other artifacts never occupy the index.
// The float only narrows the search to a conservative clock neighborhood.
// Validate the canonical aggregate, then enforce [scheduled,deadline) in Go
// at nanosecond precision, including when timestamps use different UTC offsets.
// An unparseable deadline sorts far in the future and fails aggregate validation.
const activeMeetOwner = "CASE WHEN json_valid(payload) THEN json_extract(payload,'$.payload.access.owner_user_id') END"
const activeMeetSchedule = "CASE WHEN json_valid(payload) THEN json_extract(payload,'$.payload.key.schedule_id') END"
const activeMeetDeadline = "COALESCE(julianday(CASE WHEN json_valid(payload) THEN json_extract(payload,'$.payload.meeting.deadline_at') END),1e20)"
const activeMeetPredicate = "CASE WHEN json_valid(payload) THEN json_extract(payload,'$.artifact_type') END='task_meeting_occurrence' AND CASE WHEN json_valid(payload) THEN json_extract(payload,'$.payload.meeting.status') END IN ('gathering','reporting','answering','finishing')"
const activeMeetIndex = "CREATE INDEX IF NOT EXISTS idx_meeting_active_owner_deadline ON artifact(workstream_id," + activeMeetOwner + "," + activeMeetSchedule + "," + activeMeetDeadline + ") WHERE " + activeMeetPredicate
const activeMeetSQL = "SELECT artifact_id,created_at,payload FROM artifact WHERE " + activeMeetPredicate + " AND workstream_id=? AND " + activeMeetOwner + "=? AND " + activeMeetSchedule + "=? AND " + activeMeetDeadline + ">=julianday(?)"

// ActiveTaskMeetingAudience streams live candidates directly, rather than
// paging across all historical minutes. The scheduler and manually initiated
// meetings share the occurrence owner but history presentation is unchanged.
// The return value is the bounded union, never names from inaccessible rows.
func (s *SQLiteStore) ActiveTaskMeetingAudience(ctx context.Context, ws modulecore.WorkstreamID, owner string, schedule modulecore.ScheduleID, at time.Time, authorize TaskMeetingOccurrenceListAuthorizationCheck) (map[string]struct{}, error) {
	if s == nil || s.db == nil || ctx == nil || ws.Validate() != nil || owner == "" || strings.TrimSpace(owner) != owner || schedule.Validate() != nil || at.IsZero() || authorize == nil {
		return nil, domainworkstream.ErrTaskPlanInvalid
	}
	if err := authorize(ctx, ws, owner, schedule, nil); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, classifyTaskPlanStorageError(err)
	}
	defer tx.Rollback()
	if err := requireManagedWorkstream(ctx, tx, string(ws), domainworkstream.TaskPlanDataScopeUser, owner); err != nil {
		return nil, domainworkstream.ErrTaskPlanForbidden
	}
	lower := at.UTC().Truncate(time.Second).Add(-time.Second).Format(time.RFC3339)
	rows, err := tx.QueryContext(ctx, activeMeetSQL, string(ws), owner, string(schedule), lower)
	if err != nil {
		return nil, classifyTaskPlanStorageError(err)
	}
	defer rows.Close()
	people := make(map[string]struct{}, 8)
	for rows.Next() {
		var id, stamp string
		var raw []byte
		if err := rows.Scan(&id, &stamp, &raw); err != nil {
			return nil, err
		}
		var art domainworkstream.Artifact
		var env meetingOccurrenceEnvelope
		if json.Unmarshal(raw, &art) != nil || json.Unmarshal(art.Payload, &env) != nil || art.ArtifactID != id || art.Type != taskMeetingOccurrenceArtifactType || art.WorkstreamID != string(ws) || env.Access.OwnerUserID != owner || env.Key.ScheduleID != schedule || env.Meeting.Key != env.Key || env.Meeting.Validate() != nil {
			return nil, domainworkstream.ErrTaskPlanUnavailable
		}
		m := env.Meeting
		if !at.Before(m.DeadlineAt) || at.Before(m.ScheduledAt) {
			continue
		}
		checkpoint, err := parseTaskMeetingArtifactTimestamp(stamp)
		if err != nil {
			return nil, err
		}
		summary := taskMeetingOccurrenceSummary(env, ws, checkpoint.UTC())
		if err := authorize(ctx, ws, owner, schedule, &summary); err != nil {
			return nil, err
		}
		for _, id := range summary.Audience {
			people[id] = struct{}{}
		}
		if len(people) > 8 {
			return nil, domainworkstream.ErrTaskPlanUnavailable
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, classifyTaskPlanStorageError(err)
	}
	return people, nil
}
