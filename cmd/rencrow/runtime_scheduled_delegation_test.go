package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/conversationruntime"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/taskmanager"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/agent"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/eventstore"
	taskpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/task"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

func TestRuntimeScheduledDelegationWaitsForRecipientSlotAndCompletesExactWork(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	baseEvents, err := eventstore.NewSQLiteStore(filepath.Join(t.TempDir(), "events.sqlite"))
	if err != nil {
		t.Fatalf("open EventStore: %v", err)
	}
	t.Cleanup(func() {
		if err := baseEvents.Close(); err != nil {
			t.Errorf("close EventStore: %v", err)
		}
	})
	events := &scheduledDelegationClaimCountingStore{SQLiteStore: baseEvents}

	taskStore, err := taskpersistence.NewJSONLStore(filepath.Join(t.TempDir(), "tasks"))
	if err != nil {
		t.Fatalf("open Task store: %v", err)
	}
	t.Cleanup(func() {
		if err := taskStore.Close(); err != nil {
			t.Errorf("close Task store: %v", err)
		}
	})
	tasks := taskmanager.New(taskStore, taskmanager.DefaultParallelLimits())

	fixture := seedResponseFirstClarification(t, baseEvents)
	now := time.Now().UTC()
	fixture.readback.OccurredAt = now
	fixture.readback.Readback = conversation.ReadbackEnvelope{
		DelegationID:               fixture.readback.DelegationID,
		Revision:                   fixture.readback.Revision,
		Sender:                     "shiro",
		SchemaVersion:              "agent.readback.v1",
		Status:                     conversation.ReadbackStatusAccepted,
		UnderstoodGoal:             "Deploy the service safely",
		AcknowledgedConstraintKeys: []string{"staging_only"},
		ExpectedOutput:             "A concise deployment report",
		Text:                       "I understand and accept the staging only assignment.",
	}
	accepted, err := baseEvents.AcceptReadback(ctx, fixture.readback)
	if err != nil {
		t.Fatalf("AcceptReadback(accepted handoff): %v", err)
	}
	if accepted.Status != conversation.ReadbackStatusAccepted || !accepted.TaskStartQueued || accepted.ControlTurn != nil ||
		accepted.OriginTurnID == "" || accepted.SessionID != fixture.sessionID || accepted.DelegationID != fixture.readback.DelegationID {
		t.Fatalf("accepted readback = %+v; want the Mio-origin Shiro acceptance and a durable Task-start item", accepted)
	}

	handoff := scheduledDelegationHandoffFromStore(t, ctx, baseEvents, accepted.OriginTurnID)
	if handoff.FromActor != "mio" || handoff.ToActor != "shiro" || handoff.OriginTurnID != accepted.OriginTurnID ||
		handoff.DelegationID != accepted.DelegationID || handoff.SessionID != accepted.SessionID {
		t.Fatalf("durable origin handoff = %+v; want Mio -> Shiro with accepted origin IDs %+v", handoff, accepted)
	}
	startPeek, found, err := baseEvents.PeekDelegatedWork(ctx, "shiro", conversationruntime.StartDelegatedTaskWorkKind, now)
	if err != nil || !found || startPeek.WorkID == "" || startPeek.FollowOnWorkID == "" {
		t.Fatalf("PeekDelegatedWork(start) = %+v, found=%t err=%v; want the accepted start and its exact follow-on WorkID", startPeek, found, err)
	}
	if execute, found, err := baseEvents.PeekDelegatedWork(ctx, "shiro", conversationruntime.ExecuteDelegatedTaskWorkKind, now); err != nil || found {
		t.Fatalf("pre-admission execute work = %+v, found=%t err=%v; want no child execution before Task admission", execute, found, err)
	}

	mioTask, _, err := tasks.CreateAndStartRun(ctx, domaintask.Task{
		OwnerID: responseFirstTestOwnerID, Assignee: "mio", Route: domaintask.RouteGeneral,
		Title: "Mio keeps the original foreground Task running",
	}, domaintask.SharedRoleContext{})
	if err != nil {
		t.Fatalf("create running Mio current Task: %v", err)
	}
	shiroPrior, err := tasks.CreateCurrentActivity(ctx, domaintask.Task{
		OwnerID: responseFirstTestOwnerID, Assignee: "shiro", Route: domaintask.RouteGeneral,
		Title: "Shiro current passive activity",
	}, domaintask.ActivityMetadata{
		Kind: domaintask.ActivityKindEvaluating, Label: "Waiting for the next activity", Phase: "evaluating", Passive: true,
		Participants: []domaintask.ActivityParticipant{{ActorID: "shiro"}},
	})
	if err != nil {
		t.Fatalf("create running Shiro passive current Task: %v", err)
	}
	assertScheduledDelegationCurrentTasks(t, ctx, tasks, map[string]modulecore.TaskID{
		"mio": mioTask.TaskID, "shiro": shiroPrior.TaskID,
	})
	initialTasks, err := tasks.List(ctx, domaintask.Filter{Limit: 20})
	if err != nil || len(initialTasks) != 2 {
		t.Fatalf("initial Tasks = %+v, err=%v; want only Mio's parent and Shiro's passive current Task", initialTasks, err)
	}
	initialRuns, err := tasks.ListRuns(ctx, domaintask.RunFilter{})
	if err != nil || len(initialRuns) != 1 || initialRuns[0].TaskID != mioTask.TaskID || initialRuns[0].Status != domaintask.RunStatusRunning {
		t.Fatalf("initial Runs = %+v, err=%v; want only Mio's running foreground Run", initialRuns, err)
	}

	provider := &responseFirstTaskReportProvider{directOnly: true}
	worker := &scheduledDelegationMetadataWorker{
		started: make(chan scheduledDelegationWorkerCall, 1), release: make(chan struct{}),
	}
	runtime, err := newResponseFirstConversationRuntime(
		events, agent.NewMioAgent(nil, nil, nil, nil, nil, nil), provider,
		newResponseFirstTestPublisher(), responseFirstTestOwnerID,
		responseFirstReadbackWiring{Assignees: map[string]agent.ReadbackAssigneeConfig{
			"shiro": {Provider: provider, SystemPrompt: "Trusted Shiro test prompt"},
		}},
	)
	if err != nil {
		t.Fatalf("build response-first runtime: %v", err)
	}
	allowResponseFirstTestReservations(runtime)
	if err := runtime.configureTaskReport(tasks, []string{"shiro"}, worker, nil); err != nil {
		t.Fatalf("configure production Task/report runtime: %v", err)
	}
	runtime.heartbeatDelegation = true

	var shiroDiscoveries atomic.Int32
	privateSource := func(sourceCtx context.Context, actor string) (agentheartbeat.Work, bool, error) {
		work, found, err := runtime.scheduledDelegatedWork(sourceCtx, actor)
		if actor == "shiro" {
			shiroDiscoveries.Add(1)
		}
		return work, found, err
	}
	heartbeat := agentheartbeat.New([]string{"mio", "shiro"}, agentheartbeat.Sources{Private: privateSource}, nil)
	releaseShiro, err := heartbeat.Acquire(ctx, "shiro", domaintask.PriorityHigh)
	if err != nil {
		t.Fatalf("hold Shiro foreground slot: %v", err)
	}
	startCtx, stopHeartbeat := context.WithCancel(context.Background())
	started := make(chan error, 1)
	go func() { started <- heartbeat.Start(startCtx) }()
	t.Cleanup(func() {
		worker.releaseWorker()
		releaseShiro()
		stopHeartbeat()
		select {
		case startErr := <-started:
			if startErr != nil {
				t.Errorf("stop heartbeat scheduler: %v", startErr)
			}
		case <-time.After(3 * time.Second):
			t.Error("heartbeat scheduler did not stop")
		}
	})
	waitForScheduledDelegationHeartbeat(t, heartbeat, "shiro", "running", agentheartbeat.ActivityKindForeground)

	// The recipient's foreground slot is occupied during two scheduler ticks.
	// Discovery does not claim the accepted work, and no delegated Task or Run appears.
	heartbeat.Tick(ctx)
	heartbeat.Tick(ctx)
	if shiroDiscoveries.Load() != 0 {
		t.Fatalf("Shiro private discovery calls while foreground slot is held = %d; want zero", shiroDiscoveries.Load())
	}
	retained, found, err := baseEvents.PeekDelegatedWork(ctx, "shiro", conversationruntime.StartDelegatedTaskWorkKind, time.Now().UTC())
	if err != nil || !found || retained.WorkID != startPeek.WorkID || retained.FollowOnWorkID != startPeek.FollowOnWorkID {
		t.Fatalf("accepted start Work after occupied-slot ticks = %+v, found=%t err=%v; want the same unclaimed work and follow-on", retained, found, err)
	}
	assertScheduledDelegationCurrentTasks(t, ctx, tasks, map[string]modulecore.TaskID{
		"mio": mioTask.TaskID, "shiro": shiroPrior.TaskID,
	})
	busyTasks, err := tasks.List(ctx, domaintask.Filter{Limit: 20})
	if err != nil || len(busyTasks) != 2 {
		t.Fatalf("Tasks while Shiro is occupied = %+v, err=%v; want no delegated child Task", busyTasks, err)
	}
	busyRuns, err := tasks.ListRuns(ctx, domaintask.RunFilter{})
	if err != nil || len(busyRuns) != 1 || busyRuns[0].TaskID != mioTask.TaskID {
		t.Fatalf("Runs while Shiro is occupied = %+v, err=%v; want no delegated child Run", busyRuns, err)
	}
	select {
	case call := <-worker.started:
		t.Fatalf("metadata worker started while Shiro was occupied: %+v", call)
	default:
	}
	if got := scheduledDelegationProviderCalls(provider); got != 0 {
		t.Fatalf("provider calls while Shiro is occupied = %d; want zero", got)
	}

	releaseShiro()
	heartbeat.Tick(ctx)
	var workerCall scheduledDelegationWorkerCall
	select {
	case workerCall = <-worker.started:
	case <-ctx.Done():
		t.Fatalf("selected delegated Work did not reach the metadata worker: %v", ctx.Err())
	}
	if len(workerCall.capabilities) != 0 {
		t.Fatalf("simulated delegated worker capabilities = %v; want none", workerCall.capabilities)
	}
	waitForScheduledDelegationHeartbeat(t, heartbeat, "shiro", "running", agentheartbeat.ActivityKindPrivate)

	childTasks := scheduledDelegationTasks(t, ctx, tasks, accepted.OriginTurnID)
	if len(childTasks) != 1 {
		t.Fatalf("delegated child Tasks after exact start claim = %+v; want one", childTasks)
	}
	child := childTasks[0]
	if child.Assignee != "shiro" || child.OwnerID != responseFirstTestOwnerID || child.Status != domaintask.StatusRunning ||
		child.OriginSessionID != accepted.SessionID || child.OriginTurnID != accepted.OriginTurnID || child.OriginMessageID == "" {
		t.Fatalf("selected child Task = %+v; want running Shiro Task bound to the accepted Mio origin", child)
	}
	childRuns, err := tasks.ListRuns(ctx, domaintask.RunFilter{TaskID: child.TaskID})
	if err != nil || len(childRuns) != 1 || childRuns[0].Assignee != "shiro" || childRuns[0].Status != domaintask.RunStatusRunning {
		t.Fatalf("selected child Runs = %+v, err=%v; want one running Shiro Run", childRuns, err)
	}
	assertScheduledDelegationCurrentTasks(t, ctx, tasks, map[string]modulecore.TaskID{
		"mio": mioTask.TaskID, "shiro": child.TaskID,
	})
	if got := scheduledDelegationProviderCalls(provider); got != 0 {
		t.Fatalf("provider calls during the simulated child Run = %d; want zero", got)
	}
	assertScheduledDelegationClaims(t, events, startPeek.WorkID, startPeek.FollowOnWorkID)

	worker.releaseWorker()
	waitForScheduledDelegationCompletion(t, ctx, tasks, child.TaskID)
	completedChild, err := tasks.Get(ctx, child.TaskID)
	if err != nil || completedChild.Status != domaintask.StatusSucceeded {
		t.Fatalf("completed delegated child Task = %+v, err=%v; want succeeded", completedChild, err)
	}
	completedRuns, err := tasks.ListRuns(ctx, domaintask.RunFilter{TaskID: child.TaskID})
	if err != nil || len(completedRuns) != 1 || completedRuns[0].RunID != childRuns[0].RunID || completedRuns[0].Status != domaintask.RunStatusSucceeded {
		t.Fatalf("completed delegated child Runs = %+v, err=%v; want the same successful Run", completedRuns, err)
	}
	pendingReports, err := tasks.ListPendingReports(ctx)
	if err != nil || len(pendingReports) != 1 || pendingReports[0].TaskID != child.TaskID ||
		pendingReports[0].RunID != completedRuns[0].RunID || pendingReports[0].TrustedSender != "shiro" {
		t.Fatalf("pending delegated reports = %+v, err=%v; want one Shiro report bound to the exact child Task/Run", pendingReports, err)
	}
	postCompletion := assertScheduledDelegationCurrentTasks(t, ctx, tasks, map[string]modulecore.TaskID{"mio": mioTask.TaskID})
	shiroCurrent := postCompletion["shiro"].Task
	if shiroCurrent.TaskID == child.TaskID || shiroCurrent.Status != domaintask.StatusRunning || shiroCurrent.Activity == nil ||
		shiroCurrent.Activity.Kind != domaintask.ActivityKindEvaluating || !shiroCurrent.Activity.Passive {
		t.Fatalf("Shiro current Task after child completion = %+v; want one running passive successor", shiroCurrent)
	}

	delivery, err := runtime.reportDelivery.DeliverOne(ctx)
	if err != nil || !delivery.Delivered || delivery.ReportID != pendingReports[0].ReportID || delivery.AcceptedTurn.State != "accepted" {
		t.Fatalf("DeliverOne(report) = %+v, err=%v; want one durable accepted report turn", delivery, err)
	}
	reportEvent := delivery.AcceptedTurn.InputEvent
	if reportEvent.EventType != "conversation.agent_report" || reportEvent.ActorKind != "agent" || reportEvent.ActorID != "shiro" ||
		reportEvent.SessionID != accepted.SessionID || reportEvent.RequestID != accepted.DelegationID ||
		reportEvent.TaskID != child.TaskID || reportEvent.RunID != completedRuns[0].RunID ||
		reportEvent.Payload["trusted_sender"] != "shiro" || reportEvent.Payload["from"] != "shiro" || reportEvent.Payload["to"] != "mio" ||
		reportEvent.Payload["origin_turn_id"] != string(accepted.OriginTurnID) ||
		reportEvent.Payload["origin_message_id"] != string(child.OriginMessageID) {
		t.Fatalf("accepted report event = %+v; want Shiro -> Mio bound to the original handoff and exact Task/Run", reportEvent)
	}
	if delivered, err := tasks.ListPendingReports(ctx); err != nil || len(delivered) != 0 {
		t.Fatalf("pending reports after durable delivery = %+v, err=%v; want none", delivered, err)
	}

	// A later tick sees no eligible work. The exact start/execute leases, child
	// Task/Run, and metadata-only worker invocation must not be duplicated.
	priorDiscoveries := shiroDiscoveries.Load()
	heartbeat.Tick(ctx)
	waitForScheduledDelegationDiscoveryCount(t, &shiroDiscoveries, priorDiscoveries+1)
	if _, found, err := baseEvents.PeekDelegatedWork(ctx, "shiro", conversationruntime.StartDelegatedTaskWorkKind, time.Now().UTC()); err != nil || found {
		t.Fatalf("start work after report delivery found=%t err=%v; want completed", found, err)
	}
	if _, found, err := baseEvents.PeekDelegatedWork(ctx, "shiro", conversationruntime.ExecuteDelegatedTaskWorkKind, time.Now().UTC()); err != nil || found {
		t.Fatalf("execute work after report delivery found=%t err=%v; want completed", found, err)
	}
	assertScheduledDelegationClaims(t, events, startPeek.WorkID, startPeek.FollowOnWorkID)
	finalTasks, err := tasks.List(ctx, domaintask.Filter{Limit: 20})
	if err != nil || len(finalTasks) != 4 {
		t.Fatalf("final Tasks = %+v, err=%v; want Mio parent, prior Shiro passive, one child, and one successor", finalTasks, err)
	}
	finalChildTasks := scheduledDelegationTasks(t, ctx, tasks, accepted.OriginTurnID)
	if len(finalChildTasks) != 1 || finalChildTasks[0].TaskID != child.TaskID || worker.calls.Load() != 1 {
		t.Fatalf("final delegated Tasks=%+v metadata worker calls=%d; want the same single child and one simulated execution", finalChildTasks, worker.calls.Load())
	}
	if got := scheduledDelegationProviderCalls(provider); got != 0 {
		t.Fatalf("final provider calls = %d; want zero provider/model workload", got)
	}
	assertScheduledDelegationCurrentTasks(t, ctx, tasks, map[string]modulecore.TaskID{"mio": mioTask.TaskID})
}

