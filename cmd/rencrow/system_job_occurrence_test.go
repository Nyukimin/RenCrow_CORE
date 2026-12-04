package main

import (
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
)

func TestLatestSystemJobOccurrence(t *testing.T) {
	hour, minute, night, invalidHour := 4, 10, 20, 24
	interval := int64(300)
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 4, 4, 9, 59, 0, tokyo)
	daily := viewer.SystemJobCalendarSchedule{Hour: &hour, Minute: &minute}
	for _, tc := range []struct {
		name     string
		schedule viewer.SystemJobSchedule
		at       time.Time
		key      string
	}{
		{"prior day", viewer.SystemJobSchedule{Kind: "calendar", CalendarEntries: []viewer.SystemJobCalendarSchedule{daily}}, now, "2026-12-02T19:10:00Z"},
		{"at due boundary", viewer.SystemJobSchedule{Kind: "calendar", CalendarEntries: []viewer.SystemJobCalendarSchedule{daily}}, now.Add(time.Second), "2026-12-03T19:10:00Z"},
		{"latest daily entry", viewer.SystemJobSchedule{Kind: "calendar", CalendarEntries: []viewer.SystemJobCalendarSchedule{daily, {Hour: &night, Minute: &minute}}}, now, "2026-12-03T11:10:00Z"},
		{"interval", viewer.SystemJobSchedule{Kind: "interval", IntervalSeconds: &interval}, now, "2026-12-03T19:05:00Z"},
		{"invalid wall time", viewer.SystemJobSchedule{Kind: "calendar", CalendarEntries: []viewer.SystemJobCalendarSchedule{{Hour: &invalidHour, Minute: &minute}}}, now, ""},
		{"calendar restriction", viewer.SystemJobSchedule{Kind: "calendar", CalendarEntries: []viewer.SystemJobCalendarSchedule{{Hour: &hour, Minute: &minute, Day: &hour}}}, now, ""},
		{"mixed", viewer.SystemJobSchedule{Kind: "interval", IntervalSeconds: &interval, CalendarEntries: []viewer.SystemJobCalendarSchedule{daily}}, now, ""},
		{"unknown", viewer.SystemJobSchedule{Kind: "unknown"}, now, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			due, key, ok, err := latestSystemJobOccurrence(tc.schedule, tc.at)
			if key != tc.key || ok != (tc.key != "") || (err == nil) != ok || (ok && due.After(tc.at)) {
				t.Fatalf("due=%v key=%q ok=%v err=%v", due, key, ok, err)
			}
		})
	}
}
