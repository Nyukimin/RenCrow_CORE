package viewer

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestHandleMusicDBReturnsPaginatedSafeProjection(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "hobby.sqlite")
	importHandler := HandleHobbyMusicImport(HobbyGraphOptions{DBPath: dbPath})
	body := `{"apply":true,"records":[{"format":"rencrow.music_catalog.v1","provider":"lyricfind","source_record_id":"song-1","canonical_url":"https://example.test/song","artist":"歌手A","song":"青い鳥","language":"ja","rights_status":"licensed","license_reference":"contract:1","storage_mode":"full_text","lyrics_text":"許諾済み本文","content_sha256":"abc","parsed_at":"2026-08-13T00:00:00Z","syntax":{"token_count":10,"line_count":3,"vocabulary_size":8,"unique_ratio":0.8,"repeated_line_count":2,"question_line_count":1,"exclamation_line_count":0,"non_reconstructable":true}}]}`
	importResponse := httptest.NewRecorder()
	importHandler(importResponse, httptest.NewRequest(http.MethodPost, "/viewer/hobby-graph/music/import", strings.NewReader(body)))
	if importResponse.Code != http.StatusOK {
		t.Fatalf("import status=%d body=%s", importResponse.Code, importResponse.Body.String())
	}

	handler := HandleMusicDB(HobbyGraphOptions{DBPath: dbPath})
	response := httptest.NewRecorder()
	handler(response, httptest.NewRequest(http.MethodGet, "/viewer/music-db?q=lyricfind&limit=1&offset=0", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("music DB status=%d body=%s", response.Code, response.Body.String())
	}
	var result struct {
		Total int `json:"total"`
		Items []struct {
			Song                 string   `json:"song"`
			Artist               string   `json:"artist"`
			CanonicalURL         string   `json:"canonical_url"`
			Source               string   `json:"source"`
			Language             string   `json:"language"`
			StorageMode          string   `json:"storage_mode"`
			RightsStatus         string   `json:"rights_status"`
			TokenCount           *int     `json:"token_count"`
			UniqueRatio          *float64 `json:"unique_ratio"`
			RepeatedLineCount    *int     `json:"repeated_line_count"`
			QuestionLineCount    *int     `json:"question_line_count"`
			ExclamationLineCount *int     `json:"exclamation_line_count"`
		} `json:"items"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Total != 1 || len(result.Items) != 1 {
		t.Fatalf("music DB result=%+v", result)
	}
	item := result.Items[0]
	if item.Song != "青い鳥" || item.Artist != "歌手A" || item.CanonicalURL != "https://example.test/song" || item.Source != "lyricfind" || item.Language != "ja" || item.StorageMode != "full_text" || item.RightsStatus != "licensed" {
		t.Fatalf("music DB metadata=%+v", item)
	}
	if item.TokenCount == nil || *item.TokenCount != 10 || item.UniqueRatio == nil || *item.UniqueRatio != 0.8 || item.RepeatedLineCount == nil || *item.RepeatedLineCount != 2 || item.QuestionLineCount == nil || *item.QuestionLineCount != 1 || item.ExclamationLineCount == nil || *item.ExclamationLineCount != 0 {
		t.Fatalf("safe music analysis=%+v", item)
	}
	if strings.Contains(response.Body.String(), "許諾済み本文") || strings.Contains(response.Body.String(), "features_json") || strings.Contains(response.Body.String(), "abc") {
		t.Fatalf("music DB response exposed private data: %s", response.Body.String())
	}
}

func TestHandleMusicDBRejectsInvalidRequests(t *testing.T) {
	handler := HandleMusicDB(HobbyGraphOptions{DBPath: filepath.Join(t.TempDir(), "missing.sqlite")})
	for _, test := range []struct {
		method string
		path   string
		want   int
	}{
		{method: http.MethodPost, path: "/viewer/music-db", want: http.StatusMethodNotAllowed},
		{method: http.MethodGet, path: "/viewer/music-db?limit=0", want: http.StatusBadRequest},
		{method: http.MethodGet, path: "/viewer/music-db?offset=-1", want: http.StatusBadRequest},
	} {
		rec := httptest.NewRecorder()
		handler(rec, httptest.NewRequest(test.method, test.path, nil))
		if rec.Code != test.want {
			t.Errorf("%s %s status=%d want=%d body=%s", test.method, test.path, rec.Code, test.want, rec.Body.String())
		}
	}
}
