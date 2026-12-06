package viewer

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	musiccatalog "github.com/Nyukimin/RenCrow_CORE/internal/application/musiccatalog"
	_ "modernc.org/sqlite"
)

const (
	musicDBViewerDefaultLimit = 50
)

func ParseMusicDBRequest(r *http.Request) (musiccatalog.MusicDBRequest, error) {
	if r == nil || r.URL == nil {
		return musiccatalog.MusicDBRequest{}, errors.New("music database request is missing")
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	limit := musicDBViewerDefaultLimit
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			return musiccatalog.MusicDBRequest{}, err
		}
		limit = parsed
	}
	offset := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			return musiccatalog.MusicDBRequest{}, err
		}
		offset = parsed
	}
	request := musiccatalog.MusicDBRequest{Query: query, Limit: limit, Offset: offset}
	if err := musiccatalog.ValidateMusicDBRequest(request); err != nil {
		return musiccatalog.MusicDBRequest{}, err
	}
	return request, nil
}

func HandleMusicDB(opts HobbyGraphOptions) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		request, err := ParseMusicDBRequest(r)
		if err != nil {
			http.Error(w, "invalid music database request", http.StatusBadRequest)
			return
		}
		dbPath := resolveHobbyGraphDBPath(opts.DBPath)
		if dbPath == "" {
			http.Error(w, "music database unavailable", http.StatusServiceUnavailable)
			return
		}
		db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro&_time_format=sqlite&_pragma=busy_timeout(5000)")
		if err != nil {
			http.Error(w, "music database unavailable", http.StatusServiceUnavailable)
			return
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		if err := db.PingContext(r.Context()); err != nil {
			http.Error(w, "music database unavailable", http.StatusServiceUnavailable)
			return
		}
		result, err := musiccatalog.BrowseMusicDB(r.Context(), db, request)
		if err != nil {
			http.Error(w, "failed to browse music database", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}
