package webgather

import (
	"context"
	"encoding/json"
	"testing"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

func TestMovieCreditExtractorKeepsCreditInItsWorkRecord(t *testing.T) {
	const index = "https://studio.example.org/films/"
	body := `<html><head><title>Official films</title></head><body>
	<div itemscope itemtype="http://schema.org/Movie">
	<h1><a href="first/"><span itemprop="name">First work</span><small> (2020)</small></a></h1>
	<dl><dt>Director</dt><dd itemprop="director" itemscope itemtype="http://schema.org/Person">
	<span itemprop="name">A Director</span></dd></dl></div>
	<div itemscope itemtype="https://schema.org/Movie">
	<h2><a href="https://other.example.com/films/second/"><span itemprop="name">Off-site work</span></a></h2>
	<div itemprop="director"><span itemprop="name">A Director</span></div></div>
	<div itemscope itemtype="https://schema.org/Movie">
	<h2><a href="third/"><span itemprop="name">Writer only</span></a></h2>
	<div itemprop="author"><span itemprop="name">A Director</span></div></div>
	</body></html>`
	document, err := NewBasicExtractor().Extract(context.Background(), wg.FetchArtifact{
		ContentType: "text/html", FinalURL: index, Body: []byte(body),
	}, wg.MovieCreditExtractor)
	if err != nil {
		t.Fatal(err)
	}
	var credits []wg.MovieCredit
	if err := json.Unmarshal([]byte(document.Text), &credits); err != nil {
		t.Fatal(err)
	}
	want := wg.MovieCredit{Title: "First work", Director: "A Director", URL: index + "first/"}
	if len(credits) != 1 || credits[0] != want {
		t.Fatalf("got %+v, want only %+v", credits, want)
	}
}
