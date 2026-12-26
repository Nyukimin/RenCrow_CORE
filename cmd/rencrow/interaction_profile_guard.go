package main

import (
	"net/http"
	"strings"
)

const interactionProfileHeader = "X-RenCrow-Interaction-Profile"

type interactionProfilePolicy struct {
	client string
	allow  func(method, path string) bool
}

var interactionProfilePolicies = map[string]interactionProfilePolicy{
	"portal-chat": {
		client: "RenCrow_PORTAL",
		allow:  portalChatInteractionAllowed,
	},
	"portal-idlechat": {
		client: "RenCrow_PORTAL",
		allow:  portalIdleChatInteractionAllowed,
	},
	"portal-games": {
		client: "RenCrow_PORTAL",
		allow:  portalGamesInteractionAllowed,
	},
	"portal-living": {
		client: "RenCrow_PORTAL",
		allow: func(method, path string) bool {
			if path == "/viewer/living/meeting" {
				return method == http.MethodGet || method == http.MethodPost
			}
			return method == http.MethodGet && (path == "/viewer/world/home" || path == "/viewer/living/heartbeat")
		},
	},
	"portal-other": {
		client: "RenCrow_PORTAL",
		allow: func(method, path string) bool {
			return method == http.MethodPost && path == "/viewer/surface-presence"
		},
	},
	"core-viewer": {
		client: "RenCrow_CORE",
		allow: func(method, path string) bool {
			if method == http.MethodGet {
				return path == "/viewer/events" ||
					cmdMusicArtifactDownloadInteractionAllowed(method, path) ||
					coreViewerMovieRenderDownloadInteractionAllowed(method, path)
			}
			return method == http.MethodPost && (path == "/viewer/surface-presence" || path == "/viewer/send")
		},
	},
	"cmd-chat": {
		client: "RenCrow_CMD",
		allow: func(method, path string) bool {
			return (method == http.MethodGet && path == "/viewer/events") ||
				(method == http.MethodPost &&
					(path == "/viewer/send" || path == "/viewer/tts/cancel" || path == "/viewer/tts/progress" || path == "/stt/chat-input" || path == "/viewer/surface-presence")) ||
				cmdMusicArtifactDownloadInteractionAllowed(method, path) || coreViewerMovieRenderDownloadInteractionAllowed(method, path)
		},
	},
	"cmd-idlechat": {
		client: "RenCrow_CMD",
		allow: func(method, path string) bool {
			if method == http.MethodGet {
				return path == "/viewer/events" || path == "/viewer/idlechat/status"
			}
			return method == http.MethodPost &&
				(path == "/viewer/idlechat/stop" || path == "/viewer/surface-presence")
		},
	},
	"cmd-diagnostics": {
		client: "RenCrow_CMD",
		allow:  cmdDiagnosticsInteractionAllowed,
	},
	"board-studio-readonly": {
		client: "RenCrow_BOARD",
		allow: func(method, path string) bool {
			return method == http.MethodGet && (path == "/viewer/board/agent-work" || path == "/viewer/board/task-activities" || path == "/viewer/board/task-overview" || path == "/viewer/board/system-jobs" || path == "/viewer/board/registered-schedules" || path == "/viewer/board/conversation-history")
		},
	},
	"runtime-control": {
		client: "RenCrow_CMD",
		allow: func(method, path string) bool {
			return (method == http.MethodGet || method == http.MethodPost) && (path == liveAgentControlPath || path == liveLLMControlPath)
		},
	},
	"cmd-control": {
		client: "RenCrow_CMD",
		allow:  cmdControlInteractionAllowed,
	},
	"task-center": {
		client: "RenCrow_Viewer",
		allow:  taskCenterInteractionAllowed,
	},
	"agent-ops": {
		client: "RenCrow_CMD",
		allow: func(method, path string) bool {
			return method == http.MethodPost && path == "/v1/agent/ops"
		},
	},
	"assistant-core": {
		client: "RenCrow_ASSISTANT",
		allow: func(method, path string) bool {
			return (method == http.MethodGet && path == "/viewer/events") ||
				(method == http.MethodPost &&
					(path == "/viewer/send" || path == "/viewer/tts/cancel" || path == "/viewer/tts/progress" || path == "/internal/assistant/notifications/line"))
		},
	},
}

