package resourceobserve

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestChronoHistoryDoesNotFillMissingSecondsOrRepeatCachedValue(t *testing.T) {
	now := time.Date(2026, 12, 25, 7, 0, 0, 0, time.UTC)
	r := NewProgressReader(nil)
	r.now = func() time.Time { return now }
	r.lastFinished = now // no live collection from Read
	r.publish(streamEvent{Type: "manifest", Nodes: []Node{{ID: "201", Status: "取得中"}, {ID: "202", Status: "取得中"}}})
	a := now.Format(time.RFC3339Nano)
	cpu := 0.0
	r.publish(streamEvent{Type: "node", Node: &Node{ID: "201", Status: "オンライン", SampledAt: &a, CPU: &cpu}})
	now = now.Add(4 * time.Second)
	r.lastFinished = now
	for i := 0; i < 5; i++ {
		if _, err := r.Read(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	a2 := now.Format(time.RFC3339Nano)
	cpu2 := 20.0
	r.publish(streamEvent{Type: "node", Node: &Node{ID: "202", Status: "オンライン", SampledAt: &a2, CPU: &cpu2}})
	r.publish(streamEvent{Type: "node", Node: &Node{ID: "201", Status: "取得不可・稼働不明", AttemptedAt: a2}})
	snap, _ := r.Read(context.Background())
	raw, _ := json.Marshal(snap)
	var decoded struct {
		History []struct {
			ID      string `json:"id"`
			Samples []struct {
				At  string   `json:"at"`
				CPU *float64 `json:"cpu_pct"`
			} `json:"samples"`
		} `json:"history"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.History) != 2 {
		t.Fatalf("actual all-node history absent: %s", raw)
	}
	for _, h := range decoded.History {
		if len(h.Samples) != 1 {
			t.Fatalf("cache/failed probe produced fake points for %s: %+v", h.ID, h.Samples)
		}
		p := h.Samples[0]
		if h.ID == "201" && (p.At != a || p.CPU == nil || *p.CPU != 0) {
			t.Fatalf("real zero/timestamp lost %+v", p)
		}
	}
	now = now.Add(61 * time.Second)
	r.lastFinished = now
	expired, _ := r.Read(context.Background())
	raw, _ = json.Marshal(expired)
	decoded.History = nil
	_ = json.Unmarshal(raw, &decoded)
	for _, h := range decoded.History {
		if len(h.Samples) > 0 {
			t.Fatal("expired sample retained")
		}
	}
}

func TestChronoHistoryKeepsIndependentLLMAndPrunesRevokedNode(t *testing.T) {
	now := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	r := NewProgressReader(nil)
	r.now = func() time.Time { return now }
	r.publish(streamEvent{Type: "manifest", Nodes: []Node{{ID: "205", Status: "取得中"}, {ID: "206", Status: "取得中"}}})
	at := now.Format(time.RFC3339Nano)
	v := 28.5
	r.publish(streamEvent{Type: "node", Node: &Node{ID: "205", Status: "取得不可・稼働不明", LLMs: []LLM{{Name: "test model", Status: "生成中", SampledAt: at, Decode: &v}}}})
	h := r.historySnapshot(now)
	if len(h) != 1 || len(h[0].Samples) != 1 || h[0].Samples[0].CPU != nil || len(h[0].Samples[0].LLMs) != 1 {
		t.Fatalf("independent LLM not preserved: %+v", h)
	}
	r.publish(streamEvent{Type: "manifest", Nodes: []Node{{ID: "206", Status: "取得中"}}})
	if len(r.historySnapshot(now)) != 0 {
		t.Fatal("revoked node history leaked")
	}
}

func TestChronoBackgroundCollectionIsIndependentOfBrowserPause(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan struct{}, 4)
	r := NewContinuousProgressReader(ctx, func(_ context.Context, _ bool, pub func(streamEvent)) error {
		pub(streamEvent{Type: "manifest", Nodes: []Node{}})
		finished <- struct{}{}
		return nil
	})
	if _, err := r.Read(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("first collection missing")
	}
	deadline := time.Now().Add(time.Second)
	for {
		r.mu.Lock()
		pending := r.last.Pending
		if !pending {
			r.lastFinished = time.Now().Add(-21 * time.Second)
		}
		r.mu.Unlock()
		if !pending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first collection stuck")
		}
		time.Sleep(time.Millisecond)
	}
	// No Read after initial request: simulates the user pausing all browsers.
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("background collection depended on continued UI polling")
	}
}
