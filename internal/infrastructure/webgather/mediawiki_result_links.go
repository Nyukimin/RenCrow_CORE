package webgather

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

// MediaWikiResultLinks reads links only from the specific search result. It
// does not run a second title search, follow redirects, or persist wiki text.
type MediaWikiResultLinks struct {
	host   string
	client *http.Client
}

func NewMediaWikiResultLinks(site string) *MediaWikiResultLinks {
	if site != "ja" && site != "en" {
		return nil
	}
	return &MediaWikiResultLinks{
		host: site + ".wikipedia.org",
		client: &http.Client{
			Timeout:       10 * time.Second,
			Transport:     &http.Transport{DisableKeepAlives: true},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (s *MediaWikiResultLinks) PublisherLinks(ctx context.Context, articleURL, workTitle, linkPrefix string) ([]string, error) {
	article, err := url.Parse(articleURL)
	if err != nil || article.Scheme != "https" || article.Host != s.host || article.User != nil || article.RawQuery != "" {
		return nil, nil
	}
	page, ok := strings.CutPrefix(article.Path, "/wiki/")
	if !ok || strings.ContainsAny(page, "/:#") {
		return nil, nil
	}
	title := strings.ReplaceAll(page, "_", " ")
	name, _, _ := strings.Cut(title, " (")
	if !strings.EqualFold(name, workTitle) {
		return nil, nil
	}
	params := url.Values{
		"action": {"query"}, "titles": {title}, "prop": {"extlinks"},
		"elprotocol": {"https"}, "elquery": {linkPrefix}, "ellimit": {"20"},
		"format": {"json"}, "formatversion": {"2"},
	}
	endpoint := url.URL{Scheme: "https", Host: s.host, Path: "/w/api.php", RawQuery: params.Encode()}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("MediaWiki result link request could not be created")
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "RenCrow-Research/1.0 (https://github.com/Nyukimin/RenCrow_Tools)")
	response, err := s.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("MediaWiki result link request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("MediaWiki result links HTTP %d", response.StatusCode)
	}
	var result struct {
		Query struct {
			Pages []struct {
				ID    int    `json:"pageid"`
				Title string `json:"title"`
				Links []struct {
					URL string `json:"url"`
				} `json:"extlinks"`
			} `json:"pages"`
		} `json:"query"`
	}
	if err := decodeBoundedDiscoveryJSON(response.Body, &result); err != nil || len(result.Query.Pages) != 1 {
		return nil, fmt.Errorf("MediaWiki result link response is invalid")
	}
	match := result.Query.Pages[0]
	if match.ID <= 0 || match.Title != title {
		return nil, nil
	}
	var links []string
	for _, link := range match.Links[:min(20, len(match.Links))] {
		if strings.HasPrefix(link.URL, "https://"+linkPrefix) && modulewebgather.IsPublisherWorkURL(link.URL) {
			links = append(links, link.URL)
		}
	}
	return links, nil
}
