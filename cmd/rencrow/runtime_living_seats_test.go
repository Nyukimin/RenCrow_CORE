package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/worldread"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentroutine"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/taskmanager"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	taskpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/task"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/systemjobcli"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

type gameObserverSessionsReaderFunc func(context.Context) ([]gameObserverActiveAgentSession, error)

func (f gameObserverSessionsReaderFunc) ActiveAgentSessions(ctx context.Context) ([]gameObserverActiveAgentSession, error) {
	return f(ctx)
}

func TestLivingConversationUsesDistinctSeatsAndTracksCurrentTurn(t *testing.T) {
	for _, room := range []string{"living", "dining"} {
		t.Run(room, func(t *testing.T) {
			runtime := &agentRoutineRuntime{}
			end := runtime.showLivingConversation("mio", "shiro", room)
			host := runtime.livingConversation["mio"]
			guest := runtime.livingConversation["shiro"]
			if host.slot == "" || guest.slot == "" || host.slot == guest.slot ||
				livingSeatRoom(host.slot) != room || livingSeatRoom(guest.slot) != room ||
				host.pose != "" || guest.pose != "" {
				t.Fatalf("unexpected conversation seats: host=%+v guest=%+v", host, guest)
			}
			runtime.livingConversationSpeaking("mio", true)
			if runtime.livingConversation["mio"].pose != "talk" || runtime.livingConversation["shiro"].pose != "" {
				t.Fatal("only the active participant should use the talk pose")
			}
			runtime.livingConversationSpeaking("mio", false)
			runtime.livingConversationSpeaking("shiro", true)
			if runtime.livingConversation["mio"].pose != "" || runtime.livingConversation["shiro"].pose != "talk" {
				t.Fatal("the second turn should transfer the talk pose")
			}
			end()
			if len(runtime.livingConversation) != 0 {
				t.Fatal("ending the conversation did not release both seat targets")
			}
		})
	}
}

