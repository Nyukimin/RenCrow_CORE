package datacollection

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"regexp"
	"strings"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	"golang.org/x/net/html"
)

const arxivDatasetPrefix = "paper.arxiv.v1/"
const arxivHost = "arxiv.org"
const arxivMaxBytes = 512 * 1024

// The initial route accepts modern IDs with a fixed version. An unversioned
// alias is not a stable record of which paper has been collected.
var arxivVersionID = regexp.MustCompile(`^([0-9]{4}\.[0-9]{4,5})v[1-9][0-9]{0,3}$`)

type Arxiv struct{ Fetcher wg.FetchProvider }

func ArxivSpec(target string) Spec {
	return Spec{Owner: "preview", Dataset: arxivDatasetPrefix + target,
		Targets: []string{target}, Required: []string{"official_id", "title", "authors", "submitted_on", "version_on"}, Hosts: []string{arxivHost}}
}

func (a Arxiv) Fetch(ctx context.Context, s Spec) ([]Record, error) {
	if a.Fetcher == nil || len(s.Targets) != 1 {
		return nil, fmt.Errorf("one versioned arXiv target required")
	}
	id := s.Targets[0]
	match := arxivVersionID.FindStringSubmatch(id)
	if len(match) != 2 {
		return nil, fmt.Errorf("versioned modern arXiv ID required")
	}
	endpoint := "https://" + arxivHost + "/abs/" + id
	artifact, err := a.Fetcher.Fetch(ctx, endpoint, wg.FetchPolicy{RequestTimeout: 10 * time.Second, MaxBodyBytes: arxivMaxBytes})
	if err != nil {
		return nil, fmt.Errorf("official arXiv version fetch: %w", err)
	}
	media, _, typeErr := mime.ParseMediaType(artifact.ContentType)
	if typeErr != nil || media != "text/html" || len(artifact.Body) > arxivMaxBytes || artifact.StatusCode != 200 ||
		artifact.FinalURL != endpoint || len(artifact.Redirects) != 0 || artifact.FetchedAt.IsZero() {
		return nil, fmt.Errorf("official arXiv version page unavailable")
	}
	meta := arxivHeadMetadata(artifact.Body)
	one := func(k string) string {
		vs := meta[k]
		if len(vs) == 1 {
			return vs[0]
		}
		return ""
	}
	title, submitted, version := one("citation_title"), one("citation_date"), one("citation_online_date")
	authors := meta["citation_author"]
	if one("og:url") != endpoint || one("citation_arxiv_id") != match[1] || title == "" || len(authors) == 0 || len(authors) > 500 {
		return nil, fmt.Errorf("version identity or required arXiv citation fields not verified")
	}
	for _, author := range authors {
		if author == "" {
			return nil, fmt.Errorf("empty arXiv citation author")
		}
	}
	submittedTime, submittedErr := time.Parse("2006/01/02", submitted)
	versionTime, versionErr := time.Parse("2006/01/02", version)
	if submittedErr != nil || versionErr != nil || versionTime.Before(submittedTime) {
		return nil, fmt.Errorf("arXiv version or submission date invalid")
	}
	names, _ := json.Marshal(authors)
	fact := func(s, loc string) Fact { return Fact{Value: s, URL: endpoint, Locator: loc, Method: "direct"} }
	return []Record{{ID: id, At: artifact.FetchedAt.UTC(), Fields: map[string]Fact{
		"official_id":  fact(id, `head meta[property="og:url"]`),
		"title":        fact(title, `head meta[name="citation_title"]`),
		"authors":      fact(string(names), `head meta[name="citation_author"]`),
		"submitted_on": fact(submittedTime.Format(time.DateOnly), `head meta[name="citation_date"]`),
		"version_on":   fact(versionTime.Format(time.DateOnly), `head meta[name="citation_online_date"]`),
	}}}, nil
}

// Citation metadata in the head is purposefully separate from the article's
// body and the search engine's snippets. No abstract/PDF is copied.
func arxivHeadMetadata(body []byte) map[string][]string {
	meta := map[string][]string{}
	z := html.NewTokenizer(bytes.NewReader(body))
	inHead := false
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return nil
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken && tt != html.EndTagToken {
			continue
		}
		tok := z.Token()
		switch {
		case tt == html.StartTagToken && tok.Data == "head":
			inHead = true
		case tt == html.EndTagToken && tok.Data == "head":
			return meta
		case tt != html.EndTagToken && tok.Data == "body":
			return nil
		case inHead && tt != html.EndTagToken && tok.Data == "meta":
			var key, content string
			for _, attr := range tok.Attr {
				if attr.Key == "content" {
					content = strings.TrimSpace(attr.Val)
				}
				if attr.Key == "name" && strings.HasPrefix(attr.Val, "citation_") || attr.Key == "property" && attr.Val == "og:url" {
					key = attr.Val
				}
			}
			switch key {
			case "og:url", "citation_arxiv_id", "citation_title", "citation_author", "citation_date", "citation_online_date":
				meta[key] = append(meta[key], content)
			}
		}
	}
}

// Even when an adapter places data under the correct storage key, the
// observed version identity and dates are part of the ingestion contract.
func validateVersionedArxivRecord(s Spec, r Record) error {
	target := strings.TrimPrefix(s.Dataset, arxivDatasetPrefix)
	if !arxivVersionID.MatchString(target) || r.ID != target || r.Fields["official_id"].Value != target {
		return fmt.Errorf("source asserted a different arXiv version")
	}
	submitted, e1 := time.Parse(time.DateOnly, r.Fields["submitted_on"].Value)
	version, e2 := time.Parse(time.DateOnly, r.Fields["version_on"].Value)
	if e1 != nil || e2 != nil || version.Before(submitted) {
		return fmt.Errorf("source dates do not describe the requested arXiv version")
	}
	return nil
}
