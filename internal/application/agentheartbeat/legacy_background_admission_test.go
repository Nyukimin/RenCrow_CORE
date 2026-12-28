package agentheartbeat

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
)

func TestLegacyBackgroundDoesNotLeapfrogBoardAtStartup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var done atomic.Bool
	executed := make(chan struct{})
	s := New([]string{"shiro"}, Sources{Board: func(context.Context, string) (Work, bool, error) {
		if done.Load() {
			return Work{}, false, nil
		}
		return Work{ID: "ready-existing-board", Priority: domaintask.PriorityNormal, Run: func(context.Context, <-chan struct{}) error { done.Store(true); close(executed); return nil }}, true, nil
	}}, nil)
	// Witness the exact old caller's condition on an independent scheduler:
	// the actor is idle in memory before Start, but BOARD work already exists.
	oldScheduler := New([]string{"shiro"}, Sources{Board: func(context.Context, string) (Work, bool, error) {
		return Work{ID: "legacy-red", Priority: domaintask.PriorityNormal, Run: func(context.Context, <-chan struct{}) error { return nil }}, true, nil
	}}, nil)
	old, ok, err := oldScheduler.TryAcquire(ctx, "shiro", domaintask.PriorityLow)
	if err != nil || !ok {
		t.Fatal("fixture did not reproduce legacy admission")
	}
	old()
	r, ok, err := s.TryAcquireBackground(ctx, "shiro")
	if err != nil || ok || r != nil {
		t.Fatalf("legacy admitted before BOARD scan: %v", err)
	}
	if done.Load() {
		t.Fatal("admission probe executed BOARD")
	}
	s.Tick(ctx)
	waitSignal(t, executed, time.Second, "normal scheduler did not execute prior BOARD work")
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		r, ok, err = s.TryAcquireBackground(ctx, "shiro")
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			r()
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("legacy background did not resume after BOARD cleared")
}

func TestLegacyBackgroundDefersForRetryAndUnprovenBoard(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source Source
	}{
		{"retry", func(context.Context, string) (Work, bool, error) {
			return Work{Priority: domaintask.PriorityNormal, PendingBoardRetryUntil: time.Now().Add(20 * time.Second)}, false, nil
		}},
		{"unknown", func(context.Context, string) (Work, bool, error) {
			return Work{}, false, errors.New("synthetic BOARD unavailable")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New([]string{"shiro"}, Sources{Board: tc.source}, nil)
			r, ok, err := s.TryAcquireBackground(context.Background(), "shiro")
			if err != nil || ok || r != nil {
				t.Fatal("pending or unknown BOARD allowed legacy admission")
			}
		})
	}
}

func TestLegacyBackgroundForegroundArrivalInvalidatesProbe(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered := make(chan struct{})
	var once sync.Once
	s := New([]string{"shiro"}, Sources{Board: func(ctx context.Context, _ string) (Work, bool, error) {
		once.Do(func() { close(entered) })
		<-ctx.Done()
		return Work{}, false, ctx.Err()
	}}, nil)
	finished := make(chan bool, 1)
	go func() {
		r, ok, err := s.TryAcquireBackground(ctx, "shiro")
		if r != nil {
			r()
		}
		finished <- ok || err != nil
	}()
	waitSignal(t, entered, time.Second, "legacy admission did not probe BOARD")
	r, err := s.Acquire(ctx, "shiro", domaintask.PriorityHigh)
	if err != nil {
		t.Fatal(err)
	}
	defer r()
	select {
	case invalid := <-finished:
		if invalid {
			t.Fatal("foreground and legacy admission overlapped")
		}
	case <-time.After(time.Second):
		t.Fatal("foreground did not cancel probe")
	}
}

func TestLegacyBackgroundWakeCannotBeLostDuringProbe(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered, allow := make(chan struct{}), make(chan struct{})
	var once sync.Once
	s := New([]string{"shiro"}, Sources{Board: func(context.Context, string) (Work, bool, error) {
		once.Do(func() { close(entered) })
		<-allow
		return Work{}, false, nil
	}}, nil)
	result := make(chan bool, 1)
	go func() {
		r, ok, _ := s.TryAcquireBackground(ctx, "shiro")
		if r != nil {
			r()
		}
		result <- ok
	}()
	waitSignal(t, entered, time.Second, "probe absent")
	if err := s.Wake("shiro"); err != nil {
		t.Fatal(err)
	}
	close(allow)
	select {
	case ok := <-result:
		if ok {
			t.Fatal("stale empty read overtook new wake")
		}
	case <-time.After(time.Second):
		t.Fatal("probe hung")
	}
}

