package webgather

import (
	"bytes"
	"context"
	"errors"
	"html"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	"github.com/PuerkitoBio/goquery"
	htmlnode "golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const (
	w3mMaxHTML = 2 << 20
	w3mMaxText = 128 << 10
)

type w3mRender func(context.Context, []byte) (string, error)

func extractW3M(ctx context.Context, a wg.FetchArtifact, render w3mRender) (wg.ExtractedDocument, error) {
	var doc wg.ExtractedDocument
	if a.ProviderName != "http" || a.StatusCode != http.StatusOK {
		return doc, wg.NewError(wg.ErrBlockedByPolicy, "w3m requires a successful public HTTP artifact")
	}
	typ, _, err := mime.ParseMediaType(a.ContentType)
	if err != nil || (typ != "text/html" && typ != "application/xhtml+xml") {
		return doc, wg.NewError(wg.ErrUnsupportedContentType, "w3m accepts HTML only")
	}
	if len(a.Body) > w3mMaxHTML {
		return doc, wg.NewError(wg.ErrBodyTooLarge, "HTML exceeds w3m input limit")
	}
	if looksLikeBotChallenge(typ, a.Body) {
		return doc, wg.NewError(wg.ErrBlockedByPolicy, "w3m cannot read a browser challenge")
	}
	contentType := a.ContentType
	if utf8.Valid(a.Body) {
		_, declared, _ := mime.ParseMediaType(contentType)
		if declared["charset"] == "" {
			contentType += "; charset=UTF-8"
		}
	}
	decoded, err := charset.NewReader(bytes.NewReader(a.Body), contentType)
	if err != nil {
		return doc, wg.NewError(wg.ErrExtractFailed, "cannot decode w3m input")
	}
	parsed, err := goquery.NewDocumentFromReader(io.LimitReader(decoded, 3*w3mMaxHTML+1))
	if err != nil {
		return doc, wg.NewError(wg.ErrExtractFailed, "cannot parse w3m input")
	}
	if containsPasswordForm(parsed) && !hasSubstantiveArticleBody(parsed) {
		return doc, wg.NewError(wg.ErrBlockedByPolicy, "w3m does not perform sign-in")
	}
	title := strings.TrimSpace(parsed.Find("title").First().Text())
	root := parsed.Find("main,[role='main']").First()
	if root.Length() == 0 {
		root = parsed.Find("body").First()
	}
	var input bytes.Buffer
	if root.Length() == 0 || !writeW3MHTML(&input, root.Nodes[0], 0) {
		return doc, wg.NewError(wg.ErrExtractFailed, "w3m input exceeds rendering limits")
	}
	text, err := render(ctx, input.Bytes())
	if err != nil {
		return doc, err
	}
	if len(text) > w3mMaxText || !utf8.ValidString(text) {
		return doc, wg.NewError(wg.ErrExtractFailed, "invalid or oversized w3m output")
	}
	text = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text))
	if text == "" {
		return doc, wg.NewError(wg.ErrEmptyContent, "w3m extracted text is empty")
	}
	return wg.ExtractedDocument{
		Text: text, Title: title, CanonicalURL: a.FinalURL, Extractor: wg.W3MExtractor,
		Keywords: []string{"web_gather", "html"},
		Meta:     map[string]any{"html_extractor": wg.W3MExtractor, "render_mode": "local_stdin"},
	}, nil
}

// Rebuild passive markup instead of handing raw external HTML to an executable.
// No attributes, resource URLs, comments, or raw-text elements are emitted.
func writeW3MHTML(b *bytes.Buffer, n *htmlnode.Node, depth int) bool {
	if depth > 256 || b.Len() > w3mMaxHTML {
		return false
	}
	if n.Type == htmlnode.TextNode {
		b.WriteString(html.EscapeString(strings.ReplaceAll(n.Data, "\x00", "")))
		return b.Len() <= w3mMaxHTML
	}
	if n.Type != htmlnode.ElementNode || n.Namespace != "" {
		return true
	}
	for _, a := range n.Attr {
		if a.Key == "hidden" || a.Key == "aria-hidden" && strings.EqualFold(a.Val, "true") {
			return true
		}
	}
	tag := n.Data
	switch tag {
	case "script", "style", "noscript", "template", "iframe", "frame", "frameset", "object", "embed", "form", "button", "header", "footer", "nav", "aside", "title":
		return true
	case "br", "hr":
		b.WriteString("<" + tag + ">")
		return b.Len() <= w3mMaxHTML
	case "div", "p", "article", "section", "h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "li", "dl", "dt", "dd",
		"table", "caption", "thead", "tbody", "tfoot", "tr", "th", "td", "pre", "code", "blockquote", "strong", "em":
		b.WriteString("<" + tag + ">")
	default:
		tag = ""
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if !writeW3MHTML(b, c, depth+1) {
			return false
		}
	}
	if tag != "" {
		b.WriteString("</" + tag + ">")
	}
	return b.Len() <= w3mMaxHTML
}

var w3mSlots = make(chan struct{}, 2)

func w3mExecutable() string {
	path := strings.TrimSpace(os.Getenv("RENCROW_WEB_GATHER_W3M"))
	if !filepath.IsAbs(path) {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return path
}

func (*BasicExtractor) ExtractorEnabled(name string) bool {
	return name != wg.W3MExtractor || w3mExecutable() != ""
}

func renderW3M(ctx context.Context, input []byte) (string, error) {
	path := w3mExecutable()
	if path == "" {
		return "", wg.NewError(wg.ErrExtractFailed, "w3m is disabled or unavailable: configure its absolute executable path")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	select {
	case w3mSlots <- struct{}{}:
		defer func() { <-w3mSlots }()
	case <-ctx.Done():
		return "", wg.NewError(wg.ErrExtractFailed, "w3m rendering timed out")
	}
	dir, err := os.MkdirTemp("", "rencrow-w3m-")
	if err != nil {
		return "", wg.NewError(wg.ErrExtractFailed, "cannot initialize isolated w3m directory")
	}
	defer os.RemoveAll(dir)
	config := filepath.Join(dir, "config")
	if err = os.WriteFile(config, nil, 0600); err != nil {
		return "", wg.NewError(wg.ErrExtractFailed, "cannot initialize isolated w3m configuration")
	}
	cmd := exec.CommandContext(ctx, path, "-config", config, "-no-proxy", "-o", "use_cookie=0", "-o", "auto_image=0", "-T", "text/html", "-I", "UTF-8", "-O", "UTF-8", "-cols", "120", "-dump")
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "W3M_DIR=" + dir, "TMPDIR=" + dir, "LANG=C.UTF-8", "TERM=dumb"}
	cmd.Stdin = bytes.NewReader(input)
	output := &w3mOutput{}
	cmd.Stdout = output
	cmd.WaitDelay = 500 * time.Millisecond
	if err = cmd.Run(); err != nil {
		return "", wg.NewError(wg.ErrExtractFailed, "w3m failed, timed out, or exceeded its output limit")
	}
	return output.data.String(), nil
}

type w3mOutput struct{ data bytes.Buffer }

func (b *w3mOutput) Write(p []byte) (int, error) {
	if len(p) > w3mMaxText-b.data.Len() {
		return 0, errors.New("w3m output limit exceeded")
	}
	return b.data.Write(p)
}
