package taskmanager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/persistencequeue"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	taskpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/task"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

// Failure knowledge: docs/調査/*Run開始後の早期失敗でRunを閉じない_FailureKnowledge.md.

// The classification is a table, held here once. The behavioral tests of each
// Run-starting function do not repeat it.
func TestRunOutcomeOfClassifiesHowTheWorkEnded(t *testing.T) {
	other := errors.New("some failure")
	cases := []struct {
		name        string
		err         error
		wantStatus  domaintask.Status
		wantSummary string
	}{
		{"success", nil, domaintask.StatusSucceeded, "done"},
		{"cancellation", context.Canceled, domaintask.StatusCancelled, context.Canceled.Error()},
		{"wrapped cancellation", fmt.Errorf("call: %w", context.Canceled), domaintask.StatusCancelled, "call: context canceled"},
		{"expired deadline", context.DeadlineExceeded, domaintask.StatusFailed, context.DeadlineExceeded.Error()},
		{"other error", other, domaintask.StatusFailed, other.Error()},
		{"cancellation together with a deadline", errors.Join(context.Canceled, context.DeadlineExceeded), domaintask.StatusCancelled, "context canceled\ncontext deadline exceeded"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RunOutcomeOf(tc.err, "done")
			if got.Status != tc.wantStatus || got.Summary != tc.wantSummary {
				t.Fatalf("RunOutcomeOf(%v) = %+v, want %s %q", tc.err, got, tc.wantStatus, tc.wantSummary)
			}
		})
	}
}

// terminalWriteProbe wraps a Task store. The first transaction is the admission;
// each later one is a terminal write, which is recorded and, when err is set,
// refused.
type terminalWriteProbe struct {
	domaintask.Store
	err error

	mu        sync.Mutex
	calls     int
	budgets   []time.Duration
	unbounded int
}

func (s *terminalWriteProbe) TaskTransaction(ctx context.Context, taskID modulecore.TaskID, fn func(domaintask.Store) error) error {
	s.mu.Lock()
	s.calls++
	later := s.calls > 1
	if later {
		if deadline, ok := ctx.Deadline(); ok {
			s.budgets = append(s.budgets, time.Until(deadline))
		} else {
			s.unbounded++
		}
	}
	fail := later && s.err != nil
	s.mu.Unlock()
	if fail {
		return s.err
	}
	return s.Store.TaskTransaction(ctx, taskID, fn)
}

func startRunForClosure(t *testing.T, refuse error) (*Manager, *terminalWriteProbe, domaintask.Task, domaintask.Run) {
	t.Helper()
	base, err := taskpersistence.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	registerTaskStoreCleanup(t, base)
	probe := &terminalWriteProbe{Store: base, err: refuse}
	manager := New(probe, DefaultParallelLimits())
	task, run, err := manager.CreateAndStartRun(context.Background(), domaintask.Task{
		Title: "close", Route: domaintask.RouteGeneral, Assignee: "shiro",
	}, domaintask.SharedRoleContext{})
	if err != nil {
		t.Fatal(err)
	}
	return manager, probe, task, run
}

func TestCloseStartedRunClosesWithTheClassifiedOutcome(t *testing.T) {
	cases := []struct {
		name     string
		cause    error
		wantTask domaintask.Status
		wantRun  domaintask.RunStatus
	}{
		{"success", nil, domaintask.StatusSucceeded, domaintask.RunStatusSucceeded},
		{"cancellation", context.Canceled, domaintask.StatusCancelled, domaintask.RunStatusCancelled},
		{"deadline", context.DeadlineExceeded, domaintask.StatusFailed, domaintask.RunStatusFailed},
		{"other error", errors.New("boom"), domaintask.StatusFailed, domaintask.RunStatusFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, _, task, run := startRunForClosure(t, nil)

			err := manager.CloseStartedRun(context.Background(), task.TaskID, run.RunID, "shiro", RunOutcomeOf(tc.cause, "done"), tc.cause)

			if err != tc.cause {
				t.Fatalf("CloseStartedRun = %v, want the cause itself (%v)", err, tc.cause)
			}
			gotTask, err := manager.Get(context.Background(), task.TaskID)
			if err != nil {
				t.Fatal(err)
			}
			gotRun, err := manager.GetRun(context.Background(), run.RunID)
			if err != nil {
				t.Fatal(err)
			}
			if gotTask.Status != tc.wantTask || gotRun.Status != tc.wantRun {
				t.Fatalf("Task/Run = %s/%s, want %s/%s", gotTask.Status, gotRun.Status, tc.wantTask, tc.wantRun)
			}
		})
	}
}

