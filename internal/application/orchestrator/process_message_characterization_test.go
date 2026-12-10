package orchestrator

import (
	"context"
	"strings"
	"testing"
	"time"

	appstore "github.com/Nyukimin/RenCrow_CORE/internal/application/durablestore"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/agent"
	domainconversation "github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	domainstore "github.com/Nyukimin/RenCrow_CORE/internal/domain/durablestore"
	domainpersona "github.com/Nyukimin/RenCrow_CORE/internal/domain/persona"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/routing"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/session"
	domaintool "github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/transport"
)

// These tests record the current ProcessMessage behavior of the two
// implementations, including the four differences named by S-4. The values are
// the behavior observed now. They are not a decision that one side is the contract.

func TestCurrentBehavior_ProcessMessageOwnerSessionResolution(t *testing.T) {
	const ownerID = "authenticated-ren"
	sess, _ := ownerBoundMessageSession(t, ownerID, "viewer", "chat-current-owner")
	repo := newOwnerAwareMessageSessionRepository()
	repo.ownerResolution = session.CanonicalSessionOwnerResolution{
		Session: sess, BoundOwnerID: ownerID, Status: session.CanonicalSessionOwnerMatched,
	}
	messageMio := &mockMioAgent{decision: routing.NewDecision(routing.RouteCHAT, 1, "test"), response: "owner-answer"}
	message := NewMessageOrchestrator(repo, messageMio, &mockShiroAgent{}, nil, nil, nil, nil, nil)
	attachCanonicalTestTaskOwner(t, message)
	ctx, err := domaintool.DeriveAgentToolExecutionScope(
		authenticatedOwnerMessageContext(t, ownerID), "mio-direct-answer", "mio", "chat", "", false,
	)
	if err != nil {
		t.Fatal(err)
	}
	req := ProcessMessageRequest{SessionID: sess.ID(), Channel: "viewer", ChatID: "chat-current-owner", UserMessage: "hello"}
	resp, err := message.ProcessMessage(ctx, req)
	if err != nil {
		t.Fatalf("message ProcessMessage current error: %v", err)
	}
	if resp.Response != "owner-answer" || messageMio.decideCalls != 1 {
		t.Fatalf("message current response=%q decideCalls=%d", resp.Response, messageMio.decideCalls)
	}

	distributedMio := &distMockMioAgent{chatResponse: "owner-answer"}
	router := transport.NewMessageRouter()
	t.Cleanup(router.Stop)
	distributed := NewDistributedOrchestrator(repo, distributedMio, router, session.NewCentralMemory(), nil)
	attachCanonicalTestTaskOwner(t, distributed)
	_, err = distributed.ProcessMessage(ctx, req)
	if err == nil || !strings.Contains(err.Error(), "owner-scoped session resolution requires an owner-binding caller") {
		t.Fatalf("distributed current error=%v", err)
	}
	if distributedMio.decideCalls != 0 {
		t.Fatalf("distributed current decideCalls=%d", distributedMio.decideCalls)
	}
}

func TestCurrentBehavior_ProcessMessagePersonaObservationOnlyOnMessage(t *testing.T) {
	recorder := &currentPersonaRecorder{}
	messageMio := &mockMioAgent{decision: routing.NewDecision(routing.RouteCHAT, 1, "test"), response: "chat-answer"}
	message := NewMessageOrchestrator(newMockSessionRepository(), messageMio, &mockShiroAgent{}, nil, nil, nil, nil, nil)
	attachCanonicalTestTaskOwner(t, message)
	message.SetPersonaRuntimeRecorder(recorder, nil)
	req := defaultReq()
	req.UserMessage = "hello"
	if _, err := message.ProcessMessage(context.Background(), req); err != nil {
		t.Fatalf("message ProcessMessage current error: %v", err)
	}
	if recorder.interfaceSessions != 1 || recorder.observations != 1 {
		t.Fatalf("message persona current interface=%d observation=%d", recorder.interfaceSessions, recorder.observations)
	}

	distributedMio := &distMockMioAgent{chatResponse: "chat-answer", routeResponse: "CHAT"}
	router := transport.NewMessageRouter()
	t.Cleanup(router.Stop)
	distributed := NewDistributedOrchestrator(&distMockSessionRepo{}, distributedMio, router, session.NewCentralMemory(), nil)
	attachCanonicalTestTaskOwner(t, distributed)
	distReq := defaultReq()
	distReq.UserMessage = "hello"
	resp, err := distributed.ProcessMessage(context.Background(), distReq)
	if err != nil {
		t.Fatalf("distributed ProcessMessage current error: %v", err)
	}
	if resp.Response != "chat-answer" || distributedMio.decideCalls != 1 {
		t.Fatalf("distributed current response=%q decideCalls=%d", resp.Response, distributedMio.decideCalls)
	}
}