func TestLegacyBackgroundNonReplaySafeOwnerNotKilledAndReleasesToForeground(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := New([]string{"shiro"}, Sources{Board: func(context.Context, string) (Work, bool, error) { return Work{}, false, nil }}, nil)
	r, ok, err := s.TryAcquireBackground(ctx, "shiro")
	if err != nil || !ok {
		t.Fatal("clear BOARD did not admit legacy")
	}
	ownerReturned := make(chan struct{})
	gotForeground := make(chan struct{})
	go func() {
		f, err := s.Acquire(ctx, "shiro", domaintask.PriorityHigh)
		if err != nil {
			return
		}
		select {
		case <-ownerReturned:
		default:
			t.Error("foreground entered before durable owner return")
		}
		close(gotForeground)
		f()
	}()
	select {
	case <-gotForeground:
		t.Fatal("unsafe owner overlap")
	case <-time.After(25 * time.Millisecond):
	}
	close(ownerReturned)
	r()
	waitSignal(t, gotForeground, time.Second, "foreground did not acquire after owner release")
}

func TestCheckpointedLegacyBackgroundYieldsAtOwnerBoundaryNotOnSignal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var arrived, done atomic.Bool
	boardRan := make(chan struct{})
	s := New([]string{"shiro"}, Sources{Board: func(context.Context, string) (Work, bool, error) {
		if !arrived.Load() || done.Load() {
			return Work{}, false, nil
		}
		return Work{ID: "new-board", Priority: domaintask.PriorityNormal, Run: func(context.Context, <-chan struct{}) error { done.Store(true); close(boardRan); return nil }}, true, nil
	}}, nil)
	r, yield, ok, err := s.TryAcquireCheckpointedBackground(ctx, "shiro")
	if err != nil || !ok || yield == nil {
		t.Fatal("checkpointed background did not reserve")
	}
	arrived.Store(true)
	s.Tick(ctx)
	waitSignal(t, yield, time.Second, "lower owner did not receive safe yield request")
	select {
	case <-boardRan:
		t.Fatal("BOARD began before owner durable checkpoint")
	default:
	}
	if ctx.Err() != nil {
		t.Fatal("cooperative request canceled owner context")
	}
	r()
	waitSignal(t, boardRan, time.Second, "BOARD did not begin after owner released checkpoint")
}

func TestCheckpointedLegacyDirectDialoguePrecedesBoardAfterCheckpoint(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var arrived, done atomic.Bool
	foreground, board := make(chan struct{}), make(chan struct{})
	holdForeground := make(chan struct{})
	s := New([]string{"shiro"}, Sources{Board: func(context.Context, string) (Work, bool, error) {
		if !arrived.Load() || done.Load() {
			return Work{}, false, nil
		}
		return Work{ID: "board", Priority: domaintask.PriorityHigh, Run: func(context.Context, <-chan struct{}) error { done.Store(true); close(board); return nil }}, true, nil
	}}, nil)
	r, yield, ok, err := s.TryAcquireCheckpointedBackground(ctx, "shiro")
	if err != nil || !ok {
		t.Fatal("checkpointed reservation not granted")
	}
	arrived.Store(true)
	go func() {
		f, err := s.Acquire(ctx, "shiro", domaintask.PriorityHigh)
		if err != nil {
			return
		}
		close(foreground)
		<-holdForeground
		f()
	}()
	waitSignal(t, yield, time.Second, "direct dialogue did not ask owner to yield")
	r()
	waitSignal(t, foreground, time.Second, "foreground not admitted after owner return")
	select {
	case <-board:
		t.Fatal("BOARD overtook direct foreground")
	default:
	}
	close(holdForeground)
	waitSignal(t, board, time.Second, "BOARD not admitted after foreground release")
}
