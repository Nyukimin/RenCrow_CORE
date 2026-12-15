package datacollection

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	jmURL     = "https://www.ndl.go.jp/file/dlib/standards/opendataset/jm2025.zip"
	jmHash    = "4fb1a36967eb9b62d136d8883780afa81f3e122152a24bcd669691baa36e1c0d"
	jmHeader  = "国立国会図書館サーチ書誌のURL\tFMT\t全国書誌番号\tISBN\tISSN\tタイトル・著者\t版表示\tシリーズ\t出版事項\t大きさ等\t書誌ID\t書誌ID(URI)"
	jmMaxZIP  = 12 << 20
	jmMaxTSV  = 48 << 20
	jmMaxHits = 20
)

var jmID = regexp.MustCompile(`^(?:[0-9]{9}|[0-9]{12})$`)

type jmPin struct {
	sum  string
	rows int
}

// JMQuery has exactly one selector; title is a literal discovery filter.
type JMQuery struct{ ID, ISBN, Title, Medium, Edition string }

func (q JMQuery) Valid() bool {
	if q.Medium != "" && q.Medium != "BK" && q.Medium != "CF" || len(q.Edition) > 256 || len(q.Title) > 512 {
		return false
	}
	n := 0
	for _, v := range []string{q.Title, q.Edition} {
		if !utf8.ValidString(v) || strings.ContainsAny(v, "\r\n\t\x00") || strings.TrimSpace(v) != v {
			return false
		}
	}
	if q.ID != "" {
		if !jmID.MatchString(q.ID) {
			return false
		}
		n++
	}
	if q.ISBN != "" {
		if normalizedISBN(q.ISBN) == "" {
			return false
		}
		n++
	}
	if q.Title != "" {
		if utf8.RuneCountInString(q.Title) < 2 {
			return false
		}
		n++
	}
	return n == 1
}

type JMHit struct {
	ID, Medium, TitleAuthor, Edition, Publication, SourceURL string
	line                                                     int
	columns                                                  []string
}

func RunJMPreview(ctx context.Context, path string, q JMQuery, db *Preview) (Report, []JMHit) {
	return runJMPreview(ctx, path, q, db, jmPin{sum: jmHash, rows: 141344})
}
func runJMPreview(ctx context.Context, path string, q JMQuery, db *Preview, pin jmPin) (Report, []JMHit) {
	if db == nil || !q.Valid() {
		return wrap("validation", "invalid_request"), nil
	}
	q.ISBN = normalizedISBN(q.ISBN)
	hits, reason := q.lookup(ctx, path, pin)
	if reason != "" {
		return wrap("fetch", reason), nil
	}
	if len(hits) == 0 {
		return wrap("fetch", "not_found"), nil
	}
	if len(hits) > jmMaxHits {
		return wrap("candidates", "narrow_query"), hits[:jmMaxHits]
	}
	if q.Title != "" {
		return wrap("candidates", "select_by_id"), hits
	}
	if len(hits) != 1 {
		return wrap("candidates", "ambiguous"), hits
	}
	h := hits[0]
	s := Spec{Owner: "preview", Dataset: "books.jm2025.v1/" + h.Medium + "/" + h.ID,
		Targets: []string{h.ID}, Hosts: []string{"www.ndl.go.jp"}, Required: []string{"source_url", "medium", "title_author", "publication", "ndl_id", "archive_sha256", "rights"}}
	return Run(ctx, s, jmSelected{h, pin.sum}, db), hits
}

