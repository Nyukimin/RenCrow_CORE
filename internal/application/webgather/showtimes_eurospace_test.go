package webgather

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

type euroFetch func(context.Context, string, wg.FetchPolicy) (wg.FetchArtifact, error)

func (f euroFetch) Fetch(c context.Context, u string, p wg.FetchPolicy) (wg.FetchArtifact, error) {
	return f(c, u, p)
}

const sampleEuro = `<!doctype html><title>ユーロスペース</title>
<article><h3>2027年1月1日（金）</h3>
スクリーン1
<div class="scrolltable"><table><tr class="time"><td>09:00</td></tr>
<tr><td><a href="/works/detail.php?w_id=002001">同じ名前</a><br>〜10:00</td></tr></table></div></article>
<article><h3>2027年1月2日（土）</h3>
スクリーン1
<div class="scrolltable"><table><tr class="time"><td>9:35</td><td>23:20</td></tr>
<tr><td><a href="/works/detail.php?w_id=002001">同じ名前</a><br>〜１１：２０<br>※予告8分</td>
<td><a href="/works/detail.php?w_id=002001">同じ名前</a><br>〜00:50<br>※予告なし</td></tr></table></div>
スクリーン2
<div class="scrolltable"><table><tr class="time"><td>18:00</td><td>22:40</td></tr>
<tr><td><a href="/works/detail.php?w_id=002002">同じ名前</a><br>※予告なし</td>
<td><a href="/works/detail.php?w_id=002003">映画祭</a><br>〜24:05<br>『他作品』</td></tr></table></div></article>
<article><h3>2027年1月3日（日）</h3>スクリーン1</article>`

func euroFixtureSource(t *testing.T, html string, status int, final string) EurospaceShowtimes {
	t.Helper()
	calls := 0
	return EurospaceShowtimes{Fetcher: euroFetch(func(_ context.Context, u string, p wg.FetchPolicy) (wg.FetchArtifact, error) {
		calls++
		if calls != 1 || u != EurospaceScheduleURL || p.AllowLocalhost || p.RequestTimeout <= 0 || p.RequestTimeout > 8*time.Second || p.MaxBodyBytes <= 0 || p.MaxBodyBytes > 256*1024 {
			t.Fatal("unexpected request")
		}
		return wg.FetchArtifact{StatusCode: status, FinalURL: final, ContentType: "text/html; charset=UTF-8", FetchedAt: time.Unix(2, 0), Body: []byte(html)}, nil
	})}
}
func TestEurospaceDateAndWorkEvidence(t *testing.T) {
	q := ShowtimeQuery{TheatreID: "eurospace", Date: "2027-01-02", Title: "同じ名前", WorkID: "002001"}
	r, e := euroFixtureSource(t, sampleEuro, 200, EurospaceScheduleURL).Read(context.Background(), q)
	if e != nil || r.Status != "verified" || r.TheatreID != "eurospace" || r.ScheduleDate != "2027-01-02" || r.SourceURL != EurospaceScheduleURL || r.ObservedAt.IsZero() || len(r.Shows) != 2 {
		t.Fatalf("lost scope or facts: %+v %v", r, e)
	}
	a, b := r.Shows[0], r.Shows[1]
	if a.Screen != 1 || a.WorkID != "002001" || a.Locator == "" || a.StartsAt.Format(time.RFC3339) != "2027-01-02T09:35:00+09:00" || a.EndsAt == nil || a.EndsAt.Format(time.RFC3339) != "2027-01-02T11:20:00+09:00" || b.EndsAt == nil || b.EndsAt.Format(time.RFC3339) != "2027-01-03T00:50:00+09:00" {
		t.Fatalf("unsafe times: %+v", r.Shows)
	}
	q.WorkID = "002002"
	r, e = euroFixtureSource(t, sampleEuro, 200, EurospaceScheduleURL).Read(context.Background(), q)
	if e != nil || len(r.Shows) != 1 || r.Shows[0].EndsAt != nil || r.Shows[0].Screen != 2 {
		t.Fatal("guessed end or lost screen")
	}
	q.WorkID = "002001"
	r, e = euroFixtureSource(t, strings.Replace(sampleEuro, "00:50", "24:50", 1), 200, EurospaceScheduleURL).Read(context.Background(), q)
	if e != nil || len(r.Shows) != 2 || r.Shows[1].EndsAt.Format(time.RFC3339) != "2027-01-03T00:50:00+09:00" {
		t.Fatal("explicit extended hour was discarded")
	}
}
func TestEurospaceAbsentAmbiguousAndUnpublished(t *testing.T) {
	for _, tt := range []struct{ date, title, id, status string }{
		{"2027-01-02", "同じ名前", "", "ambiguous_work"},
		{"2027-01-02", "同じ", "", "no_exact_match"},
		{"2027-01-02", "映画祭", "002003", "program_not_resolved"},
		{"2027-01-03", "同じ名前", "", "date_unpublished"},
		{"2027-01-04", "同じ名前", "", "date_not_on_page"},
	} {
		t.Run(tt.status, func(t *testing.T) {
			q := ShowtimeQuery{TheatreID: "eurospace", Date: tt.date, Title: tt.title, WorkID: tt.id}
			r, e := euroFixtureSource(t, sampleEuro, 200, EurospaceScheduleURL).Read(context.Background(), q)
			if e != nil || r.Status != tt.status || len(r.Shows) != 0 {
				t.Fatalf("incorrect certainty: %+v %v", r, e)
			}
		})
	}
}
func TestEurospaceRejectsUnprovenSourceOrLayout(t *testing.T) {
	for _, tt := range []struct {
		name, html, final string
		status            int
	}{
		{"reassigned column", strings.Replace(sampleEuro, "<td>23:20</td>", "", 1), EurospaceScheduleURL, 200},
		{"inverted daytime end", strings.Replace(sampleEuro, "１１：２０", "8:00", 1), EurospaceScheduleURL, 200},
		{"invalid end", strings.Replace(sampleEuro, "00:50", "29:99", 1), EurospaceScheduleURL, 200},
		{"foreign link", strings.ReplaceAll(sampleEuro, `href="/works/detail.php`, `href="https://elsewhere.invalid/works/detail.php`), EurospaceScheduleURL, 200},
		{"wrong site", strings.Replace(sampleEuro, "ユーロスペース", "another theater", 1), EurospaceScheduleURL, 200},
		{"wrong URL", sampleEuro, "https://example.invalid/data", 200},
		{"403", sampleEuro, EurospaceScheduleURL, 403},
		{"429", sampleEuro, EurospaceScheduleURL, 429},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, e := euroFixtureSource(t, tt.html, tt.status, tt.final).Read(context.Background(), ShowtimeQuery{TheatreID: "eurospace", Date: "2027-01-02", Title: "同じ名前"})
			if e == nil || len(r.Shows) != 0 {
				t.Fatal("unproven data accepted")
			}
		})
	}
	f := EurospaceShowtimes{Fetcher: euroFetch(func(context.Context, string, wg.FetchPolicy) (wg.FetchArtifact, error) {
		t.Fatal("unexpected network")
		return wg.FetchArtifact{}, errors.New("unreachable")
	})}
	for _, q := range []ShowtimeQuery{{TheatreID: "forbidden", Date: "2027-01-02", Title: "target"}, {TheatreID: "eurospace", Date: "2027-02-30", Title: "target"}, {TheatreID: "eurospace", Date: "2027-01-02", Title: "target", WorkID: "?broken"}} {
		if _, e := f.Read(context.Background(), q); e == nil {
			t.Fatal("invalid scope")
		}
	}
}
