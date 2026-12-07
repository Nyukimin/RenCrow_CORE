package webgather

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

// GoogleIndexCache retains first-page candidates per scoped query. Separate
// files allow atomic replacement without rewriting other cached queries.
type GoogleIndexCache struct {
	dir string
	ttl time.Duration
}

type googleIndexEntry struct {
	Provider string            `json:"provider"`
	Fetched  time.Time         `json:"fetched_at"`
	Results  []wg.SearchResult `json:"results"`
}

func NewGoogleIndexCache(artifactRoot string, ttl time.Duration) *GoogleIndexCache {
	return &GoogleIndexCache{dir: filepath.Join(artifactRoot, "google-index-cache"), ttl: ttl}
}

func (c *GoogleIndexCache) Get(ctx context.Context, provider, key string, now time.Time) ([]wg.SearchResult, bool, error) {
	if provider != wg.GoogleBrowserSearchProvider || c.ttl <= 0 {
		return nil, false, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	raw, err := os.ReadFile(c.path(key))
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var entry googleIndexEntry
	if err := json.Unmarshal(raw, &entry); err != nil {
		return nil, false, err
	}
	if entry.Provider != provider || entry.Fetched.IsZero() || now.Before(entry.Fetched) ||
		now.Sub(entry.Fetched) >= c.ttl || len(entry.Results) > wg.GoogleBrowserResultLimit {
		return nil, false, nil
	}
	return entry.Results, true, nil
}

func (c *GoogleIndexCache) Save(ctx context.Context, provider, key string, results []wg.SearchResult, _ time.Duration) error {
	if provider != wg.GoogleBrowserSearchProvider || c.ttl <= 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return err
	}
	return writeSearchState(c.path(key), googleIndexEntry{Provider: provider, Fetched: time.Now().UTC(), Results: results})
}

func (c *GoogleIndexCache) SearchLocal(context.Context, string, int, time.Time) ([]wg.SearchResult, bool, error) {
	return nil, false, wg.NewError(wg.ErrCacheError, "Google index cache requires an exact scoped query")
}

func (c *GoogleIndexCache) path(key string) string {
	return filepath.Join(c.dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(key))))
}
