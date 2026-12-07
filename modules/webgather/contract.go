package webgather

import (
	"context"
	"time"
)

type FetchRequest struct {
	URL             string      `json:"url"`
	Namespace       string      `json:"namespace"`
	SourceID        string      `json:"source_id"`
	FetchProvider   string      `json:"fetch_provider"`
	Extractor       string      `json:"extractor"`
	StoreStaging    bool        `json:"store_staging"`
	StoreStagingSet bool        `json:"-"`
	Refresh         bool        `json:"refresh"`
	DryRun          bool        `json:"dry_run"`
	LicenseNote     string      `json:"license_note"`
	Policy          FetchPolicy `json:"policy"`
}

type SearchRequest struct {
	Query     string `json:"query"`
	Provider  string `json:"provider"`
	Limit     int    `json:"limit"`
	Language  string `json:"language"`
	Freshness string `json:"freshness"`
	Namespace string `json:"namespace"`
	Refresh   bool   `json:"refresh"`
	CacheOnly bool   `json:"-"`
}

type SearchResult struct {
	URL          string `json:"url"`
	Title        string `json:"title"`
	Snippet      string `json:"snippet"`
	PublishedAt  string `json:"published_at,omitempty"`
	Rank         int    `json:"rank"`
	SourceEngine string `json:"source_engine"`
}

type SearchResponse struct {
	Query       string                    `json:"query"`
	Provider    string                    `json:"provider"`
	Results     []SearchResult            `json:"results"`
	Diagnostics map[string]any            `json:"diagnostics"`
	Browser     *BrowserSearchObservation `json:"browser,omitempty"`
}

type BrowserSearchObservation struct {
	PageState        string                         `json:"page_state"`
	HTTPStatus       int                            `json:"http_status,omitempty"`
	ErrorCode        string                         `json:"error_code,omitempty"`
	CacheHit         bool                           `json:"cache_hit"`
	RestObservedAt   *time.Time                     `json:"rest_observed_at,omitempty"`
	RestUntil        *time.Time                     `json:"rest_until,omitempty"`
	CaptureTruncated bool                           `json:"capture_truncated,omitempty"`
	Links            []BrowserSearchLinkObservation `json:"links,omitempty"`
}

type BrowserSearchLinkObservation struct {
	URLSHA256  string `json:"url_sha256"`
	InViewport *bool  `json:"in_viewport,omitempty"`
	Candidate  bool   `json:"candidate"`
}

type SearchAndFetchRequest struct {
	Query           string      `json:"query"`
	Provider        string      `json:"provider"`
	Limit           int         `json:"limit"`
	MaxFetches      int         `json:"max_fetches"`
	Language        string      `json:"language"`
	Freshness       string      `json:"freshness"`
	Namespace       string      `json:"namespace"`
	Refresh         bool        `json:"refresh"`
	FetchProvider   string      `json:"fetch_provider"`
	Extractor       string      `json:"extractor"`
	StoreStaging    bool        `json:"store_staging"`
	StoreStagingSet bool        `json:"-"`
	Policy          FetchPolicy `json:"policy"`
}

type SearchAndFetchItem struct {
	SearchResult SearchResult  `json:"search_result"`
	Fetch        FetchResponse `json:"fetch"`
}

type SearchAndFetchResponse struct {
	Query       string               `json:"query"`
	Provider    string               `json:"provider"`
	Items       []SearchAndFetchItem `json:"items"`
	Diagnostics map[string]any       `json:"diagnostics"`
}

type FetchResponse struct {
	URL         string `json:"url"`
	FinalURL    string `json:"final_url,omitempty"`
	Status      string `json:"status"`
	HTTPStatus  int    `json:"http_status,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	Title       string `json:"title,omitempty"`
	TextPreview string `json:"text_preview,omitempty"`
	// TextExcerpt is bounded body evidence for answers; it never contains the
	// unbounded ExtractedText. TextTruncated marks incomplete source coverage.
	TextExcerpt   string `json:"text_excerpt,omitempty"`
	TextTruncated bool   `json:"text_truncated"`
	// ExtractedText は同一プロセス内の一次情報処理だけで使う全文であり、
	// API応答・ツール出力・永続キャッシュには含めない。
	ExtractedText    string         `json:"-"`
	BodyLinks        []BodyLink     `json:"-"`
	RawHash          string         `json:"raw_hash,omitempty"`
	RawBytes         int64          `json:"raw_bytes,omitempty"`
	ExtractedChars   int            `json:"extracted_chars,omitempty"`
	PDF              *PDFExtraction `json:"pdf,omitempty"`
	StagingID        string         `json:"staging_id,omitempty"`
	ValidationStatus string         `json:"validation_status,omitempty"`
	SecurityWarnings []string       `json:"security_warnings,omitempty"`
	ErrorCode        ErrorCode      `json:"error_code,omitempty"`
	ErrorMessage     string         `json:"error_message,omitempty"`
	Diagnostics      map[string]any `json:"diagnostics,omitempty"`
}

type FetchArtifact struct {
	OriginalURL      string
	FinalURL         string
	StatusCode       int
	ContentType      string
	Body             []byte
	RawBytes         int64
	Elapsed          time.Duration
	Redirects        []string
	RedirectLocation string
	FetchedAt        time.Time
	ProviderName     string
	Meta             map[string]any
}

type ExtractedDocument struct {
	Text         string
	Title        string
	Excerpt      string
	Byline       string
	SiteName     string
	CanonicalURL string
	PublishedAt  time.Time
	Keywords     []string
	Meta         map[string]any
	Extractor    string
	PDF          *PDFExtraction
	BodyLinks    []BodyLink
}

// BodyLink is an observed hyperlink from the transient document body.
type BodyLink struct {
	URL   string
	Label string
}

type PDFExtraction struct {
	OriginalHash string         `json:"original_sha256"`
	Pages        []PDFTextRange `json:"pages"`
}

type PDFTextRange struct {
	Page  int `json:"page"`
	Start int `json:"start"`
	End   int `json:"end"`
}

type StagingRecord struct {
	ID               string
	ValidationStatus string
	RawHash          string
}

type FetchProvider interface {
	Fetch(ctx context.Context, url string, policy FetchPolicy) (FetchArtifact, error)
}

type Extractor interface {
	Extract(ctx context.Context, artifact FetchArtifact, requestedExtractor string) (ExtractedDocument, error)
}

type StagingWriter interface {
	Save(ctx context.Context, req FetchRequest, artifact FetchArtifact, doc ExtractedDocument, meta map[string]any) (StagingRecord, error)
}

type SearchProvider interface {
	Search(ctx context.Context, req SearchRequest) (SearchResponse, error)
}
