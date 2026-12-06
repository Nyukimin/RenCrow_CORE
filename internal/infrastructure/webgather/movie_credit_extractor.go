package webgather

import (
	"encoding/json"
	"net/url"
	"strings"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	"github.com/PuerkitoBio/goquery"
)

func extractMovieCredits(doc *goquery.Document, finalURL string) (string, error) {
	base, err := url.Parse(finalURL)
	if err != nil {
		return "", err
	}
	credits := []modulewebgather.MovieCredit{}
	doc.Find(`[itemscope][itemtype="http://schema.org/Movie"],[itemscope][itemtype="https://schema.org/Movie"]`).Each(func(_ int, movie *goquery.Selection) {
		title := movie.Find(`h1 [itemprop="name"],h2 [itemprop="name"],h1[itemprop="name"],h2[itemprop="name"]`).First()
		name := strings.TrimSpace(title.Text())
		if name == "" {
			return
		}
		page := base
		if href, ok := title.Closest("a[href]").Attr("href"); ok {
			link, err := base.Parse(href)
			if err != nil || link.Scheme != base.Scheme || link.Host != base.Host {
				return
			}
			page = link
		}
		movie.Find(`[itemprop="director"] [itemprop="name"]`).Each(func(_ int, director *goquery.Selection) {
			if credit := strings.Join(strings.Fields(director.Text()), " "); credit != "" {
				credits = append(credits, modulewebgather.MovieCredit{Title: name, Director: credit, URL: page.String()})
			}
		})
	})
	if len(credits) == 0 {
		return "", modulewebgather.NewError(modulewebgather.ErrEmptyContent, "schema.org movie director credits were absent")
	}
	encoded, err := json.MarshalIndent(credits, "", "  ")
	if len(encoded) > modulewebgather.MovieCreditMaxBodyBytes {
		return "", modulewebgather.NewError(modulewebgather.ErrExtractFailed, "movie director credit projection exceeds size limit")
	}
	return string(encoded), err
}
