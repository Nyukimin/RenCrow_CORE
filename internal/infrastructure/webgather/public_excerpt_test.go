package webgather

import (
	"context"
	"net/http"
	"testing"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

type robotsHTTPFixture func(string) wg.FetchArtifact

func (f robotsHTTPFixture) Fetch(_ context.Context, url string, _ wg.FetchPolicy) (wg.FetchArtifact, error) {
	return f(url), nil
}

func TestPublicExcerptRechecksCanonicalRedirectAgainstRobots(t *testing.T) {
	const origin = "https://publisher.example"
	for _, tc := range []struct {
		name         string
		robotsRules  string
		robotsStatus int
		next         string
		wantCalls    int
	}{
		{"normal", "User-agent: *\nDisallow: /private", 200, "/canonical", 3},
		{"forbidden_path", "User-agent: *\nDisallow: /canonical", 200, "/canonical", 2},
		{"forbidden_robots", "", 403, "/canonical", 1},
		{"cross_host", "", 404, "https://other.example/canonical", 2},
		{"downgrade", "", 404, "http://publisher.example/canonical", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			fetcher := publicExcerptFetcher{http: robotsHTTPFixture(func(url string) wg.FetchArtifact {
				calls++
				switch url {
				case origin + "/robots.txt":
					return wg.FetchArtifact{Body: []byte(tc.robotsRules), ContentType: "text/plain", StatusCode: tc.robotsStatus}
				case origin + "/requested":
					return wg.FetchArtifact{StatusCode: http.StatusMovedPermanently, RedirectLocation: tc.next}
				case origin + "/canonical":
					return wg.FetchArtifact{StatusCode: http.StatusOK, FinalURL: url, ContentType: "text/html"}
				default:
					t.Fatalf("unapproved fetch: %s", url)
					return wg.FetchArtifact{}
				}
			})}
			// A real FetchProvider reports 3xx as an HTTP status error.
			fetcher.http = fixtureHTTPStatus{fetcher.http}
			got, err := fetcher.Fetch(context.Background(), origin+"/requested", wg.FetchPolicy{})
			if calls != tc.wantCalls || (err == nil) != (tc.name == "normal") {
				t.Fatalf("calls=%d artifact=%+v error=%v", calls, got, err)
			}
			if tc.name == "normal" && (got.OriginalURL != origin+"/requested" || got.FinalURL != origin+"/canonical" || len(got.Redirects) != 1) {
				t.Fatalf("redirect provenance lost: %+v", got)
			}
		})
	}
}

type fixtureHTTPStatus struct{ wg.FetchProvider }

func (f fixtureHTTPStatus) Fetch(ctx context.Context, url string, policy wg.FetchPolicy) (wg.FetchArtifact, error) {
	response, err := f.FetchProvider.Fetch(ctx, url, policy)
	if err == nil && response.StatusCode >= 300 {
		err = wg.NewError(wg.ErrHTTPStatus, "fixture response")
	}
	return response, err
}
