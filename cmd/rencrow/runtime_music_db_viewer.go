package main

import (
	"encoding/json"
	"net/http"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/storagehost"
)

func runtimeMusicDBViewerHandler(options viewer.HobbyGraphOptions, selected *storagehost.HobbyGraphClient) http.HandlerFunc {
	if selected == nil {
		return viewer.HandleMusicDB(options)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		request, err := viewer.ParseMusicDBRequest(r)
		if err != nil {
			http.Error(w, "invalid music database request", http.StatusBadRequest)
			return
		}
		result, err := selected.BrowseMusicDB(r.Context(), request)
		if err != nil {
			http.Error(w, "failed to browse music database", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(result); err != nil {
			return
		}
	}
}
