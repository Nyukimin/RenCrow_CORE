package viewer

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/resourceobserve"
)

type ResourceSnapshotReader interface {
	Read(context.Context) (resourceobserve.Snapshot, error)
}

// HandleResourceMonitor exposes only the snapshot through the existing Viewer
// route boundary. No user-provided URL, command, node, or mutable action.
func HandleResourceMonitor(reader ResourceSnapshotReader) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.RawQuery != "" {
			http.Error(w, "query not supported", http.StatusBadRequest)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if reader == nil {
			http.Error(w, "resource observation unavailable", http.StatusServiceUnavailable)
			return
		}
		snapshot, err := reader.Read(r.Context())
		if err != nil {
			http.Error(w, "resource observation unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(snapshot)
	}
}
