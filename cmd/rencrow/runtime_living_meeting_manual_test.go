package main

import (
	"context"
	"errors"
	"testing"
	"time"

	schedulerapp "github.com/Nyukimin/RenCrow_CORE/internal/application/scheduler"
	domainscheduler "github.com/Nyukimin/RenCrow_CORE/internal/domain/scheduler"
	schedulerstore "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/scheduler"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

type runtimeLivingMeetingManualRetryExecutor struct {
	calls       int
	occurrences []domainscheduler.ScheduledOccurrence
}

func (e *runtimeLivingMeetingManualRetryExecutor) ExecuteSchedule(context.Context, domainscheduler.Schedule) (string, error) {
	return "legacy schedule execution", nil
}

func (e *runtimeLivingMeetingManualRetryExecutor) ExecuteScheduledOccurrence(_ context.Context, _ domainscheduler.Schedule, occurrence domainscheduler.ScheduledOccurrence) (string, error) {
	e.calls++
	e.occurrences = append(e.occurrences, occurrence)
	if e.calls == 1 {
		return "meeting deferred", schedulerapp.NewDeferredError(5*time.Minute, errors.New("meeting actor unavailable"))
	}
	return "meeting completed", nil
}

func TestManualMeetingJSONLScheduleDefersSameOccurrenceThenCompletesAcrossDiscovery(t *testing.T) {
	ctx := context.Background()
	store := schedulerstore.NewJSONLStore(t.TempDir())
	ownerID := modulecore.NewScheduleID()
	manualID := modulecore.NewScheduleID()
	dueAt := time.Date(2026, 12, 5, 3, 20, 0, 0, time.UTC)
	requestID := "84c27ee6-83a0-4d2d-a01b-465a0e1f0c2a"
	owner := domainscheduler.Schedule{
		ScheduleID: ownerID, Name: "Daily report meeting", Schedule: "cron 20 9 * * *",
		Target: taskMeetingScheduledTarget, Enabled: true, CreatedAt: dueAt.Add(-time.Hour), UpdatedAt: dueAt.Add(-time.Hour), NextRunAt: dueAt,
	}
	if err := store.SaveSchedule(ctx, owner); err != nil {
		t.Fatalf("save registered owner schedule: %v", err)
	}
	timing := &modulecore.TaskTiming{
		Timezone: "Asia/Tokyo", ScheduledStartAt: &dueAt,
		AllowedWindows: []modulecore.TaskTimeWindow{},
		Recurrence:     &modulecore.TaskRecurrence{Frequency: modulecore.TaskRecurrenceNone, Times: []string{}, Weekdays: []time.Weekday{}},
	}
	manual := domainscheduler.Schedule{
		ScheduleID: manualID, Name: "Manual living meeting", Target: taskMeetingScheduledTarget,
		Enabled: true, CreatedAt: dueAt.Add(-time.Minute), UpdatedAt: dueAt.Add(-time.Minute), NextRunAt: dueAt,
		Timing:            timing,
		TaskMeetingManual: &domainscheduler.ManualTaskMeetingSchedule{OwnerScheduleID: ownerID, RequestID: requestID, Topic: "follow-up"},
	}
	if err := store.SaveSchedule(ctx, manual); err != nil {
		t.Fatalf("save manual schedule: %v", err)
	}
	if !runtimeLivingMeetingManualOwnerScheduleActive(ctx, store, ownerID) {
		t.Fatal("registered enabled daily meeting owner was not active")
	}
	otherOwnerID := modulecore.NewScheduleID()
	otherOwnerManualID := modulecore.NewScheduleID()
	other := manual
	other.ScheduleID = otherOwnerManualID
	other.TaskMeetingManual = &domainscheduler.ManualTaskMeetingSchedule{OwnerScheduleID: otherOwnerID, RequestID: "ef7e9861-c6de-4eae-9159-79aadba7a17d", Topic: "other"}
	if err := store.SaveSchedule(ctx, other); err != nil {
		t.Fatalf("save other owner's manual schedule: %v", err)
	}

	executor := &runtimeLivingMeetingManualRetryExecutor{}
	clock := dueAt
	service := schedulerapp.NewService(store, executor).WithNow(func() time.Time { return clock })
	ids, err := runtimeLivingMeetingManualScheduleIDs(ctx, store, ownerID, clock)
	if err != nil || len(ids) != 1 || ids[0] != manualID {
		t.Fatalf("initial owner discovery = (%v, %v), want only %s", ids, err, manualID)
	}
	first, ran, err := service.RunDueSchedule(ctx, string(ids[0]))
	if err != nil || !ran || first.Status != "deferred" {
		t.Fatalf("first execution = (%+v, %t, %v), want deferred", first, ran, err)
	}
	rows, _, err := store.ListSchedulesFiltered(ctx, 10, func(candidate domainscheduler.Schedule) bool { return candidate.ScheduleID == manualID })
	if err != nil || len(rows) != 1 || rows[0].PendingOccurrenceAt == nil || !rows[0].PendingOccurrenceAt.Equal(dueAt) || !rows[0].NextRunAt.Equal(dueAt.Add(5*time.Minute)) {
		t.Fatalf("deferred schedule = (%+v, %v), want original pending time and retry time", rows, err)
	}
	clock = dueAt.Add(5 * time.Minute)
	ids, err = runtimeLivingMeetingManualScheduleIDs(ctx, store, ownerID, clock)
	if err != nil || len(ids) != 1 || ids[0] != manualID {
		t.Fatalf("retry discovery = (%v, %v), want deferred row", ids, err)
	}
	second, ran, err := service.RunDueSchedule(ctx, string(ids[0]))
	if err != nil || !ran || second.Status != "completed" {
		t.Fatalf("second execution = (%+v, %t, %v), want completed", second, ran, err)
	}
	if len(executor.occurrences) != 2 || !executor.occurrences[0].ScheduledAt.Equal(dueAt) || !executor.occurrences[1].ScheduledAt.Equal(dueAt) || executor.occurrences[0].OccurrenceKey != executor.occurrences[1].OccurrenceKey {
		t.Fatalf("retried occurrences = %+v, want identical original occurrence", executor.occurrences)
	}
	rows, _, err = store.ListSchedulesFiltered(ctx, 10, func(candidate domainscheduler.Schedule) bool { return candidate.ScheduleID == manualID })
	if err != nil || len(rows) != 1 || rows[0].Enabled || rows[0].DisabledBy != "scheduler" || rows[0].PendingOccurrenceAt != nil {
		t.Fatalf("completed schedule = (%+v, %v), want disabled one-shot", rows, err)
	}
	ids, err = runtimeLivingMeetingManualScheduleIDs(ctx, store, ownerID, clock)
	if err != nil || len(ids) != 0 {
		t.Fatalf("post-restart discovery = (%v, %v), want no completed rows", ids, err)
	}
}

func TestRuntimeLivingMeetingManualBookAdmissionRequiresFrozenRosterAndBoardTarget(t *testing.T) {
	base := runtimeLivingMeetingManualRequest{
		RequestID: "84c27ee6-83a0-4d2d-a01b-465a0e1f0c2a", BookTitle: "注文の多い料理店",
		RosterID: domainscheduler.ManualTaskMeetingBookClubRosterID, BoardThreadID: "t_09b0a0b54a10ac8d70f88a04",
		BoardChannelID: "slack_c0c6j86evsr", FacilitatorID: "mio",
	}
	base.Topic = base.BookTitle
	if !validRuntimeLivingMeetingManualRequest(base) {
		t.Fatal("complete fixed-roster book meeting admission was rejected")
	}
	portalRequest := base
	portalRequest.Topic = ""
	portalRequest.RosterID = ""
	normalized, valid := normalizeRuntimeLivingMeetingManualRequest(portalRequest)
	if !valid || normalized.Topic != base.BookTitle || normalized.RosterID != domainscheduler.ManualTaskMeetingBookClubRosterID {
		t.Fatalf("book request defaults were not normalized: request=%+v valid=%t", normalized, valid)
	}
	manual := &domainscheduler.ManualTaskMeetingSchedule{RequestID: base.RequestID, Topic: base.Topic, RosterID: base.RosterID,
		BookTitle: base.BookTitle, BoardThreadID: base.BoardThreadID, BoardChannelID: base.BoardChannelID, FacilitatorID: base.FacilitatorID}
	if !runtimeLivingMeetingManualMatchesRequest(manual, base) {
		t.Fatal("book meeting request did not match its immutable persisted metadata")
	}
	mutations := []func(*runtimeLivingMeetingManualRequest){
		func(request *runtimeLivingMeetingManualRequest) { request.BoardThreadID = "../other" },
		func(request *runtimeLivingMeetingManualRequest) { request.BoardChannelID = "slack_c0c6j86evsr/other" },
		func(request *runtimeLivingMeetingManualRequest) { request.FacilitatorID = "aka" },
		func(request *runtimeLivingMeetingManualRequest) { request.RosterID = "daily_report_8" },
		func(request *runtimeLivingMeetingManualRequest) { request.BookTitle = "別の本" },
	}
	for index, mutate := range mutations {
		invalid := base
		mutate(&invalid)
		if validRuntimeLivingMeetingManualRequest(invalid) {
			t.Errorf("invalid book meeting metadata case %d was admitted: %+v", index, invalid)
		}
	}
	changed := base
	changed.BoardThreadID = "t_other"
	if runtimeLivingMeetingManualMatchesRequest(manual, changed) {
		t.Fatal("idempotency replay with a changed BOARD thread was treated as the original request")
	}
}