func TestCloseStartedRunUsesIndependentAdmission(t *testing.T) {
	for _, admissionState := range []string{"consumed", "released"} {
		t.Run(admissionState, func(t *testing.T) {
			manager, queue, task, run := startQueueBackedRunForClosure(t)
			admission, err := persistencequeue.Admit(queue, 1, 2<<20)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = admission.Release() })
			ctx := persistencequeue.WithAdmission(context.Background(), admission)
			if admissionState == "consumed" {
				ticket, err := admission.Enqueue(persistencequeue.PersistenceCommand{
					Owner: persistencequeue.OwnerTask, Kind: "test.caller_write", SizeBytes: 1,
					Apply: func(context.Context) error { return nil },
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := queue.Wait(context.Background(), uint64(ticket)); err != nil {
					t.Fatalf("wait for caller's consumed admission: %v", err)
				}
			} else if err := admission.Release(); err != nil {
				t.Fatalf("release caller admission: %v", err)
			}

			err = manager.CloseStartedRun(ctx, task.TaskID, run.RunID, "shiro", RunOutcome{Status: domaintask.StatusSucceeded, Summary: "done"}, nil)
			if err != nil {
				t.Fatalf("CloseStartedRun with %s caller admission: %v", admissionState, err)
			}
			gotTask, err := manager.Get(context.Background(), task.TaskID)
			if err != nil {
				t.Fatal(err)
			}
			gotRun, err := manager.GetRun(context.Background(), run.RunID)
			if err != nil {
				t.Fatal(err)
			}
			if gotTask.Status != domaintask.StatusSucceeded || gotRun.Status != domaintask.RunStatusSucceeded {
				t.Fatalf("Task/Run = %s/%s, want succeeded/succeeded", gotTask.Status, gotRun.Status)
			}
		})
	}
}

type retryableAdmissionBusyError struct{}

func (retryableAdmissionBusyError) Error() string {
	return "Task persistence admission is busy (cause=sync_writer)"
}
func (retryableAdmissionBusyError) TaskAdmissionBusy() bool { return true }
func (retryableAdmissionBusyError) Unwrap() error           { return taskpersistence.ErrTaskAdmissionBusy }
func (retryableAdmissionBusyError) CauseCode() string       { return "sync_writer" }

type closeCodeTestError string

func (e closeCodeTestError) Error() string     { return "private diagnostic detail" }
func (e closeCodeTestError) CauseCode() string { return string(e) }

func TestStartedRunCloseErrorCodeReadsOnlyTheCloseFailure(t *testing.T) {
	providerCause := closeCodeTestError("sync_writer")
	closeFailure := errors.New("private completion failure")
	joined := errors.Join(providerCause, &startedRunCompletionFailure{err: closeFailure})
	if got := StartedRunCloseErrorCode(joined); got != "other" {
		t.Fatalf("StartedRunCloseErrorCode() = %q, want close failure class, not provider cause class", got)
	}
	joined = errors.Join(errors.New("private provider body"), &startedRunCompletionFailure{err: closeCodeTestError("sync_writer")})
	if got := StartedRunCloseErrorCode(joined); got != "task_admission_busy_sync_writer" {
		t.Fatalf("StartedRunCloseErrorCode() = %q, want allowlisted close-side sync_writer class", got)
	}
}

type busyOnceCompletionStore struct {
	domaintask.Store
	queue   *persistencequeue.Queue[persistencequeue.PersistenceCommand]
	tickets interface {
		TaskTransactionWithTicket(context.Context, modulecore.TaskID, func(domaintask.Store) error) (persistencequeue.Ticket, error)
	}

	mu            sync.Mutex
	busyRemaining int
	admissions    int
}

