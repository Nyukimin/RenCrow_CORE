package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/boardcommunication"
	worldmeeting "github.com/Nyukimin/RenCrow_CORE/internal/adapter/taskmeeting"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/worldread"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/actionmanager"
	schedulerapp "github.com/Nyukimin/RenCrow_CORE/internal/application/scheduler"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/taskmanager"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/transportmanager"
	domainaction "github.com/Nyukimin/RenCrow_CORE/internal/domain/action"
	domainagent "github.com/Nyukimin/RenCrow_CORE/internal/domain/agent"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/execution"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/llm"
	domainscheduler "github.com/Nyukimin/RenCrow_CORE/internal/domain/scheduler"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	domainmeeting "github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
	domaintransport "github.com/Nyukimin/RenCrow_CORE/internal/domain/transport"
	llmmiddleware "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/llm/middleware"
	actionpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/action"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/eventstore"
	schedulerpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/scheduler"
	taskpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/task"
	transportpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/transport"
	workstreampersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/workstream"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

func TestTaskMeetingOccurrenceTaskTimingIsOneShotAtScheduledDue(t *testing.T) {
	due := time.Date(2026, 11, 18, 9, 0, 0, 0, time.FixedZone("JST", 9*60*60))
	deadline := due.Add(2 * time.Hour)
	duration := int64(900)
	base := modulecore.TaskTiming{
		Timezone: "Asia/Tokyo", NotBefore: func() *time.Time { value := due.Add(-time.Minute); return &value }(),
		DeadlineAt: &deadline, EstimatedDurationSeconds: &duration,
		Recurrence: &modulecore.TaskRecurrence{Frequency: modulecore.TaskRecurrenceDaily, Times: []string{"09:00"}},
	}
	actual, err := taskMeetingOccurrenceTaskTiming(base, due)
	if err != nil {
		t.Fatalf("project occurrence timing: %v", err)
	}
	if actual.ScheduledStartAt == nil || !actual.ScheduledStartAt.Equal(due) {
		t.Fatalf("scheduled start = %v, want original due %v", actual.ScheduledStartAt, due)
	}
	if actual.Recurrence == nil || actual.Recurrence.Frequency != modulecore.TaskRecurrenceNone || len(actual.Recurrence.Times) != 0 || len(actual.Recurrence.Weekdays) != 0 {
		t.Fatalf("occurrence timing retained daily recurrence: %+v", actual.Recurrence)
	}
	if actual.Timezone != base.Timezone || actual.NotBefore == nil || !actual.NotBefore.Equal(*base.NotBefore) || actual.DeadlineAt == nil || !actual.DeadlineAt.Equal(deadline) || actual.EstimatedDurationSeconds == nil || *actual.EstimatedDurationSeconds != duration {
		t.Fatalf("occurrence timing lost owner constraints: got=%+v base=%+v", actual, base)
	}
	if err := actual.Validate(); err != nil {
		t.Fatalf("projected timing is invalid: %v", err)
	}
}

func TestTaskMeetingRuntimeExecutorFailsClosedWithoutNativeOwners(t *testing.T) {
	if got := newRuntimeTaskMeetingOccurrenceExecutor(nil, nil, agentRuntime{}); got != nil {
		t.Fatalf("executor without native owner ports = %T, want nil", got)
	}
	if got := newRuntimeTaskMeetingOccurrenceExecutorWithClock(nil, nil, agentRuntime{}, time.Now); got != nil {
		t.Fatalf("clock executor without native owner ports = %T, want nil", got)
	}
	if runtimeTaskMeetingOwnersReady(nil) {
		t.Fatal("nil runtime dependencies reported owner ports ready")
	}
}

func TestRuntimeTaskMeetingOccurrenceRunsEightActorsThroughNativeOwners(t *testing.T) {
	runNativeMeetingFixture(t, "")
}

func TestRuntimeLivingManualTopicMeetingRunsEightActorsThroughNativeOwners(t *testing.T) {
	runNativeMeetingFixture(t, "れんさんのすきなところをみんなで話し合う")
}

func TestRuntimeLivingManualBookMeetingRunsFourActorsThroughNativeOwners(t *testing.T) {
	runNativeMeetingFixtureMode(t, "注文の多い料理店", true, false)
}

func TestRuntimeLivingBookMeetingRecoversUnknownReport(t *testing.T) {
	runNativeMeetingFixtureMode(t, "注文の多い料理店", true, true)
}

func runNativeMeetingFixture(t *testing.T, topic string) {
	runNativeMeetingFixtureMode(t, topic, false, false)
}

