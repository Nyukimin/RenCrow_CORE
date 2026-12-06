package webgather

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	"github.com/temoto/robotstxt"
)

const publicResearchRobot = "RenCrow-WebGather"

type publicExcerptFetcher struct {
	http modulewebgather.FetchProvider
}

func NewPublicExcerptFetcher() modulewebgather.FetchProvider {
	return publicExcerptFetcher{http: &HTTPFetcher{anonymousOnly: true}}
}

func (f publicExcerptFetcher) Fetch(ctx context.Context, rawURL string, _ modulewebgather.FetchPolicy) (modulewebgather.FetchArtifact, error) {
	if rawURL == "" || modulewebgather.PublicExcerptURL(rawURL) != rawURL {
		return modulewebgather.FetchArtifact{}, modulewebgather.NewError(modulewebgather.ErrBlockedByPolicy, "not an eligible anonymous HTTPS document")
	}
	target, err := url.Parse(rawURL)
	if err != nil {
		return modulewebgather.FetchArtifact{}, err
	}
	robotsURL := "https://" + target.Host + "/robots.txt"
	robots, err := f.http.Fetch(ctx, robotsURL, modulewebgather.FetchPolicy{
		RequestTimeout: 4 * time.Second, MaxBodyBytes: 512 * 1024, MaxRedirects: 0,
	})
	// Only a confirmed absent file or a readable policy authorizes access.
	// In particular, 401/403, throttling and network failures stop the crawl.
	const maxRedirects = 2
	var redirects []string
	for {
		if !robotsPermitDocument(robots, err, target.EscapedPath(), target.Path) {
			return robots, modulewebgather.NewError(modulewebgather.ErrBlockedByPolicy, "robots policy did not authorize document fetch")
		}
		artifact, fetchErr := f.http.Fetch(ctx, target.String(), modulewebgather.FetchPolicy{
			RequestTimeout: 8 * time.Second, MaxBodyBytes: modulewebgather.DefaultFetchPolicy().MaxBodyBytes, MaxRedirects: 0,
		})
		if fetchErr == nil || !anonymousRedirectStatus(artifact.StatusCode) {
			artifact.OriginalURL, artifact.Redirects = rawURL, redirects
			return publicExcerptContent(artifact, fetchErr)
		}
		next, resolveErr := target.Parse(artifact.RedirectLocation)
		if len(redirects) == maxRedirects || artifact.RedirectLocation == "" || resolveErr != nil ||
			next.Scheme != "https" || next.Host != target.Host || modulewebgather.PublicExcerptURL(next.String()) != next.String() {
			return artifact, modulewebgather.NewError(modulewebgather.ErrBlockedByPolicy, "anonymous document redirect is outside same-origin HTTPS policy")
		}
		target = next
		redirects = append(redirects, next.String())
	}
}

func anonymousRedirectStatus(status int) bool {
	switch status {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	default:
		return false
	}
}

func publicExcerptContent(artifact modulewebgather.FetchArtifact, err error) (modulewebgather.FetchArtifact, error) {
	if err != nil {
		return artifact, err
	}
	switch artifact.ContentType {
	case "text/html", "application/xhtml+xml", "text/plain", "text/markdown":
		return artifact, nil
	default:
		return artifact, modulewebgather.NewError(modulewebgather.ErrUnsupportedContentType, "anonymous fetch requires HTML or text")
	}
}

func robotsPermitDocument(robots modulewebgather.FetchArtifact, fetchErr error, encodedPath, decodedPath string) bool {
	if robots.StatusCode == http.StatusNotFound || robots.StatusCode == http.StatusGone {
		return true
	}
	if fetchErr != nil || robots.StatusCode != http.StatusOK ||
		(robots.ContentType != "text/plain" && (robots.ContentType != "" || strings.HasPrefix(strings.TrimSpace(string(robots.Body)), "<"))) {
		return false
	}
	rules, err := robotstxt.FromBytes(robots.Body)
	if err != nil {
		return false
	}
	group := rules.FindGroup(publicResearchRobot)
	// No anonymous download when the site asks for a custom crawl delay.
	return group == nil || (group.CrawlDelay == 0 && group.Test(encodedPath) && group.Test(decodedPath))
}
