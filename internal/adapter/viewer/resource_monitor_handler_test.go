package viewer

import (
	"context"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/resourceobserve"
	"net/http"
	"net/http/httptest"
	"testing"
)

type resourceReaderFunc func(context.Context) (resourceobserve.Snapshot, error)

func (f resourceReaderFunc) Read(ctx context.Context) (resourceobserve.Snapshot, error) {
	return f(ctx)
}
func TestResourceMonitorReadOnly(t *testing.T) {
	calls := 0
	h := HandleResourceMonitor(resourceReaderFunc(func(context.Context) (resourceobserve.Snapshot, error) {
		calls++
		return resourceobserve.Snapshot{GeneratedAt: "2026-12-25T00:00:00Z"}, nil
	}))
	for _, v := range []struct {
		method, path string
		status       int
	}{{"POST", "/viewer/resource-monitor", 405}, {"GET", "/viewer/resource-monitor?host=invalid", 400}, {"GET", "/viewer/resource-monitor", 200}} {
		rr := httptest.NewRecorder()
		h(rr, httptest.NewRequest(v.method, v.path, nil))
		if rr.Code != v.status {
			t.Fatalf("%s %s status=%d", v.method, v.path, rr.Code)
		}
		if rr.Code == http.StatusOK && rr.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cacheable resource observation")
		}
	}
	if calls != 1 {
		t.Fatal("non-read request invoked observation")
	}
}

func TestResourceMonitorViewerEntry(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/viewer", HandlePage)
	mux.HandleFunc("/viewer/assets/", HandleAsset)
	mux.HandleFunc("/viewer/resource-monitor", HandleResourceMonitor(resourceReaderFunc(func(context.Context) (resourceobserve.Snapshot, error) {
		return resourceobserve.Snapshot{GeneratedAt: "2026-12-25T04:20:00Z", Pending: true}, nil
	})))
	for _, path := range []string{"/viewer", "/viewer/assets/js/tabs/resources.js", "/viewer/assets/css/tabs/resources.css", "/viewer/assets/pages/resource-monitor.html", "/viewer/resource-monitor"} {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, path, nil))
		if rr.Code != 200 {
			t.Errorf("%s %d", path, rr.Code)
		}
	}
}
