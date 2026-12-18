package orchestrator

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	appstore "github.com/Nyukimin/RenCrow_CORE/internal/application/durablestore"
	domainagent "github.com/Nyukimin/RenCrow_CORE/internal/domain/agent"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	domaindci "github.com/Nyukimin/RenCrow_CORE/internal/domain/dci"
	domainstore "github.com/Nyukimin/RenCrow_CORE/internal/domain/durablestore"
	domainllm "github.com/Nyukimin/RenCrow_CORE/internal/domain/llm"
	domainnews "github.com/Nyukimin/RenCrow_CORE/internal/domain/newsbrief"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/routing"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/session"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/transport"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

func TestConfiguredMessageOrchestratorLifecycleUsesRootForMio(t *testing.T) {
	rootID := modulecore.NewTaskID()
	traceID := modulecore.NewTraceID()
	manager := newRecordingTaskLifecycleManager()
	mio := &lifecycleMioAgent{
		decision: routing.NewDecision(routing.RouteCHAT, 1, "chat"),
		response: "mio response",
	}
	orch := NewMessageOrchestrator(newLifecycleSessionRepository(), mio, &lifecycleShiroAgent{}, nil, nil, nil, nil, nil)
	orch.SetTaskLifecycleManager(manager)
	listener := &lifecycleEventListener{}
	orch.SetEventListener(listener)

	resp, err := orch.ProcessMessage(context.Background(), ProcessMessageRequest{
		RootTaskID:  string(rootID),
		TraceID:     string(traceID),
		SessionID:   newMockCanonicalSessionID("viewer", "viewer-user"),
		Channel:     "viewer",
		ChatID:      "viewer-user",
		To:          "MIO",
		UserMessage: "answer normally",
	})
	if err != nil {
		t.Fatalf("ProcessMessage: %v", err)
	}
	if resp.TaskID != rootID.String() || resp.RootTaskID != rootID.String() || resp.TraceID != string(traceID) {
		t.Fatalf("response identity = %#v", resp)
	}
	if string(manager.tasks[rootID].Status) != "succeeded" {
		t.Fatalf("root task = %#v", manager.tasks[rootID])
	}
	if got, want := manager.calls, []string{"Create", "RecordRouting", "RecordAssignment", "Start", "Succeed"}; !equalStrings(got, want) {
		t.Fatalf("lifecycle calls = %#v, want %#v", got, want)
	}
	routingEvent := lifecycleProcessEvent(listener.events, "routing.decision")
	assignmentEvent := lifecycleProcessEvent(listener.events, "agent.assignment")
	if routingEvent.TaskID != rootID || assignmentEvent.TaskID != rootID || assignmentEvent.To != "mio" || assignmentEvent.CausationEventID != routingEvent.EventID {
		t.Fatalf("route/assignment events = %#v / %#v", routingEvent, assignmentEvent)
	}
	if routingEvent.TraceID != traceID || assignmentEvent.TraceID != traceID {
		t.Fatalf("event traces = %q / %q, want %q", routingEvent.TraceID, assignmentEvent.TraceID, traceID)
	}
}

func TestConfiguredOrchestratorsUseSelectedViewerAgentAsRoot(t *testing.T) {
	for _, orchestratorKind := range []string{"message", "distributed"} {
		for _, actor := range []string{taskLifecycleShiro, taskLifecycleKuro, taskLifecycleMidori} {
			t.Run(orchestratorKind+"/"+actor, func(t *testing.T) {
				rootID := modulecore.NewTaskID()
				traceID := modulecore.NewTraceID()
				manager := newRecordingTaskLifecycleManager()
				mio := &lifecycleMioAgent{response: "unused Mio response"}
				selected := &lifecycleSelectedChatAgent{response: actor + " response"}
				listener := &lifecycleEventListener{}

				var process func(context.Context, ProcessMessageRequest) (ProcessMessageResponse, error)
				switch orchestratorKind {
				case "message":
					orch := NewMessageOrchestrator(newLifecycleSessionRepository(), mio, nil, nil, nil, nil, nil, nil)
					orch.SetTaskLifecycleManager(manager)
					orch.SetEventListener(listener)
					orch.SetShiroChatAgent(selected)
					orch.SetWildAgent(selected)
					orch.SetHeavyAgent(selected)
					process = orch.ProcessMessage
				case "distributed":
					router := transport.NewMessageRouter()
					defer router.Stop()
					orch := NewDistributedOrchestrator(newLifecycleSessionRepository(), mio, router, session.NewCentralMemory(), nil)
					orch.SetTaskLifecycleManager(manager)
					orch.SetEventListener(listener)
					orch.SetShiroChatAgent(selected)
					orch.SetWildAgent(selected)
					orch.SetHeavyAgent(selected)
					process = orch.ProcessMessage
				}

				resp, err := process(context.Background(), ProcessMessageRequest{
					RootTaskID: string(rootID), TraceID: string(traceID), SessionID: newMockCanonicalSessionID("viewer", "viewer-user"),
					Channel: "viewer", ChatID: "viewer-user", To: actor, UserMessage: "hello directly",
				})
				if err != nil {
					t.Fatalf("ProcessMessage: %v", err)
				}
				if resp.TaskID != rootID.String() || resp.RootTaskID != rootID.String() || resp.TraceID != string(traceID) {
					t.Fatalf("response identity = %#v", resp)
				}
				if err := modulecore.SessionID(resp.SessionID).Validate(); err != nil {
					t.Fatalf("response session ID %q is not canonical: %v", resp.SessionID, err)
				}
				if len(manager.tasks) != 1 {
					t.Fatalf("created tasks = %#v, want one root and no child", manager.tasks)
				}
				root := manager.tasks[rootID]
				if root.OwnerID != actor || root.Assignee != actor || root.Status != domaintask.StatusSucceeded {
					t.Fatalf("root task = %#v, want owner/assignee %s and success", root, actor)
				}
				if got, want := manager.calls, []string{"Create", "RecordRouting", "RecordAssignment", "Start", "Succeed"}; !equalStrings(got, want) {
					t.Fatalf("lifecycle calls = %#v, want %#v", got, want)
				}

				var rootRuns []domaintask.Run
				for _, run := range manager.runs {
					if run.TaskID == rootID {
						rootRuns = append(rootRuns, run)
					}
				}
				if len(rootRuns) != 1 || rootRuns[0].Assignee != actor || rootRuns[0].Status != domaintask.RunStatusSucceeded {
					t.Fatalf("root runs = %#v, want one succeeded Run assigned to %s", rootRuns, actor)
				}
				if mio.decideCalls != 0 || mio.chatCalls != 0 || selected.calls != 1 {
					t.Fatalf("agent calls: Mio route=%d chat=%d selected=%d", mio.decideCalls, mio.chatCalls, selected.calls)
				}
				if selected.observation.TaskID != rootID || selected.observation.TraceID != string(traceID) ||
					selected.observation.SessionID != resp.SessionID || selected.observation.Initiator != actor {
					t.Fatalf("direct execution observation = %+v", selected.observation)
				}

				routingEvent := lifecycleProcessEvent(listener.events, "routing.decision")
				assignmentEvent := lifecycleProcessEvent(listener.events, "agent.assignment")
				responseEvent := lifecycleAssignmentResponseEvent(listener.events, actor)
				if routingEvent.From != "user" || routingEvent.TaskID != rootID || routingEvent.Route != string(routing.RouteCHAT) || routingEvent.TraceID != traceID {
					t.Fatalf("routing event = %#v", routingEvent)
				}
				if assignmentEvent.From != "user" || assignmentEvent.To != actor || assignmentEvent.TaskID != rootID ||
					assignmentEvent.CausationEventID != routingEvent.EventID || assignmentEvent.TraceID != traceID {
					t.Fatalf("assignment event = %#v", assignmentEvent)
				}
				if root.RoutingEventID != routingEvent.EventID || root.AssignmentEventID != assignmentEvent.EventID {
					t.Fatalf("root event references = routing:%s assignment:%s", root.RoutingEventID, root.AssignmentEventID)
				}
				if responseEvent.From != actor || responseEvent.TaskID != rootID || responseEvent.TraceID != traceID ||
					responseEvent.RunID != rootRuns[0].RunID {
					t.Fatalf("response event = %#v, want root task/run trace", responseEvent)
				}
			})
		}
	}
}

