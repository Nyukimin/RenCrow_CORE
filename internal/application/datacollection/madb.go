package datacollection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"regexp"
	"strings"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

const (
	madbHost  = "mediaarts-db.artmuseums.go.jp"
	madbRoot  = "https://" + madbHost + "/"
	madbClass = madbRoot + "data/class#"
	// MADBCredit supplies both source and transformation notices.
	MADBCredit = "出典：文化庁「MADB Lab」（https://mediag.bunka.go.jp/madb_lab/）をRenCrowが抜粋・加工"
)

var (
	madbSeries = regexp.MustCompile(`^C[1-9][0-9]{0,10}$`)
	madbItem   = regexp.MustCompile(`^M[1-9][0-9]{0,10}$`)
	madbNumber = regexp.MustCompile(`^[1-9][0-9]{0,6}$`)
)

// MADBTarget identifies one catalogued item, not its plot or content.
type MADBTarget struct{ Category, Series, Item, Number string }
type madbKind struct{ itemType, seriesType, counter string }

func (x MADBTarget) kind() madbKind {
	switch x.Category {
	case "anime":
		return madbKind{"AnimationTVProgram", "AnimationTVRegularSeries", "episodeNumber"}
	case "manga":
		return madbKind{"MangaBook", "MangaBookSeries", "volumeNumber"}
	default:
		return madbKind{}
	}
}

func (x MADBTarget) Spec() Spec {
	if x.kind().counter == "" || !madbSeries.MatchString(x.Series) || !madbItem.MatchString(x.Item) || !madbNumber.MatchString(x.Number) {
		return Spec{}
	}
	return Spec{Owner: "preview", Dataset: x.Category + ".madb.v1/" + x.Series + "/" + x.Item, Targets: []string{x.Item},
		Hosts:    []string{madbHost, "mediag.bunka.go.jp"},
		Required: []string{"series", "item", "title", "date", "number", "itemType", "seriesType", "attribution"}}
}

// Query only the pinned item. Reconcile its actual parent and number against
// the caller's expectation locally, independently of the title.
func (x MADBTarget) endpoint() string {
	k := x.kind()
	q := fmt.Sprintf(`PREFIX id: <%sid/>
PREFIX s: <https://schema.org/>
PREFIX c: <%s>
SELECT ?series ?item ?title ?number ?date ?itemType ?seriesType WHERE {
 VALUES ?item { id:%s }
 VALUES ?itemType { c:%s }
 VALUES ?seriesType { c:%s }
 ?item a ?itemType; s:isPartOf ?series; s:%s ?number; s:datePublished ?date.
 ?series a ?seriesType; s:name ?title.
 FILTER(LANG(?title) IN ("","ja"))
} LIMIT 2`, madbRoot, madbClass, x.Item, k.itemType, k.seriesType, k.counter)
	return madbRoot + "sparql?" + url.Values{"query": {q}, "format": {"json"}}.Encode()
}

type madbPreview struct {
	target  MADBTarget
	fetcher wg.FetchProvider
	reason  string
}

func RunMADBPreview(ctx context.Context, target MADBTarget, f wg.FetchProvider, db *Preview) Report {
	if db == nil || f == nil {
		return wrap("validation", "preview and fetcher required")
	}
	a := &madbPreview{target: target, fetcher: f}
	r := Run(ctx, target.Spec(), a, db)
	if r.Stage == "fetch" && a.reason != "" {
		r.Reason = a.reason
	}
	return r
}

func (a *madbPreview) Fetch(ctx context.Context, s Spec) ([]Record, error) {
	fail := func(code string) ([]Record, error) { a.reason = code; return nil, errors.New(code) }
	if s.Dataset == "" || a.target.Spec().Dataset != s.Dataset {
		return fail("invalid_target")
	}
	endpoint := a.target.endpoint()
	const limit = 64 * 1024
	result, e := a.fetcher.Fetch(ctx, endpoint, wg.FetchPolicy{RequestTimeout: 8 * time.Second, MaxBodyBytes: limit})
	var ge *wg.Error
	switch {
	case result.StatusCode == 429:
		return fail("rate_limited")
	case result.StatusCode == 401 || result.StatusCode == 403:
		return fail("access_denied")
	case errors.Is(e, context.DeadlineExceeded) || errors.As(e, &ge) && ge.Code == wg.ErrFetchTimeout:
		return fail("timeout")
	case e != nil:
		return fail("unavailable")
	}
	mt, _, err := mime.ParseMediaType(result.ContentType)
	if err != nil || (mt != "application/sparql-results+json" && mt != "application/json") || result.StatusCode != 200 || result.FinalURL != endpoint || len(result.Redirects) != 0 || result.FetchedAt.IsZero() || len(result.Body) > limit {
		return fail("invalid_response")
	}
	fields, reason := a.target.parse(result.Body, endpoint)
	if reason != "" {
		return fail(reason)
	}
	return []Record{{ID: a.target.Item, At: result.FetchedAt.UTC(), Fields: fields}}, nil
}

type madbTerm struct {
	Type  string `json:"type"`
	Value string `json:"value"`
	Lang  string `json:"xml:lang"`
}

func (x MADBTarget) parse(data []byte, endpoint string) (map[string]Fact, string) {
	var result struct {
		Results struct {
			Bindings []map[string]madbTerm `json:"bindings"`
		} `json:"results"`
	}
	if json.Unmarshal(data, &result) != nil || result.Results.Bindings == nil {
		return nil, "invalid_response"
	}
	switch len(result.Results.Bindings) {
	case 0:
		return nil, "not_found"
	case 1:
	default:
		return nil, "ambiguous"
	}
	row := result.Results.Bindings[0]
	k := x.kind()
	for name, expected := range map[string]string{
		"series": madbRoot + "id/" + x.Series, "item": madbRoot + "id/" + x.Item,
		"seriesType": madbClass + k.seriesType, "itemType": madbClass + k.itemType,
	} {
		if row[name].Type != "uri" || row[name].Value != expected {
			return nil, "identity_mismatch"
		}
	}
	if row["number"].Type != "literal" || row["number"].Value != x.Number {
		return nil, "identity_mismatch"
	}
	title, date := row["title"], row["date"]
	if title.Type != "literal" || strings.TrimSpace(title.Value) == "" || title.Lang != "" && title.Lang != "ja" || date.Type != "literal" {
		return nil, "invalid_response"
	}
	if _, e := time.Parse(time.DateOnly, date.Value); e != nil {
		return nil, "invalid_response"
	}
	fields := map[string]Fact{}
	for _, key := range []string{"series", "item", "itemType", "seriesType", "title", "date", "number"} {
		fields[key] = Fact{Value: row[key].Value, Method: "official_api", URL: endpoint, Locator: "/results/bindings/0/" + key + "/value"}
	}
	fields["attribution"] = Fact{Value: MADBCredit, URL: "https://mediag.bunka.go.jp/madb_lab/user_terms/", Locator: "利用規約 1・6", Method: "owner_record"}
	return fields, ""
}
