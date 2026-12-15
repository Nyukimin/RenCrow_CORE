package webgather

import (
	"fmt"
	"net/http"
	"regexp"
)

// Restrict both the public contact header and the request to EntityData.
// Reuse the same public-address pinning and anonymous/no-redirect policy as
// other previews. The default HTTP fetcher's identity remains unchanged.
var wikidataFilmURL = regexp.MustCompile(`^https://www\.wikidata\.org/wiki/Special:EntityData/Q[1-9][0-9]{0,14}\.json$`)

type wikidataFilmTransport struct{ next http.RoundTripper }

func (t wikidataFilmTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || !wikidataFilmURL.MatchString(req.URL.String()) {
		return nil, fmt.Errorf("outside approved Wikidata endpoint")
	}
	clone := req.Clone(req.Context())
	clone.Header.Set("User-Agent", "RenCrowFilmPreviewBot/0.1 (https://github.com/Nyukimin)")
	clone.Header.Set("Accept", "application/json")
	return t.next.RoundTrip(clone)
}

// NewWikidataFilmFetcher is for the opt-in film/director and television metadata previews only.
func NewWikidataFilmFetcher() *HTTPFetcher {
	tr := publicHTTPTransport()
	tr.DisableKeepAlives = true
	return &HTTPFetcher{anonymousOnly: true, client: &http.Client{Transport: wikidataFilmTransport{next: tr}}}
}