func (s *busyOnceCompletionStore) MatchesPersistenceQueue(queue *persistencequeue.Queue[persistencequeue.PersistenceCommand]) bool {
	return s != nil && s.queue == queue
}

func (s *busyOnceCompletionStore) TaskTransactionWithTicket(ctx context.Context, taskID modulecore.TaskID, fn func(domaintask.Store) error) (persistencequeue.Ticket, error) {
	s.mu.Lock()
	s.admissions++
	if s.busyRemaining > 0 {
		s.busyRemaining--
		s.mu.Unlock()
		return 0, retryableAdmissionBusyError{}
	}
	s.mu.Unlock()
	return s.tickets.TaskTransactionWithTicket(ctx, taskID, fn)
}

func TestCloseStartedRunRetriesOnlyRetryableAdmissionBeforeExactCompletionCAS(t *testing.T) {
	manager, _, task, run := startQueueBackedRunForClosureAs(t, "mio")
	base, ok := manager.store.(*taskpersistence.JSONLStore)
	if !ok {
		t.Fatalf("Task store = %T, want indexed JSONL owner", manager.store)
	}
	store := &busyOnceCompletionStore{
		Store:         base,
		queue:         manager.sharedPersistenceQueue(),
		tickets:       base,
		busyRemaining: 1,
	}
	manager.store = store
	actorID := "mio"
	cause := errors.New("provider error body is private")
	err := manager.CloseStartedRun(context.Background(), task.TaskID, run.RunID, actorID, RunOutcomeOf(cause, ""), cause)
	if !errors.Is(err, cause) || errors.Is(err, ErrStartedRunNotClosed) {
		t.Fatalf("CloseStartedRun = %v, want the provider cause after successful retry", err)
	}
	gotTask, err := manager.Get(context.Background(), task.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	gotRun, err := manager.GetRun(context.Background(), run.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if gotTask.Status != domaintask.StatusFailed || gotRun.Status != domaintask.RunStatusFailed || gotRun.Assignee != actorID {
		t.Fatalf("Task/Run = %s/%s assignee=%q, want failed/failed %s", gotTask.Status, gotRun.Status, gotRun.Assignee, actorID)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.busyRemaining != 0 || store.admissions != 2 {
		t.Fatalf("completion admissions=%d busyRemaining=%d, want one busy rejection then one exact CAS admission", store.admissions, store.busyRemaining)
	}
}

func TestCloseStartedRunDoesNotRetryNonBusyAdmissionFailure(t *testing.T) {
	manager, _, task, run := startQueueBackedRunForClosure(t)
	// A closed writer queue is a terminal queue failure, not temporary admission
	// contention. Closing it makes the admission contract fail without a ticket.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := manager.sharedPersistenceQueue().Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	err := manager.CloseStartedRun(context.Background(), task.TaskID, run.RunID, "shiro", RunOutcome{Status: domaintask.StatusFailed}, nil)
	if !errors.Is(err, ErrStartedRunNotClosed) {
		t.Fatalf("CloseStartedRun = %v, want non-retryable queue failure", err)
	}
	got, getErr := manager.GetRun(context.Background(), run.RunID)
	if getErr != nil || got.Status != domaintask.RunStatusRunning {
		t.Fatalf("Run = %#v err=%v, want running after non-retryable admission failure", got, getErr)
	}
}

func TestCloseStartedRunPreservesActorOwnershipAndIsIdempotent(t *testing.T) {
	manager, _, task, run := startQueueBackedRunForClosure(t)
	for _, actorID := range []string{"mio", "", "   "} {
		wrongActorErr := manager.CloseStartedRun(context.Background(), task.TaskID, run.RunID, actorID, RunOutcome{Status: domaintask.StatusSucceeded, Summary: "done"}, nil)
		if !errors.Is(wrongActorErr, ErrStartedRunNotClosed) {
			t.Fatalf("CloseStartedRun with actor %q = %v, want a marked ownership error", actorID, wrongActorErr)
		}
		if actorID == "mio" && !errors.Is(wrongActorErr, ErrRunConflict) {
			t.Fatalf("CloseStartedRun with wrong actor = %v, want an ownership conflict", wrongActorErr)
		}
		activeTask, err := manager.Get(context.Background(), task.TaskID)
		if err != nil {
			t.Fatal(err)
		}
		activeRun, err := manager.GetRun(context.Background(), run.RunID)
		if err != nil || activeTask.Status != domaintask.StatusRunning || activeRun.Status != domaintask.RunStatusRunning {
			t.Fatalf("Task/Run after actor %q attempt = %s/%s err=%v, want both running", actorID, activeTask.Status, activeRun.Status, err)
		}
	}

	outcome := RunOutcome{Status: domaintask.StatusSucceeded, Summary: "done"}
	if err := manager.CloseStartedRun(context.Background(), task.TaskID, run.RunID, "shiro", outcome, nil); err != nil {
		t.Fatalf("CloseStartedRun with owner: %v", err)
	}
	if err := manager.CloseStartedRun(context.Background(), task.TaskID, run.RunID, "shiro", outcome, nil); err != nil {
		t.Fatalf("repeat CloseStartedRun with the same terminal outcome: %v", err)
	}
}

func startQueueBackedRunForClosure(t *testing.T) (*Manager, *persistencequeue.Queue[persistencequeue.PersistenceCommand], domaintask.Task, domaintask.Run) {
	return startQueueBackedRunForClosureAs(t, "shiro")
}

func startQueueBackedRunForClosureAs(t *testing.T, actorID string) (*Manager, *persistencequeue.Queue[persistencequeue.PersistenceCommand], domaintask.Task, domaintask.Run) {
	t.Helper()
	root, err := os.MkdirTemp(".", ".started-run-closure-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Errorf("remove queue-backed Task store: %v", err)
		}
	})
	store, err := taskpersistence.NewJSONLStoreWithOptions(root, taskpersistence.OpenOptions{Index: true, Persist: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close queue-backed Task store: %v", err)
		}
	})
	queue, err := persistencequeue.NewPersistenceQueue(8, 8<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := queue.Shutdown(ctx); err != nil {
			t.Errorf("shutdown queue-backed Task store queue: %v", err)
		}
	})
	manager := New(store, DefaultParallelLimits(), WithIDIndex())
	if err := manager.SetPersistenceQueue(queue); err != nil {
		t.Fatal(err)
	}
	task, run, err := manager.CreateAndStartRun(context.Background(), domaintask.Task{
		Title: "close", Route: domaintask.RouteGeneral, OwnerID: actorID, Assignee: actorID,
	}, domaintask.SharedRoleContext{})
	if err != nil {
		t.Fatal(err)
	}
	return manager, queue, task, run
}