func TestRunningGameLeaseTargetsOwnDeskAndProjectsTyping(t *testing.T) {
	_, deps, server := newRoutineHouseViewTestRuntime(t, true)
	defer server.Close()
	gameStatus := "running"
	activeSessionReads, sessionDetailReads := 0, 0
	gamesServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/games/sessions":
			activeSessionReads++
			_, _ = w.Write([]byte(`{"ok":true,"source":"local_observer","sessions":[],"active_agent_sessions":[{"game_id":"nethack","session_id":"nethack-mio","personas":["mio"],"status":"running"}]}`))
		case "/games/sessions/nethack-mio":
			sessionDetailReads++
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "session": gameObserverSessionSummary{
				GameID: "nethack", SessionID: "nethack-mio", Personas: []string{"mio"}, Status: gameStatus,
			}})
		default:
			http.NotFound(w, request)
		}
	}))
	defer gamesServer.Close()
	gameSessions, err := newGameObserverSessionsHTTPClient(gamesServer.URL)
	if err != nil {
		t.Fatalf("create GAMES sessions client: %v", err)
	}
	deps.agentRoutine.gameSessions = gameSessions
	scheduler := startLivingSeatTestScheduler(t)
	deps.agentHeartbeat = scheduler
	runtime := deps.agentRoutine
	runtime.deps = deps
	sessions, err := gameSessions.ActiveAgentSessions(context.Background())
	if err != nil || len(sessions) != 1 || sessions[0].GameID != "nethack" || sessions[0].SessionID != "nethack-mio" {
		t.Fatalf("read confirmed existing GAMES session for adoption: %+v, %v", sessions, err)
	}
	if _, err := deps.taskManager.EnsureExternalGameActivity(context.Background(), runtime.ownerID,
		sessions[0].GameID, sessions[0].SessionID, "playing", []domaintask.ActivityParticipant{{ActorID: "mio", Role: "player"}}); err != nil {
		t.Fatalf("adopt confirmed existing GAMES session: %v", err)
	}

	release, err := scheduler.AcquireGameTurn(context.Background(), "mio", domaintask.PriorityHigh, "nethack")
	if err != nil {
		t.Fatalf("acquire real game-turn lease: %v", err)
	}
	defer release()

	seat, ready, err := runtime.livingSeats(context.Background())
	if err != nil {
		t.Fatalf("read desired living seats: %v", err)
	}
	if !ready {
		t.Fatal("running scheduler snapshot is unavailable")
	}
	if got, want := seat["mio"], (livingSeatActivity{room: "living", slot: "desk-mio", pose: "type"}); got != want {
		t.Fatalf("running mio game seat = %+v, want %+v", got, want)
	}

	actors := make([]worldread.Actor, 0, len(runtime.worldActorIDs))
	for worldID, coreID := range runtime.worldActorIDs {
		actor := worldread.Actor{
			ActorID: worldID, Present: true, RoomID: "room-" + coreID,
			Position: [3]float64{1, 2, 0}, HasPosition: true,
			HomeSceneSHA256: routineHouseViewTestSceneSHA256,
		}
		if coreID == "mio" {
			actor.RoomID = "living"
			actor.SlotID = "desk-mio"
		}
		actors = append(actors, actor)
	}
	read := routineSnapshotRead{
		snapshot: worldread.Snapshot{
			WorldID: "home-world", StateSeq: 45, Actors: actors,
			HomeSceneSHA256: routineHouseViewTestSceneSHA256,
		},
		readAt: time.Date(2026, time.November, 16, 0, 0, 0, 0, time.UTC),
	}
	projected, err := runtimeRoutineHouseViewProject(context.Background(), runtime, read)
	if err != nil {
		t.Fatalf("project canonical house view: %v", err)
	}
	foundMio := false
	for _, actor := range projected.Actors {
		if actor.ID != "mio" {
			continue
		}
		foundMio = true
		if actor.SeatID != "desk-mio" || actor.SeatAction != "type" {
			t.Fatalf("projected mio seat = %q/%q, want desk-mio/type", actor.SeatID, actor.SeatAction)
		}
	}
	if !foundMio {
		t.Fatal("canonical house projection omitted mio")
	}

	release()
	seat, ready, err = runtime.livingSeats(context.Background())
	if err != nil {
		t.Fatalf("read desired living seats after release: %v", err)
	}
	if !ready {
		t.Fatal("running scheduler snapshot is unavailable after release")
	}
	if got, want := seat["mio"], (livingSeatActivity{room: "living", slot: "desk-mio", pose: "type"}); got != want {
		t.Fatalf("active game session lost its desk after turn release: got %+v, want %+v", got, want)
	}
	projected, err = runtimeRoutineHouseViewProject(context.Background(), runtime, read)
	if err != nil {
		t.Fatalf("project house view after game turn release: %v", err)
	}
	for _, actor := range projected.Actors {
		if actor.ID == "mio" && (actor.SeatID != "desk-mio" || actor.SeatAction != "type") {
			t.Fatalf("active session projection after turn release = %q/%q, want desk-mio/type", actor.SeatID, actor.SeatAction)
		}
	}
	if activeSessionReads != 1 || sessionDetailReads != 0 {
		t.Fatalf("GAMES reads after current Task adoption and projections = active=%d detail=%d, want startup adoption only", activeSessionReads, sessionDetailReads)
	}
	current, err := deps.taskManager.SnapshotCurrentActivities(context.Background(), []string{"mio"})
	if err != nil {
		t.Fatalf("snapshot adopted GAME Task: %v", err)
	}
	participant := current["mio"]
	if participant.Task.Activity == nil || participant.Task.Activity.Kind != domaintask.ActivityKindGame ||
		participant.Task.Activity.Game == nil || participant.Task.Activity.Game.SessionID != "nethack-mio" {
		t.Fatalf("canonical current GAME activity = %+v, want adopted exact GAMES session", participant.Task.Activity)
	}
	deps.gameTaskAdmission = newGameTaskRuntimeAdmission(gameSessions, deps.taskManager)
	gameStatus = "completed"
	work, found, err := observedGameTerminalWork(context.Background(), deps, participant)
	if err != nil || !found || work.Run == nil {
		t.Fatalf("observe confirmed terminal GAMES session: work=%+v found=%t err=%v", work, found, err)
	}
	if err := work.Run(context.Background(), nil); err != nil {
		t.Fatalf("complete observer-confirmed canonical GAMES Task: %v", err)
	}
	seat, ready, err = runtime.livingSeats(context.Background())
	if err != nil {
		t.Fatalf("read desired living seats after session completion: %v", err)
	}
	if !ready {
		t.Fatal("successful empty active-session snapshot was unavailable")
	}
	if _, exists := seat["mio"]; exists {
		t.Fatalf("terminal session left a stale desired seat: %+v", seat["mio"])
	}
	if activeSessionReads != 1 || sessionDetailReads != 1 {
		t.Fatalf("GAMES reads after owner-confirmed terminal handoff and projections = active=%d detail=%d, want only explicit adoption/terminal checks", activeSessionReads, sessionDetailReads)
	}
	projected, err = runtimeRoutineHouseViewProject(context.Background(), runtime, read)
	if err != nil {
		t.Fatalf("project house view after game session completion: %v", err)
	}
	for _, actor := range projected.Actors {
		if actor.ID == "mio" && actor.SeatAction != "" {
			t.Fatalf("completed game session retained typing pose %q", actor.SeatAction)
		}
	}
}

