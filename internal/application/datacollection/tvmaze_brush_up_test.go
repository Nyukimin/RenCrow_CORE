package datacollection

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

func tvFixture() string {
	rows := make([]json.RawMessage, 10)
	// These dates are checked against the individual Japanese broadcaster pages,
	// rather than deriving a weekly schedule from the first and last episodes.
	days := []string{"2023-01-08", "2023-01-15", "2023-01-22", "2023-01-29", "2023-02-05", "2023-02-12", "2023-02-19", "2023-02-26", "2023-03-05", "2023-03-12"}
	for i, day := range days {
		id := 2505179 + i
		rows[i] = json.RawMessage(fmt.Sprintf(`{"id":%d,"name":"Do Not Import Title","type":"regular","season":1,"number":%d,"airdate":"%s","airstamp":"2099-01-01T14:00:00Z","summary":"Do Not Import Text","image":{"original":"https://not-a-data-source.invalid/file"},"_links":{"self":{"href":"https://api.tvmaze.com/episodes/%d"},"show":{"href":"https://api.tvmaze.com/shows/67489","name":"Do Not Import Show Label"}}}`, id, i+1, day, id))
	}
	b, _ := json.Marshal(rows)
	return string(b)
}

func TestTVmazeBrushUpReadback(t *testing.T) {
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "preview.sqlite")
	spec := TVmazeBrushUpSpec()
	calls := 0
	src := TVmazeBrushUp{Fetcher: fakeHTTP(func(_ context.Context, u string, p wg.FetchPolicy) (wg.FetchArtifact, error) {
		calls++
		if u != "https://api.tvmaze.com/shows/67489/episodes" || p.RequestTimeout <= 0 || p.RequestTimeout > 8*time.Second || p.AllowLocalhost || p.MaxBodyBytes <= 0 || p.MaxBodyBytes > 128*1024 {
			t.Fatal("unbounded or unexpected source")
		}
		return wg.FetchArtifact{StatusCode: 200, FinalURL: u, ContentType: "application/json; charset=utf-8", FetchedAt: time.Unix(int64(calls), 0), Body: []byte(tvFixture())}, nil
	})}
	for _, expected := range []int{10, 0} {
		db, e := OpenPreview(p)
		if e != nil {
			t.Fatal(e)
		}
		r := Run(ctx, spec, src, db)
		if e = db.Close(); e != nil {
			t.Fatal(e)
		}
		if r.Stage != "complete" || r.Verified != 10 || r.Changed != expected {
			t.Fatalf("unexpected import %+v", r)
		}
	}
	db, e := OpenPreview(p)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	records, e := db.Read(ctx, spec.Owner, spec.Dataset)
	if e != nil || len(records) != 10 || calls != 2 {
		t.Fatal("extra requests or records")
	}
	for _, r := range records {
		f := r.Fields
		if len(f) != 10 || f["attribution"].Value != "TVmaze" || f["attribution_url"].Value != tvmazeShow || f["license"].Value != "CC BY-SA 4.0" || f["license_url"].Value != bySa4 || !strings.Contains(f["reuse_notice"].Value, "subset") {
			t.Fatal("missing mandatory credit or stored unexpected fields")
		}
	}
	sixth := records[5].Fields
	if records[5].ID != "2505184" || sixth["episode_number"].Value != "6" || sixth["original_airdate"].Value != "2023-02-12" || sixth["original_airdate"].URL != tvmazeEpisodes || sixth["original_airdate"].Locator != "/5/airdate" {
		t.Fatal("actual nationwide original airdate not proven")
	}
	payload, _ := json.Marshal(records)
	for _, no := range []string{"Do Not Import", "2099-01-01", "not-a-data-source.invalid", "local.rencrow"} {
		if strings.Contains(string(payload), no) {
			t.Fatal("excluded title, summary or derived air timestamp copied")
		}
	}
}
func TestTVmazeBrushUpRejectsIncompleteOrChangedBatch(t *testing.T) {
	first := strings.SplitN(strings.TrimPrefix(tvFixture(), "["), `},{"id"`, 2)[0] + "}"
	for _, tc := range []struct {
		name, body, final string
		status            int
	}{
		{"missing", "[" + first + "]", tvmazeEpisodes, 200},
		{"dup", strings.Replace(tvFixture(), `"number":2,`, `"number":1,`, 1), tvmazeEpisodes, 200},
		{"wrong episode id", strings.ReplaceAll(tvFixture(), "2505179", "2505200"), tvmazeEpisodes, 200},
		{"wrong series", strings.Replace(tvFixture(), "/shows/67489", "/shows/9", 1), tvmazeEpisodes, 200},
		{"special", strings.Replace(tvFixture(), `"type":"regular"`, `"type":"significant_special"`, 1), tvmazeEpisodes, 200},
		{"spinoff", strings.Replace(tvFixture(), `"season":1`, `"season":2`, 1), tvmazeEpisodes, 200},
		{"re-release", strings.Replace(tvFixture(), "2023-02-12", "2026-12-15", 1), tvmazeEpisodes, 200},
		{"final URL", tvFixture(), "https://elsewhere.invalid", 200},
		{"redirect status", tvFixture(), tvmazeEpisodes, 302},
		{"rate limit", tvFixture(), tvmazeEpisodes, 429},
		{"auth", tvFixture(), tvmazeEpisodes, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			src := TVmazeBrushUp{Fetcher: fakeHTTP(func(_ context.Context, u string, p wg.FetchPolicy) (wg.FetchArtifact, error) {
				calls++
				return wg.FetchArtifact{StatusCode: tc.status, FinalURL: tc.final, ContentType: "application/json", FetchedAt: time.Now(), Body: []byte(tc.body)}, nil
			})}
			rs, e := src.Fetch(context.Background(), TVmazeBrushUpSpec())
			if e == nil || calls != 1 || len(rs) != 0 {
				t.Fatal("partial load or retry accepted")
			}
		})
	}
}
func TestTVmazeBrushUpDisallowsLicenseOrScopeChange(t *testing.T) {
	src := TVmazeBrushUp{Fetcher: fakeHTTP(func(context.Context, string, wg.FetchPolicy) (wg.FetchArtifact, error) {
		t.Fatal("unexpected request")
		return wg.FetchArtifact{}, nil
	})}

	s := TVmazeBrushUpSpec()
	s.Owner = "hobby_graph"
	if _, e := src.Fetch(context.Background(), s); e == nil {
		t.Fatal("only isolated preview allowed")
	}
	s = TVmazeBrushUpSpec()
	s.Dataset = "drama.cc0"
	if _, e := src.Fetch(context.Background(), s); e == nil {
		t.Fatal("licensing boundary removed")
	}
	s = TVmazeBrushUpSpec()
	s.Required = s.Required[:9]
	if _, e := src.Fetch(context.Background(), s); e == nil {
		t.Fatal("credit retention contract changed")
	}
}
