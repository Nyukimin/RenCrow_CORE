package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	"github.com/google/uuid"
)

// CORE must already be stopped by the installation owner. A successful
// connection is an immediate refusal; ambiguous transport failure is not
// proof that the service is stopped. The deployment owner must also keep the
// original service registration closed throughout this initialization.
func offlineLiveControlListenerClosed(host string, port int) bool {
	if port < 1 || port > 65535 {
		return false
	}
	var addresses []string
	switch strings.TrimSpace(host) {
	case "0.0.0.0", "127.0.0.1":
		addresses = []string{"127.0.0.1"}
	case "::1":
		addresses = []string{"::1"}
	case "::", "localhost":
		addresses = []string{"127.0.0.1", "::1"}
	default:
		return false
	}
	for _, addr := range addresses {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(addr, strconv.Itoa(port)), 750*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return false
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return false
		}
	}
	return true
}

// initOfflineLiveAgentDrain provisions only a never-initialized private
// namespace using the same scheduler CAS and durable state store as the live
// API. It cannot reset old intent, stop processes, change actor-specific
// state, edit configuration or initialize a live service. A partially
// initialized directory is retained and subsequently fails closed.
func initOfflineLiveAgentDrain(cfg *config.Config, token []byte) error {
	if cfg == nil || !cfg.LocalAgentOps.Enabled || !cfg.Heartbeat.AgentSchedulerEnabled || len(token) == 0 || os.Geteuid() == 0 {
		return agentheartbeat.ErrLiveControlUnavailable
	}
	if !offlineLiveControlListenerClosed(cfg.Server.Host, cfg.Server.Port) {
		return agentheartbeat.ErrLiveControlUnavailable
	}
	store, v, err := newLiveAgentControlStore(cfg.WorkspaceDir)
	if err != nil || store == nil || v.Revision != 0 || store.previous != nil {
		return agentheartbeat.ErrLiveControlUnavailable
	}
	dir := filepath.Dir(store.path)
	parent := filepath.Dir(dir)
	before, err := os.Lstat(parent)
	if err != nil || !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
		return agentheartbeat.ErrLiveControlUnavailable
	}
	// Exclusive creation is the one-time provision marker. Existing intent,
	// even a directory with a lost state file, is never overwritten.
	if err := os.Mkdir(dir, 0700); err != nil {
		return agentheartbeat.ErrLiveControlUnavailable
	}
	after, err := os.Lstat(parent)
	if err != nil || !os.SameFile(before, after) {
		return agentheartbeat.ErrLiveControlUnavailable
	}
	p, err := os.Open(parent)
	if err != nil {
		return agentheartbeat.ErrLiveControlUnavailable
	}
	err = p.Sync()
	closeErr := p.Close()
	if err != nil || closeErr != nil {
		return agentheartbeat.ErrLiveControlUnavailable
	}
	s := agentheartbeat.New(agentHeartbeatActorIDs, agentheartbeat.Sources{}, nil)
	if err = s.InstallLiveControl(v, store.save); err != nil {
		return err
	}
	hold := true
	result, err := s.ApplyLiveControl(context.Background(), agentheartbeat.LiveControlCommand{ExpectedRevision: 0, RequestID: uuid.NewString(), AutonomousDrain: &hold})
	if err != nil || result.Revision != 1 || !result.Available || !result.AutonomousDrain {
		return agentheartbeat.ErrLiveControlUnavailable
	}
	return nil
}
