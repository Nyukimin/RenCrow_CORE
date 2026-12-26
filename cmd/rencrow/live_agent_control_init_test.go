package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
)

func TestOfflineAgentDrainProvisioningAndRelease(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("offline initialization is deliberately owner-only, not root")
	}
	workspace := t.TempDir()
	if err := os.Mkdir(filepath.Join(workspace, "data"), 0700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{WorkspaceDir: workspace}
	cfg.LocalAgentOps.Enabled = true
	cfg.Heartbeat.AgentSchedulerEnabled = true
	cfg.Server.Host = "127.0.0.1"
	cfg.Server.Port = ln.Addr().(*net.TCPAddr).Port
	token := []byte(fixtureLiveToken)
	dir := filepath.Join(workspace, "data", "agent_runtime_control")
	if err := initOfflineLiveAgentDrain(cfg, token); err == nil {
		t.Fatal("offline provision was allowed while a listener was active")
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatal("refused provision created state")
	}
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if err := initOfflineLiveAgentDrain(cfg, nil); err == nil {
		t.Fatal("credentialless initial provision accepted")
	}
	if err := initOfflineLiveAgentDrain(cfg, token); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "state.json")
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := initOfflineLiveAgentDrain(cfg, token); err == nil {
		t.Fatal("existing owner state was overwritten")
	}
	second, _ := os.ReadFile(path)
	if !bytes.Equal(first, second) {
		t.Fatal("rejected provisioning changed owner bytes")
	}
	s := agentheartbeat.New(agentHeartbeatActorIDs, agentheartbeat.Sources{}, nil)
	configureLiveAgentControl(cfg, s)
	initial := s.LiveControlSnapshot()
	if !initial.Available || !initial.AutonomousDrain || initial.Revision != 1 || !s.AutomaticPaused("shiro") {
		t.Fatalf("boot drain not recovered: %+v", initial)
	}
	release, err := s.Acquire(context.Background(), "shiro", domaintask.PriorityHigh)
	if err != nil {
		t.Fatal("owner foreground should remain admitted", err)
	}
	release()
	if release, ok, e := s.TryAcquire(context.Background(), "shiro", domaintask.PriorityLow); e != nil || ok || release != nil {
		t.Fatal("autonomous work entered initial admission hold")
	}
	off := false
	released, err := s.ApplyLiveControl(context.Background(), agentheartbeat.LiveControlCommand{ExpectedRevision: 1, RequestID: "explicit-owner-release", AutonomousDrain: &off})
	if err != nil || !released.Available || released.AutonomousDrain || released.Revision != 2 || s.AutomaticPaused("shiro") {
		t.Fatalf("owner release failed: %v %+v", err, released)
	}
	_, recovered, err := newLiveAgentControlStore(workspace)
	if err != nil || recovered.Revision != 2 || recovered.AutonomousDrain {
		t.Fatal("release lost on restart", err)
	}
	if err := initOfflineLiveAgentDrain(cfg, token); err == nil {
		t.Fatal("released state was reset")
	}
}

func TestLiveDrainExactExpectedRevision(t *testing.T) {
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != liveAgentControlPath || r.Header.Get("Authorization") != "Bearer "+fixtureLiveToken || r.Header.Get("X-RenCrow-Interaction-Profile") != liveControlProfile {
			http.Error(w, "unexpected call", http.StatusBadRequest)
			return
		}
		if r.Method == "POST" {
			var x agentheartbeat.LiveControlCommand
			if json.NewDecoder(r.Body).Decode(&x) != nil || x.ExpectedRevision != 1 || x.AutonomousDrain == nil || *x.AutonomousDrain {
				http.Error(w, "wrong lease", http.StatusBadRequest)
				return
			}
			posts.Add(1)
			_ = json.NewEncoder(w).Encode(agentheartbeat.LiveControlSnapshot{Available: true, Revision: 2})
			return
		}
		_ = json.NewEncoder(w).Encode(agentheartbeat.LiveControlSnapshot{Available: true, Revision: 1, AutonomousDrain: true})
	}))
	defer server.Close()
	cfg := &config.Config{}
	cfg.LocalAgentOps.Enabled = true
	cfg.Server.Port = server.Listener.Addr().(*net.TCPAddr).Port
	for _, arg := range []string{"bad", "-1", "01"} {
		if _, err := parseLiveControlCLI([]string{"drain", "off", "--expected-revision", arg}); err == nil {
			t.Fatal("invalid expected revision accepted", arg)
		}
	}
	stale, err := parseLiveControlCLI([]string{"drain", "off", "--expected-revision", "2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := executeLiveControlCLI(stale, cfg, []byte(fixtureLiveToken), new(bytes.Buffer)); err == nil || posts.Load() != 0 {
		t.Fatal("unexpected revision sent mutation")
	}
	exact, err := parseLiveControlCLI([]string{"drain", "off", "--expected-revision", "1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := executeLiveControlCLI(exact, cfg, []byte(fixtureLiveToken), new(bytes.Buffer)); err != nil || posts.Load() != 1 {
		t.Fatal("exact revision did not pass", err)
	}
}
