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

type arxivFetchFixture func(context.Context, string, wg.FetchPolicy) (wg.FetchArtifact, error)

func (f arxivFetchFixture) Fetch(ctx context.Context, url string, pol wg.FetchPolicy) (wg.FetchArtifact, error) {
	return f(ctx, url, pol)
}

func arxivFixture(pageID, sourceID, submitted, version string) string {
	return fmt.Sprintf(`<html><head><meta property="og:url" content="https://arxiv.org/abs/%s">
<meta name="citation_arxiv_id" content="%s"><meta name="citation_title" content="A &amp; B">
<meta name="citation_author" content="Author, One"><meta name="citation_author" content="Author, Two">
<meta name="citation_date" content="%s"><meta name="citation_online_date" content="%s">
</head><body>text out of scope</body></html>`, pageID, sourceID, submitted, version)
}
func TestArxivVersionedMetadataReadback(t *testing.T) {
	target := "1706.03762v7"
	expectedURL := "https://arxiv.org/abs/" + target
	fetch := arxivFetchFixture(func(_ context.Context, url string, pol wg.FetchPolicy) (wg.FetchArtifact, error) {
		if url != expectedURL || pol.MaxBodyBytes <= 0 || pol.MaxBodyBytes > 512*1024 || pol.RequestTimeout <= 0 {
			t.Fatalf("unexpected direct fetch: %v %+v", url, pol)
		}
		return wg.FetchArtifact{StatusCode: 200, FinalURL: url, ContentType: "text/html; charset=utf-8", FetchedAt: time.Date(2026, 12, 15, 6, 2, 0, 0, time.UTC), Body: []byte(arxivFixture(target, "1706.03762", "2017/06/12", "2023/08/02"))}, nil
	})
	path := filepath.Join(t.TempDir(), "preview.sqlite")
	db, err := OpenPreview(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	spec := ArxivSpec(target)
	if r := Run(context.Background(), spec, Arxiv{fetch}, db); r.Stage != "complete" || r.Verified != 1 || r.Changed != 1 {
		t.Fatalf("want verified source metadata: %+v", r)
	}
	db.Close()
	db, err = OpenPreview(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	g, err := db.Read(context.Background(), spec.Owner, spec.Dataset)
	if err != nil || len(g) != 1 {
		t.Fatalf("reopen readback %v %+v", err, g)
	}
	for k, v := range map[string]string{"official_id": target, "title": "A & B", "authors": "[\"Author, One\",\"Author, Two\"]", "submitted_on": "2017-06-12", "version_on": "2023-08-02"} {
		f := g[0].Fields[k]
		if f.Value != v || f.URL != expectedURL || f.Method != "direct" || f.Locator == "" {
			t.Errorf("bad evidence for %s: %+v", k, f)
		}
	}
	if r := Run(context.Background(), spec, Arxiv{fetch}, db); r.Stage != "complete" || r.Verified != 1 || r.Changed != 0 {
		t.Fatalf("repeat: %+v", r)
	}
}

func TestArxivDoesNotAcceptWrongVersionOrFeed(t *testing.T) {
	target := "1706.03762v7"
	valid := arxivFixture(target, "1706.03762", "2017/06/12", "2023/08/02")
	for _, tc := range []struct{ name, media, body, final string }{
		{"wrong version", "text/html", strings.Replace(valid, "1706.03762v7", "1706.03762v6", 1), ""},
		{"wrong id", "text/html", strings.Replace(valid, `content="1706.03762"`, `content="1706.03763"`, 1), ""},
		{"feed", "application/atom+xml", valid, ""},
		{"redirect", "text/html", valid, "https://another.example/abs/" + target},
		{"bad date", "text/html", strings.Replace(valid, "2023/08/02", "2023/02/30", 1), ""},
		{"duplicate title", "text/html", strings.Replace(valid, "</head>", `<meta name="citation_title" content="Different"></head>`, 1), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := arxivFetchFixture(func(_ context.Context, url string, _ wg.FetchPolicy) (wg.FetchArtifact, error) {
				if tc.final != "" {
					url = tc.final
				}
				return wg.FetchArtifact{StatusCode: 200, FinalURL: url, ContentType: tc.media, FetchedAt: time.Now(), Body: []byte(tc.body)}, nil
			})
			if _, err := (Arxiv{f}).Fetch(context.Background(), ArxivSpec(target)); err == nil {
				t.Fatal("unverified metadata succeeded")
			}
		})
	}
	f := arxivFetchFixture(func(context.Context, string, wg.FetchPolicy) (wg.FetchArtifact, error) {
		t.Fatal("unversioned target must not fetch")
		return wg.FetchArtifact{}, nil
	})
	if _, err := (Arxiv{f}).Fetch(context.Background(), ArxivSpec("1706.03762")); err == nil {
		t.Fatal("unversioned target accepted")
	}
}
