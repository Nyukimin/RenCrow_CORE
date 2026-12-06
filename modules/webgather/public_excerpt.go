package webgather

import (
	"net"
	"net/url"
	"path"
	"strings"
)

const PublicWebSearchProvider = "mwmbl"
const VerifiedExcerptScope = "verified_excerpt"
const PublicExcerptExtractor = "public_excerpt"
const MaxVerifiedExcerptRunes = 1200

// PublicExcerptURL constrains anonymous document acquisition to ordinary HTTPS
// URLs. Historical HTTP index links are upgraded before any request.
func PublicExcerptURL(raw string) string {
	normalized, err := NormalizeURL(raw, false)
	if err != nil {
		return ""
	}
	target, err := url.Parse(normalized)
	if err != nil || target.Port() != "" || target.ForceQuery || target.RawQuery != "" ||
		target.Path == "" || target.Path == "/" || len(normalized) > 512 || net.ParseIP(target.Hostname()) != nil ||
		!strings.Contains(target.Hostname(), ".") || strings.HasSuffix(target.Hostname(), ".") {
		return ""
	}
	if path.Clean(target.Path) != strings.TrimSuffix(target.Path, "/") ||
		strings.ContainsAny(target.Path, "\\%\r\n\x00") {
		return ""
	}
	target.Scheme = "https"
	return target.String()
}

// SamePublicExcerptOrigin verifies both document URLs and their HTTPS origin.
func SamePublicExcerptOrigin(original, final string) bool {
	if original == "" || final == "" || PublicExcerptURL(original) != original || PublicExcerptURL(final) != final {
		return false
	}
	a, _ := url.Parse(original)
	b, _ := url.Parse(final)
	return a.Host == b.Host
}