func TestConfiguredOrchestratorsResumeSelectedAgentRunWithoutReassignmentOrRestart(t *testing.T) {
	for _, orchestratorKind := range []string{"message", "distributed"} {
		for _, actor := range []string{taskLifecycleShiro, taskLifecycleKuro, taskLifecycleMidori} {
			t.Run(orchestratorKind+"/"+actor, func(t *testing.T) {
				rootID := modulecore.NewTaskID()
				traceID := modulecore.NewTraceID()
				manager := newRecordingTaskLifecycleManager()
				run := seedRunningTask(manager, rootID, domaintask.RouteCHAT, actor)
				task := manager.tasks[rootID]
				task.OwnerID = actor
				manager.tasks[rootID] = task
				mio := &lifecycleMioAgent{response: "unused Mio response"}
				selected := &lifecycleSelectedChatAgent{response: actor + " resumed response"}
				listener := &lifecycleEventListener{}

				var process func(context.Context, ProcessMessageRequest) (ProcessMessageResponse, error)
				switch orchestratorKind {
				case "message":
					orch := NewMessageOrchestrator(newLifecycleSessionRepository(), mio, nil, nil, nil, nil, nil, nil)
					orch.SetTaskLifecycleManager(manager)
					orch.SetEventListener(listener)
					orch.SetShiroChatAgent(selected)
					orch.SetWildAgent(selected)
					orch.SetHeavyAgent(selected)
					process = orch.ProcessMessage
				case "distributed":
					router := transport.NewMessageRouter()
					defer router.Stop()
					orch := NewDistributedOrchestrator(newLifecycleSessionRepository(), mio, router, session.NewCentralMemory(), nil)
					orch.SetTaskLifecycleManager(manager)
					orch.SetEventListener(listener)
					orch.SetShiroChatAgent(selected)
					orch.SetWildAgent(selected)
					orch.SetHeavyAgent(selected)
					process = orch.ProcessMessage
				}

				resp, err := process(context.Background(), ProcessMessageRequest{
					RootTaskID: rootID.String(), CanonicalRunID: run.RunID, TraceID: string(traceID),
					SessionID: newMockCanonicalSessionID("viewer", "viewer-user"), Channel: "viewer", ChatID: "viewer-user",
					To: actor, UserMessage: "continue this task",
				})
				if err != nil {
					t.Fatalf("ProcessMessage: %v", err)
				}
				if resp.TaskID != rootID.String() || resp.RootTaskID != rootID.String() || resp.TraceID != string(traceID) {
					t.Fatalf("response identity = %#v", resp)
				}
				if err := modulecore.SessionID(resp.SessionID).Validate(); err != nil {
					t.Fatalf("resumed response session ID %q is not canonical: %v", resp.SessionID, err)
				}
				if len(manager.tasks) != 1 || len(manager.runs) != 1 {
					t.Fatalf("tasks/runs = %d/%d, want one existing pair", len(manager.tasks), len(manager.runs))
				}
				if got, want := manager.calls, []string{"RecordRouting", "RecordAssignment", "Succeed"}; !equalStrings(got, want) {
					t.Fatalf("resume lifecycle calls = %#v, want %#v", got, want)
				}
				resumedTask := manager.tasks[rootID]
				resumedRun := manager.runs[run.RunID]
				if resumedTask.OwnerID != actor || resumedTask.Assignee != actor || resumedTask.TaskID != rootID ||
					resumedRun.TaskID != rootID || resumedRun.RunID != run.RunID || resumedRun.Assignee != actor ||
					resumedRun.Status != domaintask.RunStatusSucceeded {
					t.Fatalf("resumed task/run = %#v / %#v", resumedTask, resumedRun)
				}
				if mio.decideCalls != 0 || mio.chatCalls != 0 || selected.calls != 1 {
					t.Fatalf("agent calls: Mio route=%d chat=%d selected=%d", mio.decideCalls, mio.chatCalls, selected.calls)
				}
				if selected.observation.TaskID != rootID || selected.observation.TraceID != string(traceID) ||
					selected.observation.SessionID != resp.SessionID || selected.observation.Initiator != actor {
					t.Fatalf("resumed execution observation = %+v", selected.observation)
				}
				responseEvent := lifecycleAssignmentResponseEvent(listener.events, actor)
				routingEvent := lifecycleProcessEvent(listener.events, "routing.decision")
				assignmentEvent := lifecycleProcessEvent(listener.events, "agent.assignment")
				if routingEvent.From != "user" || routingEvent.TaskID != rootID || routingEvent.TraceID != traceID {
					t.Fatalf("resumed routing event = %#v", routingEvent)
				}
				if assignmentEvent.From != "user" || assignmentEvent.To != actor || assignmentEvent.TaskID != rootID ||
					assignmentEvent.CausationEventID != routingEvent.EventID || assignmentEvent.TraceID != traceID {
					t.Fatalf("resumed assignment event = %#v", assignmentEvent)
				}
				if responseEvent.TaskID != rootID || responseEvent.TraceID != traceID || responseEvent.RunID != run.RunID {
					t.Fatalf("resumed response event = %#v", responseEvent)
				}
			})
		}
	}
}

