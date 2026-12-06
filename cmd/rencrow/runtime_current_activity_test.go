package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/worldread"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentroutine"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/taskmanager"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	taskpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/task"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

type currentActivityGameReader struct {
	active  []gameObserverActiveAgentSession
	summary gameObserverSessionSummary
}

func TestStartupRecoversPendingRoutineAfterTerminalTask(t *testing.T) {
	ctx := context.Background()
	owner, closeStore := newCurrentActivityTestOwner(t)
	defer closeStore()
	routineStore, err := agentroutine.Open(filepath.Join(t.TempDir(), "routine.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer routineStore.Close()
	now := time.Date(2026, time.November, 21, 11, 0, 0, 0, time.FixedZone("JST", 9*60*60))
	runtime := &agentRoutineRuntime{store: routineStore, tasks: owner, ownerID: "mio", now: func() time.Time { return now }}

	taskID := modulecore.NewTaskID()
	draft := domaintask.Task{TaskID: taskID, Title: "CORE routine hobby", ModuleID: agentRoutineModuleID, OwnerID: "mio", Assignee: "mio", Route: domaintask.RouteCHAT}
	routineTask, run, err := owner.CreateAndStartRun(ctx, draft, domaintask.SharedRoleContext{TaskID: taskID, UserIntent: "routine checkpoint"})
	if err != nil {
		t.Fatalf("create checkpoint Task and Run: %v", err)
	}
	if _, err := owner.CompleteRun(ctx, routineTask.TaskID, run.RunID, "mio", domaintask.StatusSucceeded, "routine result saved", ""); err != nil {
		t.Fatalf("complete checkpoint Task and Run: %v", err)
	}
	progress := routineProgress{
		Actors:          []routineActorProgress{{ActorID: "mio", TaskID: routineTask.TaskID, RunID: run.RunID}},
		EffectCompleted: true, CompletedAt: now.Add(-time.Minute),
	}
	encoded, err := json.Marshal(progress)
	if err != nil {
		t.Fatal(err)
	}
	state, err := routineStore.DraftIntent(ctx, agentroutine.Intent{
		ID: "routine-terminal-crash-window", ActorID: "mio", Date: now.Format("2006-01-02"),
		Kind: agentroutine.ActivityHobby, Label: "fashion", Step: "effect_complete", Output: string(encoded), CreatedAt: now.Add(-time.Minute),
	})
	if err != nil {
		t.Fatalf("persist pending routine checkpoint: %v", err)
	}

	if err := initializeAgentCurrentActivities(ctx, owner, "mio", runtime, nil); err != nil {
		t.Fatalf("startup should recover around a terminal checkpoint Task: %v", err)
	}
	current, err := owner.SnapshotCurrentActivities(ctx, []string{"mio"})
	if err != nil {
		t.Fatalf("current after startup=%+v err=%v", current["mio"], err)
	}
	assertLocalReadingCurrentActivity(t, current["mio"].Task, "mio")
	stored, err := routineStore.Load(ctx, "mio")
	if err != nil || stored.Pending == nil || stored.Pending.ID != state.Pending.ID {
		t.Fatalf("startup changed pending checkpoint=%+v err=%v", stored.Pending, err)
	}

	if err := runtime.run(ctx, nil, "mio", agentroutine.Plan{}); err != nil {
		t.Fatalf("scheduler should finish the successful terminal checkpoint: %v", err)
	}
	stored, err = routineStore.Load(ctx, "mio")
	if err != nil || stored.Pending != nil || stored.LastFinishedIntentID != state.Pending.ID {
		t.Fatalf("scheduler did not clear the recovered pending checkpoint: %+v err=%v", stored, err)
	}
}

func (r currentActivityGameReader) ActiveAgentSessions(context.Context) ([]gameObserverActiveAgentSession, error) {
	return append([]gameObserverActiveAgentSession(nil), r.active...), nil
}

func (r currentActivityGameReader) SessionSummary(context.Context, string) (gameObserverSessionSummary, error) {
	return r.summary, nil
}

func TestPausedHeartbeatKeepsCurrentAssignmentVisible(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner, closeStore := newCurrentActivityTestOwner(t)
	defer closeStore()
	if err := initializeAgentCurrentActivities(ctx, owner, "mio", nil, nil); err != nil {
		t.Fatal(err)
	}
	scanned := make(chan struct{}, 1)
	s := agentheartbeat.New(agentHeartbeatActorIDs, agentheartbeat.Sources{
		PausedActors: map[string]struct{}{"aka": {}},
		Board: func(context.Context, string) (agentheartbeat.Work, bool, error) {
			select {
			case scanned <- struct{}{}:
			default:
			}
			return agentheartbeat.Work{}, false, nil
		},
	}, nil)
	done := make(chan struct{})
	go func() { defer close(done); _ = s.Start(ctx) }()
	defer func() { cancel(); <-done }()
	select {
	case <-scanned:
	case <-time.After(3 * time.Second):
		t.Fatal("no active actor scanned")
	}
	v, err := (runtimeLivingTaskProjectionReader{tasks: owner, scheduler: s}).CurrentActivities(ctx)
	if err != nil || len(v) != len(agentHeartbeatActorIDs) || v["aka"].State != "paused" || v["aka"].Task.TaskID == "" || v["mio"].State == "paused" {
		t.Fatalf("paused actor projection: count=%d aka=%q mio=%q err=%v", len(v), v["aka"].State, v["mio"].State, err)
	}
}

func TestCurrentActivityBootstrapCreatesOneCanonicalTaskPerActor(t *testing.T) {
	ctx := context.Background()
	owner, closeStore := newCurrentActivityTestOwner(t)
	defer closeStore()
	if err := initializeAgentCurrentActivities(ctx, owner, "mio", nil, nil); err != nil {
		t.Fatalf("initialize current activities: %v", err)
	}
	snapshots, err := owner.SnapshotCurrentActivities(ctx, agentHeartbeatActorIDs)
	if err != nil {
		t.Fatalf("snapshot initialized activities: %v", err)
	}
	if len(snapshots) != len(agentHeartbeatActorIDs) {
		t.Fatalf("initialized snapshot count=%d, want %d", len(snapshots), len(agentHeartbeatActorIDs))
	}
	for _, actorID := range agentHeartbeatActorIDs {
		snapshot := snapshots[actorID]
		if snapshot.Task.TaskID == "" || snapshot.Task.Activity == nil || snapshot.Task.Activity.Kind != domaintask.ActivityKindHobby ||
			!snapshot.Participant.IsCurrent || snapshot.Participant.ActorID != actorID || snapshot.Participant.Revision == 0 {
			t.Errorf("current activity for %s = %+v, want one current assigned activity", actorID, snapshot)
			continue
		}
		assertLocalReadingCurrentActivity(t, snapshot.Task, actorID)
	}
}

func TestStartupMigratesLegacyEvaluatingActivitiesForAllActors(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store, err := taskpersistence.NewJSONLStoreWithOptions(root, taskpersistence.OpenOptions{Index: true})
	if err != nil {
		t.Fatal(err)
	}
	storeOpen := true
	t.Cleanup(func() {
		if storeOpen {
			if err := store.Close(); err != nil {
				t.Errorf("close legacy activity store: %v", err)
			}
		}
	})
	owner := taskmanager.New(store, taskmanager.DefaultParallelLimits())
	legacyIDs := make(map[string]modulecore.TaskID, len(agentHeartbeatActorIDs))
	for _, actorID := range agentHeartbeatActorIDs {
		taskID := modulecore.NewTaskID()
		legacyIDs[actorID] = taskID
		_, err := owner.CreateCurrentActivity(ctx, domaintask.Task{
			TaskID: taskID, Title: "Agent activity: evaluating", ModuleID: agentActivityModuleID,
			OwnerID: "mio", Assignee: actorID, Route: domaintask.RouteCHAT,
		}, activityMetadataForActor(domaintask.ActivityKindEvaluating, "Evaluating", "waiting", true, actorID, ""))
		if err != nil {
			t.Fatalf("seed legacy evaluating activity for %s: %v", actorID, err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatalf("persist legacy activities before restart: %v", err)
	}
	storeOpen = false
	store, err = taskpersistence.NewJSONLStoreWithOptions(root, taskpersistence.OpenOptions{Index: true})
	if err != nil {
		t.Fatalf("reopen legacy activity store: %v", err)
	}
	storeOpen = true
	owner = taskmanager.New(store, taskmanager.DefaultParallelLimits())
	if err := initializeAgentCurrentActivities(ctx, owner, "mio", nil, nil); err != nil {
		t.Fatalf("migrate legacy activities after restart: %v", err)
	}
	current, err := owner.SnapshotCurrentActivities(ctx, agentHeartbeatActorIDs)
	if err != nil {
		t.Fatalf("read migrated activities: %v", err)
	}
	if len(current) != len(agentHeartbeatActorIDs) {
		t.Fatalf("migrated activity count=%d, want %d", len(current), len(agentHeartbeatActorIDs))
	}
	for _, actorID := range agentHeartbeatActorIDs {
		snapshot := current[actorID]
		if snapshot.Task.TaskID == legacyIDs[actorID] {
			t.Errorf("actor %s retained legacy evaluating Task %s after restart", actorID, snapshot.Task.TaskID)
		} else {
			legacy, getErr := owner.Get(ctx, legacyIDs[actorID])
			if getErr != nil || legacy.Status != domaintask.StatusCancelled {
				t.Errorf("actor %s legacy placeholder=%+v err=%v; want the superseded placeholder cancelled", actorID, legacy, getErr)
			}
		}
		assertLocalReadingCurrentActivity(t, snapshot.Task, actorID)
	}
}

func assertLocalReadingCurrentActivity(t *testing.T, task domaintask.Task, actorID string) {
	t.Helper()
	wantTask, wantActivity := domaintask.NewLocalReadingActivity(actorID, task.TaskID)
	text, ok := domaintask.LocalReadingText(task)
	if !ok || strings.TrimSpace(text) == "" || task.Activity == nil ||
		task.Activity.Kind != domaintask.ActivityKindHobby ||
		task.Activity.Label != wantActivity.Label || task.Activity.Phase != wantActivity.Phase ||
		task.Activity.Passive != wantActivity.Passive || task.Assignee != actorID ||
		task.Title != wantTask.Title || task.ModuleID != wantTask.ModuleID {
		t.Fatalf("current activity for %s = %+v, reading text=%q available=%t; want a concrete assigned reading activity", actorID, task, text, ok)
	}
	wantText, wantTextOK := domaintask.LocalReadingText(wantTask)
	if !wantTextOK || text != wantText {
		t.Fatalf("current reading text for %s differs from the canonical local reading assignment: got=%q want=%q", actorID, text, wantText)
	}
}

type localReadingFixtureWorker struct {
	calls    int
	input    string
	response string
}

func (w *localReadingFixtureWorker) ExecutePrivateWork(_ context.Context, input conversation.TurnInput, _ []string) (string, error) {
	w.calls++
	w.input = input.MessageText()
	return w.response, nil
}

func TestLastRankLocalReadingRunsOnlyAfterDeferredRestIsIneligible(t *testing.T) {
	ctx := context.Background()
	clock := time.Date(2026, time.November, 15, 12, 0, 0, 0, time.FixedZone("JST", 9*60*60))
	runtime, owner := newDaytimeRoutineRuntime(t, &clock, "kitchen")
	room := "kitchen"
	installMutableRoutineWorldRoom(t, runtime, func() string { return room })
	worker := &localReadingFixtureWorker{response: "The image makes a quiet place feel suddenly alive."}
	runtime.workers = map[string]privateTaskWorker{"mio": worker}
	state, err := runtime.store.Load(ctx, "mio")
	if err != nil {
		t.Fatal(err)
	}
	state.CooldownUntil = clock.Add(15 * time.Minute)
	state, err = runtime.store.Save(ctx, state, state.Revision)
	if err != nil {
		t.Fatalf("save routine cooldown: %v", err)
	}
	current, err := owner.SnapshotCurrentActivities(ctx, []string{"mio"})
	if err != nil {
		t.Fatal(err)
	}
	assertLocalReadingCurrentActivity(t, current["mio"].Task, "mio")
	readingText, _ := domaintask.LocalReadingText(current["mio"].Task)

	work, found, err := runtime.idleSource(nil)(ctx, "mio")
	if err != nil || !found || !strings.HasPrefix(work.ID, "local-reading:mio:") || work.Run == nil {
		t.Fatalf("last-rank source = (%+v, %t, %v); want eligible offline reading after invalid-room Rest", work, found, err)
	}
	unchanged, err := runtime.store.Load(ctx, "mio")
	if err != nil || state.Revision != unchanged.Revision || !state.CooldownUntil.Equal(unchanged.CooldownUntil) ||
		state.Pending == nil && unchanged.Pending != nil || state.Pending != nil && unchanged.Pending == nil {
		t.Fatalf("reading discovery changed routine booking: err=%v before=%+v after=%+v", err, state, unchanged)
	}
	if worker.calls != 0 {
		t.Fatalf("reading discovery called the worker %d times", worker.calls)
	}
	if err := work.Run(ctx, nil); err != nil {
		t.Fatalf("run local reading with deterministic fixture worker: %v", err)
	}
	if worker.calls != 1 || !strings.Contains(worker.input, readingText) {
		t.Fatalf("reading worker calls=%d input=%q; want one call with the exact assigned text", worker.calls, worker.input)
	}
	completed, err := owner.Get(ctx, current["mio"].Task.TaskID)
	if err != nil {
		t.Fatalf("read completed local reading Task: %v", err)
	}
	digest := sha256.Sum256([]byte(readingText))
	wantDigest := fmt.Sprintf("text_sha256=%x", digest)
	if completed.Status != domaintask.StatusSucceeded || !strings.Contains(completed.Summary, wantDigest) ||
		!strings.Contains(completed.Summary, worker.response) {
		t.Fatalf("completed reading Task=%+v; want saved observation and exact text digest", completed)
	}
	runs, err := owner.ListRuns(ctx, domaintask.RunFilter{TaskID: completed.TaskID})
	if err != nil || len(runs) != 1 || runs[0].Status != domaintask.RunStatusSucceeded {
		t.Fatalf("completed reading Runs=%+v err=%v; want one successful Run", runs, err)
	}
	successor, err := owner.SnapshotCurrentActivities(ctx, []string{"mio"})
	if err != nil {
		t.Fatalf("read successor after local reading completion: %v", err)
	}
	if successor["mio"].Task.TaskID == completed.TaskID {
		t.Fatalf("reading completion retained completed current Task: %+v", successor["mio"])
	}
	assertLocalReadingCurrentActivity(t, successor["mio"].Task, "mio")
}

func TestDeferredRestRechecksRoomAndLeavesReadingAndBookingIntact(t *testing.T) {
	ctx := context.Background()
	clock := time.Date(2026, time.November, 15, 12, 0, 0, 0, time.FixedZone("JST", 9*60*60))
	runtime, owner := newDaytimeRoutineRuntime(t, &clock, "living")
	room := "living"
	installMutableRoutineWorldRoom(t, runtime, func() string { return room })
	worker := &localReadingFixtureWorker{response: "unused"}
	runtime.workers = map[string]privateTaskWorker{"mio": worker}
	state, err := runtime.store.Load(ctx, "mio")
	if err != nil {
		t.Fatal(err)
	}
	state.CooldownUntil = clock.Add(15 * time.Minute)
	state, err = runtime.store.Save(ctx, state, state.Revision)
	if err != nil {
		t.Fatalf("save routine cooldown: %v", err)
	}
	current, err := owner.SnapshotCurrentActivities(ctx, []string{"mio"})
	if err != nil {
		t.Fatal(err)
	}
	readingTaskID := current["mio"].Task.TaskID
	work, found, err := runtime.idleSource(nil)(ctx, "mio")
	if err != nil || !found || !strings.HasPrefix(work.ID, "routine-deferred-activity:") || work.Run == nil {
		t.Fatalf("deferred source = (%+v, %t, %v); want valid-room Rest candidate", work, found, err)
	}
	room = "kitchen"
	err = work.Run(ctx, nil)
	if err == nil {
		t.Fatal("deferred Rest Work succeeded after its room became invalid")
	}
	stateAfter, err := runtime.store.Load(ctx, "mio")
	if err != nil || state.Revision != stateAfter.Revision || !state.CooldownUntil.Equal(stateAfter.CooldownUntil) ||
		state.Pending == nil && stateAfter.Pending != nil || state.Pending != nil && stateAfter.Pending == nil {
		t.Fatalf("stale Rest Work changed routine booking: err=%v before=%+v after=%+v", err, state, stateAfter)
	}
	currentAfter, err := owner.SnapshotCurrentActivities(ctx, []string{"mio"})
	if err != nil {
		t.Fatalf("read current reading after stale Rest Work: %v", err)
	}
	if currentAfter["mio"].Task.TaskID != readingTaskID {
		t.Fatalf("stale Rest Work replaced the reading assignment: before=%s after=%+v", readingTaskID, currentAfter["mio"])
	}
	assertLocalReadingCurrentActivity(t, currentAfter["mio"].Task, "mio")
	if runs, err := owner.ListRuns(ctx, domaintask.RunFilter{TaskID: readingTaskID}); err != nil || len(runs) != 0 {
		t.Fatalf("stale Rest Work started a reading Run: runs=%+v err=%v", runs, err)
	}
	if worker.calls != 0 {
		t.Fatalf("stale Rest Work called the reading worker %d times", worker.calls)
	}
}

func installMutableRoutineWorldRoom(t *testing.T, runtime *agentRoutineRuntime, room func() string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		body := map[string]any{
			"schema_version": 1, "world_id": "world", "timeline_id": "timeline", "timeline_epoch": "epoch",
			"state_seq": 1, "state_hash": strings.Repeat("0", 64),
			"state":            map[string]any{"actors": map[string]any{"mio-world": map[string]any{"room_id": room()}}},
			"home_move_points": map[string]any{},
		}
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Errorf("encode dynamic WORLD snapshot: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	reader, err := worldread.New(worldread.Config{
		BaseURL: server.URL, Credential: "reader-token", WorldID: "world", TimelineID: "timeline", TimelineEpoch: "epoch",
		ActorIDs: []string{"mio-world"}, Timeout: time.Second,
	})
	if err != nil {
		t.Fatalf("create dynamic routine WORLD reader: %v", err)
	}
	runtime.world = reader
	if runtime.cfg == nil {
		runtime.cfg = &config.Config{}
	}
	runtime.cfg.Heartbeat.Routine.SharedRooms = []string{"living"}
	runtime.cfg.Heartbeat.Routine.PrivateRooms = map[string]string{"mio": "mio-room"}
	runtime.worldActorIDs = map[string]string{"mio-world": "mio"}
}

func TestEmptyHeartbeatScansKeepAllCanonicalTasksAndRunNextCandidate(t *testing.T) {
	ctx := context.Background()
	owner, closeStore := newCurrentActivityTestOwner(t)
	t.Cleanup(closeStore)
	if err := initializeAgentCurrentActivities(ctx, owner, "mio", nil, nil); err != nil {
		t.Fatalf("initialize current activities: %v", err)
	}
	initial, err := owner.SnapshotCurrentActivities(ctx, agentHeartbeatActorIDs)
	if err != nil {
		t.Fatalf("snapshot initialized activities: %v", err)
	}

	var dueCalls, boardCalls, privateCalls, idleCalls atomic.Int32
	var runDone = make(chan struct{}, 1)
	emptySource := func(counter *atomic.Int32) agentheartbeat.Source {
		return func(context.Context, string) (agentheartbeat.Work, bool, error) {
			counter.Add(1)
			return agentheartbeat.Work{}, false, nil
		}
	}
	var eligible atomic.Bool
	targetActor := agentHeartbeatActorIDs[0]
	idle := func(runCtx context.Context, actorID string) (agentheartbeat.Work, bool, error) {
		idleCalls.Add(1)
		if actorID != targetActor || !eligible.Load() {
			return agentheartbeat.Work{}, false, nil
		}
		return agentheartbeat.Work{ID: "test-next-eligible", Run: func(context.Context, <-chan struct{}) error {
			runDone <- struct{}{}
			return nil
		}}, true, nil
	}
	scheduler := agentheartbeat.New(agentHeartbeatActorIDs, agentheartbeat.Sources{
		DueRoutine: emptySource(&dueCalls), Board: emptySource(&boardCalls),
		Private: emptySource(&privateCalls), Idle: idle,
	}, nil)
	lifetime, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- scheduler.Start(lifetime) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("stop heartbeat scheduler: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("heartbeat scheduler did not stop after cancellation")
		}
		waitCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := scheduler.Wait(waitCtx); err != nil {
			t.Errorf("wait for heartbeat scheduler: %v", err)
		}
	})

	waitScans := func(target int32) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if dueCalls.Load() >= target && boardCalls.Load() >= target && privateCalls.Load() >= target && idleCalls.Load() >= target {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("source scans due=%d board=%d private=%d idle=%d; want at least %d each",
			dueCalls.Load(), boardCalls.Load(), privateCalls.Load(), idleCalls.Load(), target)
	}
	waitScans(int32(len(agentHeartbeatActorIDs)))
	scheduler.Tick(lifetime)
	waitScans(int32(2 * len(agentHeartbeatActorIDs)))
	assertCurrentTasks := func() {
		t.Helper()
		current, err := owner.SnapshotCurrentActivities(ctx, agentHeartbeatActorIDs)
		if err != nil {
			t.Fatalf("snapshot current activities after empty scans: %v", err)
		}
		if len(current) != len(agentHeartbeatActorIDs) {
			t.Fatalf("current activity count=%d; want %d", len(current), len(agentHeartbeatActorIDs))
		}
		for _, actorID := range agentHeartbeatActorIDs {
			snapshot := current[actorID]
			if snapshot.Task.TaskID != initial[actorID].Task.TaskID || !snapshot.Participant.IsCurrent || snapshot.Participant.ActorID != actorID {
				t.Errorf("current Task for %s changed during empty scans: %+v", actorID, snapshot)
			}
			rows, err := owner.List(ctx, domaintask.Filter{Assignee: actorID})
			if err != nil || len(rows) != 1 || rows[0].TaskID != initial[actorID].Task.TaskID {
				t.Errorf("activity Tasks for %s=%+v err=%v; want the original single Task", actorID, rows, err)
			}
		}
	}
	assertCurrentTasks()

	eligible.Store(true)
	scheduler.Tick(lifetime)
	select {
	case <-runDone:
	case <-time.After(3 * time.Second):
		t.Fatal("next eligible job did not run after empty scans")
	}
	eligible.Store(false)
	deadline := time.Now().Add(3 * time.Second)
	for !scheduler.CanStartIdle(targetActor) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !scheduler.CanStartIdle(targetActor) {
		t.Fatal("next eligible job did not release its actor slot")
	}
	assertCurrentTasks()
}

func TestMorningRoutineMovementUsesEachActorsCanonicalTask(t *testing.T) {
	ctx := context.Background()
	owner, closeStore := newCurrentActivityTestOwner(t)
	defer closeStore()
	now := time.Date(2026, time.November, 22, 8, 0, 0, 0, time.FixedZone("JST", 9*60*60))
	runtime := &agentRoutineRuntime{tasks: owner, ownerID: "mio", now: func() time.Time { return now }}
	primaryTaskID, peerTaskID := modulecore.NewTaskID(), modulecore.NewTaskID()
	progress := routineProgress{Actors: []routineActorProgress{
		{ActorID: "mio", TaskID: primaryTaskID},
		{ActorID: "shiro", TaskID: peerTaskID},
	}}
	encoded, err := json.Marshal(progress)
	if err != nil {
		t.Fatal(err)
	}
	intent := &agentroutine.Intent{
		ID: "morning-movement-two-actors", ActorID: "mio", TaskID: string(primaryTaskID),
		Kind: agentroutine.ActivityMorningChat, Participants: []string{"shiro"}, Output: string(encoded),
	}
	state := agentroutine.State{Pending: intent}
	if got, err := routineActorTaskID(intent, "mio"); err != nil || got != primaryTaskID {
		t.Fatalf("primary actor TaskID=(%s,%v), want %s", got, err, primaryTaskID)
	}
	if got, err := routineActorTaskID(intent, "shiro"); err != nil || got != peerTaskID {
		t.Fatalf("peer actor TaskID=(%s,%v), want %s", got, err, peerTaskID)
	}
	_, _, err = owner.CreateAndStartActivityRun(ctx, domaintask.Task{
		TaskID: peerTaskID, Title: "CORE morning routine", ModuleID: agentRoutineModuleID,
		OwnerID: "shiro", Assignee: "shiro", Route: domaintask.RouteCHAT,
	}, agentRoutineTaskActivity(intent, "shiro"), domaintask.SharedRoleContext{
		TaskID: peerTaskID, UserIntent: "CORE routine step", CurrentPlan: "morning conversation",
	})
	if err != nil {
		t.Fatalf("create peer routine Task: %v", err)
	}
	dueAt := now.Add(5 * time.Minute)
	if err := runtime.setRoutineMovingActivity(ctx, state, "shiro", dueAt); err != nil {
		t.Fatalf("bind confirmed movement for peer: %v", err)
	}
	current, err := owner.SnapshotCurrentActivities(ctx, []string{"shiro"})
	if err != nil {
		t.Fatalf("read moving current Task for peer: %v", err)
	}
	moving := current["shiro"].Task
	if moving.Activity == nil || moving.Activity.Kind != domaintask.ActivityKindMoving || moving.ParentTaskID != peerTaskID {
		t.Fatalf("moving Task for peer = %+v, want parent %s", moving, peerTaskID)
	}
	if err := runtime.restoreRoutineTaskCurrent(ctx, state, "shiro"); err != nil {
		t.Fatalf("restore peer routine Task after arrival: %v", err)
	}
	current, err = owner.SnapshotCurrentActivities(ctx, []string{"shiro"})
	if err != nil || current["shiro"].Task.TaskID != peerTaskID {
		t.Fatalf("restored current Task for peer = %+v err=%v, want %s", current["shiro"], err, peerTaskID)
	}
}

func TestRoutineActorTaskIDRejectsInconsistentMultiActorCheckpoint(t *testing.T) {
	primaryTaskID, peerTaskID := modulecore.NewTaskID(), modulecore.NewTaskID()
	base := &agentroutine.Intent{
		ActorID: "mio", TaskID: string(primaryTaskID),
	}
	encode := func(actors ...routineActorProgress) *agentroutine.Intent {
		copy := *base
		progress, err := json.Marshal(routineProgress{Actors: actors})
		if err != nil {
			t.Fatal(err)
		}
		copy.Output = string(progress)
		return &copy
	}
	tests := []struct {
		name   string
		intent *agentroutine.Intent
		actor  string
	}{
		{name: "missing peer", intent: encode(routineActorProgress{ActorID: "mio", TaskID: primaryTaskID}), actor: "shiro"},
		{name: "foreign intent task", intent: func() *agentroutine.Intent {
			intent := encode(routineActorProgress{ActorID: "mio", TaskID: peerTaskID})
			return intent
		}(), actor: "mio"},
		{name: "duplicate peer", intent: encode(
			routineActorProgress{ActorID: "mio", TaskID: primaryTaskID},
			routineActorProgress{ActorID: "shiro", TaskID: peerTaskID},
			routineActorProgress{ActorID: "shiro", TaskID: modulecore.NewTaskID()},
		), actor: "shiro"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if taskID, err := routineActorTaskID(test.intent, test.actor); err == nil {
				t.Fatalf("routineActorTaskID()=(%s,nil), want checkpoint rejection", taskID)
			}
		})
	}
}

