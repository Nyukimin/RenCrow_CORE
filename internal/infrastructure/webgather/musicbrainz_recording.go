package webgather

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

var recordingIDPattern = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
var recordingRequests recordingGate

// FetchMusicBrainzRecording is an explicit noncommercial lookup, not a crawler.
// One in-flight request per process. Parallel workers must share an upstream
// quota before production use. No retry, redirect, proxy, cookie or alternate.
func FetchMusicBrainzRecording(ctx context.Context, id string) (wg.FetchArtifact, error) {
	tr := publicHTTPTransport()
	defer tr.CloseIdleConnections()
	return recordingRequests.fetch(ctx, id, tr)
}

type recordingGate struct {
	mu   sync.Mutex
	next time.Time
}
type recordingTransport struct {
	tr   http.RoundTripper
	gate *recordingGate
}

func (t recordingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r.Header.Set("User-Agent", "RenCrow-Music-Preview/1.0 (+https://github.com/Nyukimin/RenCrow_CORE)")
	r.Header.Set("Accept", "application/json")
	res, err := t.tr.RoundTrip(r)
	if err == nil && (res.StatusCode == 429 || res.StatusCode == 503) {
		until := time.Now().Add(time.Minute)
		raw := res.Header.Get("Retry-After")
		if d, e := http.ParseTime(raw); e == nil && d.After(until) {
			until = d
		}
		if sec, e := strconv.ParseInt(raw, 10, 32); e == nil && sec > 60 {
			until = time.Now().Add(time.Duration(sec) * time.Second)
		}
		t.gate.next = until
	}
	return res, err
}

func (g *recordingGate) fetch(ctx context.Context, id string, tr http.RoundTripper) (wg.FetchArtifact, error) {
	if !recordingIDPattern.MatchString(id) {
		return wg.FetchArtifact{}, wg.NewError(wg.ErrInvalidURL, "invalid recording ID")
	}
	busy := wg.NewError(wg.ErrRateLimited, "MusicBrainz lookup cooling down")
	if !g.mu.TryLock() {
		return wg.FetchArtifact{}, busy
	}
	defer g.mu.Unlock()
	if time.Now().Before(g.next) {
		return wg.FetchArtifact{}, busy
	}
	defer func() {
		if next := time.Now().Add(time.Second); g.next.Before(next) {
			g.next = next
		}
	}()
	f := HTTPFetcher{client: &http.Client{Transport: recordingTransport{tr, g}}, anonymousOnly: true}
	endpoint := "https://musicbrainz.org/ws/2/recording/" + id + "?fmt=json&inc=artist-credits+work-rels+work-level-rels+url-rels"
	result, err := f.Fetch(ctx, endpoint, wg.FetchPolicy{RequestTimeout: 10 * time.Second, MaxBodyBytes: 512 << 10})
	result.ProviderName = "musicbrainz"
	if err == nil {
		var row struct{ ID string }
		if result.StatusCode != 200 || result.ContentType != "application/json" || json.Unmarshal(result.Body, &row) != nil || row.ID != id {
			err = wg.NewError(wg.ErrExtractFailed, "invalid MusicBrainz recording")
		}
	}
	if err != nil {
		result.Body = nil
	}
	return result, err
}
