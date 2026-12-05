package bookshelf

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEmbeddedAozoraAndReaderScopedCheckpoint(t *testing.T) {
	ctx := context.Background()
	service, err := NewService(Config{BookshelfDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	edition, err := service.ImportAozoraStandard(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if edition.Work.Title != "注文の多い料理店" || edition.Work.Author != "宮沢 賢治" || len(edition.Units) == 0 {
		t.Fatalf("unexpected edition: title=%q units=%d", edition.Work.Title, len(edition.Units))
	}
	if edition.Bibliography["底本"] != "注文の多い料理店" || len(edition.SourceNotes) < 3 {
		t.Fatalf("edition bibliography/source terms missing: %+v", edition)
	}
	t.Logf("imported %d reading units", len(edition.Units))
	if _, err := os.Stat(edition.OriginalPath); err != nil {
		t.Fatalf("original source missing: %v", err)
	}
	if err := service.RegisterEdition(ctx, "reader-a", edition); err != nil {
		t.Fatal(err)
	}
	if err := service.RegisterEdition(ctx, "reader-b", edition); err != nil {
		t.Fatal(err)
	}
	unit, err := service.GetNext(ctx, "reader-a", edition)
	if err != nil {
		t.Fatal(err)
	}
	if unit.ExtractedText == "" {
		t.Fatal("reading unit has no extracted text")
	}
	if _, err := service.GetNext(ctx, "reader-a", edition); err != nil {
		t.Fatalf("read should not move checkpoint: %v", err)
	}
	if _, err := service.RecordReflection(ctx, "reader-a", edition.ID, unit.ID, "task-1", "印象に残った"); err != nil {
		t.Fatal(err)
	}
	result, err := service.Commit(ctx, CommitRequest{ReaderID: "reader-a", EditionID: edition.ID, UnitID: unit.ID, TaskID: "task-1", IdempotencyKey: "stable-unit"})
	if err != nil {
		t.Fatal(err)
	}
	if result.State.Cursor != 1 {
		t.Fatalf("cursor=%d, want 1", result.State.Cursor)
	}
	duplicate, err := service.Commit(ctx, CommitRequest{ReaderID: "reader-a", EditionID: edition.ID, UnitID: unit.ID, TaskID: "new-run", IdempotencyKey: "retry"})
	if err != nil || !duplicate.Duplicate {
		t.Fatalf("unit retry should deduplicate: result=%+v err=%v", duplicate, err)
	}
	other, err := service.GetNext(ctx, "reader-b", edition)
	if err != nil || other.ID != unit.ID {
		t.Fatalf("reader progress leaked: unit=%+v err=%v", other, err)
	}
	reflections, err := service.Reflections(ctx, "reader-a", edition.ID)
	if err != nil || len(reflections) != 1 || reflections[0].Text != "印象に残った" {
		t.Fatalf("reflection not retained: %+v err=%v", reflections, err)
	}
	if _, err := service.GetNext(ctx, "reader-a", edition); err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}

type aozoraTestTransport struct {
	failFirst bool
	requests  int
}

func (t *aozoraTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.requests++
	status := http.StatusOK
	body := []byte("fake image bytes")
	if t.failFirst && t.requests == 1 {
		status = http.StatusServiceUnavailable
		body = []byte("retry")
	}
	return &http.Response{StatusCode: status, Status: fmt.Sprintf("%d", status), Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(body))), Request: req}, nil
}

func TestAozoraFiguresRetryAndParagraphChunking(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	transport := &aozoraTestTransport{failFirst: true}
	service, err := NewService(Config{BookshelfDir: root, HTTPClient: &http.Client{Transport: transport}})
	if err != nil {
		t.Fatal(err)
	}
	paragraph := strings.Repeat("この段落を読み進めます。", 70)
	html := []byte(`<div class="main_text"><p>` + paragraph + `<img src="figure.png" alt="模式図"></p><p>` + paragraph + `</p><p>` + paragraph + `</p></div>`)
	edition, err := service.importBytes(ctx, SourceAozora, "work.html", html, "https://www.aozora.gr.jp/cards/000001/files/work.html", Work{Title: "work"}, "https://www.aozora.gr.jp/cards/000001/card.html")
	if err != nil {
		t.Fatal(err)
	}
	if edition.Units[0].Status != "asset_unavailable" || len(edition.Units[0].Assets) != 1 || edition.Units[0].Assets[0].Path != "" {
		t.Fatalf("failed image must remain unresolved: %+v", edition.Units[0])
	}
	if _, err := os.Stat(filepath.Join(root, "editions", edition.ID, "edition.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("incomplete edition must not be cached: %v", err)
	}
	retried, err := service.importBytes(ctx, SourceAozora, "work.html", html, "https://www.aozora.gr.jp/cards/000001/files/work.html", Work{Title: "work"}, "https://www.aozora.gr.jp/cards/000001/card.html")
	if err != nil {
		t.Fatal(err)
	}
	if retried.Units[0].Assets[0].Path == "" {
		t.Fatal("image retry did not populate asset path")
	}
	image, err := service.ReadAsset(ctx, retried.ID, retried.Units[0].Assets[0].Path, 1<<20)
	if err != nil || string(image) != "fake image bytes" {
		t.Fatalf("image read: %q err=%v", image, err)
	}
	for _, unit := range retried.Units {
		count := utf8.RuneCountInString(unit.ExtractedText)
		if count > 1800 {
			t.Fatalf("Aozora unit exceeds 1800 runes: %d", count)
		}
	}
	if len(retried.Units) >= 3 {
		t.Fatalf("paragraphs were not grouped into reading-sized units: %d", len(retried.Units))
	}
}

func TestEPUBSpineKeepsEmptyItemsAndImages(t *testing.T) {
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	longChapter := strings.Repeat("長章本文。", 500)
	files := map[string]string{"META-INF/container.xml": `<container><rootfiles><rootfile full-path="OPS/book.opf"/></rootfiles></container>`, "OPS/book.opf": `<package xmlns:dc="http://purl.org/dc/elements/1.1/"><metadata><dc:title>正式な書名</dc:title><dc:creator>正式著者</dc:creator></metadata><manifest><item id="one" href="one.xhtml"/><item id="two" href="two.xhtml"/></manifest><spine><itemref idref="one"/><itemref idref="two"/></spine></package>`, "OPS/one.xhtml": `<html><body><p>本文その一<img src="images/map.png"/>` + longChapter + `</p></body></html>`, "OPS/two.xhtml": `<html><body></body></html>`}
	for name, value := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	image, err := zw.Create("OPS/images/map.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = image.Write([]byte("image fixture"))
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	service, err := NewService(Config{BookshelfDir: root})
	if err != nil {
		t.Fatal(err)
	}
	book := filepath.Join(root, "book.EPUB")
	if err = os.WriteFile(book, archive.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	edition, err := service.ImportFile(context.Background(), book)
	if err != nil {
		t.Fatal(err)
	}
	if edition.Work.Title != "正式な書名" || edition.Work.Author != "正式著者" {
		t.Fatalf("EPUB package metadata not used: %+v", edition.Work)
	}
	if len(edition.Units) < 3 || edition.Units[0].Location != "OPS/one.xhtml" || edition.Units[len(edition.Units)-1].Location != "OPS/two.xhtml" {
		t.Fatalf("spine order/items lost: %+v", edition.Units)
	}
	if len(edition.Units[0].Assets) != 1 || edition.Units[0].Assets[0].Path == "" {
		t.Fatalf("EPUB image omitted: %+v", edition.Units[0].Assets)
	}
	for _, unit := range edition.Units {
		if utf8.RuneCountInString(unit.ExtractedText) > 1800 {
			t.Fatalf("EPUB chunk exceeds limit: %d", utf8.RuneCountInString(unit.ExtractedText))
		}
	}
	if edition.Units[len(edition.Units)-1].Status != "empty_spine_item" {
		t.Fatalf("empty spine item must remain represented, got %q", edition.Units[len(edition.Units)-1].Status)
	}
}

func TestMissingEPUBFigureRemainsAnUncommittableUnit(t *testing.T) {
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	for name, value := range map[string]string{"META-INF/container.xml": `<container><rootfiles><rootfile full-path="book.opf"/></rootfiles></container>`, "book.opf": `<package><manifest><item id="chapter" href="chapter.xhtml"/></manifest><spine><itemref idref="chapter"/></spine></package>`, "chapter.xhtml": `<html><body><p>本文</p><img src="missing.png"/></body></html>`} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	service, err := NewService(Config{BookshelfDir: root})
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "figure.epub")
	if err = os.WriteFile(source, archive.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	edition, err := service.ImportFile(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	if len(edition.Units[0].Assets) != 1 || edition.Units[0].Status != "asset_unavailable" {
		t.Fatalf("missing image was not preserved: %+v", edition.Units[0])
	}
	if err := service.RegisterEdition(context.Background(), "reader", edition); err != nil {
		t.Fatal(err)
	}
	_, err = service.Commit(context.Background(), CommitRequest{ReaderID: "reader", EditionID: edition.ID, UnitID: edition.Units[0].ID, TaskID: "task", IdempotencyKey: "unit"})
	if !errors.Is(err, ErrAssetUnavailable) {
		t.Fatalf("unread figure must prevent commit: %v", err)
	}
}

func TestFolderRefreshContinuesPastCorruptBookAndListsBodyUnavailable(t *testing.T) {
	root := t.TempDir()
	service, err := NewService(Config{BookshelfDir: root})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "broken.epub"), []byte("bad zip"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "unavailable.kfx"), []byte("protected body"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "valid.epub"), makeMinimalEPUB(t), 0600); err != nil {
		t.Fatal(err)
	}
	editions, err := service.Refresh(context.Background(), "reader")
	if err != nil {
		t.Fatalf("single-file failures must not stop refresh: %v", err)
	}
	if len(editions) != 2 {
		t.Fatalf("valid/unavailable entries missing: %d", len(editions))
	}
	issues, err := service.ImportIssues(context.Background())
	if err != nil || len(issues) != 1 || issues[0].Path != "broken.epub" {
		t.Fatalf("broken file issue not recorded: %+v err=%v", issues, err)
	}
	states, err := service.List(context.Background(), "reader")
	if err != nil || len(states) != 2 {
		t.Fatalf("list should continue: count=%d err=%v", len(states), err)
	}
	for _, state := range states {
		if state.Edition.Availability == "body_unavailable" && state.Status == "completed" {
			t.Fatal("empty body was marked completed")
		}
	}
}

func makeMinimalEPUB(t *testing.T) []byte {
	t.Helper()
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	for name, value := range map[string]string{"META-INF/container.xml": `<container><rootfiles><rootfile full-path="OPS/book.opf"/></rootfiles></container>`, "OPS/book.opf": `<package><manifest><item id="one" href="one.xhtml"/></manifest><spine><itemref idref="one"/></spine></package>`, "OPS/one.xhtml": `<html><body><p>短い本文</p></body></html>`} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

func TestAozoraRubyAndBreaksArePreservedAsText(t *testing.T) {
	html := []byte(`<div class="main_text"><h1>題</h1><p>親<ruby>字<rt>おやじ</rt></ruby><br />続き</p></div>`)
	units, err := aozoraUnits(html, "edition")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(func() []string {
		v := make([]string, 0, len(units))
		for _, u := range units {
			v = append(v, u.ExtractedText)
		}
		return v
	}(), "\n")
	if !strings.Contains(joined, "親") || !strings.Contains(joined, "字") || strings.Contains(joined, "おやじ") || !strings.Contains(joined, "続き") {
		t.Fatalf("ruby/base text handling unexpected: %q", joined)
	}
	foundRuby := false
	for _, unit := range units {
		for _, block := range unit.Blocks {
			if block.Text == "字" && block.Ruby == "おやじ" {
				foundRuby = true
			}
		}
	}
	if !foundRuby {
		t.Fatalf("ruby annotation not preserved: %+v", units)
	}
}

func TestImportFileRejectsSymlinkEscapeAndReadAssetIsBounded(t *testing.T) {
	root := t.TempDir()
	service, err := NewService(Config{BookshelfDir: root})
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "book.epub")
	if err := os.WriteFile(outside, []byte("not epub"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "linked.epub")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := service.ImportFile(context.Background(), link); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected symlink escape rejection, got %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "editions", "edition"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "editions", "edition", "asset"), []byte("012345"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ReadAsset(context.Background(), "edition", "asset", 4); err == nil {
		t.Fatal("oversized asset read was accepted")
	}
}