func TestRunningWorkRecoveryChoosesActiveRootOverProviderChild(t *testing.T) {
	ctx := context.Background()
	owner, closeStore := newCurrentActivityTestOwner(t)
	defer closeStore()
	root, _, err := owner.CreateAndStartRun(ctx, domaintask.Task{
		Title: "chat root", OwnerID: "mio", Assignee: "mio", Route: domaintask.RouteCHAT,
	}, domaintask.SharedRoleContext{})
	if err != nil {
		t.Fatalf("start root Task: %v", err)
	}
	child, _, err := owner.CreateAndStartRun(ctx, domaintask.Task{
		Title: "provider child", OwnerID: "mio", Assignee: "mio", Route: domaintask.RouteGeneral, ParentTaskID: root.TaskID,
	}, domaintask.SharedRoleContext{})
	if err != nil {
		t.Fatalf("start provider child Task: %v", err)
	}
	if child.Status != domaintask.StatusRunning || child.ParentTaskID != root.TaskID {
		t.Fatalf("child=%+v; want running child of root %s", child, root.TaskID)
	}
	restored, err := restoreRunningWorkTask(ctx, owner, "mio")
	if err != nil || !restored {
		t.Fatalf("restore root Task=(%t,%v), want successful recovery", restored, err)
	}
	running, err := owner.List(ctx, domaintask.Filter{Assignee: "mio", Status: domaintask.StatusRunning})
	if err != nil {
		t.Fatalf("list all Tasks assigned to mio after recovery: %v", err)
	}
	currentRunningIDs := make([]modulecore.TaskID, 0, 1)
	allRunningIDs := make([]modulecore.TaskID, 0, len(running))
	for _, task := range running {
		allRunningIDs = append(allRunningIDs, task.TaskID)
		if task.Status != domaintask.StatusRunning || task.Activity == nil {
			continue
		}
		for _, participant := range task.Activity.Participants {
			if participant.ActorID == "mio" && participant.IsCurrent {
				currentRunningIDs = append(currentRunningIDs, task.TaskID)
			}
		}
	}
	t.Logf("phase=restored-root actor=mio running_current=%d current_task_ids=%v all_assignee_running=%d assigned_task_ids=%v",
		len(currentRunningIDs), currentRunningIDs, len(running), allRunningIDs)
	if len(currentRunningIDs) != 1 || currentRunningIDs[0] != root.TaskID || len(running) != 2 {
		t.Errorf("recovery counts: running_current=%d (%v), all_assignee_running=%d; want one root current Task and two assigned Running Tasks (root plus provider child)",
			len(currentRunningIDs), currentRunningIDs, len(running))
	}
	current, err := owner.SnapshotCurrentActivities(ctx, []string{"mio"})
	if err != nil || current["mio"].Task.TaskID != root.TaskID || current["mio"].Task.TaskID == child.TaskID {
		t.Fatalf("recovered current=%+v err=%v; want active root %s", current["mio"], err, root.TaskID)
	}
}