func TestRuntimeLivingMeetingHistoricalCorrectionNativeOwners(t *testing.T) {
	runNativeMeetingFixtureExtended(t, "", false, false, true)
}
func runNativeMeetingFixtureMode(t *testing.T, topic string, bookMode, recoverKuro bool) {
	t.Helper()
	runNativeMeetingFixtureExtended(t, topic, bookMode, recoverKuro, false)
}
func runNativeMeetingFixtureExtended(t *testing.T, topic string, bookMode, recoverKuro, historicalCorrection bool) {
	t.Helper()
	setTaskMeetingWorldReadCredential(t)
	ctx := context.Background()
	dir := t.TempDir()
	now := time.Date(2026, time.November, 18, 8, 2, 0, 0, time.FixedZone("JST", 9*60*60))
	clock := func() time.Time { return now }
	queue, err := newRuntimePersistenceQueue()
	if err != nil {
		t.Fatalf("open shared persistence queue: %v", err)
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := queue.Shutdown(shutdownCtx); err != nil {
			t.Errorf("shutdown shared persistence queue: %v", err)
		}
	}()
	taskPath := filepath.Join(dir, "tasks")
	eventPath := filepath.Join(dir, "events.sqlite")
	workstreamPath := filepath.Join(dir, "workstream.sqlite")
	taskStore, err := taskpersistence.NewJSONLStoreWithOptions(taskPath, taskpersistence.OpenOptions{Index: true, TaskMeetingClock: clock})
	if err != nil {
		t.Fatalf("open Task owner: %v", err)
	}
	if err := bindRuntimeOwnerPersistenceQueue(taskStore, queue); err != nil {
		t.Fatalf("bind Task owner to shared persistence queue: %v", err)
	}
	writeQueue, err := eventstore.NewPersistenceQueueWriteQueue(queue)
	if err != nil {
		t.Fatalf("construct EventStore shared queue adapter: %v", err)
	}
	eventStore, err := eventstore.NewSQLiteStoreWithWriteQueueAndTaskMeetingClock(eventPath, writeQueue, clock)
	if err != nil {
		t.Fatalf("open EventStore owner: %v", err)
	}
	workstreamStore, err := workstreampersistence.NewSQLiteStoreWithTaskMeetingClock(workstreamPath, clock)
	if err != nil {
		t.Fatalf("open Workstream owner: %v", err)
	}
	defer func() {
		if taskStore != nil {
			if err := taskStore.Close(); err != nil {
				t.Errorf("close Task owner: %v", err)
			}
		}
		if eventStore != nil {
			if err := eventStore.Close(); err != nil {
				t.Errorf("close EventStore owner: %v", err)
			}
		}
		if workstreamStore != nil {
			if err := workstreamStore.Close(); err != nil {
				t.Errorf("close Workstream owner: %v", err)
			}
		}
	}()
	manager := taskmanager.New(taskStore, taskmanager.DefaultParallelLimits(), taskmanager.WithClock(clock))
	if err := bindRuntimeOwnerPersistenceQueue(manager, queue); err != nil {
		t.Fatalf("bind TaskManager to shared persistence queue: %v", err)
	}
	actionOwner, err := newRuntimeActionOwner(filepath.Join(dir, "runtime"), actionpersistence.OpenOptions{Index: true}, queue)
	if err != nil {
		t.Fatalf("open Action owner on shared queue: %v", err)
	}
	transportStore, err := transportpersistence.NewJSONLStore(filepath.Join(dir, "runtime", "state", "transport"))
	if err != nil {
		t.Fatalf("open Transport owner store: %v", err)
	}
	if err := transportStore.SetPersistenceQueue(queue); err != nil {
		t.Fatalf("bind Transport owner to shared queue: %v", err)
	}
	transportManager := transportmanager.New(transportStore, actionOwner.manager)
	provider := &runtimeTaskMeetingFakeProvider{expectedTopic: topic, failBookKuro: recoverKuro}
	bookFacilitatorID := "shiro"
	if bookMode {
		provider.concernActor = "midori"
		provider.bookClosing = "The four perspectives connect while preserving their differences; this closes our discussion. The timeline should be reviewed with the owner before release."
	}
	actionActorID := "mio"
	if bookMode {
		actionActorID = bookFacilitatorID
	}
	wrappedProvider, err := llmmiddleware.WithActionExecutionOwners(provider, actionOwner.manager, manager, transportManager, actionActorID)
	if err != nil {
		t.Fatalf("wrap deterministic provider with native Action/Transport owners: %v", err)
	}
	cfg := validRuntimeTaskMeetingConfig()
	if topic != "" {
		cfg.Heartbeat.Routine.DailyReportMeetings.CoordinatorActorID = "mio"
	}
	cfg.Heartbeat.Routine.DailyReportMeetings.BoardPublication = &domainmeeting.BoardPublication{
		ChannelID: "rencrow", SenderPrincipalID: "rencrow-comm", Recipients: []string{},
	}
	boardClient := &meetingBoardTestClient{lostAt: 1}
	deps := &Dependencies{
		taskStore: taskStore, taskManager: manager, canonicalEventStore: eventStore, workstreamStore: workstreamStore,
		taskCenterUserID: "owner-1", taskCenterUserToken: []byte("fixture-owner-token"),
	}
	var bookBoard *nativeBookMeetingBoardWire
	if bookMode {
		bookBoard = newNativeBookMeetingBoardWire(t, "t_bookclub", "slack_c0c6j86evsr", topic)
		deps.boardCommunicationActorBoots = map[string]*boardCommunicationBoot{bookFacilitatorID: bookBoard.boot("owner-1")}
	}
	actors := agentRuntime{
		Mio:   domainagent.NewMioAgent(wrappedProvider, nil, nil, nil, nil, nil).WithSystemPrompt("fixture mio"),
		Shiro: domainagent.NewShiroAgent(wrappedProvider, nil, nil, "fixture shiro", nil),
		Heavy: domainagent.NewHeavyAgent(wrappedProvider, "fixture kuro"),
		Wild:  domainagent.NewWildAgent(wrappedProvider, "fixture midori"),
	}
	coders := []*coderAdapter{
		{domainCoder: domainagent.NewCoderAgent(wrappedProvider, nil, nil, "aka")},
		{domainCoder: domainagent.NewCoderAgent(wrappedProvider, nil, nil, "ao")},
		{domainCoder: domainagent.NewCoderAgent(wrappedProvider, nil, nil, "kin")},
		{domainCoder: domainagent.NewCoderAgent(wrappedProvider, nil, nil, "gin")},
	}
	scheduleID, enabled, err := registerRuntimeTaskMeetingSchedule(ctx, cfg, deps, actors, coders...)
	if err != nil || !enabled || scheduleID.Validate() != nil {
		t.Fatalf("register actual meeting owner: id=%s enabled=%t err=%v", scheduleID, enabled, err)
	}
	timing := cfg.Heartbeat.Routine.DailyReportMeetings.TaskTiming()
	key, schedule, due := taskMeetingOccurrenceFixture(t, scheduleID, timing)
	if topic != "" {
		store := schedulerpersistence.NewJSONLStore(filepath.Join(dir, "scheduler"))
		if err := store.SaveSchedule(ctx, schedule); err != nil {
			t.Fatal(err)
		}
		deps.taskMeetingBindingsReady, deps.taskMeetingScheduleID, deps.schedulerStore = true, scheduleID, store
		deps.taskMeetingOccurrenceExecutor = newRuntimeTaskMeetingOccurrenceExecutorWithClock(cfg, deps, actors, clock, coders...)
		const requestID = "78010e13-d2be-49d3-b4fc-ec614c1d8893"
		manualRequest := map[string]string{"request_id": requestID, "topic": topic}
		if bookMode {
			manualRequest = map[string]string{"request_id": requestID, "book_title": topic, "board_thread_id": "t_bookclub",
				"board_channel_id": "slack_c0c6j86evsr", "facilitator_id": bookFacilitatorID}
		}
		body, err := json.Marshal(manualRequest)
		if err != nil {
			t.Fatal(err)
		}
		handler := withInteractionProfileGuard(runtimeLivingMeetingViewHandler(cfg, deps))
		for i := 0; i < 2; i++ {
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+runtimeLivingMeetingViewPath, strings.NewReader(string(body)))
			req.RemoteAddr = "127.0.0.1:1234"
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-RenCrow-Client", "RenCrow_PORTAL")
			req.Header.Set(interactionProfileHeader, "portal-living")
			resp := httptest.NewRecorder()
			handler.ServeHTTP(resp, req)
			if resp.Code != http.StatusAccepted {
				t.Fatalf("convene returned %d: %s", resp.Code, resp.Body.String())
			}
		}
		rows, _, err := store.ListSchedulesFiltered(ctx, 10, func(s domainscheduler.Schedule) bool { return s.TaskMeetingManual != nil })
		if err != nil || len(rows) != 1 {
			t.Fatalf("manual dispatch rows=%d err=%v", len(rows), err)
		}
		schedule = rows[0]
		due.ScheduledAt, due.Timing = schedule.NextRunAt, *schedule.Timing
		due.OccurrenceKey, err = domainscheduler.OccurrenceKey(schedule, due.ScheduledAt, domainmeeting.TimezoneJST)
		if err != nil {
			t.Fatal(err)
		}
		key.Slot, key.RequestID = now.Format("15:04"), requestID
	}
	resolved, err := resolveRuntimeTaskMeetingOccurrence(ctx, cfg, deps, schedule, due, actors, coders...)
	if err != nil {
		t.Fatalf("pin/read actual occurrence: %v", err)
	}
	if resolved.Key != key {
		t.Fatalf("resolved key=%s want=%s", resolved.Key, key)
	}
	audience := resolved.meetingAudience()
	actorCount := len(audience)
	if bookMode && (actorCount != 4 || len(resolved.Declaration.Audience) != domaintask.TaskMeetingAudienceSize || audience[0] != bookFacilitatorID || audience[1] != "mio" || audience[2] != "kuro" || audience[3] != "midori") {
		t.Fatalf("book occurrence changed daily registration or facilitator-first roster: daily=%v occurrence=%v", resolved.Declaration.Audience, audience)
	}
	statusActor := audience[0]
	publicTask, publicRun, err := manager.CreateAndStartRun(ctx, domaintask.Task{
		Title: "fixture-public-task-title-must-not-leak", OwnerID: statusActor, Assignee: statusActor, Route: domaintask.RouteGeneral,
	}, domaintask.SharedRoleContext{})
	if err != nil {
		t.Fatalf("create real public self Task/Run: %v", err)
	}
	foreignTask, err := manager.Create(ctx, domaintask.Task{
		Title: "fixture-foreign-task-title-must-not-leak", OwnerID: statusActor, Assignee: "outsider", Route: domaintask.RouteGeneral,
	}, domaintask.SharedRoleContext{})
	if err != nil {
		t.Fatalf("create foreign public Task control: %v", err)
	}
	privateTask := domaintask.Task{
		TaskID: modulecore.NewTaskID(), Title: "fixture-private-task-title-must-not-leak", OwnerID: statusActor, Assignee: statusActor,
		Route: domaintask.RouteGeneral, WorkstreamID: modulecore.NewWorkstreamID(), GoalID: modulecore.NewGoalID(),
		PrivateAccess: &domaintask.TaskPrivateAccess{Scope: domaintask.TaskAccessScopeUser, AuthenticatedUserID: "taskmeeting-fixture-user"},
	}
	privateTask.ApplyDefaults(clock())
	if err := taskStore.SaveTaskAuthorized(ctx, privateTask, func(_ context.Context, input domaintask.TaskWriteAuthorizationInput) error {
		if input.TaskID != privateTask.TaskID || input.WorkstreamID != privateTask.WorkstreamID || input.GoalID != privateTask.GoalID || input.AuthenticatedUserID != "taskmeeting-fixture-user" {
			return errors.New("private Task fixture authorization tuple mismatch")
		}
		return nil
	}); err != nil {
		t.Fatalf("save private Task control through authorized owner port: %v", err)
	}
	provider.statusActor = statusActor
	provider.statusTaskRef = publicTask.TaskID
	provider.foreignTaskRef = foreignTask.TaskID
	provider.privateTaskRef = privateTask.TaskID
	executorValue := newRuntimeTaskMeetingOccurrenceExecutorWithClock(cfg, deps, actors, clock, coders...)
	executor, ok := executorValue.(*runtimeTaskMeetingOccurrenceExecutor)
	if !ok || executor == nil {
		t.Fatalf("executor did not bind native owners/actor roster: native_owners=%t bindings=%t registered=%d", runtimeTaskMeetingOwnersReady(deps), taskMeetingRuntimeBindingsReady(cfg, actors, coders...), len(registeredTaskMeetingActors(cfg, actors, coders...)))
	}
	// The WORLD connection remains pinned to the registered owner declaration
	// (eight actors); the occurrence-specific gather request selects only the
	// four book participants from that authenticated read scope.
	bookOccurrence, err := domainmeeting.NewOccurrence(resolved.Config, resolved.Key)
	if err != nil {
		t.Fatal(err)
	}
	fakeWorld := runtimeTaskMeetingFakeWorld{declaration: resolved.Declaration, seats: bookOccurrence.WorldSeatAssignments}
	executor.worldSnapshotReader = fakeWorld
	setRuntimeTaskMeetingFakeGather(executor, fakeWorld)
	wakeupTest := bookMode && !recoverKuro
	if bookMode {
		deps.taskMeetingOccurrenceExecutor = executor
	}
	if wakeupTest {
		provider.firstGenerate = make(chan time.Time, 1)
	}
	executor.minutesPublisher = runtimeTaskMeetingBoardPublisher{client: boardClient}
	statuses, err := executor.taskMeetingShareableStatuses(ctx, statusActor)
	if err != nil || len(statuses) != 1 || statuses[0].ActorID != statusActor || statuses[0].TaskRef != publicTask.TaskID || statuses[0].Status != domaintask.StatusRunning {
		t.Fatalf("public self status projection = %+v err=%v, want only the exact public self Task", statuses, err)
	}
	ownerCtx, err := executor.withOwnerScope(ctx, resolved.meetingCoordinatorActorID(), resolved.Key.String()+"|verify")
	if err != nil {
		t.Fatalf("bind occurrence verification scope: %v", err)
	}
	access, err := (runtimeTaskMeetingAuthority{snapshot: resolved}).AuthorizeOccurrence(ownerCtx, resolved.Key, resolved.Config)
	if err != nil {
		t.Fatalf("authorize result read: %v", err)
	}
	var deliveredBeforeRetry []domainmeeting.Report
	if bookMode {
		var ackCommittedAt time.Time
		if wakeupTest {
			service := schedulerapp.NewService(deps.schedulerStore, schedulerTargetRouter{taskMeeting: executor}).WithNow(clock)
			if _, ran, err := service.RunDueSchedule(ctx, string(schedule.ScheduleID)); err != nil || !ran {
				t.Fatalf("scheduler did not persist its initial pending book occurrence: ran=%v err=%v", ran, err)
			}
			cancelWake, doneWake, wake := startSharedSchedulerLoop(ctx, service, []modulecore.ScheduleID{schedule.ScheduleID})
			defer func() {
				cancelWake()
				select {
				case <-doneWake:
				case <-time.After(3 * time.Second):
					t.Error("LIVING acknowledgement scheduler worker did not stop")
				}
			}()
			deps.schedulerRuntimeWake = func(scheduleID modulecore.ScheduleID, occurrenceID string, ready schedulerOccurrenceWakeReadiness) {
				ackCommittedAt = time.Now()
				wake(scheduleID, occurrenceID, ready)
			}
		} else if _, err := executor.ExecuteScheduledOccurrence(ctx, schedule, due); !errors.Is(err, errTaskMeetingCheckpointPending) {
			t.Fatalf("book-club occurrence without actual LIVING acknowledgement was not left pending: %v", err)
		}
		pendingView, err := runtimeLivingMeetingProject(ctx, executor, now)
		if err != nil || pendingView.LatestOccurrence == nil || len(pendingView.LatestOccurrence.WorldSeatAssignments) != 4 ||
			pendingView.LatestOccurrence.LivingSeatedAcknowledged == nil || *pendingView.LatestOccurrence.LivingSeatedAcknowledged {
			t.Fatalf("pending book-club view did not expose seats and false acknowledgement: latest=%+v err=%v", pendingView.LatestOccurrence, err)
		}
		seats := make(map[string]string, len(bookOccurrence.WorldSeatAssignments))
		for _, assignment := range bookOccurrence.WorldSeatAssignments {
			seats[assignment.ActorID] = assignment.SlotID
		}
		ackRequest := runtimeLivingMeetingManualRequest{Action: runtimeLivingMeetingConfirmLivingSeatedAction, OccurrenceID: key.String(), Seats: seats}
		body, err := json.Marshal(ackRequest)
		if err != nil {
			t.Fatal(err)
		}
		handler := withInteractionProfileGuard(runtimeLivingMeetingViewHandler(cfg, deps))
		req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+runtimeLivingMeetingViewPath, strings.NewReader(string(body)))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-RenCrow-Client", "RenCrow_PORTAL")
		req.Header.Set(interactionProfileHeader, "portal-living")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		if response.Code != http.StatusAccepted || !strings.Contains(response.Body.String(), `"acknowledged":true`) {
			t.Fatalf("living seating acknowledgement returned %d: %s", response.Code, response.Body.String())
		}
		if wakeupTest {
			select {
			case firstGenerationAt := <-provider.firstGenerate:
				if ackCommittedAt.IsZero() || firstGenerationAt.Sub(ackCommittedAt) > 5*time.Second {
					t.Fatalf("first native generation did not follow durable LIVING acknowledgement promptly: ack=%s generation=%s", ackCommittedAt, firstGenerationAt)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("durable LIVING acknowledgement did not promptly wake the exact pending occurrence")
			}
			completed := false
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
				rows, err := deps.schedulerStore.ListSchedules(ctx, 10)
				if err != nil {
					t.Fatalf("read scheduler result after wake: %v", err)
				}
				for _, row := range rows {
					if row.ScheduleID == schedule.ScheduleID && row.PendingOccurrenceAt == nil {
						completed = true
					}
				}
				if completed {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if !completed {
				t.Fatal("woken meeting did not settle its persisted scheduler occurrence")
			}
		}
	}
	if recoverKuro {
		if _, err := executor.ExecuteScheduledOccurrence(ctx, schedule, due); err == nil || provider.failedBookRun == "" {
			t.Fatalf("Kuro invalid report did not stop execution: %v", err)
		}
		stopped, found, err := workstreamStore.FindMeetingOccurrence(ownerCtx, access, resolved.Key)
		if err != nil || !found || len(stopped.Reports) != 2 || stopped.CurrentTurn == nil || stopped.CurrentTurn.ActorID != "kuro" {
			t.Fatalf("unexpected meeting after failed report: %+v err=%v", stopped, err)
		}
		deliveredBeforeRetry = stopped.Reports
		deps.taskMeetingOccurrenceExecutor = executor
		retry := runtimeLivingMeetingManualRequest{
			Action: runtimeLivingMeetingRetryUnknownReportAction, RequestID: string(modulecore.NewRequestID()), OccurrenceKey: key.String(),
			ActorID: stopped.CurrentTurn.ActorID, ExpectedRequestID: stopped.CurrentTurn.GenerationRequestID,
		}
		body, err := json.Marshal(retry)
		if err != nil {
			t.Fatal(err)
		}
		handler := withInteractionProfileGuard(runtimeLivingMeetingViewHandler(cfg, deps))
		for n, want := range []int{http.StatusAccepted, http.StatusConflict} {
			req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+runtimeLivingMeetingViewPath, strings.NewReader(string(body)))
			req.RemoteAddr = "127.0.0.1:1234"
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-RenCrow-Client", "RenCrow_PORTAL")
			req.Header.Set(interactionProfileHeader, "portal-living")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, req)
			if response.Code != want {
				t.Fatalf("retry %d returned %d: %s", n, response.Code, response.Body.String())
			}
		}
		ackRequest := runtimeLivingMeetingManualRequest{Action: runtimeLivingMeetingConfirmLivingSeatedAction, OccurrenceID: key.String(),
			Seats: make(map[string]string, len(bookOccurrence.WorldSeatAssignments))}
		for _, assignment := range bookOccurrence.WorldSeatAssignments {
			ackRequest.Seats[assignment.ActorID] = assignment.SlotID
		}
		ackBody, err := json.Marshal(ackRequest)
		if err != nil {
			t.Fatal(err)
		}
		ackReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+runtimeLivingMeetingViewPath, strings.NewReader(string(ackBody)))
		ackReq.RemoteAddr = "127.0.0.1:1234"
		ackReq.Header.Set("Content-Type", "application/json")
		ackReq.Header.Set("X-RenCrow-Client", "RenCrow_PORTAL")
		ackReq.Header.Set(interactionProfileHeader, "portal-living")
		ackResponse := httptest.NewRecorder()
		handler.ServeHTTP(ackResponse, ackReq)
		if ackResponse.Code != http.StatusAccepted {
			t.Fatalf("duplicate living seating acknowledgement after reporting returned %d: %s", ackResponse.Code, ackResponse.Body.String())
		}
	}
	if !bookMode && topic == "" {
		outage := fakeWorld
		outage.snapshotError = errors.Join(worldread.ErrUnavailable, errors.New("private endpoint test detail"))
		setRuntimeTaskMeetingFakeGather(executor, outage)
		router := schedulerTargetRouter{taskMeeting: executor}
		summary, err := router.ExecuteScheduledOccurrence(ctx, schedule, due)
		var def *schedulerapp.DeferredError
		if !errors.As(err, &def) || summary != "task meeting checkpoint pending: world_snapshot_unavailable" || provider.reportCalls != 0 || len(boardClient.rows) != 0 {
			t.Errorf("WORLD outage not separately qualified before retry: safeSummary=%q deferred=%t", summary, errors.As(err, &def))
		}

		if historicalCorrection {
			store := schedulerpersistence.NewJSONLStore(filepath.Join(dir, "scheduler"))
			if err := store.SaveSchedule(ctx, schedule); err != nil {
				t.Fatal(err)
			}
			deps.schedulerStore = store
			deps.taskMeetingScheduleID = scheduleID
			deps.taskMeetingBindingsReady = true
			deps.taskMeetingOccurrenceExecutor = executor
			waiting, found, err := workstreamStore.FindMeetingOccurrence(ownerCtx, access, resolved.Key)
			if err != nil || !found || waiting.Status != domainmeeting.StatusGathering {
				t.Fatalf("expected active gathering %v", err)
			}
			now = waiting.DeadlineAt.Add(time.Second)
			boardClient.lostAt = 0
			if _, err := router.ExecuteScheduledOccurrence(ctx, schedule, due); err == nil || errors.As(err, &def) {
				t.Fatalf("bad terminal not failure %v", err)
			}
			terminal, found, err := workstreamStore.FindMeetingOccurrence(ownerCtx, access, resolved.Key)
			if err != nil || !found || terminal.Status != domainmeeting.StatusPartial || terminal.PartialMinutes == nil {
				t.Fatalf("terminal not proven %v status=%s", err, terminal.Status)
			}
			old := domainscheduler.RunLog{RunID: modulecore.NewRunID(), ScheduleID: scheduleID, OccurrenceKey: due.OccurrenceKey, Trigger: "due", Status: "completed", StartedAt: now, CompletedAt: now.Add(time.Second), Summary: "task meeting checkpoint processed"}
			if err = store.SaveRunLog(ctx, old); err != nil {
				t.Fatal(err)
			}
			original, _ := json.Marshal(old)
			digest := sha256.Sum256(original)
			expectedArtifact := string(terminal.PartialMinutes.Reference.ArtifactID)
			request := runtimeLivingMeetingManualRequest{Action: runtimeLivingMeetingCorrectHistoricalDailyRunAction, OccurrenceKey: key.String(), ExpectedRunID: string(old.RunID), ExpectedOriginalSHA256: hex.EncodeToString(digest[:]), ExpectedMinutesArtifactID: expectedArtifact}
			readRaw := func() []byte {
				b, e := os.ReadFile(filepath.Join(dir, "scheduler", "scheduler_run.jsonl"))
				if e != nil {
					t.Fatal(e)
				}
				return b
			}
			before := readRaw()
			boardRows := len(boardClient.rows)
			calls := provider.calls
			invoke := func(request runtimeLivingMeetingManualRequest, authenticated bool) int {
				body, _ := json.Marshal(request)
				r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+runtimeLivingMeetingViewPath, strings.NewReader(string(body)))
				r.RemoteAddr = "127.0.0.1:1234"
				r.Header.Set("Content-Type", "application/json")
				if authenticated {
					r.Header.Set("X-RenCrow-Client", "RenCrow_PORTAL")
					r.Header.Set(interactionProfileHeader, "portal-living")
					r.Header.Set("Authorization", "Bearer fixture-owner-token")
				}
				response := httptest.NewRecorder()
				withInteractionProfileGuard(runtimeLivingMeetingViewHandler(cfg, deps)).ServeHTTP(response, r)
				return response.Code
			}
			if status := invoke(request, false); status == http.StatusOK {
				t.Fatal("untrusted owner route accepted")
			}
			for _, token := range []string{"", "Bearer wrong-fixture-owner"} {
				body, _ := json.Marshal(request)
				r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+runtimeLivingMeetingViewPath, strings.NewReader(string(body)))
				r.RemoteAddr = "127.0.0.1:1234"
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("X-RenCrow-Client", "RenCrow_PORTAL")
				r.Header.Set(interactionProfileHeader, "portal-living")
				if token != "" {
					r.Header.Set("Authorization", token)
				}
				response := httptest.NewRecorder()
				withInteractionProfileGuard(runtimeLivingMeetingViewHandler(cfg, deps)).ServeHTTP(response, r)
				if response.Code != http.StatusUnauthorized {
					t.Fatalf("existing owner bearer not required status=%d", response.Code)
				}
			}

			bad := request
			bad.ExpectedOriginalSHA256 = strings.Repeat("0", 64)
			if status := invoke(bad, true); status != http.StatusConflict {
				t.Fatalf("wrong original hash status=%d", status)
			}
			bad = request
			bad.ExpectedMinutesArtifactID = string(modulecore.NewArtifactID())
			if status := invoke(bad, true); status != http.StatusConflict {
				t.Fatalf("wrong artifact status=%d", status)
			}
			bad = request
			bad.ExpectedRunID = string(modulecore.NewRunID())
			if status := invoke(bad, true); status != http.StatusConflict {
				t.Fatalf("different run status=%d", status)
			}
			bad = request
			bad.OccurrenceKey = key.String() + "|78010e13-d2be-49d3-b4fc-ec614c1d8893"
			if status := invoke(bad, true); status != http.StatusBadRequest {
				t.Fatalf("manual occurrence status=%d", status)
			}
			bad = request
			bad.Topic = "unrelated operation"
			if status := invoke(bad, true); status != http.StatusBadRequest {
				t.Fatalf("mixed action status=%d", status)
			}
			for i := 0; i < 2; i++ {
				if status := invoke(request, true); status != http.StatusOK {
					t.Fatalf("valid correction response=%d", status)
				}
			}
			rows, err := store.ListRunLogs(ctx, 10)
			if err != nil || len(rows) != 1 || rows[0].Status != "failed" || rows[0].HistoricalCorrection == nil {
				t.Fatalf("corrected native scheduler projection absent: %v rows=%d", err, len(rows))
			}
			if !bytes.Equal(before, readRaw()) || provider.calls != calls || len(boardClient.rows) != boardRows {
				t.Fatal("unexpected mutation or regeneration")
			}
			after, found, err := workstreamStore.FindMeetingOccurrence(ownerCtx, access, resolved.Key)
			if err != nil || !found || !reflect.DeepEqual(terminal, after) {
				t.Fatal("original meeting changed")
			}
			return
		}
		for _, tc := range []struct {
			cause error
			label string
		}{
			{worldread.ErrForbidden, "world_snapshot_access_denied"},
			{worldread.ErrContract, "world_snapshot_contract"},
		} {
			outage.snapshotError = errors.Join(tc.cause, errors.New("private text to redact"))
			setRuntimeTaskMeetingFakeGather(executor, outage)
			safe, err := router.ExecuteScheduledOccurrence(ctx, schedule, due)
			if !errors.As(err, &def) || safe != "task meeting checkpoint pending: "+tc.label || provider.reportCalls != 0 || len(boardClient.rows) != 0 {
				t.Errorf("non-sensitive failure label missing: %q", safe)
			}
		}
		// Seat release uses the actual owner-scoped hook while the same
		// scheduled meeting is still waiting for WORLD. No synthetic ACK.
		seatRuntime := &agentRoutineRuntime{cfg: cfg, deps: &Dependencies{taskMeetingBindingsReady: true, taskMeetingScheduleID: schedule.ScheduleID, workstreamStore: workstreamStore}, now: clock}
		people, active, readErr := seatRuntime.activeTaskMeetingAudience(ctx)
		if readErr != nil || !active || len(people) != 8 {
			t.Fatalf("regular seat owner did not recognize all eight authorized current participants: n=%d active=%t err=%v", len(people), active, readErr)
		}
		unavailableMember := fakeWorld
		unavailableMember.firstRosterAbsent = true
		setRuntimeTaskMeetingFakeGather(executor, unavailableMember)
		summary, err = router.ExecuteScheduledOccurrence(ctx, schedule, due)
		if !errors.As(err, &def) || !strings.HasPrefix(summary, "task meeting checkpoint pending: gather_presence_unproven participant=") || provider.reportCalls != 0 || len(boardClient.rows) != 0 {
			t.Errorf("unproven WORLD presence not identified without side effects: safeSummary=%q", summary)
		}
		setRuntimeTaskMeetingFakeGather(executor, fakeWorld)
	}
	if !bookMode {
		if _, err := executor.ExecuteScheduledOccurrence(ctx, schedule, due); !errors.Is(err, boardcommunication.ErrUnknownOutcome) {
			t.Fatalf("lost BOARD publication response must remain pending: calls=%d reports=%d answers=%d err=%v", provider.calls, provider.reportCalls, provider.answerCalls, err)
		}
		pendingTask, pendingRun, _, err := manager.FindTaskMeetingRootByOccurrence(ctx, resolved.Key.String(), resolved.meetingCoordinatorActorID(), func(context.Context) error { return nil }, executor.authorizeTaskState(resolved))
		if err != nil || pendingTask.Status != domaintask.StatusRunning || pendingRun.Status != domaintask.RunStatusRunning || provider.calls != actorCount+1 {
			t.Fatalf("pending BOARD publication closed native root or repeated models: task=%s run=%s calls=%d err=%v", pendingTask.Status, pendingRun.Status, provider.calls, err)
		}
	}
	if result, err := executor.ExecuteScheduledOccurrence(ctx, schedule, due); err != nil || result != taskMeetingSchedulerSafeSummary {
		t.Fatalf("execute native %d-actor occurrence: result=%q err=%v provider_calls=%d report_calls=%d", actorCount, result, err, provider.calls, provider.reportCalls)
	}
	meeting, found, err := workstreamStore.FindMeetingOccurrence(ownerCtx, access, resolved.Key)
	if err != nil || !found {
		t.Fatalf("read persisted meeting: found=%t err=%v", found, err)
	}
	if meeting.Status != domainmeeting.StatusCompleted || meeting.FinishEvidence == nil || meeting.FinishEvidence.TranscriptArtifactID.Validate() != nil || len(meeting.Reports) != actorCount || len(meeting.Answers) != 1 {
		t.Fatalf("meeting terminal projection status=%s reports=%d answers=%d finish=%+v", meeting.Status, len(meeting.Reports), len(meeting.Answers), meeting.FinishEvidence)
	}
	for i, report := range deliveredBeforeRetry {
		if !reflect.DeepEqual(report, meeting.Reports[i]) {
			t.Fatalf("retry changed prior delivery %d", i)
		}
	}
	var published strings.Builder
	if bookMode {
		for _, row := range bookBoard.sentMessages() {
			if row.ThreadID != "t_bookclub" || row.Title != "" || row.ChannelID != "slack_c0c6j86evsr" {
				t.Fatalf("book minutes did not reuse the exact existing BOARD thread: %+v", row)
			}
			published.WriteString(row.Body)
		}
		if bookBoard.sendCount() == 0 || bookBoard.threadReads() < 2 {
			t.Fatalf("book minutes did not send/read back the existing thread: sends=%d thread_reads=%d", bookBoard.sendCount(), bookBoard.threadReads())
		}
	} else {
		for index, row := range boardClient.rows {
			if row.receipt.ThreadID != boardClient.rows[0].receipt.ThreadID {
				t.Fatal("native completed occurrence created multiple BOARD pages")
			}
			if index == 0 {
				continue
			}
			_, content, _ := strings.Cut(row.request.Body, "\n")
			published.WriteString(content)
		}
	}
	for _, report := range meeting.Reports {
		if !strings.Contains(published.String(), report.Utterance.Body) {
			t.Fatalf("native BOARD minutes omitted actor %s's full canonical report", report.Utterance.ActorID)
		}
	}
	if topic != "" {
		if meeting.Topic != topic || !strings.Contains(published.String(), topic) {
			t.Fatalf("manual occurrence or published minutes lost topic: %q", meeting.Topic)
		}
		if bookMode {
			if meeting.CoordinatorActorID != bookFacilitatorID || !strings.Contains(published.String(), "司会の閉会") || !strings.Contains(published.String(), provider.bookClosing) {
				t.Fatalf("book thread omitted facilitator %s's closing synthesis: facilitator=%s", bookFacilitatorID, meeting.CoordinatorActorID)
			}
		} else if !strings.Contains(published.String(), domainmeeting.TopicProposer) {
			t.Fatalf("manual topic minutes lost proposer attribution: %q", meeting.Topic)
		}
	}
	if !strings.Contains(published.String(), meeting.Answers[0].Utterance.Body) {
		t.Fatal("native BOARD minutes omitted canonical concern answer")
	}
	if bookMode {
		for _, report := range meeting.Reports {
			if report.Current.State != domainmeeting.ReportFieldNone || report.Next.State != domainmeeting.ReportFieldUndecided || report.Current.TaskRef != nil || report.Next.TaskRef != nil {
				t.Fatalf("book report retained work status: %+v", report)
			}
		}
	} else {
		var selfReport *domainmeeting.Report
		for index := range meeting.Reports {
			report := &meeting.Reports[index]
			if report.Utterance.ActorID == statusActor {
				selfReport = report
				continue
			}
			if report.Current.State != domainmeeting.ReportFieldUndecided || report.Next.State != domainmeeting.ReportFieldUndecided || report.Current.TaskRef != nil || report.Next.TaskRef != nil {
				t.Fatalf("actor %s inferred no work from its partial public status view: current=%+v next=%+v", report.Utterance.ActorID, report.Current, report.Next)
			}
		}
		if selfReport == nil || selfReport.Current.State != "in_progress" || selfReport.Current.TaskRef == nil || *selfReport.Current.TaskRef != publicTask.TaskID || selfReport.Current.Text != "Working on a public task." || selfReport.Next.State != domainmeeting.ReportFieldUndecided {
			t.Fatalf("report did not use its supplied public self status: %+v", selfReport)
		}
		for _, expected := range []string{"native owner report", "Current: in_progress — Working on a public task.", "Next: undecided"} {
			if !strings.Contains(selfReport.Utterance.Body, expected) {
				t.Fatalf("canonical report body omitted structured field %q: %q", expected, selfReport.Utterance.Body)
			}
		}
		if !strings.Contains(selfReport.Utterance.Body, "Need review timeline before release.") {
			t.Fatal("canonical report omitted the fixture concern")
		}
	}
	if bookMode {
		finalReport := meeting.Reports[len(meeting.Reports)-1]
		if finalReport.Utterance.ActorID != "midori" || len(finalReport.Concerns) != 1 || finalReport.Concerns[0].Description != "Need review timeline before release." || meeting.Answers[0].Utterance.ActorID != bookFacilitatorID {
			t.Fatalf("four-person close turn did not route the final participant's concern to %s: final=%+v answer=%+v", bookFacilitatorID, finalReport, meeting.Answers[0])
		}
	}
	statusesAfterControls, err := executor.taskMeetingShareableStatuses(ctx, statusActor)
	if err != nil || len(statusesAfterControls) != 1 || statusesAfterControls[0].TaskRef != publicTask.TaskID || statusesAfterControls[0].Status != domaintask.StatusRunning {
		t.Fatalf("public status projection included meeting controls or changed after execution: %+v err=%v", statusesAfterControls, err)
	}
	if _, err := manager.CompleteRun(ctx, publicTask.TaskID, publicRun.RunID, statusActor, domaintask.StatusSucceeded, "fixture public task complete", ""); err != nil {
		t.Fatalf("close public status Task/Run after meeting: %v", err)
	}
	answerBody := meeting.Answers[0].Utterance.Body
	for _, expected := range []string{"Need review timeline before release.", "Answer type: concrete_support", "reviewed with the owner before release"} {
		if !strings.Contains(answerBody, expected) {
			t.Fatalf("canonical answer body omitted concern/answer field %q: %q", expected, answerBody)
		}
	}
	for _, report := range meeting.Reports {
		if report.Utterance.DeliveryState != domainmeeting.DeliveryDelivered || report.Utterance.DeliveryEvidence == nil || !report.Utterance.DeliveryEvidence.Delivered || len(report.Utterance.DeliveryEvidence.Audience) != actorCount || report.Utterance.SourceTaskRef == nil || report.Utterance.SourceRunRef == nil {
			t.Fatalf("report was not generated and delivered by native owners: %+v", report.Utterance)
		}
		task, run, _, err := taskStore.GetTaskMeetingInvocationState(ctx, *report.Utterance.SourceTaskRef, *report.Utterance.SourceRunRef, executor.authorizeTaskState(resolved))
		if err != nil || task.Status != domaintask.StatusSucceeded || run.Status != domaintask.RunStatusSucceeded || task.TaskMeetingResult == nil {
			t.Fatalf("native report Task/Run is not succeeded with exact output: task=%s run=%s err=%v", task.Status, run.Status, err)
		}
	}
	rootTask, rootRun, rootProof, err := manager.FindTaskMeetingRootByOccurrence(ctx, resolved.Key.String(), resolved.meetingCoordinatorActorID(), func(context.Context) error { return nil }, executor.authorizeTaskState(resolved))
	if err != nil || rootTask.Status != domaintask.StatusSucceeded || rootRun.Status != domaintask.RunStatusSucceeded {
		t.Fatalf("read completed native root: task=%s run=%s err=%v", rootTask.Status, rootRun.Status, err)
	}
	for _, actorID := range audience {
		contextTask, contextRun, shared, err := manager.FindTaskMeetingRecipientContextByActor(ctx, rootProof, actorID, executor.authorizeTaskState(resolved), executor.authorizeTaskState(resolved), func(context.Context) error { return nil })
		if err != nil || contextTask.Status != domaintask.StatusSucceeded || contextRun.Status != domaintask.RunStatusSucceeded || len(shared.TaskMeetingConsumedMessages) != actorCount+1 {
			t.Fatalf("actor %s context did not persist all real message consumptions: status=%s/%s consumed=%d err=%v", actorID, contextTask.Status, contextRun.Status, len(shared.TaskMeetingConsumedMessages), err)
		}
	}
	wantCalls := actorCount + 1
	if recoverKuro {
		wantCalls++
	}
	if provider.calls != wantCalls {
		t.Fatalf("LLM effect calls=%d want %d", provider.calls, wantCalls)
	}
	assertRuntimeTaskMeetingActionTransportLineage(t, ctx, taskStore, executor.authorizeTaskState(resolved), actionOwner.manager, transportManager, rootTask, meeting, provider.lineage)
	active := -1
	err = taskStore.ReadTransaction(ctx, func(store domaintask.Store) error {
		counter, ok := store.(domaintask.TaskMeetingActiveGenerationCounter)
		if !ok {
			return errors.New("Task store lacks typed active generation counter")
		}
		var err error
		active, err = counter.CountTaskMeetingActiveGenerations(ctx)
		return err
	})
	if err != nil || active != 0 {
		t.Fatalf("terminal meeting left active generation capacity=%d err=%v", active, err)
	}

	// Reopen each durable meeting owner and replay the same occurrence. The
	// historical receipt must be read before any new actor/provider effect.
	if err := taskStore.Close(); err != nil {
		t.Fatalf("close Task owner before replay: %v", err)
	}
	taskStore = nil
	if err := eventStore.Close(); err != nil {
		t.Fatalf("close EventStore owner before replay: %v", err)
	}
	eventStore = nil
	if err := workstreamStore.Close(); err != nil {
		t.Fatalf("close Workstream owner before replay: %v", err)
	}
	workstreamStore = nil
	taskStore, err = taskpersistence.NewJSONLStoreWithOptions(taskPath, taskpersistence.OpenOptions{Index: true, TaskMeetingClock: clock})
	if err != nil {
		t.Fatalf("reopen Task owner for historical replay: %v", err)
	}
	if err := bindRuntimeOwnerPersistenceQueue(taskStore, queue); err != nil {
		t.Fatalf("rebind Task owner to shared persistence queue: %v", err)
	}
	eventStore, err = eventstore.NewSQLiteStoreWithWriteQueueAndTaskMeetingClock(eventPath, writeQueue, clock)
	if err != nil {
		t.Fatalf("reopen EventStore owner for historical replay: %v", err)
	}
	workstreamStore, err = workstreampersistence.NewSQLiteStoreWithTaskMeetingClock(workstreamPath, clock)
	if err != nil {
		t.Fatalf("reopen Workstream owner for historical replay: %v", err)
	}
	manager = taskmanager.New(taskStore, taskmanager.DefaultParallelLimits(), taskmanager.WithClock(clock))
	if err := bindRuntimeOwnerPersistenceQueue(manager, queue); err != nil {
		t.Fatalf("rebind TaskManager to shared persistence queue: %v", err)
	}
	deps.taskStore, deps.taskManager, deps.canonicalEventStore, deps.workstreamStore = taskStore, manager, eventStore, workstreamStore
	wrappedProvider, err = llmmiddleware.WithActionExecutionOwners(provider, actionOwner.manager, manager, transportManager, actionActorID)
	if err != nil {
		t.Fatalf("rewrap provider with reopened native owners: %v", err)
	}
	actors = agentRuntime{
		Mio:   domainagent.NewMioAgent(wrappedProvider, nil, nil, nil, nil, nil).WithSystemPrompt("fixture mio"),
		Shiro: domainagent.NewShiroAgent(wrappedProvider, nil, nil, "fixture shiro", nil),
		Heavy: domainagent.NewHeavyAgent(wrappedProvider, "fixture kuro"),
		Wild:  domainagent.NewWildAgent(wrappedProvider, "fixture midori"),
	}
	coders = []*coderAdapter{
		{domainCoder: domainagent.NewCoderAgent(wrappedProvider, nil, nil, "aka")},
		{domainCoder: domainagent.NewCoderAgent(wrappedProvider, nil, nil, "ao")},
		{domainCoder: domainagent.NewCoderAgent(wrappedProvider, nil, nil, "kin")},
		{domainCoder: domainagent.NewCoderAgent(wrappedProvider, nil, nil, "gin")},
	}
	executorValue = newRuntimeTaskMeetingOccurrenceExecutorWithClock(cfg, deps, actors, clock, coders...)
	executor, ok = executorValue.(*runtimeTaskMeetingOccurrenceExecutor)
	if !ok || executor == nil {
		t.Fatalf("executor did not recover native owners after restart: %T", executorValue)
	}
	executor.worldSnapshotReader = runtimeTaskMeetingFakeWorld{declaration: resolved.Declaration, seats: bookOccurrence.WorldSeatAssignments}
	setRuntimeTaskMeetingFakeGather(executor, runtimeTaskMeetingFakeWorld{declaration: resolved.Declaration, seats: bookOccurrence.WorldSeatAssignments})
	executor.minutesPublisher = runtimeTaskMeetingBoardPublisher{client: boardClient}
	bookBoardSendsBeforeReplay := 0
	if bookMode {
		bookBoardSendsBeforeReplay = bookBoard.sendCount()
	}
	if result, err := executor.ExecuteScheduledOccurrence(ctx, schedule, due); err != nil || result != taskMeetingSchedulerSafeSummary {
		t.Fatalf("replay completed occurrence after owner restart: result=%q err=%v", result, err)
	}
	if provider.calls != wantCalls || len(provider.lineage) != actorCount+1 {
		t.Fatalf("completed receipt replay repeated provider work: calls=%d lineage=%d", provider.calls, len(provider.lineage))
	}
	if bookMode && bookBoard.sendCount() != bookBoardSendsBeforeReplay {
		t.Fatalf("completed book occurrence replay added BOARD messages: before=%d after=%d", bookBoardSendsBeforeReplay, bookBoard.sendCount())
	}
	replayCtx, err := executor.withOwnerScope(ctx, resolved.meetingCoordinatorActorID(), resolved.Key.String()+"|restart-replay-verify")
	if err != nil {
		t.Fatalf("bind restarted owner verification scope: %v", err)
	}
	replayAccess, err := (runtimeTaskMeetingAuthority{snapshot: resolved}).AuthorizeOccurrence(replayCtx, resolved.Key, resolved.Config)
	if err != nil {
		t.Fatalf("authorize restarted occurrence read: %v", err)
	}
	replayedMeeting, replayFound, err := workstreamStore.FindMeetingOccurrence(replayCtx, replayAccess, resolved.Key)
	if err != nil || !replayFound || replayedMeeting.Status != domainmeeting.StatusCompleted || replayedMeeting.FinishEvidence == nil || replayedMeeting.FinishEvidence.TranscriptArtifactID != meeting.FinishEvidence.TranscriptArtifactID || !replayedMeeting.FinishEvidence.PersistedAt.Equal(meeting.FinishEvidence.PersistedAt) || len(replayedMeeting.Reports) != len(meeting.Reports) || len(replayedMeeting.Answers) != len(meeting.Answers) {
		t.Fatalf("completed occurrence historical receipt changed after restart: found=%t status=%s finish=%+v err=%v", replayFound, replayedMeeting.Status, replayedMeeting.FinishEvidence, err)
	}
	for i := range meeting.Reports {
		before, after := meeting.Reports[i].Utterance, replayedMeeting.Reports[i].Utterance
		if before.MessageID != after.MessageID || before.Body != after.Body || before.SourceTaskRef == nil || after.SourceTaskRef == nil || *before.SourceTaskRef != *after.SourceTaskRef || before.SourceRunRef == nil || after.SourceRunRef == nil || *before.SourceRunRef != *after.SourceRunRef {
			t.Fatalf("report %d historical identity/body changed after restart", i)
		}
	}
	for i := range meeting.Answers {
		before, after := meeting.Answers[i].Utterance, replayedMeeting.Answers[i].Utterance
		if before.MessageID != after.MessageID || before.Body != after.Body || before.SourceTaskRef == nil || after.SourceTaskRef == nil || *before.SourceTaskRef != *after.SourceTaskRef || before.SourceRunRef == nil || after.SourceRunRef == nil || *before.SourceRunRef != *after.SourceRunRef {
			t.Fatalf("answer %d historical identity/body changed after restart", i)
		}
	}
	replayedRoot, replayedRootRun, _, err := manager.FindTaskMeetingRootByOccurrence(ctx, resolved.Key.String(), resolved.meetingCoordinatorActorID(), func(context.Context) error { return nil }, executor.authorizeTaskState(resolved))
	if err != nil || replayedRoot.TaskID != rootTask.TaskID || replayedRootRun.RunID != rootRun.RunID || replayedRoot.Status != domaintask.StatusSucceeded || replayedRootRun.Status != domaintask.RunStatusSucceeded {
		t.Fatalf("root native identity/status changed after restart: task=%+v run=%+v err=%v", replayedRoot, replayedRootRun, err)
	}

	if topic != "" {
		view, err := runtimeLivingMeetingProject(ctx, executor, now)
		wantProposer := domainmeeting.TopicProposer
		if bookMode {
			wantProposer = bookFacilitatorID
		}
		if err != nil || view.LatestOccurrence == nil || view.LatestOccurrence.Topic != topic || view.LatestOccurrence.Proposer != wantProposer || view.LatestOccurrence.FacilitatorID != resolved.meetingCoordinatorActorID() || bookMode && len(view.LatestOccurrence.ParticipantIDs) != 4 {
			t.Fatalf("reopened meeting view lost topic, proposer, or facilitator: latest=%+v err=%v", view.LatestOccurrence, err)
		}
		if bookMode && view.LatestOccurrence.BookTitle != topic {
			t.Fatalf("reopened book meeting view book_title=%q want %q", view.LatestOccurrence.BookTitle, topic)
		}
		if bookMode && (len(view.LatestOccurrence.WorldSeatAssignments) != 4 || view.LatestOccurrence.LivingSeatedAcknowledged == nil || !*view.LatestOccurrence.LivingSeatedAcknowledged) {
			t.Fatalf("reopened book meeting view did not expose canonical seat assignments and persisted acknowledgement: %+v", view.LatestOccurrence)
		}
		if !bookMode && view.LatestOccurrence.BookTitle != "" {
			t.Fatalf("ordinary meeting exposed book_title=%q", view.LatestOccurrence.BookTitle)
		}
		if !bookMode && (len(view.LatestOccurrence.WorldSeatAssignments) != 0 || view.LatestOccurrence.LivingSeatedAcknowledged != nil) {
			t.Fatalf("ordinary meeting exposed book-club seating state: %+v", view.LatestOccurrence)
		}
		return
	}
	// A scheduler delivery after the bounded meeting window still produces a
	// real missed occurrence and canonical partial/minutes artifact before
	// closing its root and eight recipient-context Tasks.
	missedDueAt := due.ScheduledAt.AddDate(0, 0, 1)
	missedSchedule := schedule
	missedSchedule.NextRunAt = missedDueAt
	missedOccurrenceKey, err := domainscheduler.OccurrenceKey(missedSchedule, missedDueAt, domainmeeting.TimezoneJST)
	if err != nil {
		t.Fatalf("derive second occurrence identity: %v", err)
	}
	missedOccurrence := domainscheduler.ScheduledOccurrence{OccurrenceKey: missedOccurrenceKey, ScheduledAt: missedDueAt, Timing: *missedSchedule.Timing}
	missedResolved, err := resolveRuntimeTaskMeetingOccurrence(ctx, cfg, deps, missedSchedule, missedOccurrence, actors, coders...)
	if err != nil {
		t.Fatalf("pin missed occurrence: %v", err)
	}
	// The exact pin already froze the WORLD credential reference. A missing
	// credential cannot block deadline/minutes settlement for this occurrence.
	t.Setenv("WORLD_READ_TOKEN", "")
	executor.worldSnapshotReader = nil
	now = missedDueAt.Add(time.Hour + time.Second)
	if result, err := (schedulerTargetRouter{taskMeeting: executor}).ExecuteScheduledOccurrence(ctx, missedSchedule, missedOccurrence); err == nil || err.Error() != "task meeting closed: missed" || result != "" {
		t.Fatalf("execute missed occurrence through minutes/control closure: result=%q err=%v", result, err)
	}
	missedOwnerCtx, err := executor.withOwnerScope(ctx, missedResolved.Declaration.CoordinatorActorID, missedResolved.Key.String()+"|verify")
	if err != nil {
		t.Fatalf("bind missed occurrence verification scope: %v", err)
	}
	missedAccess, err := (runtimeTaskMeetingAuthority{snapshot: missedResolved}).AuthorizeOccurrence(missedOwnerCtx, missedResolved.Key, missedResolved.Config)
	if err != nil {
		t.Fatalf("authorize missed occurrence read: %v", err)
	}
	missedMeeting, found, err := workstreamStore.FindMeetingOccurrence(missedOwnerCtx, missedAccess, missedResolved.Key)
	if err != nil || !found || missedMeeting.Status != domainmeeting.StatusMissed || missedMeeting.PartialEvidence == nil || missedMeeting.PartialEvidence.ReasonCode != "missed" || missedMeeting.PartialMinutes == nil || missedMeeting.PartialMinutes.Reference.ArtifactID.Validate() != nil {
		t.Fatalf("missed occurrence lacks canonical partial minutes proof: found=%t status=%s partial=%+v minutes=%+v err=%v", found, missedMeeting.Status, missedMeeting.PartialEvidence, missedMeeting.PartialMinutes, err)
	}
	missedRoot, missedRootRun, missedRootProof, err := manager.FindTaskMeetingRootByOccurrence(ctx, missedResolved.Key.String(), missedResolved.Declaration.CoordinatorActorID, func(context.Context) error { return nil }, executor.authorizeTaskState(missedResolved))
	if err != nil || missedRoot.Status != domaintask.StatusFailed || missedRootRun.Status != domaintask.RunStatusFailed {
		t.Fatalf("missed occurrence root was not closed as failed: task=%s run=%s err=%v", missedRoot.Status, missedRootRun.Status, err)
	}
	for _, actorID := range missedResolved.Declaration.Audience {
		contextTask, contextRun, _, contextErr := manager.FindTaskMeetingRecipientContextByActor(ctx, missedRootProof, actorID, executor.authorizeTaskState(missedResolved), executor.authorizeTaskState(missedResolved), func(context.Context) error { return nil })
		if contextErr != nil || contextTask.Status != domaintask.StatusFailed || contextRun.Status != domaintask.RunStatusFailed {
			t.Fatalf("missed occurrence context %s was not closed as failed: task=%s run=%s err=%v", actorID, contextTask.Status, contextRun.Status, contextErr)
		}
	}
	if provider.calls != domaintask.TaskMeetingAudienceSize+1 {
		t.Fatalf("missed occurrence unexpectedly repeated LLM work: calls=%d", provider.calls)
	}
	t.Setenv("WORLD_READ_TOKEN", "fixture-world-read-credential")

	unknownDueAt := due.ScheduledAt.AddDate(0, 0, 2)
	unknownSchedule := schedule
	unknownSchedule.NextRunAt = unknownDueAt
	unknownOccurrenceKey, err := domainscheduler.OccurrenceKey(unknownSchedule, unknownDueAt, domainmeeting.TimezoneJST)
	if err != nil {
		t.Fatalf("derive unknown occurrence identity: %v", err)
	}
	unknownOccurrence := domainscheduler.ScheduledOccurrence{OccurrenceKey: unknownOccurrenceKey, ScheduledAt: unknownDueAt, Timing: *unknownSchedule.Timing}
	unknownResolved, err := resolveRuntimeTaskMeetingOccurrence(ctx, cfg, deps, unknownSchedule, unknownOccurrence, actors, coders...)
	if err != nil {
		t.Fatalf("pin unknown occurrence: %v", err)
	}
	unknownWorld := runtimeTaskMeetingFakeWorld{declaration: unknownResolved.Declaration,
		seats: domainmeeting.WorldSeatAssignmentsForOccurrence(unknownResolved.Key, unknownResolved.Declaration.Audience)}
	executor.worldSnapshotReader = unknownWorld
	setRuntimeTaskMeetingFakeGather(executor, unknownWorld)
	now = unknownDueAt.Add(2 * time.Minute)
	provider.failNext = true
	if _, err := executor.ExecuteScheduledOccurrence(ctx, unknownSchedule, unknownOccurrence); !errors.Is(err, domaintask.ErrTaskMeetingExecutionUnknown) {
		t.Fatalf("ended external report error did not produce a durable unknown receipt: %v", err)
	}
	callsWithUnknown := provider.calls
	now = unknownDueAt.Add(time.Hour + time.Second)
	if result, err := (schedulerTargetRouter{taskMeeting: executor}).ExecuteScheduledOccurrence(ctx, unknownSchedule, unknownOccurrence); err == nil || err.Error() != "task meeting closed: partial" || result != "" {
		t.Fatalf("reconcile unknown occurrence through partial minutes/control closure: result=%q err=%v", result, err)
	}
	unknownOwnerCtx, err := executor.withOwnerScope(ctx, unknownResolved.Declaration.CoordinatorActorID, unknownResolved.Key.String()+"|verify")
	if err != nil {
		t.Fatalf("bind unknown occurrence verification scope: %v", err)
	}
	unknownAccess, err := (runtimeTaskMeetingAuthority{snapshot: unknownResolved}).AuthorizeOccurrence(unknownOwnerCtx, unknownResolved.Key, unknownResolved.Config)
	if err != nil {
		t.Fatalf("authorize unknown occurrence read: %v", err)
	}
	unknownMeeting, found, err := workstreamStore.FindMeetingOccurrence(unknownOwnerCtx, unknownAccess, unknownResolved.Key)
	if err != nil || !found || unknownMeeting.Status != domainmeeting.StatusPartial || unknownMeeting.PartialEvidence == nil || unknownMeeting.PartialEvidence.InterruptedTurn == nil || unknownMeeting.PartialMinutes == nil {
		t.Fatalf("unknown occurrence did not retain its interrupted turn and real minutes: found=%t status=%s partial=%+v minutes=%+v err=%v", found, unknownMeeting.Status, unknownMeeting.PartialEvidence, unknownMeeting.PartialMinutes, err)
	}
	interrupted := unknownMeeting.PartialEvidence.InterruptedTurn
	unknownOperationAuth := func(authCtx context.Context) error {
		if err := authCtx.Err(); err != nil {
			return err
		}
		if deps.taskCenterUserID != unknownResolved.Declaration.OwnerUserID {
			return eventstore.ErrTaskMeetingForbidden
		}
		return nil
	}
	unknownTask, unknownRun, err := manager.FindTaskMeetingGenerationInvocation(ctx, unknownResolved.Key.String(), domaintask.TaskMeetingPurposeReport, interrupted.ActorID, modulecore.RequestID(interrupted.GenerationRequestID), unknownOperationAuth, executor.authorizeTaskState(unknownResolved), executor.authorizeTaskState(unknownResolved))
	if err != nil || unknownTask.Status != domaintask.StatusFailed || unknownRun.Status != domaintask.RunStatusFailed {
		t.Fatalf("unknown child Task/Run was not preserved as terminal failed: task=%s run=%s err=%v", unknownTask.Status, unknownRun.Status, err)
	}
	if provider.calls != callsWithUnknown || len(provider.lineage) != callsWithUnknown {
		t.Fatalf("unknown receipt reconciliation repeated provider effect: calls=%d lineage=%d before=%d", provider.calls, len(provider.lineage), callsWithUnknown)
	}
	unknownCall := provider.lineage[len(provider.lineage)-1]
	if unknownTask.TaskMeetingInvocation == nil || unknownTask.TaskMeetingInvocation.ActorID != interrupted.ActorID || unknownTask.Assignee != interrupted.ActorID || unknownTask.TaskMeetingInvocation.GenerationRequestID == unknownCall.RequestID {
		t.Fatalf("unknown provider did not stay bound to its actual actor/generation identity: task=%+v call=%+v", unknownTask.TaskMeetingInvocation, unknownCall)
	}
	unknownReceipt, err := manager.GetTaskMeetingGenerationUnknown(ctx, unknownTask.TaskID, unknownRun.RunID, executor.authorizeTaskState(unknownResolved))
	if err != nil || unknownReceipt.TaskID != unknownTask.TaskID || unknownReceipt.RunID != unknownRun.RunID || unknownReceipt.GenerationRequestID != modulecore.RequestID(interrupted.GenerationRequestID) {
		t.Fatalf("exact unknown receipt not retained on interrupted turn: receipt=%+v err=%v", unknownReceipt, err)
	}
	unknownRoot, unknownRootRun, unknownRootProof, err := manager.FindTaskMeetingRootByOccurrence(ctx, unknownResolved.Key.String(), unknownResolved.Declaration.CoordinatorActorID, func(context.Context) error { return nil }, executor.authorizeTaskState(unknownResolved))
	if err != nil || unknownRoot.Status != domaintask.StatusFailed || unknownRootRun.Status != domaintask.RunStatusFailed {
		t.Fatalf("unknown occurrence root was not closed as failed: task=%s run=%s err=%v", unknownRoot.Status, unknownRootRun.Status, err)
	}
	for _, actorID := range unknownResolved.Declaration.Audience {
		contextTask, contextRun, _, contextErr := manager.FindTaskMeetingRecipientContextByActor(ctx, unknownRootProof, actorID, executor.authorizeTaskState(unknownResolved), executor.authorizeTaskState(unknownResolved), func(context.Context) error { return nil })
		if contextErr != nil || contextTask.Status != domaintask.StatusFailed || contextRun.Status != domaintask.RunStatusFailed {
			t.Fatalf("unknown occurrence context %s was not closed as failed: task=%s run=%s err=%v", actorID, contextTask.Status, contextRun.Status, contextErr)
		}
	}
	unknownAction, err := actionOwner.manager.GetAction(ctx, unknownCall.ActionID)
	if err != nil || unknownAction.TaskID != unknownTask.TaskID || unknownAction.RunID != unknownRun.RunID || unknownAction.Status != domainaction.StatusFailed {
		t.Fatalf("unknown provider action did not retain exact failed generation lineage: action=%+v err=%v", unknownAction, err)
	}
	unknownAttempts, err := actionOwner.manager.ListAttempts(ctx, domainaction.AttemptFilter{ActionID: unknownCall.ActionID})
	if err != nil || len(unknownAttempts) != 1 || unknownAttempts[0].AttemptID != unknownCall.AttemptID || unknownAttempts[0].Status != domainaction.AttemptStatusFailed {
		t.Fatalf("unknown provider Action/Attempt mismatch: call=%+v attempts=%+v err=%v", unknownCall, unknownAttempts, err)
	}
	unknownTransport, err := transportManager.ListRequests(ctx, domaintransport.RequestFilter{ActionID: unknownCall.ActionID, AttemptID: unknownCall.AttemptID})
	if err != nil || len(unknownTransport) != 1 || unknownTransport[0].RequestID != unknownCall.RequestID || unknownTransport[0].TaskID != unknownTask.TaskID || unknownTransport[0].RunID != unknownRun.RunID || unknownTransport[0].Status != domaintransport.RequestStatusFailed {
		t.Fatalf("unknown provider Transport receipt mismatch: call=%+v requests=%+v err=%v", unknownCall, unknownTransport, err)
	}
	unknownResponses, err := transportManager.ListResponses(ctx, domaintransport.ResponseFilter{RequestID: unknownCall.RequestID})
	if err != nil || len(unknownResponses) != 0 {
		t.Fatalf("unknown provider outcome unexpectedly has a response receipt: %+v err=%v", unknownResponses, err)
	}
	queueStatus := queue.Status()
	if queueStatus.Failure != nil || queueStatus.Pending != 0 || queueStatus.Reserved != 0 || queueStatus.InFlight {
		t.Fatalf("shared runtime persistence queue did not drain cleanly: %+v", queueStatus)
	}
}

