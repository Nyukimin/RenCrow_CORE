package viewer

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMusicBrainzAuthorityBoundary(t *testing.T) {
	ctx := t.Context()
	for _, c := range []struct {
		name, body string
		refs       int
	}{
		{"other_source", strings.Replace(sampleEvidence, "https://www.uta-net.com/song/326162/", "https://example.org/lyrics", 1), 0},
		{"not_lyrics", strings.Replace(sampleEvidence, `"type":"lyrics"`, `"type":"other"`, 1), 0},
		{"multilingual", strings.Replace(sampleEvidence, `"language":"jpn"`, `"languages":["jpn","eng"]`, 1), 0},
		{"languages_array", strings.Replace(sampleEvidence, `"language":"jpn"`, `"languages":["jpn"]`, 1), 1},
		{"no_reference", strings.Replace(sampleEvidence, `"relations":[`, `"none":[`, 1), 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			db := openMusic(t, filepath.Join(t.TempDir(), "db.sqlite"), false)
			if err := ImportMusicBrainzRecording(ctx, db, sampleRecording, []byte(c.body), time.Now()); err != nil {
				t.Fatal(err)
			}
			var n int
			if err := db.QueryRow("SELECT count(*) FROM hobby_music_lyrics").Scan(&n); err != nil || n != c.refs {
				t.Fatalf("refs=%d want=%d err=%v", n, c.refs, err)
			}
		})
	}
}