func TestLivingHeartbeatHidesPrivateTypedTaskWithRealJSONLStore(t *testing.T) {
	ctx := context.Background()
	root, err := os.MkdirTemp(".", ".heartbeat-private-activity-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	store, err := taskpersistence.NewJSONLStoreWithOptions(root, taskpersistence.OpenOptions{Index: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close heartbeat test store: %v", err)
		}
	}()
	owner := taskmanager.New(store, taskmanager.DefaultParallelLimits())
	if err := initializeAgentCurrentActivities(ctx, owner, "mio", nil, nil); err != nil {
		t.Fatalf("initialize current activities: %v", err)
	}
	timing := modulecore.TaskTiming{AllowedWindows: []modulecore.TaskTimeWindow{}}
	timingDigest, err := domaintask.TaskTimingSHA256(timing)
	if err != nil {
		t.Fatal(err)
	}
	kindInput := json.RawMessage(`{"information":"private data","kind":"movie","limit":1,"name":"Secret private movie title"}`)
	inputDigest, err := domaintask.TaskCenterKindInputSHA256(kindInput)
	if err != nil {
		t.Fatal(err)
	}
	goalID, workstreamID := modulecore.NewGoalID(), modulecore.NewWorkstreamID()
	draft := domaintask.Task{
		Title: "Secret private movie title", Route: domaintask.RouteGeneral, OwnerID: "mio", Assignee: "mio",
		Priority: domaintask.PriorityNormal, ReadOnly: true, GoalID: goalID, WorkstreamID: workstreamID, Timing: &timing,
		PrivateAccess: &domaintask.TaskPrivateAccess{Scope: domaintask.TaskAccessScopeUser, AuthenticatedUserID: "user-1"},
		TaskCenterExecution: &domaintask.TaskCenterExecution{
			KindID: taskmanager.TaskCenterMovieCatalogLookupKind, KindInputVersion: 1, KindInputSHA256: inputDigest,
			SourceGoalID: goalID, PreparedRevision: 1, TimingSHA256: timingDigest,
		},
	}
	task, _, err := owner.EnsureTaskCenterExecution(ctx, modulecore.NewRequestID(), 1, draft,
		domaintask.SharedRoleContext{UserIntent: "private task context"}, kindInput,
		func(context.Context, domaintask.Task, domaintask.SharedRoleContext, json.RawMessage) error {
			return nil
		},
		func(context.Context, domaintask.TaskCenterExecutionReceiptReadInput) error { return nil })
	if err != nil {
		t.Fatalf("create private typed current Task: %v", err)
	}
	if _, err := store.GetTask(ctx, task.TaskID); err == nil {
		t.Fatal("generic JSONL Task reader exposed private typed Task")
	}
	activities := runtimeLivingTaskProjectionReader{tasks: owner}
	handler := viewer.HandleLivingHeartbeatWithActivities(store, func(context.Context, domaintask.Task) (bool, error) {
		return true, nil
	}, activities)
	request := httptest.NewRequest("GET", "http://127.0.0.1:18790/viewer/living/heartbeat", nil)
	request.RemoteAddr = "127.0.0.1:49152"
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("heartbeat response=%d body=%s; want 200 with curated descriptor", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "Secret private movie title") || !strings.Contains(response.Body.String(), "作業中") {
		t.Fatalf("heartbeat body=%s; want curated work label without private title", response.Body.String())
	}
}

