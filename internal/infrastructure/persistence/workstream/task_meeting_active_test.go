package workstream

import (
	"context"
	"errors"
	domainmeeting "github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
	domainworkstream "github.com/Nyukimin/RenCrow_CORE/internal/domain/workstream"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A real owner-scoped SQLite fixture, not a mock count: the existing public
// history page should continue truncating while live admission must not.
func TestLiveMeetingAudienceDoesNotUseTruncatedHistory(t *testing.T) {
	ctx, access, cfg, base, initial := meetingStoreFixture(t)
	store := taskPlanTestStore(t, filepath.Join(t.TempDir(), "active.db"))
	insert := func(k domainmeeting.OccurrenceKey, terminal bool) {
		t.Helper()
		c := cfg
		if k.RequestID != "" {
			c.Topic = "fixture"
		}
		m, e := domainmeeting.NewOccurrence(c, k)
		if e != nil {
			t.Fatal(e)
		}
		r, e := store.LoadOrCreateMeetingOccurrence(ctx, access, k, m)
		if e != nil {
			t.Fatal(e)
		}
		next, e := m.BeginGathering(m.Guard(), m.ScheduledAt)
		if e != nil {
			t.Fatal(e)
		}
		r, e = store.SaveMeetingOccurrence(ctx, access, k, m.Guard(), r.PayloadHash, next)
		if e != nil {
			t.Fatal(e)
		}
		if terminal {
			partial, e := next.MarkPartial(next.Guard(), domainmeeting.PartialEvidence{EvidenceID: modulecore.NewEvidenceID(), Key: k, Generation: next.Generation, Epoch: next.Epoch, ObservedAt: next.DeadlineAt.Add(time.Second), ReasonCode: "deadline"})
			if e != nil {
				t.Fatal(e)
			}
			if _, e = store.SaveMeetingOccurrence(ctx, access, k, next.Guard(), r.PayloadHash, partial); e != nil {
				t.Fatal(e)
			}
		}
	}
	for i := 1; i <= 56; i++ {
		k := base
		k.LocalDate = initial.ScheduledAt.AddDate(0, 0, -i).Format("2006-01-02")
		insert(k, true)
	}
	insert(base, false)
	mk := base
	mk.RequestID = "cf700a7b-7f37-4341-8ff0-c15e0c5ea9c7"
	insert(mk, false)
	stale := base
	stale.LocalDate = initial.ScheduledAt.AddDate(0, 0, -66).Format("2006-01-02")
	insert(stale, false)
	var ws modulecore.WorkstreamID
	if e := store.db.QueryRowContext(ctx, "SELECT workstream_id FROM artifact WHERE json_extract(payload,'$.artifact_type')=? LIMIT 1", taskMeetingOccurrenceArtifactType).Scan(&ws); e != nil {
		t.Fatal(e)
	}
	authorize := func(_ context.Context, w modulecore.WorkstreamID, u string, k modulecore.ScheduleID, s *TaskMeetingOccurrenceSummary) error {
		if w != ws || u != access.OwnerUserID || k != cfg.ScheduleID {
			return domainworkstream.ErrTaskPlanForbidden
		}
		return nil
	}
	hist, e := store.ListTaskMeetingOccurrenceSummaries(ctx, ws, access.OwnerUserID, cfg.ScheduleID, 50, true, authorize)
	if e != nil || !hist.HasMore || len(hist.Occurrences) != 50 {
		t.Fatalf("real history boundary not recreated: page=%d more=%t error=%v", len(hist.Occurrences), hist.HasMore, e)
	}
	type activeReader interface {
		ActiveTaskMeetingAudience(context.Context, modulecore.WorkstreamID, string, modulecore.ScheduleID, time.Time, TaskMeetingOccurrenceListAuthorizationCheck) (map[string]struct{}, error)
	}
	reader, ok := any(store).(activeReader)
	if !ok {
		t.Fatal("live admission has only a 50-row history page for 59 actual persisted occurrences")
	}
	calls := 0
	authCurrent := func(ctx context.Context, w modulecore.WorkstreamID, u string, k modulecore.ScheduleID, s *TaskMeetingOccurrenceSummary) error {
		if e := authorize(ctx, w, u, k, s); e != nil {
			return e
		}
		if s != nil {
			calls++
			if s.Key.LocalDate != base.LocalDate {
				t.Fatal("inactive history materialized")
			}
		}
		return nil
	}
	for _, tc := range []struct {
		at      time.Time
		n, auth int
	}{
		{initial.ScheduledAt.Add(-time.Nanosecond), 0, 0}, {initial.ScheduledAt, 8, 2},
		{initial.DeadlineAt.Add(-time.Nanosecond), 8, 2}, {initial.DeadlineAt, 0, 0}} {
		calls = 0
		people, e := reader.ActiveTaskMeetingAudience(ctx, ws, access.OwnerUserID, cfg.ScheduleID, tc.at, authCurrent)
		if e != nil || len(people) != tc.n || calls != tc.auth {
			t.Fatalf("at %s: audience=%d checks=%d err=%v", tc.at, len(people), calls, e)
		}
	}
	deny := func(_ context.Context, _ modulecore.WorkstreamID, _ string, _ modulecore.ScheduleID, s *TaskMeetingOccurrenceSummary) error {
		if s != nil {
			return domainworkstream.ErrTaskPlanForbidden
		}
		return nil
	}
	if got, e := reader.ActiveTaskMeetingAudience(ctx, ws, access.OwnerUserID, cfg.ScheduleID, initial.ScheduledAt, deny); !errors.Is(e, domainworkstream.ErrTaskPlanForbidden) || len(got) != 0 {
		t.Fatal("authorization failed open or exposed partial union")
	}
	if got, e := reader.ActiveTaskMeetingAudience(ctx, ws, "different-owner", cfg.ScheduleID, initial.ScheduledAt, func(context.Context, modulecore.WorkstreamID, string, modulecore.ScheduleID, *TaskMeetingOccurrenceSummary) error {
		return nil
	}); e == nil || len(got) > 0 {
		t.Fatal("wrong owner should have no access")
	}
	// Explain the exact production query rather than a simplified approximation.
	rows, err := store.db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+activeMeetSQL, string(ws), access.OwnerUserID, string(cfg.ScheduleID), initial.ScheduledAt.UTC().Format(time.RFC3339))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	indexed := false
	for rows.Next() {
		var a, b, c int
		var detail string
		if err := rows.Scan(&a, &b, &c, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(detail, "SEARCH artifact USING") && strings.Contains(detail, "idx_meeting_active_owner_deadline") {
			indexed = true
		}
	}
	if err := rows.Err(); err != nil || !indexed {
		t.Fatalf("active query does not use bounded index, error=%v", err)
	}
}
