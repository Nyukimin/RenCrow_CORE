package datacollection

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const jmHeaderSample = "国立国会図書館サーチ書誌のURL\tFMT\t全国書誌番号\tISBN\tISSN\tタイトル・著者\t版表示\tシリーズ\t出版事項\t大きさ等\t書誌ID\t書誌ID(URI)\r\n"

func jmTestArchive(t *testing.T, name, body string) (string, jmPin) {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	f, e := z.Create(name)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.Write([]byte(body)); e != nil {
		t.Fatal(e)
	}
	if e = z.Close(); e != nil {
		t.Fatal(e)
	}
	p := filepath.Join(t.TempDir(), "jm2025.zip")
	if e = os.WriteFile(p, buf.Bytes(), 0600); e != nil {
		t.Fatal(e)
	}
	return p, jmPin{sum: fmt.Sprintf("%x", sha256.Sum256(buf.Bytes())), rows: strings.Count(body, "\n") - 1}
}
func jmLine(id, fmtCode, isbn, edition string) string {
	return "https://ndlsearch.ndl.go.jp/books/R100000002-I" + id + "\t" + fmtCode + "\t12345678\t" + isbn + "\t\t試験資料 / 著者\t" + edition + "\t\t東京 : 出版社, 2024.1\t23 cm\t" + id + "\thttp://id.ndl.go.jp/bib/" + id + "\r\n"
}
func TestJMSeparateAndReopen(t *testing.T) {
	body := jmHeaderSample + jmLine("001111111", "BK", "978-4-88983-173-3", "第11版") + jmLine("002222222", "BK", "978-4-88983-173-3", "第12版") + jmLine("000003333333", "CF", "", "") + jmLine("004444444", "VM", "", "") + jmLine("005555555", "BK", "978-4-88983-173-3 (セット)", "")
	path, pin := jmTestArchive(t, "jm2025.tsv", body)
	ctx := context.Background()
	dbp := filepath.Join(t.TempDir(), "preview.sqlite")
	for _, v := range []struct {
		q              JMQuery
		count, changed int
		stage, reason  string
	}{
		{JMQuery{ISBN: "9784889831733"}, 2, 0, "candidates", "ambiguous"},
		{JMQuery{Title: "試験資料"}, 4, 0, "candidates", "select_by_id"},
		{JMQuery{ID: "004444444"}, 0, 0, "fetch", "not_found"},
		{JMQuery{ID: "034462890"}, 0, 0, "fetch", "not_found"},
		{JMQuery{ID: "001111111", Medium: "CF"}, 0, 0, "fetch", "not_found"},
		{JMQuery{ID: "001111111"}, 1, 1, "complete", ""},
		{JMQuery{ISBN: "9784889831733", Edition: "第12版"}, 1, 1, "complete", ""},
		{JMQuery{ID: "000003333333", Medium: "CF"}, 1, 1, "complete", ""},
		{JMQuery{ID: "001111111"}, 1, 0, "complete", ""},
	} {
		db, e := OpenPreview(dbp)
		if e != nil {
			t.Fatal(e)
		}
		r, h := runJMPreview(ctx, path, v.q, db, pin)
		if e = db.Close(); e != nil {
			t.Fatal(e)
		}
		if r.Stage != v.stage || r.Reason != v.reason || len(h) != v.count || r.Changed != v.changed || r.Stage == "complete" && r.Verified != 1 {
			t.Fatalf("result %v; matches %d", r, len(h))
		}
	}
	db, e := OpenPreview(dbp)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	var n int
	if e = db.db.QueryRow("SELECT COUNT(*) FROM observation").Scan(&n); e != nil || n != 3 {
		t.Fatal("observations", n, e)
	}
	for _, v := range []struct{ id, medium, edition string }{{"001111111", "BK", "第11版"}, {"002222222", "BK", "第12版"}, {"000003333333", "CF", ""}} {
		rows, e := db.Read(ctx, "preview", "books.jm2025.v1/"+v.medium+"/"+v.id)
		if e != nil || len(rows) != 1 || rows[0].ID != v.id {
			t.Fatal("missing edition", e)
		}
		f := rows[0].Fields
		if f["medium"].Value != v.medium || f["edition"].Value != v.edition || f["archive_sha256"].Value != pin.sum || !strings.Contains(f["title_author"].Locator, "jm2025.tsv") || f["publication"].Value != "東京 : 出版社, 2024.1" || v.medium == "CF" && f["isbn"].Value != "" {
			t.Fatal("wrong evidence")
		}
	}
}
func TestJMFailClosed(t *testing.T) {
	db, e := OpenPreview(filepath.Join(t.TempDir(), "preview.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	line := jmLine("001111111", "BK", "", "")
	good, pin := jmTestArchive(t, "jm2025.tsv", jmHeaderSample+line)
	ctx := context.Background()
	q := JMQuery{ID: "001111111"}
	if r, _ := RunJMPreview(ctx, good, q, db); r.Stage == "complete" {
		t.Fatal("unverified snapshot")
	}
	for _, v := range []JMQuery{{}, {ID: "1"}, {ISBN: "9784889831732"}, {ID: "001111111", ISBN: "9784889831733"}, {Title: "試"}, {Title: "試験", Medium: "VM"}} {
		if r, _ := runJMPreview(ctx, good, v, db, pin); r.Stage != "validation" {
			t.Fatal("invalid query accepted", r)
		}
	}
	for _, v := range []struct{ name, body string }{
		{"../jm2025.tsv", jmHeaderSample + line},
		{"jm2025.tsv", jmHeaderSample + line + line},
		{"jm2025.tsv", jmHeaderSample + line + "bad\n"},
		{"jm2025.tsv", strings.Replace(jmHeaderSample+line, "FMT", "changed", 1)},
		{"jm2025.tsv", jmHeaderSample + strings.Replace(line, "001111111", "002222222", 1)},
	} {
		p, testPin := jmTestArchive(t, v.name, v.body)
		if r, _ := runJMPreview(ctx, p, q, db, testPin); r.Stage != "fetch" || r.Verified != 0 {
			t.Fatal("bad snapshot persisted", r)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if r, _ := runJMPreview(cancelled, good, q, db, pin); r.Stage == "complete" {
		t.Fatal("cancel ignored")
	}
	var n int
	if e = db.db.QueryRow("SELECT COUNT(*) FROM observation").Scan(&n); e != nil || n != 0 {
		t.Fatal("failure wrote data")
	}
}
