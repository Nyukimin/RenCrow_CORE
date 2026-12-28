package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	knowledgeapp "github.com/Nyukimin/RenCrow_CORE/internal/application/knowledge"
	domainexecution "github.com/Nyukimin/RenCrow_CORE/internal/domain/execution"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite"
)

type fakeXBookmarkCollectionProcess struct {
	coreRecords []map[string]any
	report      map[string]any
	err         error
	outputDir   string
}

func TestXBookmarkHeartbeatRecordsSummaryFailureWithoutLosingBody(t *testing.T) {
	store, err := l1sqlite.NewL1SQLiteStore(filepath.Join(t.TempDir(), "l1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	body := strings.Repeat("外部記事の保存すべき本文です。", 30)
	process := &fakeXBookmarkCollectionProcess{
		coreRecords: []map[string]any{{"domain": "general", "id": "x:summary", "raw_text": "投稿の原文", "source_id": "x:bookmarks_browser", "meta": map[string]any{"collection": "x_bookmark", "references": []map[string]any{{"kind": "external_url", "url": "https://example.com/article", "capture_status": "content_fetched", "body_text": body}}}}},
		report:      map[string]any{"status": "completed", "collected_count": 1, "external_fetch_succeeded": 1},
	}
	runner := newXBookmarkHeartbeatRunner(process, store, filepath.Join(t.TempDir(), "exports"), knowledgeapp.NewExternalLinkSummarizer(nil, "shiro"))
	if _, err := runner.Collect(context.Background()); err != nil {
		t.Fatal(err)
	}
	items, err := store.RecentStagingItems(context.Background(), l1sqlite.L1StagingStatusPending, 10)
	if err != nil || len(items) != 1 {
		t.Fatalf("items=%d err=%v", len(items), err)
	}
	refs := items[0].Meta["references"].([]interface{})
	ref := refs[0].(map[string]interface{})
	if ref["body_text"] != body || ref["summary"] == nil || items[0].RawText != "投稿の原文" {
		t.Fatal("heartbeat must persist summary state and preserve both original bodies")
	}
}

func (p *fakeXBookmarkCollectionProcess) Collect(_ context.Context, outputDir string) error {
	p.outputDir = outputDir
	if p.err != nil {
		return p.err
	}
	ids := []string{}
	for _, record := range p.coreRecords {
		id, _ := record["id"].(string)
		id = strings.TrimPrefix(id, "x:")
		if id != "" && strings.IndexFunc(id, func(r rune) bool { return r < '0' || r > '9' }) < 0 {
			ids = append(ids, id)
		}
	}
	for name, value := range map[string]any{
		xBookmarkCursorName:  map[string]any{"known_ids": ids},
		"rencrow_core.jsonl": p.coreRecords,
		"report.json":        p.report,
	} {
		path := filepath.Join(outputDir, name)
		var data []byte
		if name == "rencrow_core.jsonl" {
			for _, record := range value.([]map[string]any) {
				line, _ := json.Marshal(record)
				data = append(data, append(line, '\n')...)
			}
		} else {
			data, _ = json.Marshal(value)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func TestXBookmarkHeartbeatRunnerCollectsAndImportsPendingRecords(t *testing.T) {
	store, err := l1sqlite.NewL1SQLiteStore(filepath.Join(t.TempDir(), "l1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	process := &fakeXBookmarkCollectionProcess{
		coreRecords: []map[string]any{
			{"domain": "general", "id": "x:1", "raw_text": "one", "source_id": "x:bookmarks_browser"},
			{"domain": "general", "id": "x:2", "raw_text": "two", "source_id": "x:bookmarks_browser"},
		},
		report: map[string]any{"status": "completed", "collected_count": 2, "external_fetch_succeeded": 1},
	}
	runner := newXBookmarkHeartbeatRunner(process, store, filepath.Join(t.TempDir(), "exports"))
	report, err := runner.Collect(context.Background())
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if report.Collected != 2 || report.Imported != 2 || report.ExternalFetched != 1 {
		t.Fatalf("report=%+v", report)
	}
	if process.outputDir == "" || filepath.Dir(process.outputDir) == process.outputDir {
		t.Fatalf("unique output directory was not provided: %q", process.outputDir)
	}
	items, err := store.RecentStagingItems(context.Background(), l1sqlite.L1StagingStatusPending, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("pending items=%d, want 2", len(items))
	}
	for _, item := range items {
		if item.SourceID != "x:bookmarks_browser" || item.ValidationStatus != l1sqlite.L1StagingStatusPending {
			t.Fatalf("unexpected staging item: %+v", item)
		}
	}
}

func TestXBookmarkHeartbeatRunnerDoesNotImportAfterCollectorFailure(t *testing.T) {
	store, err := l1sqlite.NewL1SQLiteStore(filepath.Join(t.TempDir(), "l1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	runner := newXBookmarkHeartbeatRunner(&fakeXBookmarkCollectionProcess{err: errors.New("browser unavailable")}, store, filepath.Join(t.TempDir(), "exports"))
	if _, err := runner.Collect(context.Background()); err == nil {
		t.Fatal("collector failure must be returned")
	}
	items, err := store.RecentStagingItems(context.Background(), l1sqlite.L1StagingStatusPending, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Fatalf("collector failure must not import records: %+v", items)
	}
}

func TestXBookmarkCLIArgsAreExplicitAndHeadless(t *testing.T) {
	got := xBookmarkCLIArgs("/safe/export/run-1", 100)
	want := []string{"--headless", "--output-dir", "/safe/export/run-1", "--state-file", filepath.Join("/safe/export/run-1", xBookmarkCursorName), "--max-scrolls", "100"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args=%q, want %q", got, want)
	}
}

type yieldAfterStagingStore struct {
	*l1sqlite.L1SQLiteStore
	stop chan struct{}
	once sync.Once
}

func (s *yieldAfterStagingStore) SaveStagingItem(ctx context.Context, item l1sqlite.L1StagingItem) (*l1sqlite.L1StagingItem, error) {
	saved, err := s.L1SQLiteStore.SaveStagingItem(ctx, item)
	if err == nil && saved != nil {
		s.once.Do(func() { close(s.stop) })
	}
	return saved, err
}

func TestXBookmarkCheckpointYieldRetainsCompletedExportAndStagedIdentity(t *testing.T) {
	base, err := l1sqlite.NewL1SQLiteStore(filepath.Join(t.TempDir(), "l1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	stop := make(chan struct{})
	store := &yieldAfterStagingStore{L1SQLiteStore: base, stop: stop}
	process := &fakeXBookmarkCollectionProcess{
		coreRecords: []map[string]any{
			{"domain": "general", "id": "x:1", "raw_text": "first synthetic item", "source_id": "x:bookmarks_browser"},
			{"domain": "general", "id": "x:2", "raw_text": "second synthetic item", "source_id": "x:bookmarks_browser"},
		},
		report: map[string]any{"status": "completed", "collected_count": 2},
	}
	root := filepath.Join(t.TempDir(), "exports")
	runner := newXBookmarkHeartbeatRunner(process, store, root)
	ctx := domainexecution.WithCheckpointYield(context.Background(), stop)
	report, err := runner.Collect(ctx)
	if !errors.Is(err, domainexecution.ErrCheckpointYield) || ctx.Err() != nil || report.Imported != 1 {
		t.Fatalf("not a durable staged yield: %+v err=%v", report, err)
	}
	first, found, err := base.FindStagingItemByNamespaceEventID(context.Background(), "kb:general", "x:1")
	if err != nil || !found {
		t.Fatal("first item not persisted")
	}
	if _, found, _ := base.FindStagingItemByNamespaceEventID(context.Background(), "kb:general", "x:2"); found {
		t.Fatal("second item started after checkpoint")
	}
	pending := process.outputDir
	if _, err := os.Stat(filepath.Join(pending, "report.json")); err != nil {
		t.Fatal("completed pending export not retained")
	}
	if _, err := os.Stat(filepath.Join(root, xBookmarkCursorName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("live cursor advanced before complete import")
	}
	report, err = runner.Collect(context.Background())
	if err != nil || report.Imported != 2 || process.outputDir != pending {
		t.Fatalf("resume regenerated browser export or lost item: %+v err=%v", report, err)
	}
	again, found, err := base.FindStagingItemByNamespaceEventID(context.Background(), "kb:general", "x:1")
	if err != nil || !found || again.ID != first.ID || again.RawHash != first.RawHash {
		t.Fatal("first durable identity changed on resume")
	}
	items, err := base.RecentStagingItems(context.Background(), l1sqlite.L1StagingStatusPending, 10)
	if err != nil || len(items) != 2 {
		t.Fatal("resume duplicated or lost staging record")
	}
	if _, err := os.Stat(filepath.Join(root, xBookmarkCursorName)); err != nil {
		t.Fatal("completed cursor not committed")
	}
}
