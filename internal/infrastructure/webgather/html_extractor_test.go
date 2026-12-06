package webgather

import (
	"context"
	"strings"
	"testing"

	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/transform"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

func TestBasicExtractorExtractsHTML(t *testing.T) {
	doc, err := NewBasicExtractor().Extract(context.Background(), modulewebgather.FetchArtifact{
		FinalURL:    "https://example.com/a",
		ContentType: "text/html",
		Body: []byte(`<html><head><title>Title</title><meta name="description" content="Desc"></head>
<body><nav>nav</nav><article><h1>Hello</h1><p>Article body</p></article><script>bad()</script></body></html>`),
	}, "html_basic")
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if doc.Title != "Title" || doc.Excerpt != "Desc" || doc.Text != "Hello Article body" {
		t.Fatalf("unexpected doc: %+v", doc)
	}
}

func TestPublicationDateUsesMatchingSocialMediaPostingOnly(t *testing.T) {
	const target = "https://publisher.example/blog/new-release"
	for _, tc := range []struct{ name, articleURL, want string }{
		{"same retrieved article", target, "2026-12-03T15:55:32.523Z"},
		{"embedded article", "https://publisher.example/blog/unrelated", ""},
		{"missing document identity", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := `<html><head><script type="application/ld+json">{"@context":"https://schema.org","@type":"SocialMediaPosting","url":"` +
				tc.articleURL + `","datePublished":"2026-12-03T15:55:32.523Z"}</script></head><body><article>Original release body.</article></body></html>`
			doc, err := NewBasicExtractor().Extract(context.Background(), modulewebgather.FetchArtifact{
				FinalURL: target, ContentType: "text/html", Body: []byte(body),
			}, "html_basic")
			if err != nil || doc.Meta["published_at_text"] != tc.want {
				t.Fatalf("publication metadata=%v, err=%v, want %q", doc.Meta["published_at_text"], err, tc.want)
			}
		})
	}
}

func TestBasicExtractorPreservesTableRowsInDocumentOrder(t *testing.T) {
	tests := []struct {
		name string
		html string
		want string
	}{
		{
			name: "publisher bibliographic rows",
			// The title and visible bibliographic rows are from https://www.shinchosha.co.jp/book/136918/.
			html: `<main><h1>火車</h1><p>書誌情報</p><table><tbody>
<tr><th>発行形態</th><td>文庫</td></tr>
<tr><th>頁数</th><td>704ページ</td></tr>
<tr><th>ISBN</th><td>978-4-10-136918-1</td></tr>
</tbody></table></main>`,
			want: "火車 書誌情報 発行形態 文庫 頁数 704ページ ISBN 978-4-10-136918-1",
		},
		{
			name: "nested table and paragraphs",
			html: `<main><h1>Editions</h1><blockquote>Details<table>
<tr><th>First edition</th><td><p>Original</p><p>Hardcover</p></td></tr>
<tr><th>Second edition</th><td>Reprint<table><tr><th>ISBN</th><td>Example 2</td></tr></table>Available</td></tr>
</table>End of details</blockquote><p>After the table</p></main>`,
			want: "Editions Details First edition Original Hardcover Second edition Reprint ISBN Example 2 Available End of details After the table",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			doc, err := NewBasicExtractor().Extract(context.Background(), modulewebgather.FetchArtifact{
				FinalURL: "https://example.org/book", ContentType: "text/html",
				Body: []byte(`<meta charset="utf-8">` + test.html),
			}, "html_basic")
			if err != nil {
				t.Fatal(err)
			}
			if doc.Text != test.want {
				t.Fatalf("extracted %q, want %q", doc.Text, test.want)
			}
		})
	}
}

func TestBasicExtractorFlagsPasswordFormInterstitialWithoutRejectingArticles(t *testing.T) {
	tests := []struct {
		name         string
		html         string
		interstitial bool
	}{
		{
			name:         "password form with no article body",
			html:         `<html><head><title>Account</title></head><body><main><h1>Sign in to continue</h1><p>Enter your account details to access this page.</p></main><form><input type="email"><input type="PASSWORD"><button>Continue</button></form></body></html>`,
			interstitial: true,
		},
		{
			name: "article mentions login",
			html: `<html><body><article><h1>How login systems evolved</h1><p>Login became a common feature of online services. This article explains authentication history, account design, and the ways organizations protect their users from unauthorized access. It does not ask the reader to enter credentials or present a form.</p></article></body></html>`,
		},
		{
			name: "substantive article with password form",
			html: `<html><body><article><h1>Research article</h1><p>This article contains substantive reporting and a full discussion of the subject. It includes context, methods, results, and a detailed explanation of the findings for readers. The article body is present even though the site also displays an account form for other features.</p></article><form><input type="password"><button>Sign in</button></form></body></html>`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			doc, err := NewBasicExtractor().Extract(context.Background(), modulewebgather.FetchArtifact{
				FinalURL: "https://example.org/page", ContentType: "text/html", Body: []byte(test.html),
			}, "html_basic")
			if err != nil {
				t.Fatal(err)
			}
			got, _ := doc.Meta["auth_interstitial"].(bool)
			if got != test.interstitial {
				t.Fatalf("auth_interstitial=%v, want %v; extracted=%q", got, test.interstitial, doc.Text)
			}
		})
	}
}

