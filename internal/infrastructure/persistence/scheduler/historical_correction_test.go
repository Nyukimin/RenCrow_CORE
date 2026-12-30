package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	domainscheduler "github.com/Nyukimin/RenCrow_CORE/internal/domain/scheduler"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func historicalFixture(t *testing.T) (*JSONLStore, domainscheduler.RunLog, domainscheduler.HistoricalRunCorrection) {
	t.Helper()
	s := NewJSONLStore(t.TempDir())
	now := time.Date(2026, 12, 2, 9, 0, 1, 0, time.UTC)
	sid := modulecore.NewScheduleID()
	log := domainscheduler.RunLog{RunID: modulecore.NewRunID(), ScheduleID: sid, OccurrenceKey: string(sid) + "|Asia/Tokyo|wall|2026-12-02|17:00:00.000000000", Trigger: "due", Status: "completed", StartedAt: now, CompletedAt: now.Add(time.Second), Summary: "task meeting checkpoint processed"}
	if e := s.SaveRunLog(context.Background(), log); e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(log)
	if e != nil {
		t.Fatal(e)
	}
	c := domainscheduler.HistoricalRunCorrection{RunID: log.RunID, ScheduleID: sid, OccurrenceKey: log.OccurrenceKey, OriginalSHA256: historicalHash(raw), OriginalStatus: "completed", EffectiveStatus: "failed", Reason: "canonical_taskmeeting_partial", MinutesArtifactID: modulecore.NewArtifactID(), MinutesTranscriptSHA256: strings.Repeat("0", 64), PartialEvidenceID: modulecore.NewEvidenceID(), PartialMinutesEvidenceID: modulecore.NewEvidenceID(), OwnerUserID: "owner", DeadlineAt: now.Add(-time.Second), TerminalAt: now, RecordedAt: now.Add(time.Minute)}
	return s, log, c
}
func approveHistorical(ctx context.Context, c domainscheduler.HistoricalRunCorrection) error {
	return ctx.Err()
}
func TestHistoricalDailyRunCorrectionExactAndIdempotent(t *testing.T) {
	ctx := context.Background()
	s, log, c := historicalFixture(t)
	before, e := os.ReadFile(s.runPath)
	if e != nil {
		t.Fatal(e)
	}
	other := log
	other.RunID = modulecore.NewRunID()
	if e = s.SaveRunLog(ctx, other); e != nil {
		t.Fatal(e)
	}
	before, e = os.ReadFile(s.runPath)
	if e != nil {
		t.Fatal(e)
	}
	a, e := s.CorrectHistoricalDailyRun(ctx, c, approveHistorical)
	if e != nil {
		t.Fatal(e)
	}
	c.RecordedAt = c.RecordedAt.Add(time.Hour)
	b, e := s.CorrectHistoricalDailyRun(ctx, c, approveHistorical)
	if e != nil || a != b {
		t.Fatalf("retry differs: %v", e)
	}
	reopened := NewJSONLStore(filepath.Dir(s.runPath))
	rows, e := reopened.ListRunLogs(ctx, 20)
	if e != nil || len(rows) != 2 {
		t.Fatal("wrong row count", e)
	}
	for _, v := range rows {
		if v.RunID == log.RunID && (v.Status != "failed" || v.HistoricalCorrection == nil || v.HistoricalCorrection.OriginalStatus != "completed") {
			t.Fatal("incorrect effective status")
		}
		if v.RunID == other.RunID && (v.Status != "completed" || v.HistoricalCorrection != nil) {
			t.Fatal("successful neighbor changed")
		}
	}
	after, e := os.ReadFile(s.runPath)
	if e != nil || !bytes.Equal(before, after) {
		t.Fatal("original changed")
	}
	list, e := os.ReadDir(s.correctionRoot())
	if e != nil || len(list) != 1 {
		t.Fatal("duplicate receipt")
	}
}
func TestHistoricalDailyRunCorrectionRejectsUnprovenAndConflict(t *testing.T) {
	ctx := context.Background()
	s, log, c := historicalFixture(t)
	wrong := []func(*domainscheduler.HistoricalRunCorrection){func(p *domainscheduler.HistoricalRunCorrection) { p.OriginalSHA256 = strings.Repeat("1", 64) }, func(p *domainscheduler.HistoricalRunCorrection) { p.ScheduleID = modulecore.NewScheduleID() }, func(p *domainscheduler.HistoricalRunCorrection) { p.RunID = modulecore.NewRunID() }, func(p *domainscheduler.HistoricalRunCorrection) { p.OccurrenceKey = "other" }, func(p *domainscheduler.HistoricalRunCorrection) { p.MinutesArtifactID = "" }, func(p *domainscheduler.HistoricalRunCorrection) { p.TerminalAt = p.DeadlineAt.Add(-time.Second) }}
	for i, change := range wrong {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			q := c
			change(&q)
			if _, e := s.CorrectHistoricalDailyRun(ctx, q, approveHistorical); e == nil {
				t.Fatal("invalid input accepted")
			}
		})
	}
	deny := func(context.Context, domainscheduler.HistoricalRunCorrection) error {
		return errors.New("owner denied")
	}
	if _, e := s.CorrectHistoricalDailyRun(ctx, c, deny); e == nil {
		t.Fatal("authority ignored")
	}
	if ok, e := validHistoricalCorrectionDir(s.correctionRoot()); e != nil || ok {
		t.Fatal("rejection wrote receipt")
	}
	if _, e := s.CorrectHistoricalDailyRun(ctx, c, approveHistorical); e != nil {
		t.Fatal(e)
	}
	altered := c
	altered.MinutesArtifactID = modulecore.NewArtifactID()
	if _, e := s.CorrectHistoricalDailyRun(ctx, altered, approveHistorical); e == nil {
		t.Fatal("contradictory correction accepted")
	}
	row, e := s.ListRunLogs(ctx, 1)
	if e != nil || len(row) != 1 || row[0].HistoricalCorrection == nil {
		t.Fatal("correction missing")
	}
	log.HistoricalCorrection = row[0].HistoricalCorrection
	if e = s.SaveRunLog(ctx, log); e == nil {
		t.Fatal("effective projection accepted as raw log")
	}
}
func TestHistoricalDailyRunCorrectionConcurrentNativeAppend(t *testing.T) {
	ctx := context.Background()
	s, log, c := historicalFixture(t)
	var wg sync.WaitGroup
	errs := make(chan error, 13)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); a := log; a.RunID = modulecore.NewRunID(); errs <- s.SaveRunLog(ctx, a) }()
	}
	wg.Add(1)
	go func() { defer wg.Done(); _, e := s.CorrectHistoricalDailyRun(ctx, c, approveHistorical); errs <- e }()
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	logs, e := s.ListRunLogs(ctx, 50)
	if e != nil || len(logs) != 13 {
		t.Fatalf("missing concurrent rows %v %d", e, len(logs))
	}
	failure := 0
	for _, l := range logs {
		if l.Status == "failed" {
			failure++
		}
	}
	if failure != 1 {
		t.Fatal("correction overbroad")
	}
}

