package personrelatedcatalog

import (
	"context"
	"database/sql"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

type mangaTestFetch func(context.Context, string, wg.FetchPolicy) (wg.FetchArtifact, error)

func (f mangaTestFetch) Fetch(ctx context.Context, u string, p wg.FetchPolicy) (wg.FetchArtifact, error) {
	return f(ctx, u, p)
}

const mangaTestRow = `{
 "agent":{"type":"uri","value":"https://mediaarts-db.artmuseums.go.jp/id/C56645"},
 "work":{"type":"uri","value":"https://mediaarts-db.artmuseums.go.jp/id/C334557"},
 "kind":{"type":"uri","value":"https://mediaarts-db.artmuseums.go.jp/data/class#MangaBookSeries"},
 "edge":{"type":"uri","value":"http://purl.org/dc/terms/creator"},
 "name":{"type":"literal","value":"松本大洋"},
 "title":{"type":"literal","value":"ピンポン"},
 "authority":{"type":"literal","value":"http://id.ndl.go.jp/auth/entity/00207913"}
}`

func mangaTestBody(row string) string { return `{"results":{"bindings":[` + row + `]}}` }
func mangaFetch(t *testing.T, body string, status int) wg.FetchProvider {
	return mangaTestFetch(func(_ context.Context, u string, p wg.FetchPolicy) (wg.FetchArtifact, error) {
		t.Helper()
		v, e := url.Parse(u)
		if e != nil || v.Scheme != "https" || v.Host != "mediaarts-db.artmuseums.go.jp" || v.Path != "/sparql" || p.AllowLocalhost || p.MaxBodyBytes <= 0 || p.MaxBodyBytes > 64<<10 || p.RequestTimeout <= 0 || p.RequestTimeout > 10*time.Second {
			t.Fatal("unexpected source")
		}
		q := v.Query().Get("query")
		for _, token := range []string{"id:C56645", "id:C334557", "c:MangaBookSeries", "d:creator", "p:ndla", "LIMIT 2"} {
			if !strings.Contains(q, token) {
				t.Fatal("missing fixed evidence", token)
			}
		}
		if strings.Contains(q, "SERVICE") || strings.Contains(q, "schema:description") {
			t.Fatal("unexpected predicate")
		}
		return wg.FetchArtifact{StatusCode: status, FinalURL: u, FetchedAt: time.Date(2026, 12, 15, 4, 0, 0, 0, time.UTC),
			ContentType: "application/sparql-results+json; charset=UTF-8", Body: []byte(body)}, nil
	})
}
func TestPinnedMangaPersonLookupAndReplay(t *testing.T) {
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "source-hobby.sqlite")
	db, e := sql.Open("sqlite", p)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	if e = EnsureHobbySchema(ctx, db); e != nil {
		t.Fatal(e)
	}
	req, r, e := CollectMatsumotoMangaPreview(ctx, mangaFetch(t, mangaTestBody(mangaTestRow), 200))
	if e != nil {
		t.Fatal(e)
	}
	if req.MovieCatalogPersonID != "69924" || req.PersonName != "松本大洋" || req.Source != "mediaarts_db" || req.Category != CategoryManga {
		t.Fatal("wrong movie identity")
	}
	for range 2 {
		receipt, e := ImportVerifiedCollection(ctx, db, req, r, []string{"mediaarts-db.artmuseums.go.jp"})
		if e != nil || receipt.Status != "success" || receipt.ItemCount != 1 || receipt.RelationCount != 1 {
			t.Fatal(receipt, e)
		}
	}
	assertCount(t, db, "hobby_collection_receipts", 1)
	assertCount(t, db, "hobby_person_relations", 1)
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	db, e = sql.Open("sqlite", p)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	view, e := LookupWithCoverage(ctx, db, "69924", CategoryManga, 50)
	if e != nil || len(view.Items) != 1 || view.Items[0].DisplayName != "ピンポン" || view.Items[0].RelationType != "creator" || view.Items[0].SourceRecordID != "https://mediaarts-db.artmuseums.go.jp/id/C334557" || view.SummaryCoverage.Ready != 0 {
		t.Fatal("missing key evidence or false summary", e)
	}
	other, e := LookupWithCoverage(ctx, db, "69925", CategoryManga, 50)
	if e != nil || len(other.Items) != 0 {
		t.Fatal("lookup mistaken identity", e)
	}
}
func TestPinnedMangaPersonRejectsWrongEvidence(t *testing.T) {
	for _, v := range []struct {
		name, body string
		status     int
	}{
		{"same_name_wrong_agent", mangaTestBody(strings.Replace(mangaTestRow, "C56645", "C55", 1)), 200},
		{"same_name_wrong_authority", mangaTestBody(strings.Replace(mangaTestRow, "00207913", "00111111", 1)), 200},
		{"same_title_wrong_work", mangaTestBody(strings.Replace(mangaTestRow, "C334557", "C280230", 1)), 200},
		{"category_mismatch", mangaTestBody(strings.Replace(mangaTestRow, "MangaBookSeries", "MangaBook", 1)), 200},
		{"relation_mismatch", mangaTestBody(strings.Replace(mangaTestRow, "creator", "contributor", 1)), 200},
		{"missing_authority", mangaTestBody(strings.Replace(mangaTestRow, `"authority"`, `"fake"`, 1)), 200},
		{"unlinked", mangaTestBody(""), 200},
		{"ambiguous", mangaTestBody(mangaTestRow + "," + mangaTestRow), 200},
		{"denied", mangaTestBody(mangaTestRow), 403},
		{"limited", mangaTestBody(mangaTestRow), 429},
	} {
		t.Run(v.name, func(t *testing.T) {
			_, r, e := CollectMatsumotoMangaPreview(context.Background(), mangaFetch(t, v.body, v.status))
			if e == nil || r.Status == CollectionStatusReady || len(r.Artifact) != 0 {
				t.Fatal("unproved relation was emitted")
			}
		})
	}
}
