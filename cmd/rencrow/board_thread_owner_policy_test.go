package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/conversationruntime"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/agent"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/eventstore"
)

func TestBoardThreadSlotsActualOwnerHTTPAndPrivateDurableRoundTrip(t *testing.T) {
	ws := t.TempDir()
	store, state, err := newLiveAgentControlStore(ws)
	if err != nil {
		t.Fatal(err)
	}
	s := agentheartbeat.New([]string{"shiro", "mio"}, agentheartbeat.Sources{BoardBatchActors: map[string]bool{"shiro": true}}, nil)
	if err = s.InstallLiveControl(state, store.save); err != nil {
		t.Fatal(err)
	}
	handler := withInteractionProfileGuard(newRuntimeControlHandler(s, nil, []byte(fixtureLiveToken)))
	call := func(body, token, profile, addr string) int {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18790"+liveAgentControlPath, strings.NewReader(body))
		r.RemoteAddr = addr
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		if profile != "" {
			r.Header.Set("X-RenCrow-Client", liveControlClient)
			r.Header.Set("X-RenCrow-Interaction-Profile", profile)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}
	good := `{"expected_revision":0,"request_id":"board-2","agent_id":"shiro","board_thread_slots":2}`
	if call(good, "", liveControlProfile, "127.0.0.1:4000") != 401 ||
		call(good, fixtureLiveToken, "cmd-chat", "127.0.0.1:4000") != 403 ||
		call(good, fixtureLiveToken, liveControlProfile, "192.0.2.1:4000") != 404 {
		t.Fatal("owner policy bypass")
	}
	for _, bad := range []string{
		`{"expected_revision":0,"request_id":"board-invalid","agent_id":"mio","board_thread_slots":2}`,
		`{"expected_revision":0,"request_id":"board-dup","agent_id":"shiro","board_thread_slots":1,"Board_Thread_Slots":2}`,
		`{"expected_revision":0,"request_id":"board-mixed","agent_id":"shiro","board_thread_slots":2,"enabled":false}`,
	} {
		if call(bad, fixtureLiveToken, liveControlProfile, "127.0.0.1:4000") != 400 {
			t.Fatal("invalid/ambiguous/wrong actor policy accepted")
		}
	}
	if s.LiveControlSnapshot().Revision != 0 {
		t.Fatal("invalid mutation changed durable revision")
	}
	if call(good, fixtureLiveToken, liveControlProfile, "127.0.0.1:4000") != 200 || s.BoardThreadSlots("shiro") != 2 {
		t.Fatal("requested owner slot not committed")
	}
	_, recovered, err := newLiveAgentControlStore(ws)
	if err != nil || recovered.Revision != 1 || recovered.BoardThreadSlots["shiro"] != 2 {
		t.Fatal("private state readback mismatch")
	}

	// Explicit CLI also uses the owner CAS route, no OS command required.
	a, err := parseLiveControlCLI([]string{"board-thread-slots", "shiro", "2"})
	if err != nil || a.path != liveAgentControlPath || a.agent.BoardThreadSlots == nil || *a.agent.BoardThreadSlots != 2 {
		t.Fatal("missing CLI owner contract")
	}
	if _, err = parseLiveControlCLI([]string{"board-thread-slots", "shiro", "3"}); err == nil {
		t.Fatal("CLI accepted unsupported slot count")
	}
}

func gatewayCapacityOwnerFixture() liveGatewaySnapshot {
	revision := uint64(9)
	target, group, effective := 3, 2, 2
	enabled := true
	return liveGatewaySnapshot{Status: "ok", Revision: &revision, EnabledTargets: map[string]bool{"physical": true}, BootOptionalTargets: map[string]bool{"physical": false}, EnabledAliases: map[string]bool{"shiro": true}, Aliases: map[string]liveGatewayAlias{"shiro": {TargetID: "physical", RoleProfile: "fixture-role", AgentID: "shiro", ExecutionRole: "chatworker", RequestedEnabled: &enabled, TargetCapacity: &target, ResourceGroup: "shared", ResourceGroupCapacity: &group, EffectiveCapacity: &effective, CapacityState: "last_observed_usable"}}, ModelRoutes: map[string]bool{}}
}
func TestBoardThreadCapacityUsesActualOwnerProjectionAndFailsClosed(t *testing.T) {
	good := gatewayCapacityOwnerFixture()
	if cap, err := boardThreadCapacityFromOwner(good, "shiro"); err != nil || cap.effective != 2 || cap.targetCapacity != 3 || cap.groupCapacity != 2 || cap.revision != 9 {
		t.Fatalf("wrong verified gate: %v %v", cap, err)
	}
	for _, modify := range []func(*liveGatewaySnapshot){
		func(s *liveGatewaySnapshot) {
			a := s.Aliases["shiro"]
			a.CapacityState = "unknown"
			s.Aliases["shiro"] = a
		},
		func(s *liveGatewaySnapshot) { a := s.Aliases["shiro"]; a.TargetCapacity = nil; s.Aliases["shiro"] = a },
		func(s *liveGatewaySnapshot) {
			a := s.Aliases["shiro"]
			a.ResourceGroupCapacity = nil
			s.Aliases["shiro"] = a
		},
		func(s *liveGatewaySnapshot) {
			a := s.Aliases["shiro"]
			n := 3
			a.EffectiveCapacity = &n
			s.Aliases["shiro"] = a
		},
		func(s *liveGatewaySnapshot) { a := s.Aliases["shiro"]; a.AgentID = "mio"; s.Aliases["shiro"] = a },
		func(s *liveGatewaySnapshot) {
			a := s.Aliases["shiro"]
			a.ExecutionRole = "worker"
			s.Aliases["shiro"] = a
		},
		func(s *liveGatewaySnapshot) { s.EnabledTargets["physical"] = false; s.EnabledAliases["shiro"] = false },
	} {
		fixture := gatewayCapacityOwnerFixture()
		modify(&fixture)
		if _, err := boardThreadCapacityFromOwner(fixture, "shiro"); err == nil {
			t.Fatal("unverified resource or role admitted")
		}
	}
	if _, err := boardThreadCapacityFromOwner(good, "mio"); err == nil {
		t.Fatal("legacy actor accepted")
	}
}
func TestBoardThreadCapacityAuthenticatesAndRequiresFreshSameRevisionHealthAndIdentity(t *testing.T) {
	for _, variant := range []string{"good", "revision", "excluded", "dead", "missing-alias"} {
		t.Run(variant, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var obj any
				switch r.URL.Path {
				case gatewayOwnerControlPath:
					if r.Header.Get("Authorization") != "Bearer "+fixtureLiveToken {
						http.Error(w, "unauthorized", 401)
						return
					}
					obj = gatewayCapacityOwnerFixture()
				case "/health/ready":
					if r.Header.Get("Authorization") != "Bearer fixture-service-token" {
						http.Error(w, "unauthorized", 401)
						return
					}
					rev := 9
					excluded := []string{}
					if variant == "revision" {
						rev = 10
					}
					if variant == "excluded" {
						excluded = []string{"physical"}
					}
					obj = map[string]any{"ok": true, "status": "ready", "service": "rencrow-llm", "control_revision": rev, "targets": map[string]string{"physical": "ready"}, "excluded_targets": excluded}
				case "/v1/models":
					if r.Header.Get("Authorization") != "Bearer fixture-service-token" {
						http.Error(w, "unauthorized", 401)
						return
					}
					alias := "shiro"
					if variant == "missing-alias" {
						alias = "other"
					}
					obj = map[string]any{"control_revision": 9, "data": []map[string]any{{"id": alias, "alive": variant != "dead"}}}
				default:
					t.Error("unexpected network endpoint")
					http.NotFound(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(obj)
			}))
			defer srv.Close()
			c := &liveGatewayOwnerClient{base: srv.URL, token: []byte(fixtureLiveToken), client: &http.Client{Timeout: time.Second}}
			cap, err := c.boardThreadRouteCapacity(context.Background(), "shiro", "fixture-service-token")
			if (variant == "good") != (err == nil) {
				t.Fatalf("wrong readiness decision: %v %v", cap, err)
			}
		})
	}
}
func TestBoardThreadReplyOnlyExcludesLegacyAndCustomEffects(t *testing.T) {
	c, _, _, _ := boardBatchWireFixture(t, true)
	if c.boardThreadReplyOnlyEligible("shiro") {
		t.Fatal("legacy/mock runtime treated as reviewed")
	}
	peer, err := agent.NewBoardPeerChatRuntime(agent.BoardPeerChatActorShiro, "synthetic persona", &boardPeerChatRuntimeProviderFake{})
	if err != nil {
		t.Fatal(err)
	}
	c.peerResponder = peer
	c.deps.PeerChat = peer
	c.deps.UsePrincipalScopedPins = true
	if !c.boardThreadReplyOnlyEligible("shiro") {
		t.Fatal("reviewed named communication-only shape refused")
	}
	c.deps.Peer.HasOutcome = func(context.Context, conversationruntime.ReadViewRequest) (bool, error) { return false, nil }
	if c.boardThreadReplyOnlyEligible("shiro") {
		t.Fatal("custom callback treated as communication-only")
	}
}

