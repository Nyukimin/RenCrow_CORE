package webgather

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

type discoveryRoundTripFunc func(*http.Request) (*http.Response, error)

func (f discoveryRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestGoogleCustomSearchSendsOneBoundedOfficialRequest(t *testing.T) {
	provider := NewGoogleCustomSearchProvider("fixture-secret", "fixture-engine")
	query := "架空著者 架空文庫 文庫 ISBN 出版社"
	calls := 0
	provider.client.Transport = discoveryRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		calls++
		params := request.URL.Query()
		if request.Method != http.MethodGet || request.URL.Host != "customsearch.googleapis.com" ||
			request.URL.Path != "/customsearch/v1" || params.Get("cx") != "fixture-engine" ||
			params.Get("num") != "10" || params.Get("hl") != "ja" || params.Get("q") != query ||
			params.Has("key") || request.Header.Get("X-Goog-Api-Key") != "fixture-secret" {
			t.Fatalf("wrong request shape")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{
			"kind": "customsearch#search",
			"queries": {"nextPage":[{"startIndex":11}]},
			"items": [
				{"link":"https://ja.wikipedia.org/wiki/Example", "title":"Example"},
				{"link":"https://ja.wikipedia.org/wiki/Example", "title":"Duplicate"},
				{"link":"https://name:password@example.com/private", "title":"Credentials"},
				{"link":"https://publisher.example/book", "title":"Book"}
			]
		}`))}, nil
	})
	got, err := provider.Search(t.Context(), wg.SearchRequest{Query: query, Limit: 20, Language: "ja"})
	if err != nil || calls != 1 || got.Provider != wg.GoogleCustomSearchProvider || len(got.Results) != 2 ||
		got.Results[0].Rank != 1 || got.Results[1].Rank != 4 || got.Results[1].SourceEngine != got.Provider {
		t.Fatalf("search = %+v, calls = %d, error = %v", got, calls, err)
	}
}

func TestGoogleCustomSearchHidesProviderErrorsAndRejectsInvalidResponses(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		wantCode   wg.ErrorCode
	}{
		{"transport", "", 0, wg.ErrFetchFailed},
		{"rate limit", "fixture-secret", 429, wg.ErrRateLimited},
		{"quota denied", "fixture-secret", 403, wg.ErrHTTPStatus},
		{"redirect", "fixture-secret", 302, wg.ErrHTTPStatus},
		{"malformed 200", "fixture-secret", 200, wg.ErrFetchFailed},
		{"unexpected 200", `{}`, 200, wg.ErrFetchFailed},
		{"oversize", strings.Repeat(" ", googleCustomSearchMaxBody+1), 200, wg.ErrFetchFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := NewGoogleCustomSearchProvider("fixture-secret", "fixture-engine")
			calls := 0
			provider.client.Transport = discoveryRoundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				if tc.status == 0 {
					return nil, errors.New("fixture-secret")
				}
				return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": {"https://example.com/redirect"}},
					Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			result, err := provider.Search(t.Context(), wg.SearchRequest{Query: "fixture query"})
			var coded *wg.Error
			if !errors.As(err, &coded) || coded.Code != tc.wantCode || strings.Contains(err.Error(), "fixture-secret") ||
				strings.Contains(err.Error(), "fixture query") || calls != 1 || len(result.Results) != 0 {
				t.Fatalf("search = %+v, calls = %d, error = %v", result, calls, err)
			}
		})
	}
}

func TestMediaWikiPublisherLinksStayOnExactGoogleResult(t *testing.T) {
	links := NewMediaWikiResultLinks("ja")
	calls := 0
	links.client.Transport = discoveryRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		calls++
		p := request.URL.Query()
		if request.URL.Host != "ja.wikipedia.org" || request.URL.Path != "/w/api.php" ||
			p.Get("titles") != "架空文庫 (小説)" || p.Get("prop") != "extlinks" || p.Has("generator") || p.Has("redirects") ||
			p.Get("elquery") != wg.ShinchoshaBookLinkPrefix {
			t.Fatal("lookup escaped the exact Wikipedia search result")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{
			"query":{"pages":[{"pageid":123,"title":"架空文庫 (小説)","extlinks":[
				{"url":"https://www.shinchosha.co.jp/prizes/123456/"},
				{"url":"https://www.shinchosha.co.jp/book/123456/"},
				{"url":"https://example.com/book/123456/"}
			]}]}
		}`))}, nil
	})
	for _, url := range []string{"https://example.com/wiki/架空文庫", "https://ja.wikipedia.org/wiki/別作品", "https://ja.wikipedia.org/wiki/架空文庫?oldid=123"} {
		found, err := links.PublisherLinks(context.Background(), url, "架空文庫", wg.ShinchoshaBookLinkPrefix)
		if err != nil || len(found) > 0 || calls != 0 {
			t.Fatalf("unrelated candidate reached MediaWiki: found=%v err=%v calls=%d", found, err, calls)
		}
	}
	found, err := links.PublisherLinks(t.Context(), "https://ja.wikipedia.org/wiki/架空文庫_(小説)", "架空文庫", wg.ShinchoshaBookLinkPrefix)
	if err != nil || calls != 1 || len(found) != 1 || found[0] != "https://www.shinchosha.co.jp/book/123456/" {
		t.Fatalf("links=%v err=%v calls=%d", found, err, calls)
	}
}
