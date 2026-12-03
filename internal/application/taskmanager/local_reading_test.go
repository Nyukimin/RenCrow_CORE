package taskmanager

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	taskpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/task"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

func createCurrentLocalReading(t *testing.T, manager *Manager, actorID string) (domaintask.Task, uint64) {
	t.Helper()
	draft, activity := domaintask.NewLocalReadingActivity(actorID, modulecore.NewTaskID())
	created, err := manager.CreateCurrentActivity(context.Background(), draft, activity)
	if err != nil {
		t.Fatalf("CreateCurrentActivity(local reading): %v", err)
	}
	current, err := manager.SnapshotCurrentActivities(context.Background(), []string{actorID})
	if err != nil {
		t.Fatalf("SnapshotCurrentActivities(local reading): %v", err)
	}
	return created, current[actorID].Participant.Revision
}

func TestStartCurrentLocalReadingRunPromotesExactTaskAndRetryReturnsSameRun(t *testing.T) {
	store, err := taskpersistence.NewJSONLStoreWithOptions(t.TempDir(), taskpersistence.OpenOptions{Index: true})
	if err != nil {
		t.Fatal(err)
	}
	registerTaskStoreCleanup(t, store)
	manager := New(store, DefaultParallelLimits())
	ctx := context.Background()
	reading, revision := createCurrentLocalReading(t, manager, "mio")

	started, run, err := manager.StartCurrentLocalReadingRun(ctx, "mio", reading.TaskID, revision)
	if err != nil {
		t.Fatalf("StartCurrentLocalReadingRun() = (%#v, %#v, %v)", started, run, err)
	}
	if started.TaskID != reading.TaskID || started.Status != domaintask.StatusRunning || started.Activity == nil ||
		started.Activity.Kind != domaintask.ActivityKindHobby || started.Activity.Passive || !started.ReadOnly {
		t.Fatalf("started local reading Task=%#v", started)
	}
	if text, ok := domaintask.LocalReadingText(started); !ok || strings.TrimSpace(text) == "" {
		t.Fatalf("started Task has no recoverable local text: %#v", started)
	}
	if run.TaskID != reading.TaskID || run.Assignee != "mio" || run.Status != domaintask.RunStatusRunning || run.StartReason != domaintask.RunStartReasonFirst {
		t.Fatalf("issued Run=%#v", run)
	}

	current, err := manager.SnapshotCurrentActivities(ctx, []string{"mio"})
	if err != nil {
		t.Fatal(err)
	}
	retried, recoveredRun, err := manager.StartCurrentLocalReadingRun(ctx, "mio", reading.TaskID, current["mio"].Participant.Revision)
	if err != nil || retried.TaskID != reading.TaskID || recoveredRun.RunID != run.RunID {
		t.Fatalf("idempotent retry = (%#v, %#v, %v), want same Task and Run", retried, recoveredRun, err)
	}
	runs, err := manager.ListRuns(ctx, domaintask.RunFilter{TaskID: reading.TaskID})
	if err != nil || len(runs) != 1 {
		t.Fatalf("Runs=%+v err=%v, want exactly one Run", runs, err)
	}
}

func TestStartCurrentLocalReadingRunRejectsStaleRevisionWithoutEffects(t *testing.T) {
	store, err := taskpersistence.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	registerTaskStoreCleanup(t, store)
	manager := New(store, DefaultParallelLimits())
	reading, revision := createCurrentLocalReading(t, manager, "mio")

	if _, _, err := manager.StartCurrentLocalReadingRun(context.Background(), "mio", reading.TaskID, revision+1); !errors.Is(err, domaintask.ErrCurrentActivityConflict) {
		t.Fatalf("stale revision error=%v, want ErrCurrentActivityConflict", err)
	}
	unchanged, err := manager.Get(context.Background(), reading.TaskID)
	if err != nil || unchanged.Activity == nil || !unchanged.Activity.Passive {
		t.Fatalf("Task after stale start=%#v err=%v, want unchanged passive reading", unchanged, err)
	}
	runs, err := manager.ListRuns(context.Background(), domaintask.RunFilter{TaskID: reading.TaskID})
	if err != nil || len(runs) != 0 {
		t.Fatalf("Runs after stale start=%+v err=%v, want none", runs, err)
	}
}

func TestStartCurrentLocalReadingRunHonorsGlobalParallelLimit(t *testing.T) {
	store, err := taskpersistence.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	registerTaskStoreCleanup(t, store)
	manager := New(store, ParallelLimits{Global: 1})
	ctx := context.Background()
	if _, _, err := manager.CreateAndStartRun(ctx, domaintask.Task{Title: "active work", Route: domaintask.RouteGeneral, Assignee: "shiro"}, domaintask.SharedRoleContext{}); err != nil {
		t.Fatal(err)
	}
	reading, revision := createCurrentLocalReading(t, manager, "mio")
	if _, _, err := manager.StartCurrentLocalReadingRun(ctx, "mio", reading.TaskID, revision); !errors.Is(err, ErrParallelLimit) {
		t.Fatalf("parallel limit error=%v, want ErrParallelLimit", err)
	}
	unchanged, err := manager.Get(ctx, reading.TaskID)
	if err != nil || unchanged.Activity == nil || !unchanged.Activity.Passive {
		t.Fatalf("Task after capacity rejection=%#v err=%v, want unchanged passive reading", unchanged, err)
	}
	runs, err := manager.ListRuns(ctx, domaintask.RunFilter{TaskID: reading.TaskID})
	if err != nil || len(runs) != 0 {
		t.Fatalf("Runs after capacity rejection=%+v err=%v, want none", runs, err)
	}
}

func TestStartCurrentLocalReadingRunRollsBackPromotionWhenRunSaveFails(t *testing.T) {
	base, err := taskpersistence.NewJSONLStoreWithOptions(t.TempDir(), taskpersistence.OpenOptions{Index: true})
	if err != nil {
		t.Fatal(err)
	}
	registerTaskStoreCleanup(t, base)
	setup := New(base, DefaultParallelLimits())
	reading, revision := createCurrentLocalReading(t, setup, "mio")
	before, err := base.GetTask(context.Background(), reading.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	injected := errors.New("local reading Run append failed")
	manager := New(&faultTaskStore{Store: base, failOperation: "run", failErr: injected}, DefaultParallelLimits())
	if _, _, err := manager.StartCurrentLocalReadingRun(context.Background(), "mio", reading.TaskID, revision); !errors.Is(err, injected) {
		t.Fatalf("Run append error=%v, want injected failure", err)
	}
	after, err := base.GetTask(context.Background(), reading.TaskID)
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("Task after failed atomic promotion=%#v err=%v, want unchanged %#v", after, err, before)
	}
	current, err := base.CurrentActivityTasks(context.Background(), []string{"mio"})
	if err != nil || current["mio"].TaskID != reading.TaskID {
		t.Fatalf("current assignment after failed promotion=%#v err=%v, want original reading Task", current, err)
	}
	runs, err := base.ListRuns(context.Background(), domaintask.RunFilter{TaskID: reading.TaskID})
	if err != nil || len(runs) != 0 {
		t.Fatalf("Runs after failed promotion=%+v err=%v, want none", runs, err)
	}
}
