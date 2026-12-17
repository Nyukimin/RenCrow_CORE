package webgather

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

func TestYaCyProviderSearch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/yacysearch.json" || r.URL.Query().Get("query") != "RenCrow" {
			t.Fatalf("unexpected request: %s", r.URL.String())
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"channels":[{"items":[{"title":"RenCrow","link":"https://example.com/rencrow","description":"local index result"}]}]}`))
	}))
	defer server.Close()

	resp, err := NewYaCyProvider(server.URL).Search(context.Background(), modulewebgather.SearchRequest{
		Query:    "RenCrow",
		Provider: "yacy",
		Limit:    5,
	})
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(resp.Results) != 1 || resp.Results[0].SourceEngine != "yacy" || resp.Results[0].URL != "https://example.com/rencrow" {
		t.Fatalf("unexpected yacy results: %+v", resp.Results)
	}
}

func TestYaCyResponseDistinguishesEmptyAndFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   modulewebgather.ErrorCode
	}{
		{"empty", 200, `{"channels":[{"items":[]}]}`, ""},
		{"missing_channels", 200, `{"status":"missing"}`, modulewebgather.ErrExtractFailed},
		{"empty_channels", 200, `{"channels":[]}`, modulewebgather.ErrExtractFailed},
		{"null_items", 200, `{"channels":[{"items":null}]}`, modulewebgather.ErrExtractFailed},
		{"not_json", 200, `<html>not a search response</html>`, modulewebgather.ErrExtractFailed},
		{"trailing", 200, `{"channels":[{"items":[]}]} {}`, modulewebgather.ErrExtractFailed},
		{"invalid_only", 200, `{"channels":[{"items":[{"link":"javascript:invalid"}]}]}`, modulewebgather.ErrExtractFailed},
		{"bad_late_channel", 200, `{"channels":[{"items":[{"link":"https://example.org/valid"}]},{}]}`, modulewebgather.ErrExtractFailed},
		{"rate_limit", 429, `too many requests`, modulewebgather.ErrRateLimited},
		{"denied", 403, `access denied`, modulewebgather.ErrBlockedByPolicy},
		{"needs_login", 401, `needs login`, modulewebgather.ErrBlockedByPolicy},
		{"large", 200, strings.Repeat(" ", 2<<20+1), modulewebgather.ErrBodyTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			resp, err := NewYaCyProvider(server.URL).Search(t.Context(), modulewebgather.SearchRequest{Query: "protected empty distinction", Provider: "yacy", Limit: 1})
			if tc.want == "" {
				if err != nil || resp.Results == nil || len(resp.Results) != 0 {
					t.Fatalf("normal empty received %+v, %v", resp, err)
				}
				return
			}
			var typed *modulewebgather.Error
			if !errors.As(err, &typed) || typed.Code != tc.want {
				t.Fatalf("want %q, got %+v, %v", tc.want, resp, err)
			}
		})
	}
}
func TestYaCyRankedDistinctLimitAcrossChannels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"channels":[{"items":[{"link":"https://example.org/article#a"},{"link":"https://example.org/article#b"},{"link":"https://example.com/second"},{"link":"javascript:invalid"}]},{"items":[{"link":"https://example.net/third"}]}]}`)
	}))
	defer server.Close()
	resp, err := NewYaCyProvider(server.URL).Search(t.Context(), modulewebgather.SearchRequest{Query: "limited distinct", Provider: "yacy", Limit: 2})
	if err != nil || len(resp.Results) != 2 || resp.Results[0].URL != "https://example.org/article#a" || resp.Results[1].URL != "https://example.com/second" {
		t.Fatalf("expected first two distinct usable candidates: %+v, %v", resp, err)
	}
}
