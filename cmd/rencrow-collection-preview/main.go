// Command rencrow-collection-preview is opt-in and never reads production configuration.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	c "github.com/Nyukimin/RenCrow_CORE/internal/application/datacollection"
	w "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
	modules "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	"os"
	"path/filepath"
	"time"
)

func main() { os.Exit(run()) }
func run() int {
	target := flag.String("github", "", "public owner/repository")
	month := flag.String("cpi-month", "", "US CPI-U observation YYYY-MM")
	arxiv := flag.String("arxiv", "", "modern arXiv ID with an explicit version, e.g. 1706.03762v7")
	film := flag.String("film-qid", "", "Wikidata film QID; requires -director-qid")
	director := flag.String("director-qid", "", "expected Wikidata director QID; requires -film-qid")
	drama := flag.String("drama-qid", "", "Wikidata television drama QID")
	tvmaze := flag.Bool("tvmaze-brush-up", false, "read the ten CC BY-SA TVmaze broadcast-date records")
	jpMonth := flag.String("jp-cpi-month", "", "Japan national all-items CPI (2025 base) for YYYY-MM")
	dir := flag.String("preview-dir", "", "existing isolated directory; uses preview.sqlite only")
	planPath := flag.String("source-plan", "", "optional absolute JSON route policy; reload per invocation")
	flag.Parse()
	choices := 0
	for _, v := range []string{*target, *month, *arxiv, *film, *drama, *jpMonth} {
		if v != "" {
			choices++
		}
	}
	if *tvmaze {
		choices++
	}
	if choices != 1 || (*film == "") != (*director == "") || !validDir(*dir) || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "provide -github owner/repository or -cpi-month YYYY-MM or -arxiv VERSIONED-ID or -film-qid ID -director-qid ID or -drama-qid ID or -tvmaze-brush-up or -jp-cpi-month YYYY-MM, and -preview-dir ABSOLUTE-DIRECTORY")
		return 2
	}
	bind := func(f modules.FetchProvider) modules.FetchProvider {
		if *planPath != "" {
			return c.RoutedHTTP(f)
		}
		return f
	}
	sourceID := "github"
	s := c.GitHubSpec(*target)
	var adapter c.Adapter = c.GitHub{Fetcher: bind(w.NewAnonymousNoRedirectFetcher())}
	if *month != "" {
		sourceID = "bls"
		s = c.CPISpec(*month)
		adapter = c.BLS{Fetcher: bind(w.NewAnonymousNoRedirectFetcher())}
	}
	if *arxiv != "" {
		sourceID = "arxiv-html"
		s = c.ArxivSpec(*arxiv)
		adapter = c.Arxiv{Fetcher: bind(w.NewAnonymousNoRedirectFetcher())}
	}
	if *film != "" {
		sourceID = "wikidata-film"
		s = c.WikidataFilmSpec(*film, *director)
		adapter = c.WikidataFilm{Fetcher: bind(w.NewWikidataFilmFetcher())}
	}
	if *drama != "" {
		sourceID = "wikidata-drama"
		s = c.WikidataDramaSpec(*drama)
		adapter = c.WikidataDrama{Fetcher: bind(w.NewWikidataFilmFetcher())}
	}
	if *tvmaze {
		sourceID = "tvmaze"
		s = c.TVmazeBrushUpSpec()
		adapter = c.TVmazeBrushUp{Fetcher: bind(w.NewAnonymousNoRedirectFetcher())}
	}
	if *jpMonth != "" {
		sourceID = "estat-cpi"
		s = c.JapanCPISpec(*jpMonth)
		adapter = c.JapanCPI{Fetcher: bind(w.NewAnonymousNoRedirectFetcher())}
	}
	if c.ValidateSpec(s) != nil {
		fmt.Fprintln(os.Stderr, "invalid target")
		return 2
	}
	var plan []c.SourceRoute
	if *planPath != "" {
		var err error
		plan, err = readSourcePlan(*planPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, "invalid source plan:", err)
			return 2
		}
	}
	db, err := c.OpenPreview(filepath.Join(*dir, "preview.sqlite"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "cannot open isolated preview database")
		return 2
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	if plan != nil {
		r := c.RunRouted(ctx, s, plan, []c.BoundSource{{ID: sourceID, Group: sourceID, Hosts: s.Hosts, Adapter: adapter}}, db, time.Now().UTC())
		if json.NewEncoder(os.Stdout).Encode(r) != nil || r.Stage != "complete" {
			return 1
		}
		return 0
	}
	r := c.Run(ctx, s, adapter, db)
	if err = json.NewEncoder(os.Stdout).Encode(r); err != nil || r.Stage != "complete" {
		return 1
	}
	return 0
}
func validDir(p string) bool {
	f, e := os.Lstat(p)
	return filepath.IsAbs(p) && e == nil && f.IsDir() && f.Mode()&os.ModeSymlink == 0
}

func readSourcePlan(path string) ([]c.SourceRoute, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("absolute source plan path required")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("regular source plan file required")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("unable to read source plan")
	}
	defer f.Close()
	return c.LoadSourcePlan(f)
}