func TestHistoricalDailyRunCorrectionConcurrentSameProofAndCorruptReceipt(t *testing.T) {
	ctx := context.Background()
	s, _, proof := historicalFixture(t)
	type response struct {
		receipt domainscheduler.HistoricalRunCorrection
		err     error
	}
	replies := make(chan response, 5)
	for i := 0; i < 5; i++ {
		c := proof
		c.RecordedAt = c.RecordedAt.Add(time.Duration(i) * time.Second)
		go func() { r, e := s.CorrectHistoricalDailyRun(ctx, c, approveHistorical); replies <- response{r, e} }()
	}
	first := <-replies
	if first.err != nil {
		t.Fatal(first.err)
	}
	for i := 1; i < 5; i++ {
		r := <-replies
		if r.err != nil || r.receipt != first.receipt {
			t.Fatalf("same proof produced different receipt %v", r.err)
		}
	}
	d, e := os.ReadDir(s.correctionRoot())
	if e != nil || len(d) != 1 {
		t.Fatal("unexpected concurrent receipt duplicates")
	}
	// Fixture only: an invalid or externally changed correction must never
	// quietly revert the visible result to the erroneous original success.
	path := filepath.Join(s.correctionRoot(), string(proof.RunID)+".json")
	if e = os.WriteFile(path, []byte("{}"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = s.ListRunLogs(ctx, 1); e == nil {
		t.Fatal("invalid receipt silently accepted")
	}
}
