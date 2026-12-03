package taskmanager

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/persistencequeue"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

// Failure knowledge: docs/調査/*Run開始後の早期失敗でRunを閉じない_FailureKnowledge.md.
//
// A Run holds an execution slot until it is closed. A function that starts a
// Run (CreateAndStartRun) owns the obligation to close it on every path that
// ends after the start, including the paths that fail while the function is
// still preparing its work. CloseStartedRun is the one way such a function
// closes a Run it started. It holds the rule that was fixed for Memory
// Promotion and is shared by every caller:
//
//  1. The write is detached from the caller's cancellation, because a
//     cancelled or expired caller must still record how the run ended.
//  2. A queue-backed Task owner uses an independent persistence admission for
//     the terminal write, never a caller's exhausted admission.
//  3. The write has a finite budget of its own (StartedRunTerminalWriteTimeout).
//  4. How the run ended is classified by RunOutcomeOf: a cancellation is
//     cancelled; an expired deadline and any other error are failed.
//  5. A write that fails is returned together with the cause and marked with
//     ErrStartedRunNotClosed. It is never dropped.

// StartedRunTerminalWriteTimeout is the budget of one terminal write of a Run
// the caller started. It is detached from the caller's context, so it must
// outlast the stores: every Task and Action transaction reads the whole
// history, and on the production host one write took 7 to 11 seconds
// (2026-10-12). It is the same rule and value as the other terminal writes
// (Heartbeat, OPS ingress, Tool attempts). Each write gets its own budget.
const StartedRunTerminalWriteTimeout = 60 * time.Second

const (
	startedRunCompletionRetryInitialDelay = 100 * time.Millisecond
	startedRunCompletionRetryMaxDelay     = time.Second
)

// ErrStartedRunNotClosed marks an error that carries a failed terminal write:
// the Run, and with it the Task, is still running and holds its execution slot.
// A caller that does not report a plain cancellation must still report an error
// that carries this marker, because a cancelled run is the likely moment for the
// terminal write to fail too.
var ErrStartedRunNotClosed = errors.New("started run was not closed")

type startedRunCompletionFailure struct {
	err error
}

func (e *startedRunCompletionFailure) Error() string {
	if e == nil || e.err == nil {
		return "started run completion failed"
	}
	return e.err.Error()
}

func (e *startedRunCompletionFailure) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

// StartedRunCloseErrorCode returns a safe, allowlisted diagnostic for the
// TaskManager close failure in an error returned by CloseStartedRun. It
// deliberately ignores any separate work/provider cause joined into the error.
func StartedRunCloseErrorCode(err error) string {
	var failure *startedRunCompletionFailure
	if !errors.As(err, &failure) || failure == nil {
		return "other"
	}
	var coded interface{ CauseCode() string }
	if errors.As(failure.err, &coded) {
		switch coded.CauseCode() {
		case "state_lock", "sync_writer", "concurrent_admitted", "index_lock", "store_lock", "transaction_lock":
			return "task_admission_busy_" + coded.CauseCode()
		}
	}
	if errors.Is(failure.err, context.DeadlineExceeded) {
		return "deadline_exceeded"
	}
	if errors.Is(failure.err, context.Canceled) {
		return "cancelled"
	}
	return "other"
}

// RunOutcome is how a started Run ended: the terminal status of its Task and
// the summary recorded with it.
type RunOutcome struct {
	Status  domaintask.Status
	Summary string
}

// RunOutcomeOf classifies the result of the work a Run was started for. A nil
// error is succeeded with successSummary. A cancellation is cancelled. An
// expired deadline and every other error are failed. The summary of a failure is
// the error text.
//
// A caller whose outcome is not an error (a recorded playback result) builds a
// RunOutcome directly.
func RunOutcomeOf(operationErr error, successSummary string) RunOutcome {
	switch {
	case operationErr == nil:
		return RunOutcome{Status: domaintask.StatusSucceeded, Summary: successSummary}
	case errors.Is(operationErr, context.Canceled):
		return RunOutcome{Status: domaintask.StatusCancelled, Summary: operationErr.Error()}
	default:
		return RunOutcome{Status: domaintask.StatusFailed, Summary: operationErr.Error()}
	}
}

