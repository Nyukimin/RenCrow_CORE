package datacollection_test

import (
	"context"
	c "github.com/Nyukimin/RenCrow_CORE/internal/application/datacollection"
	w "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The broadcaster pages are separate human cross-checks. This test only
// requests CC0 item data; it does not copy story pages or episode text.
func TestWikidataDramaLive(t *testing.T) {
	if os.Getenv("RENCROW_WIKIDATA_DRAMA_LIVE") != "1" {
		t.Skip("one explicit Wikidata EntityData request")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p := filepath.Join(t.TempDir(), "preview.sqlite")
	db, e := c.OpenPreview(p)
	if e != nil {
		t.Fatal(e)
	}
	s := c.WikidataDramaSpec("Q115184826")
	r := c.Run(ctx, s, c.WikidataDrama{Fetcher: w.NewWikidataFilmFetcher()}, db)
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	if r.Stage != "complete" || r.Verified != 1 || r.Changed != 1 {
		t.Fatalf("series %+v", r)
	}
	db, e = c.OpenPreview(p)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	rows, e := db.Read(ctx, s.Owner, s.Dataset)
	if e != nil || len(rows) != 1 {
		t.Fatal("missing series after reopen")
	}
	f := rows[0].Fields
	if f["label_ja"].Value != "ブラッシュアップライフ" || f["start_date"].Value != "2023-01-08" || f["end_date"].Value != "2023-03-12" || f["episode_count"].Value != "10" {
		t.Fatal("series facts changed; recheck original broadcaster")
	}
	t.Logf("CC0 series Q115184826 verified after reopen; revision=%s", f["revision"].Value)
}
