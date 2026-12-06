package webgather

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

const mwmblEndpoint = "https://api.mwmbl.org/api/v2/search/"

type MwmblSearch struct {
	client     *http.Client
	charge     func(time.Time) (bool, error)
	deferUntil func(time.Time) error
}

func NewMwmblSearch(artifactRoot string) *MwmblSearch {
	quota := filepath.Join(artifactRoot, "mwmbl-anonymous-quota.json")
	return &MwmblSearch{
		client: &http.Client{Transport: publicHTTPTransport(), Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		charge: func(now time.Time) (bool, error) {
			allowed := false
			err := updateMwmblQuota(quota, func(state *mwmblQuota) bool {
				month := now.UTC().Format("2006-01")
				if state.Month != month {
					state.Month, state.Count = month, 0
				}
				if state.Count >= 1000 || now.Before(state.Next) {
					return false
				}
				state.Count++
				state.Next = now.Add(time.Second)
				allowed = true
				return true
			})
			return allowed, err
		},
		deferUntil: func(until time.Time) error {
			return updateMwmblQuota(quota, func(state *mwmblQuota) bool {
				if !until.After(state.Next) {
					return false
				}
				state.Next = until
				return true
			})
		},
	}
}

// SearchURLs uses the documented anonymous API for URL discovery only.
func (m *MwmblSearch) SearchURLs(ctx context.Context, query string) ([]string, string, error) {
	if ctx.Err() != nil {
		return nil, "unavailable", ctx.Err()
	}
	ok, err := m.charge(time.Now())
	if err != nil || !ok {
		return nil, "rate_limited", err
	}
	target := mwmblEndpoint + "?" + url.Values{"q": {query}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, "invalid_request", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", publicResearchRobot+"/0.1")
	response, err := m.client.Do(req)
	if err != nil {
		return nil, "unavailable", err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusTooManyRequests {
		now := time.Now()
		until := now.Add(time.Minute)
		if header := strings.TrimSpace(response.Header.Get("Retry-After")); header != "" {
			if seconds, parseErr := strconv.ParseInt(header, 10, 32); parseErr == nil && seconds >= 1 {
				until = now.Add(time.Duration(seconds) * time.Second)
			} else if date, parseErr := http.ParseTime(header); parseErr == nil && date.After(now) {
				until = date
			}
		}
		return nil, "rate_limited", m.deferUntil(until)
	}
	if response.StatusCode != http.StatusOK {
		return nil, "unavailable", fmt.Errorf("Mwmbl returned HTTP %d", response.StatusCode)
	}
	const maxResponse = 1024 * 1024
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil {
		return nil, "unavailable", err
	}
	if len(body) > maxResponse {
		return nil, "malformed_provider_response", fmt.Errorf("Mwmbl response exceeds size limit")
	}
	var result struct {
		Results []struct {
			URL string `json:"url"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, "malformed_provider_response", err
	}
	urls := make([]string, 0, len(result.Results))
	for _, item := range result.Results {
		if canonical := modulewebgather.PublicExcerptURL(item.URL); canonical != "" {
			urls = append(urls, canonical)
		}
	}
	return urls, "", nil
}

type mwmblQuota struct {
	Month string    `json:"month"`
	Count int       `json:"count"`
	Next  time.Time `json:"next"`
}

func updateMwmblQuota(path string, change func(*mwmblQuota) bool) error {
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := lockMwmblQuota(lock); err != nil {
		return err
	}
	quota := mwmblQuota{}
	raw, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(raw, &quota); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if !change(&quota) {
		return nil
	}
	encoded, err := json.Marshal(quota)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".mwmbl-quota-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(encoded); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