// One local snapshot, not a download endpoint. Read once before hashing so
// archive verification and parsing cannot refer to different file contents.
func (q JMQuery) lookup(ctx context.Context, path string, pin jmPin) ([]JMHit, string) {
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() || info.Size() > jmMaxZIP {
		return nil, "archive_unavailable"
	}
	file, e := os.Open(path)
	if e != nil {
		return nil, "archive_unavailable"
	}
	defer file.Close()
	raw, e := io.ReadAll(io.LimitReader(file, jmMaxZIP+1))
	if e != nil || len(raw) > jmMaxZIP || fmt.Sprintf("%x", sha256.Sum256(raw)) != pin.sum {
		return nil, "archive_mismatch"
	}
	z, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if e != nil || len(z.File) != 1 || z.File[0].Name != "jm2025.tsv" || !z.File[0].Mode().IsRegular() || z.File[0].UncompressedSize64 > jmMaxTSV {
		return nil, "invalid_zip"
	}
	stream, e := z.File[0].Open()
	if e != nil {
		return nil, "invalid_zip"
	}
	defer stream.Close()
	lr := &io.LimitedReader{R: stream, N: jmMaxTSV + 1}
	sc := bufio.NewScanner(lr)
	sc.Buffer(make([]byte, 4096), 4096)
	if !sc.Scan() || sc.Text() != jmHeader {
		return nil, "invalid_header"
	}
	hits := []JMHit{}
	seen := make(map[string]bool, pin.rows)
	row := 0
	// Reject a damaged tail even if the very first line was a match.
	for sc.Scan() {
		if ctx.Err() != nil {
			return nil, "cancelled"
		}
		row++
		if !utf8.Valid(sc.Bytes()) {
			return nil, "invalid_row"
		}
		cols := strings.Split(sc.Text(), "\t")
		if len(cols) != 12 {
			return nil, "invalid_row"
		}
		id, m := cols[10], cols[1]
		if !jmID.MatchString(id) || seen[id] || cols[0] != "https://ndlsearch.ndl.go.jp/books/R100000002-I"+id || cols[11] != "http://id.ndl.go.jp/bib/"+id {
			return nil, "invalid_identity"
		}
		seen[id] = true
		if m != "BK" && m != "CF" || q.Medium != "" && m != q.Medium || q.ID != "" && q.ID != id ||
			q.Edition != "" && q.Edition != cols[6] || q.Title != "" && !strings.Contains(cols[5], q.Title) ||
			q.ISBN != "" && normalizedISBN(cols[3]) != q.ISBN {
			continue
		}
		if len(hits) <= jmMaxHits {
			hits = append(hits, JMHit{ID: id, Medium: m, TitleAuthor: cols[5], Edition: cols[6], Publication: cols[8], SourceURL: cols[0], line: row + 1, columns: cols})
		}
	}
	if sc.Err() != nil || lr.N == 0 || row != pin.rows {
		return nil, "incomplete_snapshot"
	}
	return hits, ""
}

type jmSelected struct {
	hit JMHit
	sum string
}

func (a jmSelected) Fetch(ctx context.Context, _ Spec) ([]Record, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	h := a.hit
	fields := map[string]Fact{}
	cols := strings.Split(jmHeader, "\t")
	for i, k := range []string{"source_url", "medium", "jpno", "isbn_source", "issn", "title_author", "edition", "series", "publication", "extent", "ndl_id", "ndl_uri"} {
		v := h.columns[i]
		if strings.TrimSpace(v) == "" {
			continue
		}
		fact := Fact{Value: v, URL: jmURL, Locator: fmt.Sprintf("jm2025.tsv:%d:%s", h.line, cols[i]), Method: "direct"}
		fields[k] = fact
		if k == "isbn_source" {
			if id := normalizedISBN(v); id != "" {
				fact.Value = id
				fields["isbn"] = fact
			}
		}
	}
	fields["archive_sha256"] = Fact{Value: a.sum, URL: jmURL, Locator: "SHA256(jm2025.zip)", Method: "direct"}
	fields["rights"] = Fact{Value: "国立国会図書館 国内刊行出版物の書誌情報 2025年分（パブリックドメイン、抜粋・ISBN正規化）", URL: "https://www.ndl.go.jp/dlib/standards/opendataset", Locator: "国内刊行出版物の書誌情報 2025年分", Method: "owner_record"}
	return []Record{{ID: h.ID, At: time.Now().UTC(), Fields: fields}}, nil
}
