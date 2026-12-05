// Package bookshelf owns work and edition import, reading-unit selection, and
// reader-scoped durable progress. Runtime integrations consume ReadingUnit.
package bookshelf

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"
	htmlnode "golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const StandardAozoraCardURL = "https://www.aozora.gr.jp/cards/000081/card43754.html"

//go:embed assets/aozora_43754_17659.html
var standardAozora embed.FS

//go:embed assets/render_pdf.swift
var pdfKitRenderer []byte

var ErrInvalid = errors.New("invalid bookshelf request")
var ErrIdempotencyConflict = errors.New("bookshelf idempotency conflict")
var ErrBodyUnavailable = errors.New("book body unavailable")
var ErrAssetUnavailable = errors.New("reading unit has unresolved image assets")

type Service struct {
	progressName string
	root         string
	client       *http.Client
	mu           sync.Mutex
}
type progressFile struct {
	States  map[string]ReadingState  `json:"states"`
	Commits map[string]CommitRequest `json:"commits"`
}

func NewService(c Config) (*Service, error) {
	root := strings.TrimSpace(c.BookshelfDir)
	if root == "" {
		return nil, fmt.Errorf("bookshelf directory required: %w", ErrInvalid)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(abs, 0700); err != nil {
		return nil, err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	client := c.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	progressName := "progress.json"
	if c.OwnerID != "" {
		progressName = fmt.Sprintf("progress-%x.json", sha256.Sum256([]byte(c.OwnerID)))
	}
	return &Service{root: abs, client: client, progressName: progressName}, nil
}

// ImportAozoraStandard imports the initially supported public-domain work.
func (s *Service) ImportAozoraStandard(ctx context.Context) (Edition, error) {
	if err := ctx.Err(); err != nil {
		return Edition{}, err
	}
	body, err := standardAozora.ReadFile("assets/aozora_43754_17659.html")
	if err != nil {
		return Edition{}, err
	}
	edition, err := s.importBytes(ctx, SourceAozora, "43754_17659.html", body, "https://www.aozora.gr.jp/cards/000081/files/43754_17659.html", Work{Title: "注文の多い料理店", Author: "宮沢 賢治"}, StandardAozoraCardURL)
	if err != nil {
		return Edition{}, err
	}
	edition.Bibliography = map[string]string{"作品名": "注文の多い料理店", "作品名読み": "ちゅうもんのおおいりょうりてん", "著者名": "宮沢 賢治", "文字遣い種別": "新字新仮名", "底本": "注文の多い料理店", "出版社": "新潮文庫、新潮社", "初版発行日": "1990（平成2）年5月25日", "入力に使用": "1997（平成9）年5月10日17刷", "校正に使用": "2004（平成16）年5月20日第29刷"}
	edition.SourceNotes = []string{"Aozora Bunko card: " + StandardAozoraCardURL, "Aozora file handling: https://www.aozora.gr.jp/guide/kijyunn.html", "Aozora usage: https://www.aozora.gr.jp/guide/nyuumon.html"}
	if err := s.updateEditionMetadata(edition); err != nil {
		return Edition{}, err
	}
	return edition, nil
}

// ImportAozoraCard reads the library card and the linked HTML source; it never
// treats a card alone as read content.
func (s *Service) ImportAozoraCard(ctx context.Context, cardURL string) (Edition, error) {
	u, err := url.Parse(cardURL)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "www.aozora.gr.jp") || !strings.HasPrefix(u.Path, "/cards/") {
		return Edition{}, fmt.Errorf("unsupported Aozora card URL: %w", ErrInvalid)
	}
	card, err := s.fetch(ctx, u.String())
	if err != nil {
		return Edition{}, err
	}
	doc, err := parseHTML(card, "")
	if err != nil {
		return Edition{}, err
	}
	if strings.Contains(doc.Text(), "＊著作権存続＊") {
		return Edition{}, fmt.Errorf("この本棚の青空文庫取り込みは保護期間が満了した作品に対応しています")
	}
	title := first(cardField(doc, "作品名："), strings.TrimPrefix(doc.Find("title").First().Text(), "図書カード："))
	author := first(cardField(doc, "著者名："), doc.Find("meta[name='author']").AttrOr("content", ""))
	var href string
	doc.Find("a[href]").EachWithBreak(func(_ int, a *goquery.Selection) bool {
		h, _ := a.Attr("href")
		if strings.HasSuffix(strings.ToLower(h), ".html") && strings.Contains(h, "files/") {
			href = h
			return false
		}
		return true
	})
	if href == "" {
		return Edition{}, fmt.Errorf("Aozora card has no HTML text link")
	}
	sourceURL, err := u.Parse(href)
	if err != nil {
		return Edition{}, err
	}
	if sourceURL.Scheme != "https" || !strings.EqualFold(sourceURL.Hostname(), "www.aozora.gr.jp") || !strings.HasPrefix(sourceURL.Path, "/cards/") || !strings.Contains(sourceURL.Path, "/files/") {
		return Edition{}, fmt.Errorf("unsupported Aozora text URL: %w", ErrInvalid)
	}
	body, err := s.fetch(ctx, sourceURL.String())
	if err != nil {
		return Edition{}, err
	}
	edition, err := s.importBytes(ctx, SourceAozora, filepath.Base(sourceURL.Path), body, sourceURL.String(), Work{Title: clean(title), Author: clean(author)}, cardURL)
	if err != nil {
		return Edition{}, err
	}
	edition.Bibliography = cardBibliography(doc)
	edition.SourceNotes = []string{"Aozora Bunko card: " + cardURL, "Aozora file handling: https://www.aozora.gr.jp/guide/kijyunn.html", "Aozora usage: https://www.aozora.gr.jp/guide/nyuumon.html"}
	if err := s.updateEditionMetadata(edition); err != nil {
		return Edition{}, err
	}
	return edition, nil
}

func cardField(doc *goquery.Document, label string) string {
	var value string
	doc.Find("td.header").EachWithBreak(func(_ int, cell *goquery.Selection) bool {
		if strings.TrimSpace(cell.Text()) == label {
			value = strings.TrimSpace(cell.Parent().Find("td").Last().Text())
			return false
		}
		return true
	})
	return value
}
func cardBibliography(doc *goquery.Document) map[string]string {
	fields := map[string]string{"作品名": "作品名：", "作品名読み": "作品名読み：", "著者名": "著者名：", "文字遣い種別": "文字遣い種別：", "底本": "底本：", "出版社": "出版社：", "初版発行日": "初版発行日：", "入力に使用": "入力に使用：", "校正に使用": "校正に使用："}
	out := make(map[string]string)
	for key, label := range fields {
		if value := cardField(doc, label); value != "" {
			out[key] = value
		}
	}
	return out
}
func (s *Service) updateEditionMetadata(edition Edition) error {
	for _, unit := range edition.Units {
		if unit.Status == "asset_unavailable" {
			return nil
		}
	}
	encoded, err := json.MarshalIndent(edition, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(s.root, "editions", edition.ID, "edition.json"), encoded, 0600)
}

// ImportFile accepts only a regular file located below workspace/bookshelf.
func (s *Service) ImportFile(ctx context.Context, path string) (Edition, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Edition{}, err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return Edition{}, err
	}
	rel, err := filepath.Rel(s.root, resolved)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return Edition{}, fmt.Errorf("file must be inside bookshelf root: %w", ErrInvalid)
	}
	data, err := readBookFile(s.root, rel, 128<<20)
	if err != nil {
		return Edition{}, err
	}
	if err = ctx.Err(); err != nil {
		return Edition{}, err
	}
	ext := strings.ToLower(filepath.Ext(abs))
	kind := SourceKind(strings.TrimPrefix(ext, "."))
	fallbackTitle := strings.TrimSuffix(filepath.Base(abs), filepath.Ext(filepath.Base(abs)))
	if kind == "azw" || kind == "azw3" || kind == "kfx" || kind == "mobi" {
		return s.importBytes(ctx, SourceUnavailable, filepath.Base(abs), data, "", Work{Title: fallbackTitle}, "")
	}
	if kind != SourcePDF && kind != SourceEPUB {
		return Edition{}, fmt.Errorf("unsupported book type %q: %w", ext, ErrInvalid)
	}
	work := Work{Title: fallbackTitle}
	if kind == SourceEPUB {
		metadata, err := epubMetadata(data)
		if err != nil {
			return Edition{}, err
		}
		work.Title = first(metadata.Title, fallbackTitle)
		work.Author = metadata.Author
	}
	return s.importBytes(ctx, kind, filepath.Base(abs), data, "", work, "")
}