func TestBasicExtractorSelectsFullSemanticBodyInsteadOfFirstArticleCard(t *testing.T) {
	doc, err := NewBasicExtractor().Extract(context.Background(), modulewebgather.FetchArtifact{
		FinalURL:    "https://huggingface.co/blog/example",
		ContentType: "text/html",
		Body: []byte(`<html><body><main><div class="blog-content"><h1>Full post</h1><p>` +
			strings.Repeat("Complete article paragraph. ", 30) +
			`</p></div><article class="overview-card"><h4>Related model card</h4></article></main></body></html>`),
	}, "html_basic")
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if !strings.Contains(doc.Text, "Complete article paragraph") || strings.Contains(doc.Text, "Related model card") || len([]rune(doc.Text)) < 500 {
		t.Fatalf("full semantic article was not selected: %q", doc.Text)
	}
}

func TestBasicExtractorExtractsOnlyNHKArticleBody(t *testing.T) {
	doc, err := NewBasicExtractor().Extract(context.Background(), modulewebgather.FetchArtifact{
		FinalURL:    "https://news.web.nhk/newsweb/na/na-k10015196681000",
		ContentType: "text/html",
		Body: []byte(`<html><head><title>NHK article</title></head><body><main>
<h1>ルーマニア 水位低下により原発一部停止 車生産一時休止も</h1>
<time datetime="2026-08-05T10:37:26+09:00">2026年8月5日 10:37</time><a>気象</a>
<p class="article-paragraph">ヨーロッパで記録的な熱波となるなか、影響が広がっています。</p>
<div class="c-part" data-nosnippet><p class="article-paragraph">ヨーロッパでは各地で長引く干ばつにより川の水位が低下しています。</p></div>
<div class="c-part" data-nosnippet><p class="article-paragraph">また隣国でも経済活動への影響が懸念されています。</p></div>
<h2>あわせて読みたい</h2><p class="related-card">関連記事と広告</p><h2>各地のニュース</h2><p class="related-card">地図から選ぶ</p>
</main></body></html>`),
	}, "html_basic")
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	want := "ヨーロッパで記録的な熱波となるなか、影響が広がっています。\n\nヨーロッパでは各地で長引く干ばつにより川の水位が低下しています。\n\nまた隣国でも経済活動への影響が懸念されています。"
	if doc.Text != want {
		t.Fatalf("NHK article body included non-article content: %q", doc.Text)
	}
}

func TestBasicExtractorRejectsTruncatedNHKPageWithoutFullBody(t *testing.T) {
	_, err := NewBasicExtractor().Extract(context.Background(), modulewebgather.FetchArtifact{
		FinalURL:    "https://news.web.nhk/newsweb/na/na-k10015196681000",
		ContentType: "text/html",
		Body: []byte(`<html><body><main><h1>見出し</h1><p>省略された導入文…</p>
<h2>あわせて読みたい</h2><p>関連記事と広告</p></main></body></html>`),
	}, "html_basic")
	if err == nil {
		t.Fatal("truncated NHK page must not be stored as a full article")
	}
	wgErr, ok := err.(*modulewebgather.Error)
	if !ok || wgErr.Code != modulewebgather.ErrEmptyContent {
		t.Fatalf("unexpected error: %T %v", err, err)
	}
}

func TestBasicExtractorRedactsJSONSecretKeys(t *testing.T) {
	doc, err := NewBasicExtractor().Extract(context.Background(), modulewebgather.FetchArtifact{
		ContentType: "application/json",
		Body:        []byte(`{"title":"ok","token_value":"abc"}`),
	}, "json_text")
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if doc.Text == "" || doc.Extractor != "json_text" {
		t.Fatalf("unexpected doc: %+v", doc)
	}
	if doc.Text == `{"title":"ok","token_value":"abc"}` {
		t.Fatal("raw JSON must not be preserved unchanged")
	}
}