// The caller's context has ended, as when a cancelled or expired tick fails the
// work: the write must not inherit that, and it must have a finite budget.
func TestCloseStartedRunIsDetachedFromTheCallerAndBounded(t *testing.T) {
	manager, probe, task, run := startRunForClosure(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := manager.CloseStartedRun(ctx, task.TaskID, run.RunID, "shiro", RunOutcomeOf(context.Canceled, ""), context.Canceled)

	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrStartedRunNotClosed) {
		t.Fatalf("CloseStartedRun = %v, want the cancellation alone", err)
	}
	probe.mu.Lock()
	defer probe.mu.Unlock()
	if len(probe.budgets) != 1 || probe.unbounded != 0 {
		t.Fatalf("terminal writes: %d bounded, %d unbounded, want exactly one bounded", len(probe.budgets), probe.unbounded)
	}
	if budget := probe.budgets[0]; budget <= 0 || budget > StartedRunTerminalWriteTimeout {
		t.Fatalf("terminal write budget = %s, want within (0, %s]", budget, StartedRunTerminalWriteTimeout)
	}
	if StartedRunTerminalWriteTimeout != 60*time.Second {
		t.Fatalf("StartedRunTerminalWriteTimeout = %s, want the 60s of the other terminal writes", StartedRunTerminalWriteTimeout)
	}
}

