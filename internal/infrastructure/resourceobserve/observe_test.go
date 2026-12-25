package resourceobserve

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCacheCoalescesAndDoesNotExtendObservationTime(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	r := New(func(context.Context) (Snapshot, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return Snapshot{GeneratedAt: "2026-12-24T23:30:00Z", Nodes: []Node{{ID: "207", Status: "オンライン"}}}, nil
	})
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, e := r.Read(context.Background())
			if e != nil || s.GeneratedAt != "2026-12-24T23:30:00Z" {
				t.Errorf("unexpected snapshot")
			}
		}()
	}
	<-started
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("observer called %d times", calls.Load())
	}
}
func TestPreviousValuesAreMarkedAndAttemptTimeChanges(t *testing.T) {
	oldTime := "2026-12-24T23:30:00Z"
	v := float64(44)
	old := Snapshot{Nodes: []Node{{ID: "205", Status: "オンライン", SampledAt: &oldTime, CPU: &v, LLMs: []LLM{{Name: "old"}}}}}
	next := Snapshot{Nodes: []Node{{ID: "205", Status: "取得不可・稼働不明", AttemptedAt: "2026-12-24T23:31:00Z", LLMs: []LLM{{Name: "new"}}}}}
	a := retainPrevious(next, old).Nodes[0]
	if a.Status != "未取得（前回値）" || a.AttemptedAt == oldTime || a.SampledAt == nil || *a.SampledAt != oldTime || a.CPU == nil || *a.CPU != 44 || a.LLMs[0].Name != "new" {
		t.Fatal("stale data incorrectly labeled")
	}
}
func TestObserverEmbeddedUnregisteredAndPrivateConfig(t *testing.T) {
	if _, err := os.Stat("/usr/bin/python3"); err != nil {
		t.Skip("existing Python runtime unavailable")
	}
	path := filepath.Join(t.TempDir(), "owner.json")
	if err := os.WriteFile(path, []byte(`{"nodes":[{"id":"201","kind":"host-key-unconfirmed"},{"id":"202","kind":"unregistered"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	f := ObserveOwnerConfig(path)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := f(ctx)
	if err != nil || len(s.Nodes) != 2 || s.Nodes[0].Status != "ホスト鍵確認待ち" || s.Nodes[1].CPU != nil {
		t.Fatalf("private config embedded read: %v", err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = f(ctx); err == nil {
		t.Fatal("accepted non-private config")
	}
}
func TestSnapshotRejectsUnknownFieldsAndKeepsNullZero(t *testing.T) {
	v, err := decodeSnapshot([]byte(`{"generated_at":"2026-12-25T00:00:00Z","nodes":[{"id":"0","cpu_pct":0},{"id":"1","cpu_pct":null}]}`))
	if err != nil || v.Nodes[0].CPU == nil || *v.Nodes[0].CPU != 0 || v.Nodes[1].CPU != nil {
		t.Fatal("null and zero confused")
	}
	if _, err := decodeSnapshot([]byte(`{"generated_at":"2026-12-25T00:00:00Z","nodes":[{"id":"0","private_key":"x"}]}`)); err == nil {
		t.Fatal("unexpected field accepted")
	}
	if _, err = json.Marshal(v); err != nil {
		t.Fatal(err)
	}
}