func assertRuntimeTaskMeetingActionTransportLineage(
	t *testing.T,
	ctx context.Context,
	taskReader domaintask.TaskMeetingInvocationReader,
	authorize domaintask.TaskMeetingReadAuthorizationCheck,
	actions *actionmanager.Manager,
	transports *transportmanager.Manager,
	root domaintask.Task,
	meeting domainmeeting.Meeting,
	calls []runtimeTaskMeetingProviderLineage,
) {
	t.Helper()
	expected := map[string]string{}
	for _, report := range meeting.Reports {
		if report.Utterance.SourceTaskRef == nil || report.Utterance.SourceRunRef == nil {
			t.Fatal("report is missing its native generation identity")
		}
		expected[string(*report.Utterance.SourceTaskRef)+"/"+string(*report.Utterance.SourceRunRef)] = report.Utterance.ActorID
	}
	for _, answer := range meeting.Answers {
		if answer.Utterance.SourceTaskRef == nil || answer.Utterance.SourceRunRef == nil {
			t.Fatal("answer is missing its native generation identity")
		}
		expected[string(*answer.Utterance.SourceTaskRef)+"/"+string(*answer.Utterance.SourceRunRef)] = answer.Utterance.ActorID
	}
	if len(calls) != len(expected) || len(calls) != len(meeting.Reports)+len(meeting.Answers) {
		t.Fatalf("provider lineage calls=%d unique native generation runs=%d", len(calls), len(expected))
	}
	for _, call := range calls {
		key := string(call.TaskID) + "/" + string(call.RunID)
		actorID, ok := expected[key]
		if !ok || call.TaskID.Validate() != nil || call.RunID.Validate() != nil || call.ActionID.Validate() != nil || call.AttemptID.Validate() != nil || call.RequestID.Validate() != nil {
			t.Fatalf("provider invocation was not bound to a real generation/Action/Transport tuple: %+v", call)
		}
		if call.TaskID == root.TaskID {
			t.Fatalf("provider call used non-LLM root control Task: %+v", call)
		}
		task, run, _, err := taskReader.GetTaskMeetingInvocationState(ctx, call.TaskID, call.RunID, authorize)
		if err != nil || task.TaskID != call.TaskID || run.RunID != call.RunID || task.TaskMeetingInvocation == nil || task.TaskMeetingInvocation.ActorID != actorID || task.Assignee != actorID || task.TaskMeetingInvocation.GenerationRequestID == call.RequestID || task.Status != domaintask.StatusSucceeded || run.Status != domaintask.RunStatusSucceeded {
			t.Fatalf("provider invocation did not use its actual succeeded TaskMeeting generation Task/Run: call=%+v task=%+v run=%+v err=%v", call, task, run, err)
		}
		action, err := actions.GetAction(ctx, call.ActionID)
		if err != nil || action.TaskID != call.TaskID || action.RunID != call.RunID || action.Kind != domainaction.KindLLM || action.Status != domainaction.StatusSucceeded {
			t.Fatalf("Action lineage mismatch call=%+v action=%+v err=%v", call, action, err)
		}
		attempts, err := actions.ListAttempts(ctx, domainaction.AttemptFilter{ActionID: call.ActionID})
		if err != nil || len(attempts) != 1 || attempts[0].AttemptID != call.AttemptID || attempts[0].Status != domainaction.AttemptStatusSucceeded {
			t.Fatalf("Action attempt mismatch call=%+v attempts=%+v err=%v", call, attempts, err)
		}
		requests, err := transports.ListRequests(ctx, domaintransport.RequestFilter{ActionID: call.ActionID, AttemptID: call.AttemptID})
		if err != nil || len(requests) != 1 || requests[0].RequestID != call.RequestID || requests[0].TaskID != call.TaskID || requests[0].RunID != call.RunID || requests[0].ActionID != call.ActionID || requests[0].AttemptID != call.AttemptID || requests[0].Status != domaintransport.RequestStatusResponded {
			t.Fatalf("Transport request lineage mismatch call=%+v requests=%+v err=%v", call, requests, err)
		}
		responses, err := transports.ListResponses(ctx, domaintransport.ResponseFilter{RequestID: call.RequestID})
		if err != nil || len(responses) != 1 || responses[0].TaskID != call.TaskID || responses[0].RunID != call.RunID || responses[0].ActionID != call.ActionID || responses[0].AttemptID != call.AttemptID {
			t.Fatalf("Transport response lineage mismatch call=%+v responses=%+v err=%v", call, responses, err)
		}
	}
}

