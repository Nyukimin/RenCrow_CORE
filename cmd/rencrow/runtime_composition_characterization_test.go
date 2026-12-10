package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
	domaintransport "github.com/Nyukimin/RenCrow_CORE/internal/domain/transport"
)

// TestCurrentBehavior_ShutdownCloseOrder records the current close order of the
// hooks Shutdown calls when the optional services are present and the heartbeat
// drain succeeds. It does not decide that this order is the desired contract.
func TestCurrentBehavior_ShutdownCloseOrder(t *testing.T) {
	var order []string
	mark := func(name string) {
		order = append(order, name)
	}
	deps := &Dependencies{
		gmailDiaryWriter:              orderCloser{name: "gmailDiaryWriter", mark: mark},
		worldProjectionClose:          func() error { mark("worldProjectionClose"); return nil },
		sttRecorderClose:              func(context.Context) error { mark("sttRecorderClose"); return nil },
		memoryPromotionCancel:         func() { mark("memoryPromotionCancel") },
		personRelatedSummaryCancel:    func() { mark("personRelatedSummaryCancel") },
		personRelatedIdentityCancel:   func() { mark("personRelatedIdentityCancel") },
		personRelatedCollectionCancel: func() { mark("personRelatedCollectionCancel") },
		advisorScoreCancel:            func() { mark("advisorScoreCancel") },
		pronunciationCheckCancel:      func() { mark("pronunciationCheckCancel") },
		conversationBackgroundStop:    func() { mark("conversationBackgroundStop") },
		advisorCloser:                 orderCloser{name: "advisorCloser", mark: mark},
		researchCloser:                orderCloser{name: "researchCloser", mark: mark},
		durableStoreCloser:            orderCloser{name: "durableStoreCloser", mark: mark},
		conversationArchiveCloser:     orderCloser{name: "conversationArchiveCloser", mark: mark},
		conversationCloser:            orderCloser{name: "conversationCloser", mark: mark},
		knowledgeMemoryToolStore:      orderCloser{name: "knowledgeMemoryToolStore", mark: mark},
		knowledgeMemoryViewerStore:    orderCloser{name: "knowledgeMemoryViewerStore", mark: mark},
		sshTransports: map[string]domaintransport.Transport{
			"node-a": orderTransport{name: "ssh:node-a", mark: mark},
		},
		superAgentStateCloser: orderCloser{name: "superAgentStateCloser", mark: mark},
	}
	deps.Shutdown()
	want := []string{
		"gmailDiaryWriter",
		"worldProjectionClose",
		"sttRecorderClose",
		"memoryPromotionCancel",
		"personRelatedSummaryCancel",
		"personRelatedIdentityCancel",
		"personRelatedCollectionCancel",
		"advisorScoreCancel",
		"pronunciationCheckCancel",
		"conversationBackgroundStop",
		"advisorCloser",
		"researchCloser",
		"durableStoreCloser",
		"conversationArchiveCloser",
		"conversationCloser",
		"knowledgeMemoryToolStore",
		"knowledgeMemoryViewerStore",
		"ssh:node-a",
		"superAgentStateCloser",
	}
	if stringsJoin(order) != stringsJoin(want) {
		t.Fatalf("current shutdown order:\n%s", stringsJoin(order))
	}
}

func TestCurrentBehavior_EmptyShutdownCompletes(t *testing.T) {
	(&Dependencies{}).Shutdown()
}

// TestCurrentBehavior_ViewerBaseRouteRegistration records which viewer base
// patterns register when optional composition dependencies are absent.
func TestCurrentBehavior_ViewerBaseRouteRegistration(t *testing.T) {
	mux := http.NewServeMux()
	registerViewerBaseRoutes(mux, &config.Config{}, &Dependencies{eventHub: viewer.NewEventHub(1)}, viewer.DebugSystemOptions{})
	registered := []string{
		"/viewer",
		"/viewer/x-bookmarks",
		"/viewer/tts/evaluation",
		"/viewer/assets/",
		"/viewer/runtime-config",
		"/viewer/logo.png",
		"/viewer/mio-lipsync-closed.svg",
		"/viewer/mio-lipsync-open.svg",
		"/viewer/mio-portrait.png",
		"/viewer/shiro-portrait.png",
		"/viewer/shiro-lipsync-closed.svg",
		"/viewer/shiro-lipsync-open.svg",
		"/viewer/character/state",
		"/viewer/character/manifest",
		"/viewer/character/layered/state",
		"/viewer/character/layered/mouth",
		"/viewer/character/layered/manifest",
		"/viewer/live2d/character",
		"/viewer/live2d/embed",
		"/viewer/live2d/asset",
		"/viewer/live2d/emotion",
		"/viewer/events",
		"/viewer/recipient-selection",
		"/viewer/debug/system",
		"/viewer/docs/search",
		"/viewer/docs/detail",
		"/viewer/assets-git/status",
		"/viewer/databases/conversation-archive",
		"/viewer/databases/glossary",
		"/viewer/databases/tool-registry",
		"/viewer/databases/catalog",
		"/viewer/capabilities",
		"/viewer/movie-catalog/person-related",
		"/viewer/movie-catalog/person-related/people",
		"/viewer/movie-catalog",
		"/viewer/movie-catalog/fetch",
		"/viewer/movie-catalog/preference",
		"/viewer/movie-catalog/topic-candidates/generate",
		"/viewer/hobby-graph",
		"/viewer/music-db",
		"/viewer/hobby-graph/bootstrap",
		"/viewer/hobby-graph/interaction",
		"/viewer/hobby-graph/relation",
		"/viewer/hobby-graph/music/import",
		"/viewer/hobby-graph/topic-candidates/generate",
		"/viewer/living/heartbeat",
		"/viewer/board/agent-work",
	}
	absent := []string{
		"/viewer/conversation/events",
		"/viewer/history-repair/jsonl",
		"/viewer/package-validation",
		"/viewer/extensions/health",
		"/viewer/otel/export",
		"/viewer/artifact-cleanup",
		"/viewer/character-runtime",
	}
	for _, path := range registered {
		if got := routePattern(mux, path); got != path {
			t.Fatalf("current registration of %s is %q", path, got)
		}
	}
	for _, path := range absent {
		if got := routePattern(mux, path); got != "" {
			t.Fatalf("current registration of absent %s is %q", path, got)
		}
	}
}

func routePattern(mux *http.ServeMux, path string) string {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	_, pattern := mux.Handler(req)
	return pattern
}

type orderCloser struct {
	name string
	mark func(string)
}

func (c orderCloser) Close() error {
	c.mark(c.name)
	return nil
}

type orderTransport struct {
	name string
	mark func(string)
}

func (t orderTransport) Send(context.Context, domaintransport.Message) error { return nil }
func (t orderTransport) Receive(context.Context) (domaintransport.Message, error) {
	return domaintransport.Message{}, nil
}
func (t orderTransport) Close() error {
	t.mark(t.name)
	return nil
}
func (t orderTransport) IsHealthy() bool { return true }

func stringsJoin(items []string) string {
	out := ""
	for i, item := range items {
		if i > 0 {
			out += "\n"
		}
		out += item
	}
	return out
}
