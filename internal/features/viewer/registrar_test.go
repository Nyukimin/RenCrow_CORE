package viewer

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRegisterBaseRoutesRegistersViewerBasePaths(t *testing.T) {
	mux := http.NewServeMux()
	RegisterBaseRoutes(mux, Dependencies{Base: BaseRoutes{
		Page:                        statusHandler(http.StatusOK),
		XBookmarksPage:              statusHandler(http.StatusPartialContent),
		SpeechEvaluationPage:        statusHandler(http.StatusCreated),
		Asset:                       statusHandler(http.StatusCreated),
		RuntimeConfig:               statusHandler(http.StatusAccepted),
		Events:                      statusHandler(http.StatusNoContent),
		ConversationEventsV2:        statusHandler(http.StatusAccepted),
		ConversationArchiveDatabase: statusHandler(http.StatusNonAuthoritativeInfo),
		GlossaryDatabase:            statusHandler(http.StatusMultiStatus),
		ToolRegistryDatabase:        statusHandler(http.StatusAlreadyReported),
		DataCapabilityCatalog:       statusHandler(http.StatusIMUsed),
		RuntimeCapabilities:         statusHandler(http.StatusEarlyHints),
		PersonRelatedCatalog:        statusHandler(http.StatusAlreadyReported),
		MusicDB:                     statusHandler(http.StatusOK),
		LivingHeartbeat:             statusHandler(http.StatusOK),
		BoardAgentWork:              statusHandler(http.StatusOK),
	}})

	tests := []struct {
		path string
		want int
	}{
		{path: "/viewer", want: http.StatusOK},
		{path: "/viewer/x-bookmarks", want: http.StatusPartialContent},
		{path: "/viewer/tts/evaluation", want: http.StatusCreated},
		{path: "/viewer/assets/js/viewer.js", want: http.StatusCreated},
		{path: "/viewer/runtime-config", want: http.StatusAccepted},
		{path: "/viewer/events", want: http.StatusNoContent},
		{path: "/viewer/conversation/events", want: http.StatusAccepted},
		{path: "/viewer/databases/conversation-archive", want: http.StatusNonAuthoritativeInfo},
		{path: "/viewer/databases/glossary", want: http.StatusMultiStatus},
		{path: "/viewer/databases/tool-registry", want: http.StatusAlreadyReported},
		{path: "/viewer/databases/catalog", want: http.StatusIMUsed},
		{path: "/viewer/capabilities", want: http.StatusEarlyHints},
		{path: "/viewer/movie-catalog/person-related", want: http.StatusAlreadyReported},
		{path: "/viewer/music-db", want: http.StatusOK},
		{path: "/viewer/living/heartbeat", want: http.StatusOK},
		{path: "/viewer/board/agent-work", want: http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))
			if rec.Code != tt.want {
				t.Fatalf("status=%d want=%d", rec.Code, tt.want)
			}
		})
	}
}

func TestRegisterBaseRoutesSkipsNilHandlers(t *testing.T) {
	mux := http.NewServeMux()
	RegisterBaseRoutes(mux, Dependencies{})

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/viewer", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d want=%d", rec.Code, http.StatusNotFound)
	}
}

func statusHandler(status int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
	}
}