// CloseStartedRun closes a Run the caller started with CreateAndStartRun, and
// its Task, with the given outcome. actorID is the actor the Run was started
// for. A queue-backed owner reserves a separate terminal-write admission and
// binds the completion CAS to actorID. An unqueued owner uses the synchronous
// path without any caller admission. A matching terminal Run is verified
// idempotently. It returns cause when the Run was closed, so a caller can write
// `return tasks.CloseStartedRun(ctx, ..., RunOutcomeOf(err, ""), err)`: that
// returns err and nil for a nil err. When the write fails it returns the failure
// joined with cause and marked with ErrStartedRunNotClosed; with a nil cause
// that error alone is returned, so a non-nil result always means the caller has
// to report a problem even though its own work succeeded.
//
// Call it on every path that ends after the start. It never relies on ctx
// staying alive, and it closes only the Run and Task: the Action and Attempt of
// the work belong to the Action owner and are closed first.
func (m *Manager) CloseStartedRun(ctx context.Context, taskID modulecore.TaskID, runID modulecore.RunID, actorID string, outcome RunOutcome, cause error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(actorID) == "" {
		return errors.Join(cause, fmt.Errorf("%w: actor_id is required", ErrStartedRunNotClosed))
	}
	switch outcome.Status {
	case domaintask.StatusSucceeded, domaintask.StatusFailed, domaintask.StatusCancelled:
	default:
		return errors.Join(cause, fmt.Errorf("%w: run outcome status %q is not terminal", ErrStartedRunNotClosed, outcome.Status))
	}
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), StartedRunTerminalWriteTimeout)
	defer cancel()
	var err error
	if m.RunCompletionAdmissionAvailable() {
		delay := startedRunCompletionRetryInitialDelay
		for {
			ticket, admitErr := m.admitRunCompletionForActor(closeCtx, taskID, runID, actorID, outcome.Status, outcome.Summary, "")
			if admitErr == nil {
				err = m.WaitRunCompletion(closeCtx, ticket, taskID, runID, outcome.Status)
				if err == nil {
					err = m.VerifyRunCompletion(closeCtx, taskID, runID, actorID, outcome.Status)
				}
				break
			}
			if ticket != 0 || !isTaskAdmissionBusy(admitErr) {
				err = admitErr
				break
			}
			select {
			case <-closeCtx.Done():
				err = errors.Join(admitErr, closeCtx.Err())
			case <-time.After(delay):
				delay = min(delay*2, startedRunCompletionRetryMaxDelay)
				// A new admission re-reads the exact Run and repeats the owner CAS;
				// only pre-ticket busy rejection reaches this retry path.
				continue
			}
			break
		}
	} else {
		run, loadErr := m.GetRun(closeCtx, runID)
		if loadErr != nil {
			err = fmt.Errorf("load run for completion: %w", loadErr)
		} else if run.TaskID != taskID {
			err = fmt.Errorf("%w: task and run ownership do not match", ErrRunConflict)
		} else if run.Status != domaintask.RunStatusRunning {
			err = m.VerifyRunCompletion(persistencequeue.WithAdmission(closeCtx, nil), taskID, runID, actorID, outcome.Status)
		} else {
			_, err = m.CompleteRun(persistencequeue.WithAdmission(closeCtx, nil), taskID, runID, actorID, outcome.Status, outcome.Summary, "")
		}
	}
	if err != nil {
		failure := &startedRunCompletionFailure{err: err}
		return errors.Join(cause, fmt.Errorf("%w: complete run: %w", ErrStartedRunNotClosed, failure))
	}
	return cause
}

func isTaskAdmissionBusy(err error) bool {
	var busy interface{ TaskAdmissionBusy() bool }
	return errors.As(err, &busy) && busy.TaskAdmissionBusy()
}

// AbortStartedRun closes a Run whose work never began, because the preparation
// that follows CreateAndStartRun failed with cause (binding the identity,
// creating the Action). It is CloseStartedRun with the outcome RunOutcomeOf
// gives that cause, and it returns cause the same way: unchanged when the Run
// was closed, joined with the failed write and marked ErrStartedRunNotClosed
// when it was not. A nil cause is a caller error and is reported as a failure.
func (m *Manager) AbortStartedRun(ctx context.Context, taskID modulecore.TaskID, runID modulecore.RunID, actorID string, cause error) error {
	if cause == nil {
		cause = errors.New("started run aborted without a cause")
	}
	return m.CloseStartedRun(ctx, taskID, runID, actorID, RunOutcomeOf(cause, ""), cause)
}
