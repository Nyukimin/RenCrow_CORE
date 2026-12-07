package webgather

import (
	"bufio"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

const (
	googleCooldownFile = "google-browser-cooldown.json"
	googleProbeLease   = 2 * time.Minute
)

var googleJST = time.FixedZone("JST", 9*60*60)

type googleCooldown struct {
	mu      sync.Mutex
	now     func() time.Time
	path    string
	running bool
	lease   *os.File
	state   googleCooldownState
}

type googleCooldownState struct {
	Until          time.Time `json:"until"`
	ObservedAt     time.Time `json:"observed_at,omitempty"`
	LastHTTPStatus int       `json:"last_http_status,omitempty"`
	Consecutive    int       `json:"consecutive,omitempty"`
	RestDate       string    `json:"rest_date,omitempty"`
	ProbeUntil     time.Time `json:"probe_until,omitempty"`
}

// WithPersistentCooldown shares Google access state across Research processes.
// Configure it once before exposing the provider.
func (p *GoogleBrowserSearchProvider) WithPersistentCooldown(artifactRoot string) *GoogleBrowserSearchProvider {
	p.cooldown.path = filepath.Join(artifactRoot, googleCooldownFile)
	return p
}

func (c *googleCooldown) begin() (googleCooldownState, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if now.Before(c.state.Until) {
		return c.state, "google_rest_today"
	}
	if c.running {
		return c.state, "probe_in_progress"
	}
	if c.path != "" {
		lease, code := c.openLease()
		if code != "" {
			return c.state, code
		}
		c.lease = lease
	}
	code := c.reserve(now)
	if code != "" {
		c.release()
	}
	return c.state, code
}

func (c *googleCooldown) openLease() (*os.File, string) {
	lease, err := os.OpenFile(c.path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, "google_cooldown_unavailable"
	}
	if err := lockSearchState(lease); err != nil {
		_ = lease.Close()
		return nil, "probe_in_progress"
	}
	return lease, ""
}

func (c *googleCooldown) reserve(now time.Time) string {
	if c.path != "" {
		raw, err := os.ReadFile(c.path)
		switch {
		case err == nil:
			var state googleCooldownState
			if err := json.Unmarshal(raw, &state); err != nil {
				return "google_cooldown_unavailable"
			}
			c.state = state
		case !os.IsNotExist(err):
			return "google_cooldown_unavailable"
		}
	}
	state := c.state
	if !state.ObservedAt.IsZero() && state.RestDate == "" {
		// An earlier staged deployment used minutes of backoff. Preserve the
		// observed restriction under the day-boundary contract.
		state.RestDate = state.ObservedAt.In(googleJST).Format(time.DateOnly)
		state.Until = latestTime(state.Until, nextGoogleDay(state.ObservedAt))
		state.Consecutive = 0
		if state.LastHTTPStatus == http.StatusTooManyRequests {
			state.Consecutive = 1
		}
		c.state = state
	}
	if now.Before(state.Until) {
		return "google_rest_today"
	}
	if now.Before(state.ProbeUntil) {
		return "probe_in_progress"
	}
	state.ProbeUntil = now.UTC().Add(googleProbeLease)
	if err := c.save(state); err != nil {
		return "google_cooldown_unavailable"
	}
	c.running = true
	return ""
}

func (c *googleCooldown) finish(observation *wg.BrowserSearchObservation, header string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.release()
	next := googleCooldownState{}
	switch {
	case observation != nil && (observation.HTTPStatus == http.StatusTooManyRequests || observation.PageState == "challenge"):
		now := c.now()
		date := now.In(googleJST).Format(time.DateOnly)
		consecutive := 0
		if observation.HTTPStatus == http.StatusTooManyRequests {
			consecutive = 1
			yesterday := now.In(googleJST).AddDate(0, 0, -1).Format(time.DateOnly)
			if c.state.RestDate == yesterday && c.state.LastHTTPStatus == http.StatusTooManyRequests {
				consecutive += c.state.Consecutive
			}
		}
		next = googleCooldownState{
			Until:      latestTime(nextGoogleDay(now), googleRetryAfter(header, now)),
			ObservedAt: now.UTC(), RestDate: date, LastHTTPStatus: observation.HTTPStatus, Consecutive: consecutive,
		}
		observation.ErrorCode = "google_rest_today"
		next.annotate(observation)
		log.Printf("web_gather.google_rest observed_at=%s observed_status=%d page_state=%s until=%s", next.ObservedAt.Format(time.RFC3339), observation.HTTPStatus, observation.PageState, next.Until.Format(time.RFC3339))
	case !c.state.ObservedAt.IsZero() && (observation == nil || observation.PageState != "results" && observation.PageState != "no_results"):
		// Keep the current probe lease until it expires after an inconclusive probe.
		next = c.state
	}
	if err := c.save(next); err != nil {
		c.state = next
		log.Printf("web_gather.google_rest state_write_failed")
	}
}

func (c *googleCooldown) release() {
	c.running = false
	if c.lease != nil {
		_ = c.lease.Close()
		c.lease = nil
	}
}

func (c *googleCooldown) save(state googleCooldownState) error {
	if c.path != "" {
		if err := writeSearchState(c.path, state); err != nil {
			return err
		}
	}
	c.state = state
	return nil
}

func (s googleCooldownState) annotate(observation *wg.BrowserSearchObservation) {
	if !s.ObservedAt.IsZero() {
		observation.RestObservedAt = &s.ObservedAt
		observation.RestUntil = &s.Until
	}
}

func nextGoogleDay(now time.Time) time.Time {
	year, month, day := now.In(googleJST).Date()
	return time.Date(year, month, day+1, 0, 0, 0, 0, googleJST)
}

func latestTime(first, second time.Time) time.Time {
	if second.After(first) {
		return second
	}
	return first
}

func googleRetryAfter(header string, now time.Time) time.Time {
	header = strings.TrimSpace(header)
	if seconds, err := strconv.ParseUint(header, 10, 32); err == nil {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	when, _ := http.ParseTime(header)
	return when
}

// Only honor Retry-After from a top-level response on the Google origin.
func googleRetryAfterReceipt(dir, startURL, finalURL string) string {
	file, err := os.Open(filepath.Join(dir, "network.jsonl"))
	if err != nil {
		return ""
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 256*1024)
	var retryAfter string
	for lines := 0; lines < 500 && scanner.Scan(); lines++ {
		var row struct {
			URL      string            `json:"url"`
			Method   string            `json:"method"`
			Status   int               `json:"status"`
			Resource string            `json:"resource_type"`
			Headers  map[string]string `json:"response_headers"`
		}
		if json.Unmarshal(scanner.Bytes(), &row) != nil || row.Status < 200 ||
			row.Resource != "document" || row.Method != "GET" || (row.URL != startURL && row.URL != finalURL) {
			continue
		}
		target, err := url.Parse(row.URL)
		if err != nil || target.Scheme != "https" || target.Host != "www.google.com" || target.User != nil {
			continue
		}
		for key, value := range row.Headers {
			if strings.EqualFold(key, "retry-after") {
				retryAfter = value
			}
		}
	}
	return retryAfter
}
