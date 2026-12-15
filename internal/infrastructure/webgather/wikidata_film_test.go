package webgather

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

type filmCaptureTransport struct {
	calls int
	ua    string
}

func (c *filmCaptureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.calls++
	c.ua = r.UserAgent()
	return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://www.wikidata.org/wiki/Special:EntityData/Q12.json"}}, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
}

func TestWikidataFilmTransport(t *testing.T) {
	f := NewWikidataFilmFetcher()
	if f.client == nil || f.client.Jar != nil || !f.anonymousOnly {
		t.Fatal("anonymous source required")
	}
	tr, ok := f.client.Transport.(wikidataFilmTransport)
	if !ok {
		t.Fatal("missing source policy")
	}
	pinned, ok := tr.next.(*http.Transport)
	if !ok || pinned.Proxy != nil || pinned.DialContext == nil {
		t.Fatal("missing public transport")
	}
	probe := &filmCaptureTransport{}
	tr.next = probe
	f.client.Transport = tr
	for _, u := range []string{"https://elsewhere.invalid/wiki/Special:EntityData/Q11.json", "https://www.wikidata.org/other", "http://www.wikidata.org/wiki/Special:EntityData/Q11.json", "https://www.wikidata.org/wiki/Special:EntityData/Q11.json?redirect=1"} {
		if _, err := f.Fetch(context.Background(), u, wg.FetchPolicy{}); err == nil || probe.calls != 0 {
			t.Fatal("outside fixed source")
		}
	}
	a, err := f.Fetch(context.Background(), "https://www.wikidata.org/wiki/Special:EntityData/Q11.json", wg.FetchPolicy{})
	if err == nil || a.StatusCode != 302 || probe.calls != 1 || !strings.Contains(probe.ua, "RenCrowFilmPreviewBot/") || !strings.Contains(probe.ua, "https://github.com/Nyukimin") {
		t.Fatal("incorrect agent or redirect followed")
	}
}
