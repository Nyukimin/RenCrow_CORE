package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite"
)

type bookmarkFailOnceStore struct {
	*l1sqlite.L1SQLiteStore
	fail bool
}

func (s *bookmarkFailOnceStore) SaveStagingItem(ctx context.Context, item l1sqlite.L1StagingItem) (*l1sqlite.L1StagingItem, error) {
	if s.fail && item.EventID == "x:333" {
		s.fail = false
		return nil, errors.New("fixture: interrupted before saving deepest post")
	}
	return s.L1SQLiteStore.SaveStagingItem(ctx, item)
}

type bookmarkEarlyCursorFixture struct {
	known map[string]bool
	calls int
}

func (p *bookmarkEarlyCursorFixture) Collect(ctx context.Context, dir string) error {
	p.calls++
	ids := []string{"111", "222", "333"}
	var records []map[string]any
	for _, id := range ids {
		records = append(records, map[string]any{"domain": "general", "id": "x:" + id, "raw_text": "isolated fixture " + id, "source_id": "x:bookmarks_browser", "source_url": "https://x.com/fixture/status/" + id, "meta": map[string]any{"collection": "x_bookmark", "tweet_id": id}})
		if p.known[id] {
			break
		}
	}
	proc := &fakeXBookmarkCollectionProcess{coreRecords: records, report: map[string]any{"status": "completed", "collected_count": len(records)}}
	if e := proc.Collect(ctx, dir); e != nil {
		return e
	}
	// Models the production sidecar handoff: exports ready, its cursor committed,
	// but no CORE import acknowledgement yet. No actual browser or account.
	for _, v := range records {
		p.known[v["id"].(string)[2:]] = true
	}
	return nil
}
func TestXBookmarkOwnerRetryMustRecoverDeepestRecord(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "l1.db")
	exports := filepath.Join(dir, "exports")
	store, e := l1sqlite.NewL1SQLiteStore(path)
	if e != nil {
		t.Fatal(e)
	}
	p := &bookmarkEarlyCursorFixture{known: map[string]bool{}}
	first := newXBookmarkHeartbeatRunner(p, &bookmarkFailOnceStore{L1SQLiteStore: store, fail: true}, exports)
	if _, e = first.Collect(ctx); e == nil {
		store.Close()
		t.Fatal("fixture must fail on 333")
	}
	if _, e = os.Stat(filepath.Join(exports, xBookmarkCursorName)); !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("cursor advanced before owner accepted the export: %v", e)
	}
	store.Close()
	store, e = l1sqlite.NewL1SQLiteStore(path)
	if e != nil {
		t.Fatal(e)
	}
	defer store.Close()
	retry := newXBookmarkHeartbeatRunner(p, store, exports)
	if _, e = retry.Collect(ctx); e != nil {
		t.Fatal(e)
	}
	if p.calls != 1 {
		t.Fatalf("recovery must replay before another browser run, calls=%d", p.calls)
	}
	cursor, e := readXBookmarkCursor(filepath.Join(exports, xBookmarkCursorName))
	if e != nil || !strings.Contains(string(cursor), "333") {
		t.Fatalf("cursor not published after readback: %v", e)
	}
	page, e := store.XBookmarkStagingPage(ctx, l1sqlite.L1XBookmarkViewQuery{Limit: 10})
	if e != nil {
		t.Fatal(e)
	}
	hits := map[string]int{}
	for _, row := range page.Items {
		hits[row.EventID]++
	}
	for _, id := range []string{"x:111", "x:222", "x:333"} {
		if hits[id] != 1 {
			t.Errorf("exactly once expected for %s; observed %v", id, hits)
		}
	}
}

type bookmarkStoppedBeforeReport struct{ calls int }

func (p *bookmarkStoppedBeforeReport) Collect(ctx context.Context, dir string) error {
	p.calls++
	if p.calls == 1 {
		if err := os.WriteFile(filepath.Join(dir, xBookmarkCursorName), []byte("{\"known_ids\":[\"111\"]}"), 0o600); err != nil {
			return err
		}
		return errors.New("collector stopped after private cursor, before report")
	}
	if _, err := os.Stat(filepath.Join(dir, xBookmarkCursorName)); !errors.Is(err, os.ErrNotExist) {
		return errors.New("incomplete run cursor leaked into a retry")
	}
	return (&bookmarkEarlyCursorFixture{known: map[string]bool{}}).Collect(ctx, dir)
}

