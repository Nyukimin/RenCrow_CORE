package webgather

import (
	"context"
	"strings"
	"time"
)

const GoogleBrowserSearchProvider = "google_browser"
const GoogleBrowserResultLimit = 10
const GoogleCustomSearchProvider = "google_custom_search"
const RegisteredPrimaryProvider = "registered_primary"

const (
	DefaultNamespace         = "kb:web"
	DefaultFetchProvider     = "http"
	DefaultExtractor         = "html_basic"
	W3MExtractor             = "w3m"
	DefaultDiscoveryProvider = "direct_url"
	DefaultToolName          = "rencrow-web-gather"
	DefaultToolVersion       = "v0.1"
	DefaultLicenseNote       = "review source terms before promotion"
	DefaultSearchProvider    = "auto"
	DefaultSearchLimit       = 5
	DefaultMaxFetches        = 3
	DefaultSearchLanguage    = "ja"
	DefaultSearchFreshness   = "any"
)

type FetchPolicy struct {
	RequestTimeout time.Duration `json:"-"`
	MaxBodyBytes   int64         `json:"max_body_bytes"`
	MaxRedirects   int           `json:"max_redirects"`
	AllowLocalhost bool          `json:"allow_localhost"`
}

func DefaultFetchPolicy() FetchPolicy {
	return FetchPolicy{
		RequestTimeout: 15 * time.Second,
		MaxBodyBytes:   5 * 1024 * 1024,
		MaxRedirects:   5,
	}
}

func (p FetchPolicy) WithDefaults() FetchPolicy {
	def := DefaultFetchPolicy()
	if p.RequestTimeout <= 0 {
		p.RequestTimeout = def.RequestTimeout
	}
	if p.MaxBodyBytes <= 0 {
		p.MaxBodyBytes = def.MaxBodyBytes
	}
	if p.MaxRedirects < 0 {
		p.MaxRedirects = def.MaxRedirects
	}
	return p
}

// OrdinarySearchProvider is the public CLI/Worker contract. Feed eligibility
// is never inferred from a model-supplied namespace, freshness or free text.
func OrdinarySearchProvider(id string) bool {
	switch id {
	case DefaultSearchProvider, "local_cache", "searxng", "sitemap", "yacy":
		return true
	}
	return false
}

func IsFeedProvider(id string) bool {
	switch strings.TrimPrefix(strings.ToLower(strings.TrimSpace(id)), "local_cache:") {
	case "bing_rss", "bing_news_rss", "rss_atom", "rss", "atom":
		return true
	}
	return false
}

type feedDiscoveryKey struct{}

// WithFeedDiscovery binds an internal collector to exactly one arrival source.
// This marker is not a tool parameter. General Bing RSS has no exception.
func WithFeedDiscovery(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, feedDiscoveryKey{}, id)
}

func FeedDiscoveryAllowed(ctx context.Context, id string) bool {
	return (id == "bing_news_rss" || id == "rss_atom") && ctx != nil && ctx.Value(feedDiscoveryKey{}) == id
}
