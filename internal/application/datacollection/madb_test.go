package datacollection

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

// Synthetic data, not an API capture. Different collections share a title.
const madbRow = `{
 "series":{"type":"uri","value":"https://mediaarts-db.artmuseums.go.jp/id/C10"},
 "item":{"type":"uri","value":"https://mediaarts-db.artmuseums.go.jp/id/M100"},
 "itemType":{"type":"uri","value":"https://mediaarts-db.artmuseums.go.jp/data/class#AnimationTVProgram"},
 "seriesType":{"type":"uri","value":"https://mediaarts-db.artmuseums.go.jp/data/class#AnimationTVRegularSeries"},
 "title":{"type":"literal","value":"試験作品"},
 "number":{"type":"literal","value":"7"},
 "date":{"type":"literal","value":"2024-02-29"}
}`

func madbBody(row string) string { return `{"results":{"bindings":[` + row + `]}}` }
func TestMADBReopenAndCorrection(t *testing.T) {
	ctx := context.Background()
	anime := MADBTarget{Category: "anime", Series: "C10", Item: "M100", Number: "7"}
	manga := MADBTarget{Category: "manga", Series: "C20", Item: "M200", Number: "7"}
	volume := strings.NewReplacer("C10", "C20", "M100", "M200", "AnimationTVProgram", "MangaBook", "AnimationTVRegularSeries", "MangaBookSeries").Replace(madbRow)
	path := filepath.Join(t.TempDir(), "preview.sqlite")
	for i, v := range []struct {
		x        MADBTarget
		row, key string
		changed  int
	}{
		{anime, madbRow, "episodeNumber", 1},
		{manga, volume, "volumeNumber", 1},
		{anime, madbRow, "episodeNumber", 0},
		{manga, strings.Replace(volume, "2024-02-29", "2024-03-01", 1), "volumeNumber", 1},
	} {
		db, e := OpenPreview(path)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { db.Close() })
		n := 0
		at := time.Date(2026, 12, 15, 2, i, 0, 0, time.UTC)
		f := fakeHTTP(func(_ context.Context, u string, p wg.FetchPolicy) (wg.FetchArtifact, error) {
			n++
			parsed, e := url.Parse(u)
			if e != nil || parsed.Scheme != "https" || parsed.Host != "mediaarts-db.artmuseums.go.jp" || parsed.Path != "/sparql" || p.RequestTimeout <= 0 || p.RequestTimeout > 10*time.Second || p.AllowLocalhost || p.MaxBodyBytes <= 0 || p.MaxBodyBytes > 64*1024 {
				t.Fatal("unexpected route")
			}
			q := parsed.Query().Get("query")
			for _, token := range []string{"id:" + v.x.Item, "s:isPartOf", "s:" + v.key, "s:datePublished", "LIMIT 2"} {
				if !strings.Contains(q, token) {
					t.Fatal("missing field", token)
				}
			}
			if strings.Contains(q, "SERVICE") || strings.Contains(q, "actor") {
				t.Fatal("broad query")
			}
			return wg.FetchArtifact{StatusCode: 200, ContentType: "application/sparql-results+json; charset=UTF-8", FetchedAt: at, FinalURL: u, Body: []byte(madbBody(v.row))}, nil
		})
		r := RunMADBPreview(ctx, v.x, f, db)
		if n != 1 || r.Stage != "complete" || r.Verified != 1 || r.Changed != v.changed {
			t.Fatal(r, n)
		}
		if e = db.Close(); e != nil {
			t.Fatal(e)
		}
	}
	db, e := OpenPreview(path)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for _, v := range []struct {
		x    MADBTarget
		date string
	}{{anime, "2024-02-29"}, {manga, "2024-03-01"}} {
		s := v.x.Spec()
		records, e := db.Read(ctx, s.Owner, s.Dataset)
		if e != nil || len(records) != 1 || records[0].ID != v.x.Item {
			t.Fatal("readback", e)
		}
		fields := records[0].Fields
		if fields["title"].Value != "試験作品" || fields["series"].Value != "https://mediaarts-db.artmuseums.go.jp/id/"+v.x.Series || fields["number"].Value != "7" || fields["date"].Value != v.date || !strings.Contains(fields["attribution"].Value, "MADB Lab") {
			t.Fatal("missing provenance or incorrect update")
		}
	}
}
func TestMADBRejects(t *testing.T) {
	ctx := context.Background()
	db, e := OpenPreview(filepath.Join(t.TempDir(), "preview.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	target := MADBTarget{Category: "anime", Series: "C10", Item: "M100", Number: "7"}
	for _, v := range []struct {
		name, row, want string
		status          int
	}{
		{"zero", madbBody(""), "not_found", 200},
		{"ambiguous", madbBody(madbRow + "," + madbRow), "ambiguous", 200},
		{"wrong_series", madbBody(strings.Replace(madbRow, "C10", "C99", 1)), "identity_mismatch", 200},
		{"wrong_volume", madbBody(strings.Replace(madbRow, `"7"`, `"8"`, 1)), "identity_mismatch", 200},
		{"wrong_item", madbBody(strings.Replace(madbRow, "M100", "M101", 1)), "identity_mismatch", 200},
		{"wrong_class", madbBody(strings.Replace(madbRow, "AnimationTVProgram", "MangaBook", 1)), "identity_mismatch", 200},
		{"wrong_host", madbBody(strings.Replace(madbRow, "mediaarts-db.artmuseums.go.jp", "example.org", 1)), "identity_mismatch", 200},
		{"invalid_date", madbBody(strings.Replace(madbRow, "2024-02-29", "2023-02-29", 1)), "invalid_response", 200},
		{"no_title", madbBody(strings.Replace(madbRow, "試験作品", "", 1)), "invalid_response", 200},
		{"malformed", "{}", "invalid_response", 200},
		{"redirect", madbBody(madbRow), "invalid_response", 302},
		{"limited", "{}", "rate_limited", 429},
		{"timeout", "{}", "timeout", 0},
		{"denied", "{}", "access_denied", 403},
	} {
		t.Run(v.name, func(t *testing.T) {
			calls := 0
			f := fakeHTTP(func(_ context.Context, u string, _ wg.FetchPolicy) (wg.FetchArtifact, error) {
				calls++
				a := wg.FetchArtifact{StatusCode: v.status, ContentType: "application/json", FinalURL: u, FetchedAt: time.Now(), Body: []byte(v.row)}
				if v.status == 0 {
					return a, context.DeadlineExceeded
				}
				if v.status == 429 {
					return a, fmt.Errorf("transport detail")
				}
				return a, nil
			})
			r := RunMADBPreview(ctx, target, f, db)
			if calls != 1 || r.Stage != "fetch" || r.Reason != v.want || r.Verified != 0 {
				t.Fatal(r)
			}
		})
	}
	for _, bad := range []MADBTarget{{"anime", "C10", "M100 } SERVICE", "7"}, {"drama", "C10", "M100", "7"}, {"anime", "M10", "M100", "7"}, {"anime", "C10", "M100", "-1"}} {
		if ValidateSpec(bad.Spec()) == nil {
			t.Fatal("valid unexpected target")
		}
	}
	var n int
	if e = db.db.QueryRow("SELECT COUNT(*) FROM observation").Scan(&n); e != nil || n != 0 {
		t.Fatal("stored unverified work")
	}
}