func TestXBookmarkOwnerInterruptedSidecarNeverAdvancesCursor(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := l1sqlite.NewL1SQLiteStore(filepath.Join(dir, "l1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	exports := filepath.Join(dir, "exports")
	p := &bookmarkStoppedBeforeReport{}
	r := newXBookmarkHeartbeatRunner(p, store, exports)
	if _, err = r.Collect(ctx); err == nil {
		t.Fatal("expected sidecar interruption")
	}
	if _, err = os.Stat(filepath.Join(exports, xBookmarkCursorName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected committed cursor: %v", err)
	}
	got, err := newXBookmarkHeartbeatRunner(p, store, exports).Collect(ctx)
	if err != nil || got.Imported != 3 || p.calls != 2 {
		t.Fatalf("unexpected retry: %+v, calls=%d, error=%v", got, p.calls, err)
	}
}

type bookmarkInvisibleStore struct{ *l1sqlite.L1SQLiteStore }

func (s bookmarkInvisibleStore) FindStagingItemByNamespaceEventID(context.Context, string, string) (l1sqlite.L1StagingItem, bool, error) {
	return l1sqlite.L1StagingItem{}, false, nil
}

type bookmarkStaleReadbackStore struct{ *l1sqlite.L1SQLiteStore }

func (s bookmarkStaleReadbackStore) FindStagingItemByNamespaceEventID(ctx context.Context, namespace, eventID string) (l1sqlite.L1StagingItem, bool, error) {
	item, found, err := s.L1SQLiteStore.FindStagingItemByNamespaceEventID(ctx, namespace, eventID)
	if found {
		item.RawHash = "stale-body"
	}
	return item, found, err
}

func TestXBookmarkOwnerStaleBodyWithholdsCursor(t *testing.T) {
	dir := t.TempDir()
	store, err := l1sqlite.NewL1SQLiteStore(filepath.Join(dir, "l1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := filepath.Join(dir, "exports")
	p := &bookmarkEarlyCursorFixture{known: map[string]bool{}}
	if _, err = newXBookmarkHeartbeatRunner(p, bookmarkStaleReadbackStore{store}, root).Collect(context.Background()); err == nil {
		t.Fatal("matching ID with a stale body must not authorize the cursor")
	}
	if _, err = os.Stat(filepath.Join(root, xBookmarkCursorName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected committed cursor: %v", err)
	}
}

func TestXBookmarkOwnerReadbackFailureWithholdsCursor(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := l1sqlite.NewL1SQLiteStore(filepath.Join(dir, "l1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	exports := filepath.Join(dir, "exports")
	p := &bookmarkEarlyCursorFixture{known: map[string]bool{}}
	if _, err = newXBookmarkHeartbeatRunner(p, bookmarkInvisibleStore{store}, exports).Collect(ctx); err == nil ||
		!strings.Contains(err.Error(), "identity could not be verified") {
		t.Fatalf("expected readback failure: %v", err)
	}
	if _, err = os.Stat(filepath.Join(exports, xBookmarkCursorName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected committed cursor: %v", err)
	}
	if got, err := newXBookmarkHeartbeatRunner(p, store, exports).Collect(ctx); err != nil || got.Imported != 3 || p.calls != 1 {
		t.Fatalf("expected same export replay: %+v, calls=%d, error=%v", got, p.calls, err)
	}
}

func TestXBookmarkOwnerNextRunReadsCommittedCursor(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store, err := l1sqlite.NewL1SQLiteStore(filepath.Join(dir, "l1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root := filepath.Join(dir, "exports")
	source := &bookmarkEarlyCursorFixture{known: map[string]bool{}}
	if _, err = newXBookmarkHeartbeatRunner(source, store, root).Collect(ctx); err != nil {
		t.Fatal(err)
	}
	next := &bookmarkCursorSeedFixture{}
	if got, err := newXBookmarkHeartbeatRunner(next, store, root).Collect(ctx); err != nil || got.Imported != 0 {
		t.Fatalf("expected zero new rows after successful import: %+v %v", got, err)
	}
}

type bookmarkCursorSeedFixture struct{}

func (*bookmarkCursorSeedFixture) Collect(_ context.Context, run string) error {
	cursor, err := readXBookmarkCursor(filepath.Join(run, xBookmarkCursorName))
	if err != nil || !strings.Contains(string(cursor), "333") {
		return errors.New("missing committed cursor seed")
	}
	if err := os.WriteFile(filepath.Join(run, "rencrow_core.jsonl"), nil, 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(run, "report.json"), []byte("{\"status\":\"completed\",\"collected_count\":0}"), 0o600)
}
