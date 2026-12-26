package main

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentroutine"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/taskmanager"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/systemjobcli"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

type scheduledSystemJob struct {
	label, title string
	job          config.RoutineSystemJobConfig
}

const systemJobModuleID = "system_jobs"

func systemJobsForConfig(jobs config.RoutineSystemJobsConfig) []scheduledSystemJob {
	return []scheduledSystemJob{
		{label: systemjobcli.JobComfyUIHousekeeping, title: "ComfyUI保守", job: jobs.ComfyUIHousekeeping},
		{label: systemjobcli.JobLogRotateGuard, title: "ログ整理", job: jobs.LogRotateGuard},
		{label: systemjobcli.JobLyricsCollector, title: "歌詞収集", job: jobs.LyricsCollector},
		{label: systemjobcli.JobFxEmbedDaily, title: "FxEmbedの取得確認", job: jobs.FxEmbedDaily},
	}
}

func (r *agentRoutineRuntime) systemJobTimerReleased(ctx context.Context, label string) (bool, error) {
	if r.systemJobReleased != nil {
		return r.systemJobReleased(ctx, label)
	}
	return systemJobTimerReleased(ctx, label)
}

func (r *agentRoutineRuntime) systemJobScheduleSnapshot(ctx context.Context, now time.Time) (viewer.SystemJobsSnapshot, error) {
	r.systemJobsMu.Lock()
	defer r.systemJobsMu.Unlock()
	if now.Before(r.systemJobsSnapshotUntil) {
		return r.systemJobsSnapshot, nil
	}
	snapshot, err := r.systemJobsReader.ReadSystemJobs(ctx)
	if err != nil || ctx.Err() != nil {
		return viewer.SystemJobsSnapshot{}, errors.Join(err, ctx.Err())
	}
	r.systemJobsSnapshot = snapshot
	r.systemJobsSnapshotUntil = now.Add(time.Minute)
	return snapshot, nil
}

type dueSystemJobCandidate struct {
	job   scheduledSystemJob
	state agentroutine.SystemJobCheckpoint
}

func (r *agentRoutineRuntime) systemJobsDueWork(ctx context.Context, actorID string) (agentheartbeat.Work, bool, error) {
	if r == nil || r.cfg == nil || r.store == nil || r.systemJobsReader == nil || r.tasks == nil {
		return agentheartbeat.Work{}, false, nil
	}
	now := r.now().In(r.location())
	var candidates []dueSystemJobCandidate
	for _, job := range systemJobsForConfig(r.cfg.Heartbeat.Routine.SystemJobs) {
		if !job.job.Enabled || job.job.ActorID != actorID {
			continue
		}
		state, due, err := r.systemJobDueCheckpoint(ctx, actorID, job.label, now)
		if err != nil {
			return agentheartbeat.Work{}, false, err
		}
		if due {
			candidates = append(candidates, dueSystemJobCandidate{job, state})
		}
	}
	if len(candidates) == 0 {
		return agentheartbeat.Work{}, false, nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].state.OccurrenceKey < candidates[j].state.OccurrenceKey
	})
	selected := candidates[0]
	at, err := time.Parse(time.RFC3339, selected.state.OccurrenceKey)
	if err != nil {
		return agentheartbeat.Work{}, false, err
	}
	return agentheartbeat.Work{
		ID:       "system-job:" + actorID + ":" + selected.job.label + ":" + selected.state.OccurrenceKey,
		Priority: task.PriorityLow, CreatedAt: at, ActivityKind: agentheartbeat.ActivityKindRoutine,
		Run: func(runCtx context.Context, stop <-chan struct{}) error {
			return r.runSystemJob(runCtx, stop, actorID, selected.job, selected.state)
		},
	}, true, nil
}