func TestCurrentBehavior_ProcessMessageChatCommandSkipsRoutingOnlyOnMessage(t *testing.T) {
	req := defaultReq()
	req.UserMessage = "/status"
	messageMio := &mockMioAgent{
		decision: routing.NewDecision(routing.RouteCHAT, 1, "test"),
		response: "should-not-chat",
		cmdFunc: func(context.Context, string, string) (agent.ChatCommandResult, error) {
			return agent.ChatCommandResult{Handled: true, Response: "status-current"}, nil
		},
	}
	message := NewMessageOrchestrator(newMockSessionRepository(), messageMio, &mockShiroAgent{}, nil, nil, nil, nil, nil)
	attachCanonicalTestTaskOwner(t, message)
	resp, err := message.ProcessMessage(context.Background(), req)
	if err != nil {
		t.Fatalf("message /status current error: %v", err)
	}
	if resp.Response != "status-current" || messageMio.decideCalls != 0 {
		t.Fatalf("message /status current response=%q decideCalls=%d", resp.Response, messageMio.decideCalls)
	}

	distributedMio := &distMockMioAgent{chatResponse: "distributed-chat", routeResponse: "CHAT"}
	router := transport.NewMessageRouter()
	t.Cleanup(router.Stop)
	distributed := NewDistributedOrchestrator(&distMockSessionRepo{}, distributedMio, router, session.NewCentralMemory(), nil)
	attachCanonicalTestTaskOwner(t, distributed)
	distReq := defaultReq()
	distReq.UserMessage = "/status"
	distResp, err := distributed.ProcessMessage(context.Background(), distReq)
	if err != nil {
		t.Fatalf("distributed /status current error: %v", err)
	}
	if distResp.Response != "distributed-chat" || distributedMio.decideCalls != 1 {
		t.Fatalf("distributed /status current response=%q decideCalls=%d route=%s", distResp.Response, distributedMio.decideCalls, distResp.Route)
	}
}