func TestDirectViewerRootAssigneePreservesSpecialAndNonViewerOwnership(t *testing.T) {
	storageWorkflow := appstore.NewService(nil, nil, nil)
	unknownWorkflow := lifecycleDurableWorkflow{}
	triggeredDCI := &lifecycleDCISearcher{trigger: true}
	tests := []struct {
		name     string
		req      ProcessMessageRequest
		workflow DurableStoreWorkflow
		dci      DCISearcher
		want     string
	}{
		{
			name: "plain selected Viewer chat",
			req:  ProcessMessageRequest{Channel: "viewer", To: "shiro", UserMessage: "hello"},
			want: taskLifecycleShiro,
		},
		{
			name: "slash command precedence",
			req:  ProcessMessageRequest{Channel: "viewer", To: "shiro", UserMessage: "/status"},
		},
		{
			name: "daily brief remains Mio owned",
			req:  ProcessMessageRequest{Channel: "viewer", To: "shiro", UserMessage: "今朝のニュースを教えて"},
		},
		{
			name: "explicit DCI remains specialized",
			req:  ProcessMessageRequest{Channel: "viewer", To: "shiro", UserMessage: "find recent evidence"},
			dci:  triggeredDCI,
		},
		{
			name:     "matched durable-store intent remains specialized",
			req:      ProcessMessageRequest{Channel: "viewer", To: "shiro", UserMessage: "ゲームDBを実装して"},
			workflow: storageWorkflow,
		},
		{
			name:     "unmatched durable-store preflight allows direct chat",
			req:      ProcessMessageRequest{Channel: "viewer", To: "shiro", UserMessage: "hello"},
			workflow: storageWorkflow,
			want:     taskLifecycleShiro,
		},
		{
			name:     "external reply plus receipt confirmation allows direct chat",
			req:      ProcessMessageRequest{Channel: "viewer", To: "kuro", UserMessage: "Kuro自身のBOARD MCPで本文を確認して同じスレッドに返信してください。成功時はツールの保存レシートにあるmessage_idを返してください。"},
			workflow: storageWorkflow,
			want:     taskLifecycleKuro,
		},
		{
			name:     "unknown durable workflow preserves legacy root",
			req:      ProcessMessageRequest{Channel: "viewer", To: "shiro", UserMessage: "hello"},
			workflow: unknownWorkflow,
		},
		{
			name: "default Mio recipient remains automatic",
			req:  ProcessMessageRequest{Channel: "viewer", To: "mio", UserMessage: "hello"},
		},
		{
			name: "non-Viewer channel remains automatic",
			req:  ProcessMessageRequest{Channel: "line", To: "shiro", UserMessage: "hello"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, direct := directViewerRootAssignee(test.req, test.workflow, test.dci)
			if test.want == "" {
				if direct {
					t.Fatalf("root assignee = %q, want legacy Mio ownership", got)
				}
				return
			}
			if !direct || got != test.want {
				t.Fatalf("root assignee = %q direct=%v, want %q", got, direct, test.want)
			}
		})
	}
}

