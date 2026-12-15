package datacollection_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	c "github.com/Nyukimin/RenCrow_CORE/internal/application/datacollection"
	w "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
)

// Explicit opt-in. CC0 Wikidata metadata, not a film screening schedule or
// an assertion of an identity match with an existing movie_catalog person.
func TestWikidataFilmLive(t *testing.T) {
	if os.Getenv("RENCROW_WIKIDATA_FILM_LIVE") != "1" {
		t.Skip("requires two public Wikidata EntityData GETs")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "preview.sqlite")
	db, err := c.OpenPreview(path)
	if err != nil {
		t.Fatal(err)
	}
	s := c.WikidataFilmSpec("Q134906322", "Q614697")
	adapter := c.WikidataFilm{Fetcher: w.NewWikidataFilmFetcher()}
	r := c.Run(ctx, s, adapter, db)
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if r.Stage != "complete" || r.Verified != 2 || r.Changed != 2 {
		t.Fatalf("live paired preview: %+v", r)
	}
	db, err = c.OpenPreview(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Read(ctx, s.Owner, s.Dataset)
	if err != nil || len(rows) != 2 {
		t.Fatal("paired rows not present after reopen")
	}
	film, person := rows[0].Fields, rows[1].Fields
	if film["qid"].Value != "Q134906322" || film["label_ja"].Value != "\u56fd\u5b9d" || film["director_qid"].Value != "Q614697" || film["release_date_jp"].Value != "2025-06-06" || person["qid"].Value != "Q614697" || person["label_ja"].Value != "\u674e\u76f8\u65e5" {
		t.Fatal("reference case changed; review current primary source")
	}
	t.Logf("two CC0 entities verified after reopen; film revision=%s, director revision=%s", film["revision"].Value, person["revision"].Value)
}
