package datacollection

import (
	"context"
	"fmt"
	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const filmTestRoot = "https://www.wikidata.org/wiki/Special:EntityData/"

func filmFixture(qid, label, kind, extra string) string {
	return fmt.Sprintf(`{"entities":{"%s":{"id":"%s","type":"item","lastrevid":123456,"labels":{"ja":{"language":"ja","value":"%s"}},"claims":{"P31":[{"rank":"normal","mainsnak":%s}]%s}}}}`, qid, qid, label, wdItemFixture("P31", kind), extra)
}
func wdItemFixture(prop, id string) string {
	return fmt.Sprintf(`{"property":"%s","snaktype":"value","datavalue":{"type":"wikibase-entityid","value":{"id":"%s","entity-type":"item","numeric-id":%s}}}`, prop, id, id[1:])
}
func wdDateFixture(territory, date string) string {
	return fmt.Sprintf(`{"rank":"normal","qualifiers":{"P291":[%s]},"mainsnak":{"property":"P577","snaktype":"value","datavalue":{"type":"time","value":{"time":"+%sT00:00:00Z","precision":11,"calendarmodel":"http://www.wikidata.org/entity/Q1985727"}}}}`, wdItemFixture("P291", territory), date)
}
func wdTestFilm() string {
	return filmFixture("Q11", "Example", "Q11424", fmt.Sprintf(`,"P57":[{"rank":"normal","mainsnak":%s}],"P577":[%s,%s]`, wdItemFixture("P57", "Q22"), wdDateFixture("Q126101704", "2025-05-18"), wdDateFixture("Q17", "2025-06-06")))
}
func TestWikidataFilmPair(t *testing.T) {
	ctx := context.Background()
	s := WikidataFilmSpec("Q11", "Q22")
	path := filepath.Join(t.TempDir(), "preview.sqlite")
	calls := 0
	a := WikidataFilm{Fetcher: fakeHTTP(func(_ context.Context, endpoint string, p wg.FetchPolicy) (wg.FetchArtifact, error) {
		calls++
		if p.RequestTimeout <= 0 || p.RequestTimeout > 8*time.Second || p.AllowLocalhost || p.MaxBodyBytes <= 0 || p.MaxBodyBytes > 1024*1024 {
			t.Fatal(p)
		}
		body := wdTestFilm()
		if endpoint == filmTestRoot+"Q22.json" {
			body = filmFixture("Q22", "Director", "Q5", "")
		} else if endpoint != filmTestRoot+"Q11.json" {
			t.Fatal(endpoint)
		}
		return wg.FetchArtifact{StatusCode: 200, FinalURL: endpoint, ContentType: "application/json; charset=utf-8", Body: []byte(body), FetchedAt: time.Unix(int64(calls), 0)}, nil
	})}
	for _, changed := range []int{2, 0} {
		db, err := OpenPreview(path)
		if err != nil {
			t.Fatal(err)
		}
		report := Run(ctx, s, a, db)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if report.Stage != "complete" || report.Verified != 2 || report.Changed != changed {
			t.Fatalf("paired readback: %+v", report)
		}
	}
	db, err := OpenPreview(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r, err := db.Read(ctx, s.Owner, s.Dataset)
	if err != nil || len(r) != 2 || calls != 4 {
		t.Fatalf("rows %d, calls %d, err %v", len(r), calls, err)
	}
	d := r[0].Fields["release_date_jp"]
	if d.Value != "2025-06-06" || !strings.Contains(d.Locator, "/P577/1/") || d.URL != filmTestRoot+"Q11.json" || d.Method != "direct" || r[0].Fields["director_qid"].Value != "Q22" || r[1].Fields["label_ja"].Value != "Director" || r[1].Fields["qid"].Value != "Q22" || r[0].Fields["revision"].Value != "123456" {
		t.Fatal("incorrect evidence")
	}
}

func TestWikidataFilmRejectsUnprovenPair(t *testing.T) {
	film := wdTestFilm()
	director := filmFixture("Q22", "Director", "Q5", "")
	for _, tc := range []struct {
		name, badFilm, badPerson string
		status, calls            int
	}{
		{"wrong director", strings.ReplaceAll(film, wdItemFixture("P57", "Q22"), wdItemFixture("P57", "Q23")), director, 200, 1},
		{"not film", strings.ReplaceAll(film, "Q11424", "Q1"), director, 200, 1},
		{"no domestic date", strings.ReplaceAll(film, "Q17", "Q38"), director, 200, 1},
		{"two domestic dates", strings.ReplaceAll(film, wdItemFixture("P291", "Q126101704"), wdItemFixture("P291", "Q17")), director, 200, 1},
		{"coarse date", strings.ReplaceAll(film, `"precision":11`, `"precision":10`), director, 200, 1},
		{"invalid date", strings.ReplaceAll(film, "2025-06-06", "2025-02-29"), director, 200, 1},
		{"deprecated", strings.ReplaceAll(film, "normal", "deprecated"), director, 200, 1},
		{"invalid json", "{}!", director, 200, 1},
		{"missing label", film, strings.ReplaceAll(director, "Director", ""), 200, 2},
		{"wrong person", film, strings.ReplaceAll(director, "Q22", "Q77"), 200, 2},
		{"not human", film, strings.ReplaceAll(director, "Q5", "Q11424"), 200, 2},
		{"rate limited", film, director, 429, 1},
		{"auth", film, director, 403, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			a := WikidataFilm{Fetcher: fakeHTTP(func(_ context.Context, u string, _ wg.FetchPolicy) (wg.FetchArtifact, error) {
				calls++
				body := tc.badFilm
				if calls == 2 {
					body = tc.badPerson
				}
				return wg.FetchArtifact{FinalURL: u, StatusCode: tc.status, Body: []byte(body), ContentType: "application/json", FetchedAt: time.Now()}, nil
			})}
			got, err := a.Fetch(context.Background(), WikidataFilmSpec("Q11", "Q22"))
			if err == nil || len(got) != 0 || calls != tc.calls {
				t.Fatalf("unexpected partial pair or further requests: calls=%d, err=%v", calls, err)
			}
		})
	}
}
func TestWikidataFilmFailsBeforeNetwork(t *testing.T) {
	a := WikidataFilm{Fetcher: fakeHTTP(func(context.Context, string, wg.FetchPolicy) (wg.FetchArtifact, error) {
		t.Fatal("unsafe network call")
		return wg.FetchArtifact{}, nil
	})}
	for _, id := range []string{"Q11", "Q0", "Q0001", "Q11/extra", "Q42?", "Qabc", "123", "Q12:99"} {
		if _, err := a.Fetch(context.Background(), WikidataFilmSpec("Q11", id)); err == nil {
			t.Fatal(id)
		}
	}
}
