package eventstore

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	domainmeeting "github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
)

func TestManualOccurrenceRegistrationPinsSeparateSameMinuteRequests(t *testing.T) {
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "manual-occurrences.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	request, err := taskMeetingRegistrationFixture(1)
	if err != nil {
		t.Fatal(err)
	}
	registration, err := store.EnsureTaskMeetingScheduleRegistration(ctx, request, func(context.Context, domainmeeting.TaskMeetingDeclaration) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	keys := []domainmeeting.OccurrenceKey{
		{ScheduleID: registration.ScheduleID, LocalDate: "2026-11-18", Slot: "09:35", Timezone: domainmeeting.TimezoneJST, RequestID: "123e4567-e89b-42d3-a456-426614174000"},
		{ScheduleID: registration.ScheduleID, LocalDate: "2026-11-18", Slot: "09:35", Timezone: domainmeeting.TimezoneJST, RequestID: "123e4567-e89b-42d3-b456-426614174000"},
	}
	for i, key := range keys {
		pinned, err := store.PinTaskMeetingOccurrenceRegistration(ctx, registration, key, func(_ context.Context, actual TaskMeetingScheduleRegistrationReceipt, got domainmeeting.OccurrenceKey) error {
			if actual.RegistrationEvidenceID != registration.RegistrationEvidenceID || got != key {
				return ErrTaskMeetingForbidden
			}
			return nil
		})
		if err != nil || pinned.OccurrenceKey != key.String() {
			t.Fatalf("pin manual occurrence %d = %+v, %v", i, pinned, err)
		}
		found, ok, err := store.FindTaskMeetingOccurrenceRegistration(ctx, key, registration.OwnerUserID, func(context.Context, string, string) error { return nil })
		if err != nil || !ok || found.PinEventID != pinned.PinEventID || found.OccurrenceKey != key.String() {
			t.Fatalf("read manual occurrence %d = %+v found=%t err=%v", i, found, ok, err)
		}
	}
	if keys[0].String() == keys[1].String() {
		t.Fatal("same-minute manual requests share an occurrence key")
	}
	daily := domainmeeting.OccurrenceKey{ScheduleID: registration.ScheduleID, LocalDate: "2026-11-18", Slot: "08:00", Timezone: domainmeeting.TimezoneJST}
	if _, err := store.PinTaskMeetingOccurrenceRegistration(ctx, registration, daily, func(context.Context, TaskMeetingScheduleRegistrationReceipt, domainmeeting.OccurrenceKey) error {
		return nil
	}); err != nil {
		t.Fatalf("pin legacy daily key: %v", err)
	}
	nonScheduleDaily := daily
	nonScheduleDaily.Slot = "09:35"
	if _, err := store.PinTaskMeetingOccurrenceRegistration(ctx, registration, nonScheduleDaily, func(context.Context, TaskMeetingScheduleRegistrationReceipt, domainmeeting.OccurrenceKey) error {
		return nil
	}); !errors.Is(err, ErrTaskMeetingConflict) {
		t.Fatalf("daily non-schedule slot error = %v, want conflict", err)
	}
}
