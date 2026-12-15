package datacollection

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

// Synthetic SRU fixture, not a recording. JPNO, NDLBibID and volume are synthetic.
const bookXML = `<searchRetrieveResponse xmlns="http://www.loc.gov/zing/srw/" xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#" xmlns:dcndl="http://ndl.go.jp/dcndl/terms/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/" xmlns:foaf="http://xmlns.com/foaf/0.1/">
<numberOfRecords>1</numberOfRecords><records><record><recordData><rdf:RDF><dcndl:BibResource>
<dcterms:identifier rdf:datatype="http://ndl.go.jp/dcndl/terms/ISBN">978-4-7981-7674-1</dcterms:identifier>
<dcterms:identifier rdf:datatype="http://ndl.go.jp/dcndl/terms/NDLBibID">999999998</dcterms:identifier>
<dcterms:identifier rdf:datatype="http://ndl.go.jp/dcndl/terms/JPNO">99123456</dcterms:identifier>
<dcterms:title>ゲームメカニクス大全</dcterms:title><dcndl:edition>第2版</dcndl:edition>
<dc:creator>Geoffrey Engelstein, Isaac Shalev 著</dc:creator><dc:creator>小野卓也 訳</dc:creator>
<dcterms:publisher><foaf:Agent><foaf:name>翔泳社</foaf:name></foaf:Agent></dcterms:publisher>
<dcterms:date>2023.6</dcterms:date><dcterms:issued>2023</dcterms:issued>
<dcterms:description>not for storage</dcterms:description>
</dcndl:BibResource></rdf:RDF></recordData></record></records></searchRetrieveResponse>`

