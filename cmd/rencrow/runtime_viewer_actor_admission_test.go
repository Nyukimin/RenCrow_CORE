package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/orchestrator"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	sessionpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/session"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

type viewerActorAdmissionRecorder struct {
	mu          sync.Mutex
	actor       string
	priority    domaintask.Priority
	acquired    chan struct{}
	released    chan struct{}
	releaseOnce sync.Once
}

func (a *viewerActorAdmissionRecorder) Acquire(_ context.Context, actor string, priority domaintask.Priority) (func(), error) {
	a.mu.Lock()
	a.actor, a.priority = actor, priority
	a.mu.Unlock()
	close(a.acquired)
	return func() { a.releaseOnce.Do(func() { close(a.released) }) }, nil
}

type viewerActorAdmissionProcessor struct {
	admission *viewerActorAdmissionRecorder
	called    chan error
}

func (p viewerActorAdmissionProcessor) ProcessMessage(_ context.Context, req orchestrator.ProcessMessageRequest) (orchestrator.ProcessMessageResponse, error) {
	select {
	case <-p.admission.acquired:
		p.called <- nil
		return orchestrator.ProcessMessageResponse{SessionID: req.SessionID, Response: "ok"}, nil
	default:
		err := context.DeadlineExceeded
		p.called <- err
		return orchestrator.ProcessMessageResponse{}, err
	}
}

