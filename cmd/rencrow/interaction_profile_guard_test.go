package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestInteractionProfileGuardEnforcesKnownClientCapabilities(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	handler := withInteractionProfileGuard(next)

	tests := []struct {
		name    string
		client  string
		profile string
		method  string
		path    string
		want    int
	}{
		{
			name:   "known client requires profile",
			client: "RenCrow_PORTAL",
			method: http.MethodGet,
			path:   "/viewer/events",
			want:   http.StatusForbidden,
		},
		{
			name:    "portal living can read the heartbeat",
			client:  "RenCrow_PORTAL",
			profile: "portal-living",
			method:  http.MethodGet,
			path:    "/viewer/living/heartbeat",
			want:    http.StatusNoContent,
		},
		{
			name:    "portal living can read the meeting projection",
			client:  "RenCrow_PORTAL",
			profile: "portal-living",
			method:  http.MethodGet,
			path:    "/viewer/living/meeting",
			want:    http.StatusNoContent,
		},
		{
			name:    "portal living can submit a meeting topic",
			client:  "RenCrow_PORTAL",
			profile: "portal-living",
			method:  http.MethodPost,
			path:    "/viewer/living/meeting",
			want:    http.StatusNoContent,
		},
		{
			name:    "portal living cannot write the heartbeat",
			client:  "RenCrow_PORTAL",
			profile: "portal-living",
			method:  http.MethodPost,
			path:    "/viewer/living/heartbeat",
			want:    http.StatusForbidden,
		},
		{
			name:    "portal chat can read its owner scoped v2 conversation stream",
			client:  "RenCrow_PORTAL",
			profile: "portal-chat",
			method:  http.MethodGet,
			path:    "/viewer/conversation/events",
			want:    http.StatusNoContent,
		},
		{
			name:    "portal idlechat cannot read the v2 Chat stream",
			client:  "RenCrow_PORTAL",
			profile: "portal-idlechat",
			method:  http.MethodGet,
			path:    "/viewer/conversation/events",
			want:    http.StatusForbidden,
		},
		{
			name:    "portal chat can send",
			client:  "RenCrow_PORTAL",
			profile: "portal-chat",
			method:  http.MethodPost,
			path:    "/viewer/send",
			want:    http.StatusNoContent,
		},
		{
			name:    "portal chat can cancel its speech turn",
			client:  "RenCrow_PORTAL",
			profile: "portal-chat",
			method:  http.MethodPost,
			path:    "/viewer/tts/cancel",
			want:    http.StatusNoContent,
		},
		{
			name:    "portal chat can report speech progress",
			client:  "RenCrow_PORTAL",
			profile: "portal-chat",
			method:  http.MethodPost,
			path:    "/viewer/tts/progress",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd chat can cancel its speech turn",
			client:  "RenCrow_CMD",
			profile: "cmd-chat",
			method:  http.MethodPost,
			path:    "/viewer/tts/cancel",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd chat can report speech progress",
			client:  "RenCrow_CMD",
			profile: "cmd-chat",
			method:  http.MethodPost,
			path:    "/viewer/tts/progress",
			want:    http.StatusNoContent,
		},
		{
			name:    "assistant core can cancel its accepted speech turn",
			client:  "RenCrow_ASSISTANT",
			profile: "assistant-core",
			method:  http.MethodPost,
			path:    "/viewer/tts/cancel",
			want:    http.StatusNoContent,
		},
		{
			name:    "assistant core can report accepted speech progress",
			client:  "RenCrow_ASSISTANT",
			profile: "assistant-core",
			method:  http.MethodPost,
			path:    "/viewer/tts/progress",
			want:    http.StatusNoContent,
		},
		{
			name:    "portal idlechat cannot cancel chat speech",
			client:  "RenCrow_PORTAL",
			profile: "portal-idlechat",
			method:  http.MethodPost,
			path:    "/viewer/tts/cancel",
			want:    http.StatusForbidden,
		},
		{
			name:    "portal idlechat cannot report chat speech progress",
			client:  "RenCrow_PORTAL",
			profile: "portal-idlechat",
			method:  http.MethodPost,
			path:    "/viewer/tts/progress",
			want:    http.StatusForbidden,
		},
		{
			name:    "portal chat can transcribe audio through CORE",
			client:  "RenCrow_PORTAL",
			profile: "portal-chat",
			method:  http.MethodPost,
			path:    "/stt/chat-input",
			want:    http.StatusNoContent,
		},
		{
			name:    "portal idlechat can read",
			client:  "RenCrow_PORTAL",
			profile: "portal-idlechat",
			method:  http.MethodGet,
			path:    "/viewer/idlechat/status",
			want:    http.StatusNoContent,
		},
		{
			name:    "portal idlechat cannot send",
			client:  "RenCrow_PORTAL",
			profile: "portal-idlechat",
			method:  http.MethodPost,
			path:    "/viewer/send",
			want:    http.StatusForbidden,
		},
		{
			name:    "portal idlechat can report surface presence",
			client:  "RenCrow_PORTAL",
			profile: "portal-idlechat",
			method:  http.MethodPost,
			path:    "/viewer/surface-presence",
			want:    http.StatusNoContent,
		},
		{
			name:    "portal idlechat can control topic stock playback",
			client:  "RenCrow_PORTAL",
			profile: "portal-idlechat",
			method:  http.MethodPost,
			path:    "/viewer/idlechat/playback",
			want:    http.StatusNoContent,
		},
		{
			name:    "portal chat can report surface presence",
			client:  "RenCrow_PORTAL",
			profile: "portal-chat",
			method:  http.MethodPost,
			path:    "/viewer/surface-presence",
			want:    http.StatusNoContent,
		},
		{
			name:    "portal chat cannot manually start idlechat",
			client:  "RenCrow_PORTAL",
			profile: "portal-chat",
			method:  http.MethodPost,
			path:    "/viewer/idlechat/start",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd idlechat cannot manually start legacy IdleChat",
			client:  "RenCrow_CMD",
			profile: "cmd-idlechat",
			method:  http.MethodPost,
			path:    "/viewer/idlechat/start",
			want:    http.StatusForbidden,
		},
		{
			name:    "portal chat cannot control topic stock playback",
			client:  "RenCrow_PORTAL",
			profile: "portal-chat",
			method:  http.MethodPost,
			path:    "/viewer/idlechat/playback",
			want:    http.StatusForbidden,
		},
		{
			name:    "portal idlechat cannot transcribe audio through CORE",
			client:  "RenCrow_PORTAL",
			profile: "portal-idlechat",
			method:  http.MethodPost,
			path:    "/stt/chat-input",
			want:    http.StatusForbidden,
		},
		{
			name:    "portal games can launch agent session",
			client:  "RenCrow_PORTAL",
			profile: "portal-games",
			method:  http.MethodPost,
			path:    "/viewer/games/launch",
			want:    http.StatusNoContent,
		},
		{
			name:    "portal games can read observer frames",
			client:  "RenCrow_PORTAL",
			profile: "portal-games",
			method:  http.MethodGet,
			path:    "/viewer/games/observer-api/games/sessions/nh-1/frames",
			want:    http.StatusNoContent,
		},
		{
			name:    "portal games can retry session",
			client:  "RenCrow_PORTAL",
			profile: "portal-games",
			method:  http.MethodPost,
			path:    "/viewer/games/observer-api/games/sessions/nh-1/retry",
			want:    http.StatusNoContent,
		},
		{
			name:    "portal games cannot submit agent decision",
			client:  "RenCrow_PORTAL",
			profile: "portal-games",
			method:  http.MethodPost,
			path:    "/viewer/games/decision",
			want:    http.StatusForbidden,
		},
		{
			name:    "portal games cannot write observer summary",
			client:  "RenCrow_PORTAL",
			profile: "portal-games",
			method:  http.MethodPost,
			path:    "/viewer/games/observer-api/games/sessions/nh-1/summary",
			want:    http.StatusForbidden,
		},
		{
			name:    "portal other can report only surface presence",
			client:  "RenCrow_PORTAL",
			profile: "portal-other",
			method:  http.MethodPost,
			path:    "/viewer/surface-presence",
			want:    http.StatusNoContent,
		},
		{
			name:    "portal other cannot read the presence endpoint",
			client:  "RenCrow_PORTAL",
			profile: "portal-other",
			method:  http.MethodGet,
			path:    "/viewer/surface-presence",
			want:    http.StatusForbidden,
		},
		{
			name:    "portal other cannot use viewer APIs",
			client:  "RenCrow_PORTAL",
			profile: "portal-other",
			method:  http.MethodGet,
			path:    "/viewer/idlechat/status",
			want:    http.StatusForbidden,
		},
		{
			name:    "portal other cannot send chat",
			client:  "RenCrow_PORTAL",
			profile: "portal-other",
			method:  http.MethodPost,
			path:    "/viewer/send",
			want:    http.StatusForbidden,
		},
		{
			name:    "portal other profile requires PORTAL client",
			client:  "RenCrow_CMD",
			profile: "portal-other",
			method:  http.MethodPost,
			path:    "/viewer/surface-presence",
			want:    http.StatusForbidden,
		},
		{
			name:    "CORE viewer can report surface presence",
			client:  "RenCrow_CORE",
			profile: "core-viewer",
			method:  http.MethodPost,
			path:    "/viewer/surface-presence",
			want:    http.StatusNoContent,
		},
		{
			name:    "CORE viewer can send with foreground pin reference",
			client:  "RenCrow_CORE",
			profile: "core-viewer",
			method:  http.MethodPost,
			path:    "/viewer/send",
			want:    http.StatusNoContent,
		},
		{
			name:    "CORE viewer cannot use Debug APIs",
			client:  "RenCrow_CORE",
			profile: "core-viewer",
			method:  http.MethodGet,
			path:    "/viewer/idlechat/status",
			want:    http.StatusForbidden,
		},
		{
			name:    "CORE viewer cannot use Ops APIs",
			client:  "RenCrow_CORE",
			profile: "core-viewer",
			method:  http.MethodPost,
			path:    "/viewer/repair/run",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd diagnostics can claim foreground presence",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodPost,
			path:    "/viewer/surface-presence",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can claim foreground presence",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/surface-presence",
			want:    http.StatusNoContent,
		},
		{
			name:    "agent ops token profile cannot claim presence",
			client:  "RenCrow_CMD",
			profile: "agent-ops",
			method:  http.MethodPost,
			path:    "/viewer/surface-presence",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd diagnostics cannot gain POST API rights from presence support",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodPost,
			path:    "/viewer/capabilities",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd control cannot use Chat API from presence support",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/send",
			want:    http.StatusForbidden,
		},
		{
			name:    "portal games cannot transcribe audio through CORE",
			client:  "RenCrow_PORTAL",
			profile: "portal-games",
			method:  http.MethodPost,
			path:    "/stt/chat-input",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd chat can stream",
			client:  "RenCrow_CMD",
			profile: "cmd-chat",
			method:  http.MethodGet,
			path:    "/viewer/events",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd chat can transcribe audio through CORE",
			client:  "RenCrow_CMD",
			profile: "cmd-chat",
			method:  http.MethodPost,
			path:    "/stt/chat-input",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd idlechat can stop",
			client:  "RenCrow_CMD",
			profile: "cmd-idlechat",
			method:  http.MethodPost,
			path:    "/viewer/idlechat/stop",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd idlechat can tail events from now",
			client:  "RenCrow_CMD",
			profile: "cmd-idlechat",
			method:  http.MethodGet,
			path:    "/viewer/events?from=now",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd chat can tail events from now",
			client:  "RenCrow_CMD",
			profile: "cmd-chat",
			method:  http.MethodGet,
			path:    "/viewer/events?from=now",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd idlechat cannot widen events access through the query",
			client:  "RenCrow_CMD",
			profile: "cmd-idlechat",
			method:  http.MethodPost,
			path:    "/viewer/events?from=now",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd diagnostics can read runtime capabilities",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodGet,
			path:    "/viewer/capabilities",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd diagnostics can read LLM provider diagnostics",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodGet,
			path:    "/viewer/modules/llm/diagnostics",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd diagnostics cannot mutate LLM provider diagnostics",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodPost,
			path:    "/viewer/modules/llm/diagnostics",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd diagnostics can read profile promotion diagnostics",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodGet,
			path:    "/viewer/memory/profile-promotions",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd diagnostics can list owner memory",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodGet,
			path:    "/v1/memory/user",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd diagnostics can show owner memory",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodGet,
			path:    "/v1/memory/user/mem-1",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd diagnostics can verify parquet export",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodGet,
			path:    "/viewer/memory/export/export-request-1",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd diagnostics can read ChatGPT import status",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodGet,
			path:    "/v1/memory/import/chatgpt/export-1",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd diagnostics can read ChatGPT import progress",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodGet,
			path:    "/v1/memory/import/chatgpt/export-1/progress",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd diagnostics cannot retry profile promotions",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodPost,
			path:    "/viewer/memory/profile-promotions/retry",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd control can run authenticated DCI search",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/dci/search",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can evaluate trade policy without execution",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/trade/policy/evaluate",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can request non-mutating trade risk preview",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/trade/risk-preview",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can explicitly commit a simulation-only fill",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/trade/simulation-commit",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can explicitly record a shadow observation",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/trade/shadow/observations",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can explicitly record a shadow outcome",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/trade/shadow/outcomes",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can explicitly record a shadow outcome review",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/trade/shadow/outcomes/reviews",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can retry failed profile promotions",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/memory/profile-promotions/retry",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can propose owner memory",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/v1/memory/user/propose",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can export parquet",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/memory/export/parquet",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can upload ChatGPT import",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/v1/memory/import/chatgpt",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can confirm ChatGPT import",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/v1/memory/import/chatgpt/confirm",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can retry ChatGPT import jobs",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/v1/memory/import/chatgpt/retry",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can finalize ChatGPT import",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/v1/memory/import/chatgpt/finalize",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd diagnostics cannot export parquet",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodPost,
			path:    "/viewer/memory/export/parquet",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd control cannot verify parquet export",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodGet,
			path:    "/viewer/memory/export/export-request-1",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd control cannot export an expanded parquet path",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/memory/export/parquet/extra",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd control can archive owner memory",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/memory/user/archive",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd diagnostics cannot archive owner memory",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodPost,
			path:    "/viewer/memory/user/archive",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd control cannot read archive owner memory",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodGet,
			path:    "/viewer/memory/user/archive",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd control can plan owner memory lifecycle",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/memory/lifecycle/plan",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can run owner memory lifecycle",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/memory/lifecycle/run",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd diagnostics cannot plan owner memory lifecycle",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodPost,
			path:    "/viewer/memory/lifecycle/plan",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd diagnostics cannot run owner memory lifecycle",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodPost,
			path:    "/viewer/memory/lifecycle/run",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd control cannot read owner memory lifecycle plan",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodGet,
			path:    "/viewer/memory/lifecycle/plan",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd control cannot read owner memory lifecycle run",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodGet,
			path:    "/viewer/memory/lifecycle/run",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd control can transition owner memory",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/v1/memory/user/mem-1/confirm",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd chat cannot retry failed profile promotions",
			client:  "RenCrow_CMD",
			profile: "cmd-chat",
			method:  http.MethodPost,
			path:    "/viewer/memory/profile-promotions/retry",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd agent ops can invoke the authenticated ingress",
			client:  "RenCrow_CMD",
			profile: "agent-ops",
			method:  http.MethodPost,
			path:    "/v1/agent/ops",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd agent ops cannot use another method",
			client:  "RenCrow_CMD",
			profile: "agent-ops",
			method:  http.MethodGet,
			path:    "/v1/agent/ops",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd control can read a shadow outcome report",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodGet,
			path:    "/viewer/trade/shadow/outcomes/report?study_id=study-1",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can read a shadow review report",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodGet,
			path:    "/viewer/trade/shadow/outcomes/reviews/report?study_id=study-1",
			want:    http.StatusNoContent,
		},
		{
			name:    "client profile pair must match",
			client:  "RenCrow_CMD",
			profile: "portal-chat",
			method:  http.MethodPost,
			path:    "/viewer/send",
			want:    http.StatusForbidden,
		},
		{
			name:    "assistant core profile can send",
			client:  "RenCrow_ASSISTANT",
			profile: "assistant-core",
			method:  http.MethodPost,
			path:    "/viewer/send",
			want:    http.StatusNoContent,
		},
		{
			name:    "assistant core profile can deliver LINE notification",
			client:  "RenCrow_ASSISTANT",
			profile: "assistant-core",
			method:  http.MethodPost,
			path:    "/internal/assistant/notifications/line",
			want:    http.StatusNoContent,
		},
		{
			name:   "assistant LINE notification requires profile headers",
			method: http.MethodPost,
			path:   "/internal/assistant/notifications/line",
			want:   http.StatusForbidden,
		},
		{
			name:   "core debug viewer remains internal",
			method: http.MethodPost,
			path:   "/viewer/send",
			want:   http.StatusNoContent,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			if tt.client != "" {
				req.Header.Set("X-RenCrow-Client", tt.client)
			}
			if tt.profile != "" {
				req.Header.Set("X-RenCrow-Interaction-Profile", tt.profile)
			}
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestBoardStudioReadOnlyProfileOnlyAllowsAuthenticatedProjectionPath(t *testing.T) {
	handler := withInteractionProfileGuard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	tests := []struct {
		name    string
		client  string
		profile string
		method  string
		path    string
		want    int
	}{
		{name: "board studio read", client: "RenCrow_BOARD", profile: "board-studio-readonly", method: http.MethodGet, path: "/viewer/board/agent-work", want: http.StatusNoContent},
		{name: "board Task activities read", client: "RenCrow_BOARD", profile: "board-studio-readonly", method: http.MethodGet, path: "/viewer/board/task-activities", want: http.StatusNoContent},
		{name: "board Task overview read", client: "RenCrow_BOARD", profile: "board-studio-readonly", method: http.MethodGet, path: "/viewer/board/task-overview", want: http.StatusNoContent},
		{name: "board system jobs read", client: "RenCrow_BOARD", profile: "board-studio-readonly", method: http.MethodGet, path: "/viewer/board/system-jobs", want: http.StatusNoContent},
		{name: "board registered schedules read", client: "RenCrow_BOARD", profile: "board-studio-readonly", method: http.MethodGet, path: "/viewer/board/registered-schedules", want: http.StatusNoContent},
		{name: "board profile cannot read public heartbeat", client: "RenCrow_BOARD", profile: "board-studio-readonly", method: http.MethodGet, path: "/viewer/living/heartbeat", want: http.StatusForbidden},
		{name: "board profile cannot write", client: "RenCrow_BOARD", profile: "board-studio-readonly", method: http.MethodPost, path: "/viewer/board/agent-work", want: http.StatusForbidden},
		{name: "board profile cannot write Task activities", client: "RenCrow_BOARD", profile: "board-studio-readonly", method: http.MethodPost, path: "/viewer/board/task-activities", want: http.StatusForbidden},
		{name: "board profile cannot write Task overview", client: "RenCrow_BOARD", profile: "board-studio-readonly", method: http.MethodPost, path: "/viewer/board/task-overview", want: http.StatusForbidden},
		{name: "board profile cannot write system jobs", client: "RenCrow_BOARD", profile: "board-studio-readonly", method: http.MethodPost, path: "/viewer/board/system-jobs", want: http.StatusForbidden},
		{name: "board profile cannot write registered schedules", client: "RenCrow_BOARD", profile: "board-studio-readonly", method: http.MethodPost, path: "/viewer/board/registered-schedules", want: http.StatusForbidden},
		{name: "board profile cannot claim another path", client: "RenCrow_BOARD", profile: "board-studio-readonly", method: http.MethodGet, path: "/viewer/board/task-activities/extra", want: http.StatusForbidden},
		{name: "board profile cannot claim Task overview subpath", client: "RenCrow_BOARD", profile: "board-studio-readonly", method: http.MethodGet, path: "/viewer/board/task-overview/extra", want: http.StatusForbidden},
		{name: "board profile cannot claim system jobs subpath", client: "RenCrow_BOARD", profile: "board-studio-readonly", method: http.MethodGet, path: "/viewer/board/system-jobs/extra", want: http.StatusForbidden},
		{name: "board profile cannot claim registered schedules subpath", client: "RenCrow_BOARD", profile: "board-studio-readonly", method: http.MethodGet, path: "/viewer/board/registered-schedules/extra", want: http.StatusForbidden},
		{name: "other client cannot claim board profile", client: "RenCrow_CMD", profile: "board-studio-readonly", method: http.MethodGet, path: "/viewer/board/agent-work", want: http.StatusForbidden},
		{name: "other client cannot read Task activities", client: "RenCrow_CMD", profile: "board-studio-readonly", method: http.MethodGet, path: "/viewer/board/task-activities", want: http.StatusForbidden},
		{name: "other client cannot read Task overview", client: "RenCrow_CMD", profile: "board-studio-readonly", method: http.MethodGet, path: "/viewer/board/task-overview", want: http.StatusForbidden},
		{name: "other client cannot read system jobs", client: "RenCrow_CMD", profile: "board-studio-readonly", method: http.MethodGet, path: "/viewer/board/system-jobs", want: http.StatusForbidden},
		{name: "other client cannot read registered schedules", client: "RenCrow_CMD", profile: "board-studio-readonly", method: http.MethodGet, path: "/viewer/board/registered-schedules", want: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, "http://127.0.0.1"+tt.path, nil)
			req.Header.Set("X-RenCrow-Client", tt.client)
			req.Header.Set(interactionProfileHeader, tt.profile)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestInteractionProfileGuardAllowsPresenceProfilesOnly(t *testing.T) {
	handler := withInteractionProfileGuard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	tests := []struct {
		name    string
		client  string
		profile string
		want    int
	}{
		{name: "portal chat", client: "RenCrow_PORTAL", profile: "portal-chat", want: http.StatusNoContent},
		{name: "portal idlechat", client: "RenCrow_PORTAL", profile: "portal-idlechat", want: http.StatusNoContent},
		{name: "portal games", client: "RenCrow_PORTAL", profile: "portal-games", want: http.StatusNoContent},
		{name: "portal other", client: "RenCrow_PORTAL", profile: "portal-other", want: http.StatusNoContent},
		{name: "other profile cannot impersonate CMD", client: "RenCrow_CMD", profile: "portal-other", want: http.StatusForbidden},
		{name: "CORE viewer", client: "RenCrow_CORE", profile: "core-viewer", want: http.StatusNoContent},
		{name: "cmd chat", client: "RenCrow_CMD", profile: "cmd-chat", want: http.StatusNoContent},
		{name: "cmd idlechat", client: "RenCrow_CMD", profile: "cmd-idlechat", want: http.StatusNoContent},
		{name: "cmd diagnostics", client: "RenCrow_CMD", profile: "cmd-diagnostics", want: http.StatusNoContent},
		{name: "cmd control can reach the surface policy", client: "RenCrow_CMD", profile: "cmd-control", want: http.StatusNoContent},
		{name: "assistant cannot register presence", client: "RenCrow_ASSISTANT", profile: "assistant-core", want: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/viewer/surface-presence", nil)
			req.Header.Set("X-RenCrow-Client", tt.client)
			req.Header.Set(interactionProfileHeader, tt.profile)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Fatalf("status=%d want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestCMDChatMusicArtifactDownloadIsExact(t *testing.T) {
	handler := withInteractionProfileGuard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	tests := []struct {
		name    string
		client  string
		profile string
		method  string
		path    string
		want    int
	}{
		{
			name:   "cmd chat can download one opaque artifact for mio",
			client: "RenCrow_CMD", profile: "cmd-chat", method: http.MethodGet,
			path: "/viewer/music/artifacts/art_opaque/download?to=mio", want: http.StatusNoContent,
		},
		{
			name:   "cmd chat can download one opaque Movie job for mio",
			client: "RenCrow_CMD", profile: "cmd-chat", method: http.MethodGet,
			path: "/viewer/movie/jobs/job_opaque/download?to=mio", want: http.StatusNoContent,
		},
		{
			name:   "cmd chat cannot use another Movie download method",
			client: "RenCrow_CMD", profile: "cmd-chat", method: http.MethodPost,
			path: "/viewer/movie/jobs/job_opaque/download?to=mio", want: http.StatusForbidden,
		},
		{
			name:   "cmd chat cannot use a neighboring Movie download path",
			client: "RenCrow_CMD", profile: "cmd-chat", method: http.MethodGet,
			path: "/viewer/movie/jobs/job_opaque/download/extra?to=mio", want: http.StatusForbidden,
		},
		{
			name:   "cmd chat Movie download rejects unsafe job ID",
			client: "RenCrow_CMD", profile: "cmd-chat", method: http.MethodGet,
			path: "/viewer/movie/jobs/job%2Fother/download?to=mio", want: http.StatusForbidden,
		},
		{
			name:   "cmd diagnostics cannot download a Movie job",
			client: "RenCrow_CMD", profile: "cmd-diagnostics", method: http.MethodGet,
			path: "/viewer/movie/jobs/job_opaque/download?to=mio", want: http.StatusForbidden,
		},
		{
			name:   "cmd chat cannot use another method",
			client: "RenCrow_CMD", profile: "cmd-chat", method: http.MethodPost,
			path: "/viewer/music/artifacts/art_opaque/download?to=mio", want: http.StatusForbidden,
		},
		{
			name:   "cmd chat cannot use an expanded path",
			client: "RenCrow_CMD", profile: "cmd-chat", method: http.MethodGet,
			path: "/viewer/music/artifacts/art_opaque/download/extra?to=mio", want: http.StatusForbidden,
		},
		{
			name:   "cmd chat cannot use an unsafe artifact path segment",
			client: "RenCrow_CMD", profile: "cmd-chat", method: http.MethodGet,
			path: "/viewer/music/artifacts/%2e%2e/download?to=mio", want: http.StatusForbidden,
		},
		{
			name:   "portal profile cannot download a cmd artifact",
			client: "RenCrow_PORTAL", profile: "portal-chat", method: http.MethodGet,
			path: "/viewer/music/artifacts/art_opaque/download?to=mio", want: http.StatusForbidden,
		},
		{
			name:   "cmd diagnostics cannot download a music artifact",
			client: "RenCrow_CMD", profile: "cmd-diagnostics", method: http.MethodGet,
			path: "/viewer/music/artifacts/art_opaque/download?to=mio", want: http.StatusForbidden,
		},
		{
			name:   "cmd chat profile requires the cmd client",
			client: "RenCrow_PORTAL", profile: "cmd-chat", method: http.MethodGet,
			path: "/viewer/music/artifacts/art_opaque/download?to=mio", want: http.StatusForbidden,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			req.Header.Set("X-RenCrow-Client", tt.client)
			req.Header.Set(interactionProfileHeader, tt.profile)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestCOREViewerPrivateMioReadPathsAreExact(t *testing.T) {
	handler := withInteractionProfileGuard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	tests := []struct {
		name    string
		client  string
		profile string
		method  string
		path    string
		want    int
	}{
		{name: "native private event stream", client: "RenCrow_CORE", profile: "core-viewer", method: http.MethodGet, path: "/viewer/events?to=mio", want: http.StatusNoContent},
		{name: "native Music artifact", client: "RenCrow_CORE", profile: "core-viewer", method: http.MethodGet, path: "/viewer/music/artifacts/art_opaque/download?to=mio", want: http.StatusNoContent},
		{name: "native Movie job", client: "RenCrow_CORE", profile: "core-viewer", method: http.MethodGet, path: "/viewer/movie/jobs/job_opaque/download?to=mio", want: http.StatusNoContent},
		{name: "native event stream wrong method", client: "RenCrow_CORE", profile: "core-viewer", method: http.MethodPost, path: "/viewer/events?to=mio", want: http.StatusForbidden},
		{name: "native Movie path neighbor", client: "RenCrow_CORE", profile: "core-viewer", method: http.MethodGet, path: "/viewer/movie/jobs/job_opaque/download/extra?to=mio", want: http.StatusForbidden},
		{name: "native Movie encoded path segment", client: "RenCrow_CORE", profile: "core-viewer", method: http.MethodGet, path: "/viewer/movie/jobs/%2e%2e/download?to=mio", want: http.StatusForbidden},
		{name: "native Movie unsafe ID characters", client: "RenCrow_CORE", profile: "core-viewer", method: http.MethodGet, path: "/viewer/movie/jobs/job%2Fother/download?to=mio", want: http.StatusForbidden},
		{name: "forged native profile", client: "RenCrow_CORE", profile: "core-viewer-forged", method: http.MethodGet, path: "/viewer/events?to=mio", want: http.StatusForbidden},
		{name: "CMD chat can use its dedicated Movie download path", client: "RenCrow_CMD", profile: "cmd-chat", method: http.MethodGet, path: "/viewer/movie/jobs/job_opaque/download?to=mio", want: http.StatusNoContent},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, "http://127.0.0.1"+tt.path, nil)
			req.Header.Set("X-RenCrow-Client", tt.client)
			req.Header.Set(interactionProfileHeader, tt.profile)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestAssistantCoreViewerSendProfileIsExact(t *testing.T) {
	handler := withInteractionProfileGuard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	tests := []struct {
		name    string
		client  string
		profile string
		path    string
		want    int
	}{
		{name: "assistant core can send", client: "RenCrow_ASSISTANT", profile: "assistant-core", path: "/viewer/send", want: http.StatusNoContent},
		{name: "assistant core cannot register presence", client: "RenCrow_ASSISTANT", profile: "assistant-core", path: "/viewer/surface-presence", want: http.StatusForbidden},
		{name: "CMD cannot claim assistant core", client: "RenCrow_CMD", profile: "assistant-core", path: "/viewer/send", want: http.StatusForbidden},
		{name: "assistant client requires an explicit profile", client: "RenCrow_ASSISTANT", path: "/viewer/send", want: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tt.path, nil)
			req.Header.Set("X-RenCrow-Client", tt.client)
			if tt.profile != "" {
				req.Header.Set(interactionProfileHeader, tt.profile)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Fatalf("status=%d want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestCmdControlAtlasQueueFreezeResolveRouteIsExactPostOnly(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	handler := withInteractionProfileGuard(next)
	tests := []struct {
		name   string
		method string
		path   string
		want   int
	}{
		{name: "cmd control can resolve one queue freeze", method: http.MethodPost, path: "/v1/atlas/queue-freezes/freeze-1/resolve", want: http.StatusNoContent},
		{name: "cannot get queue freeze resolve route", method: http.MethodGet, path: "/v1/atlas/queue-freezes/freeze-1/resolve", want: http.StatusForbidden},
		{name: "cannot post another freeze operation", method: http.MethodPost, path: "/v1/atlas/queue-freezes/freeze-1/cancel", want: http.StatusForbidden},
		{name: "cannot post with empty freeze id", method: http.MethodPost, path: "/v1/atlas/queue-freezes//resolve", want: http.StatusForbidden},
		{name: "cannot post expanded resolve path", method: http.MethodPost, path: "/v1/atlas/queue-freezes/freeze-1/resolve/extra", want: http.StatusForbidden},
		{name: "cannot post trailing slash resolve path", method: http.MethodPost, path: "/v1/atlas/queue-freezes/freeze-1/resolve/", want: http.StatusForbidden},
		{name: "cannot use dot freeze id", method: http.MethodPost, path: "/v1/atlas/queue-freezes/../resolve", want: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			req.Header.Set("X-RenCrow-Client", "RenCrow_CMD")
			req.Header.Set(interactionProfileHeader, "cmd-control")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestTaskCenterInteractionProfileIsExact(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	handler := withInteractionProfileGuard(next)
	tests := []struct {
		name, client, profile, method, path string
		want                                int
	}{
		{name: "viewer page", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodGet, path: "/viewer/task-center", want: http.StatusNoContent},
		{name: "capabilities", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodGet, path: "/api/v1/task-center/capabilities", want: http.StatusNoContent},
		{name: "items", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodGet, path: "/api/v1/task-center/items", want: http.StatusNoContent},
		{name: "item", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodGet, path: "/api/v1/task-center/item", want: http.StatusNoContent},
		{name: "game project recovery", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodGet, path: "/api/v1/task-center/game-project-plan", want: http.StatusNoContent},
		{name: "submit receipt", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodGet, path: "/api/v1/task-center/request", want: http.StatusNoContent},
		{name: "claim receipt", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodGet, path: "/api/v1/task-center/claim", want: http.StatusNoContent},
		{name: "result acceptance", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodGet, path: "/api/v1/task-center/result/acceptance", want: http.StatusNoContent},
		{name: "task cancellation inspect", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodGet, path: "/api/v1/task-center/task-cancellation", want: http.StatusNoContent},
		{name: "submit", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodPost, path: "/api/v1/task-center/requests", want: http.StatusNoContent},
		{name: "game project submission", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodPost, path: "/api/v1/task-center/game-project-plans", want: http.StatusNoContent},
		{name: "game design extension", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodPost, path: "/api/v1/task-center/game-project-design", want: http.StatusNoContent},
		{name: "claim", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodPost, path: "/api/v1/task-center/claims", want: http.StatusNoContent},
		{name: "accept result", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodPost, path: "/api/v1/task-center/result/accept", want: http.StatusNoContent},
		{name: "task cancellation", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodPost, path: "/api/v1/task-center/task-cancellation", want: http.StatusNoContent},
		{name: "wrong client", client: "RenCrow_CMD", profile: "task-center", method: http.MethodGet, path: "/api/v1/task-center/capabilities", want: http.StatusForbidden},
		{name: "wrong method", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodPost, path: "/api/v1/task-center/capabilities", want: http.StatusForbidden},
		{name: "unknown endpoint", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodGet, path: "/api/v1/task-center/unknown", want: http.StatusForbidden},
		{name: "expanded endpoint", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodPost, path: "/api/v1/task-center/requests/extra", want: http.StatusForbidden},
		{name: "expanded cancellation endpoint", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodPost, path: "/api/v1/task-center/task-cancellation/extra", want: http.StatusForbidden},
		{name: "unrelated route", client: "RenCrow_Viewer", profile: "task-center", method: http.MethodGet, path: "/viewer/status", want: http.StatusForbidden},
		{name: "unknown profile", client: "RenCrow_Viewer", profile: "task-center-extra", method: http.MethodGet, path: "/api/v1/task-center/capabilities", want: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			req.Header.Set("X-RenCrow-Client", tt.client)
			req.Header.Set(interactionProfileHeader, tt.profile)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestCmdControlKnowledgeNewsRoutesAreExactPostOnly(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	handler := withInteractionProfileGuard(next)

	tests := []struct {
		name    string
		client  string
		profile string
		method  string
		path    string
		want    int
	}{
		{
			name:    "cmd control can review knowledge news",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/knowledge-memory/review",
			want:    http.StatusNoContent,
		},
		{
			name:    "cmd control can create knowledge news",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/knowledge-memory/news-knowledge",
			want:    http.StatusNoContent,
		},
		{
			name:    "diagnostics cannot review knowledge news",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodPost,
			path:    "/viewer/knowledge-memory/review",
			want:    http.StatusForbidden,
		},
		{
			name:    "diagnostics cannot create knowledge news",
			client:  "RenCrow_CMD",
			profile: "cmd-diagnostics",
			method:  http.MethodPost,
			path:    "/viewer/knowledge-memory/news-knowledge",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd control cannot read knowledge news review",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodGet,
			path:    "/viewer/knowledge-memory/review",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd control cannot read knowledge news create",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodGet,
			path:    "/viewer/knowledge-memory/news-knowledge",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd control cannot use an expanded knowledge review route",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/knowledge-memory/review/extra",
			want:    http.StatusForbidden,
		},
		{
			name:    "cmd control cannot use an expanded knowledge news route",
			client:  "RenCrow_CMD",
			profile: "cmd-control",
			method:  http.MethodPost,
			path:    "/viewer/knowledge-memory/news-knowledge/extra",
			want:    http.StatusForbidden,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, nil)
			req.Header.Set("X-RenCrow-Client", tt.client)
			req.Header.Set(interactionProfileHeader, tt.profile)
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}