func TestActiveGameSessionTargetsDeskBeforeFirstTurnLease(t *testing.T) {
	_, deps, server := newRoutineHouseViewTestRuntime(t, true)
	defer server.Close()
	gamesServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch request.URL.Path {
		case "/games/sessions":
			_, _ = w.Write([]byte(`{"ok":true,"source":"local_observer","sessions":[],"active_agent_sessions":[{"game_id":"nethack","session_id":"nethack-mio","personas":["mio"],"status":"launching"}]}`))
		case "/games/sessions/nethack-mio":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "session": gameObserverSessionSummary{
				GameID: "nethack", SessionID: "nethack-mio", Personas: []string{"mio"}, Status: "launching",
			}})
		default:
			http.NotFound(w, request)
		}
	}))
	defer gamesServer.Close()
	gameSessions, err := newGameObserverSessionsHTTPClient(gamesServer.URL)
	if err != nil {
		t.Fatalf("create GAMES sessions client: %v", err)
	}
	deps.agentRoutine.gameSessions = gameSessions
	sessions, err := gameSessions.ActiveAgentSessions(context.Background())
	if err != nil || len(sessions) != 1 || sessions[0].GameID != "nethack" || sessions[0].SessionID != "nethack-mio" || sessions[0].Status != "launching" {
		t.Fatalf("read confirmed launching GAMES session for adoption: %+v, %v", sessions, err)
	}
	if _, err := deps.taskManager.EnsureExternalGameActivity(context.Background(), deps.agentRoutine.ownerID,
		sessions[0].GameID, sessions[0].SessionID, "playing", []domaintask.ActivityParticipant{{ActorID: "mio", Role: "player"}}); err != nil {
		t.Fatalf("adopt confirmed launching GAMES session: %v", err)
	}
	scheduler := startLivingSeatTestScheduler(t)
	deps.agentHeartbeat = scheduler
	runtime := deps.agentRoutine
	runtime.deps = deps
	seat, ready, err := runtime.livingSeats(context.Background())
	if err != nil {
		t.Fatalf("read desired living seats before first turn: %v", err)
	}
	if !ready {
		t.Fatal("active launching session was unavailable before its first turn lease")
	}
	if got, want := seat["mio"], (livingSeatActivity{room: "living", slot: "desk-mio", pose: "type"}); got != want {
		t.Fatalf("pre-turn mio game seat = %+v, want %+v", got, want)
	}
}

