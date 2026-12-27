package agentheartbeat

import (
	"context"
	"fmt"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLowRoutineYieldsToNormalAndOwnerConversation(t *testing.T) {
	for _, priority := range []domaintask.Priority{domaintask.PriorityNormal, domaintask.PriorityHigh} {
		t.Run(string(priority), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sequence := make(chan string, 4)
			var boardDone atomic.Bool
			var dueDone atomic.Bool
			s := New([]string{"shiro"}, Sources{
				DueRoutine: func(context.Context, string) (Work, bool, error) {
					if dueDone.Load() {
						return Work{}, false, nil
					}
					return Work{ID: "low-routine", Priority: domaintask.PriorityLow, Run: func(context.Context, <-chan struct{}) error { dueDone.Store(true); sequence <- "routine"; return nil }}, true, nil
				},
				Board: func(context.Context, string) (Work, bool, error) {
					if boardDone.Load() {
						return Work{}, false, nil
					}
					return Work{ID: "conversation", Priority: priority, Run: func(context.Context, <-chan struct{}) error { boardDone.Store(true); sequence <- "board"; return nil }}, true, nil
				},
			}, nil)
			s.Tick(ctx)
			for _, want := range []string{"board", "routine"} {
				select {
				case got := <-sequence:
					if got != want {
						t.Fatalf("got %s want %s", got, want)
					}
				case <-time.After(time.Second):
					t.Fatalf("missing %s", want)
				}
			}
		})
	}
}

func TestLateConversationDuringRoutinePreservesSafeOwnership(t *testing.T) {
	for _, tc := range []struct {
		name     string
		safe     bool
		priority domaintask.Priority
	}{
		{"owner-cooperative", true, domaintask.PriorityHigh},
		{"normal-cooperative", true, domaintask.PriorityNormal},
		{"owner-unproven", false, domaintask.PriorityHigh},
		{"normal-unproven", false, domaintask.PriorityNormal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			started, stopSeen, finishRoutine, returned, probed, boardRan, resumed := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
			var ready, boardDone, done atomic.Bool
			var calls atomic.Int32
			var release sync.Once
			defer release.Do(func() { close(finishRoutine) })
			var probeOnce sync.Once
			s := New([]string{"shiro"}, Sources{
				DueRoutine: func(context.Context, string) (Work, bool, error) {
					if done.Load() {
						return Work{}, false, nil
					}
					return Work{ID: "low-routine", Priority: domaintask.PriorityLow, CooperativeDrain: tc.safe, Run: func(runCtx context.Context, stop <-chan struct{}) error {
						if calls.Add(1) > 1 {
							done.Store(true)
							close(resumed)
							return nil
						}
						close(started)
						select {
						case <-stop:
							close(stopSeen)
							<-finishRoutine
						case <-finishRoutine:
						case <-runCtx.Done():
							return runCtx.Err()
						}
						// Synthetic owner keeps its checkpoint until Run returned. No concurrent slot.
						if !tc.safe {
							done.Store(true)
						}
						close(returned)
						return nil
					}}, true, nil
				},
				Board: func(context.Context, string) (Work, bool, error) {
					if !ready.Load() || boardDone.Load() {
						return Work{}, false, nil
					}
					probeOnce.Do(func() { close(probed) })
					return Work{ID: "late-conversation", Priority: tc.priority, Run: func(context.Context, <-chan struct{}) error {
						select {
						case <-returned:
						default:
							t.Error("conversation overlapped routine owner")
						}
						boardDone.Store(true)
						close(boardRan)
						return nil
					}}, true, nil
				},
			}, nil)
			s.Tick(ctx)
			waitSignal(t, started, time.Second, "routine did not start")
			ready.Store(true)
			s.Tick(ctx)
			waitSignal(t, probed, time.Second, "BOARD was not observed during low routine")
			waitForScanStopped(t, s, "shiro")
			if tc.safe {
				waitSignal(t, stopSeen, time.Second, "cooperative routine not asked to checkpoint")
			} else {
				select {
				case <-stopSeen:
					t.Fatal("unproven routine was canceled")
				case <-time.After(20 * time.Millisecond):
				}
			}
			select {
			case <-boardRan:
				t.Fatal("BOARD ran before safe routine returned")
			default:
			}
			release.Do(func() { close(finishRoutine) })
			waitSignal(t, returned, time.Second, "routine never closed")
			waitSignal(t, boardRan, time.Second, "conversation stayed behind a completed routine")
			if tc.safe {
				s.Tick(ctx)
				waitSignal(t, resumed, time.Second, "interrupted routine did not resume after conversation")
			}
		})
	}
}

