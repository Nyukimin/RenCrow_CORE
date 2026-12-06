package webgather

import "regexp"

const MediaWikiPublisherLinksProvider = "mediawiki_publisher_links"
const ShinchoshaBookLinkPrefix = "www.shinchosha.co.jp/book/"

var shinchoshaBookURL = regexp.MustCompile(`^` + regexp.QuoteMeta("https://"+ShinchoshaBookLinkPrefix) + `[0-9]{6}/$`)

// IsShinchoshaBookURL accepts only the publisher's canonical print book pages.
func IsShinchoshaBookURL(raw string) bool {
	return shinchoshaBookURL.MatchString(raw)
}