type runtimeTaskMeetingFakeProvider struct {
	failBookKuro   bool
	failedBookRun  modulecore.RunID
	expectedTopic  string
	concernActor   string
	bookClosing    string
	calls          int
	reportCalls    int
	answerCalls    int
	failNext       bool
	statusActor    string
	statusTaskRef  modulecore.TaskID
	foreignTaskRef modulecore.TaskID
	privateTaskRef modulecore.TaskID
	lineage        []runtimeTaskMeetingProviderLineage
	firstGenerate  chan time.Time
}

type runtimeTaskMeetingProviderLineage struct {
	TaskID    modulecore.TaskID
	RunID     modulecore.RunID
	ActionID  modulecore.ActionID
	AttemptID modulecore.AttemptID
	RequestID modulecore.RequestID
}

func (p *runtimeTaskMeetingFakeProvider) Name() string { return "taskmeeting-runtime-fixture" }
func (p *runtimeTaskMeetingFakeProvider) Generate(ctx context.Context, request llm.GenerateRequest) (llm.GenerateResponse, error) {
	if p.firstGenerate != nil {
		select {
		case p.firstGenerate <- time.Now():
		default:
		}
	}
	if p.expectedTopic != "" {
		var input struct {
			Topic string `json:"topic"`
		}
		if len(request.Messages) != 1 || json.Unmarshal([]byte(request.Messages[0].Content), &input) != nil || input.Topic != p.expectedTopic {
			return llm.GenerateResponse{}, errors.New("manual meeting prompt lost its frozen topic")
		}
	}
	if request.RequestAdmission == nil {
		return llm.GenerateResponse{}, errors.New("native LLM admission is absent")
	}
	if err := request.RequestAdmission.Admit(); err != nil {
		return llm.GenerateResponse{}, err
	}
	identity, err := execution.IdentityFromContext(ctx)
	if err != nil {
		return llm.GenerateResponse{}, err
	}
	actionID, attemptID, bound := execution.BoundActionAttemptFromContext(ctx)
	if !bound || actionID.Validate() != nil || attemptID.Validate() != nil {
		return llm.GenerateResponse{}, errors.New("native Action/Attempt lineage is absent")
	}
	receiptOwner, ok := domaintransport.ReceiptOwnerFromContext(ctx)
	if !ok {
		return llm.GenerateResponse{}, errors.New("native Transport receipt owner is absent")
	}
	transportRequest, err := receiptOwner.BeginRequest(ctx, "task_meeting.generate")
	if err != nil {
		return llm.GenerateResponse{}, err
	}
	lineage := runtimeTaskMeetingProviderLineage{TaskID: identity.TaskID, RunID: identity.RunID, ActionID: actionID, AttemptID: attemptID, RequestID: transportRequest.RequestID}
	p.calls++
	if p.failNext {
		p.failNext = false
		p.lineage = append(p.lineage, lineage)
		callErr := errors.New("fixture provider returned an uncertain outcome")
		if err := receiptOwner.FailWithoutResponse(ctx, transportRequest.RequestID, "fixture provider call failed"); err != nil {
			return llm.GenerateResponse{}, errors.Join(callErr, err)
		}
		return llm.GenerateResponse{}, callErr
	}
	if _, err := receiptOwner.CompleteResponse(ctx, transportRequest.RequestID, "fixture-llm-response"); err != nil {
		return llm.GenerateResponse{}, err
	}
	if p.bookClosing != "" {
		var prompt struct {
			Purpose  domaintask.TaskMeetingPurpose            `json:"purpose"`
			ActorID  string                                   `json:"actor_id"`
			Statuses []domainagent.TaskMeetingShareableStatus `json:"shareable_statuses"`
		}
		if err := json.Unmarshal([]byte(request.Messages[0].Content), &prompt); err != nil {
			return llm.GenerateResponse{}, err
		}
		if prompt.Purpose == domaintask.TaskMeetingPurposeReport {
			if len(prompt.Statuses) != 0 {
				return llm.GenerateResponse{}, errors.New("book prompt disclosed a work status")
			}
			if prompt.ActorID == "kuro" && p.failBookKuro {
				p.failBookKuro = false
				p.failedBookRun = identity.RunID
				return llm.GenerateResponse{Content: `{"body":"","concerns":[]}`}, nil
			}
			p.lineage = append(p.lineage, lineage)
			p.reportCalls++
			if prompt.ActorID == p.concernActor {
				return llm.GenerateResponse{Content: `{"body":"native owner report","concerns":[{"description":"Need review timeline before release."}]}`}, nil
			}
			return llm.GenerateResponse{Content: `{"body":"native owner report","concerns":[]}`}, nil
		}
	}
	p.lineage = append(p.lineage, lineage)
	if strings.Contains(request.SystemPrompt, "Report schema:") {
		p.reportCalls++
		if len(request.Messages) == 0 {
			return llm.GenerateResponse{}, errors.New("meeting report prompt has no frozen input")
		}
		var prompt struct {
			ActorID           string                                   `json:"actor_id"`
			ShareableStatuses []domainagent.TaskMeetingShareableStatus `json:"shareable_statuses"`
		}
		if err := json.Unmarshal([]byte(request.Messages[0].Content), &prompt); err != nil {
			return llm.GenerateResponse{}, errors.New("meeting report prompt is not valid frozen JSON")
		}
		if !strings.Contains(request.SystemPrompt, "partial view of public tasks") || !strings.Contains(request.SystemPrompt, "Never infer that no work exists") {
			return llm.GenerateResponse{}, errors.New("meeting report prompt does not explain the partial public status view")
		}
		if prompt.ActorID == p.statusActor {
			if len(prompt.ShareableStatuses) != 1 || prompt.ShareableStatuses[0].ActorID != p.statusActor || prompt.ShareableStatuses[0].TaskRef != p.statusTaskRef || prompt.ShareableStatuses[0].Status != domaintask.StatusRunning {
				return llm.GenerateResponse{}, errors.New("self report prompt omitted or widened the public status projection")
			}
		} else if len(prompt.ShareableStatuses) != 0 {
			return llm.GenerateResponse{}, errors.New("report prompt included another actor's task status")
		}
		for _, forbidden := range []modulecore.TaskID{p.foreignTaskRef, p.privateTaskRef} {
			for _, status := range prompt.ShareableStatuses {
				if status.TaskRef == forbidden {
					return llm.GenerateResponse{}, errors.New("report prompt included a foreign or private task reference")
				}
			}
		}
		for _, forbidden := range []string{"fixture-public-task-title-must-not-leak", "fixture-foreign-task-title-must-not-leak", "fixture-private-task-title-must-not-leak"} {
			if strings.Contains(request.Messages[0].Content, forbidden) {
				return llm.GenerateResponse{}, errors.New("report prompt included a task title")
			}
		}
		if prompt.ActorID == p.concernActor {
			return llm.GenerateResponse{Content: `{"body":"native owner report","current":{"state":"undecided"},"next":{"state":"undecided"},"concern_declaration":"listed","concerns":[{"description":"Need review timeline before release."}]}`}, nil
		}
		if prompt.ActorID == p.statusActor {
			concerns := `"concern_declaration":"listed","concerns":[{"description":"Need review timeline before release."}]`
			if p.concernActor != "" {
				concerns = `"concern_declaration":"none","concerns":[]`
			}
			return llm.GenerateResponse{Content: `{"body":"native owner report","current":{"state":"in_progress","text":"Working on a public task.","task_ref":"` + string(p.statusTaskRef) + `"},"next":{"state":"undecided"},` + concerns + `}`}, nil
		}
		if prompt.ActorID == "shiro" && p.concernActor == "" {
			return llm.GenerateResponse{Content: `{"body":"native owner report","current":{"state":"undecided"},"next":{"state":"undecided"},"concern_declaration":"not_disclosed","concerns":[]}`}, nil
		}
		return llm.GenerateResponse{Content: `{"body":"native owner report","current":{"state":"undecided"},"next":{"state":"undecided"},"concern_declaration":"none","concerns":[]}`}, nil
	}
	p.answerCalls++
	answer := "The timeline should be reviewed with the owner before release."
	if p.bookClosing != "" {
		answer = p.bookClosing
	}
	return llm.GenerateResponse{Content: `{"body":"` + answer + `","kind":"concrete_support"}`}, nil
}

