package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	domainagent "github.com/Nyukimin/RenCrow_CORE/internal/domain/agent"
	domainconversation "github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	domainexecution "github.com/Nyukimin/RenCrow_CORE/internal/domain/execution"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/routing"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	domaintool "github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
	"github.com/Nyukimin/RenCrow_CORE/internal/turntiming"
	modulechat "github.com/Nyukimin/RenCrow_CORE/modules/chat"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

const (
	taskLifecycleMio    = "mio"
	taskLifecycleShiro  = "shiro"
	taskLifecycleMidori = "midori"
	taskLifecycleKuro   = "kuro"
	maxTaskTitleRunes   = 160
)

var errAttachedTaskMismatch = errors.New("attached task execution mismatch")

func attachedTaskMismatchf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errAttachedTaskMismatch, fmt.Sprintf(format, args...))
}

// TaskLifecycleManager is the minimal task-manager contract required by the
// orchestrator lifecycle. Get/Wait are included so an internal resume can
// validate and preserve the canonical Task/Run boundary before execution.
type TaskLifecycleManager interface {
	Create(context.Context, domaintask.Task, domaintask.SharedRoleContext) (domaintask.Task, error)
	Get(context.Context, modulecore.TaskID) (domaintask.Task, error)
	Start(context.Context, modulecore.TaskID) (domaintask.Task, error)
	ListRuns(context.Context, domaintask.RunFilter) ([]domaintask.Run, error)
	ReadTaskRuns(context.Context, []modulecore.TaskID) (map[modulecore.TaskID]domaintask.Task, map[modulecore.TaskID][]domaintask.Run, error)
	Wait(context.Context, modulecore.TaskID, string) (domaintask.Task, error)
	Succeed(context.Context, modulecore.TaskID, string) (domaintask.Task, error)
	Fail(context.Context, modulecore.TaskID, string, []string) (domaintask.Task, error)
	Cancel(context.Context, modulecore.TaskID, string) (domaintask.Task, error)
	RecordRouting(context.Context, modulecore.TaskID, domaintask.Route, modulecore.EventID) (domaintask.Task, error)
	RecordAssignment(context.Context, modulecore.TaskID, string, modulecore.EventID) (domaintask.Task, error)
}

// taskLifecycle owns the root/child task transitions around one orchestrator
// request.  The context map is only a handoff cache between createRoot and
// prepareExecution; durable task state remains owned by TaskLifecycleManager.
type taskLifecycle struct {
	manager      TaskLifecycleManager
	mu           sync.RWMutex
	rootContexts map[modulecore.TaskID]domaintask.SharedRoleContext
}

type taskLifecycleEventPort interface {
	Publish(eventType, from, to, content, route, taskID, sessionID, channel, chatID string, causationEventID modulecore.EventID, dependencyEventIDs []modulecore.EventID) (OrchestratorEvent, error)
	BindTrace(taskID string, traceID modulecore.TraceID)
	BindConversationIdentity(taskID string, turnID modulecore.TurnID, traceID modulecore.TraceID, sessionID modulecore.SessionID)
	ReleaseTrace(taskID string)
	BindExecutionIdentity(taskID modulecore.TaskID, runID modulecore.RunID, actorKind, actorID string) error
	ReleaseExecutionIdentity(taskID modulecore.TaskID)
	BindResponseMessageID(taskID string, messageID modulecore.MessageID)
	ReleaseResponseMessageID(taskID string)
}

// taskLifecycleActivation is the single routing/assignment boundary shared by
// all ProcessMessage branches. A later real-Agent handoff reuses the original
// routing decision and adds a child task; it never invents another root.
type taskLifecycleActivation struct {
	lifecycle       *taskLifecycle
	events          taskLifecycleEventPort
	req             ProcessMessageRequest
	attachedTask    *domaintask.Task
	rootTaskID      modulecore.TaskID
	traceID         modulecore.TraceID
	routingEventID  modulecore.EventID
	route           routing.Route
	rootAssignee    string
	actorTasks      map[string]activatedTaskExecution
	cleanups        []func()
	timingActivated bool
}

type activatedTaskExecution struct {
	taskID modulecore.TaskID
	runID  modulecore.RunID
}

func newTaskLifecycleActivation(lifecycle *taskLifecycle, events taskLifecycleEventPort, req ProcessMessageRequest, attachedTask *domaintask.Task, rootAssignee string) (*taskLifecycleActivation, func()) {
	activation := &taskLifecycleActivation{
		lifecycle:    lifecycle,
		events:       events,
		req:          req,
		attachedTask: attachedTask,
		rootTaskID:   modulecore.TaskID(req.RootTaskID),
		traceID:      modulecore.TraceID(req.TraceID),
		rootAssignee: rootAssignee,
		actorTasks:   make(map[string]activatedTaskExecution),
	}
	return activation, func() {
		for index := len(activation.cleanups) - 1; index >= 0; index-- {
			activation.cleanups[index]()
		}
	}
}