func TestCurrentActivitySnapshotFailureDoesNotBecomeAnEmptySeatSet(t *testing.T) {
	_, deps, server := newRoutineHouseViewTestRuntime(t, true)
	defer server.Close()
	scheduler := startLivingSeatTestScheduler(t)
	deps.agentHeartbeat = scheduler
	runtime := deps.agentRoutine
	runtime.deps = deps
	deps.taskManager = newEmptyLivingTaskManager(t)
	observerReads := 0
	runtime.gameSessions = gameObserverSessionsReaderFunc(func(context.Context) ([]gameObserverActiveAgentSession, error) {
		observerReads++
		return nil, errGameObserverSessionsUnavailable
	})
	seats, ready, err := runtime.livingSeats(context.Background())
	if ready || !errors.Is(err, domaintask.ErrCurrentActivityNotFound) || seats != nil {
		t.Fatalf("livingSeats() = (%+v, %t, %v), want missing canonical current Task error", seats, ready, err)
	}
	read := routineSnapshotRead{snapshot: worldread.Snapshot{
		WorldID: "home-world", HomeSceneSHA256: routineHouseViewTestSceneSHA256,
	}}
	if _, err := runtimeRoutineHouseViewProject(context.Background(), runtime, read); !errors.Is(err, domaintask.ErrCurrentActivityNotFound) {
		t.Fatalf("house view projection error = %v, want missing canonical current Task", err)
	}
	if observerReads != 0 {
		t.Fatalf("GAMES observer reads during failed current-activity projections = %d, want zero", observerReads)
	}
}

func TestActiveSystemJobsTargetAssignedActorDesks(t *testing.T) {
	labels := []string{"ComfyUI保守", "ログ整理", "歌詞収集", "FxEmbedの取得確認"}
	activities := make(map[string]domaintask.CurrentActivitySnapshot, len(agentHeartbeatActorIDs))
	for index, actorID := range agentHeartbeatActorIDs {
		participant := domaintask.ActivityParticipant{ActorID: actorID, IsCurrent: true, Revision: 1}
		activities[actorID] = domaintask.CurrentActivitySnapshot{
			Task: domaintask.Task{ModuleID: systemJobModuleID, Status: domaintask.StatusRunning,
				Activity: &domaintask.ActivityMetadata{Kind: domaintask.ActivityKindRoutine, Label: labels[index%len(labels)],
					Phase: "running", Revision: 1, Participants: []domaintask.ActivityParticipant{participant}}},
			Participant: participant,
		}
	}

	seats := buildCanonicalLivingSeatTargets(activities, nil)
	for _, actorID := range agentHeartbeatActorIDs {
		if got, want := seats[actorID], (livingSeatActivity{room: "living", slot: "desk-" + actorID, pose: "type"}); got != want {
			t.Errorf("active system job seat for %s = %+v, want %+v", actorID, got, want)
		}
	}

	queued := activities["mio"]
	queued.Task.Status = domaintask.StatusQueued
	activities["mio"] = queued
	otherRoutine := activities["shiro"]
	otherRoutine.Task.ModuleID = "agent_routine"
	activities["shiro"] = otherRoutine
	evaluating := activities["midori"]
	evaluating.Task.Activity.Kind = domaintask.ActivityKindEvaluating
	activities["midori"] = evaluating
	notCurrent := activities["kuro"]
	notCurrent.Participant.IsCurrent = false
	activities["kuro"] = notCurrent
	seats = buildCanonicalLivingSeatTargets(activities, nil)
	for _, actorID := range []string{"mio", "shiro", "midori", "kuro"} {
		if seat, exists := seats[actorID]; exists {
			t.Errorf("non-active or non-system routine activity created a seat for %s: %+v", actorID, seat)
		}
	}
}