func TestCloseStartedRunReturnsAFailedWriteWithItsCause(t *testing.T) {
	refused := errors.New("terminal write refused")
	for _, tc := range []struct {
		name  string
		cause error
	}{
		{"with a cause", context.Canceled},
		{"without a cause", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, _, task, run := startRunForClosure(t, refused)

			err := manager.CloseStartedRun(context.Background(), task.TaskID, run.RunID, "shiro", RunOutcomeOf(tc.cause, ""), tc.cause)

			if !errors.Is(err, refused) || !errors.Is(err, ErrStartedRunNotClosed) {
				t.Fatalf("CloseStartedRun = %v, want the refused write marked as not closed", err)
			}
			if tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Fatalf("CloseStartedRun = %v, lost the cause %v", err, tc.cause)
			}
			got, getErr := manager.GetRun(context.Background(), run.RunID)
			if getErr != nil || got.Status != domaintask.RunStatusRunning {
				t.Fatalf("Run = %#v err=%v, want it still running because the write was refused", got, getErr)
			}
		})
	}
}

func TestCloseStartedRunRefusesAnOutcomeThatIsNotTerminal(t *testing.T) {
	manager, probe, task, run := startRunForClosure(t, nil)

	err := manager.CloseStartedRun(context.Background(), task.TaskID, run.RunID, "shiro", RunOutcome{Status: domaintask.StatusWaiting}, nil)

	if !errors.Is(err, ErrStartedRunNotClosed) {
		t.Fatalf("CloseStartedRun = %v, want the refusal marked as not closed", err)
	}
	probe.mu.Lock()
	defer probe.mu.Unlock()
	if probe.calls != 1 {
		t.Fatalf("Task transactions = %d, want only the admission: nothing is written for a non-terminal outcome", probe.calls)
	}
}

func TestAbortStartedRunClosesARunWhoseWorkNeverBegan(t *testing.T) {
	cases := []struct {
		name     string
		cause    error
		wantTask domaintask.Status
		wantRun  domaintask.RunStatus
	}{
		{"error", errors.New("create action refused"), domaintask.StatusFailed, domaintask.RunStatusFailed},
		{"deadline", context.DeadlineExceeded, domaintask.StatusFailed, domaintask.RunStatusFailed},
		{"cancellation", context.Canceled, domaintask.StatusCancelled, domaintask.RunStatusCancelled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, _, task, run := startRunForClosure(t, nil)

			err := manager.AbortStartedRun(context.Background(), task.TaskID, run.RunID, "shiro", tc.cause)

			if err != tc.cause {
				t.Fatalf("AbortStartedRun = %v, want the cause itself (%v)", err, tc.cause)
			}
			gotTask, getErr := manager.Get(context.Background(), task.TaskID)
			gotRun, runErr := manager.GetRun(context.Background(), run.RunID)
			if getErr != nil || runErr != nil {
				t.Fatalf("get task err=%v run err=%v", getErr, runErr)
			}
			if gotTask.Status != tc.wantTask || gotRun.Status != tc.wantRun {
				t.Fatalf("Task/Run = %s/%s, want %s/%s", gotTask.Status, gotRun.Status, tc.wantTask, tc.wantRun)
			}
		})
	}
}

func TestAbortStartedRunReturnsAFailedWriteWithItsCause(t *testing.T) {
	refused := errors.New("terminal write refused")
	cause := errors.New("create action refused")
	manager, _, task, run := startRunForClosure(t, refused)

	err := manager.AbortStartedRun(context.Background(), task.TaskID, run.RunID, "shiro", cause)

	if !errors.Is(err, cause) || !errors.Is(err, refused) || !errors.Is(err, ErrStartedRunNotClosed) {
		t.Fatalf("AbortStartedRun = %v, want the cause and the refused write, marked as not closed", err)
	}
}

// Aborting without a cause would record a success for work that never began, so
// it is refused as a failure instead.
func TestAbortStartedRunWithoutACauseIsAFailure(t *testing.T) {
	manager, _, task, run := startRunForClosure(t, nil)

	err := manager.AbortStartedRun(context.Background(), task.TaskID, run.RunID, "shiro", nil)

	if err == nil {
		t.Fatal("AbortStartedRun without a cause returned nil")
	}
	got, getErr := manager.Get(context.Background(), task.TaskID)
	if getErr != nil || got.Status != domaintask.StatusFailed {
		t.Fatalf("Task = %#v err=%v, want failed", got, getErr)
	}
}
