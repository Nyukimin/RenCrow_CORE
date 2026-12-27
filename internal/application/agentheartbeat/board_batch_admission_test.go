package agentheartbeat

import (
	"context"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBoardBatchContinuationsKeepExclusiveActorAndYieldForeground(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	batchCtx := make(chan context.Context, 1)
	a1 := make(chan struct{})
	b := make(chan struct{})
	finish := make(chan struct{})
	var calls atomic.Int32
	var s *Scheduler
	s = New([]string{"shiro", "kuro"}, Sources{Board: func(_ context.Context, actor string) (Work, bool, error) {
		if actor != "shiro" || calls.Add(1) > 1 {
			return Work{}, false, nil
		}
		return Work{ID: "board-composite", Priority: domaintask.PriorityNormal, Run: func(run context.Context, stop <-chan struct{}) error {
			batchCtx <- run
			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); <-finish; close(a1) }()
			go func() { defer wg.Done(); close(b) }()
			wg.Wait()
			return nil
		}}, true, nil
	}}, nil)
	s.Tick(ctx)
	var run context.Context
	select {
	case run = <-batchCtx:
	case <-time.After(time.Second):
		t.Fatal("batch not started")
	}
	defer func() {
		select {
		case <-finish:
		default:
			close(finish)
		}
	}()
	waitSignal(t, b, time.Second, "other child could not finish")
	if !s.CanContinueBoardBatch(run, "shiro") || s.CanContinueBoardBatch(run, "kuro") || s.CanContinueBoardBatch(ctx, "shiro") {
		t.Fatal("exact owner proof incorrect")
	}
	if release, ok, err := s.TryAcquire(ctx, "shiro", domaintask.PriorityLow); err != nil || ok || release != nil {
		t.Fatal("actor-wide exclusion lost")
	}
	foreground := make(chan func(), 1)
	go func() {
		release, e := s.Acquire(ctx, "shiro", domaintask.PriorityHigh)
		if e == nil {
			foreground <- release
		}
	}()
	deadline := time.Now().Add(time.Second)
	for s.CanContinueBoardBatch(run, "shiro") && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.CanContinueBoardBatch(run, "shiro") {
		t.Fatal("foreground waiter failed to block refill")
	}
	select {
	case r := <-foreground:
		r()
		t.Fatal("foreground stole composite reservation")
	default:
	}
	close(finish)
	waitSignal(t, a1, time.Second, "first child not finished")
	select {
	case release := <-foreground:
		release()
	case <-time.After(time.Second):
		t.Fatal("foreground not resumed")
	}
	if s.CanContinueBoardBatch(run, "shiro") {
		t.Fatal("old owner reused")
	}
}
func TestBoardBatchContinuationRejectsStopPauseAndNonBoard(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := New([]string{"shiro"}, Sources{}, nil)
	s.mu.Lock()
	state := s.agents["shiro"]
	lease := &reservation{scheduler: s, actor: "shiro", background: true, source: workSourceBoard, activityKind: ActivityKindBoard, stop: make(chan struct{})}
	state.active = lease
	s.mu.Unlock()
	run := context.WithValue(ctx, reservationContextKey{}, lease)
	if !s.CanContinueBoardBatch(run, "shiro") {
		t.Fatal("valid exact reservation refused")
	}
	s.mu.Lock()
	s.closeStopLocked(lease)
	s.mu.Unlock()
	if s.CanContinueBoardBatch(run, "shiro") {
		t.Fatal("stop requested still refills")
	}
	s.mu.Lock()
	lease.stopClosed = false
	lease.source = workSourcePrivate
	s.mu.Unlock()
	if s.CanContinueBoardBatch(run, "shiro") {
		t.Fatal("non-board source accepted")
	}
	s.mu.Lock()
	lease.source = workSourceBoard
	s.closed = true
	s.mu.Unlock()
	if s.CanContinueBoardBatch(run, "shiro") {
		t.Fatal("closed scheduler accepted")
	}
}
