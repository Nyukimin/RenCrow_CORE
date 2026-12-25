package resourceobserve

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProgressShowsFastNodeBeforeSlowOne(t *testing.T) {
	fast := make(chan struct{})
	release := make(chan struct{})
	calls := 0
	r := NewProgressReader(func(ctx context.Context, temps bool, pub func(streamEvent)) error {
		calls++
		pub(streamEvent{Type: "manifest", Nodes: []Node{{ID: "201", Status: "取得中"}, {ID: "202", Status: "取得中"}}})
		pub(streamEvent{Type: "node", Node: &Node{ID: "201", Status: "オンライン"}})
		close(fast)
		<-release
		pub(streamEvent{Type: "node", Node: &Node{ID: "202", Status: "オンライン"}})
		return nil
	})
	ctx := context.Background()
	snap, _ := r.Read(ctx)
	if !snap.Pending {
		t.Fatal("initial call did not start")
	}
	<-fast
	snap, _ = r.Read(ctx)
	if !snap.Pending || len(snap.Nodes) != 2 || snap.Nodes[0].Status != "オンライン" || snap.Nodes[1].Status != "取得中" {
		t.Fatalf("fast result not published: %+v", snap)
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		snap, _ = r.Read(ctx)
		if !snap.Pending {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if snap.Pending || snap.Nodes[1].Status != "オンライン" || calls != 1 {
		t.Fatal("slow result/coalescing failed")
	}
}
func TestProgressDiskTemperatureIsIndependentAndIdentityChecked(t *testing.T) {
	sz := float64(4000)
	tmp := 54.
	other := 25.
	r := NewProgressReader(nil)
	r.publish(streamEvent{Type: "manifest", Nodes: []Node{{ID: "201", Status: "取得中"}}})
	r.publish(streamEvent{Type: "node", Node: &Node{ID: "201", Status: "オンライン", Disks: []Disk{{Name: "Physical 1", Model: "same model", Bus: "USB", Total: &sz}, {Name: "Physical 2", Model: "different", Bus: "USB", Total: &sz}}}})
	r.publish(streamEvent{Type: "temperature", NodeID: "201", SampledAt: "2026-12-25T04:20:00Z", Values: []Disk{{Name: "Physical 1", Model: "same model", Bus: "USB", Total: &sz, Temperature: &tmp}, {Name: "Physical 2", Model: "wrong disk", Bus: "USB", Total: &sz, Temperature: &other}}})
	d := r.last.Nodes[0].Disks
	if d[0].Temperature == nil || *d[0].Temperature != 54 || d[0].TemperatureSampledAt == nil || d[1].Temperature != nil {
		t.Fatal("incorrect disk mapping")
	}
	// Later base sampling cannot turn prior sensor time into a current value.
	r.publish(streamEvent{Type: "node", Node: &Node{ID: "201", Status: "オンライン", Disks: []Disk{{Name: "Physical 1", Model: "same model", Bus: "USB", Total: &sz}}}})
	d = r.last.Nodes[0].Disks
	if d[0].Temperature == nil || *d[0].TemperatureSampledAt != "2026-12-25T04:20:00Z" {
		t.Fatal("sensor timestamp lost")
	}
}
func TestProgressEmbeddedReadOnlyManifest(t *testing.T) {
	if _, err := os.Stat("/usr/bin/python3"); err != nil {
		t.Skip("existing Python runtime unavailable")
	}
	p := filepath.Join(t.TempDir(), "owner.json")
	if err := os.WriteFile(p, []byte(`{"nodes":[{"id":"201","kind":"host-key-unconfirmed"},{"id":"202","kind":"unregistered"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	n := 0
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := ObserveOwnerConfigStream(p)(ctx, true, func(e streamEvent) {
		n++
		if e.Type == "temperature" {
			t.Error("unregistered node ran disk sensor")
		}
	})
	if err != nil || n != 3 {
		t.Fatalf("stream event count %d err %v", n, err)
	}
}