func TestNDLBooksReopenSameTitleSeparateEditions(t *testing.T) {
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "preview.sqlite")
	db, e := OpenPreview(p)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	at := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	second := "9784798176741"
	first := "9784798164731"
	xml1 := strings.NewReplacer("978-4-7981-7674-1", first, "999999998", "999999999", "99123456", "99123457", "2023.6", "2020.10", "2023", "2020", "<dcndl:edition>第2版</dcndl:edition>", "").Replace(bookXML)
	for _, v := range []struct {
		input, id, body string
		changed         int
	}{{"978-4-7981-7674-1", second, bookXML, 1}, {first, first, xml1, 1}, {second, second, bookXML, 0}, {second, second, xml1, -1}} {
		at = at.Add(time.Minute)
		calls := 0
		f := fakeHTTP(func(_ context.Context, u string, p wg.FetchPolicy) (wg.FetchArtifact, error) {
			calls++
			parsed, e := url.Parse(u)
			if e != nil || parsed.Scheme != "https" || parsed.Host != "ndlsearch.ndl.go.jp" || parsed.Path != "/api/sru" || p.MaxBodyBytes > 256*1024 || p.MaxBodyBytes <= 0 || p.RequestTimeout <= 0 || p.RequestTimeout > 10*time.Second || p.AllowLocalhost {
				t.Fatal("unbounded or invalid SRU request")
			}
			q := parsed.Query()
			if q.Get("query") != `dpid=iss-ndl-opac-national AND isbn="`+v.id+`"` || q.Get("version") != "1.2" || q.Get("operation") != "searchRetrieve" || q.Get("recordSchema") != "dcndl" || q.Get("recordPacking") != "xml" || q.Get("maximumRecords") != "2" || q.Get("onlyBib") != "true" {
				t.Fatal("incorrect SRU contract")
			}
			return wg.FetchArtifact{FinalURL: u, FetchedAt: at, ContentType: "application/xml;charset=utf-8", StatusCode: 200, Body: []byte(v.body)}, nil
		})
		r := RunNDLBookPreview(ctx, v.input, f, db)
		if calls != 1 {
			t.Fatal("expected exactly one request")
		}
		if v.changed < 0 {
			if r.Stage != "fetch" || r.Reason != "identity_mismatch" {
				t.Fatal(r)
			}
			continue
		}
		if r.Stage != "complete" || r.Verified != 1 || r.Changed != v.changed {
			t.Fatal(r)
		}
	}
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	db, e = OpenPreview(p)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for _, v := range []struct{ id, edition, date, ref string }{{first, "", "2020.10", "999999999"}, {second, "第2版", "2023.6", "999999998"}} {
		s := NDLBookSpec(v.id)
		a, e := db.Read(ctx, s.Owner, s.Dataset)
		if e != nil || len(a) != 1 || a[0].ID != v.id || strings.Contains(string(encode(a[0])), "not for storage") {
			t.Fatalf("invalid readback: %v", e)
		}
		f := a[0].Fields
		if f["edition"].Value != v.edition || f["published"].Value != v.date || f["title"].Value != "ゲームメカニクス大全" || f["publisher"].Value != "翔泳社" || !strings.Contains(f["creator"].Value, "小野卓也 訳") || f["isbn"].Value != v.id || f["ndl_id"].Value != v.ref || f["source_url"].Value != "https://ndlsearch.ndl.go.jp/books/R100000002-I"+v.ref || !strings.Contains(f["attribution"].Value, "CC BY 4.0") {
			t.Fatal("insufficient edition evidence")
		}
	}
}
func TestNDLBookRejectsInvalidInput(t *testing.T) {
	for _, v := range []string{"", "9784798176742", "1234567890128", "9784798176741 OR x", "４７９８１７６７４１", "4798176740"} {
		if ValidateSpec(NDLBookSpec(v)) == nil {
			t.Fatal("invalid ISBN accepted")
		}
	}
	if s := NDLBookSpec("0-8044-2957-X"); len(s.Targets) != 1 || s.Targets[0] != "9780804429573" {
		t.Fatal("ISBN-10 not normalized")
	}
}
func TestNDLBookFailures(t *testing.T) {
	ctx := context.Background()
	for _, v := range []struct {
		name, from, to, want string
		status               int
	}{
		{"zero", ">1</numberOfRecords>", ">0</numberOfRecords>", "invalid_response", 200},
		{"empty", bookXML, `<searchRetrieveResponse xmlns="http://www.loc.gov/zing/srw/"><numberOfRecords>0</numberOfRecords></searchRetrieveResponse>`, "not_found", 200},
		{"multiple", ">1</numberOfRecords>", ">2</numberOfRecords>", "ambiguous", 200},
		{"diagnostic", "<records>", "<diagnostics/><records>", "invalid_response", 200},
		{"malformed", bookXML, "<", "invalid_response", 200},
		{"trailing", bookXML, bookXML + "<x/>", "invalid_response", 200},
		{"wrongNamespace", "http://ndl.go.jp/dcndl/terms/", "https://example.invalid/", "invalid_response", 200},
		{"missingDate", `<dcterms:date>2023.6</dcterms:date><dcterms:issued>2023</dcterms:issued>`, "", "incomplete_metadata", 200},
		{"insteadOfISBN", "terms/ISBN", "terms/SetISBN", "identity_mismatch", 200},
		{"notNational", "terms/JPNO", "terms/Other", "identity_mismatch", 200},
		{"rate", "", "", "rate_limited", 429},
		{"denied", "", "", "access_denied", 403},
		{"timeout", "", "", "timeout", 0},
		{"redirect", "", "", "invalid_response", 302},
	} {
		t.Run(v.name, func(t *testing.T) {
			db, e := OpenPreview(filepath.Join(t.TempDir(), "preview.sqlite"))
			if e != nil {
				t.Fatal(e)
			}
			defer db.Close()
			calls := 0
			f := fakeHTTP(func(_ context.Context, u string, _ wg.FetchPolicy) (wg.FetchArtifact, error) {
				calls++
				if v.status == 0 {
					return wg.FetchArtifact{}, context.DeadlineExceeded
				}
				a := wg.FetchArtifact{FinalURL: u, FetchedAt: time.Now(), ContentType: "text/xml", StatusCode: v.status, Body: []byte(strings.Replace(bookXML, v.from, v.to, 1))}
				if v.status == 429 {
					return a, fmt.Errorf("secret transport detail")
				}
				return a, nil
			})
			r := RunNDLBookPreview(ctx, "9784798176741", f, db)
			if calls != 1 || r.Stage != "fetch" || r.Reason != v.want || r.Verified != 0 {
				t.Fatal(r)
			}
			var n int
			if e = db.db.QueryRow("SELECT COUNT(*) FROM observation").Scan(&n); e != nil || n != 0 {
				t.Fatal("invalid source wrote rows")
			}
		})
	}
}
func TestNDLBookVolumeAndPartialDate(t *testing.T) {
	body := strings.NewReplacer("<dcndl:edition>第2版</dcndl:edition>", "<dcndl:volume><rdf:Description><rdf:value>第3巻</rdf:value></rdf:Description></dcndl:volume>", "<dcterms:date>2023.6</dcterms:date>", "").Replace(bookXML)
	f, code := parseNDLBook([]byte(body), "9784798176741", "https://ndlsearch.ndl.go.jp/api/sru")
	if code != "" || f["volume"].Value != "第3巻" || f["edition"].Value != "" || f["published"].Value != "2023" || !strings.HasSuffix(f["published"].Locator, "dcterms:issued") {
		t.Fatal("volume or partial date lost")
	}
}