func TestPublicCurrentActivityNamesOnlyTheCanonicalHeartbeatWorker(t *testing.T) {
	makeSnapshot := func(actorID, title string, route domaintask.Route, label string) domaintask.CurrentActivitySnapshot {
		participant := domaintask.ActivityParticipant{ActorID: actorID, IsCurrent: true, Revision: 1}
		return domaintask.CurrentActivitySnapshot{
			Task: domaintask.Task{
				TaskID: modulecore.NewTaskID(), Title: title, Route: route, Status: domaintask.StatusRunning,
				Activity: &domaintask.ActivityMetadata{
					Kind: domaintask.ActivityKindWork, Label: label, Phase: "active", Revision: 1,
					Participants: []domaintask.ActivityParticipant{participant},
				},
			},
			Participant: participant,
		}
	}
	tests := []struct {
		name, actor, title, label string
		route                     domaintask.Route
		wantLabel                 string
	}{
		{name: "canonical Shiro OPS task", actor: "shiro", title: "Heartbeat worker", label: "Working", route: domaintask.RouteOperations, wantLabel: "ハートビート処理中"},
		{name: "different actor", actor: "mio", title: "Heartbeat worker", label: "Working", route: domaintask.RouteOperations, wantLabel: "作業中"},
		{name: "different title", actor: "shiro", title: "private work title", label: "Working", route: domaintask.RouteOperations, wantLabel: "作業中"},
		{name: "different route", actor: "shiro", title: "Heartbeat worker", label: "Working", route: domaintask.RouteGeneral, wantLabel: "作業中"},
		{name: "different activity label", actor: "shiro", title: "Heartbeat worker", label: "private label", route: domaintask.RouteOperations, wantLabel: "作業中"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			kind, label, phase, revision, ok := publicCurrentActivity(makeSnapshot(test.actor, test.title, test.route, test.label))
			if !ok || kind != "work" || label != test.wantLabel || phase != "working" || revision != 1 {
				t.Fatalf("publicCurrentActivity() = %q/%q/%q rev=%d valid=%t; want work/%q/working rev=1", kind, label, phase, revision, ok, test.wantLabel)
			}
		})
	}
}

