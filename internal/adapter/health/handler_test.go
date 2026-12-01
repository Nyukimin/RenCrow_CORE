package health

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/buildinfo"
	domainhealth "github.com/Nyukimin/RenCrow_CORE/internal/domain/health"
)

type stubCheckRunner struct {
	report domainhealth.HealthReport
}

func (s *stubCheckRunner) RunChecks(_ context.Context) domainhealth.HealthReport {
	return s.report
}

func (s *stubCheckRunner) IsReady(_ context.Context) bool {
	return s.report.Status == domainhealth.StatusOK
}

type contextAwareSlowRunner struct {
	report domainhealth.HealthReport
}

func (s *contextAwareSlowRunner) RunChecks(ctx context.Context) domainhealth.HealthReport {
	<-ctx.Done()
	return s.report
}

func (s *contextAwareSlowRunner) IsReady(ctx context.Context) bool {
	<-ctx.Done()
	return false
}

func newStubOK() *stubCheckRunner {
	return &stubCheckRunner{
		report: domainhealth.HealthReport{
			Status: domainhealth.StatusOK,
			Checks: []domainhealth.CheckResult{
				{Name: "mock", Status: domainhealth.StatusOK, Message: "ok", Duration: time.Millisecond},
			},
			Timestamp: time.Now(),
		},
	}
}

func newStubDown() *stubCheckRunner {
	return &stubCheckRunner{
		report: domainhealth.HealthReport{
			Status: domainhealth.StatusDown,
			Checks: []domainhealth.CheckResult{
				{Name: "mock", Status: domainhealth.StatusDown, Message: "unreachable", Duration: time.Millisecond},
			},
			Timestamp: time.Now(),
		},
	}
}

func TestHandleHealth_OK(t *testing.T) {
	h := NewHandler(newStubOK())
	req := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()
	h.HandleHealth(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}

	var body map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if body["status"] != "ok" {
		t.Errorf("expected status ok, got %v", body["status"])
	}
	if _, exists := body["build"]; exists {
		t.Fatal("default health response unexpectedly included build identity")
	}
}

func TestHandleLive_DoesNotRunDependencyChecks(t *testing.T) {
	h := NewHandler(&contextAwareSlowRunner{report: newStubDown().report})
	req := httptest.NewRequest("GET", "/health/live", nil)
	w := httptest.NewRecorder()

	start := time.Now()
	h.HandleLive(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("liveness handler ran dependency checks: %s", elapsed)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if body["ok"] != true || body["alive"] != true || body["status"] != "live" || body["service"] != "rencrow-core" || body["runtime"] != "go" {
		t.Fatalf("unexpected liveness response: %+v", body)
	}
	if got, want := w.Body.String(), "{\"alive\":true,\"ok\":true,\"runtime\":\"go\",\"service\":\"rencrow-core\",\"status\":\"live\"}\n"; got != want {
		t.Fatalf("default liveness response changed: got=%q want=%q", got, want)
	}
	if _, exists := body["build"]; exists {
		t.Fatal("default liveness response unexpectedly included build identity")
	}
}

func TestHandleHealth_Down(t *testing.T) {
	h := NewHandler(newStubDown())
	req := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()
	h.HandleHealth(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d", w.Code)
	}
}

func TestHandleHealth_UsesRequestTimeout(t *testing.T) {
	h := NewHandlerWithTimeout(&contextAwareSlowRunner{report: newStubDown().report}, 20*time.Millisecond)
	req := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()

	start := time.Now()
	h.HandleHealth(w, req)
	elapsed := time.Since(start)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", w.Code)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("health handler took %s, want bounded timeout", elapsed)
	}
}

func TestHandleReady_True(t *testing.T) {
	h := NewHandler(newStubOK())
	req := httptest.NewRequest("GET", "/ready", nil)
	w := httptest.NewRecorder()
	h.HandleReady(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", w.Code)
	}
	assertReadyResponse(t, w.Body.Bytes(), true, false)
}

func TestHandleReady_False(t *testing.T) {
	h := NewHandler(newStubDown())
	req := httptest.NewRequest("GET", "/ready", nil)
	w := httptest.NewRecorder()
	h.HandleReady(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d", w.Code)
	}
	assertReadyResponse(t, w.Body.Bytes(), false, false)
}

func TestHandleReady_UsesRequestTimeout(t *testing.T) {
	h := NewHandlerWithTimeout(&contextAwareSlowRunner{report: newStubDown().report}, 20*time.Millisecond)
	req := httptest.NewRequest("GET", "/ready", nil)
	w := httptest.NewRecorder()

	start := time.Now()
	h.HandleReady(w, req)
	elapsed := time.Since(start)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", w.Code)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("ready handler took %s, want bounded timeout", elapsed)
	}
}