func (a *taskLifecycleActivation) Activate(ctx context.Context, route routing.Route, assignee, routingContent string) (modulecore.TaskID, error) {
	recordTiming := a != nil && !a.timingActivated
	if recordTiming {
		a.timingActivated = true
		turntiming.Mark(ctx, turntiming.PointTaskActivationStarted)
		defer turntiming.Mark(ctx, turntiming.PointTaskActivationEnded)
	}
	if a == nil || a.events == nil {
		return "", fmt.Errorf("task lifecycle activation event port is unavailable")
	}
	actor, err := canonicalCoreActor(assignee)
	if err != nil {
		return "", err
	}
	if a.attachedTask != nil {
		domainRoute, err := taskRouteForOrchestratorRoute(route)
		if err != nil {
			return "", attachedTaskMismatchf("decided route is invalid: %v", err)
		}
		if a.attachedTask.TaskID != a.rootTaskID {
			return "", attachedTaskMismatchf("attached task %s does not match root task %s", a.attachedTask.TaskID, a.rootTaskID)
		}
		if a.attachedTask.Route != domainRoute {
			return "", attachedTaskMismatchf("attached task route mismatch: saved=%s decided=%s", a.attachedTask.Route, domainRoute)
		}
		savedActor, err := canonicalCoreActor(a.attachedTask.Assignee)
		if err != nil {
			return "", attachedTaskMismatchf("attached task assignee is invalid: %v", err)
		}
		if a.attachedTask.Assignee != savedActor {
			return "", attachedTaskMismatchf("attached task assignee is not canonical: saved=%q", a.attachedTask.Assignee)
		}
		if savedActor != actor {
			return "", attachedTaskMismatchf("attached task assignee mismatch: saved=%s decided=%s", savedActor, actor)
		}
	}
	if existing := a.actorTasks[actor]; existing.taskID != "" {
		return existing.taskID, nil
	}
	if a.routingEventID == "" {
		routingFrom := taskLifecycleMio
		if a.userSelectedDirectExecution(route, actor) {
			routingFrom = "user"
		}
		routingEvent, err := a.events.Publish(
			"routing.decision", routingFrom, "", routingContent,
			string(route), a.rootTaskID.String(), a.req.SessionID, a.req.Channel, a.req.ChatID, "", nil,
		)
		if err != nil {
			return "", err
		}
		if recordTiming {
			turntiming.Mark(ctx, turntiming.PointTaskRoutingEventPublished)
		}
		a.routingEventID = routingEvent.EventID
		a.route = route
	} else if route != a.route {
		return "", fmt.Errorf("task lifecycle route changed after activation: %s -> %s", a.route, route)
	}

	// A nil lifecycle is the intentionally unconfigured path. It still uses the
	// same routing publisher as configured requests, but has no durable Task.
	if a.lifecycle == nil {
		if a.attachedTask != nil {
			return "", fmt.Errorf("attached task requires configured lifecycle")
		}
		a.actorTasks[actor] = activatedTaskExecution{taskID: a.rootTaskID}
		return a.rootTaskID, nil
	}
	if a.attachedTask != nil {
		if _, err := a.lifecycle.manager.RecordRouting(ctx, a.rootTaskID, a.attachedTask.Route, a.routingEventID); err != nil {
			return "", fmt.Errorf("record attached task routing: %w", err)
		}
		assignmentFrom := taskLifecycleMio
		if a.userSelectedDirectExecution(route, actor) {
			assignmentFrom = "user"
		}
		assignmentEvent, err := a.events.Publish(
			"agent.assignment", assignmentFrom, actor, fmt.Sprintf("assigned route=%s", route),
			string(route), a.rootTaskID.String(), a.req.SessionID, a.req.Channel, a.req.ChatID, a.routingEventID, nil,
		)
		if err != nil {
			return a.rootTaskID, err
		}
		if recordTiming {
			turntiming.Mark(ctx, turntiming.PointTaskAssignmentEventPublished)
		}
		if _, err := a.lifecycle.manager.RecordAssignment(ctx, a.rootTaskID, actor, assignmentEvent.EventID); err != nil {
			return a.rootTaskID, fmt.Errorf("record attached task assignment: %w", err)
		}
		if recordTiming {
			turntiming.Mark(ctx, turntiming.PointTaskAssignmentRecorded)
		}
		runID, err := a.bindExecutionIdentity(ctx, a.rootTaskID, actor, recordTiming)
		if err != nil {
			return a.rootTaskID, err
		}
		a.actorTasks[actor] = activatedTaskExecution{taskID: a.rootTaskID, runID: runID}
		return a.rootTaskID, nil
	}

	var taskID modulecore.TaskID
	executionPrepared := false
	if len(a.actorTasks) == 0 {
		taskID, err = a.lifecycle.prepareExecutionForRootAssignee(ctx, a.rootTaskID, route, a.routingEventID, actor, a.rootAssignee)
		executionPrepared = err == nil
	} else if actor == a.rootAssignee {
		taskID = a.rootTaskID
	} else {
		taskID, err = a.lifecycle.createExecutionChildForRootAssignee(ctx, a.rootTaskID, route, a.routingEventID, actor, a.rootAssignee)
		executionPrepared = err == nil
	}
	if err != nil {
		return "", err
	}
	if recordTiming && executionPrepared {
		turntiming.Mark(ctx, turntiming.PointTaskExecutionPrepared)
	}
	if taskID != a.rootTaskID {
		a.events.BindConversationIdentity(taskID.String(), modulecore.TurnID(a.req.TurnID), a.traceID, modulecore.SessionID(a.req.SessionID))
		a.events.BindResponseMessageID(taskID.String(), modulecore.MessageID(a.req.AgentMessageID))
		childTaskID := taskID
		a.cleanups = append(a.cleanups, func() {
			a.events.ReleaseTrace(childTaskID.String())
			a.events.ReleaseResponseMessageID(childTaskID.String())
		})
	}
	assignmentFrom := a.rootAssignee
	if len(a.actorTasks) == 0 && a.userSelectedDirectExecution(route, actor) {
		assignmentFrom = "user"
	}
	assignmentEvent, err := a.events.Publish(
		"agent.assignment", assignmentFrom, actor, fmt.Sprintf("assigned route=%s", route),
		string(route), taskID.String(), a.req.SessionID, a.req.Channel, a.req.ChatID, a.routingEventID, nil,
	)
	if err != nil {
		return taskID, err
	}
	if recordTiming {
		turntiming.Mark(ctx, turntiming.PointTaskAssignmentEventPublished)
	}
	if len(a.actorTasks) == 0 {
		err = a.lifecycle.recordAssignmentAndStartWithTiming(ctx, a.rootTaskID, taskID, actor, assignmentEvent.EventID, recordTiming)
	} else {
		err = a.lifecycle.recordChildAssignmentAndStartWithTiming(ctx, taskID, actor, assignmentEvent.EventID, recordTiming)
	}
	if err != nil {
		return taskID, err
	}
	runID, err := a.bindExecutionIdentity(ctx, taskID, actor, recordTiming)
	if err != nil {
		return taskID, err
	}
	a.actorTasks[actor] = activatedTaskExecution{taskID: taskID, runID: runID}
	return taskID, nil
}