func (s *Service) importBytes(ctx context.Context, kind SourceKind, name string, data []byte, source string, work Work, sourceRef string) (Edition, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Edition{}, err
	}
	if len(data) == 0 {
		return Edition{}, fmt.Errorf("empty source")
	}
	digestBytes := sha256.Sum256(data)
	digest := hex.EncodeToString(digestBytes[:])
	id := digest[:24]
	if work.ID == "" {
		identity := strings.ToLower(strings.TrimSpace(work.Title)) + "\x00" + strings.ToLower(strings.TrimSpace(work.Author))
		workDigest := sha256.Sum256([]byte(identity))
		work.ID = hex.EncodeToString(workDigest[:12])
	}
	dir := filepath.Join(s.root, "editions", id)
	var cached Edition
	if metadata, readErr := os.ReadFile(filepath.Join(dir, "edition.json")); readErr == nil {
		if json.Unmarshal(metadata, &cached) == nil && cached.Digest == digest {
			return cached, nil
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return Edition{}, err
	}
	original := filepath.Join(dir, filepath.Base(name))
	if err := atomicWrite(original, data, 0600); err != nil {
		return Edition{}, err
	}
	e := Edition{Work: work, ID: id, Kind: kind, Digest: digest, OriginalPath: original, SourceURL: source}
	switch kind {
	case SourceAozora:
		units, err := aozoraUnits(data, id)
		if err != nil {
			return Edition{}, err
		}
		if sourceRef != StandardAozoraCardURL {
			if err := s.attachAozoraImages(ctx, data, source, dir, units); err != nil {
				return Edition{}, err
			}
		}
		units = chunkAozoraUnits(units, id)
		e.Units = units
		e.SourceNotes = []string{"Aozora Bunko card: " + sourceRef, "source HTML: " + source}
	case SourcePDF:
		units, err := renderPDF(ctx, original, dir)
		if err != nil {
			return Edition{}, err
		}
		e.Units = units
	case SourceEPUB:
		units, err := epubUnits(data, id, dir)
		if err != nil {
			return Edition{}, err
		}
		e.Units = units
	case SourceUnavailable:
		e.Availability = "body_unavailable"
		e.SourceNotes = []string{"本文未登録: Kindleの本文ファイルは取得できませんでした。正式なEPUBまたはPDFを配置すると読み込み可能です。"}
	}
	if len(e.Units) == 0 && e.Availability != "body_unavailable" {
		return Edition{}, fmt.Errorf("source contains no readable units")
	}
	for i := range e.Units {
		e.Units[i].EditionID = id
		e.Units[i].Index = i
	}
	for _, unit := range e.Units {
		if unit.Status == "asset_unavailable" {
			return e, nil
		}
	}
	meta, _ := json.MarshalIndent(e, "", "  ")
	if err := atomicWrite(filepath.Join(dir, "edition.json"), meta, 0600); err != nil {
		return Edition{}, err
	}
	return e, nil
}

func atomicWrite(filename string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(filename), ".bookshelf-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err = tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err = tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, filename)
}

func validAozoraRequest(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "www.aozora.gr.jp") || u.User != nil {
		return false
	}
	cleanPath := path.Clean(u.Path)
	return strings.HasPrefix(cleanPath, "/cards/") || strings.HasPrefix(cleanPath, "/gaiji/")
}

