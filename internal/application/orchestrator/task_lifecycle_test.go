package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	domainagent "github.com/Nyukimin/RenCrow_CORE/internal/domain/agent"
	domainconversation "github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/routing"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	"github.com/Nyukimin/RenCrow_CORE/internal/turntiming"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

func TestTaskLifecycleCreatesFixedRootAndBoundedUserIntent(t *testing.T) {
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	rootID := modulecore.NewTaskID()
	sessionID := modulecore.NewSessionID()
	turnID := modulecore.NewTurnID()
	messageID := modulecore.NewMessageID()
	message := strings.Repeat("あ", 170)
	req := ProcessMessageRequest{
		RootTaskID:  string(rootID),
		SessionID:   string(sessionID),
		TurnID:      string(turnID),
		MessageID:   string(messageID),
		UserMessage: "  " + message + "  ",
	}

	created, err := lifecycle.createRoot(context.Background(), req)
	if err != nil {
		t.Fatalf("createRoot: %v", err)
	}
	if created.TaskID != rootID || created.OwnerID != "mio" || created.Assignee != "mio" || created.Route != domaintask.RouteGeneral || created.Status != domaintask.StatusQueued {
		t.Fatalf("root = %#v", created)
	}
	if got, want := []rune(created.Title), []rune(message)[:160]; string(got) != string(want) {
		t.Fatalf("bounded title length/value = %d/%q, want %d/%q", len(got), string(got), len(want), string(want))
	}
	if created.OriginSessionID != sessionID || created.OriginTurnID != turnID || created.OriginMessageID != messageID {
		t.Fatalf("origin IDs = session=%q turn=%q message=%q", created.OriginSessionID, created.OriginTurnID, created.OriginMessageID)
	}
	shared := manager.contexts[rootID]
	if shared.TaskID != rootID || shared.UserIntent != strings.TrimSpace(req.UserMessage) {
		t.Fatalf("root shared context = %#v", shared)
	}
}

func TestTaskLifecyclePinsRootPublicationFromValidatedSessionBinding(t *testing.T) {
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	sessionID := modulecore.NewSessionID()
	address, err := domainconversation.NewChannelAddress("viewer", "task-origin-chat")
	if err != nil {
		t.Fatal(err)
	}
	incarnation := "0123456789abcdef0123456789abcdef"
	binding, err := domainconversation.NewSessionBindingWithPublicationIncarnation(
		sessionID, address, domainconversation.SessionAudiencePublic, "", 0, incarnation,
	)
	if err != nil {
		t.Fatal(err)
	}
	ctx := domainconversation.WithSessionBinding(context.Background(), binding)
	root, err := lifecycle.createRoot(ctx, ProcessMessageRequest{
		RootTaskID: modulecore.NewTaskID().String(), SessionID: string(sessionID), UserMessage: "public request",
	})
	if err != nil {
		t.Fatalf("createRoot: %v", err)
	}
	want, err := domaintask.NewOriginPublicationProvenance(binding)
	if err != nil {
		t.Fatal(err)
	}
	if root.OriginPublication == nil || *root.OriginPublication != want {
		t.Fatalf("root origin publication = %#v, want immutable binding proof %#v", root.OriginPublication, want)
	}

	childID, err := lifecycle.createExecutionChild(ctx, root.TaskID, routing.RouteCODE2, modulecore.NewEventID(), "shiro")
	if err != nil {
		t.Fatalf("createExecutionChild: %v", err)
	}
	child := manager.tasks[childID]
	if child.OriginSessionID != "" || child.OriginPublication != nil {
		t.Fatalf("sessionless child acquired public origin proof: %#v", child)
	}
}

func TestTaskLifecycleIgnoresMalformedOptionalOriginIDs(t *testing.T) {
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	rootID := modulecore.NewTaskID()
	created, err := lifecycle.createRoot(context.Background(), ProcessMessageRequest{
		RootTaskID:  string(rootID),
		SessionID:   "not-a-session",
		TurnID:      "not-a-turn",
		MessageID:   "not-a-message",
		UserMessage: "request",
	})
	if err != nil {
		t.Fatalf("createRoot: %v", err)
	}
	if created.OriginSessionID != "" || created.OriginTurnID != "" || created.OriginMessageID != "" {
		t.Fatalf("malformed optional origins were persisted: %#v", created)
	}
}

func TestTaskLifecyclePreparesChildAndRunsRootThenChild(t *testing.T) {
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	rootID := modulecore.NewTaskID()
	root, err := lifecycle.createRoot(context.Background(), ProcessMessageRequest{RootTaskID: string(rootID), UserMessage: "implement feature"})
	if err != nil {
		t.Fatalf("createRoot: %v", err)
	}
	root.ModuleID = "RenCrow_CORE"
	root.ModuleRoot = "/workspace/RenCrow_CORE"
	root.ReadOnly = true
	manager.tasks[root.TaskID] = root
	routingEventID := modulecore.NewEventID()
	childID, err := lifecycle.prepareExecution(context.Background(), root.TaskID, routing.RouteCODE2, routingEventID, "ShIrO")
	if err != nil {
		t.Fatalf("prepareExecution: %v", err)
	}
	if childID == root.TaskID {
		t.Fatal("non-Mio execution reused root task")
	}
	child := manager.tasks[childID]
	if child.ParentTaskID != root.TaskID || child.Route != domaintask.RouteCODE2 || child.OwnerID != "mio" || child.Assignee != "shiro" || child.RoutingEventID != routingEventID || child.Status != domaintask.StatusQueued {
		t.Fatalf("child = %#v", child)
	}
	if child.ModuleID != root.ModuleID || child.ModuleRoot != root.ModuleRoot || child.ReadOnly != root.ReadOnly {
		t.Fatalf("child scope = module_id %q module_root %q read_only %v, want parent scope %q %q %v", child.ModuleID, child.ModuleRoot, child.ReadOnly, root.ModuleID, root.ModuleRoot, root.ReadOnly)
	}
	childContext := manager.contexts[childID]
	if childContext.TaskID != childID || childContext.UserIntent != strings.TrimSpace("implement feature") {
		t.Fatalf("child shared context = %#v", childContext)
	}

	assignmentEventID := modulecore.NewEventID()
	if err := lifecycle.recordAssignmentAndStart(context.Background(), root.TaskID, childID, "SHIRO", assignmentEventID); err != nil {
		t.Fatalf("recordAssignmentAndStart: %v", err)
	}
	if got, want := manager.calls, []string{"Create", "RecordRouting", "Create", "RecordAssignment", "Start", "Start"}; !equalStrings(got, want) {
		t.Fatalf("calls = %#v, want %#v", got, want)
	}
	if manager.tasks[root.TaskID].Status != domaintask.StatusRunning || manager.tasks[childID].Status != domaintask.StatusRunning {
		t.Fatalf("started tasks = root=%s child=%s", manager.tasks[root.TaskID].Status, manager.tasks[childID].Status)
	}

	if err := lifecycle.finish(context.Background(), root.TaskID, childID, "done", nil); err != nil {
		t.Fatalf("finish success: %v", err)
	}
	if manager.tasks[childID].Status != domaintask.StatusSucceeded || manager.tasks[root.TaskID].Status != domaintask.StatusSucceeded {
		t.Fatalf("finished tasks = root=%s child=%s", manager.tasks[root.TaskID].Status, manager.tasks[childID].Status)
	}
	if _, ok := lifecycle.rootContexts[root.TaskID]; ok {
		t.Fatalf("root context was not released after child success")
	}
}

