package agentheartbeat

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
)

func boolValue(v bool) *bool { return &v }
func installTestControl(t *testing.T, s *Scheduler, persist func(LiveControlState) error) {
	t.Helper()
	if persist == nil {
		persist = func(LiveControlState) error { return nil }
	}
	if err := s.InstallLiveControl(NewLiveControlState(), persist); err != nil {
		t.Fatal(err)
	}
}
func ownerSet(s *Scheduler, rev uint64, id, actor string, v bool) (LiveControlSnapshot, error) {
	return s.ApplyLiveControl(context.Background(), LiveControlCommand{ExpectedRevision: rev, RequestID: id, AgentID: actor, Enabled: boolValue(v)})
}
func waitLive(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !fn() {
		if time.Now().After(deadline) {
			t.Fatal("condition did not occur")
		}
		time.Sleep(time.Millisecond)
	}
}
func statusActor(t *testing.T, s *Scheduler, id string) LiveAgentStatus {
	t.Helper()
	for _, a := range s.LiveControlSnapshot().Agents {
		if a.ActorID == id {
			return a
		}
	}
	t.Fatal("actor absent")
	return LiveAgentStatus{}
}
func TestLiveActorOffPreservesAcceptedForegroundAndBlocksNewAdmission(t *testing.T) {
	s := New([]string{"a", "b"}, Sources{}, nil)
	installTestControl(t, s, nil)
	release, err := s.Acquire(context.Background(), "a", domaintask.PriorityNormal)
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan func(), 1)
	go func() {
		r, e := s.Acquire(context.Background(), "a", domaintask.PriorityHigh)
		if e == nil {
			accepted <- r
		}
	}()
	waitLive(t, func() bool { return statusActor(t, s, "a").AdmittedWaiters == 1 })
	v, err := ownerSet(s, 0, "off-1", "a", false)
	if err != nil || v.Revision != 1 || statusActor(t, s, "a").State != "draining" {
		t.Fatalf("%v %+v", err, v)
	}
	if _, e := s.Acquire(context.Background(), "a", domaintask.PriorityHigh); !errors.Is(e, ErrActorDisabled) {
		t.Fatalf("new work accepted %v", e)
	}
	if _, _, e := s.TryAcquire(context.Background(), "a", domaintask.PriorityLow); !errors.Is(e, ErrActorDisabled) {
		t.Fatalf("TryAcquire accepted %v", e)
	}
	if s.CanStartIdle("a") {
		t.Fatal("OFF idle")
	}
	other, e := s.Acquire(context.Background(), "b", domaintask.PriorityNormal)
	if e != nil {
		t.Fatal(e)
	}
	other()
	release()
	select {
	case r := <-accepted:
		r()
	case <-time.After(time.Second):
		t.Fatal("previously admitted foreground lost")
	}
	waitLive(t, func() bool { return statusActor(t, s, "a").State == "off" })
	v, err = ownerSet(s, 1, "on-1", "a", true)
	if err != nil || v.Revision != 2 {
		t.Fatal(err)
	}
	r, e := s.Acquire(context.Background(), "a", domaintask.PriorityHigh)
	if e != nil {
		t.Fatal(e)
	}
	r()
}
func TestLiveDrainStopsDeclaredCooperativeWorkOnlyAndBlocksDiscovery(t *testing.T) {
	stopA, ranB, finishB := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	var aSeen, bSeen atomic.Bool
	s := New([]string{"a", "b"}, Sources{Private: func(_ context.Context, id string) (Work, bool, error) {
		calls.Add(1)
		if id == "a" && !aSeen.Swap(true) {
			return Work{ID: "safe", Priority: domaintask.PriorityLow, CooperativeDrain: true, Run: func(_ context.Context, stop <-chan struct{}) error { <-stop; close(stopA); return nil }}, true, nil
		}
		if id == "b" && !bSeen.Swap(true) {
			return Work{ID: "regular", Priority: domaintask.PriorityNormal, Run: func(_ context.Context, stop <-chan struct{}) error {
				close(ranB)
				select {
				case <-stop:
					t.Error("unapproved work interrupted")
				case <-finishB:
				}
				return nil
			}}, true, nil
		}
		return Work{}, false, nil
	}}, nil)
	installTestControl(t, s, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Start(ctx)
	select {
	case <-ranB:
	case <-time.After(time.Second):
		t.Fatal("b not started")
	}
	waitLive(t, func() bool { return statusActor(t, s, "a").Active })
	state, err := s.ApplyLiveControl(context.Background(), LiveControlCommand{ExpectedRevision: 0, RequestID: "drain", AutonomousDrain: boolValue(true)})
	if err != nil || !state.AutonomousDrain {
		t.Fatal(err)
	}
	select {
	case <-stopA:
	case <-time.After(time.Second):
		t.Fatal("safe boundary not signalled")
	}
	if !statusActor(t, s, "b").Active {
		t.Fatal("regular work lost")
	}
	r, e := s.Acquire(context.Background(), "a", domaintask.PriorityHigh)
	if e != nil {
		t.Fatalf("user foreground blocked by autonomous drain: %v", e)
	}
	r()
	close(finishB)
	waitLive(t, func() bool { return s.LiveControlSnapshot().AutonomousDrained })
	before := calls.Load()
	s.Tick(ctx)
	time.Sleep(25 * time.Millisecond)
	if calls.Load() != before {
		t.Fatal("new autonomous discovery during drain")
	}
	_, err = s.ApplyLiveControl(context.Background(), LiveControlCommand{ExpectedRevision: 1, RequestID: "resume", AutonomousDrain: boolValue(false)})
	if err != nil {
		t.Fatal(err)
	}
	waitLive(t, func() bool { return calls.Load() > before })
}
func TestLiveControlCASPersistenceAndIdempotency(t *testing.T) {
	var saved LiveControlState
	writes := 0
	fail := false
	s := New([]string{"a"}, Sources{}, nil)
	installTestControl(t, s, func(v LiveControlState) error {
		if fail {
			return errors.New("fixture")
		}
		saved = v
		writes++
		return nil
	})
	v, e := ownerSet(s, 0, "req", "a", false)
	if e != nil || writes != 1 || saved.Agents["a"] {
		t.Fatal(e)
	}
	same, e := ownerSet(s, 0, "req", "a", false)
	if e != nil || same.Revision != v.Revision || writes != 1 {
		t.Fatalf("idempotency %v %+v", e, same)
	}
	if _, e = ownerSet(s, 0, "req", "a", true); !errors.Is(e, ErrLiveControlConflict) {
		t.Fatal(e)
	}
	if _, e = ownerSet(s, 0, "other", "a", true); !errors.Is(e, ErrLiveControlConflict) {
		t.Fatal(e)
	}
	fail = true
	if _, e = ownerSet(s, 1, "fail", "a", true); !errors.Is(e, ErrLiveControlUnavailable) {
		t.Fatal(e)
	}
	if statusActor(t, s, "a").Enabled || writes != 1 {
		t.Fatal("failed persistence mutated live state")
	}
	restarted := New([]string{"a"}, Sources{}, nil)
	if e = restarted.InstallLiveControl(saved, func(LiveControlState) error { return nil }); e != nil {
		t.Fatal(e)
	}
	if statusActor(t, restarted, "a").Enabled {
		t.Fatal("restart lost OFF")
	}
}
func TestLiveControlUnknownCommitFailsClosedAndLegacyOn(t *testing.T) {
	s := New([]string{"a"}, Sources{PausedActors: map[string]struct{}{"a": {}}}, nil)
	installTestControl(t, s, func(v LiveControlState) error {
		if v.Revision == 2 {
			return ErrLiveControlCommitUnknown
		}
		return nil
	})
	if !s.AutomaticPaused("a") {
		t.Fatal("legacy pause lost")
	}
	if _, e := ownerSet(s, 0, "enable", "a", true); e != nil {
		t.Fatal(e)
	}
	if s.AutomaticPaused("a") {
		t.Fatal("explicit ON did not override legacy pause")
	}
	if _, e := ownerSet(s, 1, "maybe", "a", false); !errors.Is(e, ErrLiveControlUnavailable) {
		t.Fatal(e)
	}
	if s.LiveControlSnapshot().Available || !s.AutomaticPaused("a") {
		t.Fatal("uncertain durable state reopened work")
	}
	if _, e := s.Acquire(context.Background(), "a", domaintask.PriorityHigh); !errors.Is(e, ErrActorDisabled) {
		t.Fatal(e)
	}
}
func TestLiveControlInvalidRequestsAndGameAdmission(t *testing.T) {
	s := New([]string{"mio", "shiro"}, Sources{}, nil)
	installTestControl(t, s, nil)
	if _, e := ownerSet(s, 0, "unknown", "x", false); !errors.Is(e, ErrUnknownActor) {
		t.Fatal(e)
	}
	if _, e := s.ApplyLiveControl(context.Background(), LiveControlCommand{ExpectedRevision: 0, RequestID: "ambiguous", Enabled: boolValue(true), AgentID: "mio", AutonomousDrain: boolValue(true)}); !errors.Is(e, ErrLiveControlInvalid) {
		t.Fatal(e)
	}
	if _, e := ownerSet(s, 0, "off", "shiro", false); e != nil {
		t.Fatal(e)
	}
	if ok, e := s.CanLaunchLegacyGame([]string{"mio", "shiro"}); ok || !errors.Is(e, ErrActorPaused) {
		t.Fatalf("new game admitted: %v %v", ok, e)
	}
}
