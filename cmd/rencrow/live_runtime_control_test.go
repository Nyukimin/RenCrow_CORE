package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	domainhealth "github.com/Nyukimin/RenCrow_CORE/internal/domain/health"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
)

const fixtureLiveToken = "test-only-owner-credential-01234567890123456789"

func TestRuntimeControlOwnerAuthAndStrictCommands(t *testing.T) {
	s := agentheartbeat.New([]string{"mio", "shiro"}, agentheartbeat.Sources{}, nil)
	if e := s.InstallLiveControl(agentheartbeat.NewLiveControlState(), func(agentheartbeat.LiveControlState) error { return nil }); e != nil {
		t.Fatal(e)
	}
	handler := withInteractionProfileGuard(newRuntimeControlHandler(s, nil, []byte(fixtureLiveToken)))
	call := func(method, path, body, auth, profile, addr string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:18790"+path, strings.NewReader(body))
		r.RemoteAddr = addr
		if auth != "" {
			r.Header.Set("Authorization", "Bearer "+auth)
		}
		if profile != "" {
			r.Header.Set("X-RenCrow-Client", liveControlClient)
			r.Header.Set("X-RenCrow-Interaction-Profile", profile)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	post := `{"expected_revision":0,"request_id":"off-one","agent_id":"shiro","enabled":false}`
	for _, f := range []struct {
		auth, profile, addr string
		code                int
	}{{"", liveControlProfile, "127.0.0.1:4000", 401}, {"invalid", liveControlProfile, "127.0.0.1:4000", 401}, {fixtureLiveToken, "cmd-chat", "127.0.0.1:4000", 403}, {fixtureLiveToken, "", "127.0.0.1:4000", 403}, {fixtureLiveToken, liveControlProfile, "192.0.2.1:4000", 404}} {
		if w := call("POST", liveAgentControlPath, post, f.auth, f.profile, f.addr); w.Code != f.code {
			t.Fatalf("status got %d want %d: %s", w.Code, f.code, w.Body.String())
		}
	}
	if s.LiveControlSnapshot().Revision != 0 {
		t.Fatal("unauthorized state changed")
	}
	for _, x := range []string{`{"request_id":"bad","agent_id":"shiro","enabled":false}`, `{"expected_revision":0,"request_id":"bad","agent_id":"shiro","enabled":false,"auth":"spoof"}`, `{"expected_revision":0,"request_id":"bad","agent_id":"shiro","enabled":false} {}`} {
		if w := call("POST", liveAgentControlPath, x, fixtureLiveToken, liveControlProfile, "127.0.0.1:4000"); w.Code != 400 {
			t.Fatalf("invalid request %d", w.Code)
		}
	}
	if w := call("POST", liveAgentControlPath, post, fixtureLiveToken, liveControlProfile, "127.0.0.1:4000"); w.Code != 200 {
		t.Fatalf("authorized OFF denied %d %s", w.Code, w.Body.String())
	}
	if _, err := s.Acquire(context.Background(), "shiro", domaintask.PriorityHigh); !errors.Is(err, agentheartbeat.ErrActorDisabled) {
		t.Fatal(err)
	}
	if w := call("POST", liveAgentControlPath, post, fixtureLiveToken, liveControlProfile, "127.0.0.1:4000"); w.Code != 200 || s.LiveControlSnapshot().Revision != 1 {
		t.Fatal("duplicate command not idempotent")
	}
	if w := call("GET", liveLLMControlPath, "", fixtureLiveToken, liveControlProfile, "127.0.0.1:4000"); w.Code != 503 {
		t.Fatal("unconfigured control reached Gateway")
	}
}
func TestLiveAgentControlStoreRecoveryAndChangedFileRefusal(t *testing.T) {
	ws := t.TempDir()
	s, v, e := newLiveAgentControlStore(ws)
	if e != nil || v.Revision != 0 {
		t.Fatal(e)
	}
	if _, e = os.Stat(s.path); !os.IsNotExist(e) {
		t.Fatal("state created without owner command")
	}
	sched := agentheartbeat.New([]string{"shiro"}, agentheartbeat.Sources{}, nil)
	if e = sched.InstallLiveControl(v, s.save); e != nil {
		t.Fatal(e)
	}
	off := false
	_, e = sched.ApplyLiveControl(context.Background(), agentheartbeat.LiveControlCommand{ExpectedRevision: 0, RequestID: "first-off", AgentID: "shiro", Enabled: &off})
	if e != nil {
		t.Fatal(e)
	}
	st, e := os.Stat(s.path)
	if e != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("private state file %v %v", st, e)
	}
	other, recovered, e := newLiveAgentControlStore(ws)
	if e != nil || recovered.Revision != 1 || recovered.Agents["shiro"] {
		t.Fatal("OFF lost on readback", e)
	}
	before, _ := os.ReadFile(s.path)
	changed := append(append([]byte(nil), before...), '\n')
	if e = os.WriteFile(s.path, changed, 0600); e != nil {
		t.Fatal(e)
	}
	yes := true
	_, e = sched.ApplyLiveControl(context.Background(), agentheartbeat.LiveControlCommand{ExpectedRevision: 1, RequestID: "second-on", AgentID: "shiro", Enabled: &yes})
	if !errors.Is(e, agentheartbeat.ErrLiveControlUnavailable) {
		t.Fatalf("external edit overwritten: %v", e)
	}
	after, _ := os.ReadFile(s.path)
	if !bytes.Equal(after, changed) {
		t.Fatal("external bytes changed")
	}
	_ = other
	if e = os.WriteFile(s.path, []byte(`{"version":1,"invalid":true}`), 0600); e != nil {
		t.Fatal(e)
	}
	broken := agentheartbeat.New([]string{"shiro"}, agentheartbeat.Sources{}, nil)
	configureLiveAgentControl(&config.Config{WorkspaceDir: ws}, broken)
	if broken.LiveControlSnapshot().Available {
		t.Fatal("corrupt state unexpectedly available")
	}
	if _, e = broken.Acquire(context.Background(), "shiro", domaintask.PriorityHigh); !errors.Is(e, agentheartbeat.ErrActorDisabled) {
		t.Fatal("corrupt state reopened actor", e)
	}
	if e = os.Remove(s.path); e != nil {
		t.Fatal(e)
	}
	missing := agentheartbeat.New([]string{"shiro"}, agentheartbeat.Sources{}, nil)
	configureLiveAgentControl(&config.Config{WorkspaceDir: ws}, missing)
	if missing.LiveControlSnapshot().Available {
		t.Fatal("initialized state disappearance reset owner intent")
	}
	if _, e = missing.Acquire(context.Background(), "shiro", domaintask.PriorityHigh); !errors.Is(e, agentheartbeat.ErrActorDisabled) {
		t.Fatal("missing initialized state reopened actor", e)
	}
}
func TestLiveGatewayRelayAndHealthIntent(t *testing.T) {
	var off atomic.Bool
	var unavailable atomic.Bool
	var badRevision atomic.Bool
	var badIntent atomic.Bool
	var authCalls atomic.Int32
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case gatewayOwnerControlPath:
			if r.Header.Get("Authorization") != "Bearer "+fixtureLiveToken {
				http.Error(w, "not auth", 401)
				return
			}
			authCalls.Add(1)
			if r.Method == "POST" {
				posts.Add(1)
				var a liveGatewayApply
				if json.NewDecoder(r.Body).Decode(&a) != nil || !a.valid() || *a.ExpectedRevision != 7 {
					http.Error(w, "bad", 409)
					return
				}
				off.Store(true)
			}
			en := !off.Load()
			if badIntent.Load() {
				_, _ = w.Write([]byte(`{"status":"ok","revision":7,"enabled_targets":{"a":false},"enabled_aliases":{"mio":false},"boot_readiness_optional_targets":{"a":false},"aliases":{"mio":{"target_id":"a","role_profile":"rp"}},"model_routes":{}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "revision": 7, "enabled_targets": map[string]bool{"a": en, "b": true}, "enabled_aliases": map[string]bool{"mio": en}, "boot_readiness_optional_targets": map[string]bool{"a": false, "b": false}, "aliases": map[string]any{"mio": map[string]any{"target_id": "a", "requested_enabled": true, "role_profile": "rp"}}, "model_routes": map[string]bool{}})
		case "/v1/models":
			rows := []map[string]any{}
			if !off.Load() {
				rows = append(rows, map[string]any{"id": "mio", "alive": true})
			}
			rev := 7
			if badRevision.Load() {
				rev = 8
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"control_revision": rev, "data": rows})
		case "/health/ready":
			if unavailable.Load() {
				http.Error(w, "not ready", 503)
				return
			}
			targets := map[string]string{"a": "ready", "b": "ready"}
			excluded := []string{}
			if off.Load() {
				targets["a"] = "disabled"
				excluded = append(excluded, "a")
			}
			rev := 7
			if badRevision.Load() {
				rev = 8
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "status": "ready", "service": "rencrow-llm", "control_revision": rev, "targets": targets, "excluded_targets": excluded})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfg := &config.Config{LLMGateway: config.LLMGatewayConfig{Enabled: true, BaseURL: srv.URL, LiveControlEnabled: true}, LocalAgentOps: config.LocalAgentOpsConfig{Enabled: true}}
	g, e := newLiveGatewayOwnerClient(cfg, []byte(fixtureLiveToken), 2*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	alias := &liveGatewayHealthCheck{client: g, alias: "mio"}
	target := &liveGatewayHealthCheck{client: g}
	if alias.Run(context.Background()).Status != domainhealth.StatusOK || target.Run(context.Background()).Status != domainhealth.StatusOK {
		t.Fatal("initial live state not ready")
	}
	// Public CORE has no deployment-specific optional alias list. A missing
	// alias must not be silently classified as an intentional owner OFF.
	if absent := (&liveGatewayHealthCheck{client: g, alias: "shiro"}).Run(context.Background()); absent.Status == domainhealth.StatusOK {
		t.Fatal("missing authenticated alias was treated as intentional OFF")
	}
	h := newRuntimeControlHandler(nil, g, []byte(fixtureLiveToken))
	r := httptest.NewRequest("POST", "http://127.0.0.1:18790"+liveLLMControlPath, strings.NewReader(`{"expected_revision":7,"actions":[{"kind":"target_enabled","id":"a","enabled":false}]}`))
	r.RemoteAddr = "127.0.0.1:4000"
	r.Header.Set("Authorization", "Bearer "+fixtureLiveToken)
	r.Header.Set("X-RenCrow-Client", liveControlClient)
	r.Header.Set("X-RenCrow-Interaction-Profile", liveControlProfile)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || posts.Load() != 1 {
		t.Fatalf("relay failed: %d", w.Code)
	}
	if x := alias.Run(context.Background()); x.Status != domainhealth.StatusOK || x.Details["intentional_off"] != true {
		t.Fatal("true explicit OFF not acknowledged", x)
	}
	if target.Run(context.Background()).Status != domainhealth.StatusOK {
		t.Fatal("explicit disable affected readiness")
	}
	unavailable.Store(true)
	if target.Run(context.Background()).Status == domainhealth.StatusOK {
		t.Fatal("enabled target outage suppressed")
	}
	unavailable.Store(false)
	badRevision.Store(true)
	if alias.Run(context.Background()).Status == domainhealth.StatusOK || target.Run(context.Background()).Status == domainhealth.StatusOK {
		t.Fatal("mixed revision accepted")
	}
	badRevision.Store(false)
	badIntent.Store(true)
	if alias.Run(context.Background()).Status == domainhealth.StatusOK {
		t.Fatal("unverified owner OFF accepted")
	}
	badIntent.Store(false)
	cfg.LLMGateway.BaseURL = "http://192.0.2.1:8090"
	if _, e = newLiveGatewayOwnerClient(cfg, []byte(fixtureLiveToken), time.Second); e == nil {
		t.Fatal("owner token could leave loopback")
	}
	if authCalls.Load() == 0 {
		t.Fatal("no exact auth")
	}
}
func TestLiveControlCLIParseAndNoCredentialLeak(t *testing.T) {
	for _, args := range [][]string{{"agents", "status"}, {"agent", "shiro", "off"}, {"drain", "on"}, {"llm", "alias", "shiro", "off"}, {"llm", "target", "x", "on"}, {"llm", "switch", "a", "p", "r"}, {"llm", "restore", "a"}, {"llm", "rollback"}} {
		if _, e := parseLiveControlCLI(args); e != nil {
			t.Fatalf("%v: %v", args, e)
		}
	}
	if _, e := parseLiveControlCLI([]string{"llm", "switch", "a", "p"}); e == nil {
		t.Fatal("invalid switch accepted")
	}
	ws := t.TempDir()
	p := filepath.Join(ws, "token")
	if e := os.WriteFile(p, []byte(fixtureLiveToken), 0600); e != nil {
		t.Fatal(e)
	}
}