func TestConfirmedOffLeaseGameResumesAfterForegroundTaskCompletes(t *testing.T) {
	ctx := context.Background()
	owner, closeStore := newCurrentActivityTestOwner(t)
	defer closeStore()
	if err := initializeAgentCurrentActivities(ctx, owner, "mio", nil, nil); err != nil {
		t.Fatalf("initialize current activities: %v", err)
	}
	sessionReader := gameObserverSessionsReaderFunc(func(context.Context) ([]gameObserverActiveAgentSession, error) {
		return []gameObserverActiveAgentSession{{GameID: "nethack", SessionID: "session-resume", Personas: []string{"mio"}, Status: "running"}}, nil
	})
	participants := []domaintask.ActivityParticipant{{ActorID: "mio", Role: "player"}}
	game, err := owner.EnsureExternalGameActivity(ctx, "mio", "nethack", "session-resume", "playing", participants)
	if err != nil {
		t.Fatalf("adopt confirmed GAME session: %v", err)
	}
	foreground, run, err := owner.CreateAndStartActivityRun(ctx, domaintask.Task{
		Title: "private foreground work", ModuleID: "runtime-test", OwnerID: "mio", Assignee: "mio",
		Route: domaintask.RouteGeneral,
	}, domaintask.ActivityMetadata{
		Kind: domaintask.ActivityKindWork, Label: "Work", Phase: "working",
		Participants: []domaintask.ActivityParticipant{{ActorID: "mio"}},
	}, domaintask.SharedRoleContext{})
	if err != nil {
		t.Fatalf("start foreground Task: %v", err)
	}
	if _, err := owner.CompleteRun(ctx, foreground.TaskID, run.RunID, "mio", domaintask.StatusSucceeded, "done", ""); err != nil {
		t.Fatalf("complete foreground Task: %v", err)
	}
	deps := &Dependencies{
		taskManager: owner, localAgentOpsOwnerID: "mio",
		gameTaskAdmission: newGameTaskRuntimeAdmission(sessionReader, owner),
	}
	work, found, err := externalGameResumeIdleSource(nil, deps)(ctx, "mio")
	if err != nil || !found || work.Run == nil {
		t.Fatalf("CHAT completion idle handoff=(%+v,%t,%v), want selected resume Work", work, found, err)
	}
	before, err := owner.SnapshotCurrentActivities(ctx, []string{"mio"})
	if err != nil || before["mio"].Task.TaskID == game.TaskID {
		t.Fatalf("GAME discovery performed a handoff: snapshot=%+v err=%v", before, err)
	}
	if err := work.Run(ctx, nil); err != nil {
		t.Fatalf("run confirmed GAME resume Work: %v", err)
	}
	current, err := owner.SnapshotCurrentActivities(ctx, []string{"mio"})
	if err != nil {
		t.Fatalf("read resumed current activity: %v", err)
	}
	if current["mio"].Task.TaskID != game.TaskID || current["mio"].Task.Activity.Game == nil ||
		current["mio"].Task.Activity.Game.SessionID != "session-resume" {
		t.Fatalf("resumed current activity=%+v; want original confirmed GAME Task %s", current["mio"], game.TaskID)
	}
}