func (a *taskLifecycleActivation) userSelectedDirectExecution(route routing.Route, actor string) bool {
	if !directViewerExecutionActor(a.req, route, actor) || a.rootAssignee != actor {
		return false
	}
	if a.attachedTask != nil {
		return a.attachedTask.Assignee == actor
	}
	return true
}

func (a *taskLifecycleActivation) bindExecutionIdentity(ctx context.Context, taskID modulecore.TaskID, actor string, recordTiming bool) (modulecore.RunID, error) {
	if a == nil || a.lifecycle == nil {
		return "", nil
	}
	if err := taskID.Validate(); err != nil {
		return "", fmt.Errorf("execution task ID is invalid: %w", err)
	}
	canonicalActor, err := canonicalCoreActor(actor)
	if err != nil {
		return "", err
	}
	// Read Task and Run from one owner snapshot. Independent admitted reads
	// can otherwise race the persistence worker between identity checks.
	tasks, taskRuns, err := a.lifecycle.manager.ReadTaskRuns(ctx, []modulecore.TaskID{taskID})
	if err != nil {
		return "", fmt.Errorf("resolve execution task %s: %w", taskID, err)
	}
	task := tasks[taskID]
	if task.TaskID != taskID {
		return "", fmt.Errorf("execution task identity mismatch: got %s want %s", task.TaskID, taskID)
	}
	if domaintask.IsOwnerManagedTask(task) {
		return "", fmt.Errorf("resolve execution task %s: %w", taskID, domaintask.ErrTypedTaskRequiresOwner)
	}
	taskActor, err := canonicalCoreActor(task.Assignee)
	if err != nil {
		return "", fmt.Errorf("execution task %s assignee is invalid: %w", taskID, err)
	}
	if taskActor != canonicalActor {
		return "", fmt.Errorf("execution task %s assignee mismatch: saved=%s want=%s", taskID, taskActor, canonicalActor)
	}
	active := make([]domaintask.Run, 0, 1)
	for _, run := range taskRuns[taskID] {
		if run.Status == domaintask.RunStatusRunning {
			active = append(active, run)
		}
	}
	run, err := selectActiveTaskRun(taskID, active)
	if err != nil {
		return "", fmt.Errorf("resolve execution Run for task %s: %w", taskID, err)
	}
	if run.TaskID != taskID {
		return "", fmt.Errorf("execution Run %s belongs to task %s, want %s", run.RunID, run.TaskID, taskID)
	}
	runActor, err := canonicalCoreActor(run.Assignee)
	if err != nil {
		return "", fmt.Errorf("execution Run %s assignee is invalid: %w", run.RunID, err)
	}
	if runActor != canonicalActor {
		return "", fmt.Errorf("execution Run %s assignee mismatch: run=%s want=%s", run.RunID, runActor, canonicalActor)
	}
	if err := a.events.BindExecutionIdentity(taskID, run.RunID, canonicalExecutionActorKind, canonicalActor); err != nil {
		return "", fmt.Errorf("bind execution identity for task %s: %w", taskID, err)
	}
	if recordTiming {
		turntiming.Mark(ctx, turntiming.PointTaskIdentityBound)
	}
	boundTaskID := taskID
	a.cleanups = append(a.cleanups, func() {
		a.events.ReleaseExecutionIdentity(boundTaskID)
	})
	return run.RunID, nil
}

func newTaskLifecycle(manager TaskLifecycleManager) *taskLifecycle {
	return &taskLifecycle{
		manager:      manager,
		rootContexts: make(map[modulecore.TaskID]domaintask.SharedRoleContext),
	}
}

// activeRunForTask returns the one canonical active Run for a started Task.
// The lifecycle boundary validates the returned identity instead of trusting a
// store implementation's filter to enforce ownership.
func (l *taskLifecycle) activeRunForTask(ctx context.Context, taskID modulecore.TaskID) (domaintask.Run, error) {
	if l == nil || l.manager == nil {
		return domaintask.Run{}, fmt.Errorf("task lifecycle manager is unavailable")
	}
	if err := taskID.Validate(); err != nil {
		return domaintask.Run{}, fmt.Errorf("task ID is invalid: %w", err)
	}
	runs, err := l.manager.ListRuns(ctx, domaintask.RunFilter{TaskID: taskID, Status: domaintask.RunStatusRunning})
	if err != nil {
		return domaintask.Run{}, fmt.Errorf("list active task runs: %w", err)
	}
	return selectActiveTaskRun(taskID, runs)
}

func selectActiveTaskRun(taskID modulecore.TaskID, runs []domaintask.Run) (domaintask.Run, error) {
	if len(runs) != 1 {
		return domaintask.Run{}, fmt.Errorf("task %s must have exactly one active run, got %d", taskID, len(runs))
	}
	run := runs[0]
	if err := run.Validate(); err != nil {
		return domaintask.Run{}, fmt.Errorf("active run is invalid: %w", err)
	}
	if run.TaskID != taskID {
		return domaintask.Run{}, fmt.Errorf("active run %s belongs to task %s, want %s", run.RunID, run.TaskID, taskID)
	}
	if run.Status != domaintask.RunStatusRunning {
		return domaintask.Run{}, fmt.Errorf("run %s is not active: %s", run.RunID, run.Status)
	}
	return run, nil
}

