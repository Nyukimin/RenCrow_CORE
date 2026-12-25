package viewer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/resourceobserve"
)

// Optional local-browser E2E through the real embedded Viewer page, asset and
// GET handler. A private prior observation or synthetic fixture is supplied
// explicitly by the operator; no LAN endpoints or live service are contacted.
func TestChronoViewerBrowser(t *testing.T) {
	fixture := os.Getenv("RENCROW_CHRONO_FIXTURE")
	runner := os.Getenv("RENCROW_CHRONO_BROWSER_RUNNER")
	if fixture == "" || runner == "" {
		t.Skip("isolated fixture/browser runner not configured")
	}
	raw, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot resourceobserve.Snapshot
	if err = json.Unmarshal(raw, &snapshot); err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("/viewer", HandlePage)
	mux.HandleFunc("/viewer/assets/", HandleAsset)
	mux.HandleFunc("/viewer/resource-monitor", HandleResourceMonitor(resourceReaderFunc(func(context.Context) (resourceobserve.Snapshot, error) { reads.Add(1); return snapshot, nil })))
	mux.HandleFunc("/viewer/runtime-config", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	})
	if path := os.Getenv("RENCROW_CHRONO_REFERENCE"); path != "" {
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		mux.HandleFunc("/reference", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(original)
		})
	}
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", runner, server.URL, filepath.Dir(fixture))
	output, err := cmd.CombinedOutput()
	t.Logf("%s\nresource GETs=%d", output, reads.Load())
	if err != nil {
		t.Fatal(err)
	}
}
