package health

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/buildinfo"
	domainhealth "github.com/Nyukimin/RenCrow_CORE/internal/domain/health"
)

// CheckRunner はヘルスチェック実行のインタフェース
type CheckRunner interface {
	RunChecks(ctx context.Context) domainhealth.HealthReport
	IsReady(ctx context.Context) bool
}

// Handler はヘルスチェック HTTP ハンドラ
type Handler struct {
	service CheckRunner
	timeout time.Duration
}

// NewHandler は新しい Handler を作成
func NewHandler(service CheckRunner) *Handler {
	return NewHandlerWithTimeout(service, 3*time.Second)
}

// NewHandlerWithTimeout は request 単位の timeout を指定して Handler を作成する
func NewHandlerWithTimeout(service CheckRunner, timeout time.Duration) *Handler {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	return &Handler{service: service, timeout: timeout}
}

// HandleLive はHTTPイベントループ自身の生存だけを返す。
// LLMなどの外部依存を確認しないため、監視側は依存障害をCORE停止と誤判定しない。
func (h *Handler) HandleLive(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	payload := map[string]any{
		"ok": true, "status": "live", "service": "rencrow-core", "runtime": "go", "alive": true,
	}
	addBuildIdentity(r, payload)
	_ = json.NewEncoder(w).Encode(payload)
}

// HandleHealth は /health エンドポイント（全チェック結果を返す）
func (h *Handler) HandleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
	defer cancel()

	report := h.service.RunChecks(ctx)

	// Duration を milliseconds に変換した出力用構造体
	type checkJSON struct {
		Name       string  `json:"name"`
		Status     string  `json:"status"`
		Message    string  `json:"message,omitempty"`
		DurationMs float64 `json:"duration_ms"`
		// Details is the structured state a check exposes; omitted when it has none.
		Details map[string]any `json:"details,omitempty"`
	}
	type reportJSON struct {
		OK        bool                `json:"ok"`
		Status    string              `json:"status"`
		Service   string              `json:"service"`
		Runtime   string              `json:"runtime"`
		Checks    []checkJSON         `json:"checks"`
		Timestamp string              `json:"timestamp"`
		Build     *buildinfo.Identity `json:"build,omitempty"`
	}

	out := reportJSON{
		OK:        report.Status != domainhealth.StatusDown,
		Status:    string(report.Status),
		Service:   "rencrow-core",
		Runtime:   "go",
		Timestamp: report.Timestamp.Format(time.RFC3339),
	}
	if includesBuildIdentity(r) {
		identity := buildinfo.Snapshot()
		out.Build = &identity
	}
	for _, c := range report.Checks {
		out.Checks = append(out.Checks, checkJSON{
			Name:       c.Name,
			Status:     string(c.Status),
			Message:    c.Message,
			DurationMs: float64(c.Duration.Milliseconds()),
			Details:    c.Details,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	if report.Status == domainhealth.StatusDown {
		w.WriteHeader(http.StatusServiceUnavailable)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	json.NewEncoder(w).Encode(out)
}

// HandleReady は /ready エンドポイント（200 or 503）
func (h *Handler) HandleReady(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), h.timeout)
	defer cancel()

	w.Header().Set("Content-Type", "application/json")
	ready := h.service.IsReady(ctx)
	if includesBuildIdentity(r) {
		if ready {
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "status": "ready", "service": "rencrow-core", "runtime": "go", "ready": true,
				"build": buildinfo.Snapshot(),
			})
		} else {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": false, "status": "unavailable", "service": "rencrow-core", "runtime": "go", "ready": false,
				"error_code": "CORE_NOT_READY", "build": buildinfo.Snapshot(),
			})
		}
		return
	}
	if ready {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"status":"ready","service":"rencrow-core","runtime":"go","ready":true}`))
	} else {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"ok":false,"status":"unavailable","service":"rencrow-core","runtime":"go","ready":false,"error_code":"CORE_NOT_READY"}`))
	}
}

func includesBuildIdentity(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	values, ok := r.URL.Query()["include_build"]
	return ok && len(values) == 1 && values[0] == "1"
}

func addBuildIdentity(r *http.Request, payload map[string]any) {
	if includesBuildIdentity(r) {
		payload["build"] = buildinfo.Snapshot()
	}
}