// startRepairExecution creates and starts the supplied repair Task through the
// same durable owner used by normal message execution. Repair is an out-of-band
// entry point, but it must still publish the routing and actual-Agent
// assignment before the Task owner issues its first Run.
func (l *taskLifecycle) startRepairExecution(ctx context.Context, events taskLifecycleEventPort, req ProcessRepairRequest, route routing.Route) (domaintask.Run, error) {
	if l == nil || l.manager == nil {
		return domaintask.Run{}, fmt.Errorf("task lifecycle manager is unavailable")
	}
	if events == nil {
		return domaintask.Run{}, fmt.Errorf("task lifecycle event port is unavailable")
	}
	if err := req.TaskID.Validate(); err != nil {
		return domaintask.Run{}, fmt.Errorf("repair task ID is invalid: %w", err)
	}
	domainRoute, err := taskRouteForOrchestratorRoute(route)
	if err != nil {
		return domaintask.Run{}, fmt.Errorf("repair route is invalid: %w", err)
	}
	if _, err := l.manager.Get(ctx, req.TaskID); err == nil {
		return domaintask.Run{}, fmt.Errorf("repair task %s already exists", req.TaskID)
	} else if !errors.Is(err, domaintask.ErrNotFound) {
		return domaintask.Run{}, fmt.Errorf("check repair task %s: %w", req.TaskID, err)
	}

	draft := domaintask.Task{
		TaskID:          req.TaskID,
		Title:           boundedTaskTitle("Repair: " + req.Reason),
		Route:           domainRoute,
		OwnerID:         taskLifecycleMio,
		Status:          domaintask.StatusQueued,
		Priority:        domaintask.PriorityNormal,
		InterruptPolicy: domaintask.InterruptNotifyDoneOrBlocked,
	}
	shared := domaintask.SharedRoleContext{
		TaskID:     req.TaskID,
		UserIntent: repairTaskMessage(req),
	}
	if _, err := l.manager.Create(ctx, draft, shared); err != nil {
		// The Get above is outside the Create transaction, so a Task can appear
		// between the two. The Task owner decides inside its transaction
		// (ErrTaskExists); that refusal reads like the pre-check's. A repair is
		// a request to create a new Task, never a resend, so it is not success
		// and nothing is written to the existing Task.
		if errors.Is(err, domaintask.ErrTaskExists) {
			return domaintask.Run{}, fmt.Errorf("repair task %s already exists: %w", req.TaskID, err)
		}
		return domaintask.Run{}, fmt.Errorf("create repair task: %w", err)
	}

	failCreated := func(cause error) (domaintask.Run, error) {
		if _, failErr := l.manager.Fail(context.WithoutCancel(ctx), req.TaskID, cause.Error(), nil); failErr != nil {
			return domaintask.Run{}, errors.Join(cause, fmt.Errorf("fail repair task after startup error: %w", failErr))
		}
		return domaintask.Run{}, cause
	}

	routingEvent, err := events.Publish(
		"routing.decision", taskLifecycleMio, "",
		fmt.Sprintf("repair route=%s", route), string(route), req.TaskID.String(), req.SessionID, "viewer", "repair", "", nil,
	)
	if err != nil {
		return failCreated(fmt.Errorf("publish repair routing decision: %w", err))
	}
	if _, err := l.manager.RecordRouting(ctx, req.TaskID, domainRoute, routingEvent.EventID); err != nil {
		return failCreated(fmt.Errorf("record repair routing decision: %w", err))
	}
	assignmentEvent, err := events.Publish(
		"agent.assignment", taskLifecycleMio, taskLifecycleShiro,
		fmt.Sprintf("assigned route=%s", route), string(route), req.TaskID.String(), req.SessionID, "viewer", "repair", routingEvent.EventID, nil,
	)
	if err != nil {
		return failCreated(fmt.Errorf("publish repair Agent assignment: %w", err))
	}
	if _, err := l.manager.RecordAssignment(ctx, req.TaskID, taskLifecycleShiro, assignmentEvent.EventID); err != nil {
		return failCreated(fmt.Errorf("record repair Agent assignment: %w", err))
	}
	if _, err := l.manager.Start(ctx, req.TaskID); err != nil {
		return failCreated(fmt.Errorf("start repair Task: %w", err))
	}
	run, err := l.activeRunForTask(ctx, req.TaskID)
	if err != nil {
		return failCreated(fmt.Errorf("resolve repair Task Run: %w", err))
	}
	if run.TaskID != req.TaskID || run.Assignee != taskLifecycleShiro {
		return failCreated(fmt.Errorf("repair Run owner mismatch: task=%s run_task=%s assignee=%s", req.TaskID, run.TaskID, run.Assignee))
	}
	return run, nil
}

func (l *taskLifecycle) createRoot(ctx context.Context, req ProcessMessageRequest) (domaintask.Task, error) {
	return l.createRootForAssignee(ctx, req, taskLifecycleMio)
}