func TestRunningSystemJobProjectsSafeActivityAndOwnDesk(t *testing.T) {
	ctx := context.Background()
	cfg, deps, server := newRoutineHouseViewTestRuntime(t, true)
	defer server.Close()
	runtime := deps.agentRoutine
	cfg.Heartbeat.Routine.SystemJobs.LyricsCollector = config.RoutineSystemJobConfig{Enabled: true, ActorID: "mio"}
	var job scheduledSystemJob
	for _, candidate := range systemJobsForConfig(cfg.Heartbeat.Routine.SystemJobs) {
		if candidate.label == systemjobcli.JobLyricsCollector {
			job = candidate
			break
		}
	}
	if job.title == "" {
		t.Fatal("configured lyrics collector was not selected as a system job")
	}
	store, err := agentroutine.Open(filepath.Join(t.TempDir(), "routine.sqlite"))
	if err != nil {
		t.Fatalf("open routine checkpoint store: %v", err)
	}
	defer store.Close()
	runtime.store = store
	runtime.systemJobReleased = func(context.Context, string) (bool, error) { return true, nil }
	runtime.systemJobRunner = systemJobRunnerFunc(func(runCtx context.Context, label string) error {
		if label != job.label {
			return fmt.Errorf("system job runner label = %q, want %q", label, job.label)
		}
		snapshots, err := runtime.tasks.SnapshotCurrentActivities(runCtx, []string{"mio"})
		if err != nil {
			return fmt.Errorf("read active system job Task: %w", err)
		}
		current, found := snapshots["mio"]
		if !found || current.Task.ModuleID != systemJobModuleID || current.Task.Status != domaintask.StatusRunning {
			return fmt.Errorf("active system job current Task = %+v, found=%t", current.Task, found)
		}
		kind, safeLabel, phase, _, valid := publicCurrentActivity(current)
		if !valid || kind != "routine" || safeLabel != job.title || phase != "active" {
			return fmt.Errorf("public current activity = %q/%q/%q valid=%t, want routine/%q/active", kind, safeLabel, phase, valid, job.title)
		}
		seats, ready, err := runtime.livingSeats(runCtx)
		if err != nil || !ready {
			return errors.Join(err, errors.New("living seat targets are unavailable"))
		}
		if got, want := seats["mio"], (livingSeatActivity{room: "living", slot: "desk-mio", pose: "type"}); got != want {
			return fmt.Errorf("active system job seat = %+v, want %+v", got, want)
		}
		for actorID, seat := range seats {
			if actorID != "mio" && seat.slot != "" {
				return fmt.Errorf("passive activity for %s unexpectedly claimed a desk: %+v", actorID, seat)
			}
		}

		actors := make([]worldread.Actor, 0, len(runtime.worldActorIDs))
		for worldActorID, coreActorID := range runtime.worldActorIDs {
			actor := worldread.Actor{ActorID: worldActorID, Present: true, RoomID: "room-" + coreActorID,
				Position: [3]float64{1, 2, 0}, HasPosition: true, HomeSceneSHA256: routineHouseViewTestSceneSHA256}
			if coreActorID == "mio" {
				actor.RoomID, actor.SlotID = "living", "desk-mio"
			}
			actors = append(actors, actor)
		}
		view, err := runtimeRoutineHouseViewProject(runCtx, runtime, routineSnapshotRead{
			snapshot: worldread.Snapshot{WorldID: "home-world", StateSeq: 45, Actors: actors,
				HomeSceneSHA256: routineHouseViewTestSceneSHA256},
			readAt: time.Date(2026, time.December, 6, 0, 0, 0, 0, time.UTC),
		})
		if err != nil {
			return fmt.Errorf("project house view for active system job: %w", err)
		}
		if len(view.Actors) != len(agentHeartbeatActorIDs) {
			return fmt.Errorf("house view actor count = %d, want %d", len(view.Actors), len(agentHeartbeatActorIDs))
		}
		for _, actor := range view.Actors {
			if actor.ID != "mio" {
				continue
			}
			if actor.CurrentActivity == nil || actor.CurrentActivity.Kind != "routine" || actor.CurrentActivity.Label != job.title ||
				actor.CurrentActivity.Phase != "active" || actor.SeatID != "desk-mio" || actor.SeatAction != "type" {
				return fmt.Errorf("Mio house view = %+v, want the safe routine label and desk-mio/type", actor)
			}
			return nil
		}
		return errors.New("house view omitted Mio")
	})
	checkpoint, err := store.SaveSystemJobCheckpoint(ctx, agentroutine.SystemJobCheckpoint{
		ActorID: "mio", JobLabel: job.label, OccurrenceKey: "2026-12-06T00:00:00Z",
		State: agentroutine.SystemJobCheckpointPlanned, TaskID: modulecore.NewTaskID(),
	}, 0)
	if err != nil {
		t.Fatalf("save planned system job checkpoint: %v", err)
	}
	if err := runtime.runSystemJob(ctx, make(chan struct{}), "mio", job, checkpoint); err != nil {
		t.Fatalf("run system job with projection assertions: %v", err)
	}
}