type scopedBatchStoreFixture struct{ *boardCompositionStoreFake }

func (s scopedBatchStoreFixture) PinBoardConnectionForPrincipal(context.Context, eventstore.BoardConnectionPin) (eventstore.BoardConnectionPin, error) {
	return eventstore.BoardConnectionPin{}, errors.New("unexpected fixture pin write")
}
func (s scopedBatchStoreFixture) ReadBoardConnectionPinForPrincipal(_ context.Context, id string) (eventstore.BoardConnectionPin, bool, error) {
	return s.pin, s.pin.PrincipalID == id, nil
}
func TestBoardThreadOwnerCapacityActualSchedulerWiringWithSyntheticWitness(t *testing.T) {
	c, h, o, items := boardBatchWireFixture(t, false)
	peer, err := agent.NewBoardPeerChatRuntime(agent.BoardPeerChatActorShiro, "synthetic persona", &boardPeerChatRuntimeProviderFake{})
	if err != nil {
		t.Fatal(err)
	}
	c.peerResponder = peer
	c.deps.PeerChat = peer
	c.deps.UsePrincipalScopedPins = true
	c.deps.Store = scopedBatchStoreFixture{c.deps.Store.(*boardCompositionStoreFake)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var obj any
		switch r.URL.Path {
		case gatewayOwnerControlPath:
			if r.Header.Get("Authorization") != "Bearer "+fixtureLiveToken {
				http.Error(w, "unauthorized", 401)
				return
			}
			obj = gatewayCapacityOwnerFixture()
		case "/health/ready":
			obj = map[string]any{"ok": true, "status": "ready", "service": "rencrow-llm", "control_revision": 9, "targets": map[string]string{"physical": "ready"}}
		case "/v1/models":
			obj = map[string]any{"control_revision": 9, "data": []map[string]any{{"id": "shiro", "alive": true}}}
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(obj)
	}))
	defer srv.Close()
	g := &liveGatewayOwnerClient{base: srv.URL, token: []byte(fixtureLiveToken), client: &http.Client{Timeout: time.Second}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var scheduler *agentheartbeat.Scheduler
	witness := func(cap boardThreadRouteCapacity) bool {
		return cap.revision == 9 && cap.alias == "shiro" && cap.target == "physical" && cap.effective == 2
	}
	scheduler = agentheartbeat.New([]string{"shiro"}, agentheartbeat.Sources{BoardBatchActors: map[string]bool{"shiro": true}, Board: func(ctx context.Context, actor string) (agentheartbeat.Work, bool, error) {
		return c.planOwnerBoardThreadWork(ctx, actor, scheduler, g, "fixture-service", witness)
	}}, nil)
	if err = scheduler.InstallLiveControl(agentheartbeat.NewLiveControlState(), func(agentheartbeat.LiveControlState) error { return nil }); err != nil {
		t.Fatal(err)
	}
	two := 2
	one := 1
	if _, err = scheduler.ApplyLiveControl(ctx, agentheartbeat.LiveControlCommand{ExpectedRevision: 0, RequestID: "fixture-owner-two", AgentID: "shiro", BoardThreadSlots: &two}); err != nil {
		t.Fatal(err)
	}
	w, found, err := c.planOwnerBoardThreadWork(ctx, "shiro", scheduler, g, "fixture-service", nil)
	if err != nil || !found || !strings.HasPrefix(w.ID, "board-inbox:") {
		t.Fatalf("missing physical witness did not use safe serial path: found=%t err=%v work_id=%q", found, err, w.ID)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = scheduler.Start(ctx) }()
	defer func() {
		cancel()
		<-done
		wait, cc := context.WithTimeout(context.Background(), 2*time.Second)
		defer cc()
		if err := scheduler.Wait(wait); err != nil {
			t.Errorf("scheduler wait: %v", err)
		}
	}()
	var release sync.Once
	defer release.Do(func() { close(o.releaseA1) })
	select {
	case <-o.a1Started:
	case <-time.After(2 * time.Second):
		t.Fatal("authorized A1 start timeout")
	}
	boardBatchAwait(t, "capacity-authorized B ACK while A1 waits", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.ackCalls == 1 && h.ackItemIDs[0] == items[2].ItemID
	})
	if _, err = scheduler.ApplyLiveControl(ctx, agentheartbeat.LiveControlCommand{ExpectedRevision: 1, RequestID: "fixture-owner-one", AgentID: "shiro", BoardThreadSlots: &one}); err != nil {
		t.Fatalf("disable while batch active: %v", err)
	}
	o.mu.Lock()
	bad := o.outcome[o.a1] || o.calls[o.a2] != 0
	o.mu.Unlock()
	if bad {
		t.Fatal("disabling logical slots interrupted or reordered existing work")
	}
	release.Do(func() { close(o.releaseA1) })
	boardBatchAwait(t, "legacy serial source resumes A2 after A1", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.ackCalls == 3 })
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ackItemIDs[1] != items[0].ItemID || h.ackItemIDs[2] != items[1].ItemID || h.claimCalls != 3 {
		t.Fatal("owner downgrade lost thread order or doubled claim")
	}
}

func TestBoardThreadBatchBootstrapRequiresExplicitPhysicalWitness(t *testing.T) {
	peer, err := agent.NewBoardPeerChatRuntime(agent.BoardPeerChatActorShiro, "synthetic persona", &boardPeerChatRuntimeProviderFake{})
	if err != nil {
		t.Fatal(err)
	}
	boot := &boardCommunicationBoot{peerChat: peer, inboxScope: boardInboxScope{ResponderActorID: "shiro"}, settings: boardConnectionSettings{ExpectedPrincipalID: "shiro"}}
	boots := map[string]*boardCommunicationBoot{"shiro": boot, "mio": boot, "midori": nil}
	if len(reviewedBoardThreadBatchActors(boots, nil)) != 0 {
		t.Fatal("no physical witness accidentally enabled batch capability")
	}
	got := reviewedBoardThreadBatchActors(boots, func(boardThreadRouteCapacity) bool { return true })
	if len(got) != 1 || !got["shiro"] || got["mio"] {
		t.Fatal("legacy or unconfigured actor became enabled")
	}
}
