package agentheartbeat

import (
	"context"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	"sync/atomic"
	"testing"
	"time"
)

func TestBoardBatchLiveControlBlocksRefillUntilExistingChildCompletes(t *testing.T) {
	for _, mode := range []string{"off", "drain", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			entered := make(chan context.Context, 1)
			finished := make(chan struct{})
			allowFinish := make(chan struct{})
			var first atomic.Bool
			s := New([]string{"shiro"}, Sources{Board: func(context.Context, string) (Work, bool, error) {
				if first.Swap(true) {
					return Work{}, false, nil
				}
				return Work{ID: "board-batch", Priority: domaintask.PriorityNormal, Run: func(r context.Context, _ <-chan struct{}) error {
					entered <- r
					<-allowFinish
					close(finished)
					return nil
				}}, true, nil
			}}, nil)
			var fail atomic.Bool
			installTestControl(t, s, func(LiveControlState) error {
				if fail.Load() {
					return ErrLiveControlCommitUnknown
				}
				return nil
			})
			s.Tick(ctx)
			var run context.Context
			select {
			case run = <-entered:
			case <-time.After(time.Second):
				t.Fatal("batch absent")
			}
			defer func() {
				select {
				case <-allowFinish:
				default:
					close(allowFinish)
				}
			}()
			if !s.CanContinueBoardBatch(run, "shiro") {
				t.Fatal("before transition")
			}
			if mode == "off" {
				if _, e := ownerSet(s, 0, "batch-off", "shiro", false); e != nil {
					t.Fatal(e)
				}
			} else {
				if mode == "unknown" {
					fail.Store(true)
				}
				_, e := s.ApplyLiveControl(context.Background(), LiveControlCommand{ExpectedRevision: 0, RequestID: "batch-drain", AutonomousDrain: boolValue(true)})
				if (e != nil) != (mode == "unknown") {
					t.Fatal(e)
				}
			}
			if s.CanContinueBoardBatch(run, "shiro") || !statusActor(t, s, "shiro").Active {
				t.Fatal("refill admitted or original child reservation lost")
			}
			select {
			case <-finished:
				t.Fatal("admitted work terminated")
			default:
			}
			close(allowFinish)
			waitSignal(t, finished, time.Second, "existing child not completed")
			waitLive(t, func() bool { return !statusActor(t, s, "shiro").Active })
			if s.CanContinueBoardBatch(run, "shiro") {
				t.Fatal("stale lease admitted")
			}
			if mode == "off" {
				if _, e := ownerSet(s, 1, "batch-on", "shiro", true); e != nil {
					t.Fatal(e)
				}
			} else if mode == "drain" {
				if _, e := s.ApplyLiveControl(context.Background(), LiveControlCommand{ExpectedRevision: 1, RequestID: "batch-resume", AutonomousDrain: boolValue(false)}); e != nil {
					t.Fatal(e)
				}
			}
			if mode != "unknown" {
				r, e := s.Acquire(ctx, "shiro", domaintask.PriorityHigh)
				if e != nil {
					t.Fatal(e)
				}
				r()
			}
		})
	}
}