type systemJobRunnerFunc func(context.Context, string) error

func (f systemJobRunnerFunc) Run(ctx context.Context, label string) error {
	return f(ctx, label)
}

func TestGameSessionSeatsYieldToWorkAndConversationSeats(t *testing.T) {
	sessions := []gameObserverActiveAgentSession{{
		GameID: "herzog_zwei", SessionID: "multi-agent-game", Personas: []string{"mio", "midori", "shiro", "aka"}, Status: "running",
	}}
	activities := []agentheartbeat.LivingActivity{
		{ActorID: "mio", State: "running", ActivityKind: "board"},
		{ActorID: "midori", State: "running", ActivityKind: "private"},
		{ActorID: "shiro", State: "running", ActivityKind: "routine"},
	}
	conversations := map[string]livingSeatActivity{"shiro": {room: "dining", slot: "dining-guest", pose: "talk"}}
	seats := buildLivingSeatTargets(sessions, activities, conversations, nil)
	want := map[string]livingSeatActivity{
		"mio":    {room: "living", slot: "desk-mio", pose: "review"},
		"midori": {room: "living", slot: "desk-midori", pose: "notes"},
		"shiro":  {room: "dining", slot: "dining-guest", pose: "talk"},
		"aka":    {room: "living", slot: "desk-aka", pose: "type"},
	}
	for actorID, expected := range want {
		if got := seats[actorID]; got != expected {
			t.Errorf("seat for %s = %+v, want %+v", actorID, got, expected)
		}
	}
}

