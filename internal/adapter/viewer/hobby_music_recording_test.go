package viewer

import (
	"bytes"
	"database/sql"
	"encoding/json"
	catalog "github.com/Nyukimin/RenCrow_CORE/internal/application/musiccatalog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sampleRecording = "8c298b7f-8d3e-4af9-9390-73873a3bbb69"

// Synthetic API-shaped projection of a recording and work. Not a live API response.
const sampleEvidence = `{"id":"8c298b7f-8d3e-4af9-9390-73873a3bbb69","title":"ひたむき",
"artist-credit":[{"artist":{"id":"6fc35064-6d80-4a11-bc8c-05d883d22852","name":"SUPER BEAVER"}}],
"relations":[{"type":"performance","target-type":"work","work":{"id":"e1d17836-bf60-4c82-8a56-9f25d6a69584","language":"jpn",
"relations":[{"type":"lyrics","target-type":"url","url":{"resource":"https://www.uta-net.com/song/326162/"}}]}}]}`

func openMusic(t *testing.T, path string, readonly bool) *sql.DB {
	t.Helper()
	if readonly {
		path += "?mode=ro"
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if readonly {
		if err = catalog.ValidateIndexedSchema(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	} else {
		if err = ensureHobbyGraphTables(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		if err = catalog.EnsureIndexedLookupSchema(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestMusicReferenceHasNoInventedOrStaleSyntax(t *testing.T) {
	path := filepath.Join(t.TempDir(), "music.sqlite")
	h := HandleHobbyMusicImport(HobbyGraphOptions{DBPath: path})
	a := hobbyMusicArtifact{Format: "rencrow.music_catalog.v1", Provider: "fixture", SourceRecordID: "1", Artist: "A", Song: "song", CanonicalURL: "https://example.org/r", StorageMode: "reference_only", RightsStatus: "unknown", Language: "ja", ParsedAt: "2026-12-14T00:00:00Z"}
	a.Syntax.NonReconstructable = true
	apply := func(code int) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"apply": true, "records": []hobbyMusicArtifact{a}})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/viewer/hobby-graph/music/import", bytes.NewReader(b)))
		if w.Code != code {
			t.Errorf("apply status=%d want=%d", w.Code, code)
		}
	}
	apply(200)
	db := openMusic(t, path, false)
	check := func(expected int) {
		t.Helper()
		result, err := catalog.LookupLyrics(t.Context(), db, catalog.LyricsRequest{Song: "song", Artist: "A", Information: "syntax"})
		if err != nil {
			t.Fatal(err)
		}
		if expected == 0 && len(result.Syntax) != 0 || expected > 0 && (len(result.Syntax) != 1 || result.Syntax[0].TokenCount != expected) {
			t.Errorf("syntax count=%d expected current tokens=%d", len(result.Syntax), expected)
		}
	}
	check(0)
	// Simulate a legacy placeholder imported before the fix. Do not rewrite old DBs.
	if _, err := db.Exec(`INSERT INTO hobby_music_syntax_features(feature_id,song_item_id,lyrics_source,language,analyzer,analyzer_version,feature_schema,token_count,line_count,vocabulary_size,features_json,source_content_sha256,non_reconstructable,generated_at) SELECT 'legacy',song_item_id,source,language,'lyrics_catalog','1','rencrow.music.syntax.v1',0,0,0,'{}',content_sha256,1,CURRENT_TIMESTAMP FROM hobby_music_lyrics`); err != nil {
		t.Fatal(err)
	}
	check(0)
	page, err := catalog.BrowseMusicDB(t.Context(), db, catalog.MusicDBRequest{Query: "song", Limit: 1})
	if err != nil || len(page.Items) != 1 || page.Items[0].TokenCount != nil {
		t.Errorf("legacy reference exposed as analysis: %v", err)
	}
	a.StorageMode = "hash_only"
	a.ContentSHA256 = "h1"
	a.Syntax.TokenCount = 5
	apply(200)
	check(5)
	a.ContentSHA256 = "h2"
	a.Syntax.TokenCount = 6
	apply(200)
	check(6)
	a.StorageMode = "reference_only"
	a.ContentSHA256 = ""
	a.Syntax.TokenCount = 0
	apply(409)
	check(6)
	a.Artist = "Other"
	apply(409)
	found, err := catalog.LookupCatalog(t.Context(), db, catalog.CatalogRequest{Kind: "song", Name: "song", Artist: "Other"})
	if err != nil || found.Status != "not_found" {
		t.Errorf("conflicting relation: %s %v", found.Status, err)
	}
}

func TestMusicBrainzRecordingReadback(t *testing.T) {
	exerciseRecording(t, sampleEvidence, true, time.Now())
}
func exerciseRecording(t *testing.T, raw string, fixture bool, observed time.Time) {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "hobby.sqlite")
	for i := 0; i < 2; i++ {
		db := openMusic(t, path, false)
		if err := ImportMusicBrainzRecording(ctx, db, sampleRecording, []byte(raw), observed); err != nil {
			t.Fatal(err)
		}
		db.Close()
		db = openMusic(t, path, true)
		found, err := catalog.LookupCatalog(ctx, db, catalog.CatalogRequest{Kind: "song", Name: "ひたむき", Artist: "SUPER BEAVER"})
		if err != nil || found.Status != "ok" || len(found.Items) != 1 {
			t.Fatalf("recording lookup %s %v", found.Status, err)
		}
		song := found.Items[0]
		if song.Metadata["recording_mbid"] != sampleRecording || song.CanonicalURL != "https://musicbrainz.org/recording/"+sampleRecording || len(song.Relations) != 1 {
			t.Fatal("recording provenance missing")
		}
		rights, err := catalog.LookupLyrics(ctx, db, catalog.LyricsRequest{Song: song.Title, Artist: "SUPER BEAVER", Information: "rights"})
		if err != nil {
			t.Fatal(err)
		}
		if fixture && (len(rights.Lyrics) != 1 || rights.Lyrics[0].CanonicalURL != "https://www.uta-net.com/song/326162/" || rights.Lyrics[0].StorageMode != "reference_only") {
			t.Fatal("missing work reference")
		}
		for _, kind := range []string{"full_text", "syntax"} {
			v, err := catalog.LookupLyrics(ctx, db, catalog.LyricsRequest{Song: song.Title, Information: kind})
			if err != nil || len(v.Lyrics)+len(v.Syntax) != 0 {
				t.Fatal("unauthorized lyrics or syntax")
			}
		}
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM hobby_music_collection_receipts WHERE entity_kind='song'").Scan(&n); err != nil || n != 1 {
			t.Fatalf("receipts=%d %v", n, err)
		}
		t.Logf("pass %d: read-only catalog=%s id=%s credits=%d work_refs=%d receipts=%d", i+1, found.Status, song.ItemID, len(song.Relations), len(rights.Lyrics), n)
		db.Close()
	}
	if !fixture {
		return
	}
	db := openMusic(t, path, false)
	second := "00000000-0000-4000-8000-000000000001"
	for _, bad := range []string{"not json", strings.Replace(raw, sampleRecording, second, 1), strings.Replace(raw, "SUPER BEAVER", "Other", 1), strings.Replace(raw, "ひたむき", "Other", 1), strings.Replace(raw, "artist-credit", "missing", 1)} {
		if err := ImportMusicBrainzRecording(ctx, db, sampleRecording, []byte(bad), time.Now()); err == nil {
			t.Fatal("bad recording accepted")
		}
	}
	twin := strings.Replace(raw, sampleRecording, second, 1)
	if err := ImportMusicBrainzRecording(ctx, db, second, []byte(twin), time.Now()); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db = openMusic(t, path, true)
	found, err := catalog.LookupCatalog(ctx, db, catalog.CatalogRequest{Kind: "song", Name: "ひたむき", Artist: "SUPER BEAVER"})
	if err != nil || found.Status != "ambiguous" || len(found.Candidates) != 2 || found.Candidates[0].ItemID == found.Candidates[1].ItemID {
		t.Fatal("same-title recording collapsed")
	}
	t.Log("two distinct recording IDs => ambiguous (not merged)")
}
