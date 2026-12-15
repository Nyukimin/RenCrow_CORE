package webgather

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type recordingSource func(*http.Request) (*http.Response, error)

func (f recordingSource) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestMusicBrainzPolicy(t *testing.T) {
	const id = "8c298b7f-8d3e-4af9-9390-73873a3bbb69"
	for _, c := range []struct {
		code int
		body string
		ok   bool
	}{
		{200, `{"id":"` + id + `"}`, true},
		{404, "", false}, {429, "", false}, {503, "", false}, {403, "", false}, {302, "", false},
		{200, strings.Repeat("x", 512<<10+1), false}, {200, "malformed", false}, {200, `{"id":"wrong"}`, false},
	} {
		count := 0
		s := recordingSource(func(r *http.Request) (*http.Response, error) {
			count++
			if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || !strings.Contains(r.Header.Get("User-Agent"), "https://github.com/") || r.URL.Host != "musicbrainz.org" || r.URL.Path != "/ws/2/recording/"+id || r.URL.Scheme != "https" {
				t.Fatal("bad request")
			}
			return &http.Response{StatusCode: c.code, Header: http.Header{"Content-Type": {"application/json"}, "Location": {"https://example.com/"}}, Body: io.NopCloser(strings.NewReader(c.body)), Request: r}, nil
		})
		var gate recordingGate
		got, err := gate.fetch(context.Background(), id, s)
		if (err == nil) != c.ok || got.StatusCode != c.code || count != 1 || (!c.ok && len(got.Body) != 0) {
			t.Fatalf("code=%d got=%d calls=%d err=%v", c.code, got.StatusCode, count, err)
		}
		if _, err := gate.fetch(context.Background(), id, s); err == nil || count != 1 {
			t.Fatalf("no rate control (%d)", c.code)
		}
		var fresh recordingGate
		if _, err := fresh.fetch(context.Background(), "../", s); err == nil || count != 1 {
			t.Fatal("invalid MBID")
		}
	}
	var gate recordingGate
	_, err := gate.fetch(t.Context(), id, recordingSource(func(r *http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded }))
	if err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatal("timeout not classified")
	}
	if gate.next.Before(time.Now()) {
		t.Fatal("no cooldown")
	}
}