func TestTaskLifecycleMioUsesRootAndStartsOnce(t *testing.T) {
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	rootID := modulecore.NewTaskID()
	root, err := lifecycle.createRoot(context.Background(), ProcessMessageRequest{RootTaskID: string(rootID), UserMessage: "chat"})
	if err != nil {
		t.Fatalf("createRoot: %v", err)
	}
	executionID, err := lifecycle.prepareExecution(context.Background(), root.TaskID, routing.RouteCHAT, modulecore.NewEventID(), "MIO")
	if err != nil {
		t.Fatalf("prepareExecution: %v", err)
	}
	if executionID != root.TaskID {
		t.Fatalf("execution ID = %s, want root %s", executionID, root.TaskID)
	}
	if err := lifecycle.recordAssignmentAndStart(context.Background(), root.TaskID, executionID, "mio", modulecore.NewEventID()); err != nil {
		t.Fatalf("recordAssignmentAndStart: %v", err)
	}
	if got, want := manager.calls, []string{"Create", "RecordRouting", "RecordAssignment", "Start"}; !equalStrings(got, want) {
		t.Fatalf("calls = %#v, want %#v", got, want)
	}
	if err := lifecycle.finish(context.Background(), root.TaskID, executionID, "hello", nil); err != nil {
		t.Fatalf("finish success: %v", err)
	}
	if manager.tasks[root.TaskID].Status != domaintask.StatusSucceeded {
		t.Fatalf("root status = %s", manager.tasks[root.TaskID].Status)
	}
	if _, ok := lifecycle.rootContexts[root.TaskID]; ok {
		t.Fatalf("root context was not released after success")
	}
}

func TestTaskLifecycleReturnsDistinctActiveRunsForRootAndChild(t *testing.T) {
	ctx := context.Background()
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	rootID := modulecore.NewTaskID()
	root, err := lifecycle.createRoot(ctx, ProcessMessageRequest{RootTaskID: string(rootID), UserMessage: "run root and child"})
	if err != nil {
		t.Fatalf("createRoot: %v", err)
	}
	childID, err := lifecycle.createExecutionChild(ctx, root.TaskID, routing.RouteOPS, modulecore.NewEventID(), "shiro")
	if err != nil {
		t.Fatalf("createExecutionChild: %v", err)
	}
	if err := lifecycle.recordAssignmentAndStart(ctx, root.TaskID, root.TaskID, "mio", modulecore.NewEventID()); err != nil {
		t.Fatalf("start root: %v", err)
	}
	if err := lifecycle.recordChildAssignmentAndStart(ctx, childID, "shiro", modulecore.NewEventID()); err != nil {
		t.Fatalf("start child: %v", err)
	}

	rootRun, err := lifecycle.activeRunForTask(ctx, rootID)
	if err != nil {
		t.Fatalf("active root run: %v", err)
	}
	childRun, err := lifecycle.activeRunForTask(ctx, childID)
	if err != nil {
		t.Fatalf("active child run: %v", err)
	}
	if rootRun.RunID == childRun.RunID || rootRun.TaskID != rootID || childRun.TaskID != childID {
		t.Fatalf("root/child runs = %#v / %#v", rootRun, childRun)
	}
	if rootRun.Status != domaintask.RunStatusRunning || childRun.Status != domaintask.RunStatusRunning {
		t.Fatalf("root/child statuses = %s / %s", rootRun.Status, childRun.Status)
	}
}

func TestTaskLifecycleActiveRunFailsClosedForMissingMultipleAndWrongRuns(t *testing.T) {
	ctx := context.Background()
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	taskID := modulecore.NewTaskID()
	if _, err := lifecycle.createRoot(ctx, ProcessMessageRequest{RootTaskID: string(taskID), UserMessage: "run query"}); err != nil {
		t.Fatalf("createRoot: %v", err)
	}
	valid := lifecycleTestRun(taskID, "mio", time.Date(2026, 9, 5, 1, 0, 0, 0, time.UTC))
	tests := []struct {
		name string
		runs []domaintask.Run
	}{
		{name: "missing"},
		{name: "multiple", runs: []domaintask.Run{valid, lifecycleTestRun(taskID, "mio", valid.StartedAt.Add(time.Second))}},
		{name: "wrong ownership", runs: []domaintask.Run{lifecycleTestRun(modulecore.NewTaskID(), "mio", valid.StartedAt)}},
		{name: "wrong status", runs: []domaintask.Run{func() domaintask.Run {
			closed := valid
			completedAt := valid.StartedAt.Add(time.Minute)
			closed.Status = domaintask.RunStatusSucceeded
			closed.CompletedAt = &completedAt
			return closed
		}()}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manager.runs = make(map[modulecore.RunID]domaintask.Run, len(test.runs))
			for _, run := range test.runs {
				manager.runs[run.RunID] = run
			}
			if _, err := lifecycle.activeRunForTask(ctx, taskID); err == nil {
				t.Fatal("invalid active run set was accepted")
			}
		})
	}
}

func TestTaskLifecycleAttachesExactExistingRunWithoutCreatingOrStarting(t *testing.T) {
	ctx := context.Background()
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	taskID := modulecore.NewTaskID()
	run := seedRunningTask(manager, taskID, domaintask.RouteCHAT, taskLifecycleMio)
	attached, err := lifecycle.attachExisting(ctx, ProcessMessageRequest{
		RootTaskID:     taskID.String(),
		CanonicalRunID: run.RunID,
	})
	if err != nil {
		t.Fatalf("attachExisting: %v", err)
	}
	if attached.TaskID != taskID || attached.Status != domaintask.StatusRunning {
		t.Fatalf("attached task = %#v", attached)
	}
	if len(manager.calls) != 0 {
		t.Fatalf("attachExisting changed lifecycle = %#v", manager.calls)
	}
}

func TestTaskLifecycleAttachExistingRejectsWrongRun(t *testing.T) {
	ctx := context.Background()
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	taskID := modulecore.NewTaskID()
	seedRunningTask(manager, taskID, domaintask.RouteCHAT, taskLifecycleMio)
	if _, err := lifecycle.attachExisting(ctx, ProcessMessageRequest{
		RootTaskID:     taskID.String(),
		CanonicalRunID: modulecore.NewRunID(),
	}); err == nil {
		t.Fatal("wrong active run was accepted")
	}
}

func TestTaskLifecycleAttachedActivationRejectsSavedRouteAndActorMismatch(t *testing.T) {
	ctx := context.Background()
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	taskID := modulecore.NewTaskID()
	run := seedRunningTask(manager, taskID, domaintask.RouteOperations, taskLifecycleShiro)
	attached, err := lifecycle.attachExisting(ctx, ProcessMessageRequest{RootTaskID: taskID.String(), CanonicalRunID: run.RunID})
	if err != nil {
		t.Fatalf("attachExisting: %v", err)
	}
	req := ProcessMessageRequest{RootTaskID: taskID.String(), TraceID: string(modulecore.NewTraceID())}
	for _, test := range []struct {
		name  string
		route routing.Route
		actor string
	}{
		{name: "route", route: routing.RouteCODE, actor: taskLifecycleShiro},
		{name: "actor", route: routing.RouteOPS, actor: taskLifecycleMio},
	} {
		t.Run(test.name, func(t *testing.T) {
			events := newRecordingTaskLifecycleEventPort()
			activation, cleanup := newTaskLifecycleActivation(lifecycle, events, req, &attached, taskLifecycleMio)
			defer cleanup()
			if _, err := activation.Activate(ctx, test.route, test.actor, "resume"); err == nil {
				t.Fatal("mismatched attached execution was accepted")
			}
			if len(manager.calls) != 0 {
				t.Fatalf("mismatched activation changed lifecycle = %#v", manager.calls)
			}
		})
	}
}