type scheduledDelegationClaimCountingStore struct {
	*eventstore.SQLiteStore
	mu     sync.Mutex
	claims []eventstore.WorkClaimInput
}

func (s *scheduledDelegationClaimCountingStore) ClaimWork(ctx context.Context, input eventstore.WorkClaimInput) ([]eventstore.LeasedWorkItem, error) {
	s.mu.Lock()
	s.claims = append(s.claims, input)
	s.mu.Unlock()
	return s.SQLiteStore.ClaimWork(ctx, input)
}

func (s *scheduledDelegationClaimCountingStore) claimSnapshot() []eventstore.WorkClaimInput {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]eventstore.WorkClaimInput(nil), s.claims...)
}

type scheduledDelegationWorkerCall struct {
	text         string
	capabilities []string
}

// This metadata-only stand-in pauses at the worker boundary and returns fixed
// synthetic text. It does not call a provider, network service, or real job.
type scheduledDelegationMetadataWorker struct {
	started     chan scheduledDelegationWorkerCall
	release     chan struct{}
	calls       atomic.Int32
	releaseOnce sync.Once
}

func (w *scheduledDelegationMetadataWorker) ExecutePrivateWork(ctx context.Context, input conversation.TurnInput, capabilities []string) (string, error) {
	if calls := w.calls.Add(1); calls != 1 {
		return "", errors.New("scheduled delegation test worker was called more than once")
	}
	call := scheduledDelegationWorkerCall{text: input.MessageText(), capabilities: append([]string(nil), capabilities...)}
	select {
	case w.started <- call:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	select {
	case <-w.release:
		return "[simulated test result] Shiro's accepted assignment is complete.", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (w *scheduledDelegationMetadataWorker) releaseWorker() {
	w.releaseOnce.Do(func() { close(w.release) })
}

func scheduledDelegationHandoffFromStore(t *testing.T, ctx context.Context, store *eventstore.SQLiteStore, originTurnID modulecore.TurnID) conversation.HandoffEnvelope {
	t.Helper()
	batch, found, err := store.LoadCommittedOutcome(ctx, originTurnID)
	if err != nil || !found || batch.TurnID != originTurnID {
		t.Fatalf("LoadCommittedOutcome(origin) found=%t turn=%s err=%v", found, batch.TurnID, err)
	}
	for _, event := range batch.Events {
		if event.EventType != "conversation.delegation_context" {
			continue
		}
		value, ok := event.Payload["handoff"]
		if !ok {
			t.Fatal("persisted delegation context has no HandoffEnvelope")
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatalf("marshal persisted handoff: %v", err)
		}
		var handoff conversation.HandoffEnvelope
		if err := json.Unmarshal(encoded, &handoff); err != nil {
			t.Fatalf("decode persisted handoff: %v", err)
		}
		return handoff
	}
	t.Fatal("persisted origin turn has no delegation context")
	return conversation.HandoffEnvelope{}
}

func assertScheduledDelegationCurrentTasks(t *testing.T, ctx context.Context, tasks *taskmanager.Manager, expected map[string]modulecore.TaskID) map[string]domaintask.CurrentActivitySnapshot {
	t.Helper()
	actors := []string{"mio", "shiro"}
	current, err := tasks.SnapshotCurrentActivities(ctx, actors)
	if err != nil {
		t.Fatalf("SnapshotCurrentActivities(%v): %v", actors, err)
	}
	if len(current) != len(actors) {
		t.Fatalf("current activity count = %d, want one per actor: %+v", len(current), current)
	}
	for _, actor := range actors {
		snapshot, found := current[actor]
		if !found || snapshot.Task.Status != domaintask.StatusRunning || snapshot.Task.TaskID == "" {
			t.Fatalf("%s current activity = %+v, found=%t; want exactly one persisted running Task", actor, snapshot, found)
		}
		if want := expected[actor]; want != "" && snapshot.Task.TaskID != want {
			t.Fatalf("%s current TaskID = %s, want %s", actor, snapshot.Task.TaskID, want)
		}
	}
	return current
}

func scheduledDelegationTasks(t *testing.T, ctx context.Context, tasks *taskmanager.Manager, originTurnID modulecore.TurnID) []domaintask.Task {
	t.Helper()
	all, err := tasks.List(ctx, domaintask.Filter{Limit: 50})
	if err != nil {
		t.Fatalf("TaskManager.List(): %v", err)
	}
	selected := make([]domaintask.Task, 0, 1)
	for _, task := range all {
		if task.OriginTurnID == originTurnID {
			selected = append(selected, task)
		}
	}
	return selected
}

func scheduledDelegationProviderCalls(provider *responseFirstTaskReportProvider) int {
	return provider.delegateCalls + provider.readbackCalls + provider.reportReplyCalls
}

func assertScheduledDelegationClaims(t *testing.T, store *scheduledDelegationClaimCountingStore, startWorkID, executeWorkID string) {
	t.Helper()
	claims := store.claimSnapshot()
	var starts, executions []eventstore.WorkClaimInput
	for _, claim := range claims {
		switch claim.Kind {
		case conversationruntime.StartDelegatedTaskWorkKind:
			starts = append(starts, claim)
		case conversationruntime.ExecuteDelegatedTaskWorkKind:
			executions = append(executions, claim)
		default:
			t.Errorf("unexpected EventStore ClaimWork kind = %q", claim.Kind)
		}
	}
	if len(starts) != 1 || starts[0].Assignee != "shiro" || starts[0].WorkID != startWorkID || starts[0].Limit != 1 {
		t.Fatalf("delegated start claims = %+v; want exactly one Shiro claim for %q with limit 1", starts, startWorkID)
	}
	if len(executions) != 1 || executions[0].Assignee != "shiro" || executions[0].WorkID != executeWorkID || executions[0].Limit != 1 {
		t.Fatalf("delegated execution claims = %+v; want exactly one Shiro claim for follow-on %q with limit 1", executions, executeWorkID)
	}
}

func waitForScheduledDelegationHeartbeat(t *testing.T, scheduler *agentheartbeat.Scheduler, actor, state string, kind agentheartbeat.ActivityKind) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		activities, ready := scheduler.LivingSnapshot(context.Background(), nil)
		if ready {
			for _, activity := range activities {
				if activity.ActorID == actor && activity.State == state && activity.ActivityKind == string(kind) {
					return
				}
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	activities, ready := scheduler.LivingSnapshot(context.Background(), nil)
	t.Fatalf("heartbeat activity for %s did not reach state=%s kind=%s (ready=%t activities=%+v)", actor, state, kind, ready, activities)
}

func waitForScheduledDelegationCompletion(t *testing.T, ctx context.Context, tasks *taskmanager.Manager, taskID modulecore.TaskID) {
	t.Helper()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		task, err := tasks.Get(ctx, taskID)
		if err != nil {
			t.Fatalf("get delegated Task while waiting for completion: %v", err)
		}
		reports, err := tasks.ListPendingReports(ctx)
		if err != nil {
			t.Fatalf("ListPendingReports(): %v", err)
		}
		if task.Status == domaintask.StatusSucceeded && len(reports) == 1 && reports[0].TaskID == taskID {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("delegated Task/report did not complete: task=%+v reports=%+v err=%v", task, reports, ctx.Err())
		case <-ticker.C:
		}
	}
}

func waitForScheduledDelegationDiscoveryCount(t *testing.T, count *atomic.Int32, want int32) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer deadline.Stop()
	defer ticker.Stop()
	for count.Load() < want {
		select {
		case <-deadline.C:
			t.Fatalf("Shiro discovery calls = %d; want at least %d", count.Load(), want)
		case <-ticker.C:
		}
	}
}

var _ conversationruntime.DelegatedPrivateWorker = (*scheduledDelegationMetadataWorker)(nil)