func TestReadingIdleDoesNotGetAnotherLowRoutineAheadOfWaitingConversation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	readingStarted, stopped, allowReturn, boardRan := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	var ready, done atomic.Bool
	var release sync.Once
	defer release.Do(func() { close(allowReturn) })
	s := New([]string{"shiro"}, Sources{
		DueRoutine: func(context.Context, string) (Work, bool, error) {
			if !ready.Load() {
				return Work{}, false, nil
			}
			return Work{ID: "another-routine", Priority: domaintask.PriorityLow, Run: func(context.Context, <-chan struct{}) error {
				if !done.Load() {
					t.Error("another routine overtook BOARD")
				}
				return nil
			}}, true, nil
		},
		Board: func(context.Context, string) (Work, bool, error) {
			if !ready.Load() || done.Load() {
				return Work{}, false, nil
			}
			return Work{ID: "normal-board", Priority: domaintask.PriorityNormal, Run: func(context.Context, <-chan struct{}) error { done.Store(true); close(boardRan); return nil }}, true, nil
		},
		Idle: func(context.Context, string) (Work, bool, error) {
			if ready.Load() {
				return Work{}, false, nil
			}
			return Work{ID: "read-only-hobby", Priority: domaintask.PriorityLow, ActivityKind: ActivityKindRoutine, Run: func(c context.Context, stop <-chan struct{}) error {
				close(readingStarted)
				select {
				case <-stop:
					close(stopped)
					<-allowReturn
					return nil
				case <-c.Done():
					return c.Err()
				}
			}}, true, nil
		},
	}, nil)
	s.Tick(ctx)
	waitSignal(t, readingStarted, time.Second, "reading not active")
	ready.Store(true)
	s.Tick(ctx)
	waitSignal(t, stopped, time.Second, "reading did not receive cooperative stop")
	select {
	case <-boardRan:
		t.Fatal("BOARD ran before reading checkpoint returned")
	default:
	}
	release.Do(func() { close(allowReturn) })
	waitSignal(t, boardRan, time.Second, "conversation was not preferred to another due low routine")
}

func TestOrdinaryBoardBurstDoesNotStarveDueRoutineAndOwnerRemainsFirst(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := make(chan string, 16)
	var seq atomic.Int32
	var ownerHigh atomic.Bool
	s := New([]string{"shiro"}, Sources{
		DueRoutine: func(context.Context, string) (Work, bool, error) {
			n := seq.Add(1)
			return Work{ID: fmt.Sprintf("routine-%d", n), Priority: domaintask.PriorityLow, Run: func(c context.Context, stop <-chan struct{}) error {
				select {
				case ch <- "routine":
					return nil
				case <-c.Done():
					return c.Err()
				}
			}}, true, nil
		},
		Board: func(context.Context, string) (Work, bool, error) {
			n := seq.Add(1)
			p := domaintask.PriorityNormal
			if ownerHigh.Load() {
				p = domaintask.PriorityHigh
			}
			return Work{ID: fmt.Sprintf("board-%d", n), Priority: p, Run: func(c context.Context, stop <-chan struct{}) error {
				select {
				case ch <- "board":
					return nil
				case <-c.Done():
					return c.Err()
				}
			}}, true, nil
		},
	}, nil)
	s.Tick(ctx)
	for _, want := range []string{"board", "board", "board", "routine", "board"} {
		select {
		case got := <-ch:
			if got != want {
				t.Fatalf("got %s want %s", got, want)
			}
		case <-time.After(time.Second):
			t.Fatal("bounded fairness sequence stalled")
		}
	}
	cancel()
	// Independently exercise the owner-high selection when normal budget is exhausted.
	other := New([]string{"shiro"}, Sources{DueRoutine: func(context.Context, string) (Work, bool, error) {
		return Work{ID: "routine", Priority: domaintask.PriorityLow, Run: func(context.Context, <-chan struct{}) error { return nil }}, true, nil
	}, Board: func(context.Context, string) (Work, bool, error) {
		return Work{ID: "owner", Priority: domaintask.PriorityHigh, Run: func(context.Context, <-chan struct{}) error { return nil }}, true, nil
	}}, nil)
	other.mu.Lock()
	other.agents["shiro"].ordinaryBoardBurst = maxOrdinaryBoardBurst
	other.mu.Unlock()
	w, src, _, _ := other.discoverTasks(context.Background(), "shiro", false)
	if src != workSourceBoard || w.ID != "owner" {
		t.Fatal("owner-high incorrectly throttled")
	}
}