func (l *taskLifecycle) createRootForAssignee(ctx context.Context, req ProcessMessageRequest, assignee string) (domaintask.Task, error) {
	if l == nil || l.manager == nil {
		return domaintask.Task{}, fmt.Errorf("task lifecycle manager is unavailable")
	}
	owner, err := canonicalCoreActor(assignee)
	if err != nil {
		return domaintask.Task{}, fmt.Errorf("root task owner is invalid: %w", err)
	}
	rootTaskID, err := modulecore.ParseTaskID(req.RootTaskID)
	if err != nil {
		return domaintask.Task{}, fmt.Errorf("root task ID is invalid: %w", err)
	}
	userIntent := strings.TrimSpace(req.UserMessage)
	title := boundedTaskTitle(userIntent)
	if title == "" {
		return domaintask.Task{}, fmt.Errorf("user message is required for root task title")
	}
	draft := domaintask.Task{
		TaskID:   rootTaskID,
		Title:    title,
		OwnerID:  owner,
		Assignee: owner,
		Route:    domaintask.RouteGeneral,
		Status:   domaintask.StatusQueued,
		Priority: domaintask.PriorityNormal,
	}
	setValidTaskOrigins(&draft, req)
	if binding, ok := domainconversation.SessionBindingFromContext(ctx); ok &&
		binding.ValidateForPublication() == nil && binding.SessionID() == draft.OriginSessionID {
		provenance, err := domaintask.NewOriginPublicationProvenance(binding)
		if err != nil {
			return domaintask.Task{}, fmt.Errorf("bind root Task to resolved Session publication: %w", err)
		}
		draft.OriginPublication = &provenance
	}
	shared := domaintask.SharedRoleContext{
		TaskID:     rootTaskID,
		UserIntent: userIntent,
	}
	created, err := l.manager.Create(ctx, draft, shared)
	if err != nil {
		return domaintask.Task{}, fmt.Errorf("create root task: %w", err)
	}
	l.mu.Lock()
	if l.rootContexts == nil {
		l.rootContexts = make(map[modulecore.TaskID]domaintask.SharedRoleContext)
	}
	l.rootContexts[rootTaskID] = cloneSharedRoleContext(shared, rootTaskID)
	l.mu.Unlock()
	return created, nil
}

// attachExisting validates the exact Task/Run pair supplied by an internal
// queue-resume handoff.  It deliberately does not create a Task or start a
// Run: the caller is continuing the already-running canonical execution.
func (l *taskLifecycle) attachExisting(ctx context.Context, req ProcessMessageRequest) (domaintask.Task, error) {
	if l == nil || l.manager == nil {
		return domaintask.Task{}, fmt.Errorf("task lifecycle manager is unavailable")
	}
	rootTaskID, err := modulecore.ParseTaskID(req.RootTaskID)
	if err != nil {
		return domaintask.Task{}, fmt.Errorf("attached root task ID is invalid: %w", err)
	}
	if err := req.CanonicalRunID.Validate(); err != nil {
		return domaintask.Task{}, fmt.Errorf("attached run ID is invalid: %w", err)
	}
	task, err := l.manager.Get(ctx, rootTaskID)
	if err != nil {
		return domaintask.Task{}, fmt.Errorf("get attached task: %w", err)
	}
	if task.TaskID != rootTaskID {
		return domaintask.Task{}, fmt.Errorf("attached task identity mismatch: got %s want %s", task.TaskID, rootTaskID)
	}
	if err := task.Validate(); err != nil {
		return domaintask.Task{}, fmt.Errorf("attached task is invalid: %w", err)
	}
	if task.Status != domaintask.StatusRunning {
		return domaintask.Task{}, fmt.Errorf("attached task %s is not running: %s", rootTaskID, task.Status)
	}
	run, err := l.activeRunForTask(ctx, rootTaskID)
	if err != nil {
		return domaintask.Task{}, err
	}
	if run.RunID != req.CanonicalRunID {
		return domaintask.Task{}, fmt.Errorf("attached run mismatch: active=%s requested=%s", run.RunID, req.CanonicalRunID)
	}
	return task, nil
}

func (l *taskLifecycle) prepareExecution(ctx context.Context, rootTaskID modulecore.TaskID, route routing.Route, routingEventID modulecore.EventID, assignee string) (modulecore.TaskID, error) {
	return l.prepareExecutionForRootAssignee(ctx, rootTaskID, route, routingEventID, assignee, taskLifecycleMio)
}

func (l *taskLifecycle) prepareExecutionForRootAssignee(ctx context.Context, rootTaskID modulecore.TaskID, route routing.Route, routingEventID modulecore.EventID, assignee, rootAssignee string) (modulecore.TaskID, error) {
	if l == nil || l.manager == nil {
		return "", fmt.Errorf("task lifecycle manager is unavailable")
	}
	if err := rootTaskID.Validate(); err != nil {
		return "", fmt.Errorf("root task ID is invalid: %w", err)
	}
	domainRoute, err := taskRouteForOrchestratorRoute(route)
	if err != nil {
		return "", err
	}
	actor, err := canonicalCoreActor(assignee)
	if err != nil {
		return "", err
	}
	if _, err := l.manager.RecordRouting(ctx, rootTaskID, domainRoute, routingEventID); err != nil {
		return "", fmt.Errorf("record root task routing: %w", err)
	}
	canonicalRootAssignee, err := canonicalCoreActor(rootAssignee)
	if err != nil {
		return "", fmt.Errorf("root task owner is invalid: %w", err)
	}
	if actor == canonicalRootAssignee {
		return rootTaskID, nil
	}
	return l.createExecutionChildForRootAssignee(ctx, rootTaskID, route, routingEventID, actor, canonicalRootAssignee)
}

func (l *taskLifecycle) createExecutionChild(ctx context.Context, rootTaskID modulecore.TaskID, route routing.Route, routingEventID modulecore.EventID, assignee string) (modulecore.TaskID, error) {
	return l.createExecutionChildForRootAssignee(ctx, rootTaskID, route, routingEventID, assignee, taskLifecycleMio)
}