func TestConfirmedTerminalExternalGameExpiresThroughSchedulerWork(t *testing.T) {
	ctx := context.Background()
	owner, closeStore := newCurrentActivityTestOwner(t)
	defer closeStore()
	if err := initializeAgentCurrentActivities(ctx, owner, "mio", nil, nil); err != nil {
		t.Fatalf("initialize current activities: %v", err)
	}
	game, err := owner.EnsureExternalGameActivity(ctx, "mio", "nethack", "session-ended", "playing",
		[]domaintask.ActivityParticipant{{ActorID: "mio", Role: "player"}})
	if err != nil {
		t.Fatalf("adopt confirmed GAME session: %v", err)
	}
	reader := currentActivityGameReader{summary: gameObserverSessionSummary{
		GameID: "nethack", SessionID: "session-ended", Persona: "mio", Status: "completed",
	}}
	deps := &Dependencies{taskManager: owner, gameTaskAdmission: newGameTaskRuntimeAdmission(reader, owner)}
	work, found, err := externalGameResumeIdleSource(nil, deps)(ctx, "mio")
	if err != nil || !found || work.Run == nil {
		t.Fatalf("terminal GAME discovery=(%+v,%t,%v), want reserved terminal Work", work, found, err)
	}
	before, err := owner.SnapshotCurrentActivities(ctx, []string{"mio"})
	if err != nil || before["mio"].Task.TaskID != game.TaskID {
		t.Fatalf("terminal GAME discovery mutated current binding: snapshot=%+v err=%v", before, err)
	}
	if err := work.Run(ctx, nil); err != nil {
		t.Fatalf("complete observed terminal GAME: %v", err)
	}
	after, err := owner.SnapshotCurrentActivities(ctx, []string{"mio"})
	if err != nil || after["mio"].Task.TaskID == game.TaskID {
		t.Fatalf("terminal GAME successor=%+v err=%v; want a successor to the terminal GAME Task", after["mio"], err)
	}
	assertLocalReadingCurrentActivity(t, after["mio"].Task, "mio")
	closed, err := owner.Get(ctx, game.TaskID)
	if err != nil || closed.Status != domaintask.StatusSucceeded {
		t.Fatalf("terminal GAME Task=%+v err=%v; want succeeded", closed, err)
	}
}

func TestStartupReconcilesOnlyObserverConfirmedTerminalGame(t *testing.T) {
	ctx := context.Background()
	owner, closeStore := newCurrentActivityTestOwner(t)
	defer closeStore()
	if err := initializeAgentCurrentActivities(ctx, owner, "mio", nil, nil); err != nil {
		t.Fatalf("initialize current activities: %v", err)
	}
	game, err := owner.EnsureExternalGameActivity(ctx, "mio", "nethack", "session-startup-ended", "playing",
		[]domaintask.ActivityParticipant{{ActorID: "mio", Role: "player"}})
	if err != nil {
		t.Fatalf("adopt confirmed GAME session: %v", err)
	}
	reader := currentActivityGameReader{summary: gameObserverSessionSummary{
		GameID: "nethack", SessionID: "session-startup-ended", Persona: "mio", Personas: []string{"mio"}, Status: "failed",
	}}
	if err := reconcileTerminalGameActivitiesAtStartup(ctx, owner, reader); err != nil {
		t.Fatalf("reconcile terminal GAME during startup: %v", err)
	}
	closed, err := owner.Get(ctx, game.TaskID)
	if err != nil || closed.Status != domaintask.StatusFailed {
		t.Fatalf("terminal GAME Task=%+v err=%v; want failed", closed, err)
	}
	current, err := owner.SnapshotCurrentActivities(ctx, []string{"mio"})
	if err != nil || current["mio"].Task.TaskID == game.TaskID {
		t.Fatalf("startup GAME successor=%+v err=%v; want a successor to the terminal GAME Task", current["mio"], err)
	}
	assertLocalReadingCurrentActivity(t, current["mio"].Task, "mio")
}