func TestLegacyViewerDirectRecipientsAcquireHighActorAdmission(t *testing.T) {
	for _, actor := range []string{"mio", "shiro", "kuro", "midori"} {
		t.Run(actor, func(t *testing.T) {
			admission := &viewerActorAdmissionRecorder{acquired: make(chan struct{}), released: make(chan struct{})}
			deps := &Dependencies{agentAdmission: admission, canonicalEventStore: openViewerBridgeAdmissionStore(t)}
			processor := viewerActorAdmissionProcessor{admission: admission, called: make(chan error, 1)}
			handler := buildViewerBridgeHandlers(
				&config.Config{}, deps, "", ttsEntryRuntime{}, sessionpersistence.NewJSONSessionRepository(t.TempDir()),
			).ViewerSendFromOrch(processor)
			request := httptest.NewRequest(http.MethodPost, "/viewer/send", strings.NewReader(`{"message":"hello","to":"`+actor+`"}`))
			request.Header.Set("Content-Type", "application/json")
			attachViewerBridgeTestPresence(t, deps, request)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code < http.StatusOK || response.Code >= http.StatusMultipleChoices {
				t.Fatalf("Viewer status=%d body=%s", response.Code, response.Body.String())
			}
			select {
			case err := <-processor.called:
				if err != nil {
					t.Fatalf("legacy processor ran without acquired actor reservation: %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("legacy Viewer processor was not called")
			}
			select {
			case <-admission.released:
			case <-time.After(2 * time.Second):
				t.Fatal("legacy Viewer actor reservation was not released after processing")
			}
			admission.mu.Lock()
			gotActor, gotPriority := admission.actor, admission.priority
			admission.mu.Unlock()
			if gotActor != actor || gotPriority != domaintask.PriorityHigh {
				t.Fatalf("legacy admission actor=%q priority=%q; want %q/high", gotActor, gotPriority, actor)
			}
		})
	}
}

type viewerQueuedActorAdmission struct {
	active       chan struct{}
	waiting      chan struct{}
	released     chan struct{}
	afterAcquire func()
}

func (a viewerQueuedActorAdmission) Acquire(ctx context.Context, actor string, priority domaintask.Priority) (func(), error) {
	if actor != "mio" || priority != domaintask.PriorityHigh {
		return nil, fmt.Errorf("unexpected actor admission %s/%s", actor, priority)
	}
	a.waiting <- struct{}{}
	select {
	case a.active <- struct{}{}:
		if a.afterAcquire != nil {
			a.afterAcquire()
		}
		return func() {
			<-a.active
			a.released <- struct{}{}
		}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestCMDMioFollowupDoesNotBlockPreviousVerificationPublication(t *testing.T) {
	const token = "viewer-send-owner-token-0123456789"
	tokenPath := filepath.Join(t.TempDir(), "agent-ops.token")
	if err := os.WriteFile(tokenPath, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{LocalAgentOps: config.LocalAgentOpsConfig{
		Enabled: true, AuthTokenFile: tokenPath, UserID: "ren",
	}}
	deps := newViewerBridgeLegacyAdmissionDependencies(t)
	deps.eventHub = deps.eventRelay.hub
	admission := viewerQueuedActorAdmission{
		active: make(chan struct{}, 1), waiting: make(chan struct{}, 2), released: make(chan struct{}, 1),
	}
	deps.agentAdmission = admission
	// The preceding Research turn has already released its relay lease, but still
	// owns Mio while it publishes verification and closes the turn.
	admission.active <- struct{}{}
	previousReleased := false
	t.Cleanup(func() {
		if !previousReleased {
			<-admission.active
		}
	})

	processor := viewerBridgeCaptureProcessor{requests: make(chan orchestrator.ProcessMessageRequest, 1)}
	repo := sessionpersistence.NewJSONSessionRepository(t.TempDir())
	handler := buildViewerBridgeHandlers(cfg, deps, "", ttsEntryRuntime{}, repo).ViewerSendFromOrch(processor)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	newRequest := func(requestContext context.Context) *http.Request {
		request := httptest.NewRequest(http.MethodPost, "/viewer/send", strings.NewReader(`{"message":"follow-up search","to":"mio"}`)).WithContext(requestContext)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("X-RenCrow-Client", "RenCrow_CMD")
		request.Header.Set("X-RenCrow-Interaction-Profile", "cmd-chat")
		request.RemoteAddr, request.Host = "127.0.0.1:12345", "127.0.0.1:18790"
		attachViewerBridgeTestPresence(t, deps, request)
		return request
	}
	request := newRequest(ctx)
	sent := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		sent <- response
	}()
	select {
	case <-admission.waiting:
	case <-ctx.Done():
		select {
		case response := <-sent:
			t.Fatalf("follow-up returned before actor admission: status=%d body=%s", response.Code, response.Body.String())
		default:
			t.Fatal("follow-up did not reach actor admission")
		}
	}

	deps.eventRelay.mu.RLock()
	binding := deps.eventRelay.chatBinding
	deps.eventRelay.mu.RUnlock()
	if binding != nil {
		<-admission.active
		previousReleased = true
		select {
		case <-binding.done:
		case <-ctx.Done():
		}
		t.Fatal("follow-up owns the event relay while waiting for the previous Mio actor")
	}
	previousTrace := modulecore.NewTraceID()
	previousSession := modulecore.NewSessionID()
	event := orchestrator.NewEventWithTraceID(previousTrace, "verification.report", "verification", "viewer",
		"passed", "CHAT", string(modulecore.NewTaskID()), string(previousSession), "viewer", "cmd:previous-owner")
	if err := deps.eventRelay.OnEvent(event); err != nil {
		t.Fatalf("publish previous verification report while Mio is held: %v", err)
	}
	events, _, err := deps.eventRelay.archive.ReplayPage(ctx, 0, 0, 8)
	if err != nil || len(events) != 1 || events[0].EventID != event.EventID || events[0].TraceID != previousTrace {
		t.Fatalf("previous verification report missing from durable replay: events=%+v error=%v", events, err)
	}

	<-admission.active
	previousReleased = true
	select {
	case response := <-sent:
		if response.Code != http.StatusOK {
			t.Fatalf("follow-up status=%d body=%s", response.Code, response.Body.String())
		}
	case <-ctx.Done():
		t.Fatal("follow-up did not receive acceptance after Mio released")
	}
	select {
	case got := <-processor.requests:
		if got.ChatID != "cmd:ren" || got.SessionID == "" || got.SessionID == string(previousSession) || got.TraceID == string(previousTrace) {
			t.Fatalf("follow-up lost its independent session or trace: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("follow-up did not start; it may have attempted to acquire Mio twice")
	}
	select {
	case <-admission.released:
	case <-ctx.Done():
		t.Fatal("follow-up did not release Mio after completing")
	}

	rejectedCtx, cancelRejected := context.WithCancel(ctx)
	defer cancelRejected()
	cancelingAdmission := admission
	cancelingAdmission.afterAcquire = cancelRejected
	deps.agentAdmission = cancelingAdmission
	rejected := httptest.NewRecorder()
	handler.ServeHTTP(rejected, newRequest(rejectedCtx))
	if rejected.Code != http.StatusServiceUnavailable {
		t.Fatalf("canceled ingress status=%d body=%s", rejected.Code, rejected.Body.String())
	}
	select {
	case <-admission.released:
	default:
		t.Fatal("cancellation between actor and relay admission leaked the actor")
	}
	select {
	case <-processor.requests:
		t.Fatal("canceled ingress reached the processor")
	default:
	}

	deps.agentAdmission = admission
	retry := httptest.NewRecorder()
	handler.ServeHTTP(retry, newRequest(ctx))
	if retry.Code != http.StatusOK {
		t.Fatalf("next ingress after cancellation status=%d body=%s", retry.Code, retry.Body.String())
	}
	select {
	case <-admission.released:
	case <-ctx.Done():
		t.Fatal("next ingress did not finish after cancellation")
	}
}
