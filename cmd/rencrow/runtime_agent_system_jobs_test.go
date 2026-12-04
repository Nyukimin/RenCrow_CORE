package main

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentroutine"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

type systemJobRunnerStub struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (s *systemJobRunnerStub) Run(context.Context, string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	return s.err
}

func TestRunSystemJobCreatesCanonicalReceiptAndSupersedesPassiveReading(t *testing.T) {
	ctx := context.Background()
	tasks, closeTasks := newCurrentActivityTestOwner(t)
	defer closeTasks()
	job := scheduledSystemJob{label: "com.rencrow.lyrics-collector", title: "歌詞収集", job: config.RoutineSystemJobConfig{Enabled: true, ActorID: "mio"}}
	readingID := modulecore.NewTaskID()
	reading, activity := domaintask.NewLocalReadingActivity("mio", readingID)
	if _, err := tasks.CreateCurrentActivity(ctx, reading, activity); err != nil {
		t.Fatalf("create passive reading placeholder: %v", err)
	}
	store, err := agentroutine.Open(filepath.Join(t.TempDir(), "routine.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	checkpoint := agentroutine.SystemJobCheckpoint{ActorID: "mio", JobLabel: job.label,
		OccurrenceKey: time.Date(2026, 12, 4, 4, 15, 0, 0, time.UTC).Format(time.RFC3339),
		State:         agentroutine.SystemJobCheckpointPlanned, TaskID: modulecore.NewTaskID()}
	checkpoint, err = store.SaveSystemJobCheckpoint(ctx, checkpoint, 0)
	if err != nil {
		t.Fatal(err)
	}
	runner := &systemJobRunnerStub{}
	runtime := &agentRoutineRuntime{cfg: &config.Config{}, store: store, tasks: tasks, ownerID: "rencrow-owner",
		systemJobRunner: runner, systemJobReleased: func(context.Context, string) (bool, error) { return true, nil }}
	if err := runtime.runSystemJob(ctx, make(chan struct{}), "mio", job, checkpoint); err != nil {
		t.Fatalf("run system job: %v", err)
	}
	if runner.calls != 1 {
		t.Fatalf("runner calls=%d, want one", runner.calls)
	}
	started, err := tasks.Get(ctx, checkpoint.TaskID)
	if err != nil || started.ModuleID != "system_jobs" || started.Route != domaintask.RouteOperations || started.Status != domaintask.StatusSucceeded {
		t.Fatalf("canonical system job Task=%+v err=%v", started, err)
	}
	prior, err := tasks.Get(ctx, readingID)
	if err != nil || prior.Status != domaintask.StatusCancelled {
		t.Fatalf("passive placeholder status=%s err=%v, want cancelled", prior.Status, err)
	}
	stored, ok, err := store.LoadSystemJobCheckpoint(ctx, "mio", job.label)
	if err != nil || !ok || stored.State != agentroutine.SystemJobCheckpointSucceeded || stored.RunID == "" {
		t.Fatalf("successful checkpoint=%+v found=%t err=%v", stored, ok, err)
	}
}

func TestRunSystemJobFailureClosesCanonicalRun(t *testing.T) {
	ctx := context.Background()
	tasks, closeTasks := newCurrentActivityTestOwner(t)
	defer closeTasks()
	job := scheduledSystemJob{label: "com.rencrow.log-rotate-guard", title: "ログ整理", job: config.RoutineSystemJobConfig{Enabled: true, ActorID: "mio"}}
	occurrenceKey := time.Date(2026, 12, 4, 4, 20, 0, 0, time.UTC).Format(time.RFC3339)
	store, err := agentroutine.Open(filepath.Join(t.TempDir(), "routine.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	checkpoint, err := store.SaveSystemJobCheckpoint(ctx, agentroutine.SystemJobCheckpoint{ActorID: "mio", JobLabel: job.label,
		OccurrenceKey: occurrenceKey, State: agentroutine.SystemJobCheckpointPlanned, TaskID: modulecore.NewTaskID()}, 0)
	if err != nil {
		t.Fatal(err)
	}
	runnerErr := errors.New("system job failed")
	runner := &systemJobRunnerStub{err: runnerErr}
	runtime := &agentRoutineRuntime{cfg: &config.Config{}, store: store, tasks: tasks, ownerID: "rencrow-owner",
		systemJobRunner: runner, systemJobReleased: func(context.Context, string) (bool, error) { return true, nil }}
	if err := runtime.runSystemJob(ctx, make(chan struct{}), "mio", job, checkpoint); !errors.Is(err, runnerErr) {
		t.Fatalf("run system job error=%v, want runner failure", err)
	}
	runs, err := tasks.ListRuns(ctx, domaintask.RunFilter{TaskID: checkpoint.TaskID, Limit: 5})
	if err != nil || len(runs) != 1 || runs[0].Status != domaintask.RunStatusFailed {
		t.Fatalf("failed system job Run=%+v err=%v, want one failed Run", runs, err)
	}
}

func TestRunSystemJobCheckpointWriteFailureClosesIssuedRun(t *testing.T) {
	ctx := context.Background()
	tasks, closeTasks := newCurrentActivityTestOwner(t)
	defer closeTasks()
	job := scheduledSystemJob{label: "com.rencrow.log-rotate-guard", title: "ログ整理", job: config.RoutineSystemJobConfig{Enabled: true, ActorID: "mio"}}
	checkpoint := agentroutine.SystemJobCheckpoint{ActorID: "mio", JobLabel: job.label,
		OccurrenceKey: time.Date(2026, 12, 4, 4, 22, 0, 0, time.UTC).Format(time.RFC3339), State: agentroutine.SystemJobCheckpointPlanned, TaskID: modulecore.NewTaskID()}
	storePath := filepath.Join(t.TempDir(), "routine.sqlite")
	store, err := agentroutine.Open(storePath)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err = store.SaveSystemJobCheckpoint(ctx, checkpoint, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	runner := &systemJobRunnerStub{}
	runtime := &agentRoutineRuntime{cfg: &config.Config{}, store: store, tasks: tasks, ownerID: "rencrow-owner",
		systemJobRunner: runner, systemJobReleased: func(context.Context, string) (bool, error) { return true, nil }}
	if err := runtime.runSystemJob(ctx, make(chan struct{}), "mio", job, checkpoint); err == nil {
		t.Fatal("checkpoint write failure returned nil")
	}
	runs, err := tasks.ListRuns(ctx, domaintask.RunFilter{TaskID: checkpoint.TaskID, Limit: 5})
	if err != nil || len(runs) != 1 || runs[0].Status != domaintask.RunStatusFailed {
		t.Fatalf("checkpoint-failure Run=%+v err=%v, want one failed Run", runs, err)
	}
	store, err = agentroutine.Open(storePath)
	if err != nil {
		t.Fatal(err)
	}
	runtime.store = store
	if err := runtime.runSystemJob(ctx, make(chan struct{}), "mio", job, checkpoint); err != nil {
		t.Fatalf("reconcile terminal checkpoint: %v", err)
	}
	if runner.calls != 0 {
		t.Fatalf("terminal retry replayed system job %d times", runner.calls)
	}
	stored, ok, err := store.LoadSystemJobCheckpoint(ctx, "mio", job.label)
	if err != nil || !ok || stored.State != agentroutine.SystemJobCheckpointFailed {
		t.Fatalf("reconciled checkpoint=%+v found=%t err=%v, want failed", stored, ok, err)
	}
	_ = store.Close()
}

func TestRunSystemJobStaleCheckpointDoesNotCloseWinnerOrReplay(t *testing.T) {
	ctx := context.Background()
	tasks, closeTasks := newCurrentActivityTestOwner(t)
	defer closeTasks()
	job := scheduledSystemJob{label: "com.rencrow.log-rotate-guard", title: "ログ整理", job: config.RoutineSystemJobConfig{Enabled: true, ActorID: "mio"}}
	checkpoint := agentroutine.SystemJobCheckpoint{ActorID: "mio", JobLabel: job.label,
		OccurrenceKey: time.Date(2026, 12, 4, 4, 25, 0, 0, time.UTC).Format(time.RFC3339), State: agentroutine.SystemJobCheckpointPlanned, TaskID: modulecore.NewTaskID()}
	store, err := agentroutine.Open(filepath.Join(t.TempDir(), "routine.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	checkpoint, err = store.SaveSystemJobCheckpoint(ctx, checkpoint, 0)
	if err != nil {
		t.Fatal(err)
	}
	runner := &systemJobRunnerStub{}
	newRuntime := func() *agentRoutineRuntime {
		return &agentRoutineRuntime{cfg: &config.Config{}, store: store, tasks: tasks, ownerID: "rencrow-owner",
			systemJobRunner: runner, systemJobReleased: func(context.Context, string) (bool, error) { return true, nil }}
	}
	results := make(chan error, 2)
	go func() { results <- newRuntime().runSystemJob(ctx, make(chan struct{}), "mio", job, checkpoint) }()
	go func() { results <- newRuntime().runSystemJob(ctx, make(chan struct{}), "mio", job, checkpoint) }()
	first, second := <-results, <-results
	if (first == nil) == (second == nil) {
		t.Fatalf("concurrent stale checkpoint results = %v, %v; want one conflict", first, second)
	}
	if runner.calls != 1 {
		t.Fatalf("runner calls=%d, want exactly one winner execution", runner.calls)
	}
	runs, err := tasks.ListRuns(ctx, domaintask.RunFilter{TaskID: checkpoint.TaskID, Limit: 5})
	if err != nil || len(runs) != 1 || runs[0].Status != domaintask.RunStatusSucceeded {
		t.Fatalf("winner Run=%+v err=%v, want one succeeded Run", runs, err)
	}
}

func TestRunSystemJobDoesNotReplayRunningCheckpointAndClosesUnknownRun(t *testing.T) {
	ctx := context.Background()
	tasks, closeTasks := newCurrentActivityTestOwner(t)
	defer closeTasks()
	job := scheduledSystemJob{label: "com.rencrow.log-rotate-guard", title: "ログ整理", job: config.RoutineSystemJobConfig{Enabled: true, ActorID: "mio"}}
	taskID := modulecore.NewTaskID()
	occurrenceKey := time.Date(2026, 12, 4, 4, 10, 0, 0, time.UTC).Format(time.RFC3339)
	started, run, err := tasks.CreateAndStartActivityRun(ctx, domaintask.Task{TaskID: taskID, Title: job.title, ModuleID: "system_jobs", OwnerID: "rencrow-owner", Assignee: "mio", Route: domaintask.RouteOperations, Evidence: []string{"system_job_occurrence:" + occurrenceKey}},
		domaintask.ActivityMetadata{Kind: domaintask.ActivityKindRoutine, Label: job.title, Phase: "running",
			Participants: []domaintask.ActivityParticipant{{ActorID: "mio"}}}, domaintask.SharedRoleContext{})
	if err != nil || run.RunID == "" || started.TaskID != taskID {
		t.Fatalf("create canonical in-flight Task/Run = %s/%s, %v", started.TaskID, run.RunID, err)
	}
	store, err := agentroutine.Open(filepath.Join(t.TempDir(), "routine.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	checkpoint := agentroutine.SystemJobCheckpoint{ActorID: "mio", JobLabel: job.label,
		OccurrenceKey: occurrenceKey, State: agentroutine.SystemJobCheckpointRunning, TaskID: taskID, RunID: run.RunID}
	checkpoint, err = store.SaveSystemJobCheckpoint(ctx, checkpoint, 0)
	if err != nil {
		t.Fatal(err)
	}
	runner := &systemJobRunnerStub{}
	runtime := &agentRoutineRuntime{store: store, tasks: tasks, systemJobRunner: runner}
	if err := runtime.runSystemJob(ctx, make(chan struct{}), "mio", job, checkpoint); err != nil {
		t.Fatalf("recover uncertain system job: %v", err)
	}
	if runner.calls != 0 {
		t.Fatalf("recovered running occurrence replayed CLI %d times", runner.calls)
	}
	runs, err := tasks.ListRuns(ctx, domaintask.RunFilter{TaskID: taskID, Limit: 5})
	if err != nil || len(runs) != 1 || runs[0].Status != domaintask.RunStatusFailed {
		t.Fatalf("recovered canonical Run=%+v err=%v, want failed", runs, err)
	}
	stored, ok, err := store.LoadSystemJobCheckpoint(ctx, "mio", job.label)
	if err != nil || !ok || stored.State != agentroutine.SystemJobCheckpointUnknown {
		t.Fatalf("recovered checkpoint=%+v found=%t err=%v", stored, ok, err)
	}
}

func TestRunSystemJobRechecksPausedActorBeforeCreatingTask(t *testing.T) {
	ctx := context.Background()
	tasks, closeTasks := newCurrentActivityTestOwner(t)
	defer closeTasks()
	store, err := agentroutine.Open(filepath.Join(t.TempDir(), "routine.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	job := scheduledSystemJob{label: "com.rencrow.fxembed-daily", title: "FxEmbedの取得確認", job: config.RoutineSystemJobConfig{Enabled: true, ActorID: "mio"}}
	checkpoint, err := store.SaveSystemJobCheckpoint(ctx, agentroutine.SystemJobCheckpoint{ActorID: "mio", JobLabel: job.label,
		OccurrenceKey: time.Date(2026, 12, 4, 4, 10, 0, 0, time.UTC).Format(time.RFC3339), State: agentroutine.SystemJobCheckpointPlanned, TaskID: modulecore.NewTaskID()}, 0)
	if err != nil {
		t.Fatal(err)
	}
	runner := &systemJobRunnerStub{}
	runtime := &agentRoutineRuntime{cfg: &config.Config{Heartbeat: config.HeartbeatConfig{PausedActors: []string{"mio"}}}, store: store, tasks: tasks, systemJobRunner: runner}
	err = runtime.runSystemJob(ctx, make(chan struct{}), "mio", job, checkpoint)
	if err != agentheartbeat.ErrActorPaused || runner.calls != 0 {
		t.Fatalf("paused execution err=%v runner calls=%d, want ErrActorPaused and zero calls", err, runner.calls)
	}
	items, err := tasks.List(ctx, domaintask.Filter{Assignee: "mio", Limit: 10})
	if err != nil || len(items) != 0 {
		t.Fatalf("paused actor Task count=%d err=%v, want zero", len(items), err)
	}
}