func TestTaskLifecycleFinalizesFromMatchingResearchProjection(t *testing.T) {
	for _, tc := range []struct {
		resultStatus string
		wantTask     domaintask.Status
		wantRun      domaintask.RunStatus
	}{
		{resultStatus: "succeeded", wantTask: domaintask.StatusSucceeded, wantRun: domaintask.RunStatusSucceeded},
		{resultStatus: "partial", wantTask: domaintask.StatusFailed, wantRun: domaintask.RunStatusFailed},
		{resultStatus: "failed", wantTask: domaintask.StatusFailed, wantRun: domaintask.RunStatusFailed},
		{resultStatus: "waiting_input", wantTask: domaintask.StatusWaiting, wantRun: domaintask.RunStatusWaiting},
		{resultStatus: "cancelled", wantTask: domaintask.StatusCancelled, wantRun: domaintask.RunStatusCancelled},
	} {
		t.Run(tc.resultStatus, func(t *testing.T) {
			ctx := context.Background()
			manager := newRecordingTaskLifecycleManager()
			lifecycle := newTaskLifecycle(manager)
			taskID := modulecore.NewTaskID()
			run := seedRunningTask(manager, taskID, domaintask.RouteCHAT, taskLifecycleMio)
			task := manager.tasks[taskID]
			task.ResearchResult = &domaintask.ResearchResultProjection{
				SchemaVersion: domaintask.ResearchResultSchema, TaskID: taskID, ExecutionRunID: run.RunID,
				ResearchRunID: "run_research_1", ActorID: taskLifecycleMio, DataScope: "public",
				ResultDigest: strings.Repeat("a", 64), Status: tc.resultStatus, ReceiptState: "none",
				Missing: []string{"manual_seed"},
			}
			manager.tasks[taskID] = task
			if err := lifecycle.finish(ctx, taskID, taskID, "typed terminal response", nil); err != nil {
				t.Fatalf("finish() error = %v", err)
			}
			gotTask := manager.tasks[taskID]
			gotRun := manager.runs[run.RunID]
			if gotTask.Status != tc.wantTask || gotRun.Status != tc.wantRun {
				t.Fatalf("final state Task=%s Run=%s, want Task=%s Run=%s", gotTask.Status, gotRun.Status, tc.wantTask, tc.wantRun)
			}
		})
	}
}

func TestTaskLifecycleResearchWaitPropagatesFromChildToRoot(t *testing.T) {
	ctx := context.Background()
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	rootID, childID := modulecore.NewTaskID(), modulecore.NewTaskID()
	seedRunningTask(manager, rootID, domaintask.RouteCHAT, taskLifecycleMio)
	childRun := seedRunningTask(manager, childID, domaintask.RouteCHAT, taskLifecycleMio)
	child := manager.tasks[childID]
	child.ParentTaskID = rootID
	child.ResearchResult = &domaintask.ResearchResultProjection{
		SchemaVersion: domaintask.ResearchResultSchema, TaskID: childID, ExecutionRunID: childRun.RunID,
		ResearchRunID: "run_research_child", ActorID: taskLifecycleMio, DataScope: "public",
		ResultDigest: strings.Repeat("b", 64), Status: "waiting_input", ReceiptState: "none", Missing: []string{"manual_seed"},
	}
	manager.tasks[childID] = child
	if err := lifecycle.finish(ctx, rootID, childID, "waiting research receipt", nil); err != nil {
		t.Fatalf("finish child Research: %v", err)
	}
	if manager.tasks[childID].Status != domaintask.StatusWaiting || manager.tasks[rootID].Status != domaintask.StatusWaiting {
		t.Fatalf("waiting child/root statuses = %s/%s", manager.tasks[childID].Status, manager.tasks[rootID].Status)
	}
}

func TestTaskLifecycleLegacyResearchIncompleteErrorUsesMatchingProjection(t *testing.T) {
	ctx := context.Background()
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	taskID := modulecore.NewTaskID()
	run := seedRunningTask(manager, taskID, domaintask.RouteCHAT, taskLifecycleMio)
	task := manager.tasks[taskID]
	task.ResearchResult = &domaintask.ResearchResultProjection{
		SchemaVersion: domaintask.ResearchResultSchema, TaskID: taskID, ExecutionRunID: run.RunID,
		ResearchRunID: "run_research_wait", ActorID: taskLifecycleMio, DataScope: "public",
		ResultDigest: strings.Repeat("c", 64), Status: "waiting_input", ReceiptState: "none", Missing: []string{"manual_seed"},
	}
	manager.tasks[taskID] = task
	executionErr := &domainagent.WebResearchIncompleteError{Result: domainagent.WebResearchRunResult{RunID: "run_research_wait", Status: "waiting_input"}}
	if err := lifecycle.finish(ctx, taskID, taskID, "manual seed required", executionErr); err != nil {
		t.Fatalf("finish legacy Research wait: %v", err)
	}
	if manager.tasks[taskID].Status != domaintask.StatusWaiting || manager.runs[run.RunID].Status != domaintask.RunStatusWaiting {
		t.Fatalf("legacy waiting outcome statuses = Task %s Run %s", manager.tasks[taskID].Status, manager.runs[run.RunID].Status)
	}
}

func TestTaskLifecycleLegacyResearchIncompleteErrorMustMatchProjectionStatus(t *testing.T) {
	ctx := context.Background()
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	taskID := modulecore.NewTaskID()
	run := seedRunningTask(manager, taskID, domaintask.RouteCHAT, taskLifecycleMio)
	task := manager.tasks[taskID]
	task.ResearchResult = &domaintask.ResearchResultProjection{
		SchemaVersion: domaintask.ResearchResultSchema, TaskID: taskID, ExecutionRunID: run.RunID,
		ResearchRunID: "run_research_partial", ActorID: taskLifecycleMio, DataScope: "public",
		ResultDigest: strings.Repeat("d", 64), Status: "partial", ReceiptState: "none", Missing: []string{"analysis"},
	}
	manager.tasks[taskID] = task
	executionErr := &domainagent.WebResearchIncompleteError{Result: domainagent.WebResearchRunResult{RunID: "run_research_partial", Status: "waiting_input"}}
	if err := lifecycle.finish(ctx, taskID, taskID, "Research incomplete", executionErr); err != nil {
		t.Fatalf("finish mismatched legacy Research result: %v", err)
	}
	if manager.tasks[taskID].Status != domaintask.StatusFailed || manager.runs[run.RunID].Status != domaintask.RunStatusFailed {
		t.Fatalf("mismatched Research status was treated as waiting: Task=%s Run=%s", manager.tasks[taskID].Status, manager.runs[run.RunID].Status)
	}
}

func lifecycleTestRun(taskID modulecore.TaskID, assignee string, startedAt time.Time) domaintask.Run {
	return domaintask.Run{
		RunID:       modulecore.NewRunID(),
		TaskID:      taskID,
		StartReason: domaintask.RunStartReasonFirst,
		Assignee:    assignee,
		Status:      domaintask.RunStatusRunning,
		StartedAt:   startedAt,
	}
}