func TestRunningTaskOnlyTargetsDeskBelowGameAndConversation(t *testing.T) {
	running := boardAgentWorkTestTask("private task title", "mio", domaintask.StatusRunning, domaintask.PriorityHigh, time.Now().UTC())
	sessions := []gameObserverActiveAgentSession{{GameID: "nethack", SessionID: "session", Personas: []string{"mio"}, Status: "running"}}
	conversation := map[string]livingSeatActivity{"mio": {room: "dining", slot: "dining", pose: "talk"}}
	routineLease := []agentheartbeat.LivingActivity{{ActorID: "mio", State: "running", ActivityKind: string(agentheartbeat.ActivityKindRoutine)}}
	foregroundLease := []agentheartbeat.LivingActivity{{ActorID: "mio", State: "running", ActivityKind: string(agentheartbeat.ActivityKindForeground)}}

	seat := buildLivingSeatTargets(nil, nil, nil, []domaintask.Task{running})
	if got, want := seat["mio"], (livingSeatActivity{room: "living", slot: "desk-mio", pose: "type"}); got != want {
		t.Fatalf("running task seat = %+v, want %+v", got, want)
	}
	seat = buildLivingSeatTargets(nil, foregroundLease, nil, []domaintask.Task{running})
	if got, want := seat["mio"], (livingSeatActivity{room: "living", slot: "desk-mio", pose: "type"}); got != want {
		t.Fatalf("running Task with foreground lease seat = %+v, want %+v", got, want)
	}
	seat = buildLivingSeatTargets(nil, foregroundLease, nil, nil)
	if _, exists := seat["mio"]; exists {
		t.Fatalf("foreground lease without canonical running Task created a desk: %+v", seat["mio"])
	}
	seat = buildLivingSeatTargets(nil, foregroundLease, conversation, nil)
	if _, exists := seat["mio"]; exists {
		t.Fatalf("stale conversation seat overrode a generic foreground lease: %+v", seat["mio"])
	}
	stoppingLease := []agentheartbeat.LivingActivity{{ActorID: "mio", State: "stopping", ActivityKind: string(agentheartbeat.ActivityKindForeground)}}
	seat = buildLivingSeatTargets(nil, stoppingLease, nil, []domaintask.Task{running})
	if _, exists := seat["mio"]; exists {
		t.Fatalf("stopping lease did not suppress Task desk fallback: %+v", seat["mio"])
	}
	seat = buildLivingSeatTargets(sessions, nil, nil, []domaintask.Task{running})
	if got, want := seat["mio"], (livingSeatActivity{room: "living", slot: "desk-mio", pose: "type"}); got != want {
		t.Fatalf("running task overrode active game session: got %+v, want %+v", got, want)
	}
	seat = buildLivingSeatTargets(nil, routineLease, conversation, []domaintask.Task{running})
	if got, want := seat["mio"], conversation["mio"]; got != want {
		t.Fatalf("running task overrode explicit conversation: got %+v, want %+v", got, want)
	}
	seat = buildLivingSeatTargets(nil, routineLease, nil, []domaintask.Task{running})
	if _, exists := seat["mio"]; exists {
		t.Fatalf("running task replaced routine activity with no conversation seat: %+v", seat["mio"])
	}
	seat = buildLivingSeatTargets(nil, routineLease, conversation, []domaintask.Task{running})
	if got, want := seat["mio"], conversation["mio"]; got != want {
		t.Fatalf("running task overrode routine conversation seat: got %+v, want %+v", got, want)
	}
	for _, status := range []domaintask.Status{domaintask.StatusQueued, domaintask.StatusWaiting, domaintask.StatusBlocked} {
		nonRunning := boardAgentWorkTestTask(string(status), "mio", status, domaintask.PriorityNormal, time.Now().UTC())
		seat = buildLivingSeatTargets(nil, nil, nil, []domaintask.Task{nonRunning})
		if _, exists := seat["mio"]; exists {
			t.Errorf("%s Task created a seat: %+v", status, seat["mio"])
		}
	}
}

func TestLivingSeatsUsesCanonicalCurrentTaskAfterForegroundLeaseAcquisition(t *testing.T) {
	scheduler := startLivingSeatTestScheduler(t)
	root, err := os.MkdirTemp(".", ".living-seat-task-projection-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Errorf("remove Task store fixture: %v", err)
		}
	})
	store, err := taskpersistence.NewJSONLStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close Task store: %v", err)
		}
	})
	task := boardAgentWorkTestTask("running midori task", "midori", domaintask.StatusRunning, domaintask.PriorityNormal, time.Now().UTC())
	if err := store.SaveTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	var release func()
	owner := livingSeatLeaseOnTaskListStore{JSONLStore: store, acquire: func() error {
		var acquireErr error
		release, acquireErr = scheduler.Acquire(context.Background(), "midori", domaintask.PriorityCritical)
		return acquireErr
	}}
	deps := &Dependencies{agentHeartbeat: scheduler, taskManager: taskmanager.New(&owner, taskmanager.DefaultParallelLimits())}
	t.Cleanup(func() {
		if release != nil {
			release()
		}
	})
	runtime := &agentRoutineRuntime{
		deps: deps,
		gameSessions: gameObserverSessionsReaderFunc(func(context.Context) ([]gameObserverActiveAgentSession, error) {
			return nil, nil
		}),
	}
	if err := initializeAgentCurrentActivities(context.Background(), deps.taskManager, "mio", nil, nil); err != nil {
		t.Fatalf("initialize current activity Tasks: %v", err)
	}
	seats, ready, err := runtime.livingSeats(context.Background())
	if release != nil {
		release()
	}
	if err != nil || !ready {
		t.Fatalf("livingSeats() = (%+v, %t, %v), want a complete canonical current snapshot after lease acquisition", seats, ready, err)
	}
	if got, want := seats["midori"], (livingSeatActivity{room: "living", slot: "desk-midori", pose: "type"}); got != want {
		t.Fatalf("running Task with foreground acquired during Task read seat = %+v, want %+v", got, want)
	}
}