func (l *taskLifecycle) createExecutionChildForRootAssignee(ctx context.Context, rootTaskID modulecore.TaskID, route routing.Route, routingEventID modulecore.EventID, assignee, rootAssignee string) (modulecore.TaskID, error) {
	if l == nil || l.manager == nil {
		return "", fmt.Errorf("task lifecycle manager is unavailable")
	}
	if err := rootTaskID.Validate(); err != nil {
		return "", fmt.Errorf("root task ID is invalid: %w", err)
	}
	domainRoute, err := taskRouteForOrchestratorRoute(route)
	if err != nil {
		return "", err
	}
	actor, err := canonicalCoreActor(assignee)
	if err != nil {
		return "", err
	}
	owner, err := canonicalCoreActor(rootAssignee)
	if err != nil {
		return "", fmt.Errorf("root task owner is invalid: %w", err)
	}
	if actor == owner {
		return rootTaskID, nil
	}
	parent, err := l.manager.Get(ctx, rootTaskID)
	if err != nil {
		return "", fmt.Errorf("load parent task scope: %w", err)
	}
	childTaskID := modulecore.NewTaskID()
	child := domaintask.Task{
		TaskID:         childTaskID,
		Title:          fmt.Sprintf("%s execution", string(route)),
		Route:          domainRoute,
		RoutingEventID: routingEventID,
		OwnerID:        owner,
		Assignee:       actor,
		Status:         domaintask.StatusQueued,
		Priority:       domaintask.PriorityNormal,
		ParentTaskID:   rootTaskID,
		ModuleID:       parent.ModuleID,
		ModuleRoot:     parent.ModuleRoot,
		ReadOnly:       parent.ReadOnly,
	}
	shared := l.sharedContextForRoot(rootTaskID, childTaskID)
	if _, err := l.manager.Create(ctx, child, shared); err != nil {
		return "", fmt.Errorf("create execution task: %w", err)
	}
	return childTaskID, nil
}

func (l *taskLifecycle) recordChildAssignmentAndStart(ctx context.Context, taskID modulecore.TaskID, assignee string, assignmentEventID modulecore.EventID) error {
	return l.recordChildAssignmentAndStartWithTiming(ctx, taskID, assignee, assignmentEventID, true)
}

func (l *taskLifecycle) recordChildAssignmentAndStartWithTiming(ctx context.Context, taskID modulecore.TaskID, assignee string, assignmentEventID modulecore.EventID, recordTiming bool) error {
	if l == nil || l.manager == nil {
		return fmt.Errorf("task lifecycle manager is unavailable")
	}
	actor, err := canonicalCoreActor(assignee)
	if err != nil {
		return err
	}
	if _, err := l.manager.RecordAssignment(ctx, taskID, actor, assignmentEventID); err != nil {
		return fmt.Errorf("record task assignment: %w", err)
	}
	if recordTiming {
		turntiming.Mark(ctx, turntiming.PointTaskAssignmentRecorded)
	}
	if _, err := l.manager.Start(ctx, taskID); err != nil {
		return fmt.Errorf("start execution task: %w", err)
	}
	if recordTiming {
		turntiming.Mark(ctx, turntiming.PointTaskExecutionRunStarted)
	}
	return nil
}

func (l *taskLifecycle) recordAssignmentAndStart(ctx context.Context, rootTaskID, executionTaskID modulecore.TaskID, assignee string, assignmentEventID modulecore.EventID) error {
	return l.recordAssignmentAndStartWithTiming(ctx, rootTaskID, executionTaskID, assignee, assignmentEventID, true)
}

func (l *taskLifecycle) recordAssignmentAndStartWithTiming(ctx context.Context, rootTaskID, executionTaskID modulecore.TaskID, assignee string, assignmentEventID modulecore.EventID, recordTiming bool) error {
	if l == nil || l.manager == nil {
		return fmt.Errorf("task lifecycle manager is unavailable")
	}
	actor, err := canonicalCoreActor(assignee)
	if err != nil {
		return err
	}
	if _, err := l.manager.RecordAssignment(ctx, executionTaskID, actor, assignmentEventID); err != nil {
		return fmt.Errorf("record task assignment: %w", err)
	}
	if recordTiming {
		turntiming.Mark(ctx, turntiming.PointTaskAssignmentRecorded)
	}
	if _, err := l.manager.Start(ctx, rootTaskID); err != nil {
		return fmt.Errorf("start root task: %w", err)
	}
	if recordTiming {
		turntiming.Mark(ctx, turntiming.PointTaskRootRunStarted)
	}
	if executionTaskID == rootTaskID {
		return nil
	}
	if _, err := l.manager.Start(ctx, executionTaskID); err != nil {
		return fmt.Errorf("start execution task: %w", err)
	}
	if recordTiming {
		turntiming.Mark(ctx, turntiming.PointTaskExecutionRunStarted)
	}
	return nil
}

// finish records the terminal state for the execution task and then its root.
// The caller owns the original execution error; this method only returns a
// task-manager error encountered while recording the terminal state.
func (l *taskLifecycle) finish(ctx context.Context, rootTaskID, executionTaskID modulecore.TaskID, response string, executionErr error) error {
	if l == nil {
		return fmt.Errorf("task lifecycle manager is unavailable")
	}
	defer l.deleteRootContext(rootTaskID)
	if l.manager == nil {
		return fmt.Errorf("task lifecycle manager is unavailable")
	}
	var firstErr error
	if executionErr == nil {
		closed, err := l.finishResearchResult(ctx, executionTaskID, "", "")
		if err != nil {
			return err
		}
		if closed {
			return l.propagateResearchTaskOutcome(ctx, rootTaskID, executionTaskID)
		}
		if executionTaskID != rootTaskID {
			if _, err := l.manager.Succeed(ctx, executionTaskID, response); err != nil {
				firstErr = fmt.Errorf("succeed execution task: %w", err)
			}
		}
		if _, err := l.manager.Succeed(ctx, rootTaskID, response); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("succeed root task: %w", err)
		}
		return firstErr
	}
	if errors.Is(executionErr, domainagent.ErrNativeCodingOutcomeUnknown) {
		// The Harness may have accepted the delegation and kept running. Preserve
		// the owner Task/Run as active so a retry cannot create a second execution.
		return nil
	}
	var incompleteResearch *domainagent.WebResearchIncompleteError
	if errors.As(executionErr, &incompleteResearch) && incompleteResearch.Result.RunID != "" {
		closed, closeErr := l.finishResearchResult(ctx, executionTaskID, incompleteResearch.Result.RunID, incompleteResearch.Result.Status)
		if closeErr != nil {
			return closeErr
		}
		if closed {
			return l.propagateResearchTaskOutcome(ctx, rootTaskID, executionTaskID)
		}
	}

	summary := strings.TrimSpace(executionErr.Error())
	if nativeCodingWasCancelled(executionErr) {
		terminalContext := context.WithoutCancel(ctx)
		if executionTaskID != rootTaskID {
			if _, err := l.manager.Cancel(terminalContext, executionTaskID, summary); err != nil {
				firstErr = fmt.Errorf("cancel execution task: %w", err)
			}
		}
		if _, err := l.manager.Cancel(terminalContext, rootTaskID, summary); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("cancel root task: %w", err)
		}
		return firstErr
	}
	executionTask, err := l.manager.Get(ctx, executionTaskID)
	if err != nil {
		return fmt.Errorf("get execution task before failure: %w", err)
	}
	if executionTask.Status == domaintask.StatusWaiting {
		waitingReason := strings.TrimSpace(executionTask.WaitingReason)
		if waitingReason == "" {
			return fmt.Errorf("waiting execution task %s has no waiting reason", executionTaskID)
		}
		if executionTaskID != rootTaskID {
			rootTask, getErr := l.manager.Get(ctx, rootTaskID)
			if getErr != nil {
				return fmt.Errorf("get root task while preserving wait: %w", getErr)
			}
			if rootTask.Status == domaintask.StatusRunning {
				if _, waitErr := l.manager.Wait(ctx, rootTaskID, waitingReason); waitErr != nil {
					return fmt.Errorf("wait root task after execution pause: %w", waitErr)
				}
			}
		}
		return nil
	}
	if executionTaskID != rootTaskID {
		if _, err := l.manager.Fail(ctx, executionTaskID, summary, nil); err != nil {
			firstErr = fmt.Errorf("fail execution task: %w", err)
		}
	}
	if _, err := l.manager.Fail(ctx, rootTaskID, summary, nil); err != nil && firstErr == nil {
		firstErr = fmt.Errorf("fail root task: %w", err)
	}
	return firstErr
}