type runtimeTaskMeetingFakeWorld struct {
	snapshotError     error
	firstRosterAbsent bool
	declaration       domainmeeting.TaskMeetingDeclaration
	seats             []domainmeeting.WorldSeatAssignment
}

type runtimeTaskMeetingFakeGatherClient struct{ world runtimeTaskMeetingFakeWorld }

func (c runtimeTaskMeetingFakeGatherClient) ReadScope() worldread.ReadScope {
	return c.world.ReadScope()
}
func (c runtimeTaskMeetingFakeGatherClient) Snapshot(ctx context.Context) (worldread.Snapshot, error) {
	return c.world.Snapshot(ctx)
}
func (runtimeTaskMeetingFakeGatherClient) Events(context.Context, uint64) (worldread.EventBatch, error) {
	return worldread.EventBatch{}, nil
}
func (runtimeTaskMeetingFakeGatherClient) LookupCommand(context.Context, string, string, worldread.HomeActionPayload) (worldread.CommandResult, error) {
	return worldread.CommandResult{}, errors.New("unexpected receipt lookup for gathered actors")
}
func (runtimeTaskMeetingFakeGatherClient) Command(context.Context, string, string, worldread.HomeActionPayload) (worldread.CommandResult, error) {
	return worldread.CommandResult{}, errors.New("unexpected WORLD life command in all actors already gathered fixture")
}