func (r *agentRoutineRuntime) systemJobDueCheckpoint(ctx context.Context, actorID, label string, now time.Time) (agentroutine.SystemJobCheckpoint, bool, error) {
	cp, exists, err := r.store.LoadSystemJobCheckpoint(ctx, actorID, label)
	if err != nil {
		return cp, false, err
	}
	// Finish or reconcile the admitted occurrence before considering another.
	// A running checkpoint needs reconciliation even if its definition vanished.
	if cp.State == agentroutine.SystemJobCheckpointRunning {
		return cp, true, nil
	}
	if cp.State == agentroutine.SystemJobCheckpointPrepared || cp.State == agentroutine.SystemJobCheckpointPlanned {
		released, err := r.systemJobTimerReleased(ctx, label)
		return cp, released, err
	}
	snapshot, err := r.systemJobScheduleSnapshot(ctx, now)
	if err != nil {
		return cp, false, err
	}
	record, ok := canonicalConfiguredSystemJob(snapshot, label, actorID)
	if !ok {
		return cp, false, nil
	}
	_, key, due, err := latestSystemJobOccurrence(record.Schedule, now)
	if err != nil || !due || cp.OccurrenceKey >= key {
		return cp, false, err
	}
	released, err := r.systemJobTimerReleased(ctx, label)
	if err != nil || !released {
		return cp, false, err
	}
	next := agentroutine.SystemJobCheckpoint{ActorID: actorID, JobLabel: label, OccurrenceKey: key, State: agentroutine.SystemJobCheckpointBaseline}
	if exists {
		next.State = agentroutine.SystemJobCheckpointPlanned
		next.TaskID = modulecore.NewTaskID()
	}
	next, err = r.store.SaveSystemJobCheckpoint(ctx, next, cp.Revision)
	if errors.Is(err, agentroutine.ErrConflict) {
		return cp, false, nil
	}
	return next, exists && err == nil, err
}

func canonicalConfiguredSystemJob(snapshot viewer.SystemJobsSnapshot, label, actorID string) (viewer.SystemJobRecord, bool) {
	match := -1
	matches := 0
	for i, record := range snapshot.Records {
		if record.Label == label && record.ConfiguredActorID == actorID && record.DefinitionState == "observed" {
			match, matches = i, matches+1
		}
	}
	if matches != 1 {
		return viewer.SystemJobRecord{}, false
	}
	record := snapshot.Records[match]
	if record.SourceID != "system_launch_daemons" && record.SourceID != "user_launch_agents" {
		return viewer.SystemJobRecord{}, false
	}
	if record.SourceID == "system_launch_daemons" && record.Domain != "system" {
		return viewer.SystemJobRecord{}, false
	}
	if record.SourceID == "user_launch_agents" && !strings.HasPrefix(record.Domain, "user/") {
		return viewer.SystemJobRecord{}, false
	}
	return record, true
}