type livingSeatLeaseOnTaskListStore struct {
	*taskpersistence.JSONLStore
	mu       sync.Mutex
	acquired bool
	acquire  func() error
}

func newEmptyLivingTaskManager(t *testing.T) *taskmanager.Manager {
	t.Helper()
	root, err := os.MkdirTemp(".", ".living-seat-empty-tasks-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Errorf("remove empty Task store fixture: %v", err)
		}
	})
	store, err := taskpersistence.NewJSONLStore(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close empty Task store fixture: %v", err)
		}
	})
	return taskmanager.New(store, taskmanager.DefaultParallelLimits())
}

func (s *livingSeatLeaseOnTaskListStore) ListTasks(ctx context.Context, filter domaintask.Filter) ([]domaintask.Task, error) {
	s.mu.Lock()
	shouldAcquire := !s.acquired && filter.Assignee == "mio"
	if shouldAcquire {
		s.acquired = true
	}
	s.mu.Unlock()
	if shouldAcquire {
		if err := s.acquire(); err != nil {
			return nil, err
		}
	}
	return s.JSONLStore.ListTasks(ctx, filter)
}

func startLivingSeatTestScheduler(t *testing.T) *agentheartbeat.Scheduler {
	t.Helper()
	scheduler := agentheartbeat.New(agentHeartbeatActorIDs, agentheartbeat.Sources{}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = scheduler.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		waitCtx, waitCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer waitCancel()
		if err := scheduler.Wait(waitCtx); err != nil {
			t.Errorf("wait for scheduler shutdown: %v", err)
		}
	})
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for {
		if _, ready := scheduler.LivingSnapshot(context.Background(), nil); ready {
			return scheduler
		}
		select {
		case <-deadline.C:
			t.Fatal("scheduler did not become available")
		default:
			time.Sleep(time.Millisecond)
		}
	}
}

func TestRestSeatsReservePhysicalChairsAndKeepConfirmedOccupants(t *testing.T) {
	desired := make(map[string]livingSeatActivity)
	for _, id := range agentHeartbeatActorIDs {
		desired[id] = livingSeatActivity{pose: "relax"}
	}
	actors := []worldread.Actor{{ActorID: "world-shiro", SlotID: "sofa-stool"}, {ActorID: "visitor", SlotID: "meeting-sofa-center"}, {ActorID: "another", TargetSlotID: "dining-window-north"}}
	assignRestSeats(desired, actors, map[string]string{"world-shiro": "shiro"}, false)
	used := map[string]bool{"sofa": true, "dining-window-north": true}
	for id, target := range desired {
		if used[target.slot] || target.room == "" || target.room != livingSeatRoom(target.slot) || target.pose != "relax" {
			t.Fatalf("invalid or conflicting rest place for %s: %+v", id, target)
		}
		used[target.slot] = true
	}
	if desired["shiro"].slot != "sofa-stool" {
		t.Fatal("already seated resident lost their current rest point")
	}
	if len(livingRestSlots) != 11 {
		t.Fatalf("got %d rest points", len(livingRestSlots))
	}
	assignRestSeats(desired, actors, map[string]string{"world-shiro": "shiro"}, true)
	for _, target := range desired {
		if target.room != "dining" {
			t.Fatalf("rest blocked a meeting sofa seat: %+v", target)
		}
	}
}
