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

func TestBoardBacklogRunsBeforeOtherRoutinesUntilEmpty(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	order := make(chan string, 16)
	var boardDone atomic.Int32
	var routineDone atomic.Bool
	s := New([]string{"shiro"}, Sources{
		DueRoutine: func(context.Context, string) (Work, bool, error) {
			if routineDone.Load() {
				return Work{}, false, nil
			}
			return Work{ID: "required-other-routine", Priority: domaintask.PriorityHigh, Run: func(context.Context, <-chan struct{}) error {
				routineDone.Store(true)
				order <- "routine"
				return nil
			}}, true, nil
		},
		Board: func(context.Context, string) (Work, bool, error) {
			n := boardDone.Load()
			if n >= 6 {
				return Work{}, false, nil
			}
			return Work{ID: fmt.Sprintf("board-%d", n), Priority: domaintask.PriorityNormal, Run: func(context.Context, <-chan struct{}) error {
				boardDone.Add(1)
				order <- "board"
				return nil
			}}, true, nil
		},
	}, nil)
	s.Tick(ctx)
	for _, want := range []string{"board", "board", "board", "board", "board", "board", "routine"} {
		select {
		case got := <-order:
			if got != want {
				t.Fatalf("got %s want %s", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("missing %s", want)
		}
	}
}

func TestNormalBoardRequestsSafeHandoffFromHighRoutine(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started, stopped, finish, boardRan := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	var available, done, boardDone atomic.Bool
	var release sync.Once
	defer release.Do(func() { close(finish) })
	s := New([]string{"shiro"}, Sources{
		DueRoutine: func(context.Context, string) (Work, bool, error) {
			if done.Load() {
				return Work{}, false, nil
			}
			return Work{ID: "cooperative-other-routine", Priority: domaintask.PriorityHigh, CooperativeDrain: true, Run: func(c context.Context, stop <-chan struct{}) error {
				close(started)
				select {
				case <-stop:
					close(stopped)
					<-finish
				case <-c.Done():
					return c.Err()
				}
				done.Store(true)
				return nil
			}}, true, nil
		},
		Board: func(context.Context, string) (Work, bool, error) {
			if !available.Load() || boardDone.Load() {
				return Work{}, false, nil
			}
			return Work{ID: "normal-board", Priority: domaintask.PriorityNormal, Run: func(context.Context, <-chan struct{}) error {
				if !done.Load() {
					t.Error("BOARD overlapped earlier task owner")
				}
				boardDone.Store(true)
				close(boardRan)
				return nil
			}}, true, nil
		},
	}, nil)
	s.Tick(ctx)
	waitSignal(t, started, time.Second, "routine did not start before BOARD arrived")
	available.Store(true)
	s.Tick(ctx)
	waitSignal(t, stopped, time.Second, "normal BOARD did not request safe routine handoff")
	select {
	case <-boardRan:
		t.Fatal("lower owner not yet returned")
	default:
	}
	release.Do(func() { close(finish) })
	waitSignal(t, boardRan, time.Second, "BOARD did not follow checkpointed owner")
}

func TestDirectDialoguePrecedesHighBoardAndOtherWork(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started, stopSeen, finish, dialogueDone, otherRan := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	var complete, otherDone atomic.Bool
	var release sync.Once
	defer release.Do(func() { close(finish) })
	s := New([]string{"shiro"}, Sources{
		Board: func(context.Context, string) (Work, bool, error) {
			if complete.Load() {
				return Work{}, false, nil
			}
			return Work{ID: "owner-browser-board", Priority: domaintask.PriorityHigh, Run: func(c context.Context, stop <-chan struct{}) error {
				close(started)
				select {
				case <-stop:
					close(stopSeen)
					<-finish
				case <-c.Done():
					return c.Err()
				}
				complete.Store(true)
				return nil
			}}, true, nil
		},
		DueRoutine: func(context.Context, string) (Work, bool, error) {
			if otherDone.Load() {
				return Work{}, false, nil
			}
			return Work{ID: "other", Priority: domaintask.PriorityHigh, Run: func(context.Context, <-chan struct{}) error {
				select {
				case <-dialogueDone:
				default:
					t.Error("other work overtook direct dialogue")
				}
				otherDone.Store(true)
				close(otherRan)
				return nil
			}}, true, nil
		},
	}, nil)
	s.Tick(ctx)
	waitSignal(t, started, time.Second, "high BOARD did not start")
	go func() {
		r, err := s.Acquire(ctx, "shiro", domaintask.PriorityHigh)
		if err != nil {
			return
		}
		if !complete.Load() {
			t.Error("foreground overlapped BOARD owner")
		}
		close(dialogueDone)
		r()
	}()
	waitSignal(t, stopSeen, time.Second, "direct dialogue did not request BOARD handoff")
	select {
	case <-dialogueDone:
		t.Fatal("direct dialogue ran before BOARD returned")
	default:
	}
	release.Do(func() { close(finish) })
	waitSignal(t, dialogueDone, time.Second, "direct dialogue not admitted first")
	waitSignal(t, otherRan, time.Second, "other work did not resume when dialogue and BOARD empty")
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