// finishResearchResult closes the current generic Agent Task to the exact
// durable Research projection after ToolLoop has completed its action attempt.
func (l *taskLifecycle) finishResearchResult(ctx context.Context, taskID modulecore.TaskID, expectedResearchRunID, expectedResearchStatus string) (bool, error) {
	task, err := l.manager.Get(ctx, taskID)
	if err != nil {
		if errors.Is(err, domaintask.ErrTypedTaskRequiresOwner) || errors.Is(err, domaintask.ErrNotFound) {
			return false, nil
		}
		return false, fmt.Errorf("get Task before Research result finalization: %w", err)
	}
	if task.ResearchResult == nil {
		return false, nil
	}
	run, err := l.activeRunForTask(ctx, taskID)
	if err != nil {
		return false, fmt.Errorf("read active Run for Research result finalization: %w", err)
	}
	result := *task.ResearchResult
	if result.ExecutionRunID != run.RunID ||
		(expectedResearchRunID != "" && result.ResearchRunID != expectedResearchRunID) ||
		(expectedResearchStatus != "" && result.Status != expectedResearchStatus) {
		return false, nil
	}
	if result.ActorID != task.Assignee || result.ActorID != run.Assignee {
		return false, fmt.Errorf("Research result actor does not match the active Task/Run")
	}
	if err := result.Validate(task); err != nil {
		return false, fmt.Errorf("Research Task receipt is invalid: %w", err)
	}
	summary := result.TaskSummary()
	switch result.Status {
	case "succeeded":
		return false, nil
	case "waiting_input":
		if _, err := l.manager.Wait(ctx, taskID, "research manual seed required"); err != nil {
			return true, fmt.Errorf("wait Task for Research input: %w", err)
		}
	case "partial", "failed":
		if _, err := l.manager.Fail(ctx, taskID, summary, []string{"review_research_missing_outputs"}); err != nil {
			return true, fmt.Errorf("fail Task for non-success Research result: %w", err)
		}
	case "cancelled":
		if _, err := l.manager.Cancel(ctx, taskID, summary); err != nil {
			return true, fmt.Errorf("cancel Task for cancelled Research result: %w", err)
		}
	default:
		return true, fmt.Errorf("Research result status %q is not terminal", result.Status)
	}
	return true, nil
}

func (l *taskLifecycle) propagateResearchTaskOutcome(ctx context.Context, rootTaskID, executionTaskID modulecore.TaskID) error {
	if rootTaskID == executionTaskID {
		return nil
	}
	executionTask, err := l.manager.Get(ctx, executionTaskID)
	if err != nil {
		return fmt.Errorf("read closed Research child Task: %w", err)
	}
	if executionTask.ResearchResult == nil {
		return fmt.Errorf("closed Research child Task has no typed result")
	}
	rootTask, err := l.manager.Get(ctx, rootTaskID)
	if err != nil {
		return fmt.Errorf("read root Task after Research child: %w", err)
	}
	if rootTask.Status != domaintask.StatusRunning {
		return nil
	}
	summary := executionTask.ResearchResult.TaskSummary()
	switch executionTask.Status {
	case domaintask.StatusWaiting:
		if _, err := l.manager.Wait(ctx, rootTaskID, executionTask.WaitingReason); err != nil {
			return fmt.Errorf("wait root Task after Research child: %w", err)
		}
	case domaintask.StatusFailed:
		if _, err := l.manager.Fail(ctx, rootTaskID, summary, []string{"review_research_missing_outputs"}); err != nil {
			return fmt.Errorf("fail root Task after Research child: %w", err)
		}
	case domaintask.StatusCancelled:
		if _, err := l.manager.Cancel(ctx, rootTaskID, summary); err != nil {
			return fmt.Errorf("cancel root Task after Research child: %w", err)
		}
	default:
		return fmt.Errorf("Research child Task closed with unexpected status %q", executionTask.Status)
	}
	return nil
}