func TestDirectShiroRootKeepsOwnerForLaterActualKuroAndMioHandoffs(t *testing.T) {
	ctx := context.Background()
	rootID := modulecore.NewTaskID()
	traceID := modulecore.NewTraceID()
	turnID := modulecore.NewTurnID()
	req := ProcessMessageRequest{
		RootTaskID: string(rootID), TurnID: string(turnID), TraceID: string(traceID), SessionID: newMockCanonicalSessionID("viewer", "viewer-user"),
		Channel: "viewer", ChatID: "viewer-user", To: taskLifecycleShiro, UserMessage: "hello directly",
	}
	manager := newRecordingTaskLifecycleManager()
	lifecycle := newTaskLifecycle(manager)
	if _, err := lifecycle.createRootForAssignee(ctx, req, taskLifecycleShiro); err != nil {
		t.Fatalf("create direct root: %v", err)
	}
	events := newRecordingTaskLifecycleEventPort()
	events.BindConversationIdentity(rootID.String(), turnID, traceID, modulecore.SessionID(req.SessionID))
	activation, cleanup := newTaskLifecycleActivation(lifecycle, events, req, nil, taskLifecycleShiro)
	defer cleanup()

	if taskID, err := activation.Activate(ctx, routing.RouteCHAT, taskLifecycleShiro, "user-selected Shiro"); err != nil || taskID != rootID {
		t.Fatalf("initial Shiro activation = %s, %v", taskID, err)
	}
	kuroTaskID, err := activation.Activate(ctx, routing.RouteCHAT, taskLifecycleKuro, "Shiro delegated to Kuro")
	if err != nil {
		t.Fatalf("Kuro handoff: %v", err)
	}
	mioTaskID, err := activation.Activate(ctx, routing.RouteCHAT, taskLifecycleMio, "Shiro delegated to Mio")
	if err != nil {
		t.Fatalf("Mio handoff: %v", err)
	}
	if kuroTaskID == rootID || mioTaskID == rootID || kuroTaskID == mioTaskID {
		t.Fatalf("handoff task IDs = root:%s Kuro:%s Mio:%s", rootID, kuroTaskID, mioTaskID)
	}
	final, err := events.Publish("agent.response", taskLifecycleMio, "user", "done", "CHAT", mioTaskID.String(), req.SessionID, req.Channel, req.ChatID, "", nil)
	if err != nil {
		t.Fatalf("child public final: %v", err)
	}
	if final.TaskID != mioTaskID || final.TurnID != turnID || final.TraceID != traceID || final.SessionID != modulecore.SessionID(req.SessionID) {
		t.Fatalf("child public final identity = task:%s turn:%s trace:%s session:%s", final.TaskID, final.TurnID, final.TraceID, final.SessionID)
	}
	root := manager.tasks[rootID]
	if root.OwnerID != taskLifecycleShiro || root.Assignee != taskLifecycleShiro {
		t.Fatalf("direct root ownership changed: %#v", root)
	}
	if len(manager.tasks) != 3 || len(manager.runs) != 3 {
		t.Fatalf("tasks/runs = %d/%d, want root plus two real handoff executions", len(manager.tasks), len(manager.runs))
	}
	for taskID, actor := range map[modulecore.TaskID]string{kuroTaskID: taskLifecycleKuro, mioTaskID: taskLifecycleMio} {
		child := manager.tasks[taskID]
		if child.ParentTaskID != rootID || child.OwnerID != taskLifecycleShiro || child.Assignee != actor || child.Status != domaintask.StatusRunning {
			t.Fatalf("handoff child for %s = %#v", actor, child)
		}
		var childRuns []domaintask.Run
		for _, run := range manager.runs {
			if run.TaskID == taskID {
				childRuns = append(childRuns, run)
			}
		}
		if len(childRuns) != 1 || childRuns[0].Assignee != actor || childRuns[0].Status != domaintask.RunStatusRunning {
			t.Fatalf("handoff runs for %s = %#v", actor, childRuns)
		}
	}
	routingEvent := lifecycleProcessEvent(events.events, "routing.decision")
	initialAssignment := lifecycleAssignmentEvent(events.events, taskLifecycleShiro)
	kuroAssignment := lifecycleAssignmentEvent(events.events, taskLifecycleKuro)
	mioAssignment := lifecycleAssignmentEvent(events.events, taskLifecycleMio)
	if routingEvent.From != "user" || routingEvent.TaskID != rootID || routingEvent.TraceID != traceID {
		t.Fatalf("direct routing event = %#v", routingEvent)
	}
	if initialAssignment.From != "user" || initialAssignment.TaskID != rootID ||
		kuroAssignment.From != taskLifecycleShiro || kuroAssignment.TaskID != kuroTaskID ||
		mioAssignment.From != taskLifecycleShiro || mioAssignment.TaskID != mioTaskID {
		t.Fatalf("assignments = initial:%#v Kuro:%#v Mio:%#v", initialAssignment, kuroAssignment, mioAssignment)
	}
	for _, assignment := range []OrchestratorEvent{initialAssignment, kuroAssignment, mioAssignment} {
		if assignment.CausationEventID != routingEvent.EventID || assignment.TraceID != traceID {
			t.Fatalf("handoff assignment lost route/trace correlation: %#v", assignment)
		}
	}
}

func TestConfiguredMessageOrchestratorResumesExactExistingRun(t *testing.T) {
	rootID := modulecore.NewTaskID()
	manager := newRecordingTaskLifecycleManager()
	run := seedRunningTask(manager, rootID, domaintask.RouteCHAT, taskLifecycleMio)
	mio := &lifecycleMioAgent{
		decision: routing.NewDecision(routing.RouteCHAT, 1, "resume"),
		response: "resumed response",
	}
	orch := NewMessageOrchestrator(newLifecycleSessionRepository(), mio, &lifecycleShiroAgent{}, nil, nil, nil, nil, nil)
	orch.SetTaskLifecycleManager(manager)

	resp, err := orch.ProcessMessage(context.Background(), ProcessMessageRequest{
		RootTaskID:     rootID.String(),
		CanonicalRunID: run.RunID,
		SessionID:      newMockCanonicalSessionID("viewer", "viewer-user"),
		Channel:        "viewer",
		ChatID:         "viewer-user",
		To:             "MIO",
		UserMessage:    "resume exact task",
	})
	if err != nil {
		t.Fatalf("ProcessMessage: %v", err)
	}
	if resp.TaskID != rootID.String() {
		t.Fatalf("response task = %s, want %s", resp.TaskID, rootID)
	}
	if got, want := manager.calls, []string{"RecordRouting", "RecordAssignment", "Succeed"}; !equalStrings(got, want) {
		t.Fatalf("lifecycle calls = %#v, want %#v", got, want)
	}
	for _, call := range manager.calls {
		if call == "Create" || call == "Start" {
			t.Fatalf("resume created or started lifecycle state: %#v", manager.calls)
		}
	}
	resumedRun := manager.runs[run.RunID]
	if resumedRun.TaskID != rootID || resumedRun.Status != domaintask.RunStatusSucceeded || resumedRun.CompletedAt == nil {
		t.Fatalf("resumed run = %#v", resumedRun)
	}
}

