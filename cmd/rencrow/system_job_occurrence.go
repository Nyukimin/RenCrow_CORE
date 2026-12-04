package main

import (
	"errors"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
)

// latestSystemJobOccurrence handles the interval and daily wall-clock timers
// used by the native jobs. The caller supplies now in the schedule's zone.
func latestSystemJobOccurrence(schedule viewer.SystemJobSchedule, now time.Time) (time.Time, string, bool, error) {
	invalid := errors.New("unsupported or incomplete system job schedule")
	if now.IsZero() || schedule.EventTrigger {
		return time.Time{}, "", false, invalid
	}
	var due time.Time
	switch schedule.Kind {
	case "interval":
		if schedule.IntervalSeconds == nil || *schedule.IntervalSeconds <= 0 || len(schedule.CalendarEntries) != 0 {
			return time.Time{}, "", false, invalid
		}
		seconds := now.Unix()
		due = time.Unix(seconds-seconds%*schedule.IntervalSeconds, 0)
	case "calendar":
		if schedule.IntervalSeconds != nil || len(schedule.CalendarEntries) == 0 {
			return time.Time{}, "", false, invalid
		}
		for _, entry := range schedule.CalendarEntries {
			if entry.Hour == nil || entry.Minute == nil || *entry.Hour < 0 || *entry.Hour > 23 ||
				*entry.Minute < 0 || *entry.Minute > 59 || entry.Year != nil || entry.Month != nil || entry.Day != nil || entry.Weekday != nil {
				return time.Time{}, "", false, invalid
			}
			candidate := time.Date(now.Year(), now.Month(), now.Day(), *entry.Hour, *entry.Minute, 0, 0, now.Location())
			if candidate.After(now) {
				candidate = candidate.AddDate(0, 0, -1)
			}
			if candidate.After(due) {
				due = candidate
			}
		}
	default:
		return time.Time{}, "", false, invalid
	}
	return due.UTC(), due.UTC().Format(time.RFC3339), true, nil
}
