package agentheartbeat

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
)

func TestBoardRetryGapPreventsLongLowRoutineFromOvertaking(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	order := make(chan string, 8)
	sawDeferred := make(chan struct{}, 4)
	var attempts atomic.Int32
	var retryEligible, routineDone atomic.Bool
	s := New([]string{"shiro"}, Sources{
		DueRoutine: func(context.Context, string) (Work, bool, error) {
			if routineDone.Load() {
				return Work{}, false, nil
			}
			return Work{ID: "uninterruptible-low-routine", Priority: domaintask.PriorityLow, Run: func(context.Context, <-chan struct{}) error {
				routineDone.Store(true)
				order <- "routine"
				return nil
			}}, true, nil
		},
		Board: func(context.Context, string) (Work, bool, error) {
			if attempts.Load() == 1 && !retryEligible.Load() {
				select {
				case sawDeferred <- struct{}{}:
				default:
				}
				return Work{Priority: domaintask.PriorityNormal, PendingBoardRetryUntil: time.Now().Add(15 * time.Second)}, false, nil
			}
			if attempts.Load() >= 2 {
				return Work{}, false, nil
			}
			return Work{ID: "same-board-request", Priority: domaintask.PriorityNormal, Run: func(context.Context, <-chan struct{}) error {
				if attempts.Add(1) == 1 {
					order <- "first-attempt"
				} else {
					order <- "retry"
				}
				return nil
			}}, true, nil
		},
	}, nil)
	expect := func(want string) {
		t.Helper()
		select {
		case got := <-order:
			if got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("missing %s", want)
		}
	}
	s.Tick(ctx)
	expect("first-attempt")
	select {
	case <-sawDeferred:
	case <-time.After(time.Second):
		t.Fatal("the claim retry gap was not observed")
	}
	select {
	case got := <-order:
		t.Fatalf("work overtook deferred conversation: %s", got)
	case <-time.After(30 * time.Millisecond):
	}
	retryEligible.Store(true)
	s.Tick(ctx)
	expect("retry")
	expect("routine")
	if attempts.Load() != 2 {
		t.Fatal("conversation did not use exactly its two real attempts")
	}
}

func TestBoardRetryAdmissionBoundaries(t *testing.T) {
	cases := []struct {
		name             string
		priority         domaintask.Priority
		wait             time.Duration
		burst            int
		routine, private domaintask.Priority
		readyBoard       bool
		want             workSource
	}{
		{"short-normal", domaintask.PriorityNormal, 15 * time.Second, 1, domaintask.PriorityLow, "", false, workSourceNone},
		{"owner-even-at-fair-turn", domaintask.PriorityHigh, 15 * time.Second, maxOrdinaryBoardBurst, domaintask.PriorityLow, "", false, workSourceNone},
		{"ordinary-fair-turn", domaintask.PriorityNormal, 15 * time.Second, maxOrdinaryBoardBurst, domaintask.PriorityLow, "", false, workSourceRoutine},
		{"expired", domaintask.PriorityNormal, -time.Second, 0, domaintask.PriorityLow, "", false, workSourceRoutine},
		{"unbounded", domaintask.PriorityNormal, MaxBoardRetryAdmissionWindow + time.Minute, 0, domaintask.PriorityLow, "", false, workSourceRoutine},
		{"unknown-priority", "", 15 * time.Second, 0, domaintask.PriorityLow, "", false, workSourceRoutine},
		{"existing-required-routine", domaintask.PriorityHigh, 15 * time.Second, 0, domaintask.PriorityNormal, "", false, workSourceRoutine},
		{"independent-private-request", domaintask.PriorityNormal, 15 * time.Second, 0, domaintask.PriorityLow, domaintask.PriorityHigh, false, workSourcePrivate},
		{"low-private-does-not-overtake", domaintask.PriorityNormal, 15 * time.Second, 0, domaintask.PriorityLow, domaintask.PriorityLow, false, workSourceNone},
		{"optional-idle-does-not-overtake", domaintask.PriorityNormal, 15 * time.Second, maxOrdinaryBoardBurst, "", "", false, workSourceNone},
		{"different-ready-board", domaintask.PriorityNormal, 15 * time.Second, 0, domaintask.PriorityLow, "", true, workSourceBoard},
	}
	work := func(id string, p domaintask.Priority) Work {
		return Work{ID: id, Priority: p, Run: func(context.Context, <-chan struct{}) error { return nil }}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := New([]string{"shiro"}, Sources{
				DueRoutine: func(context.Context, string) (Work, bool, error) {
					return work("routine", tc.routine), tc.routine != "", nil
				},
				Board: func(context.Context, string) (Work, bool, error) {
					if tc.readyBoard {
						return work("other-thread", domaintask.PriorityNormal), true, nil
					}
					return Work{Priority: tc.priority, PendingBoardRetryUntil: time.Now().Add(tc.wait)}, false, nil
				},
				Private: func(context.Context, string) (Work, bool, error) {
					return work("private", tc.private), tc.private != "", nil
				},
				Idle: func(context.Context, string) (Work, bool, error) {
					return work("idle", domaintask.PriorityLow), true, nil
				},
			}, nil)
			s.agents["shiro"].ordinaryBoardBurst = tc.burst
			_, got := s.discover(context.Background(), "shiro", true, false)
			if got != tc.want {
				t.Fatalf("got source %v, want %v", got, tc.want)
			}
			if s.agents["shiro"].ordinaryBoardBurst != tc.burst {
				t.Fatal("mere deferred discovery spent fairness budget")
			}
		})
	}
}