func nativeCodingWasCancelled(err error) bool {
	var codingErr *domainagent.NativeCodingError
	return errors.As(err, &codingErr) && codingErr.Result.Status == domainagent.NativeRunCancelled
}

// actualCoreActorForRoute maps an orchestrator route to a real CORE Agent.
// It accepts only CORE identities; models, coders, providers, and runtimes are
// deliberately not representable as an assignee.
func actualCoreActorForRoute(route routing.Route, viewerRecipient string) (string, error) {
	switch route {
	case routing.RouteCHAT:
		recipient, err := modulechat.NormalizeViewerRecipient(viewerRecipient)
		if err != nil {
			return "", fmt.Errorf("invalid Viewer recipient: %w", err)
		}
		return canonicalCoreActor(string(recipient))
	case routing.RoutePLAN, routing.RouteRESEARCH:
		return taskLifecycleMio, nil
	case routing.RouteOPS, routing.RouteCODE, routing.RouteCODE1, routing.RouteCODE2, routing.RouteCODE3, routing.RouteCODE4:
		return taskLifecycleShiro, nil
	case routing.RouteWILD:
		return taskLifecycleMidori, nil
	case routing.RouteANALYZE:
		return taskLifecycleKuro, nil
	default:
		return "", fmt.Errorf("unsupported orchestrator route %q", route)
	}
}

// bindRouteExecutionContext binds the owner-selected Task/Run identity and
// derives the exact Agent scope for one route. A trusted parent scope carries
// its request and delegated public/user privileges forward; internal access is
// granted only to the OPS route.
func bindRouteExecutionContext(ctx context.Context, input domainconversation.TurnInput, route routing.Route, taskID modulecore.TaskID, runID modulecore.RunID) (context.Context, error) {
	actor, err := actualCoreActorForRoute(route, input.ViewerRecipient())
	if err != nil {
		return nil, fmt.Errorf("resolve route actor: %w", err)
	}
	ctx, err = domainexecution.WithIdentity(ctx, taskID, runID, input.TraceID())
	if err != nil {
		return nil, fmt.Errorf("bind route execution identity: %w", err)
	}

	var requestID string
	if parent, found := domaintool.ToolExecutionScopeFromContext(ctx); found {
		if err := parent.Validate(); err != nil {
			return nil, fmt.Errorf("validate parent route scope: %w", err)
		}
		requestID = parent.RequestID
	} else {
		requestID = string(modulecore.NewRequestID())
	}

	role := "agent"
	purpose := strings.ToLower(string(route))
	grantInternal := false
	if route == routing.RouteOPS {
		role = "worker"
		purpose = "ops"
		grantInternal = true
	}
	bound, err := domaintool.DeriveAgentToolExecutionScope(ctx, requestID, actor, role, purpose, grantInternal)
	if err != nil {
		return nil, fmt.Errorf("bind route Agent scope: %w", err)
	}
	if _, verified := domaintool.AuthenticatedHTTPUserScopeFromContext(bound); verified {
		if _, found := domaintool.OriginalUserMessageFromContext(bound); !found {
			bound = domaintool.WithOriginalUserMessage(bound, input.MessageText())
		}
	}
	return bound, nil
}

func actualCoreActorForRequest(route routing.Route, req ProcessMessageRequest) (string, error) {
	return actualCoreActorForRoute(route, req.To)
}

func taskRouteForOrchestratorRoute(route routing.Route) (domaintask.Route, error) {
	converted := domaintask.Route(route)
	if !domaintask.ValidRoute(converted) {
		return "", fmt.Errorf("unsupported orchestrator route %q", route)
	}
	return converted, nil
}

func canonicalCoreActor(raw string) (string, error) {
	actor := strings.ToLower(strings.TrimSpace(raw))
	switch actor {
	case taskLifecycleMio, taskLifecycleShiro, taskLifecycleMidori, taskLifecycleKuro:
		return actor, nil
	default:
		return "", fmt.Errorf("unsupported CORE task assignee %q", raw)
	}
}

func boundedTaskTitle(value string) string {
	runes := []rune(strings.TrimSpace(value))
	if len(runes) > maxTaskTitleRunes {
		runes = runes[:maxTaskTitleRunes]
	}
	return string(runes)
}

func setValidTaskOrigins(task *domaintask.Task, req ProcessMessageRequest) {
	if task == nil {
		return
	}
	if value := modulecore.SessionID(strings.TrimSpace(req.SessionID)); value != "" && value.Validate() == nil {
		task.OriginSessionID = value
	}
	if value := modulecore.TurnID(strings.TrimSpace(req.TurnID)); value != "" && value.Validate() == nil {
		task.OriginTurnID = value
	}
	if value := modulecore.MessageID(strings.TrimSpace(req.MessageID)); value != "" && value.Validate() == nil {
		task.OriginMessageID = value
	}
}

func (l *taskLifecycle) sharedContextForRoot(rootTaskID, childTaskID modulecore.TaskID) domaintask.SharedRoleContext {
	l.mu.RLock()
	shared, ok := l.rootContexts[rootTaskID]
	l.mu.RUnlock()
	if !ok {
		return domaintask.SharedRoleContext{TaskID: childTaskID}
	}
	return cloneSharedRoleContext(shared, childTaskID)
}

func (l *taskLifecycle) deleteRootContext(rootTaskID modulecore.TaskID) {
	if l == nil {
		return
	}
	l.mu.Lock()
	delete(l.rootContexts, rootTaskID)
	l.mu.Unlock()
}

func cloneSharedRoleContext(shared domaintask.SharedRoleContext, taskID modulecore.TaskID) domaintask.SharedRoleContext {
	shared.TaskID = taskID
	shared.RelevantFiles = append([]string(nil), shared.RelevantFiles...)
	shared.Decisions = append([]string(nil), shared.Decisions...)
	shared.Constraints = append([]string(nil), shared.Constraints...)
	shared.Artifacts = append([]string(nil), shared.Artifacts...)
	return shared
}
