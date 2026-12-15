package webgather

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

func TestSearXNGUpstreamFailureIsNotEmpty(t *testing.T) {
	for _, v := range []struct {
		name, body string
		expected   wg.ErrorCode
		count      int
		partial    bool
	}{
		{"normal_zero", `{"results":[]}`, "", 0, false},
		{"missing_list", `{"error":"fixture secret query"}`, wg.ErrFetchFailed, 0, false},
		{"wrong_payload", `{"something_else":[]}`, wg.ErrExtractFailed, 0, false},
		{"limited", `{"results":[],"unresponsive_engines":[["github","Too many requests"]]}`, wg.ErrRateLimited, 0, false},
		{"timeout", `{"results":[],"unresponsive_engines":[["github","Timeout"]]}`, wg.ErrFetchTimeout, 0, false},
		{"blocked", `{"results":[],"unresponsive_engines":[["github","CAPTCHA"]]}`, wg.ErrBlockedByPolicy, 0, false},
		{"partial", `{"results":[{"url":"https://go.dev","engine":"github"}],"unresponsive_engines":[["crossref","Timeout"]]}`, "", 1, true},
	} {
		t.Run(v.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(v.body))
			}))
			defer s.Close()
			got, err := NewSearXNGProvider(s.URL).Search(t.Context(), wg.SearchRequest{Query: "fixture", Limit: 2})
			if v.expected != "" {
				var e *wg.Error
				if !errors.As(err, &e) || e.Code != v.expected {
					t.Fatalf("wanted %s, got %v", v.expected, err)
				}
				return
			}
			partial, _ := got.Diagnostics["partial"].(bool)
			if err != nil || len(got.Results) != v.count || partial != v.partial {
				t.Fatalf("count=%d partial=%v error=%v", len(got.Results), partial, err)
			}
		})
	}
}

func TestSearXNGScopedOnlyUsesConfiguredJSONEngine(t *testing.T) {
	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		q := r.URL.Query()
		if q.Get("engines") != "github" || q.Get("strict_engines") != "1" || q.Get("max_results") != "3" {
			t.Errorf("scoped config not respected: %s", r.URL)
		}
		_, _ = w.Write([]byte(`{"results":[{"url":"https://example.org/item","engine":"crossref"}]}`))
	}))
	defer server.Close()
	for _, tc := range []struct {
		engine string
		code   wg.ErrorCode
	}{
		{"github", wg.ErrBlockedByPolicy},
		{"arxiv", wg.ErrInvalidURL},
		{"rss_atom", wg.ErrInvalidURL},
	} {
		p := NewSearXNGProvider(server.URL + "?strict_engines=1&engines=" + tc.engine)
		_, err := p.Search(t.Context(), wg.SearchRequest{Query: "probe", Limit: 3})
		var e *wg.Error
		if !p.SkipSearchCache() || !errors.As(err, &e) || e.Code != tc.code {
			t.Fatalf("unexpected scoped result for %s: %v", tc.engine, err)
		}
	}
	if hits != 1 {
		t.Fatalf("unapproved configuration made a request, calls=%d", hits)
	}
}
