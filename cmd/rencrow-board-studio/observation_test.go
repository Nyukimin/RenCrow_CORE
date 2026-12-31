package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestObservationReaderCoalescesPendingAndNeverRestamps(t *testing.T) {
	var calls atomic.Int32
	gate := make(chan struct{})
	observed := time.Now().UTC().Add(-time.Second)
	r := newObservationReader(func(ctx context.Context) (studioSnapshot, bool) {
		calls.Add(1)
		select {
		case <-gate:
			return studioSnapshot{ID: "slow-observed", Observed: observed, SourceHealth: map[string]string{"CORE": "ready", "agent_work": "ready"}}, true
		case <-ctx.Done():
			return studioSnapshot{}, false
		}
	})
	r.budget, r.wait, r.reuse = time.Second, 10*time.Millisecond, time.Minute
	const key = "fixture-observation-key"
	mux := observationHandler(r, []byte(key))
	call := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18804/snapshot", nil)
		req.RemoteAddr = "127.0.0.1:12345"
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	if got := call(""); got.Code != http.StatusUnauthorized || calls.Load() != 0 {
		t.Fatal("unauthorized caller triggered observation")
	}
	var group sync.WaitGroup
	for range 24 {
		group.Add(1)
		go func() {
			defer group.Done()
			got := call(key)
			if got.Code != http.StatusAccepted {
				t.Errorf("slow read status=%d want pending", got.Code)
			}
			var body map[string]string
			if json.Unmarshal(got.Body.Bytes(), &body) != nil || body["error"] != "studio_observing" {
				t.Error("pending returned observation data")
			}
		}()
	}
	group.Wait()
	if calls.Load() != 1 {
		t.Fatalf("24 clients started %d observations", calls.Load())
	}
	close(gate)
	deadline := time.Now().Add(time.Second)
	for {
		got := call(key)
		if got.Code == http.StatusOK {
			var v studioSnapshot
			if json.Unmarshal(got.Body.Bytes(), &v) != nil || v.ID != "slow-observed" || !v.Observed.Equal(observed) {
				t.Fatal("slow result lost source observation identity or timestamp")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("slow observation never returned")
		}
	}
	for range 10 {
		if got := call(key); got.Code != 200 {
			t.Fatalf("reuse status=%d", got.Code)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("fresh shared result was read repeatedly")
	}
}

func TestObservationReaderDeadlineFailureRecoveryAndCanceledCaller(t *testing.T) {
	var calls atomic.Int32
	var healthy atomic.Bool
	first := make(chan struct{})
	r := newObservationReader(func(ctx context.Context) (studioSnapshot, bool) {
		n := calls.Add(1)
		if n == 1 {
			close(first)
		}
		if !healthy.Load() {
			<-ctx.Done()
			return studioSnapshot{}, false
		}
		return studioSnapshot{ID: "recovered", Observed: time.Now().UTC()}, true
	})
	r.budget, r.wait, r.reuse, r.retry = 70*time.Millisecond, 5*time.Millisecond, 300*time.Millisecond, 25*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	if _, status := r.observe(ctx); status != observationPending {
		t.Fatal("slow source must be pending")
	}
	<-first
	cancel() // not the shared observation's cancellation
	if _, status := r.observe(context.Background()); status != observationPending || calls.Load() != 1 {
		t.Fatal("canceled waiter aborted or duplicated shared observation")
	}
	waitFor := func(state observationState) studioSnapshot {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			v, s := r.observe(context.Background())
			if s == state {
				return v
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatalf("observation state %v never returned", state)
		return studioSnapshot{}
	}
	if v := waitFor(observationUnavailable); v.ID != "" {
		t.Fatal("complete source failure returned an old healthy observation")
	}
	healthy.Store(true)
	if v := waitFor(observationAvailable); v.ID != "recovered" || calls.Load() != 2 {
		t.Fatal("recovery did not use a new bounded observation")
	}
	// Force an expired cache: the next outage is a new observation, and the
	// prior successful record must never be returned as a fresh success.
	r.mu.Lock()
	r.latest.finished = time.Now().Add(-time.Second)
	r.mu.Unlock()
	healthy.Store(false)
	if v, state := r.observe(context.Background()); state != observationPending || v.ID != "" {
		t.Fatal("expired healthy snapshot mistaken for new observation")
	}
	if v := waitFor(observationUnavailable); v.ID != "" {
		t.Fatal("expired healthy state leaked after failure")
	}
}

func TestObservationReaderRealHTTPPartialDisconnectAndRecovery(t *testing.T) {
	const ownerToken = "fixture-owner-only"
	var mode atomic.Int32
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		if req.URL.Path == agentWorkEndpoint {
			if req.Header.Get("Authorization") != "Bearer "+ownerToken {
				t.Error("owner token missing")
			}
		} else if req.Header.Get("Authorization") != "" {
			t.Error("owner token forwarded outside dedicated route")
		}
		if mode.Load() == 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		switch req.URL.Path {
		case "/viewer/agents":
			_, _ = w.Write([]byte(`{"agents":[]}`))
		case "/viewer/tasks":
			select {
			case <-time.After(55 * time.Millisecond):
			case <-req.Context().Done():
				return
			}
			_, _ = w.Write([]byte(`{"items":[]}`))
		case "/viewer/workstreams":
			_, _ = w.Write([]byte(`{"workstreams":[],"goals":[],"artifacts":[]}`))
		case "/viewer/atlas":
			_, _ = w.Write([]byte(`{"current":[],"pipeline":[],"backlog":[]}`))
		case agentWorkEndpoint:
			select {
			case <-time.After(90 * time.Millisecond):
			case <-req.Context().Done():
				return
			}
			if mode.Load() == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			actors := make([]map[string]any, 0, 8)
			for _, id := range canonicalActorIDs {
				actors = append(actors, map[string]any{"actor_id": id, "heartbeat_state": "waiting",
					"availability":  map[string]string{"heartbeat": "available", "tasks": "available", "run_queue": "available", "board_inbox": "available", "foreground_waiters": "available"},
					"current_tasks": []any{}, "waiting_queue": []any{}, "board_inbox_queue": []any{},
					"foreground_waiters": map[string]any{"count": 0, "items": []any{}}, "queue_completeness": "complete"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"actors": actors, "observed_at": time.Now().UTC()})
		default:
			t.Error("unexpected viewer route")
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	origin, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	src := source{viewer: origin, client: upstream.Client(), ownerToken: []byte(ownerToken)}
	r := newObservationReader(src.snapshot)
	r.budget, r.wait, r.reuse, r.retry = 500*time.Millisecond, 12*time.Millisecond, time.Minute, time.Minute
	expire := func() {
		r.mu.Lock()
		if r.latest != nil {
			r.latest.finished = time.Now().Add(-2 * time.Minute)
		}
		r.mu.Unlock()
	}
	wait := func(want observationState) studioSnapshot {
		t.Helper()
		end := time.Now().Add(time.Second)
		for time.Now().Before(end) {
			v, state := r.observe(context.Background())
			if state == want {
				return v
			}
			if state != observationPending {
				t.Fatalf("state %v, want %v", state, want)
			}
		}
		t.Fatal("observation deadline")
		return studioSnapshot{}
	}
	// Cold delay is longer than request wait, but shorter than the source budget.
	if _, state := r.observe(context.Background()); state != observationPending {
		t.Fatal("slow HTTP is not disconnection")
	}
	got := wait(observationAvailable)
	if got.SourceHealth["agent_work"] != "ready" || got.SourceHealth["task_stack"] != "ready" || len(got.Agents) != 8 || got.AgentWorkObservedAt == nil || calls.Load() != 5 {
		t.Fatalf("slow complete projection incorrectly unavailable: %v", got.SourceHealth)
	}
	mode.Store(1)
	expire()
	partial := wait(observationAvailable)
	if partial.SourceHealth["agent_work"] != "unavailable" || partial.AgentWorkObservedAt != nil || partial.SourceHealth["task_stack"] != "ready" {
		t.Fatal("partial upstream failure falsely healthy")
	}
	mode.Store(2)
	expire()
	if failed := wait(observationUnavailable); failed.ID != "" {
		t.Fatal("complete disconnect returned previous successful snapshot")
	}
	mode.Store(0)
	expire()
	restored := wait(observationAvailable)
	if restored.SourceHealth["agent_work"] != "ready" || restored.AgentWorkObservedAt == nil || calls.Load() != 20 {
		t.Fatal("four bounded projections did not recover exactly")
	}
}
