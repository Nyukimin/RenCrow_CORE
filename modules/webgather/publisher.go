package webgather

import "regexp"

const MediaWikiPublisherLinksProvider = "mediawiki_publisher_links"
const ShinchoshaBookLinkPrefix = "www.shinchosha.co.jp/book/"

var shinchoshaBookURL = regexp.MustCompile(`^` + regexp.QuoteMeta("https://"+ShinchoshaBookLinkPrefix) + `[0-9]{6}/$`)

// IsShinchoshaBookURL accepts only the publisher's canonical print book pages.
func IsShinchoshaBookURL(raw string) bool {
	return shinchoshaBookURL.MatchString(raw)
}

const EigaMovieLinkPrefix = "eiga.com/movie/"

var eigaMovieURL = regexp.MustCompile(`^` + regexp.QuoteMeta("https://"+EigaMovieLinkPrefix) + `[0-9]+/$`)

// IsEigaMovieURL accepts only canonical film work pages.
func IsEigaMovieURL(raw string) bool {
	return eigaMovieURL.MatchString(raw)
}

// IsPublisherWorkURL limits the MediaWiki-linked source to supported work pages.
func IsPublisherWorkURL(raw string) bool {
	return IsShinchoshaBookURL(raw) || IsEigaMovieURL(raw)
}