func TestPassiveActivityDeadlineRunsOnlyAfterSchedulerReservationAndUsesCAS(t *testing.T) {
	ctx := context.Background()
	owner, closeStore := newCurrentActivityTestOwner(t)
	defer closeStore()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	deadline := now.Add(-time.Minute)
	timing := modulecore.TaskTiming{Timezone: "UTC", DeadlineAt: &deadline}
	activity := activityMetadataForActor(domaintask.ActivityKindRest, "Rest", "resting", true, "mio", "")
	rest, err := owner.CreateCurrentActivity(ctx, domaintask.Task{
		Title: "Agent activity: Rest", ModuleID: agentActivityModuleID, OwnerID: "mio", Assignee: "mio",
		Route: domaintask.RouteCHAT, Priority: domaintask.PriorityLow, InterruptPolicy: domaintask.InterruptSilent,
		ReadOnly: true, Timing: &timing,
	}, activity)
	if err != nil {
		t.Fatalf("create expired passive rest Task: %v", err)
	}
	runtime := &agentRoutineRuntime{tasks: owner, ownerID: "mio", now: func() time.Time { return now }}
	work, found, err := runtime.expiredPassiveActivityWork(ctx, "mio", now)
	if err != nil || !found {
		t.Fatalf("expiry discovery=(%+v,%t,%v), want reserved expiry work", work, found, err)
	}
	before, err := owner.SnapshotCurrentActivities(ctx, []string{"mio"})
	if err != nil || before["mio"].Task.TaskID != rest.TaskID || before["mio"].Task.Status != domaintask.StatusRunning {
		t.Fatalf("discovery mutated current Task: snapshot=%+v err=%v", before, err)
	}
	if err := work.Run(ctx, nil); err != nil {
		t.Fatalf("run reserved expiry work: %v", err)
	}
	after, err := owner.SnapshotCurrentActivities(ctx, []string{"mio"})
	if err != nil {
		t.Fatalf("snapshot after expiry: %v", err)
	}
	if after["mio"].Task.TaskID == rest.TaskID {
		t.Fatalf("expired rest successor=%+v, want a successor to the expired rest Task", after["mio"])
	}
	assertLocalReadingCurrentActivity(t, after["mio"].Task, "mio")
	closed, err := owner.Get(ctx, rest.TaskID)
	if err != nil || closed.Status != domaintask.StatusSucceeded {
		t.Fatalf("expired rest Task=%+v err=%v, want succeeded", closed, err)
	}
}

func TestPassiveActivityExpiryDoesNotOverwriteConcurrentForegroundTask(t *testing.T) {
	ctx := context.Background()
	owner, closeStore := newCurrentActivityTestOwner(t)
	defer closeStore()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	deadline := now.Add(-time.Minute)
	timing := modulecore.TaskTiming{Timezone: "UTC", DeadlineAt: &deadline}
	rest, err := owner.CreateCurrentActivity(ctx, domaintask.Task{
		Title: "Agent activity: Rest", ModuleID: agentActivityModuleID, OwnerID: "mio", Assignee: "mio",
		Route: domaintask.RouteCHAT, Priority: domaintask.PriorityLow, InterruptPolicy: domaintask.InterruptSilent,
		ReadOnly: true, Timing: &timing,
	}, activityMetadataForActor(domaintask.ActivityKindRest, "Rest", "resting", true, "mio", ""))
	if err != nil {
		t.Fatal(err)
	}
	runtime := &agentRoutineRuntime{tasks: owner, ownerID: "mio", now: func() time.Time { return now }}
	work, found, err := runtime.expiredPassiveActivityWork(ctx, "mio", now)
	if err != nil || !found {
		t.Fatalf("expiry discovery=(%+v,%t,%v)", work, found, err)
	}
	draft := domaintask.Task{
		TaskID: modulecore.NewTaskID(), Title: "Private task title", ModuleID: "test.foreground", OwnerID: "mio",
		Assignee: "mio", Route: domaintask.RouteCHAT, Priority: domaintask.PriorityHigh,
		InterruptPolicy: domaintask.InterruptNotifyDoneOrBlocked,
	}
	foreground, _, err := owner.CreateAndStartActivityRun(ctx, draft,
		activityMetadataForActor(domaintask.ActivityKindChat, "private chat title", "talking", false, "mio", ""),
		domaintask.SharedRoleContext{TaskID: draft.TaskID, UserIntent: "test", CurrentPlan: "test"})
	if err != nil {
		t.Fatalf("start concurrent foreground Task: %v", err)
	}
	if err := work.Run(ctx, nil); err == nil {
		t.Fatal("stale expiry Work succeeded after foreground handoff; want CAS conflict")
	}
	current, err := owner.SnapshotCurrentActivities(ctx, []string{"mio"})
	if err != nil || current["mio"].Task.TaskID != foreground.TaskID {
		t.Fatalf("concurrent current Task=%+v err=%v, want foreground %s", current["mio"], err, foreground.TaskID)
	}
	if closed, err := owner.Get(ctx, rest.TaskID); err != nil || closed.Status != domaintask.StatusCancelled {
		t.Fatalf("interrupted rest Task=%+v err=%v, want cancelled", closed, err)
	}
}

