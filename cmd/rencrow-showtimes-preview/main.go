// Command rencrow-showtimes-preview reads one public schedule on demand.
// It does not read a production configuration, save HTML, or book tickets.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	app "github.com/Nyukimin/RenCrow_CORE/internal/application/webgather"
	infra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }
func run(args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("rencrow-showtimes-preview", flag.ContinueOnError)
	fs.SetOutput(errOut)
	day := fs.String("date", "", "schedule date YYYY-MM-DD (JST)")
	title := fs.String("title", "", "exact listed title")
	id := fs.String("work-id", "", "optional Eurospace work ID; preserves leading zeros")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if *day == "" || *title == "" || fs.NArg() != 0 {
		_, _ = fmt.Fprintln(errOut, "provide -date YYYY-MM-DD -title TITLE [-work-id ID]")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reader := app.EurospaceShowtimes{Fetcher: infra.NewAnonymousNoRedirectFetcher()}
	result, err := reader.Read(ctx, app.ShowtimeQuery{TheatreID: "eurospace", Date: *day, Title: *title, WorkID: *id})
	if err != nil {
		_, _ = fmt.Fprintln(errOut, err)
		return 1
	}
	if err := json.NewEncoder(out).Encode(result); err != nil {
		return 1
	}
	if result.Status != "verified" {
		return 1
	}
	return 0
}