func taskCenterInteractionAllowed(method, path string) bool {
	if method == http.MethodGet && path == "/viewer/task-center" {
		return true
	}
	switch method {
	case http.MethodGet:
		switch path {
		case "/api/v1/task-center/capabilities",
			"/api/v1/task-center/items",
			"/api/v1/task-center/item",
			"/api/v1/task-center/game-project-plan",
			"/api/v1/task-center/request",
			"/api/v1/task-center/claim",
			"/api/v1/task-center/result",
			"/api/v1/task-center/result/acceptance",
			"/api/v1/task-center/task-cancellation":
			return true
		}
	case http.MethodPost:
		return path == "/api/v1/task-center/requests" || path == "/api/v1/task-center/claims" || path == "/api/v1/task-center/result/accept" || path == "/api/v1/task-center/game-project-plans" || path == "/api/v1/task-center/game-project-design" || path == "/api/v1/task-center/task-cancellation"
	}
	return false
}

func withInteractionProfileGuard(next http.Handler) http.Handler {
	if next == nil {
		return http.NotFoundHandler()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		client := strings.TrimSpace(r.Header.Get("X-RenCrow-Client"))
		profile := strings.ToLower(strings.TrimSpace(r.Header.Get(interactionProfileHeader)))
		if r.URL.Path == "/internal/assistant/notifications/line" &&
			(client != "RenCrow_ASSISTANT" || profile != "assistant-core") {
			http.Error(w, "interaction profileでは許可されていない操作です", http.StatusForbidden)
			return
		}
		if client == "" && profile == "" {
			next.ServeHTTP(w, r)
			return
		}
		policy, ok := interactionProfilePolicies[profile]
		if !ok || client != policy.client || !policy.allow(r.Method, r.URL.Path) {
			http.Error(w, "interaction profileでは許可されていない操作です", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func cmdMusicArtifactDownloadInteractionAllowed(method, path string) bool {
	if method != http.MethodGet {
		return false
	}
	const prefix = "/viewer/music/artifacts/"
	const suffix = "/download"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return false
	}
	artifactID := strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix)
	if len(artifactID) == 0 || len(artifactID) > 256 {
		return false
	}
	for i := 0; i < len(artifactID); i++ {
		c := artifactID[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func coreViewerMovieRenderDownloadInteractionAllowed(method, path string) bool {
	if method != http.MethodGet {
		return false
	}
	const prefix = "/viewer/movie/jobs/"
	const suffix = "/download"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, suffix) {
		return false
	}
	jobID := strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix)
	if len(jobID) == 0 || len(jobID) > 128 {
		return false
	}
	for i := 0; i < len(jobID); i++ {
		c := jobID[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// cmdDiagnosticsInteractionAllowed は CMD の診断・状態取得を許可する
//
// 読み取り専用に限定する。状態を変更する操作は cmd-control 側で扱う。
// CMD 仕様の「一般操作と repair／process-control を認証scopeまたは
// capability profileで分ける」に従った分割である。
func cmdDiagnosticsInteractionAllowed(method, path string) bool {
	if method == http.MethodPost && path == "/viewer/surface-presence" {
		return true
	}
	if method == http.MethodPost && path == "/viewer/atlas/gmail/diary-backfill" {
		return true
	}
	if method != http.MethodGet {
		return false
	}
	if path == "/v1/memory/user" || strings.HasPrefix(path, "/v1/memory/user/") {
		return true
	}
	if path == "/viewer/atlas" || strings.HasPrefix(path, "/viewer/atlas/") {
		return true
	}
	if strings.HasPrefix(path, "/v1/memory/import/chatgpt/") {
		exportID := strings.TrimPrefix(path, "/v1/memory/import/chatgpt/")
		if strings.HasSuffix(exportID, "/progress") {
			exportID = strings.TrimSuffix(exportID, "/progress")
		}
		return exportID != "" && exportID != "confirm" && exportID != "retry" && exportID != "finalize" && !strings.Contains(exportID, "/")
	}
	if strings.HasPrefix(path, "/viewer/memory/export/") {
		return true
	}
	switch path {
	case "/health",
		"/health/live",
		"/health/ready",
		"/ready",
		"/viewer/status",
		"/viewer/logs",
		"/viewer/evidence/recent",
		"/viewer/evidence/detail",
		"/viewer/evidence/summary",
		"/viewer/source-registry",
		"/viewer/knowledge-memory",
		"/viewer/modules/llm/diagnostics",
		"/viewer/memory/profile-promotions",
		"/viewer/debug/system",
		"/viewer/channels",
		"/viewer/channels/probe",
		"/viewer/capabilities",
		"/viewer/web-gather/doctor",
		"/viewer/trade/status":
		return true
	default:
		return false
	}
}

// cmdControlInteractionAllowed は CMD の制御操作を許可する
//
// process 制御と repair 実行という影響の大きい操作を含むため、対話系
// （/viewer/send、/viewer/events、IdleChat）は対象外とする。制御結果の
// 確認に必要な読み取りだけを cmd-diagnostics から引き継ぐ。
func cmdControlInteractionAllowed(method, path string) bool {
	if method == http.MethodGet {
		switch path {
		case "/health",
			"/health/live",
			"/health/ready",
			"/ready",
			"/viewer/status",
			"/viewer/trade/shadow/outcomes/report",
			"/viewer/trade/shadow/outcomes/reviews/report":
			return true
		default:
			return false
		}
	}
	if method != http.MethodPost {
		return false
	}
	if path == "/viewer/surface-presence" {
		return true
	}
	if atlasQueueFreezeResolveInteractionAllowed(method, path) {
		return true
	}
	if path == "/v1/memory/user/propose" || strings.HasPrefix(path, "/v1/memory/user/") {
		return true
	}
	if path == "/v1/memory/import/chatgpt" || path == "/v1/memory/import/chatgpt/confirm" || path == "/v1/memory/import/chatgpt/retry" || path == "/v1/memory/import/chatgpt/finalize" {
		return true
	}
	switch path {
	case "/viewer/memory/lifecycle/plan", "/viewer/memory/lifecycle/run",
		"/viewer/dci/search":
		return true
	case "/viewer/memory/user/archive":
		return true
	case "/viewer/memory/export/parquet":
		return true
	case "/viewer/memory/knowledge-raw/backfill":
		return true
	case "/viewer/repair/run", "/v1/atlas/intake",
		"/viewer/source-registry",
		"/viewer/knowledge-memory/review",
		"/viewer/knowledge-memory/news-knowledge",
		"/viewer/memory/profile-promotions/retry",
		"/viewer/trade/policy/evaluate",
		"/viewer/trade/risk-preview",
		"/viewer/trade/simulation-commit",
		"/viewer/trade/shadow/observations",
		"/viewer/trade/shadow/outcomes",
		"/viewer/trade/shadow/outcomes/reviews":
		return true
	default:
		return strings.HasPrefix(path, "/v1/atlas/items/")
	}
}

func atlasQueueFreezeResolveInteractionAllowed(method, path string) bool {
	if method != http.MethodPost {
		return false
	}
	parts := strings.Split(path, "/")
	return len(parts) == 6 &&
		parts[0] == "" &&
		parts[1] == "v1" &&
		parts[2] == "atlas" &&
		parts[3] == "queue-freezes" &&
		parts[4] != "" && parts[4] != "." && parts[4] != ".." &&
		parts[5] == "resolve"
}

func portalIdleChatInteractionAllowed(method, path string) bool {
	if method == http.MethodPost {
		return path == "/viewer/surface-presence" || path == "/viewer/idlechat/playback"
	}
	if method != http.MethodGet {
		return false
	}
	switch path {
	case "/health",
		"/health/ready",
		"/viewer/events",
		"/viewer/idlechat/status",
		"/viewer/runtime-config",
		"/viewer/character-states":
		return true
	default:
		return false
	}
}

func portalChatInteractionAllowed(method, path string) bool {
	if method == http.MethodPost && path == "/viewer/idlechat/playback" {
		return false
	}
	if portalIdleChatInteractionAllowed(method, path) {
		return true
	}
	if method == http.MethodGet {
		return path == "/viewer/tts/audio" || path == "/viewer/conversation/events" || path == "/stt"
	}
	if method != http.MethodPost {
		return false
	}
	switch path {
	case "/viewer/send",
		"/viewer/tts/cancel",
		"/viewer/tts/progress",
		"/viewer/recipient-selection",
		"/viewer/active-control",
		"/viewer/tts/playback-ack",
		"/stt/chat-input":
		return true
	default:
		return false
	}
}

// portalGamesInteractionAllowed は利用者向けGames画面に必要な公開契約だけを
// 許可する。Agentのturn判断とresult callbackはGAMESとの内部bridgeであり、
// PORTALから直接呼び出させない。
func portalGamesInteractionAllowed(method, path string) bool {
	if method == http.MethodGet || method == http.MethodHead {
		switch path {
		case "/health",
			"/health/ready",
			"/viewer/games/status",
			"/viewer/games/sessions",
			"/viewer/games/events",
			"/viewer/games/observer":
			return true
		default:
			return strings.HasPrefix(path, "/viewer/games/observer-api/")
		}
	}
	if method != http.MethodPost {
		return false
	}
	if path == "/viewer/surface-presence" {
		return true
	}
	if path == "/viewer/games/launch" {
		return true
	}
	return portalGamesSessionActionAllowed(path)
}

func portalGamesSessionActionAllowed(path string) bool {
	const prefix = "/viewer/games/observer-api/games/sessions/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(path, prefix), "/")
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" {
		return false
	}
	return parts[1] == "retry" || parts[1] == "start_over"
}