func TestFairnessTurnIsNotRepeatedlyCancelledByOrdinaryConversation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started, stopped, finish, boardRan, probed := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	var dueDone, boardDone atomic.Bool
	var release, probeOnce sync.Once
	defer release.Do(func() { close(finish) })
	s := New([]string{"shiro"}, Sources{
		DueRoutine: func(context.Context, string) (Work, bool, error) {
			if dueDone.Load() {
				return Work{}, false, nil
			}
			return Work{ID: "fair-routine", Priority: domaintask.PriorityLow, CooperativeDrain: true, Run: func(c context.Context, stop <-chan struct{}) error {
				close(started)
				select {
				case <-stop:
					close(stopped)
					<-finish
				case <-finish:
				case <-c.Done():
					return c.Err()
				}
				dueDone.Store(true)
				return nil
			}}, true, nil
		},
		Board: func(context.Context, string) (Work, bool, error) {
			if boardDone.Load() {
				return Work{}, false, nil
			}
			probeOnce.Do(func() { close(probed) })
			return Work{ID: "normal-board", Priority: domaintask.PriorityNormal, Run: func(context.Context, <-chan struct{}) error { boardDone.Store(true); close(boardRan); return nil }}, true, nil
		},
	}, nil)
	s.mu.Lock()
	s.agents["shiro"].ordinaryBoardBurst = maxOrdinaryBoardBurst
	s.mu.Unlock()
	s.Tick(ctx)
	waitSignal(t, started, time.Second, "due fairness turn not started")
	s.Tick(ctx)
	waitForScanStopped(t, s, "shiro")
	select {
	case <-stopped:
		t.Fatal("normal BOARD canceled the reserved fairness turn")
	case <-time.After(20 * time.Millisecond):
	}
	release.Do(func() { close(finish) })
	waitSignal(t, boardRan, time.Second, "BOARD did not follow the due fairness turn")
}

func TestForegroundCannotDestroyUnprovenDueRoutine(t *testing.T) {
	for _, safe := range []bool{false, true} {
		t.Run(fmt.Sprint(safe), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			started, stopped, finish, acquired := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
			var done atomic.Bool
			var release sync.Once
			defer release.Do(func() { close(finish) })
			s := New([]string{"shiro"}, Sources{DueRoutine: func(context.Context, string) (Work, bool, error) {
				if done.Load() {
					return Work{}, false, nil
				}
				return Work{ID: "current-routine", Priority: domaintask.PriorityLow, CooperativeDrain: safe, Run: func(c context.Context, stop <-chan struct{}) error {
					close(started)
					select {
					case <-stop:
						close(stopped)
						<-finish
					case <-finish:
					case <-c.Done():
						return c.Err()
					}
					done.Store(true)
					return nil
				}}, true, nil
			}}, nil)
			s.Tick(ctx)
			waitSignal(t, started, time.Second, "routine not running")
			go func() {
				rel, e := s.Acquire(ctx, "shiro", domaintask.PriorityHigh)
				if e != nil {
					return
				}
				defer rel()
				close(acquired)
			}()
			if safe {
				waitSignal(t, stopped, time.Second, "safe routine did not checkpoint for owner")
			} else {
				select {
				case <-stopped:
					t.Fatal("active unproven system job canceled")
				case <-time.After(30 * time.Millisecond):
				}
			}
			select {
			case <-acquired:
				t.Fatal("foreground overlapped active routine")
			default:
			}
			release.Do(func() { close(finish) })
			waitSignal(t, acquired, time.Second, "foreground not granted after routine release")
		})
	}
}