func seedRunningTask(manager *recordingTaskLifecycleManager, taskID modulecore.TaskID, route domaintask.Route, assignee string) domaintask.Run {
	now := time.Date(2026, 9, 5, 1, 0, 0, 0, time.UTC)
	manager.tasks[taskID] = domaintask.Task{
		TaskID:          taskID,
		Title:           "attached task",
		Route:           route,
		OwnerID:         taskLifecycleMio,
		Assignee:        assignee,
		Status:          domaintask.StatusRunning,
		Priority:        domaintask.PriorityNormal,
		InterruptPolicy: domaintask.InterruptNotifyDoneOrBlocked,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	run := lifecycleTestRun(taskID, assignee, now)
	manager.runs[run.RunID] = run
	return run
}

func TestTaskLifecycleActivationReusesRootRouteAndAddsActualShiroChild(t *testing.T) {
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	recorder := turntiming.New(time.Now())
	ctx := turntiming.WithRecorder(context.Background(), recorder)
	rootID := modulecore.NewTaskID()
	traceID := modulecore.NewTraceID()
	messageID := modulecore.NewMessageID()
	req := ProcessMessageRequest{
		RootTaskID:     string(rootID),
		TraceID:        string(traceID),
		AgentMessageID: string(messageID),
		SessionID:      "activation-session",
		Channel:        "viewer",
		ChatID:         "ren",
		UserMessage:    "今朝のニュースを教えて",
	}
	if _, err := lifecycle.createRoot(ctx, req); err != nil {
		t.Fatalf("createRoot: %v", err)
	}
	events := newRecordingTaskLifecycleEventPort()
	events.BindTrace(rootID.String(), traceID)
	activation, cleanup := newTaskLifecycleActivation(lifecycle, events, req, nil, taskLifecycleMio)

	mioTaskID, err := activation.Activate(ctx, routing.RouteCHAT, "mio", "daily news brief")
	if err != nil {
		t.Fatalf("activate Mio: %v", err)
	}
	firstPoints := recorder.Snapshot().PointsMS
	if _, ok := firstPoints[string(turntiming.PointTaskIdentityBound)]; !ok {
		t.Fatalf("first activation did not bind task identity: %#v", firstPoints)
	}
	if _, ok := firstPoints[string(turntiming.PointTaskExecutionRunStarted)]; ok {
		t.Fatalf("root activation recorded child-only execution start: %#v", firstPoints)
	}
	shiroTaskID, err := activation.Activate(ctx, routing.RouteCHAT, "shiro", "ignored second route content")
	if err != nil {
		t.Fatalf("activate Shiro: %v", err)
	}
	points := recorder.Snapshot().PointsMS
	if _, ok := points[string(turntiming.PointTaskExecutionRunStarted)]; ok {
		t.Fatalf("later child activation filled a child-only checkpoint: %#v", points)
	}
	for point, firstValue := range firstPoints {
		if strings.HasPrefix(point, "task_") && points[point] != firstValue {
			t.Fatalf("later activation changed first-activation checkpoint %s: first=%v later=%v", point, firstValue, points[point])
		}
	}
	for point := range points {
		if strings.HasPrefix(point, "task_") {
			if _, existed := firstPoints[point]; !existed {
				t.Fatalf("later activation filled checkpoint %s after first activation: %#v", point, points)
			}
		}
	}
	if mioTaskID != rootID || shiroTaskID == rootID {
		t.Fatalf("activation tasks = Mio %s Shiro %s root %s", mioTaskID, shiroTaskID, rootID)
	}
	for actor, taskID := range map[string]modulecore.TaskID{"mio": mioTaskID, "shiro": shiroTaskID} {
		bound, ok := events.executionIdentities.Resolve(taskID)
		runID, err := activation.resolveLeadAgentRun(taskID, actor, nil, nil)
		if !ok || err != nil || runID != bound.RunID {
			t.Fatalf("resolveLeadAgentRun(%s, %s) = %s, %v, want bound %s", taskID, actor, runID, err, bound.RunID)
		}
	}
	if _, err := activation.resolveLeadAgentRun(shiroTaskID, "mio", nil, nil); err == nil {
		t.Fatal("Mio acquired Shiro's bound execution")
	}
	if retryTaskID, err := activation.Activate(ctx, routing.RouteCHAT, "mio", "same activation"); err != nil || retryTaskID != mioTaskID {
		t.Fatalf("repeated Mio activation = %s, %v, want %s", retryTaskID, err, mioTaskID)
	}
	if got, want := manager.calls, []string{"Create", "RecordRouting", "RecordAssignment", "Start", "Create", "RecordAssignment", "Start"}; !equalStrings(got, want) {
		t.Fatalf("lifecycle calls = %#v, want %#v", got, want)
	}
	if manager.tasks[rootID].Assignee != "mio" || manager.tasks[shiroTaskID].Assignee != "shiro" || manager.tasks[shiroTaskID].ParentTaskID != rootID {
		t.Fatalf("root/child assignment = %#v / %#v", manager.tasks[rootID], manager.tasks[shiroTaskID])
	}
	if len(events.events) != 3 || events.events[0].Type != "routing.decision" || events.events[1].Type != "agent.assignment" || events.events[2].Type != "agent.assignment" {
		t.Fatalf("activation events = %#v", events.events)
	}
	for _, assignment := range events.events[1:] {
		if assignment.CausationEventID != events.events[0].EventID {
			t.Fatalf("assignment causation = %s, want %s", assignment.CausationEventID, events.events[0].EventID)
		}
	}
	if events.events[0].TaskID != rootID || events.events[2].TaskID != shiroTaskID || events.events[2].TraceID != traceID {
		t.Fatalf("event identities = %#v", events.events)
	}

	cleanup()
	if _, ok := events.traces[shiroTaskID]; ok {
		t.Fatalf("child trace binding was not released")
	}
}

func TestTaskLifecycleActivationBindsExactRunOnlyAfterStart(t *testing.T) {
	ctx := context.Background()
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	rootID := modulecore.NewTaskID()
	traceID := modulecore.NewTraceID()
	req := ProcessMessageRequest{RootTaskID: rootID.String(), TraceID: string(traceID), UserMessage: "execute"}
	if _, err := lifecycle.createRoot(ctx, req); err != nil {
		t.Fatalf("createRoot() error = %v", err)
	}
	events := newRecordingTaskLifecycleEventPort()
	activation, cleanup := newTaskLifecycleActivation(lifecycle, events, req, nil, taskLifecycleMio)
	defer cleanup()
	childID, err := activation.Activate(ctx, routing.RouteCODE2, taskLifecycleShiro, "execute")
	if err != nil {
		t.Fatalf("Activate() error = %v", err)
	}
	if len(events.events) != 2 {
		t.Fatalf("activation events = %#v, want routing and assignment", events.events)
	}
	for _, event := range events.events {
		if event.RunID != "" || event.ActorKind != "" || event.ActorID != "" {
			t.Fatalf("pre-Run activation event claimed execution identity: %#v", event)
		}
	}
	run, err := lifecycle.activeRunForTask(ctx, childID)
	if err != nil {
		t.Fatalf("activeRunForTask() error = %v", err)
	}
	postRun, err := events.Publish("agent.response", taskLifecycleShiro, "user", "done", "CODE2", childID.String(), "session", "viewer", "chat", "", nil)
	if err != nil {
		t.Fatalf("post-Run Publish() error = %v", err)
	}
	if postRun.TaskID != childID || postRun.RunID != run.RunID || postRun.ActorKind != canonicalExecutionActorKind || postRun.ActorID != taskLifecycleShiro {
		t.Fatalf("post-Run event = %#v, want task=%s run=%s actor=agent/%s", postRun, childID, run.RunID, taskLifecycleShiro)
	}
	cleanup()
	after, err := events.Publish("agent.after", taskLifecycleShiro, "user", "after", "CODE2", childID.String(), "session", "viewer", "chat", "", nil)
	if err != nil {
		t.Fatalf("post-cleanup Publish() error = %v", err)
	}
	if after.RunID != "" || after.ActorKind != "" || after.ActorID != "" {
		t.Fatalf("released execution identity was reused: %#v", after)
	}
}

func TestTaskLifecycleAttachedActivationBindsExistingRun(t *testing.T) {
	ctx := context.Background()
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	taskID := modulecore.NewTaskID()
	run := seedRunningTask(manager, taskID, domaintask.RouteCODE2, taskLifecycleShiro)
	attached, err := lifecycle.attachExisting(ctx, ProcessMessageRequest{RootTaskID: taskID.String(), CanonicalRunID: run.RunID})
	if err != nil {
		t.Fatalf("attachExisting() error = %v", err)
	}
	events := newRecordingTaskLifecycleEventPort()
	activation, cleanup := newTaskLifecycleActivation(lifecycle, events, ProcessMessageRequest{RootTaskID: taskID.String()}, &attached, taskLifecycleMio)
	defer cleanup()
	if _, err := activation.Activate(ctx, routing.RouteCODE2, taskLifecycleShiro, "resume"); err != nil {
		t.Fatalf("attached Activate() error = %v", err)
	}
	if len(events.events) != 2 || events.events[0].RunID != "" || events.events[1].RunID != "" {
		t.Fatalf("attached pre-Run events = %#v", events.events)
	}
	postRun, err := events.Publish("agent.resume", taskLifecycleShiro, "user", "resumed", "CODE2", taskID.String(), "session", "viewer", "chat", "", nil)
	if err != nil {
		t.Fatalf("attached post-Run Publish() error = %v", err)
	}
	if postRun.TaskID != taskID || postRun.RunID != run.RunID || postRun.ActorKind != canonicalExecutionActorKind || postRun.ActorID != taskLifecycleShiro {
		t.Fatalf("attached post-Run event = %#v", postRun)
	}
}

func TestTaskLifecycleActivationReturnsCreatedChildWhenAssignmentPublicationFails(t *testing.T) {
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	rootID := modulecore.NewTaskID()
	req := ProcessMessageRequest{RootTaskID: string(rootID), TraceID: string(modulecore.NewTraceID()), UserMessage: "run operation"}
	if _, err := lifecycle.createRoot(context.Background(), req); err != nil {
		t.Fatalf("createRoot: %v", err)
	}
	events := newRecordingTaskLifecycleEventPort()
	events.failType = "agent.assignment"
	wantErr := errors.New("event store unavailable")
	events.failErr = wantErr
	activation, cleanup := newTaskLifecycleActivation(lifecycle, events, req, nil, taskLifecycleMio)
	defer cleanup()

	childID, err := activation.Activate(context.Background(), routing.RouteOPS, "shiro", "ops")
	if !errors.Is(err, wantErr) {
		t.Fatalf("Activate error = %v, want %v", err, wantErr)
	}
	if childID == "" || childID == rootID || manager.tasks[childID].ParentTaskID != rootID {
		t.Fatalf("created child = %q task=%#v", childID, manager.tasks[childID])
	}
	if finishErr := lifecycle.finish(context.Background(), rootID, childID, "", err); finishErr != nil {
		t.Fatalf("finish after publication failure: %v", finishErr)
	}
	if manager.tasks[rootID].Status != domaintask.StatusFailed || manager.tasks[childID].Status != domaintask.StatusFailed {
		t.Fatalf("terminal tasks = root %s child %s", manager.tasks[rootID].Status, manager.tasks[childID].Status)
	}
}

func TestTaskLifecycleFailsQueuedRootAndChildOnExecutionError(t *testing.T) {
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	rootID := modulecore.NewTaskID()
	root, err := lifecycle.createRoot(context.Background(), ProcessMessageRequest{RootTaskID: string(rootID), UserMessage: "fail"})
	if err != nil {
		t.Fatalf("createRoot: %v", err)
	}
	childID, err := lifecycle.prepareExecution(context.Background(), root.TaskID, routing.RouteOPS, modulecore.NewEventID(), "shiro")
	if err != nil {
		t.Fatalf("prepareExecution: %v", err)
	}
	original := fmt.Errorf("worker unavailable")
	if err := lifecycle.finish(context.Background(), root.TaskID, childID, "ignored", original); err != nil {
		t.Fatalf("finish failure: %v", err)
	}
	if manager.tasks[childID].Status != domaintask.StatusFailed || manager.tasks[root.TaskID].Status != domaintask.StatusFailed {
		t.Fatalf("failed tasks = root=%s child=%s", manager.tasks[root.TaskID].Status, manager.tasks[childID].Status)
	}
	if manager.tasks[childID].Summary != original.Error() || manager.tasks[root.TaskID].Summary != original.Error() {
		t.Fatalf("failure summaries = root=%q child=%q", manager.tasks[root.TaskID].Summary, manager.tasks[childID].Summary)
	}
	if _, ok := lifecycle.rootContexts[root.TaskID]; ok {
		t.Fatalf("root context was not released after failure")
	}
}

func TestTaskLifecycleKeepsNativeCodingOutcomeUnknownActive(t *testing.T) {
	ctx := context.Background()
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	rootID := modulecore.NewTaskID()
	_, err := lifecycle.createRoot(ctx, ProcessMessageRequest{RootTaskID: rootID.String(), UserMessage: "delegate"})
	if err != nil {
		t.Fatalf("createRoot: %v", err)
	}
	executionTaskID, err := lifecycle.prepareExecution(ctx, rootID, routing.RouteCHAT, modulecore.NewEventID(), taskLifecycleMio)
	if err != nil {
		t.Fatalf("prepareExecution: %v", err)
	}
	if err := lifecycle.recordAssignmentAndStart(ctx, rootID, executionTaskID, taskLifecycleMio, modulecore.NewEventID()); err != nil {
		t.Fatalf("recordAssignmentAndStart: %v", err)
	}
	unknown := fmt.Errorf("wrapped: %w", domainagent.ErrNativeCodingOutcomeUnknown)
	if err := lifecycle.finish(ctx, rootID, executionTaskID, "ignored", unknown); err != nil {
		t.Fatalf("finish outcome unknown: %v", err)
	}
	if manager.tasks[rootID].Status != domaintask.StatusRunning {
		t.Fatalf("Task status=%s, want running while native outcome is unknown", manager.tasks[rootID].Status)
	}
	run, err := lifecycle.activeRunForTask(ctx, rootID)
	if err != nil || run.Status != domaintask.RunStatusRunning {
		t.Fatalf("Run=%+v err=%v, want active running Run", run, err)
	}
	for _, call := range manager.calls {
		if call == "Fail" || call == "Succeed" || call == "Cancel" {
			t.Fatalf("outcome unknown terminalized Task/Run: calls=%v", manager.calls)
		}
	}
}

func TestTaskLifecycleCancelsParentForNativeCodingCancelledResult(t *testing.T) {
	ctx := context.Background()
	manager := &cancellationContextTaskLifecycleManager{recordingTaskLifecycleManager: newRecordingTaskLifecycleManager()}
	lifecycle := newTaskLifecycle(manager)
	rootID := modulecore.NewTaskID()
	root, err := lifecycle.createRoot(ctx, ProcessMessageRequest{RootTaskID: rootID.String(), UserMessage: "cancel native run"})
	if err != nil {
		t.Fatalf("createRoot: %v", err)
	}
	executionTaskID, err := lifecycle.prepareExecution(ctx, root.TaskID, routing.RouteOPS, modulecore.NewEventID(), taskLifecycleShiro)
	if err != nil {
		t.Fatalf("prepareExecution: %v", err)
	}
	if err := lifecycle.recordAssignmentAndStart(ctx, root.TaskID, executionTaskID, taskLifecycleShiro, modulecore.NewEventID()); err != nil {
		t.Fatalf("recordAssignmentAndStart: %v", err)
	}
	executionErr := &domainagent.NativeCodingError{Result: domainagent.NativeCodingResult{
		Status: domainagent.NativeRunCancelled,
		Code:   "USER_CANCELLED",
	}}
	cancelledParent, cancel := context.WithCancel(ctx)
	cancel()
	if err := lifecycle.finish(cancelledParent, root.TaskID, executionTaskID, "must not succeed", executionErr); err != nil {
		t.Fatalf("finish cancelled native result: %v", err)
	}
	for _, taskID := range []modulecore.TaskID{executionTaskID, root.TaskID} {
		if got := manager.tasks[taskID]; got.Status != domaintask.StatusCancelled || got.Summary != executionErr.Error() {
			t.Fatalf("cancelled task %s = status %s summary %q, want cancelled with typed result %q", taskID, got.Status, got.Summary, executionErr.Error())
		}
		if run, err := lifecycle.activeRunForTask(ctx, taskID); err == nil {
			t.Fatalf("cancelled task %s still has an active Run: %+v", taskID, run)
		}
		runs, err := manager.ListRuns(ctx, domaintask.RunFilter{TaskID: taskID})
		if err != nil || len(runs) != 1 || runs[0].Status != domaintask.RunStatusCancelled || runs[0].Summary != executionErr.Error() {
			t.Fatalf("cancelled task %s Runs=%+v err=%v", taskID, runs, err)
		}
	}
	for _, call := range manager.calls {
		if call == "Fail" || call == "Succeed" {
			t.Fatalf("native cancellation used the wrong terminal transition: %v", manager.calls)
		}
	}
}

func TestTaskLifecyclePreservesWaitingPauseForExecutionAndRoot(t *testing.T) {
	ctx := context.Background()
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	rootID := modulecore.NewTaskID()
	root, err := lifecycle.createRoot(ctx, ProcessMessageRequest{RootTaskID: rootID.String(), UserMessage: "pause"})
	if err != nil {
		t.Fatalf("createRoot: %v", err)
	}
	childID, err := lifecycle.prepareExecution(ctx, root.TaskID, routing.RouteOPS, modulecore.NewEventID(), taskLifecycleShiro)
	if err != nil {
		t.Fatalf("prepareExecution: %v", err)
	}
	if err := lifecycle.recordAssignmentAndStart(ctx, root.TaskID, childID, taskLifecycleShiro, modulecore.NewEventID()); err != nil {
		t.Fatalf("recordAssignmentAndStart: %v", err)
	}
	if _, err := manager.Wait(ctx, childID, "manual pause"); err != nil {
		t.Fatalf("pause child: %v", err)
	}
	if err := lifecycle.finish(ctx, rootID, childID, "", errors.New("execution canceled")); err != nil {
		t.Fatalf("finish paused execution: %v", err)
	}
	if manager.tasks[childID].Status != domaintask.StatusWaiting || manager.tasks[rootID].Status != domaintask.StatusWaiting {
		t.Fatalf("paused tasks = child=%s root=%s", manager.tasks[childID].Status, manager.tasks[rootID].Status)
	}
	for _, taskID := range []modulecore.TaskID{childID, rootID} {
		run, err := lifecycle.activeRunForTask(ctx, taskID)
		if err == nil {
			t.Fatalf("waiting task %s still has active run: %#v", taskID, run)
		}
		var runs []domaintask.Run
		runs, err = manager.ListRuns(ctx, domaintask.RunFilter{TaskID: taskID})
		if err != nil || len(runs) != 1 || runs[0].Status != domaintask.RunStatusWaiting {
			t.Fatalf("waiting task %s runs = %#v err=%v", taskID, runs, err)
		}
	}
	for _, call := range manager.calls {
		if call == "Fail" {
			t.Fatalf("pause path failed a task: %#v", manager.calls)
		}
	}
}

func TestTaskLifecycleFinishCleansContextWhenManagerFails(t *testing.T) {
	manager := newRecordingTaskLifecycleManager()
	manager.finishErr = errors.New("task store unavailable")
	lifecycle := newTaskLifecycle(manager)
	rootID := modulecore.NewTaskID()
	root, err := lifecycle.createRoot(context.Background(), ProcessMessageRequest{RootTaskID: string(rootID), UserMessage: "already terminal"})
	if err != nil {
		t.Fatalf("createRoot: %v", err)
	}
	value := manager.tasks[root.TaskID]
	value.Status = domaintask.StatusSucceeded
	manager.tasks[root.TaskID] = value
	if err := lifecycle.finish(context.Background(), root.TaskID, root.TaskID, "ignored", nil); err == nil {
		t.Fatal("finish unexpectedly succeeded for terminal root")
	}
	if _, ok := lifecycle.rootContexts[root.TaskID]; ok {
		t.Fatalf("root context was not released after manager error")
	}
}

func TestActualCoreActorForRoute(t *testing.T) {
	tests := []struct {
		route     routing.Route
		recipient string
		want      string
	}{
		{route: routing.RouteCHAT, recipient: " KURO ", want: "kuro"},
		{route: routing.RoutePLAN, want: "mio"},
		{route: routing.RouteRESEARCH, want: "mio"},
		{route: routing.RouteOPS, want: "shiro"},
		{route: routing.RouteCODE, want: "shiro"},
		{route: routing.RouteCODE1, want: "shiro"},
		{route: routing.RouteCODE2, want: "shiro"},
		{route: routing.RouteCODE3, want: "shiro"},
		{route: routing.RouteCODE4, want: "shiro"},
		{route: routing.RouteWILD, want: "midori"},
		{route: routing.RouteANALYZE, want: "kuro"},
	}
	for _, tt := range tests {
		t.Run(string(tt.route), func(t *testing.T) {
			got, err := actualCoreActorForRoute(tt.route, tt.recipient)
			if err != nil {
				t.Fatalf("actualCoreActorForRoute: %v", err)
			}
			if got != tt.want {
				t.Fatalf("actor = %q, want %q", got, tt.want)
			}
		})
	}
	for _, route := range []routing.Route{"", routing.Route("UNKNOWN")} {
		if _, err := actualCoreActorForRoute(route, "mio"); err == nil {
			t.Fatalf("unknown route %q was accepted", route)
		}
	}
	if _, err := actualCoreActorForRoute(routing.RouteCHAT, "coder1"); err == nil {
		t.Fatal("unknown Viewer recipient was accepted")
	}
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for index := range got {
		if got[index] != want[index] {
			return false
		}
	}
	return true
}

type recordingTaskLifecycleManager struct {
	tasks     map[modulecore.TaskID]domaintask.Task
	contexts  map[modulecore.TaskID]domaintask.SharedRoleContext
	runs      map[modulecore.RunID]domaintask.Run
	calls     []string
	callIDs   []string
	finishErr error
}

func newRecordingTaskLifecycleManager() *recordingTaskLifecycleManager {
	return &recordingTaskLifecycleManager{
		tasks:    make(map[modulecore.TaskID]domaintask.Task),
		contexts: make(map[modulecore.TaskID]domaintask.SharedRoleContext),
		runs:     make(map[modulecore.RunID]domaintask.Run),
	}
}

func (m *recordingTaskLifecycleManager) Create(_ context.Context, draft domaintask.Task, shared domaintask.SharedRoleContext) (domaintask.Task, error) {
	m.calls = append(m.calls, "Create")
	draft.ApplyDefaults(time.Date(2026, 9, 5, 0, 0, 0, 0, time.UTC))
	if err := draft.Validate(); err != nil {
		return domaintask.Task{}, err
	}
	// Like the Task owner (decision D8), never replace an existing Task.
	if _, exists := m.tasks[draft.TaskID]; exists {
		return domaintask.Task{}, domaintask.NewTaskExistsError(draft.TaskID)
	}
	if shared.TaskID == "" {
		shared.TaskID = draft.TaskID
	}
	m.tasks[draft.TaskID] = draft
	m.contexts[draft.TaskID] = shared
	return draft, nil
}

func (m *recordingTaskLifecycleManager) Get(_ context.Context, taskID modulecore.TaskID) (domaintask.Task, error) {
	task, ok := m.tasks[taskID]
	if !ok {
		return domaintask.Task{}, domaintask.ErrNotFound
	}
	return task, nil
}

func (m *recordingTaskLifecycleManager) Start(_ context.Context, taskID modulecore.TaskID) (domaintask.Task, error) {
	m.calls = append(m.calls, "Start")
	m.callIDs = append(m.callIDs, "Start:"+taskID.String())
	task, ok := m.tasks[taskID]
	if !ok {
		return domaintask.Task{}, domaintask.ErrNotFound
	}
	if !domaintask.CanTransition(task.Status, domaintask.StatusRunning) {
		return domaintask.Task{}, fmt.Errorf("cannot start %s from %s", taskID, task.Status)
	}
	task.Status = domaintask.StatusRunning
	m.tasks[taskID] = task
	if m.runs == nil {
		m.runs = make(map[modulecore.RunID]domaintask.Run)
	}
	startedAt := task.UpdatedAt
	if startedAt.IsZero() {
		startedAt = time.Date(2026, 9, 5, 0, 0, 0, 0, time.UTC)
	}
	for runID, run := range m.runs {
		if run.TaskID != taskID || run.Status != domaintask.RunStatusRunning {
			continue
		}
		completedAt := startedAt
		run.Status = domaintask.RunStatusInterrupted
		run.CompletedAt = &completedAt
		m.runs[runID] = run
	}
	reason := domaintask.RunStartReasonFirst
	for _, run := range m.runs {
		if run.TaskID == taskID {
			reason = domaintask.RunStartReasonExplicitRerun
			break
		}
	}
	run := lifecycleTestRun(taskID, task.Assignee, startedAt)
	run.StartReason = reason
	m.runs[run.RunID] = run
	return task, nil
}

func (m *recordingTaskLifecycleManager) Succeed(_ context.Context, taskID modulecore.TaskID, summary string) (domaintask.Task, error) {
	m.calls = append(m.calls, "Succeed")
	m.callIDs = append(m.callIDs, "Succeed:"+taskID.String())
	return m.finish(taskID, domaintask.StatusSucceeded, summary)
}

func (m *recordingTaskLifecycleManager) Cancel(_ context.Context, taskID modulecore.TaskID, summary string) (domaintask.Task, error) {
	m.calls = append(m.calls, "Cancel")
	m.callIDs = append(m.callIDs, "Cancel:"+taskID.String())
	return m.finish(taskID, domaintask.StatusCancelled, summary)
}

func (m *recordingTaskLifecycleManager) Wait(_ context.Context, taskID modulecore.TaskID, reason string) (domaintask.Task, error) {
	m.calls = append(m.calls, "Wait")
	m.callIDs = append(m.callIDs, "Wait:"+taskID.String())
	if strings.TrimSpace(reason) == "" {
		return domaintask.Task{}, errors.New("waiting reason is required")
	}
	task, ok := m.tasks[taskID]
	if !ok {
		return domaintask.Task{}, domaintask.ErrNotFound
	}
	if !domaintask.CanTransition(task.Status, domaintask.StatusWaiting) {
		return domaintask.Task{}, fmt.Errorf("cannot wait %s from %s", taskID, task.Status)
	}
	task.Status = domaintask.StatusWaiting
	task.WaitingReason = strings.TrimSpace(reason)
	m.tasks[taskID] = task
	for runID, run := range m.runs {
		if run.TaskID != taskID || run.Status != domaintask.RunStatusRunning {
			continue
		}
		closed, err := run.Close(domaintask.RunStatusWaiting, task.UpdatedAt, task.WaitingReason)
		if err != nil {
			return domaintask.Task{}, err
		}
		m.runs[runID] = closed
	}
	return task, nil
}

func (m *recordingTaskLifecycleManager) Fail(_ context.Context, taskID modulecore.TaskID, summary string, _ []string) (domaintask.Task, error) {
	m.calls = append(m.calls, "Fail")
	m.callIDs = append(m.callIDs, "Fail:"+taskID.String())
	return m.finish(taskID, domaintask.StatusFailed, summary)
}

func (m *recordingTaskLifecycleManager) finish(taskID modulecore.TaskID, status domaintask.Status, summary string) (domaintask.Task, error) {
	if m.finishErr != nil {
		return domaintask.Task{}, m.finishErr
	}
	task, ok := m.tasks[taskID]
	if !ok {
		return domaintask.Task{}, domaintask.ErrNotFound
	}
	if !domaintask.CanTransition(task.Status, status) {
		return domaintask.Task{}, fmt.Errorf("cannot finish %s from %s", taskID, task.Status)
	}
	task.Status = status
	task.Summary = summary
	m.tasks[taskID] = task
	if m.runs != nil {
		runStatus := domaintask.RunStatusSucceeded
		if status == domaintask.StatusFailed {
			runStatus = domaintask.RunStatusFailed
		} else if status == domaintask.StatusCancelled {
			runStatus = domaintask.RunStatusCancelled
		}
		completedAt := task.UpdatedAt
		for runID, run := range m.runs {
			if run.TaskID != taskID || run.Status != domaintask.RunStatusRunning {
				continue
			}
			closed, err := run.Close(runStatus, completedAt, summary)
			if err != nil {
				return domaintask.Task{}, err
			}
			m.runs[runID] = closed
		}
	}
	return task, nil
}

func (m *recordingTaskLifecycleManager) ListRuns(_ context.Context, filter domaintask.RunFilter) ([]domaintask.Run, error) {
	if filter.TaskID != "" {
		if err := filter.TaskID.Validate(); err != nil {
			return nil, err
		}
	}
	if filter.Status != "" && !domaintask.ValidRunStatus(filter.Status) {
		return nil, fmt.Errorf("invalid run status: %s", filter.Status)
	}
	items := make([]domaintask.Run, 0, len(m.runs))
	for _, run := range m.runs {
		if filter.TaskID != "" && run.TaskID != filter.TaskID {
			continue
		}
		if filter.Status != "" && run.Status != filter.Status {
			continue
		}
		items = append(items, run)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].StartedAt.Equal(items[j].StartedAt) {
			return string(items[i].RunID) < string(items[j].RunID)
		}
		return items[i].StartedAt.Before(items[j].StartedAt)
	})
	if filter.Limit > 0 && len(items) > filter.Limit {
		items = items[:filter.Limit]
	}
	return items, nil
}

