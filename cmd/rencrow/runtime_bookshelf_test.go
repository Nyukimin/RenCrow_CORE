package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/bookshelf"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/vision"
)

type retryReadingWriter struct {
	records   []conversation.ReadingMemoryRecord
	failFirst bool
}

func (w *retryReadingWriter) StoreReadingMemory(_ context.Context, _ string, record conversation.ReadingMemoryRecord) error {
	w.records = append(w.records, record)
	if w.failFirst && len(w.records) == 1 {
		return errors.New("archive unavailable")
	}
	return nil
}

// After a failed archive write the next Task must reuse the reader's first
// observation (including its timestamp), even though it has a new Task ID.
func TestBookshelfRetryAfterArchiveFailure(t *testing.T) {
	now := time.Now()
	runtime, _ := newDaytimeRoutineRuntime(t, &now, "living")
	cfg := bookshelf.Config{BookshelfDir: t.TempDir(), OwnerID: runtime.ownerID}
	shelf, err := bookshelf.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	writer := &retryReadingWriter{failFirst: true}
	worker := &localReadingFixtureWorker{response: "読み始めの二人の紳士は得意げに見えた。"}
	runtime.bookReading = &bookReadingRuntime{library: shelf, ownerID: runtime.ownerID, memory: writer}
	runtime.workers = map[string]privateTaskWorker{"mio": worker}
	ctx := context.Background()
	read := func() error {
		t.Helper()
		work, ok, err := runtime.localReadingActivityWork(ctx, "mio", now)
		if err != nil || !ok {
			t.Fatalf("reading assignment unavailable: %v", err)
		}
		return work.Run(ctx, nil)
	}
	checkBookmark := func(want int) {
		t.Helper()
		states, err := shelf.List(ctx, "mio")
		if err != nil || len(states) != 1 || states[0].Cursor != want || len(states[0].Reflections) != 1 {
			t.Fatalf("bookmark should be %d with one reflection: states=%d err=%v", want, len(states), err)
		}
	}
	if err := read(); err == nil {
		t.Fatal("uncommitted memory was reported as read")
	}
	checkBookmark(0)
	// Reopen the bookshelf as on a later process start. Retry must recover
	// both the bookmark and the first model output from durable storage.
	shelf, err = bookshelf.NewService(cfg)
	if err != nil {
		t.Fatal(err)
	}
	runtime.bookReading.library = shelf
	if err := read(); err != nil {
		t.Fatal(err)
	}
	checkBookmark(1)
	if worker.calls != 1 || len(writer.records) != 2 || writer.records[0] != writer.records[1] {
		t.Fatalf("retry produced another reading: worker=%d memory attempts=%d", worker.calls, len(writer.records))
	}
}

type bookshelfFigureAnalyzer struct {
	vision.Analyzer
	legible bool
}

func (a bookshelfFigureAnalyzer) Analyze(_ context.Context, request vision.AnalyzeRequest) (vision.AnalyzeResult, error) {
	if !strings.Contains(request.Prompt, "本文中の図") || string(request.Data) != "figure bytes" {
		return vision.AnalyzeResult{}, errors.New("figure and its page text must reach the analyzer together")
	}
	text := "判読保留：矢印が小さい"
	if a.legible {
		text = "図1では小川から池へ矢印が向いている。"
	}
	return vision.AnalyzeResult{OK: true, Text: text}, nil
}

func TestBookshelfFigureMustBeReadBeforeCompletion(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	routine, _ := newDaytimeRoutineRuntime(t, &now, "living")
	root := t.TempDir()
	library, err := bookshelf.NewService(bookshelf.Config{BookshelfDir: root})
	if err != nil {
		t.Fatal(err)
	}
	const editionID = "edition-figure"
	unit := bookshelf.ReadingUnit{ID: "unit-1", EditionID: editionID, Location: "p.1", ExtractedText: "本文中の図を参照。", Assets: []bookshelf.Asset{{Path: "figure.png", MIME: "image/png", Location: "p.1 図1"}}}
	edition := bookshelf.Edition{ID: editionID, Kind: bookshelf.SourcePDF, Work: bookshelf.Work{ID: "work-figure", Title: "A Figure"}, Units: []bookshelf.ReadingUnit{unit}}
	if err := library.RegisterEdition(ctx, "mio", edition); err != nil {
		t.Fatal(err)
	}
	// The catalog is built by the importer in production. This test supplies
	// its page image directly to isolate the runtime's checkpoint behavior.
	dir := filepath.Join(root, "editions", editionID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	metadata, err := json.Marshal(edition)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "edition.json"), metadata, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "figure.png"), []byte("figure bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	writer := &retryReadingWriter{}
	worker := &localReadingFixtureWorker{response: "池へと流れる様子が印象に残った。"}
	routine.workers = map[string]privateTaskWorker{"mio": worker}
	routine.bookReading = &bookReadingRuntime{library: library, ownerID: routine.ownerID, memory: writer, vision: bookshelfFigureAnalyzer{}, maxImageBytes: 1024}
	read := func() error {
		t.Helper()
		w, ok, err := routine.localReadingActivityWork(ctx, "mio", now)
		if err != nil || !ok {
			t.Fatalf("select figure: %v", err)
		}
		return w.Run(ctx, nil)
	}
	if err := read(); err == nil || !strings.Contains(err.Error(), "判読保留") || worker.calls != 0 {
		t.Fatalf("unread figure advanced: %v", err)
	}
	if _, err := library.GetNext(ctx, "mio", edition); err != nil {
		t.Fatalf("pending figure lost bookmark: %v", err)
	}
	routine.bookReading.vision = bookshelfFigureAnalyzer{legible: true}
	if err := read(); err != nil {
		t.Fatal(err)
	}
	if len(writer.records) != 1 || !strings.Contains(writer.records[0].FigureObservation, "小川から池へ") || worker.calls != 1 {
		t.Fatal("completed memory lost attributed figure observation")
	}
	if _, err := library.GetNext(ctx, "mio", edition); !errors.Is(err, io.EOF) {
		t.Fatalf("figure was not completed: %v", err)
	}
}
