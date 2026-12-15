// Command rencrow-person-madb-preview verifies a pinned public identity into
// a newly-created, isolated hobby DB. It does not open production databases.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	p "github.com/Nyukimin/RenCrow_CORE/internal/application/personrelatedcatalog"
	w "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
	_ "modernc.org/sqlite"
)

func main() { os.Exit(run(os.Args[1:])) }
func run(args []string) int {
	if len(args) != 1 || args[0] != "-verify" {
		fmt.Fprintln(os.Stderr, "provide -verify to check the pinned public example")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	req, source, err := p.CollectMatsumotoMangaPreview(ctx, w.NewAnonymousNoRedirectFetcher())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	dir, err := os.MkdirTemp("", "rencrow-person-madb-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot create isolated directory")
		return 1
	}
	path := filepath.Join(dir, "preview-hobby.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return 1
	}
	db.SetMaxOpenConns(1)
	if err = p.EnsureHobbySchema(ctx, db); err != nil {
		db.Close()
		fmt.Fprintln(os.Stderr, "cannot initialize isolated hobby database")
		return 1
	}
	receipt, err := p.ImportVerifiedCollection(ctx, db, req, source, []string{"mediaarts-db.artmuseums.go.jp"})
	closeErr := db.Close()
	if err != nil || closeErr != nil {
		fmt.Fprintln(os.Stderr, "import or verification did not complete", receipt.Status)
		return 1
	}
	db, err = sql.Open("sqlite", path)
	if err != nil {
		return 1
	}
	defer db.Close()
	view, err := p.LookupWithCoverage(ctx, db, req.MovieCatalogPersonID, req.Category, 50)
	if err != nil || len(view.Items) != 1 || view.Items[0].PersonRefID != receipt.PersonRefID || view.Items[0].EvidenceURL != "https://mediaarts-db.artmuseums.go.jp/id/C334557" || view.Items[0].RelationType != "creator" {
		fmt.Fprintln(os.Stderr, "reopen lookup mismatch")
		return 1
	}
	negative, err := p.LookupWithCoverage(ctx, db, "69925", req.Category, 50)
	if err != nil || len(negative.Items) != 0 {
		fmt.Fprintln(os.Stderr, "unrelated person lookup did not stay empty")
		return 1
	}
	out := struct {
		Status, At, Person, Title, Relation, Evidence, ArtifactSHA256, Credit string
		DB                                                                    string
		RelatedItems, VerifiedSummaries                                       int
	}{"isolated_owner_verified", receipt.RetrievedAt, req.PersonName, view.Items[0].DisplayName, view.Items[0].RelationType, view.Items[0].EvidenceURL, receipt.ArtifactSHA256, p.MediaArtsPersonPreviewCredit, path, len(view.Items), view.SummaryCoverage.Ready}
	if json.NewEncoder(os.Stdout).Encode(out) != nil {
		return 1
	}
	return 0
}
