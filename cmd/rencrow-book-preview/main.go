// Command rencrow-book-preview reads one public ISBN into isolated preview
// storage. It has no provider switch, credentials, schedule or fallback.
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
	w "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	fs := flag.NewFlagSet("rencrow-book-preview", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	isbn := fs.String("isbn", "", "public ISBN")
	dir := fs.String("preview-dir", "", "existing isolated directory")
	if fs.Parse(args) != nil || fs.NArg() != 0 || c.ValidateSpec(c.NDLBookSpec(*isbn)) != nil || !filepath.IsAbs(*dir) {
		fmt.Fprintln(os.Stderr, "provide one valid -isbn and -preview-dir ABSOLUTE-DIRECTORY")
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
	r := c.RunNDLBookPreview(ctx, *isbn, w.NewAnonymousNoRedirectFetcher(), db)
	fmt.Fprintln(os.Stderr, c.NDLBookCredit)
	if json.NewEncoder(os.Stdout).Encode(r) != nil || r.Stage != "complete" {
		return 1
	}
	return 0
}