func (s *Service) fetch(ctx context.Context, raw string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	if !validAozoraRequest(req.URL) {
		return nil, ErrInvalid
	}
	client := *s.client
	if client.Timeout == 0 {
		client.Timeout = 45 * time.Second
	}
	client.CheckRedirect = func(next *http.Request, previous []*http.Request) error {
		if !validAozoraRequest(next.URL) || len(previous) >= 10 {
			return ErrInvalid
		}
		if s.client.CheckRedirect != nil {
			return s.client.CheckRedirect(next, previous)
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	requested, _ := url.Parse(raw)
	if resp.Request == nil || resp.Request.URL == nil || requested == nil || !strings.EqualFold(resp.Request.URL.Hostname(), requested.Hostname()) {
		return nil, fmt.Errorf("book source redirected to an unexpected host")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("fetch %s: %s", raw, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (32<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 32<<20 {
		return nil, fmt.Errorf("Aozora source exceeds 32 MiB limit")
	}
	return data, nil
}

func (s *Service) attachAozoraImages(ctx context.Context, document []byte, sourceURL, editionDir string, units []ReadingUnit) error {
	doc, err := parseHTML(document, "text/html")
	if err != nil {
		return err
	}
	var refs []string
	doc.Find(".main_text img[src]").Each(func(_ int, img *goquery.Selection) {
		src, _ := img.Attr("src")
		refs = append(refs, strings.TrimSpace(src))
	})
	imageIndex := 0
	for unitIndex := range units {
		for assetIndex := range units[unitIndex].Assets {
			if err := ctx.Err(); err != nil {
				return err
			}
			asset := &units[unitIndex].Assets[assetIndex]
			if imageIndex >= len(refs) {
				asset.Location = "missing source image"
				units[unitIndex].Status = "asset_unavailable"
				imageIndex++
				continue
			}
			reference := refs[imageIndex]
			imageIndex++
			parsed, err := url.Parse(reference)
			if err != nil {
				asset.Location = reference
				units[unitIndex].Status = "asset_unavailable"
				continue
			}
			base, err := url.Parse(sourceURL)
			if err != nil {
				return err
			}
			resolved := base.ResolveReference(parsed)
			if !validAozoraRequest(resolved) {
				asset.Location = reference
				units[unitIndex].Status = "asset_unavailable"
				continue
			}
			data, err := s.fetch(ctx, resolved.String())
			if err != nil {
				asset.Location = reference
				units[unitIndex].Status = "asset_unavailable"
				continue
			}
			if len(data) == 0 {
				units[unitIndex].Status = "asset_unavailable"
				continue
			}
			extension := strings.ToLower(filepath.Ext(resolved.Path))
			if extension != ".png" && extension != ".jpg" && extension != ".jpeg" && extension != ".gif" && extension != ".webp" {
				extension = ".img"
			}
			relative := filepath.ToSlash(filepath.Join("assets", fmt.Sprintf("aozora-%04d%s", imageIndex, extension)))
			destination := filepath.Join(editionDir, filepath.FromSlash(relative))
			if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
				return err
			}
			if err := atomicWrite(destination, data, 0600); err != nil {
				return err
			}
			asset.Path = relative
			asset.MIME = http.DetectContentType(data)
			asset.Location = reference
		}
	}
	return nil
}

func chunkAozoraUnits(source []ReadingUnit, editionID string) []ReadingUnit {
	const target, maximum = 1450, 1800
	var result []ReadingUnit
	var blocks []TextBlock
	var assets []Asset
	location, status := "", ""
	charCount := func(items []TextBlock) int { return utf8.RuneCountInString(joinBlocks(items)) }
	flush := func() {
		if len(blocks) == 0 && len(assets) == 0 && status == "" {
			return
		}
		index := len(result)
		payload, _ := json.Marshal(struct {
			Edition string
			Index   int
			Blocks  []TextBlock
			Assets  []Asset
		}{editionID, index, blocks, assets})
		digest := sha256.Sum256(payload)
		result = append(result, ReadingUnit{ID: hex.EncodeToString(digest[:10]), EditionID: editionID, Index: index, Location: first(location, fmt.Sprintf("本文・段落 %d", index+1)), Blocks: append([]TextBlock(nil), blocks...), Assets: append([]Asset(nil), assets...), ExtractedText: joinBlocks(blocks), Status: status})
		blocks = nil
		assets = nil
		location = ""
		status = ""
	}
	for _, unit := range source {
		if (unit.Status == "empty_spine_item" || unit.Status == "unsupported_spine_item") && charCount(unit.Blocks) == 0 && len(unit.Assets) == 0 {
			flush()
			index := len(result)
			payload, _ := json.Marshal(struct {
				Edition          string
				Index            int
				Location, Status string
			}{editionID, index, unit.Location, unit.Status})
			digest := sha256.Sum256(payload)
			result = append(result, ReadingUnit{ID: hex.EncodeToString(digest[:10]), EditionID: editionID, Index: index, Location: unit.Location, Status: unit.Status})
			continue
		}
		parts := splitLongAozoraBlocks(unit.Blocks, maximum)
		for partIndex, part := range parts {
			current, next := charCount(blocks), charCount(part)
			if len(blocks) > 0 && current+next > maximum {
				flush()
			}
			if location == "" {
				location = unit.Location
			}
			blocks = append(blocks, part...)
			if partIndex == 0 {
				assets = append(assets, unit.Assets...)
				if unit.Status != "" && unit.Status != "available" {
					status = unit.Status
				}
			}
			if charCount(blocks) >= target {
				flush()
			}
		}
	}
	flush()
	for index := range result {
		result[index].Index = index
		for assetIndex := range result[index].Assets {
			result[index].Assets[assetIndex].ID = fmt.Sprintf("unit-%d-image-%d", index+1, assetIndex+1)
		}
	}
	return result
}

func splitLongAozoraBlocks(blocks []TextBlock, limit int) [][]TextBlock {
	var parts [][]TextBlock
	current := []TextBlock{}
	count := func(items []TextBlock) int { return utf8.RuneCountInString(joinBlocks(items)) }
	flush := func() {
		if len(current) > 0 {
			parts = append(parts, current)
			current = nil
		}
	}
	for _, block := range blocks {
		runes := []rune(block.Text)
		if len(runes) <= limit {
			if len(current) > 0 && count(current)+1+len(runes) > limit {
				flush()
			}
			current = append(current, block)
			continue
		}
		for len(runes) > 0 {
			take := limit
			if len(runes) > limit {
				for index := limit; index > limit/2; index-- {
					switch runes[index-1] {
					case '。', '！', '？', '!', '?':
						take = index
						index = limit / 2
					}
				}
			}
			segment := string(runes[:take])
			if len(current) > 0 && count(current)+1+take > limit {
				flush()
			}
			current = append(current, TextBlock{Kind: block.Kind, Text: segment, Ruby: block.Ruby})
			flush()
			runes = runes[take:]
		}
	}
	if len(current) > 0 {
		parts = append(parts, current)
	}
	if len(parts) == 0 {
		return [][]TextBlock{blocks}
	}
	return parts
}

// ImportFolder enumerates files in stable order and imports supported formats.
func (s *Service) ImportFolder(ctx context.Context) ([]Edition, error) {
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, e := range entries {
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if !e.IsDir() && (ext == ".pdf" || ext == ".epub" || ext == ".aozora" || ext == ".azw" || ext == ".azw3" || ext == ".kfx" || ext == ".mobi") {
			paths = append(paths, filepath.Join(s.root, e.Name()))
		}
	}
	sort.Strings(paths)
	out := make([]Edition, 0, len(paths))
	var importErrors []error
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var ed Edition
		if strings.EqualFold(filepath.Ext(p), ".aozora") {
			ed, err = s.importAozoraRegistration(ctx, p)
		} else {
			ed, err = s.ImportFile(ctx, p)
		}
		if err != nil {
			if recordErr := s.updateImportIssue(p, err); recordErr != nil {
				importErrors = append(importErrors, recordErr)
			}
			continue
		}
		if clearErr := s.clearImportIssue(p); clearErr != nil {
			importErrors = append(importErrors, clearErr)
		}
		out = append(out, ed)
	}
	return out, errors.Join(importErrors...)
}

func (s *Service) issuePath() string { return filepath.Join(s.root, "import_issues.json") }
func (s *Service) ImportIssues(ctx context.Context) ([]ImportIssue, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.loadImportIssues()
}
func (s *Service) updateImportIssue(name string, cause error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	issues, err := s.loadImportIssues()
	if err != nil {
		return err
	}
	found := false
	for index := range issues {
		if issues[index].Path == filepath.Base(name) {
			issues[index].Message = cause.Error()
			issues[index].At = time.Now().UTC()
			found = true
			break
		}
	}
	if !found {
		issues = append(issues, ImportIssue{Path: filepath.Base(name), Message: cause.Error(), At: time.Now().UTC()})
	}
	data, err := json.MarshalIndent(issues, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(s.issuePath(), data, 0600)
}
func (s *Service) clearImportIssue(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	issues, err := s.loadImportIssues()
	if err != nil {
		return err
	}
	remaining := make([]ImportIssue, 0, len(issues))
	for _, issue := range issues {
		if issue.Path != filepath.Base(name) {
			remaining = append(remaining, issue)
		}
	}
	data, err := json.MarshalIndent(remaining, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(s.issuePath(), data, 0600)
}
func (s *Service) loadImportIssues() ([]ImportIssue, error) {
	data, err := os.ReadFile(s.issuePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var issues []ImportIssue
	if err = json.Unmarshal(data, &issues); err != nil {
		return nil, fmt.Errorf("decode import issue registry: %w", err)
	}
	return issues, nil
}

func (s *Service) importAozoraRegistration(ctx context.Context, registrationPath string) (Edition, error) {
	data, err := readBookFile(s.root, filepath.Base(registrationPath), 8192)
	if err != nil {
		return Edition{}, err
	}
	cardURL := strings.TrimSpace(string(data))
	if strings.ContainsAny(cardURL, "\r\n") {
		return Edition{}, fmt.Errorf(".aozora file must contain one URL")
	}
	u, err := url.Parse(cardURL)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "www.aozora.gr.jp") || !strings.HasPrefix(u.Path, "/cards/") {
		return Edition{}, fmt.Errorf("invalid Aozora card URL: %w", ErrInvalid)
	}
	key := sha256.Sum256([]byte(cardURL))
	cachePath := filepath.Join(s.root, "card-cache", hex.EncodeToString(key[:])+".json")
	if cached, readErr := os.ReadFile(cachePath); readErr == nil {
		var edition Edition
		if json.Unmarshal(cached, &edition) == nil && edition.Digest != "" {
			return edition, nil
		}
	}
	edition, err := s.ImportAozoraCard(ctx, cardURL)
	if err != nil {
		return Edition{}, err
	}
	if err = os.MkdirAll(filepath.Dir(cachePath), 0700); err != nil {
		return Edition{}, err
	}
	encoded, err := json.Marshal(edition)
	if err != nil {
		return Edition{}, err
	}
	for _, unit := range edition.Units {
		if unit.Status == "asset_unavailable" {
			return edition, nil
		}
	}
	if err = os.WriteFile(cachePath, encoded, 0600); err != nil {
		return Edition{}, err
	}
	return edition, nil
}

// Refresh imports supported files at the root of the bookshelf and registers
// them for the requested reader. Files removed from the root remain in the
// catalog because they may still own progress or reflections.
func (s *Service) Refresh(ctx context.Context, readerID string) ([]Edition, error) {
	if strings.TrimSpace(readerID) == "" {
		return nil, ErrInvalid
	}
	editions, importErr := s.ImportFolder(ctx)
	var registerErrors []error
	for _, edition := range editions {
		if err := s.RegisterEdition(ctx, readerID, edition); err != nil {
			registerErrors = append(registerErrors, err)
		}
	}
	return editions, errors.Join(append([]error{importErr}, registerErrors...)...)
}

func (s *Service) statePath() string { return filepath.Join(s.root, s.progressName) }
func (s *Service) load() (progressFile, error) {
	var p progressFile
	b, e := os.ReadFile(s.statePath())
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return p, e
	}
	if e == nil {
		if err := json.Unmarshal(b, &p); err != nil {
			return p, fmt.Errorf("decode bookshelf progress: %w", err)
		}
	}
	if p.States == nil {
		p.States = map[string]ReadingState{}
	}
	if p.Commits == nil {
		p.Commits = map[string]CommitRequest{}
	}
	return p, nil
}
func (s *Service) save(p progressFile) error {
	b, e := json.MarshalIndent(p, "", "  ")
	if e != nil {
		return e
	}
	return atomicWrite(s.statePath(), b, 0600)
}
func stateKey(reader, edition string) string { return reader + "\x00" + edition }

// List returns this reader's edition states. Import is shared; progress is not.
func (s *Service) List(ctx context.Context, readerID string) ([]ReadingState, error) {
	if strings.TrimSpace(readerID) == "" {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.load()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(s.root, "editions"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	seen := map[string]bool{}
	var out []ReadingState
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		metadata, err := os.ReadFile(filepath.Join(s.root, "editions", entry.Name(), "edition.json"))
		if err != nil {
			continue
		}
		var edition Edition
		if err = json.Unmarshal(metadata, &edition); err != nil {
			continue
		}
		key := stateKey(readerID, edition.ID)
		if state, ok := p.States[key]; ok {
			out = append(out, state)
		} else {
			out = append(out, ReadingState{ReaderID: readerID, Edition: edition, Status: "unread"})
		}
		seen[edition.ID] = true
	}
	for _, state := range p.States {
		if state.ReaderID == readerID && !seen[state.Edition.ID] {
			out = append(out, state)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].Edition.Availability == "body_unavailable" || len(out[i].Edition.Units) == 0 {
			out[i].Status = "unread"
			continue
		}
		if out[i].Status == "interrupted" {
			continue
		}
		if out[i].Cursor >= len(out[i].Edition.Units) {
			out[i].Status = "completed"
		} else if out[i].Cursor > 0 && out[i].Status == "unread" {
			out[i].Status = "reading"
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Edition.Work.Title < out[j].Edition.Work.Title })
	return out, nil
}

// GetNext is a read-only lookup; only Commit advances the reader's cursor.
func (s *Service) GetNext(ctx context.Context, readerID string, edition Edition) (ReadingUnit, error) {
	if err := ctx.Err(); err != nil {
		return ReadingUnit{}, err
	}
	if readerID == "" || edition.ID == "" {
		return ReadingUnit{}, ErrInvalid
	}
	if edition.Availability == "body_unavailable" {
		return ReadingUnit{}, ErrBodyUnavailable
	}
	if len(edition.Units) == 0 {
		return ReadingUnit{}, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.load()
	if err != nil {
		return ReadingUnit{}, err
	}
	st, ok := p.States[stateKey(readerID, edition.ID)]
	if !ok {
		st = ReadingState{ReaderID: readerID, Edition: edition, Status: "unread"}
	}
	if edition.Availability == "body_unavailable" {
		return ReadingUnit{}, ErrBodyUnavailable
	}
	if st.Cursor >= len(edition.Units) {
		return ReadingUnit{}, io.EOF
	}
	return edition.Units[st.Cursor], nil
}

// Commit is idempotent by reader/edition/task/key and advances exactly one unit.
func (s *Service) Commit(ctx context.Context, r CommitRequest) (CommitResult, error) {
	if err := ctx.Err(); err != nil {
		return CommitResult{}, err
	}
	if r.ReaderID == "" || r.EditionID == "" || r.UnitID == "" || r.TaskID == "" || r.IdempotencyKey == "" {
		return CommitResult{}, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.load()
	if err != nil {
		return CommitResult{}, err
	}
	ck := stateKey(r.ReaderID, r.EditionID) + "\x00" + r.UnitID
	if old, ok := p.Commits[ck]; ok {
		if old.Reflection != r.Reflection {
			return CommitResult{}, ErrIdempotencyConflict
		}
		return CommitResult{State: p.States[stateKey(r.ReaderID, r.EditionID)], Duplicate: true}, nil
	}
	sk := stateKey(r.ReaderID, r.EditionID)
	st, ok := p.States[sk]
	if !ok {
		return CommitResult{}, fmt.Errorf("edition state missing; call RegisterEdition first")
	}
	if st.Cursor >= len(st.Edition.Units) || st.Edition.Units[st.Cursor].ID != r.UnitID {
		return CommitResult{}, fmt.Errorf("unit is not current checkpoint")
	}
	if st.Edition.Units[st.Cursor].Status == "asset_unavailable" || st.Edition.Units[st.Cursor].Status == "unsupported_spine_item" {
		return CommitResult{}, ErrAssetUnavailable
	}
	st.FailureReason = ""
	st.Cursor++
	if st.Cursor == len(st.Edition.Units) {
		st.Status = "completed"
	} else {
		st.Status = "reading"
	}
	p.States[sk] = st
	p.Commits[ck] = r
	if err := s.save(p); err != nil {
		return CommitResult{}, err
	}
	return CommitResult{State: st}, nil
}

// RegisterEdition makes an imported edition available to a reader without sharing progress.
func (s *Service) RegisterEdition(ctx context.Context, readerID string, e Edition) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if readerID == "" || e.ID == "" || (len(e.Units) == 0 && e.Availability != "body_unavailable") {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.load()
	if err != nil {
		return err
	}
	k := stateKey(readerID, e.ID)
	if existing, ok := p.States[k]; !ok {
		p.States[k] = ReadingState{ReaderID: readerID, Edition: e, Status: "unread"}
	} else {
		existing.Edition = e
		if existing.Cursor == 0 && existing.Status == "" {
			existing.Status = "unread"
		}
		p.States[k] = existing
	}
	return s.save(p)
}

func (s *Service) Reflections(ctx context.Context, readerID, editionID string) ([]Reflection, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.load()
	if err != nil {
		return nil, err
	}
	st, ok := p.States[stateKey(readerID, editionID)]
	if !ok {
		return nil, nil
	}
	return append([]Reflection(nil), st.Reflections...), nil
}

// RecordReflection saves memory output before Commit advances a checkpoint.
func (s *Service) RecordReflection(ctx context.Context, readerID, editionID, unitID, taskID, text string, figureObservation ...string) (Reflection, error) {
	if err := ctx.Err(); err != nil {
		return Reflection{}, err
	}
	if readerID == "" || editionID == "" || unitID == "" || taskID == "" {
		return Reflection{}, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.load()
	if err != nil {
		return Reflection{}, err
	}
	key := stateKey(readerID, editionID)
	state, ok := p.States[key]
	if !ok {
		return Reflection{}, fmt.Errorf("edition state missing")
	}
	if len(figureObservation) > 1 {
		return Reflection{}, ErrInvalid
	}
	figureText := ""
	if len(figureObservation) == 1 {
		figureText = figureObservation[0]
	}
	for _, saved := range state.Reflections {
		if saved.UnitID == unitID {
			if saved.Text != text || saved.FigureObservation != figureText {
				return Reflection{}, ErrIdempotencyConflict
			}
			return saved, nil
		}
	}
	if state.Cursor >= len(state.Edition.Units) || state.Edition.Units[state.Cursor].ID != unitID {
		return Reflection{}, fmt.Errorf("reflection unit is not current checkpoint")
	}
	reflection := Reflection{TaskID: taskID, UnitID: unitID, Text: text, Source: "reader", CreatedAt: time.Now().UTC(), FigureObservation: figureText}
	state.Reflections = append(state.Reflections, reflection)
	p.States[key] = state
	if err := s.save(p); err != nil {
		return Reflection{}, err
	}
	return reflection, nil
}

// ReadAsset reads an edition-relative asset with a caller supplied upper bound.
func (s *Service) ReadAsset(ctx context.Context, editionID, assetPath string, maxBytes int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if editionID == "" || assetPath == "" || maxBytes <= 0 {
		return nil, ErrInvalid
	}
	if !filepath.IsLocal(editionID) || editionID == "." || filepath.Base(editionID) != editionID || !filepath.IsLocal(assetPath) {
		return nil, ErrInvalid
	}
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	edition, err := root.OpenRoot(filepath.Join("editions", editionID))
	if err != nil {
		return nil, err
	}
	defer edition.Close()
	return readBookRootFile(edition, assetPath, maxBytes)
}

func parseHTML(data []byte, contentType string) (*goquery.Document, error) {
	r, e := charset.NewReader(strings.NewReader(string(data)), contentType)
	if e != nil {
		r = strings.NewReader(string(data))
	}
	return goquery.NewDocumentFromReader(r)
}
func aozoraUnits(data []byte, editionID string) ([]ReadingUnit, error) {
	doc, err := parseHTML(data, "text/html")
	if err != nil {
		return nil, err
	}
	main := doc.Find(".main_text")
	if main.Length() != 1 {
		return nil, fmt.Errorf("Aozora main_text must appear exactly once")
	}
	var units []ReadingUnit
	var blocks []TextBlock
	var location string
	var pendingAssets []Asset
	flush := func() {
		if len(blocks) == 0 {
			return
		}
		idx := len(units)
		raw, _ := json.Marshal(struct {
			EditionID string
			Index     int
			Blocks    []TextBlock
		}{editionID, idx, blocks})
		sum := sha256.Sum256(raw)
		unitAssets := append([]Asset(nil), pendingAssets...)
		pendingAssets = nil
		units = append(units, ReadingUnit{ID: hex.EncodeToString(sum[:10]), Index: idx, Location: location, Blocks: append([]TextBlock(nil), blocks...), Assets: unitAssets, ExtractedText: joinBlocks(blocks)})
		blocks = nil
	}
	var walk func(*htmlnode.Node)
	walk = func(n *htmlnode.Node) {
		if n == nil {
			return
		}
		if n.Type == htmlnode.ElementNode {
			switch strings.ToLower(n.Data) {
			case "h1", "h2", "h3":
				flush()
				location = nodeText(n)
				blocks = append(blocks, TextBlock{Kind: "heading", Text: location})
				return
			case "p", "div":
				if len(blocks) > 0 && len(nodeText(n)) > 0 {
					flush()
				}
			case "rt", "rp":
				return
			case "ruby":
				base := rubyPartText(n, "rb")
				reading := rubyPartText(n, "rt")
				if base == "" {
					base = rubyPartText(n, "")
				}
				if base != "" {
					blocks = append(blocks, TextBlock{Kind: "ruby", Text: base, Ruby: reading})
				}
				return
			case "img":
				alt := attribute(n, "alt")
				source := attribute(n, "src")
				blocks = append(blocks, TextBlock{Kind: "image_reference", Text: first(alt, source, "図版")})
				pendingAssets = append(pendingAssets, Asset{ID: fmt.Sprintf("aozora-image-%d", len(units)+1), Location: source})
				return
			}
		}
		if n.Type == htmlnode.TextNode {
			v := strings.TrimSpace(n.Data)
			if v != "" {
				blocks = append(blocks, TextBlock{Kind: "text", Text: v})
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.Type == htmlnode.ElementNode && n.Data == "br" {
			blocks = append(blocks, TextBlock{Kind: "line_break", Text: "\n"})
		}
		if n.Type == htmlnode.ElementNode && n.Data == "p" {
			blocks = append(blocks, TextBlock{Kind: "paragraph_break", Text: "\n\n"})
			flush()
		}
	}
	walk(main.Nodes[0])
	flush()
	for i := range units {
		units[i].Location = first(units[i].Location, fmt.Sprintf("本文・段落 %d", i+1))
	}
	if len(units) == 0 {
		return nil, fmt.Errorf("empty Aozora text")
	}
	return units, nil
}
func rubyPartText(node *htmlnode.Node, tag string) string {
	var result strings.Builder
	var visit func(*htmlnode.Node)
	visit = func(current *htmlnode.Node) {
		if tag != "" && current != node && current.Type == htmlnode.ElementNode && current.Data == tag {
			result.WriteString(rubyRawText(current))
			return
		}
		if current.Type == htmlnode.ElementNode && (current.Data == "rt" || current.Data == "rp") {
			return
		}
		if tag == "" && current.Type == htmlnode.TextNode {
			result.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(node)
	return clean(result.String())
}
func rubyRawText(node *htmlnode.Node) string {
	var result strings.Builder
	var walk func(*htmlnode.Node)
	walk = func(current *htmlnode.Node) {
		if current != node && current.Type == htmlnode.ElementNode && (current.Data == "rt" || current.Data == "rp") {
			return
		}
		if current.Type == htmlnode.TextNode {
			result.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return clean(result.String())
}
func attribute(node *htmlnode.Node, key string) string {
	for _, attr := range node.Attr {
		if strings.EqualFold(attr.Key, key) {
			return strings.TrimSpace(attr.Val)
		}
	}
	return ""
}
func nodeText(n *htmlnode.Node) string {
	var b strings.Builder
	var f func(*htmlnode.Node)
	f = func(x *htmlnode.Node) {
		if x.Type == htmlnode.TextNode {
			b.WriteString(x.Data)
		}
		if x.Type == htmlnode.ElementNode && (x.Data == "rt" || x.Data == "rp") {
			return
		}
		for c := x.FirstChild; c != nil; c = c.NextSibling {
			f(c)
		}
	}
	f(n)
	return clean(b.String())
}
func joinBlocks(b []TextBlock) string {
	var output strings.Builder
	previous := ""
	for _, block := range b {
		if block.Text == "" {
			continue
		}
		switch block.Kind {
		case "paragraph_break":
			output.WriteString("\n\n")
		case "line_break":
			output.WriteString("\n")
		default:
			if block.Kind == "heading" && output.Len() > 0 {
				output.WriteString("\n\n")
			} else if previous == "heading" {
				output.WriteByte('\n')
			}
			output.WriteString(block.Text)
		}
		previous = block.Kind
	}
	return strings.TrimSpace(output.String())
}
func first(v ...string) string {
	for _, x := range v {
		if strings.TrimSpace(x) != "" {
			return strings.TrimSpace(x)
		}
	}
	return ""
}
func clean(v string) string { return strings.Join(strings.Fields(v), " ") }
func normalizeInlineText(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	normalized := strings.Join(strings.Fields(trimmed), " ")
	if unicode.IsSpace([]rune(value)[0]) {
		normalized = " " + normalized
	}
	last := []rune(value)
	if unicode.IsSpace(last[len(last)-1]) {
		normalized += " "
	}
	return normalized
}

func renderPDF(ctx context.Context, original, editionDir string) ([]ReadingUnit, error) {
	if runtime.GOOS == "linux" {
		return renderPDFPoppler(ctx, original, editionDir)
	}
	if runtime.GOOS != "darwin" {
		return nil, fmt.Errorf("PDF rendering unsupported OS %q", runtime.GOOS)
	}
	swift, err := exec.LookPath("swift")
	if err != nil {
		return nil, fmt.Errorf("PDFKit renderer requires swift: %w", err)
	}
	workDir, err := os.MkdirTemp("", "bookshelf-pdfkit-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(workDir)
	script := filepath.Join(workDir, "render.swift")
	if err = os.WriteFile(script, pdfKitRenderer, 0600); err != nil {
		return nil, err
	}
	outDir := filepath.Join(editionDir, "pages")
	if err = os.MkdirAll(outDir, 0700); err != nil {
		return nil, err
	}
	renderCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(renderCtx, swift, script, original, outDir)
	output, err := cmd.CombinedOutput()
	if err != nil {
		if renderCtx.Err() != nil {
			return nil, fmt.Errorf("PDFKit render: %w", renderCtx.Err())
		}
		if len(output) > 4096 {
			output = output[:4096]
		}
		return nil, fmt.Errorf("PDFKit render failed: %w: %s", err, strings.TrimSpace(string(output)))
	}
	var units []ReadingUnit
	for i := 1; i <= 5000; i++ {
		stem := fmt.Sprintf("page-%05d", i)
		imagePath := filepath.Join(outDir, stem+".png")
		info, err := os.Stat(imagePath)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return nil, err
		}
		if info.Size() > 24<<20 {
			return nil, fmt.Errorf("rendered PDF page image exceeds limit: %s", stem)
		}
		textBytes, readErr := os.ReadFile(filepath.Join(outDir, stem+".txt"))
		if readErr != nil {
			return nil, readErr
		}
		text := strings.TrimSpace(string(textBytes))
		status := "image_only"
		if text != "" {
			status = "text_and_image"
		}
		units = append(units, ReadingUnit{ID: fmt.Sprintf("page-%d", i), Location: fmt.Sprintf("PDF page %d", i), Blocks: []TextBlock{{Kind: "page_text", Text: text}}, Assets: []Asset{{ID: fmt.Sprintf("page-%d-image", i), MIME: "image/png", Path: filepath.ToSlash(filepath.Join("pages", stem+".png")), Location: fmt.Sprintf("page %d", i)}}, ExtractedText: text, Status: status})
	}
	if len(units) == 0 {
		return nil, fmt.Errorf("PDF renderer returned no page images")
	}
	return units, nil
}

func renderPDFPoppler(ctx context.Context, original, editionDir string) ([]ReadingUnit, error) {
	pdfinfo, err := exec.LookPath("pdfinfo")
	if err != nil {
		return nil, fmt.Errorf("PDF rendering requires Poppler pdfinfo: %w", err)
	}
	pdftotext, err := exec.LookPath("pdftotext")
	if err != nil {
		return nil, fmt.Errorf("PDF rendering requires Poppler pdftotext: %w", err)
	}
	pdftoppm, err := exec.LookPath("pdftoppm")
	if err != nil {
		return nil, fmt.Errorf("PDF rendering requires Poppler pdftoppm: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	info, err := runBoundedCommand(ctx, 1<<20, pdfinfo, original)
	if err != nil {
		return nil, fmt.Errorf("pdfinfo: %w", err)
	}
	pageCount := 0
	for _, line := range strings.Split(string(info), "\n") {
		if strings.HasPrefix(line, "Pages:") {
			_, _ = fmt.Sscanf(strings.TrimSpace(strings.TrimPrefix(line, "Pages:")), "%d", &pageCount)
			break
		}
	}
	if pageCount < 1 || pageCount > 5000 {
		return nil, fmt.Errorf("invalid PDF page count %d", pageCount)
	}
	outDir := filepath.Join(editionDir, "pages")
	if err = os.MkdirAll(outDir, 0700); err != nil {
		return nil, err
	}
	units := make([]ReadingUnit, 0, pageCount)
	for page := 1; page <= pageCount; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		stem := fmt.Sprintf("page-%05d", page)
		prefix := filepath.Join(outDir, stem)
		textOutput, err := runBoundedCommand(ctx, 8<<20, pdftotext, "-f", strconv.Itoa(page), "-l", strconv.Itoa(page), "-layout", original, "-")
		if err != nil {
			return nil, fmt.Errorf("pdftotext page %d: %w", page, err)
		}
		output, err := runBoundedCommand(ctx, 1<<20, pdftoppm, "-f", strconv.Itoa(page), "-l", strconv.Itoa(page), "-singlefile", "-png", "-r", "120", original, prefix)
		if err != nil {
			return nil, fmt.Errorf("pdftoppm page %d: %w: %s", page, err, strings.TrimSpace(string(output)))
		}
		imagePath := prefix + ".png"
		stat, err := os.Stat(imagePath)
		if err != nil {
			return nil, err
		}
		if stat.Size() > 24<<20 {
			return nil, fmt.Errorf("rendered page %d exceeds image size limit", page)
		}
		text := strings.TrimSpace(string(textOutput))
		state := "image_only"
		if text != "" {
			state = "text_and_image"
		}
		units = append(units, ReadingUnit{ID: fmt.Sprintf("page-%d", page), Location: fmt.Sprintf("PDF page %d", page), Blocks: []TextBlock{{Kind: "page_text", Text: text}}, Assets: []Asset{{ID: fmt.Sprintf("page-%d-image", page), MIME: "image/png", Path: filepath.ToSlash(filepath.Join("pages", stem+".png")), Location: fmt.Sprintf("page %d", page)}}, ExtractedText: text, Status: state})
	}
	return units, nil
}

type boundedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		return 0, fmt.Errorf("command output exceeds %d bytes", b.limit)
	}
	return b.Buffer.Write(p)
}
func runBoundedCommand(ctx context.Context, limit int, executable string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, executable, args...)
	stdout := &boundedBuffer{limit: limit}
	stderr := &boundedBuffer{limit: limit}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s: %w: %s", filepath.Base(executable), err, strings.TrimSpace(stderr.String()))
	}
	return append([]byte(nil), stdout.Bytes()...), nil
}

func epubUnits(data []byte, id, dir string) ([]ReadingUnit, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("read EPUB: %w", err)
	}
	ordered, err := epubSpine(zr)
	if err != nil {
		return nil, err
	}
	var rawUnits []ReadingUnit
	for _, f := range ordered {
		ext := strings.ToLower(filepath.Ext(f.Name))
		if ext != ".xhtml" && ext != ".html" && ext != ".htm" {
			index := len(rawUnits)
			rawUnits = append(rawUnits, ReadingUnit{ID: fmt.Sprintf("spine-%d", index+1), Index: index, Location: f.Name, Status: "unsupported_spine_item"})
			continue
		}
		r, e := f.Open()
		if e != nil {
			return nil, e
		}
		b, e := io.ReadAll(io.LimitReader(r, (16<<20)+1))
		_ = r.Close()
		if e != nil {
			return nil, e
		}
		if len(b) > 16<<20 {
			return nil, fmt.Errorf("EPUB spine item exceeds 16 MiB: %s", f.Name)
		}
		doc, e := parseHTML(b, "text/html")
		if e != nil {
			return nil, fmt.Errorf("parse EPUB spine item %s: %w", f.Name, e)
		}
		doc.Find("script,style,nav").Remove()
		spineUnits, err := epubSpineUnits(zr, f.Name, dir, len(rawUnits), doc)
		if err != nil {
			return nil, err
		}
		rawUnits = append(rawUnits, spineUnits...)
	}
	if len(rawUnits) == 0 {
		return nil, fmt.Errorf("EPUB has no XHTML spine documents")
	}
	return chunkAozoraUnits(rawUnits, id), nil
}

func epubMetadata(data []byte) (Work, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return Work{}, err
	}
	files := make(map[string]*zip.File, len(zr.File))
	for _, file := range zr.File {
		files[path.Clean(file.Name)] = file
	}
	container := files["META-INF/container.xml"]
	if container == nil {
		return Work{}, nil
	}
	containerReader, err := container.Open()
	if err != nil {
		return Work{}, err
	}
	containerBytes, err := io.ReadAll(io.LimitReader(containerReader, (1<<20)+1))
	_ = containerReader.Close()
	if err != nil {
		return Work{}, err
	}
	if len(containerBytes) > 1<<20 {
		return Work{}, fmt.Errorf("EPUB container.xml exceeds 1 MiB")
	}
	var containerDocument struct {
		Rootfiles []struct {
			FullPath string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err = xml.Unmarshal(containerBytes, &containerDocument); err != nil {
		return Work{}, fmt.Errorf("parse EPUB container: %w", err)
	}
	if len(containerDocument.Rootfiles) == 0 {
		return Work{}, nil
	}
	opf := files[path.Clean(containerDocument.Rootfiles[0].FullPath)]
	if opf == nil {
		return Work{}, nil
	}
	opfReader, err := opf.Open()
	if err != nil {
		return Work{}, err
	}
	opfBytes, err := io.ReadAll(io.LimitReader(opfReader, (4<<20)+1))
	_ = opfReader.Close()
	if err != nil {
		return Work{}, err
	}
	if len(opfBytes) > 4<<20 {
		return Work{}, fmt.Errorf("EPUB OPF exceeds 4 MiB")
	}
	var packageDocument struct {
		Metadata struct {
			Titles   []string `xml:"title"`
			Creators []string `xml:"creator"`
		} `xml:"metadata"`
	}
	if err = xml.Unmarshal(opfBytes, &packageDocument); err != nil {
		return Work{}, fmt.Errorf("parse EPUB metadata: %w", err)
	}
	return Work{Title: clean(first(packageDocument.Metadata.Titles...)), Author: clean(first(packageDocument.Metadata.Creators...))}, nil
}

func epubSpineUnits(zr *zip.Reader, spinePath, editionDir string, baseIndex int, doc *goquery.Document) ([]ReadingUnit, error) {
	var output []ReadingUnit
	var blocks []TextBlock
	var assets []Asset
	status := ""
	textLength := 0
	flush := func() {
		if len(blocks) == 0 && len(assets) == 0 && status == "" {
			return
		}
		output = append(output, ReadingUnit{ID: fmt.Sprintf("spine-%d-part-%d", baseIndex+1, len(output)+1), Index: len(output), Location: spinePath, Blocks: append([]TextBlock(nil), blocks...), Assets: append([]Asset(nil), assets...), ExtractedText: joinBlocks(blocks), Status: status})
		blocks = nil
		assets = nil
		status = ""
		textLength = 0
	}
	var walk func(*htmlnode.Node) error
	walk = func(node *htmlnode.Node) error {
		if node == nil {
			return nil
		}
		if node.Type == htmlnode.TextNode {
			value := normalizeInlineText(node.Data)
			if value != "" {
				runes := []rune(value)
				for len(runes) > 0 {
					room := 1800 - textLength
					if room <= 0 {
						flush()
						room = 1800
					}
					take := len(runes)
					if take > room {
						take = room
					}
					chunk := string(runes[:take])
					blocks = append(blocks, TextBlock{Kind: "text", Text: chunk})
					textLength += take
					runes = runes[take:]
					if textLength >= 1450 {
						flush()
					}
				}
			}
			return nil
		}
		if node.Type == htmlnode.ElementNode {
			switch strings.ToLower(node.Data) {
			case "script", "style", "nav", "rt", "rp":
				return nil
			case "h1", "h2", "h3", "h4":
				flush()
				heading := nodeText(node)
				blocks = append(blocks, TextBlock{Kind: "heading", Text: heading})
				textLength += utf8.RuneCountInString(heading)
				return nil
			case "ruby":
				base := rubyPartText(node, "rb")
				reading := rubyPartText(node, "rt")
				if base == "" {
					base = rubyPartText(node, "")
				}
				blocks = append(blocks, TextBlock{Kind: "ruby", Text: base, Ruby: reading})
				textLength += utf8.RuneCountInString(base)
				return nil
			case "img", "image":
				src := epubImageSource(node)
				alt := attribute(node, "alt")
				asset, err := readEPUBImage(zr, spinePath, editionDir, baseIndex, len(assets), src)
				if err != nil {
					return err
				}
				assets = append(assets, asset)
				if asset.Path == "" {
					status = "asset_unavailable"
				}
				blocks = append(blocks, TextBlock{Kind: "image_reference", Text: first(alt, src, "EPUB figure")})
				return nil
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if err := walk(child); err != nil {
				return err
			}
		}
		if node.Type == htmlnode.ElementNode {
			switch strings.ToLower(node.Data) {
			case "p", "figure", "section":
				blocks = append(blocks, TextBlock{Kind: "paragraph_break", Text: "\n\n"})
				flush()
			case "br":
				blocks = append(blocks, TextBlock{Kind: "line_break", Text: "\n"})
			}
		}
		return nil
	}
	if body := doc.Find("body").First(); body.Length() > 0 {
		for _, node := range body.Nodes {
			if err := walk(node); err != nil {
				return nil, err
			}
		}
	} else {
		for _, node := range doc.Selection.Nodes {
			if err := walk(node); err != nil {
				return nil, err
			}
		}
	}
	flush()
	if len(output) == 0 {
		return []ReadingUnit{{ID: fmt.Sprintf("spine-%d-empty", baseIndex+1), Location: spinePath, Blocks: []TextBlock{{Kind: "paragraph", Text: ""}}, Status: "empty_spine_item"}}, nil
	}
	return output, nil
}

func epubImageSource(node *htmlnode.Node) string {
	if src := attribute(node, "src"); src != "" {
		return src
	}
	if href := attribute(node, "href"); href != "" {
		return href
	}
	return attribute(node, "xlink:href")
}

func readEPUBImage(zr *zip.Reader, documentPath, editionDir string, spineIndex, assetIndex int, src string) (Asset, error) {
	asset := Asset{ID: fmt.Sprintf("epub-spine-%d-image-%d", spineIndex+1, assetIndex+1), Location: src}
	parsed, err := url.Parse(src)
	if err != nil || parsed.IsAbs() || parsed.Host != "" {
		return asset, nil
	}
	zipPath := path.Clean(path.Join(path.Dir(documentPath), parsed.Path))
	if zipPath == ".." || strings.HasPrefix(zipPath, "../") {
		return asset, nil
	}
	var entry *zip.File
	for _, candidate := range zr.File {
		if path.Clean(candidate.Name) == zipPath {
			entry = candidate
			break
		}
	}
	if entry == nil {
		return asset, nil
	}
	reader, err := entry.Open()
	if err != nil {
		return asset, err
	}
	data, err := io.ReadAll(io.LimitReader(reader, (16<<20)+1))
	_ = reader.Close()
	if err != nil {
		return asset, err
	}
	if len(data) > 16<<20 {
		return asset, fmt.Errorf("EPUB image exceeds 16 MiB: %s", zipPath)
	}
	digest := sha256.Sum256([]byte(zipPath))
	relative := filepath.ToSlash(filepath.Join("assets", fmt.Sprintf("epub-%04d-%s-%s", spineIndex+1, hex.EncodeToString(digest[:6]), filepath.Base(zipPath))))
	target := filepath.Join(editionDir, filepath.FromSlash(relative))
	if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return asset, err
	}
	if err = atomicWrite(target, data, 0600); err != nil {
		return asset, err
	}
	asset.Path = relative
	asset.MIME = http.DetectContentType(data)
	if strings.EqualFold(filepath.Ext(zipPath), ".svg") {
		asset.MIME = "image/svg+xml"
	}
	asset.Location = zipPath
	return asset, nil
}

func epubSpine(zr *zip.Reader) ([]*zip.File, error) {
	files := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		files[path.Clean(f.Name)] = f
	}
	container := files["META-INF/container.xml"]
	if container == nil {
		return nil, fmt.Errorf("EPUB container.xml missing")
	}
	reader, err := container.Open()
	if err != nil {
		return nil, err
	}
	containerData, err := io.ReadAll(io.LimitReader(reader, 1<<20))
	_ = reader.Close()
	if err != nil {
		return nil, err
	}
	containerDoc, err := parseHTML(containerData, "application/xml")
	if err != nil {
		return nil, err
	}
	opfPath := strings.TrimSpace(containerDoc.Find("rootfile").First().AttrOr("full-path", ""))
	if opfPath == "" {
		return nil, fmt.Errorf("EPUB OPF path missing")
	}
	opf := files[path.Clean(opfPath)]
	if opf == nil {
		return nil, fmt.Errorf("EPUB OPF not found")
	}
	reader, err = opf.Open()
	if err != nil {
		return nil, err
	}
	opfData, err := io.ReadAll(io.LimitReader(reader, 4<<20))
	_ = reader.Close()
	if err != nil {
		return nil, err
	}
	opfDoc, err := parseHTML(opfData, "application/xml")
	if err != nil {
		return nil, err
	}
	manifest := map[string]string{}
	opfDir := path.Dir(opfPath)
	opfDoc.Find("manifest item").Each(func(_ int, item *goquery.Selection) {
		id, _ := item.Attr("id")
		href, _ := item.Attr("href")
		if id != "" && href != "" {
			parsed, e := url.Parse(href)
			if e == nil && !parsed.IsAbs() {
				manifest[id] = path.Clean(path.Join(opfDir, parsed.Path))
			}
		}
	})
	var ordered []*zip.File
	opfDoc.Find("spine itemref").EachWithBreak(func(_ int, item *goquery.Selection) bool {
		idref, _ := item.Attr("idref")
		if file := files[manifest[idref]]; file != nil {
			ordered = append(ordered, file)
		}
		return true
	})
	if len(ordered) == 0 {
		return nil, fmt.Errorf("EPUB spine is empty")
	}
	return ordered, nil
}
