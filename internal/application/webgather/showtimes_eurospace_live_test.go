package webgather_test

import (
	"context"
	"os"
	"testing"
	"time"

	app "github.com/Nyukimin/RenCrow_CORE/internal/application/webgather"
	infra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
)

// This is a one-shot evidence check for the date stated below. It cannot
// establish historical or future availability once the source rolls over.
func TestEurospaceLive20261215(t *testing.T) {
	if os.Getenv("RENCROW_EUROSPACE_LIVE_20261215") != "1" {
		t.Skip("one private read of the official 7-day schedule")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 9*time.Second)
	defer cancel()
	f := app.EurospaceShowtimes{Fetcher: infra.NewAnonymousNoRedirectFetcher()}
	r, e := f.Read(ctx, app.ShowtimeQuery{TheatreID: "eurospace", Date: "2026-12-15", Title: "アニカの伝言", WorkID: "001022"})
	if e != nil || r.Status != "verified" || len(r.Shows) != 2 {
		t.Fatalf("schedule was not verified: %s (%v)", r.Status, e)
	}
	a, b := r.Shows[0], r.Shows[1]
	if a.Screen != 1 || b.Screen != 1 || a.StartsAt.Format("15:04") != "12:15" || b.StartsAt.Format("15:04") != "18:45" || a.EndsAt == nil || b.EndsAt == nil || a.EndsAt.Format("15:04") != "13:55" || b.EndsAt.Format("15:04") != "20:25" {
		t.Fatal("screen or time changed; compare official page")
	}
	t.Logf("theatre=%s date=%s exact_work=%s verified_slots=%d origin=%s", r.TheatreID, r.ScheduleDate, a.WorkID, len(r.Shows), r.SourceURL)
}