func TestConfiguredMessageOrchestratorLifecycleUsesChildForShiroAndPreservesTurnRoot(t *testing.T) {
	rootID := modulecore.NewTaskID()
	traceID := modulecore.NewTraceID()
	manager := newRecordingTaskLifecycleManager()
	var observedRoot modulecore.TaskID
	mio := &lifecycleMioAgent{decision: routing.NewDecision(routing.RouteOPS, 1, "ops")}
	shiro := &lifecycleShiroAgent{
		response: "shiro response",
		executeFunc: func(_ context.Context, input conversation.TurnInput) (string, error) {
			observedRoot = input.RootTaskID()
			return "shiro response", nil
		},
	}
	orch := NewMessageOrchestrator(newLifecycleSessionRepository(), mio, shiro, nil, nil, nil, nil, nil)
	orch.SetTaskLifecycleManager(manager)
	listener := &lifecycleEventListener{}
	orch.SetEventListener(listener)

	resp, err := orch.ProcessMessage(context.Background(), ProcessMessageRequest{
		RootTaskID:  string(rootID),
		TraceID:     string(traceID),
		SessionID:   newMockCanonicalSessionID("line", "user-1"),
		Channel:     "line",
		ChatID:      "user-1",
		UserMessage: "run operation",
	})
	if err != nil {
		t.Fatalf("ProcessMessage: %v", err)
	}
	if resp.TaskID == rootID.String() || resp.RootTaskID != rootID.String() || observedRoot != rootID {
		t.Fatalf("response/turn identities = response=%#v observed_root=%s", resp, observedRoot)
	}
	childID := modulecore.TaskID(resp.TaskID)
	child := manager.tasks[childID]
	if child.ParentTaskID != rootID || child.Assignee != "shiro" || string(child.Status) != "succeeded" || string(manager.tasks[rootID].Status) != "succeeded" {
		t.Fatalf("root/child tasks = %#v / %#v", manager.tasks[rootID], child)
	}
	if len(manager.calls) < 8 || !equalStrings(manager.calls[len(manager.calls)-4:], []string{"Start", "Start", "Succeed", "Succeed"}) {
		t.Fatalf("lifecycle calls = %#v", manager.calls)
	}
	routingEvent := lifecycleProcessEvent(listener.events, "routing.decision")
	assignmentEvent := lifecycleProcessEvent(listener.events, "agent.assignment")
	if routingEvent.TaskID != rootID || assignmentEvent.TaskID != childID || assignmentEvent.To != "shiro" || assignmentEvent.CausationEventID != routingEvent.EventID {
		t.Fatalf("route/assignment events = %#v / %#v", routingEvent, assignmentEvent)
	}
	if child.AssignmentEventID != assignmentEvent.EventID || child.RoutingEventID != routingEvent.EventID {
		t.Fatalf("child event references = %#v", child)
	}
	responseEvent := lifecycleProcessEvent(listener.events, "agent.response")
	if responseEvent.TaskID != childID {
		t.Fatalf("execution response task = %s, want child %s", responseEvent.TaskID, childID)
	}
	for _, event := range listener.events {
		if strings.HasPrefix(event.Type, "agent.") {
			if event.TraceID != traceID {
				t.Fatalf("agent event trace = %#v, want %s", event, traceID)
			}
		}
	}
}