func (m *recordingTaskLifecycleManager) ReadTaskRuns(ctx context.Context, ids []modulecore.TaskID) (map[modulecore.TaskID]domaintask.Task, map[modulecore.TaskID][]domaintask.Run, error) {
	tasks := make(map[modulecore.TaskID]domaintask.Task)
	runs := make(map[modulecore.TaskID][]domaintask.Run)
	for _, id := range ids {
		task, err := m.Get(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		tasks[id] = task
		runs[id], err = m.ListRuns(ctx, domaintask.RunFilter{TaskID: id})
		if err != nil {
			return nil, nil, err
		}
	}
	return tasks, runs, nil
}

func (m *recordingTaskLifecycleManager) RecordRouting(_ context.Context, taskID modulecore.TaskID, route domaintask.Route, eventID modulecore.EventID) (domaintask.Task, error) {
	m.calls = append(m.calls, "RecordRouting")
	task, ok := m.tasks[taskID]
	if !ok {
		return domaintask.Task{}, domaintask.ErrNotFound
	}
	task.Route = route
	task.RoutingEventID = eventID
	m.tasks[taskID] = task
	return task, nil
}

func (m *recordingTaskLifecycleManager) RecordAssignment(_ context.Context, taskID modulecore.TaskID, assignee string, eventID modulecore.EventID) (domaintask.Task, error) {
	m.calls = append(m.calls, "RecordAssignment")
	task, ok := m.tasks[taskID]
	if !ok {
		return domaintask.Task{}, domaintask.ErrNotFound
	}
	task.Assignee = assignee
	task.AssignmentEventID = eventID
	m.tasks[taskID] = task
	return task, nil
}

var _ TaskLifecycleManager = (*recordingTaskLifecycleManager)(nil)

type cancellationContextTaskLifecycleManager struct {
	*recordingTaskLifecycleManager
}

func (m *cancellationContextTaskLifecycleManager) Cancel(ctx context.Context, taskID modulecore.TaskID, summary string) (domaintask.Task, error) {
	if err := ctx.Err(); err != nil {
		return domaintask.Task{}, err
	}
	return m.recordingTaskLifecycleManager.Cancel(ctx, taskID, summary)
}

type recordingTaskLifecycleEventPort struct {
	events              []OrchestratorEvent
	traces              map[modulecore.TaskID]modulecore.TraceID
	turns               map[modulecore.TaskID]modulecore.TurnID
	sessions            map[modulecore.TaskID]modulecore.SessionID
	executionIdentities *eventExecutionIdentityBindings
	responses           map[modulecore.TaskID]modulecore.MessageID
	failType            string
	failErr             error
}

func newRecordingTaskLifecycleEventPort() *recordingTaskLifecycleEventPort {
	return &recordingTaskLifecycleEventPort{
		traces:              make(map[modulecore.TaskID]modulecore.TraceID),
		turns:               make(map[modulecore.TaskID]modulecore.TurnID),
		sessions:            make(map[modulecore.TaskID]modulecore.SessionID),
		executionIdentities: newEventExecutionIdentityBindings(),
		responses:           make(map[modulecore.TaskID]modulecore.MessageID),
	}
}

func (p *recordingTaskLifecycleEventPort) Publish(eventType, from, to, content, route, taskID, sessionID, channel, chatID string, causationEventID modulecore.EventID, dependencyEventIDs []modulecore.EventID) (OrchestratorEvent, error) {
	typedTaskID := modulecore.TaskID(taskID)
	boundSessionID := p.sessions[typedTaskID]
	if boundSessionID == "" {
		boundSessionID = modulecore.SessionID(sessionID)
	}
	event := OrchestratorEvent{
		EventID:            modulecore.NewEventID(),
		TraceID:            p.traces[typedTaskID],
		TurnID:             p.turns[typedTaskID],
		Type:               eventType,
		From:               from,
		To:                 to,
		Content:            content,
		Route:              route,
		TaskID:             typedTaskID,
		SessionID:          boundSessionID,
		Channel:            channel,
		ChannelAddress:     chatID,
		CausationEventID:   causationEventID,
		DependencyEventIDs: append([]modulecore.EventID(nil), dependencyEventIDs...),
	}
	if identity, ok := p.executionIdentities.Resolve(typedTaskID); ok {
		event.RunID = identity.RunID
		event.ActorKind = identity.ActorKind
		event.ActorID = identity.ActorID
	}
	p.events = append(p.events, event)
	if eventType == p.failType {
		return event, p.failErr
	}
	return event, nil
}

func (p *recordingTaskLifecycleEventPort) BindTrace(taskID string, traceID modulecore.TraceID) {
	p.traces[modulecore.TaskID(taskID)] = traceID
}

func (p *recordingTaskLifecycleEventPort) BindConversationIdentity(taskID string, turnID modulecore.TurnID, traceID modulecore.TraceID, sessionID modulecore.SessionID) {
	id := modulecore.TaskID(taskID)
	p.turns[id] = turnID
	p.traces[id] = traceID
	p.sessions[id] = sessionID
}

func (p *recordingTaskLifecycleEventPort) ReleaseTrace(taskID string) {
	delete(p.traces, modulecore.TaskID(taskID))
}

func (p *recordingTaskLifecycleEventPort) BindExecutionIdentity(taskID modulecore.TaskID, runID modulecore.RunID, actorKind, actorID string) error {
	return p.executionIdentities.Bind(taskID, runID, actorKind, actorID)
}

func (p *recordingTaskLifecycleEventPort) ReleaseExecutionIdentity(taskID modulecore.TaskID) {
	p.executionIdentities.Release(taskID)
}

func (p *recordingTaskLifecycleEventPort) BindResponseMessageID(taskID string, messageID modulecore.MessageID) {
	p.responses[modulecore.TaskID(taskID)] = messageID
}

func (p *recordingTaskLifecycleEventPort) ReleaseResponseMessageID(taskID string) {
	delete(p.responses, modulecore.TaskID(taskID))
}

var _ taskLifecycleEventPort = (*recordingTaskLifecycleEventPort)(nil)

// Separate reads can lose the admission to a pending writer between Task and
// Run. Identity binding must use the owner's existing atomic read session.
type snapshotIdentityManager struct {
	*recordingTaskLifecycleManager
	snapshotCalls int
}

func (m *snapshotIdentityManager) Get(context.Context, modulecore.TaskID) (domaintask.Task, error) {
	return domaintask.Task{}, fmt.Errorf("separate read lost admission to pending writer")
}
func (m *snapshotIdentityManager) ReadTaskRuns(_ context.Context, ids []modulecore.TaskID) (map[modulecore.TaskID]domaintask.Task, map[modulecore.TaskID][]domaintask.Run, error) {
	m.snapshotCalls++
	tasks := map[modulecore.TaskID]domaintask.Task{}
	runs := map[modulecore.TaskID][]domaintask.Run{}
	for _, id := range ids {
		tasks[id] = m.tasks[id]
		for _, r := range m.runs {
			if r.TaskID == id {
				runs[id] = append(runs[id], r)
			}
		}
	}
	return tasks, runs, nil
}
func TestTaskLifecycleBindsIdentityFromOneOwnerSnapshot(t *testing.T) {
	base := newRecordingTaskLifecycleManager()
	id := modulecore.NewTaskID()
	run := lifecycleTestRun(id, "mio", time.Now().UTC())
	base.tasks[id] = domaintask.Task{TaskID: id, Assignee: "mio"}
	base.runs[run.RunID] = run
	manager := &snapshotIdentityManager{recordingTaskLifecycleManager: base}
	activation := &taskLifecycleActivation{lifecycle: newTaskLifecycle(manager), events: newRecordingTaskLifecycleEventPort()}
	if got, err := activation.bindExecutionIdentity(context.Background(), id, "mio", false); err != nil || got != run.RunID {
		t.Fatalf("bindExecutionIdentity() = %s, %v, want %s", got, err, run.RunID)
	}
	if manager.snapshotCalls != 1 {
		t.Fatalf("snapshot calls=%d, want one", manager.snapshotCalls)
	}
}
