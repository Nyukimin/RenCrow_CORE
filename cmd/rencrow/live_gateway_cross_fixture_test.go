package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	domainhealth "github.com/Nyukimin/RenCrow_CORE/internal/domain/health"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
)

// Opt-in isolated cross-module test. Never contact a deployed Gateway or use
// a real owner token. The explicit synthetic fixture is created by the sibling
// Gateway test runner, and must contain only its two toy target IDs.
func TestLiveControlRealGatewayFixture(t *testing.T) {
	addr := os.Getenv("RENCROW_TEST_LIVE_GATEWAY_URL")
	keyFile := os.Getenv("RENCROW_TEST_LIVE_GATEWAY_TOKEN_FILE")
	if addr == "" && keyFile == "" {
		t.Skip("isolated sibling Gateway fixture not requested")
	}
	u, e := url.Parse(addr)
	if e != nil || u == nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.User != nil || u.Path != "" {
		t.Fatal("fixture URL not ephemeral loopback")
	}
	port, e := strconv.Atoi(u.Port())
	if e != nil || port < 49152 {
		t.Fatal("fixture port not ephemeral")
	}
	if filepath.Base(keyFile) != "owner.token" || !strings.HasPrefix(filepath.Base(filepath.Dir(keyFile)), "core-cross-") || filepath.Base(filepath.Dir(filepath.Dir(keyFile))) != "gateway-fixture" {
		t.Fatal("not the synthetic fixture credential path")
	}
	key, e := readAgentOpsToken(keyFile)
	if e != nil {
		t.Fatal("synthetic fixture credential unavailable")
	}
	cfg := &config.Config{LLMGateway: config.LLMGatewayConfig{Enabled: true, LiveControlEnabled: true, BaseURL: addr}, LocalAgentOps: config.LocalAgentOpsConfig{Enabled: true}}
	g, e := newLiveGatewayOwnerClient(cfg, key, 5*time.Second)
	if e != nil {
		t.Fatal(e)
	}
	v, _, e := g.snapshot(context.Background())
	if e != nil || len(v.EnabledTargets) != 2 || !v.EnabledTargets["fixture_a"] || !v.EnabledTargets["fixture_b"] || v.Aliases["worker"].TargetID != "fixture_a" {
		t.Fatal("refusing nonfixture target topology", e)
	}
	s := agentheartbeat.New([]string{"mio", "shiro"}, agentheartbeat.Sources{}, nil)
	if e = s.InstallLiveControl(agentheartbeat.NewLiveControlState(), func(agentheartbeat.LiveControlState) error { return nil }); e != nil {
		t.Fatal(e)
	}
	srv := httptest.NewServer(withInteractionProfileGuard(newRuntimeControlHandler(s, g, key)))
	defer srv.Close()
	core, _ := url.Parse(srv.URL)
	cfg.Server.Port, _ = strconv.Atoi(core.Port())
	invoke := func(args ...string) []byte {
		t.Helper()
		a, e := parseLiveControlCLI(args)
		if e != nil {
			t.Fatal(e)
		}
		var out bytes.Buffer
		if e = executeLiveControlCLI(a, cfg, key, &out); e != nil {
			t.Fatalf("control %v failed: %v", args, e)
		}
		return out.Bytes()
	}
	invoke("agent", "shiro", "off")
	if _, e = s.Acquire(context.Background(), "shiro", domaintask.PriorityHigh); e != agentheartbeat.ErrActorDisabled {
		t.Fatal("real CLI owner gate did not disable actor", e)
	}
	invoke("agent", "shiro", "on")
	release, e := s.Acquire(context.Background(), "shiro", domaintask.PriorityHigh)
	if e != nil {
		t.Fatal(e)
	}
	release()
	invoke("drain", "on")
	if s.CanStartIdle("mio") {
		t.Fatal("autonomous admission open during drain")
	}
	invoke("drain", "off")
	aliasCheck := &liveGatewayHealthCheck{client: g, alias: "worker"}
	targetCheck := &liveGatewayHealthCheck{client: g}
	if aliasCheck.Run(context.Background()).Status != domainhealth.StatusOK || targetCheck.Run(context.Background()).Status != domainhealth.StatusOK {
		t.Fatal("fixture health baseline did not match owner intent")
	}
	invoke("llm", "alias", "worker", "off")
	r := aliasCheck.Run(context.Background())
	if r.Status != domainhealth.StatusOK || r.Details["intentional_off"] != true {
		t.Fatalf("explicit OFF was not healthy: %+v", r)
	}
	invoke("llm", "alias", "worker", "on")
	b := invoke("llm", "switch", "worker", "fixture_b", "fixture-b--mock-gpu")
	v = liveGatewaySnapshot{}
	if json.Unmarshal(b, &v) != nil || v.Aliases["worker"].TargetID != "fixture_b" {
		t.Fatal("real Gateway alias switch did not commit")
	}
	// A real public inference call hits the toy backend; it is not a physical
	// model load. Do not expose arbitrary output or credentials.
	body := strings.NewReader(`{"model":"worker","messages":[{"role":"user","content":"test fixture only"}],"max_tokens":8,"stream":false}`)
	cli := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	rq, _ := http.NewRequest("POST", addr+"/v1/chat/completions", body)
	rq.Header.Set("Content-Type", "application/json")
	resp, e := cli.Do(rq)
	if e != nil {
		t.Fatal(e)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 65536))
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("toy inference after switch HTTP %d", resp.StatusCode)
	}
	invoke("llm", "target", "fixture_b", "off")
	r = aliasCheck.Run(context.Background())
	if r.Status != domainhealth.StatusOK || r.Details["intentional_off"] != true || targetCheck.Run(context.Background()).Status != domainhealth.StatusOK {
		t.Fatal("explicit target OFF did not reconcile CORE health")
	}
	invoke("llm", "rollback")
	r = aliasCheck.Run(context.Background())
	if r.Status != domainhealth.StatusOK || r.Details["intentional_off"] != nil {
		t.Fatal("rollback failed to restore logical alias")
	}
	b = invoke("llm", "restore", "worker")
	v = liveGatewaySnapshot{}
	if json.Unmarshal(b, &v) != nil || v.Aliases["worker"].TargetID != "fixture_a" {
		t.Fatal("boot alias restore did not apply")
	}
}