func TestConfiguredMessageOrchestratorLifecycleFailsChildThenRoot(t *testing.T) {
	rootID := modulecore.NewTaskID()
	manager := newRecordingTaskLifecycleManager()
	wantErr := errors.New("shiro unavailable")
	mio := &lifecycleMioAgent{decision: routing.NewDecision(routing.RouteOPS, 1, "ops")}
	shiro := &lifecycleShiroAgent{executeFunc: func(context.Context, conversation.TurnInput) (string, error) {
		return "", wantErr
	}}
	orch := NewMessageOrchestrator(newLifecycleSessionRepository(), mio, shiro, nil, nil, nil, nil, nil)
	orch.SetTaskLifecycleManager(manager)

	_, err := orch.ProcessMessage(context.Background(), ProcessMessageRequest{
		RootTaskID:  string(rootID),
		SessionID:   newMockCanonicalSessionID("line", "user-1"),
		Channel:     "line",
		ChatID:      "user-1",
		UserMessage: "fail operation",
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("ProcessMessage error = %v, want %v", err, wantErr)
	}
	if len(manager.calls) < 8 || manager.calls[len(manager.calls)-2] != "Fail" || manager.calls[len(manager.calls)-1] != "Fail" {
		t.Fatalf("lifecycle failure calls = %#v", manager.calls)
	}
	childID := modulecore.TaskID("")
	for taskID, value := range manager.tasks {
		if value.ParentTaskID == rootID {
			childID = taskID
			break
		}
	}
	if childID == "" {
		t.Fatal("expected an execution child task")
	}
	wantFailureOrder := []string{"Fail:" + childID.String(), "Fail:" + rootID.String()}
	if got := manager.callIDs[len(manager.callIDs)-2:]; !equalStrings(got, wantFailureOrder) {
		t.Fatalf("failure terminal order = %#v, want %#v", got, wantFailureOrder)
	}
	if string(manager.tasks[rootID].Status) != "failed" {
		t.Fatalf("root task = %#v", manager.tasks[rootID])
	}
	for _, value := range manager.tasks {
		if value.ParentTaskID == rootID && string(value.Status) != "failed" {
			t.Fatalf("child task = %#v", value)
		}
	}
}

func TestConfiguredMessageOrchestratorLifecycleCoversPreRoutingCommand(t *testing.T) {
	rootID := modulecore.NewTaskID()
	manager := newRecordingTaskLifecycleManager()
	mio := &lifecycleMioAgent{cmdFunc: func(context.Context, string, string) (domainagent.ChatCommandResult, error) {
		return domainagent.ChatCommandResult{Handled: true, Response: "command response"}, nil
	}}
	orch := NewMessageOrchestrator(newLifecycleSessionRepository(), mio, &lifecycleShiroAgent{}, nil, nil, nil, nil, nil)
	orch.SetTaskLifecycleManager(manager)
	listener := &lifecycleEventListener{}
	orch.SetEventListener(listener)

	resp, err := orch.ProcessMessage(context.Background(), ProcessMessageRequest{
		RootTaskID: string(rootID), SessionID: newMockCanonicalSessionID("viewer", "ren"), Channel: "viewer", ChatID: "ren", To: "shiro", UserMessage: "/status",
	})
	if err != nil {
		t.Fatalf("ProcessMessage: %v", err)
	}
	if resp.TaskID != rootID.String() || manager.tasks[rootID].Assignee != "mio" || manager.tasks[rootID].Status != "succeeded" {
		t.Fatalf("response/root = %#v / %#v", resp, manager.tasks[rootID])
	}
	routingIndex := lifecycleProcessEventIndex(listener.events, "routing.decision")
	assignmentIndex := lifecycleProcessEventIndex(listener.events, "agent.assignment")
	responseIndex := lifecycleProcessEventIndex(listener.events, "agent.response")
	if routingIndex < 0 || assignmentIndex <= routingIndex || responseIndex <= assignmentIndex {
		t.Fatalf("event order routing=%d assignment=%d response=%d events=%#v", routingIndex, assignmentIndex, responseIndex, listener.events)
	}
}

func TestConfiguredMessageOrchestratorLifecycleFailsHandledPreRoutingCommandAfterActivation(t *testing.T) {
	rootID := modulecore.NewTaskID()
	manager := newRecordingTaskLifecycleManager()
	wantErr := errors.New("command store unavailable")
	mio := &lifecycleMioAgent{cmdFunc: func(context.Context, string, string) (domainagent.ChatCommandResult, error) {
		return domainagent.ChatCommandResult{}, wantErr
	}}
	orch := NewMessageOrchestrator(newLifecycleSessionRepository(), mio, &lifecycleShiroAgent{}, nil, nil, nil, nil, nil)
	orch.SetTaskLifecycleManager(manager)
	listener := &lifecycleEventListener{}
	orch.SetEventListener(listener)

	_, err := orch.ProcessMessage(context.Background(), ProcessMessageRequest{
		RootTaskID: string(rootID), SessionID: newMockCanonicalSessionID("viewer", "ren"), Channel: "viewer", ChatID: "ren", UserMessage: "/status",
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("ProcessMessage error = %v, want %v", err, wantErr)
	}
	if manager.tasks[rootID].Assignee != "mio" || manager.tasks[rootID].Status != "failed" {
		t.Fatalf("failed root = %#v", manager.tasks[rootID])
	}
	if lifecycleProcessEventIndex(listener.events, "routing.decision") < 0 || lifecycleProcessEventIndex(listener.events, "agent.assignment") < 0 {
		t.Fatalf("missing route/assignment events: %#v", listener.events)
	}
	if lifecycleProcessEventIndex(listener.events, "agent.response") >= 0 {
		t.Fatalf("failed command emitted a response: %#v", listener.events)
	}
}

func TestConfiguredMessageOrchestratorLifecycleCoversDailyBriefCacheAndShiroCollection(t *testing.T) {
	t.Run("cache is Mio root", func(t *testing.T) {
		rootID := modulecore.NewTaskID()
		manager := newRecordingTaskLifecycleManager()
		mio := &lifecycleMioAgent{chatFunc: func(context.Context, conversation.TurnInput) (string, error) { return "morning brief", nil }}
		orch := NewMessageOrchestrator(newLifecycleSessionRepository(), mio, &lifecycleShiroAgent{}, nil, nil, nil, nil, nil)
		orch.SetTaskLifecycleManager(manager)
		orch.SetDailyNewsBriefReader(domainnews.ReaderFunc(func(_ context.Context, now time.Time) (domainnews.DailyNewsBrief, error) {
			return usableLifecycleDailyBrief(now), nil
		}))
		resp, err := orch.ProcessMessage(context.Background(), ProcessMessageRequest{
			RootTaskID: string(rootID), SessionID: newMockCanonicalSessionID("viewer", "ren"), Channel: "viewer", ChatID: "ren", To: "shiro", UserMessage: "今朝のニュースを教えて",
		})
		if err != nil {
			t.Fatalf("ProcessMessage: %v", err)
		}
		if resp.TaskID != rootID.String() || manager.tasks[rootID].Assignee != "mio" || len(manager.tasks) != 1 || manager.tasks[rootID].Status != "succeeded" {
			t.Fatalf("response/tasks = %#v / %#v", resp, manager.tasks)
		}
	})

	t.Run("collector gets Shiro child before effect", func(t *testing.T) {
		rootID := modulecore.NewTaskID()
		manager := newRecordingTaskLifecycleManager()
		mio := &lifecycleMioAgent{chatFunc: func(context.Context, conversation.TurnInput) (string, error) { return "collected brief", nil }}
		orch := NewMessageOrchestrator(newLifecycleSessionRepository(), mio, &lifecycleShiroAgent{}, nil, nil, nil, nil, nil)
		orch.SetTaskLifecycleManager(manager)
		orch.SetDailyNewsBriefReader(domainnews.ReaderFunc(func(context.Context, time.Time) (domainnews.DailyNewsBrief, error) {
			return domainnews.DailyNewsBrief{Status: domainnews.StatusEmpty, Items: []domainnews.Item{}}, nil
		}))
		collector := &lifecycleDailyCollector{brief: usableLifecycleDailyBrief(time.Now())}
		orch.SetDailyNewsBriefCollector(collector)
		listener := &lifecycleEventListener{}
		orch.SetEventListener(listener)
		resp, err := orch.ProcessMessage(context.Background(), ProcessMessageRequest{
			RootTaskID: string(rootID), SessionID: newMockCanonicalSessionID("viewer", "ren"), Channel: "viewer", ChatID: "ren", To: "shiro", UserMessage: "今朝のニュースを教えて",
		})
		if err != nil {
			t.Fatalf("ProcessMessage: %v", err)
		}
		if collector.calls != 1 || resp.TaskID != rootID.String() || manager.tasks[rootID].Assignee != "mio" {
			t.Fatalf("collector/response/root = %d / %#v / %#v", collector.calls, resp, manager.tasks[rootID])
		}
		childID := lifecycleChildTaskID(manager, rootID)
		if childID == "" || manager.tasks[childID].Assignee != "shiro" || manager.tasks[childID].Status != "succeeded" {
			t.Fatalf("Shiro child = %#v", manager.tasks[childID])
		}
		routingEvent := lifecycleProcessEvent(listener.events, "routing.decision")
		shiroAssignment := lifecycleAssignmentEvent(listener.events, "shiro")
		if routingEvent.From != taskLifecycleMio || shiroAssignment.From != taskLifecycleMio ||
			shiroAssignment.TaskID != childID || shiroAssignment.CausationEventID != routingEvent.EventID {
			t.Fatalf("route/Shiro assignment = %#v / %#v", routingEvent, shiroAssignment)
		}
	})
}

func TestConfiguredMessageOrchestratorLifecycleCoversExplicitDCIAndDurableStore(t *testing.T) {
	t.Run("explicit DCI is Shiro child", func(t *testing.T) {
		rootID := modulecore.NewTaskID()
		manager := newRecordingTaskLifecycleManager()
		searcher := &lifecycleDCISearcher{trigger: true}
		orch := NewMessageOrchestrator(newLifecycleSessionRepository(), &lifecycleMioAgent{}, &lifecycleShiroAgent{}, nil, nil, nil, nil, nil)
		orch.SetTaskLifecycleManager(manager)
		orch.SetDCISearcher(searcher)
		resp, err := orch.ProcessMessage(context.Background(), ProcessMessageRequest{
			RootTaskID: string(rootID), SessionID: newMockCanonicalSessionID("viewer", "ren"), Channel: "viewer", ChatID: "ren", To: "shiro", UserMessage: "DCI を探して",
		})
		if err != nil {
			t.Fatalf("ProcessMessage: %v", err)
		}
		childID := modulecore.TaskID(resp.TaskID)
		if childID == rootID || manager.tasks[childID].Assignee != "shiro" || manager.tasks[childID].Status != "succeeded" || manager.tasks[rootID].Status != "succeeded" {
			t.Fatalf("response/root/child = %#v / %#v / %#v", resp, manager.tasks[rootID], manager.tasks[childID])
		}
	})

	t.Run("durable store is Mio root", func(t *testing.T) {
		rootID := modulecore.NewTaskID()
		manager := newRecordingTaskLifecycleManager()
		orch := NewMessageOrchestrator(newLifecycleSessionRepository(), &lifecycleMioAgent{}, &lifecycleShiroAgent{}, nil, nil, nil, nil, nil)
		orch.SetTaskLifecycleManager(manager)
		orch.SetDurableStoreWorkflow(lifecycleDurableWorkflow{handled: true, result: domainstore.WorkflowResult{
			Status: domainstore.StatusBlocked, Lifecycle: domainstore.LifecycleProposed,
			Requirement: domainstore.StorageRequirement{RequirementID: "sr-lifecycle", RequestedOutcome: domainstore.OutcomeImplement},
		}})
		resp, err := orch.ProcessMessage(context.Background(), ProcessMessageRequest{
			RootTaskID: string(rootID), SessionID: newMockCanonicalSessionID("viewer", "ren"), Channel: "viewer", ChatID: "ren", To: "shiro", UserMessage: "ゲームDBを実装して",
		})
		if err != nil {
			t.Fatalf("ProcessMessage: %v", err)
		}
		if resp.TaskID != rootID.String() || resp.Capability != durableStoreCapability || manager.tasks[rootID].Assignee != "mio" || manager.tasks[rootID].Status != "succeeded" {
			t.Fatalf("response/root = %#v / %#v", resp, manager.tasks[rootID])
		}
	})
}

func TestConfiguredDistributedOrchestratorLifecycleUsesRootForMio(t *testing.T) {
	rootID := modulecore.NewTaskID()
	traceID := modulecore.NewTraceID()
	manager := newRecordingTaskLifecycleManager()
	router := transport.NewMessageRouter()
	defer router.Stop()
	mio := &lifecycleMioAgent{decision: routing.NewDecision(routing.RouteCHAT, 1, "chat"), response: "distributed mio response"}
	orch := NewDistributedOrchestrator(newLifecycleSessionRepository(), mio, router, session.NewCentralMemory(), nil)
	orch.SetTaskLifecycleManager(manager)
	listener := &lifecycleEventListener{}
	orch.SetEventListener(listener)

	resp, err := orch.ProcessMessage(context.Background(), ProcessMessageRequest{
		RootTaskID:  string(rootID),
		TraceID:     string(traceID),
		SessionID:   newMockCanonicalSessionID("viewer", "viewer-user"),
		Channel:     "viewer",
		ChatID:      "viewer-user",
		To:          "mio",
		UserMessage: "distributed chat",
	})
	if err != nil {
		t.Fatalf("ProcessMessage: %v", err)
	}
	if resp.TaskID != rootID.String() || resp.RootTaskID != rootID.String() || string(manager.tasks[rootID].Status) != "succeeded" {
		t.Fatalf("response/root = %#v / %#v", resp, manager.tasks[rootID])
	}
	routingEvent := lifecycleProcessEvent(listener.events, "routing.decision")
	assignmentEvent := lifecycleProcessEvent(listener.events, "agent.assignment")
	if routingEvent.TaskID != rootID || assignmentEvent.TaskID != rootID || assignmentEvent.CausationEventID != routingEvent.EventID || assignmentEvent.TraceID != traceID {
		t.Fatalf("route/assignment events = %#v / %#v", routingEvent, assignmentEvent)
	}
}

func TestConfiguredDistributedOrchestratorResumesExactExistingRun(t *testing.T) {
	rootID := modulecore.NewTaskID()
	manager := newRecordingTaskLifecycleManager()
	run := seedRunningTask(manager, rootID, domaintask.RouteCHAT, taskLifecycleMio)
	router := transport.NewMessageRouter()
	defer router.Stop()
	mio := &lifecycleMioAgent{decision: routing.NewDecision(routing.RouteCHAT, 1, "resume"), response: "distributed resumed"}
	orch := NewDistributedOrchestrator(newLifecycleSessionRepository(), mio, router, session.NewCentralMemory(), nil)
	orch.SetTaskLifecycleManager(manager)

	resp, err := orch.ProcessMessage(context.Background(), ProcessMessageRequest{
		RootTaskID:     rootID.String(),
		CanonicalRunID: run.RunID,
		SessionID:      newMockCanonicalSessionID("viewer", "viewer-user"),
		Channel:        "viewer",
		ChatID:         "viewer-user",
		To:             "MIO",
		UserMessage:    "resume exact distributed task",
	})
	if err != nil {
		t.Fatalf("ProcessMessage: %v", err)
	}
	if resp.TaskID != rootID.String() {
		t.Fatalf("response task = %s, want %s", resp.TaskID, rootID)
	}
	if got, want := manager.calls, []string{"RecordRouting", "RecordAssignment", "Succeed"}; !equalStrings(got, want) {
		t.Fatalf("lifecycle calls = %#v, want %#v", got, want)
	}
	for _, call := range manager.calls {
		if call == "Create" || call == "Start" {
			t.Fatalf("resume created or started lifecycle state: %#v", manager.calls)
		}
	}
	resumedRun := manager.runs[run.RunID]
	if resumedRun.TaskID != rootID || resumedRun.Status != domaintask.RunStatusSucceeded || resumedRun.CompletedAt == nil {
		t.Fatalf("resumed run = %#v", resumedRun)
	}
}

func lifecycleProcessEvent(events []OrchestratorEvent, typ string) OrchestratorEvent {
	for _, event := range events {
		if event.Type == typ {
			return event
		}
	}
	return OrchestratorEvent{}
}

func lifecycleAssignmentResponseEvent(events []OrchestratorEvent, actor string) OrchestratorEvent {
	for _, event := range events {
		if event.Type == "agent.response" && event.From == actor {
			return event
		}
	}
	return OrchestratorEvent{}
}

func lifecycleProcessEventIndex(events []OrchestratorEvent, typ string) int {
	for index, event := range events {
		if event.Type == typ {
			return index
		}
	}
	return -1
}

func lifecycleAssignmentEvent(events []OrchestratorEvent, assignee string) OrchestratorEvent {
	for _, event := range events {
		if event.Type == "agent.assignment" && event.To == assignee {
			return event
		}
	}
	return OrchestratorEvent{}
}

func lifecycleChildTaskID(manager *recordingTaskLifecycleManager, rootID modulecore.TaskID) modulecore.TaskID {
	for taskID, task := range manager.tasks {
		if task.ParentTaskID == rootID {
			return taskID
		}
	}
	return ""
}

func usableLifecycleDailyBrief(now time.Time) domainnews.DailyNewsBrief {
	return domainnews.DailyNewsBrief{
		Date:             domainnews.ExpectedMorningDate(now),
		Source:           domainnews.SourceScheduled,
		Status:           domainnews.StatusReady,
		EnrichmentStatus: domainnews.EnrichmentReady,
		Items:            []domainnews.Item{{ID: "news-lifecycle", Title: "morning news", Source: "official"}},
	}
}

type lifecycleEventListener struct {
	events []OrchestratorEvent
}

func (l *lifecycleEventListener) OnEvent(event OrchestratorEvent) error {
	l.events = append(l.events, event)
	return nil
}

type lifecycleMioAgent struct {
	decision    routing.Decision
	response    string
	decideCalls int
	chatCalls   int
	decideFunc  func(context.Context, conversation.TurnInput) (routing.Decision, error)
	chatFunc    func(context.Context, conversation.TurnInput) (string, error)
	cmdFunc     func(context.Context, string, string) (domainagent.ChatCommandResult, error)
}

func (a *lifecycleMioAgent) DecideAction(ctx context.Context, input conversation.TurnInput) (routing.Decision, error) {
	a.decideCalls++
	if a.decideFunc != nil {
		return a.decideFunc(ctx, input)
	}
	return a.decision, nil
}

func (a *lifecycleMioAgent) Chat(ctx context.Context, input conversation.TurnInput) (string, error) {
	a.chatCalls++
	if a.chatFunc != nil {
		return a.chatFunc(ctx, input)
	}
	return a.response, nil
}

type lifecycleSelectedChatAgent struct {
	response    string
	calls       int
	observation domainllm.ExecutionObservation
}

func (a *lifecycleSelectedChatAgent) capture(ctx context.Context) {
	a.calls++
	a.observation, _ = domainllm.ExecutionObservationFromContext(ctx)
}

func (a *lifecycleSelectedChatAgent) DecideAction(context.Context, conversation.TurnInput) (routing.Decision, error) {
	return routing.NewDecision(routing.RouteCHAT, 1, "unused selected-agent decision"), nil
}

func (a *lifecycleSelectedChatAgent) Chat(ctx context.Context, _ conversation.TurnInput) (string, error) {
	a.capture(ctx)
	return a.response, nil
}

func (a *lifecycleSelectedChatAgent) HandleChatCommand(context.Context, string, string) (domainagent.ChatCommandResult, error) {
	return domainagent.ChatCommandResult{Handled: false}, nil
}

func (a *lifecycleSelectedChatAgent) Execute(context.Context, conversation.TurnInput) (string, error) {
	return a.response, nil
}

func (a *lifecycleSelectedChatAgent) Generate(ctx context.Context, _ conversation.TurnInput) (string, error) {
	a.capture(ctx)
	return a.response, nil
}

func (a *lifecycleMioAgent) HandleChatCommand(ctx context.Context, sessionID, message string) (domainagent.ChatCommandResult, error) {
	if a.cmdFunc != nil {
		return a.cmdFunc(ctx, sessionID, message)
	}
	return domainagent.ChatCommandResult{}, nil
}

type lifecycleShiroAgent struct {
	response    string
	executeFunc func(context.Context, conversation.TurnInput) (string, error)
}

func (a *lifecycleShiroAgent) Execute(ctx context.Context, input conversation.TurnInput) (string, error) {
	if a.executeFunc != nil {
		return a.executeFunc(ctx, input)
	}
	return a.response, nil
}

type lifecycleSessionRepository struct {
	sessions map[string]*session.Session
}

func newLifecycleSessionRepository() *lifecycleSessionRepository {
	return &lifecycleSessionRepository{sessions: make(map[string]*session.Session)}
}

func (r *lifecycleSessionRepository) Save(_ context.Context, value *session.Session) error {
	r.sessions[value.ID()] = value
	return nil
}

func (r *lifecycleSessionRepository) Load(_ context.Context, id string) (*session.Session, error) {
	if value, ok := r.sessions[id]; ok {
		return value, nil
	}
	value, err := newMockCanonicalSession(id)
	if err != nil {
		return nil, err
	}
	r.sessions[id] = value
	return value, nil
}

func (r *lifecycleSessionRepository) Exists(_ context.Context, id string) (bool, error) {
	_, ok := r.sessions[id]
	return ok, nil
}

func (r *lifecycleSessionRepository) Delete(_ context.Context, id string) error {
	delete(r.sessions, id)
	return nil
}

type lifecycleDailyCollector struct {
	calls int
	brief domainnews.DailyNewsBrief
}

func (c *lifecycleDailyCollector) Collect(context.Context, string, time.Time) (domainnews.DailyNewsBrief, error) {
	c.calls++
	return c.brief, nil
}

type lifecycleDCISearcher struct {
	trigger bool
}

func (s *lifecycleDCISearcher) ShouldTrigger(string) bool {
	return s.trigger
}

func (s *lifecycleDCISearcher) Search(context.Context, string) (domaindci.SearchResult, error) {
	return domaindci.SearchResult{}, nil
}

type lifecycleDurableWorkflow struct {
	result  domainstore.WorkflowResult
	handled bool
}

func (w lifecycleDurableWorkflow) Handle(context.Context, appstore.Input) (domainstore.WorkflowResult, bool, error) {
	return w.result, w.handled, nil
}
