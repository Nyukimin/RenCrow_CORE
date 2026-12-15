package datacollection

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

func TestArxivFallbackRejectsLatestVersionAndPreservesOwner(t *testing.T) {
	ctx := context.Background()
	const target = "1706.03762v1"
	const datacite = "https://api.datacite.org/dois/10.48550/arxiv.1706.03762"
	s := ArxivSpec(target)
	s.Hosts = append(s.Hosts, "api.datacite.org")
	p := filepath.Join(t.TempDir(), "preview.sqlite")
	db, e := OpenPreview(p)
	if e != nil {
		t.Fatal(e)
	}
	arxiv := BoundSource{ID: "arxiv-html", Group: "arxiv-html", Hosts: []string{"arxiv.org"}}
	primary := arxivFetchFixture(func(_ context.Context, url string, _ wg.FetchPolicy) (wg.FetchArtifact, error) {
		return wg.FetchArtifact{StatusCode: 200, ContentType: "text/html", FinalURL: url, FetchedAt: now,
			Body: []byte(arxivFixture(target, "1706.03762", "2017/06/12", "2017/06/12"))}, nil
	})
	arxiv.Adapter = Arxiv{primary}
	plan := []SourceRoute{{ID: arxiv.ID, Enabled: true, Priority: 1}}
	if r := RunRouted(ctx, s, plan, []BoundSource{arxiv}, db, now); r.Stage != "complete" || r.Changed != 1 {
		t.Fatal(r)
	}
	before, e := db.Read(ctx, s.Owner, s.Dataset)
	if e != nil || len(before) != 1 {
		t.Fatalf("seed: %v %+v", e, before)
	}
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	db, e = OpenPreview(p)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	arxiv.Adapter = Arxiv{RoutedHTTP(arxivFetchFixture(func(context.Context, string, wg.FetchPolicy) (wg.FetchArtifact, error) {
		return wg.FetchArtifact{}, wg.NewError(wg.ErrFetchTimeout, "injected, no upstream request")
	}))}
	// Real-source negative control: DataCite DOI is shared by v1 and v7.
	// The fixture uses the actual observed identity, dates and DOI as facts.
	// It deliberately stamps the requested storage key, modeling a faulty normalization.
	// No paper abstract, ranked excerpt or response body is redistributed.
	alternativeCalls := 0
	backup := BoundSource{ID: "datacite-fixture", Group: "datacite-fixture", Hosts: []string{"api.datacite.org"}, Adapter: routingFetch(func(_ context.Context, _ Spec) ([]Record, error) {
		alternativeCalls++
		f := func(v, l string) Fact { return Fact{Value: v, URL: datacite, Locator: l, Method: "official_api"} }
		return []Record{{ID: target, At: now.Add(time.Minute), Fields: map[string]Fact{
			"official_id":  f("1706.03762v7", "/data/attributes/version"),
			"title":        f("Attention Is All You Need", "/data/attributes/titles/0/title"),
			"authors":      f("[\"Ashish Vaswani\"]", "/data/attributes/creators"),
			"submitted_on": f("2017-06-12", "/data/attributes/dates:v1"),
			"version_on":   f("2023-08-02", "/data/attributes/dates:v7"),
		}}}, nil
	})}
	plan = append(plan, SourceRoute{ID: backup.ID, Enabled: true, Priority: 2})
	r := RunRouted(ctx, s, plan, []BoundSource{arxiv, backup}, db, now.Add(time.Minute))
	if r.Stage != "validation" || r.Changed != 0 || r.Verified != 0 || alternativeCalls != 1 || len(r.Attempts) != 2 || r.Attempts[0].Result != "unavailable" {
		t.Fatalf("want version-specific rejection after one fallback: %+v calls=%d", r, alternativeCalls)
	}
	got, e := db.Read(ctx, s.Owner, s.Dataset)
	if e != nil || len(got) != 1 || string(encode(got[0])) != string(encode(before[0])) {
		t.Fatalf("wrong version/provenance/freshness: %+v %v", got, e)
	}
	var revisions int
	if e = db.db.QueryRow("SELECT count(*) FROM revision").Scan(&revisions); e != nil || revisions != 1 {
		t.Fatal(fmt.Sprint("revision count: ", revisions, " / ", e))
	}
}