func TestHandleHealth_JSONStructure(t *testing.T) {
	h := NewHandler(newStubOK())
	req := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()
	h.HandleHealth(w, req)

	var body struct {
		Status    string `json:"status"`
		Timestamp string `json:"timestamp"`
		Checks    []struct {
			Name       string  `json:"name"`
			Status     string  `json:"status"`
			Message    string  `json:"message"`
			DurationMs float64 `json:"duration_ms"`
		} `json:"checks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if body.Timestamp == "" {
		t.Error("expected non-empty timestamp")
	}
	if len(body.Checks) != 1 {
		t.Errorf("expected 1 check, got %d", len(body.Checks))
	}
	if body.Checks[0].Name != "mock" {
		t.Errorf("expected check name 'mock', got %s", body.Checks[0].Name)
	}
	var payload map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
		t.Fatalf("invalid health JSON: %v", err)
	}
	if _, exists := payload["build"]; exists {
		t.Fatal("default health response unexpectedly included build identity")
	}
}

func TestHandleHealthIncludesBuildIdentityWhenRequested(t *testing.T) {
	h := NewHandler(newStubOK())
	recorder := httptest.NewRecorder()
	h.HandleHealth(recorder, httptest.NewRequest(http.MethodGet, "/health?include_build=1", nil))
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid health JSON: %v", err)
	}
	assertBuildIdentity(t, body["build"])
}

func TestHandleLiveIncludesBuildIdentityWhenRequested(t *testing.T) {
	h := NewHandler(newStubOK())
	recorder := httptest.NewRecorder()
	h.HandleLive(recorder, httptest.NewRequest(http.MethodGet, "/health/live?include_build=1", nil))
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid liveness JSON: %v", err)
	}
	assertBuildIdentity(t, body["build"])
}

func TestHealthEndpointsIgnoreDuplicateBuildIdentityOptIn(t *testing.T) {
	h := NewHandler(newStubOK())
	for _, path := range []string{"/health", "/health/live", "/ready"} {
		recorder := httptest.NewRecorder()
		endpoint := path + "?include_build=1&include_build=1"
		request := httptest.NewRequest(http.MethodGet, endpoint, nil)
		switch path {
		case "/health":
			h.HandleHealth(recorder, request)
		case "/health/live":
			h.HandleLive(recorder, request)
		case "/ready":
			h.HandleReady(recorder, request)
		}
		if recorder.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d", endpoint, recorder.Code)
		}
		var body map[string]any
		if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
			t.Fatalf("GET %s returned invalid JSON: %v", endpoint, err)
		}
		if _, exists := body["build"]; exists {
			t.Fatalf("GET %s unexpectedly included build identity for duplicate opt-in", endpoint)
		}
	}
}

func TestHandleReadyIncludesBuildIdentityWhenRequested(t *testing.T) {
	for _, ready := range []bool{true, false} {
		t.Run(map[bool]string{true: "ready", false: "unavailable"}[ready], func(t *testing.T) {
			runner := newStubDown()
			if ready {
				runner = newStubOK()
			}
			h := NewHandler(runner)
			recorder := httptest.NewRecorder()
			h.HandleReady(recorder, httptest.NewRequest(http.MethodGet, "/ready?include_build=1", nil))
			assertReadyResponse(t, recorder.Body.Bytes(), ready, true)
		})
	}
}

func assertReadyResponse(t *testing.T, data []byte, ready, includeBuild bool) {
	t.Helper()
	if !includeBuild {
		want := `{"ok":true,"status":"ready","service":"rencrow-core","runtime":"go","ready":true}`
		if !ready {
			want = `{"ok":false,"status":"unavailable","service":"rencrow-core","runtime":"go","ready":false,"error_code":"CORE_NOT_READY"}`
		}
		if string(data) != want {
			t.Fatalf("default readiness response changed: got=%q want=%q", data, want)
		}
	}
	var body map[string]any
	if err := json.Unmarshal(data, &body); err != nil {
		t.Fatalf("invalid readiness JSON: %v", err)
	}
	wantStatus := "unavailable"
	if ready {
		wantStatus = "ready"
	}
	if body["ok"] != ready || body["ready"] != ready || body["status"] != wantStatus || body["service"] != "rencrow-core" || body["runtime"] != "go" {
		t.Fatalf("unexpected readiness response: %+v", body)
	}
	if !ready && body["error_code"] != "CORE_NOT_READY" {
		t.Fatalf("unavailable response lost error code: %+v", body)
	}
	if includeBuild {
		assertBuildIdentity(t, body["build"])
	} else if _, exists := body["build"]; exists {
		t.Fatal("default readiness response unexpectedly included build identity")
	}
}

func assertBuildIdentity(t *testing.T, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal build identity: %v", err)
	}
	var got buildinfo.Identity
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("decode build identity: %v", err)
	}
	if got.SchemaVersion != 1 || got.Module != "github.com/Nyukimin/RenCrow_CORE" || got.InstanceID == "" {
		t.Fatalf("invalid build identity: %+v", got)
	}
}

// A check may attach structured details (counts, names), which /health returns
// under "details"; a check without any keeps the shape it always had.
func TestHandleHealth_ReturnsCheckDetailsOnlyWhenTheCheckHasThem(t *testing.T) {
	runner := &stubCheckRunner{report: domainhealth.HealthReport{
		Status: domainhealth.StatusOK,
		Checks: []domainhealth.CheckResult{
			{Name: "plain", Status: domainhealth.StatusOK, Message: "ok", Duration: time.Millisecond},
			{Name: "detailed", Status: domainhealth.StatusOK, Duration: time.Millisecond,
				Details: map[string]any{"segments": 3, "layout": "v2"}},
		},
		Timestamp: time.Now(),
	}}
	h := NewHandler(runner)
	w := httptest.NewRecorder()
	h.HandleHealth(w, httptest.NewRequest("GET", "/health", nil))

	var body struct {
		Checks []map[string]any `json:"checks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if len(body.Checks) != 2 {
		t.Fatalf("checks = %v", body.Checks)
	}
	if _, present := body.Checks[0]["details"]; present {
		t.Errorf("a check with no details returned a details key: %v", body.Checks[0])
	}
	details, _ := body.Checks[1]["details"].(map[string]any)
	if details["layout"] != "v2" || details["segments"] != float64(3) {
		t.Errorf("details = %v", body.Checks[1]["details"])
	}
}