func TestBasicExtractorBlocksSecretLikeJSON(t *testing.T) {
	_, err := NewBasicExtractor().Extract(context.Background(), modulewebgather.FetchArtifact{
		ContentType: "application/json",
		Body:        []byte(`{"authorization":"Bearer abc"}`),
	}, "json_text")
	if err == nil {
		t.Fatal("expected blocked_by_policy")
	}
	wgErr, ok := err.(*modulewebgather.Error)
	if !ok || wgErr.Code != modulewebgather.ErrBlockedByPolicy {
		t.Fatalf("unexpected error: %T %v", err, err)
	}
}

func TestBasicExtractorSelectsAozoraMainTextAndRemovesRubyAnnotations(t *testing.T) {
	html := "<html><head><meta charset='Shift_JIS'><title>注文の多い料理店</title></head><body>" +
		"<div class='navigation'>サイトの案内</div>" +
		"<div class='book-metadata'><p>著者 宮沢賢治</p><p>作品紹介だけの文章</p></div>" +
		"<div class='main_text'><h1>注文の多い料理店</h1>" +
		"<p>二人の<ruby><rb>若い</rb><rp>（</rp><rt>わかい</rt><rp>）</rp></ruby>紳士が、すっかりイギリスの兵隊のかたちをしていた。</p>" +
		"<p>本文の第二段落です。</p></div>" +
		"<div class='colophon'><p>奥付と底本情報</p></div></body></html>"
	shiftJIS, _, err := transform.Bytes(japanese.ShiftJIS.NewEncoder(), []byte(html))
	if err != nil {
		t.Fatalf("encode Shift_JIS fixture: %v", err)
	}

	doc, err := NewBasicExtractor().Extract(context.Background(), modulewebgather.FetchArtifact{
		FinalURL:    "https://www.aozora.gr.jp/cards/000081/files/43754_17659.html",
		ContentType: "text/html",
		Body:        shiftJIS,
	}, "html_basic")
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	want := "注文の多い料理店 二人の若い紳士が、すっかりイギリスの兵隊のかたちをしていた。 本文の第二段落です。"
	if doc.Text != want {
		t.Fatalf("Aozora main_text mismatch: got %q, want %q", doc.Text, want)
	}
	if strings.Contains(doc.Text, "わかい") || strings.Contains(doc.Text, "（") ||
		strings.Contains(doc.Text, "著者 宮沢賢治") || strings.Contains(doc.Text, "作品紹介") ||
		strings.Contains(doc.Text, "奥付") || strings.Contains(doc.Text, "サイトの案内") {
		t.Fatalf("Aozora extraction included ruby annotations or outside-main-text metadata: %q", doc.Text)
	}
}

func TestBasicExtractorRejectsMissingOrAmbiguousAozoraMainText(t *testing.T) {
	for name, body := range map[string]string{
		"missing":   "<html><body><p>not the work text</p></body></html>",
		"multiple":  "<html><body><div class='main_text'>first</div><div class='main_text'>second</div></body></html>",
		"ruby only": "<html><body><div class='main_text'><ruby><rt>reading only</rt><rp>(</rp></ruby></div></body></html>",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewBasicExtractor().Extract(context.Background(), modulewebgather.FetchArtifact{
				FinalURL:    "https://www.aozora.gr.jp/cards/000081/files/43754_17659.html",
				ContentType: "text/html",
				Body:        []byte(body),
			}, "html_basic")
			if err == nil {
				t.Fatal("invalid Aozora main_text must fail closed")
			}
			webGatherErr, ok := err.(*modulewebgather.Error)
			if !ok || webGatherErr.Code != modulewebgather.ErrEmptyContent {
				t.Fatalf("unexpected error: %T %v", err, err)
			}
		})
	}
}

func TestBasicExtractorDoesNotUseAozoraMainTextOutsideAozoraBookHTML(t *testing.T) {
	ordinary := "<html><body><main><article><h1>Ordinary article</h1><p>" +
		strings.Repeat("Ordinary article content. ", 20) +
		"</p></article><div class='main_text'><p>Do not select this special section on other hosts.</p></div></main></body></html>"
	doc, err := NewBasicExtractor().Extract(context.Background(), modulewebgather.FetchArtifact{
		FinalURL:    "https://www.aozora.gr.jp.evil.example/cards/000081/files/43754_17659.html",
		ContentType: "text/html",
		Body:        []byte(ordinary),
	}, "html_basic")
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if !strings.Contains(doc.Text, "Ordinary article content") || strings.Contains(doc.Text, "Do not select this special section") {
		t.Fatalf("non-Aozora extraction changed: %q", doc.Text)
	}
}