func setRuntimeTaskMeetingFakeGather(executor *runtimeTaskMeetingOccurrenceExecutor, world runtimeTaskMeetingFakeWorld) {
	executor.worldGatherClientFactory = func() (worldmeeting.TaskMeetingWorldGatherClient, error) {
		return runtimeTaskMeetingFakeGatherClient{world: world}, nil
	}
}

func (w runtimeTaskMeetingFakeWorld) ReadScope() worldread.ReadScope {
	ids := make([]string, 0, len(w.declaration.WorldActorBindings))
	for _, binding := range w.declaration.WorldActorBindings {
		ids = append(ids, binding.WorldActorID)
	}
	sort.Strings(ids)
	return worldread.ReadScope{BaseURL: w.declaration.WorldBaseURL, WorldID: w.declaration.WorldID, TimelineID: w.declaration.TimelineID, TimelineEpoch: w.declaration.TimelineEpoch, ActorIDs: ids}
}

func (w runtimeTaskMeetingFakeWorld) Snapshot(context.Context) (worldread.Snapshot, error) {
	if w.snapshotError != nil {
		return worldread.Snapshot{}, w.snapshotError
	}
	actors := make([]worldread.Actor, 0, len(w.declaration.WorldActorBindings))
	for _, binding := range w.declaration.WorldActorBindings {
		slot := "meeting-" + binding.CoreActorID
		for _, assignment := range w.seats {
			if assignment.ActorID == binding.CoreActorID {
				slot = assignment.SlotID
				break
			}
		}
		actors = append(actors, worldread.Actor{ActorID: binding.WorldActorID, Present: !w.firstRosterAbsent || len(actors) > 0, RoomID: w.declaration.Rooms.Living, SlotID: slot})
	}
	state := sha256.Sum256([]byte("stable local test snapshot"))
	return worldread.Snapshot{SchemaVersion: 1, WorldID: w.declaration.WorldID, TimelineID: w.declaration.TimelineID, TimelineEpoch: w.declaration.TimelineEpoch, StateSeq: 1, StateHash: hex.EncodeToString(state[:]), Actors: actors}, nil
}

var _ llm.LLMProvider = (*runtimeTaskMeetingFakeProvider)(nil)
var _ worldmeeting.TaskMeetingWorldSnapshotReader = runtimeTaskMeetingFakeWorld{}