func TestCurrentBehavior_ProcessMessageExplicitDCIRouteAndTurnLog(t *testing.T) {
	result := validDCISearchResult("docs から DCI を探して", "docs/10_新仕様/19_DCI_直接コーパス探索仕様.md", "DCIは原文確認能力である", 12)
	messageRepo := newMockSessionRepository()
	messageSearcher := &mockDCISearcher{trigger: true, result: result}
	messageRecall := &mockRecallTraceStore{}
	messageLog := &currentSessionTurnLogger{}
	messageMio := &mockMioAgent{response: "chat fallback"}
	message := NewMessageOrchestrator(messageRepo, messageMio, &mockShiroAgent{}, nil, nil, nil, nil, nil)
	attachCanonicalTestTaskOwner(t, message)
	message.SetDCISearcher(messageSearcher)
	message.SetRecallTraceStore(messageRecall)
	message.SetSessionTurnLogger(messageLog)
	req := defaultReq()
	req.UserMessage = "docs から DCI を探して"
	resp, err := message.ProcessMessage(context.Background(), req)
	if err != nil {
		t.Fatalf("message DCI current error: %v", err)
	}
	if resp.Route != routing.RouteRESEARCH || messageMio.decideCalls != 0 || messageSearcher.calls != 1 || len(messageRecall.traces) != 1 {
		t.Fatalf("message DCI current route=%s decide=%d search=%d recall=%d", resp.Route, messageMio.decideCalls, messageSearcher.calls, len(messageRecall.traces))
	}
	if messageLog.users != 1 || messageLog.assistants != 1 || len(messageLog.routes) != 1 || messageLog.routes[0] != string(routing.RouteRESEARCH) {
		t.Fatalf("message DCI current turn log users=%d assistants=%d routes=%v", messageLog.users, messageLog.assistants, messageLog.routes)
	}
	messageSaved, err := messageRepo.Load(context.Background(), req.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	messageHistory := messageSaved.GetHistory()
	if len(messageHistory) != 1 || messageHistory[0].Route() != routing.RouteRESEARCH {
		t.Fatalf("message DCI current saved route history=%v", routesOf(messageHistory))
	}

	distRepo := &distMockSessionRepo{}
	distSearcher := &mockDCISearcher{trigger: true, result: result}
	distRecall := &mockRecallTraceStore{}
	distMio := &distMockMioAgent{chatResponse: "chat fallback"}
	router := transport.NewMessageRouter()
	t.Cleanup(router.Stop)
	distributed := NewDistributedOrchestrator(distRepo, distMio, router, session.NewCentralMemory(), nil)
	attachCanonicalTestTaskOwner(t, distributed)
	distributed.SetDCISearcher(distSearcher)
	distributed.SetRecallTraceStore(distRecall)
	distReq := defaultReq()
	distReq.UserMessage = req.UserMessage
	distResp, err := distributed.ProcessMessage(context.Background(), distReq)
	if err != nil {
		t.Fatalf("distributed DCI current error: %v", err)
	}
	if distResp.Route != routing.RouteRESEARCH || distMio.decideCalls != 0 || distSearcher.calls != 1 || len(distRecall.traces) != 1 {
		t.Fatalf("distributed DCI current route=%s decide=%d search=%d recall=%d", distResp.Route, distMio.decideCalls, distSearcher.calls, len(distRecall.traces))
	}
	distSaved, err := distRepo.Load(context.Background(), distReq.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	distHistory := distSaved.GetHistory()
	if len(distHistory) != 1 || distHistory[0].Route() != routing.RouteRESEARCH {
		t.Fatalf("distributed DCI current saved route history=%v", routesOf(distHistory))
	}
}

func TestCurrentBehavior_ProcessMessageDurableStoreCanHandleGateOnlyOnMessage(t *testing.T) {
	messageWorkflow := &currentDurableWorkflow{canHandle: false, handled: true}
	messageMio := &mockMioAgent{decision: routing.NewDecision(routing.RouteCHAT, 1, "test"), response: "message-chat"}
	message := NewMessageOrchestrator(newMockSessionRepository(), messageMio, &mockShiroAgent{}, nil, nil, nil, nil, nil)
	attachCanonicalTestTaskOwner(t, message)
	message.SetDurableStoreWorkflow(messageWorkflow)
	req := defaultReq()
	req.UserMessage = "ゲームDBを実装して"
	resp, err := message.ProcessMessage(context.Background(), req)
	if err != nil {
		t.Fatalf("message durable current error: %v", err)
	}
	if messageWorkflow.calls != 0 || resp.Response != "message-chat" || resp.Capability != "" || messageMio.decideCalls != 1 {
		t.Fatalf("message durable current calls=%d response=%q capability=%q decide=%d", messageWorkflow.calls, resp.Response, resp.Capability, messageMio.decideCalls)
	}

	distWorkflow := &currentDurableWorkflow{canHandle: false, handled: true}
	distMio := &distMockMioAgent{chatResponse: "distributed-chat", routeResponse: "CHAT"}
	router := transport.NewMessageRouter()
	t.Cleanup(router.Stop)
	distributed := NewDistributedOrchestrator(&distMockSessionRepo{}, distMio, router, session.NewCentralMemory(), nil)
	attachCanonicalTestTaskOwner(t, distributed)
	distributed.SetDurableStoreWorkflow(distWorkflow)
	distReq := defaultReq()
	distReq.UserMessage = req.UserMessage
	distResp, err := distributed.ProcessMessage(context.Background(), distReq)
	if err != nil {
		t.Fatalf("distributed durable current error: %v", err)
	}
	if distWorkflow.calls != 1 || distResp.Capability != "durable_store_change" || distMio.decideCalls != 0 {
		t.Fatalf("distributed durable current calls=%d capability=%q decide=%d response=%q", distWorkflow.calls, distResp.Capability, distMio.decideCalls, distResp.Response)
	}
}

func routesOf(history []domainconversation.TurnInput) []routing.Route {
	out := make([]routing.Route, len(history))
	for i, turn := range history {
		out[i] = turn.Route()
	}
	return out
}

type currentPersonaRecorder struct {
	interfaceSessions int
	observations      int
}

func (r *currentPersonaRecorder) SaveTriggerLog(context.Context, domainpersona.TriggerLog) error {
	return nil
}
func (r *currentPersonaRecorder) SaveCanonicalResponseLog(context.Context, domainpersona.CanonicalResponseLog) error {
	return nil
}
func (r *currentPersonaRecorder) ListCanonicalResponseLogs(context.Context, int) ([]domainpersona.CanonicalResponseLog, error) {
	return nil, nil
}
func (r *currentPersonaRecorder) SaveObservationLog(context.Context, domainpersona.ObservationLog) error {
	r.observations++
	return nil
}
func (r *currentPersonaRecorder) SaveMetaProfileUpdate(context.Context, domainpersona.MetaProfileUpdate) error {
	return nil
}
func (r *currentPersonaRecorder) SaveInterfaceSession(context.Context, domainpersona.InterfaceSession) error {
	r.interfaceSessions++
	return nil
}

type currentSessionTurnLogger struct {
	users      int
	assistants int
	routes     []string
}

func (l *currentSessionTurnLogger) WriteUser(string, string, string) { l.users++ }
func (l *currentSessionTurnLogger) WriteAssistant(_, _, route, _, _ string) {
	l.assistants++
	l.routes = append(l.routes, route)
}

type currentDurableWorkflow struct {
	canHandle bool
	handled   bool
	calls     int
}

func (w *currentDurableWorkflow) CanHandle(appstore.Input) bool { return w.canHandle }
func (w *currentDurableWorkflow) Handle(context.Context, appstore.Input) (domainstore.WorkflowResult, bool, error) {
	w.calls++
	return domainstore.WorkflowResult{
		Status:         domainstore.StatusBlocked,
		Lifecycle:      domainstore.LifecycleProposed,
		Reason:         "current characterization",
		Requirement:    domainstore.StorageRequirement{RequirementID: "sr-current", RequestedOutcome: domainstore.OutcomeImplement},
		Classification: domainstore.Classification{Class: domainstore.ClassNewStore, OwnerModule: "RenCrow_GAMES"},
		CreatedAt:      time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
		UpdatedAt:      time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
	}, w.handled, nil
}