func (r *agentRoutineRuntime) runSystemJob(ctx context.Context, stop <-chan struct{}, actorID string, job scheduledSystemJob, checkpoint agentroutine.SystemJobCheckpoint) error {
	if checkpoint.State == agentroutine.SystemJobCheckpointRunning {
		return r.recoverRunningSystemJob(ctx, actorID, job, checkpoint)
	}
	if checkpoint.State == agentroutine.SystemJobCheckpointUnknown || checkpoint.TaskID == "" {
		return nil
	}
	if !job.job.Enabled || job.job.ActorID != actorID {
		return nil
	}
	_, paused := pausedHeartbeatActors(r.cfg.Heartbeat.PausedActors)[actorID]
	if r.deps != nil && r.deps.agentHeartbeat != nil {
		paused = r.deps.agentHeartbeat.AutomaticPaused(actorID)
	}
	if paused {
		return agentheartbeat.ErrActorPaused
	}
	activityCtx, cancel := context.WithCancel(ctx)
	stopDone := make(chan struct{})
	go func() {
		defer close(stopDone)
		select {
		case <-stop:
			cancel()
		case <-activityCtx.Done():
		}
	}()
	defer func() { cancel(); <-stopDone }()
	if routineStopRequested(activityCtx, stop) {
		return nil
	}
	released, err := r.systemJobTimerReleased(ctx, job.label)
	if err != nil || !released {
		return errors.Join(err, errors.New("native system job timer is not released"))
	}
	taskID := checkpoint.TaskID
	started, err := r.tasks.Get(ctx, taskID)
	var runID modulecore.RunID
	var issued bool
	if err != nil {
		if !errors.Is(err, task.ErrNotFound) {
			return err
		}
		route := task.RouteOperations
		if job.label == systemjobcli.JobFxEmbedDaily {
			route = task.RouteGeneral
		}
		activity := task.ActivityMetadata{Kind: task.ActivityKindRoutine, Label: job.title, Phase: "running",
			Participants: []task.ActivityParticipant{{ActorID: actorID}}}
		draft := task.Task{TaskID: taskID, Title: job.title, ModuleID: systemJobModuleID, OwnerID: r.ownerID, Assignee: actorID,
			Route: route, Priority: task.PriorityLow, Evidence: []string{"system_job_occurrence:" + checkpoint.OccurrenceKey}}
		var run task.Run
		started, run, err = r.tasks.CreateAndStartActivityRun(ctx, draft, activity, task.SharedRoleContext{})
		if err != nil {
			return err
		}
		runID = run.RunID
		issued = true
	} else {
		if started.ModuleID != systemJobModuleID || started.Assignee != actorID || started.Title != job.title || started.Activity == nil || started.Activity.Kind != task.ActivityKindRoutine ||
			!containsSystemJobOccurrenceEvidence(started.Evidence, checkpoint.OccurrenceKey) {
			return errors.New("preallocated system job Task does not match its checkpoint")
		}
		runs, listErr := r.tasks.ListRuns(ctx, task.RunFilter{TaskID: taskID, Limit: 10})
		if listErr != nil || len(runs) != 1 {
			return errors.Join(listErr, errors.New("preallocated system job Task has no unique canonical Run"))
		}
		runID = runs[0].RunID
		if isTerminalSystemJobRunStatus(runs[0].Status) {
			return r.reconcileTerminalSystemJobCheckpoint(ctx, checkpoint, started.TaskID, runID, runs[0].Status)
		}
	}
	// A failed CAS belongs to another invocation. Only close a pre-execution
	// Run on a storage error when this invocation issued it or claimed it.
	closePreparationFailure := func(err error, owned bool) error {
		if !owned || errors.Is(err, agentroutine.ErrConflict) {
			return err
		}
		return r.tasks.CloseStartedRun(ctx, started.TaskID, runID, actorID,
			taskmanager.RunOutcome{Status: task.StatusFailed, Summary: "system job checkpoint persistence failed"}, err)
	}
	checkpoint.TaskID, checkpoint.RunID, checkpoint.State = started.TaskID, runID, agentroutine.SystemJobCheckpointPrepared
	checkpoint, err = r.store.SaveSystemJobCheckpoint(ctx, checkpoint, checkpoint.Revision)
	if err != nil {
		return closePreparationFailure(err, issued)
	}
	checkpoint.State = agentroutine.SystemJobCheckpointRunning
	checkpoint, err = r.store.SaveSystemJobCheckpoint(ctx, checkpoint, checkpoint.Revision)
	if err != nil {
		return closePreparationFailure(err, true)
	}
	runErr := r.systemJobRunner.Run(activityCtx, job.label)
	outcome := taskmanager.RunOutcome{Status: task.StatusSucceeded, Summary: "system job completed"}
	checkpoint.State = agentroutine.SystemJobCheckpointSucceeded
	if runErr != nil {
		outcome = taskmanager.RunOutcome{Status: task.StatusFailed, Summary: "system job execution failed: " + runErr.Error()}
		checkpoint.State = agentroutine.SystemJobCheckpointFailed
		if activityCtx.Err() != nil {
			checkpoint.State = agentroutine.SystemJobCheckpointUnknown
		}
	}
	if closeErr := r.tasks.CloseStartedRun(activityCtx, started.TaskID, runID, actorID, outcome, nil); closeErr != nil {
		return errors.Join(runErr, closeErr)
	}
	persistCtx, persistCancel := privateTaskPersistenceContext(activityCtx)
	defer persistCancel()
	_, saveErr := r.store.SaveSystemJobCheckpoint(persistCtx, checkpoint, checkpoint.Revision)
	return errors.Join(runErr, saveErr)
}