func TestAllEightCurrentActivityOwnerTransitions(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store, err := taskpersistence.NewJSONLStoreWithOptions(root, taskpersistence.OpenOptions{Index: true})
	if err != nil {
		t.Fatal(err)
	}
	storeOpen := true
	t.Cleanup(func() {
		if storeOpen {
			if err := store.Close(); err != nil {
				t.Errorf("close transition test store: %v", err)
			}
		}
	})
	owner := taskmanager.New(store, taskmanager.DefaultParallelLimits())
	if err := initializeAgentCurrentActivities(ctx, owner, "mio", nil, nil); err != nil {
		t.Fatalf("initialize canonical evaluator Tasks: %v", err)
	}

	type transitionCounts struct {
		currentIDs  []modulecore.TaskID
		assignedIDs []modulecore.TaskID
	}
	checkCounts := func(phase string, wantCurrent, wantAssigned int, selectedActors ...string) {
		t.Helper()
		running, err := store.ListTasks(ctx, domaintask.Filter{Status: domaintask.StatusRunning, Limit: domaintask.MaxTaskListPageSize})
		if err != nil {
			t.Errorf("%s: list canonical Running Tasks: %v", phase, err)
			return
		}
		if len(running) == domaintask.MaxTaskListPageSize {
			t.Errorf("%s: canonical Running Task scan reached its bound (%d)", phase, len(running))
		}
		counts := make(map[string]transitionCounts, len(agentHeartbeatActorIDs))
		for _, actorID := range agentHeartbeatActorIDs {
			counts[actorID] = transitionCounts{}
		}
		for _, task := range running {
			if _, known := counts[task.Assignee]; known {
				count := counts[task.Assignee]
				count.assignedIDs = append(count.assignedIDs, task.TaskID)
				counts[task.Assignee] = count
			}
			if task.Activity == nil {
				continue
			}
			for _, participant := range task.Activity.Participants {
				if !participant.IsCurrent {
					continue
				}
				count, known := counts[participant.ActorID]
				if !known {
					continue
				}
				count.currentIDs = append(count.currentIDs, task.TaskID)
				counts[participant.ActorID] = count
			}
		}
		actors := selectedActors
		if len(actors) == 0 {
			actors = agentHeartbeatActorIDs
		}
		for _, actorID := range actors {
			count := counts[actorID]
			t.Logf("phase=%s actor=%s running_current=%d current_task_ids=%v all_assignee_running=%d assigned_task_ids=%v",
				phase, actorID, len(count.currentIDs), count.currentIDs, len(count.assignedIDs), count.assignedIDs)
			if len(count.currentIDs) != wantCurrent || len(count.assignedIDs) != wantAssigned {
				t.Errorf("%s actor=%s counts: running_current=%d (%v), all_assignee_running=%d (%v); want %d and %d",
					phase, actorID, len(count.currentIDs), count.currentIDs, len(count.assignedIDs), count.assignedIDs,
					wantCurrent, wantAssigned)
			}
			snapshots, snapshotErr := owner.SnapshotCurrentActivities(ctx, []string{actorID})
			if snapshotErr != nil {
				if wantCurrent != 0 || (!errors.Is(snapshotErr, domaintask.ErrCurrentActivityNotFound) && !errors.Is(snapshotErr, domaintask.ErrCurrentActivityInvalid)) {
					t.Errorf("%s actor=%s current projection failed with %d raw Running current Tasks: %v",
						phase, actorID, len(count.currentIDs), snapshotErr)
				}
				continue
			}
			snapshot := snapshots[actorID]
			projectionCurrent := 0
			if snapshot.Task.Status == domaintask.StatusRunning && snapshot.Participant.IsCurrent {
				projectionCurrent = 1
			}
			if projectionCurrent != len(count.currentIDs) ||
				(projectionCurrent == 1 && snapshot.Task.TaskID != count.currentIDs[0]) {
				t.Errorf("%s actor=%s projection Task=%s status=%s current=%t disagrees with raw running-current IDs=%v",
					phase, actorID, snapshot.Task.TaskID, snapshot.Task.Status, snapshot.Participant.IsCurrent, count.currentIDs)
			}
		}
	}
	checkCounts("initialized-reading", 1, 1)

	completedCurrent := make(map[string]domaintask.CurrentActivitySnapshot, len(agentHeartbeatActorIDs))
	for _, actorID := range agentHeartbeatActorIDs {
		draft := domaintask.Task{
			TaskID: modulecore.NewTaskID(), Title: "transition-fixture",
			ModuleID: agentActivityModuleID + ".transition-test." + actorID, OwnerID: "mio",
			Assignee: actorID, Route: domaintask.RouteGeneral,
		}
		started, run, err := owner.CreateAndStartActivityRun(ctx, draft,
			activityMetadataForActor(domaintask.ActivityKindWork, "Work", "working", false, actorID, ""),
			domaintask.SharedRoleContext{})
		if err != nil {
			t.Errorf("start body-free activity Task for %s: %v", actorID, err)
			continue
		}
		if started.Summary != "" || started.WaitingReason != "" || len(started.NextActions) != 0 ||
			len(started.Evidence) != 0 || len(started.Artifacts) != 0 || started.PrivateAccess != nil {
			t.Errorf("start fixture for %s unexpectedly contains Task body fields: %+v", actorID, started)
		}
		checkCounts("started-"+actorID, 1, 1, actorID)
		completed, err := owner.CompleteRun(ctx, started.TaskID, run.RunID, actorID, domaintask.StatusSucceeded, "", "")
		if err != nil {
			t.Errorf("complete Task/Run for %s: %v", actorID, err)
			continue
		}
		if completed.Status != domaintask.StatusSucceeded || completed.Summary != "" || len(completed.NextActions) != 0 ||
			len(completed.Evidence) != 0 || len(completed.Artifacts) != 0 {
			t.Errorf("completed body-free Task for %s has unexpected state: %+v", actorID, completed)
		}
		checkCounts("completed-"+actorID, 1, 1, actorID)
		snapshot, err := owner.SnapshotCurrentActivities(ctx, []string{actorID})
		if err != nil {
			t.Errorf("read post-completion fallback for %s: %v", actorID, err)
			continue
		}
		current := snapshot[actorID]
		if current.Task.TaskID == started.TaskID || current.Task.Status != domaintask.StatusRunning || current.Task.Summary != "" || current.Task.WaitingReason != "" ||
			len(current.Task.NextActions) != 0 || len(current.Task.Evidence) != 0 || len(current.Task.Artifacts) != 0 {
			t.Errorf("post-completion fallback for %s is not a new body-free running activity Task: %+v", actorID, current.Task)
		}
		assertLocalReadingCurrentActivity(t, current.Task, actorID)
		completedCurrent[actorID] = current
	}
	checkCounts("completed-before-startup-restore", 1, 1)

	if err := store.Close(); err != nil {
		t.Fatalf("close store before restart restore: %v", err)
	}
	storeOpen = false
	store, err = taskpersistence.NewJSONLStoreWithOptions(root, taskpersistence.OpenOptions{Index: true})
	if err != nil {
		t.Fatalf("reopen transition test store: %v", err)
	}
	storeOpen = true
	owner = taskmanager.New(store, taskmanager.DefaultParallelLimits())
	if err := initializeAgentCurrentActivities(ctx, owner, "mio", nil, nil); err != nil {
		t.Errorf("restore current activities after restart: %v", err)
	}
	checkCounts("restart-restored", 1, 1)
	restoredCurrent, err := owner.SnapshotCurrentActivities(ctx, agentHeartbeatActorIDs)
	if err != nil {
		t.Fatalf("snapshot restored current activities: %v", err)
	}
	for _, actorID := range agentHeartbeatActorIDs {
		current := restoredCurrent[actorID].Task
		if current.TaskID != completedCurrent[actorID].Task.TaskID || current.Activity == nil ||
			current.Status != domaintask.StatusRunning || current.Summary != "" || current.WaitingReason != "" ||
			len(current.NextActions) != 0 || len(current.Evidence) != 0 || len(current.Artifacts) != 0 {
			t.Errorf("restart changed fallback for %s or restored a different activity state: before=%+v after=%+v",
				actorID, completedCurrent[actorID].Task, current)
		}
		assertLocalReadingCurrentActivity(t, current, actorID)
	}
}

func newCurrentActivityTestOwner(t *testing.T) (*taskmanager.Manager, func()) {
	t.Helper()
	root, err := os.MkdirTemp(".", ".current-activity-tests-")
	if err != nil {
		t.Fatal(err)
	}
	store, err := taskpersistence.NewJSONLStoreWithOptions(root, taskpersistence.OpenOptions{Index: true})
	if err != nil {
		_ = os.RemoveAll(root)
		t.Fatal(err)
	}
	return taskmanager.New(store, taskmanager.DefaultParallelLimits()), func() {
		if err := store.Close(); err != nil {
			t.Errorf("close current activity store: %v", err)
		}
		if err := os.RemoveAll(root); err != nil {
			t.Errorf("remove current activity store: %v", err)
		}
	}
}
