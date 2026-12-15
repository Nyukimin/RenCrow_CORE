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

// Requires explicit opt-in. One public JSON request; no auth, redirects,
// broadcaster pages, images or scraping. All ten rows retain CC BY-SA.
func TestTVmazeBrushUpLive(t *testing.T) {
	if os.Getenv("RENCROW_TVMAZE_BRUSH_UP_LIVE") != "1" {
		t.Skip("requires one public TVmaze JSON request")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p := filepath.Join(t.TempDir(), "preview.sqlite")
	db, e := c.OpenPreview(p)
	if e != nil {
		t.Fatal(e)
	}
	s := c.TVmazeBrushUpSpec()
	r := c.Run(ctx, s, c.TVmazeBrushUp{Fetcher: w.NewAnonymousNoRedirectFetcher()}, db)
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	if r.Stage != "complete" || r.Verified != 10 || r.Changed != 10 {
		t.Fatalf("episode preview: %+v", r)
	}
	db, e = c.OpenPreview(p)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	rows, e := db.Read(ctx, s.Owner, s.Dataset)
	if e != nil || len(rows) != 10 {
		t.Fatal("ten records not available after reopen")
	}
	if rows[0].Fields["original_airdate"].Value != "2023-01-08" || rows[5].Fields["original_airdate"].Value != "2023-02-12" || rows[9].Fields["original_airdate"].Value != "2023-03-12" {
		t.Fatal("independent broadcaster dates disagree")
	}
	for _, v := range rows {
		if v.Fields["attribution"].Value != "TVmaze" || v.Fields["license_url"].Value != "https://creativecommons.org/licenses/by-sa/4.0/" {
			t.Fatal("unlicensed record")
		}
	}
	t.Log("all 10 original aired episodes + credits independently read back")
}