func isTerminalSystemJobRunStatus(status task.RunStatus) bool {
	return status == task.RunStatusSucceeded || status == task.RunStatusFailed || status == task.RunStatusCancelled
}

func (r *agentRoutineRuntime) reconcileTerminalSystemJobCheckpoint(ctx context.Context, checkpoint agentroutine.SystemJobCheckpoint, taskID modulecore.TaskID, runID modulecore.RunID, status task.RunStatus) error {
	terminal := agentroutine.SystemJobCheckpointFailed
	if status == task.RunStatusSucceeded {
		terminal = agentroutine.SystemJobCheckpointSucceeded
	}
	states := []agentroutine.SystemJobCheckpointState{agentroutine.SystemJobCheckpointPrepared, terminal}
	if terminal == agentroutine.SystemJobCheckpointSucceeded {
		states = []agentroutine.SystemJobCheckpointState{agentroutine.SystemJobCheckpointPrepared, agentroutine.SystemJobCheckpointRunning, terminal}
	}
	checkpoint.TaskID, checkpoint.RunID = taskID, runID
	for _, state := range states {
		if checkpoint.State == state {
			continue
		}
		checkpoint.State = state
		next, err := r.store.SaveSystemJobCheckpoint(ctx, checkpoint, checkpoint.Revision)
		if err != nil {
			return err
		}
		checkpoint = next
	}
	return nil
}

func (r *agentRoutineRuntime) recoverRunningSystemJob(ctx context.Context, actorID string, job scheduledSystemJob, checkpoint agentroutine.SystemJobCheckpoint) error {
	taskItem, err := r.tasks.Get(ctx, checkpoint.TaskID)
	if err != nil {
		if !errors.Is(err, task.ErrNotFound) {
			return err
		}
		checkpoint.State = agentroutine.SystemJobCheckpointUnknown
		_, saveErr := r.store.SaveSystemJobCheckpoint(context.Background(), checkpoint, checkpoint.Revision)
		return saveErr
	}
	if taskItem.ModuleID != systemJobModuleID || taskItem.Assignee != actorID || taskItem.Title != job.title ||
		!containsSystemJobOccurrenceEvidence(taskItem.Evidence, checkpoint.OccurrenceKey) {
		return errors.New("running system job checkpoint does not match canonical Task")
	}
	runs, err := r.tasks.ListRuns(ctx, task.RunFilter{TaskID: checkpoint.TaskID, Limit: 10})
	if err != nil || len(runs) != 1 || runs[0].RunID != checkpoint.RunID {
		return errors.Join(err, errors.New("running system job checkpoint has no matching canonical Run"))
	}
	state := agentroutine.SystemJobCheckpointUnknown
	if runs[0].Status == task.RunStatusRunning {
		persistCtx, cancel := privateTaskPersistenceContext(ctx)
		_, err = r.tasks.CompleteRun(persistCtx, checkpoint.TaskID, checkpoint.RunID, actorID, task.StatusFailed,
			"system job process ended while the external command outcome was unknown", "")
		cancel()
		if err != nil {
			return err
		}
	} else if runs[0].Status == task.RunStatusSucceeded {
		state = agentroutine.SystemJobCheckpointSucceeded
	} else {
		state = agentroutine.SystemJobCheckpointFailed
	}
	checkpoint.State = state
	persistCtx, cancel := privateTaskPersistenceContext(ctx)
	_, err = r.store.SaveSystemJobCheckpoint(persistCtx, checkpoint, checkpoint.Revision)
	cancel()
	return err
}

func containsSystemJobOccurrenceEvidence(evidence []string, key string) bool {
	want := "system_job_occurrence:" + key
	for _, item := range evidence {
		if item == want {
			return true
		}
	}
	return false
}
