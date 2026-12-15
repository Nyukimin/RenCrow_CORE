package datacollection

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

func dramaFixture() string {
	date := func(prop, day string) string {
		return fmt.Sprintf(`{"rank":"normal","mainsnak":{"property":"%s","snaktype":"value","datavalue":{"type":"time","value":{"time":"+%sT00:00:00Z","precision":11,"calendarmodel":"http://www.wikidata.org/entity/Q1985727"}}}}`, prop, day)
	}
	return filmFixture("Q33", "Series", "Q5398426", fmt.Sprintf(`,"P136":[{"rank":"normal","mainsnak":%s}],"P495":[{"rank":"normal","mainsnak":%s}],"P580":[%s],"P582":[%s],"P1113":[{"rank":"normal","mainsnak":{"property":"P1113","snaktype":"value","datavalue":{"type":"quantity","value":{"amount":"+10","unit":"1"}}}}]`,
		wdItemFixture("P136", "Q1366112"), wdItemFixture("P495", "Q17"), date("P580", "2023-01-08"), date("P582", "2023-03-12")))
}
func TestWikidataDramaPreview(t *testing.T) {
	ctx := context.Background()
	spec := WikidataDramaSpec("Q33")
	p := filepath.Join(t.TempDir(), "preview.sqlite")
	calls := 0
	src := WikidataDrama{Fetcher: fakeHTTP(func(_ context.Context, u string, p wg.FetchPolicy) (wg.FetchArtifact, error) {
		calls++
		if u != filmTestRoot+"Q33.json" || p.RequestTimeout <= 0 || p.RequestTimeout > 8*time.Second || p.AllowLocalhost || p.MaxBodyBytes <= 0 || p.MaxBodyBytes > 1024*1024 {
			t.Fatal("unbounded source")
		}
		return wg.FetchArtifact{StatusCode: 200, FinalURL: u, FetchedAt: time.Unix(int64(calls), 0), ContentType: "application/json; charset=utf-8", Body: []byte(dramaFixture())}, nil
	})}
	for _, expected := range []int{1, 0} {
		db, e := OpenPreview(p)
		if e != nil {
			t.Fatal(e)
		}
		r := Run(ctx, spec, src, db)
		if e = db.Close(); e != nil {
			t.Fatal(e)
		}
		if r.Stage != "complete" || r.Verified != 1 || r.Changed != expected {
			t.Fatalf("series readback %+v", r)
		}
	}
	db, e := OpenPreview(p)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	rows, e := db.Read(ctx, spec.Owner, spec.Dataset)
	if e != nil || len(rows) != 1 || calls != 2 {
		t.Fatal("duplicate or missing series")
	}
	fields := rows[0].Fields
	if fields["start_date"].Value != "2023-01-08" || fields["end_date"].Value != "2023-03-12" || fields["episode_count"].Value != "10" || fields["episode_count"].Locator != "/entities/Q33/claims/P1113/0/mainsnak/datavalue/value/amount" || fields["revision"].Value != "123456" || len(fields) != 9 {
		t.Fatal("wrong series evidence")
	}
}
func TestWikidataDramaRejectsInvalidSeries(t *testing.T) {
	for _, tt := range []struct{ name, from, to string }{
		{"different series", "Q33", "Q34"}, {"not series", "Q5398426", "Q11424"}, {"non drama", "Q1366112", "Q1"}, {"foreign", "Q17", "Q38"}, {"in progress", "P582", "P999"}, {"ambiguous count", `"unit":"1"`, `"unit":"1","upperBound":"+12"`}, {"zero", "+10", "+0"}, {"fractional", "+10", "+10.5"}, {"reverse", "2023-01-08", "2023-04-08"}, {"coarse", `"precision":11`, `"precision":10`}, {"deprecated", "normal", "deprecated"}, {"malformed", "entities", "missing"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src := WikidataDrama{Fetcher: fakeHTTP(func(_ context.Context, u string, _ wg.FetchPolicy) (wg.FetchArtifact, error) {
				return wg.FetchArtifact{StatusCode: 200, FinalURL: u, FetchedAt: time.Now(), ContentType: "application/json", Body: []byte(strings.ReplaceAll(dramaFixture(), tt.from, tt.to))}, nil
			})}
			got, e := src.Fetch(context.Background(), WikidataDramaSpec("Q33"))
			if e == nil || len(got) != 0 {
				t.Fatal("unverified series accepted")
			}
		})
	}
}
func TestWikidataDramaDisallowsScopeChange(t *testing.T) {
	src := WikidataDrama{Fetcher: fakeHTTP(func(context.Context, string, wg.FetchPolicy) (wg.FetchArtifact, error) {
		t.Fatal("unexpected request")
		return wg.FetchArtifact{}, nil
	})}
	s := WikidataDramaSpec("Q33")
	s.Owner = "hobby_graph"
	for _, spec := range []Spec{s, WikidataDramaSpec("Q0"), WikidataDramaSpec("Q1/path")} {
		if _, e := src.Fetch(context.Background(), spec); e == nil {
			t.Fatal("only dedicated preview is allowed")
		}
	}
}
