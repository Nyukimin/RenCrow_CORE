// Command rencrow-jm2025-preview searches a local pinned metadata ZIP.
// No network, credentials, schedule or fallback.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	c "github.com/Nyukimin/RenCrow_CORE/internal/application/datacollection"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	fs := flag.NewFlagSet("rencrow-jm2025-preview", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var q c.JMQuery
	archive := fs.String("archive", "", "path to verified jm2025.zip")
	show := fs.Bool("show", false, "show selected public metadata")
	fs.StringVar(&q.ID, "id", "", "NDL bibliography ID")
	fs.StringVar(&q.Title, "title", "", "literal title/author filter")
	fs.StringVar(&q.ISBN, "isbn", "", "ISBN-10 or ISBN-13")
	fs.StringVar(&q.Edition, "edition", "", "edition filter")
	fs.StringVar(&q.Medium, "medium", "", "BK or CF")
	dir := fs.String("preview-dir", "", "existing isolated directory")
	if fs.Parse(args) != nil || fs.NArg() != 0 || !q.Valid() || *archive == "" || !filepath.IsAbs(*dir) {
		fmt.Fprintln(os.Stderr, "provide -archive jm2025.zip, one of -id/-isbn/-title, and -preview-dir ABSOLUTE-DIRECTORY")
		return 2
	}
	info, err := os.Lstat(*dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		fmt.Fprintln(os.Stderr, "invalid preview directory")
		return 2
	}
	db, err := c.OpenPreview(filepath.Join(*dir, "preview.sqlite"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot open preview database")
		return 2
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	r, h := c.RunJMPreview(ctx, *archive, q, db)
	out := struct {
		c.Report
		Hits []c.JMHit `json:",omitempty"`
	}{Report: r}
	if *show {
		out.Hits = h
	}
	if json.NewEncoder(os.Stdout).Encode(out) != nil {
		return 1
	}
	if r.Stage == "candidates" {
		return 3
	}
	if r.Stage != "complete" {
		return 1
	}
	return 0
}
