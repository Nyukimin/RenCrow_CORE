package taskmanager

import (
	"context"
	"errors"
	"fmt"

	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

// StartCurrentLocalReadingRun promotes the exact current local-reading Task to
// active Hobby work and issues its first Run under the activity assignment
// transaction. A retry after the transaction committed returns the same active
// Run instead of issuing a duplicate.
func (m *Manager) StartCurrentLocalReadingRun(
	ctx context.Context,
	actorID string,
	expectedTaskID modulecore.TaskID,
	expectedRevision uint64,
) (domaintask.Task, domaintask.Run, error) {
	if ctx == nil || m == nil || m.store == nil {
		return domaintask.Task{}, domaintask.Run{}, errors.New("local reading Task owner is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return domaintask.Task{}, domaintask.Run{}, err
	}
	if !canonicalActivityActor(actorID) || expectedTaskID.Validate() != nil || expectedRevision == 0 {
		return domaintask.Task{}, domaintask.Run{}, domaintask.ErrCurrentActivityInvalid
	}
	if _, ok := m.store.(domaintask.ActivityTaskTransaction); !ok {
		return domaintask.Task{}, domaintask.Run{}, domaintask.ErrActivityTaskWriterUnsupported
	}

	var started domaintask.Task
	var issued domaintask.Run
	err := m.activityTransaction(ctx, []modulecore.TaskID{expectedTaskID}, func(store Store) error {
		txManager := m.withStore(store)
		task, err := store.GetTask(ctx, expectedTaskID)
		if err != nil {
			return err
		}
		if !isLocalReadingTask(task, actorID) || task.Activity == nil || task.Status != domaintask.StatusRunning {
			return fmt.Errorf("%w: local reading Task is no longer startable", ErrRunConflict)
		}
		current, err := readCurrentActivityTasks(ctx, store, []string{actorID})
		if err != nil {
			return err
		}
		currentTask, found := current[actorID]
		participant, hasParticipant := currentParticipant(currentTask, actorID)
		if !found || currentTask.TaskID != expectedTaskID || !hasParticipant || !participant.IsCurrent || participant.Revision != expectedRevision {
			return domaintask.ErrCurrentActivityConflict
		}
		runs, err := store.ListRuns(ctx, domaintask.RunFilter{TaskID: expectedTaskID})
		if err != nil {
			return err
		}
		if !task.Activity.Passive {
			currentRun, err := activeRun(runs)
			if err != nil {
				return err
			}
			if task.Activity.Phase != "reading" || currentRun == nil || currentRun.Assignee != actorID {
				return fmt.Errorf("%w: promoted local reading Task has no recoverable active Run", ErrRunConflict)
			}
			started, issued = task, *currentRun
			return nil
		}
		if len(runs) != 0 {
			return fmt.Errorf("%w: passive local reading Task already has Run history", ErrRunConflict)
		}

		promoted := *task.Activity
		if promoted.Revision == ^uint64(0) {
			return errors.New("activity revision overflow")
		}
		promoted.Passive = false
		promoted.Phase = "reading"
		promoted.Revision++
		task.Activity = &promoted
		allowed, reason, err := txManager.canStartInTransaction(ctx, task)
		if err != nil {
			return err
		}
		if !allowed {
			return fmt.Errorf("%w: %s", ErrParallelLimit, reason)
		}

		writer, ok := store.(domaintask.ActivityTaskWriter)
		if !ok {
			return domaintask.ErrActivityTaskWriterUnsupported
		}
		task.UpdatedAt = txManager.now()
		if err := writer.SaveTaskActivity(ctx, task); err != nil {
			return err
		}
		started, issued, err = txManager.startWithReason(ctx, expectedTaskID, domaintask.RunStartReasonFirst)
		return err
	})
	if err != nil {
		return domaintask.Task{}, domaintask.Run{}, err
	}
	return started, issued, nil
}

func isLocalReadingTask(task domaintask.Task, actorID string) bool {
	if task.TaskID == "" || task.Assignee != actorID || task.Route != domaintask.RouteGeneral ||
		task.Activity == nil || task.Activity.Kind != domaintask.ActivityKindHobby {
		return false
	}
	if task.IsBookshelfReading() {
		return true
	}
	_, ok := domaintask.LocalReadingText(task)
	return ok
}
