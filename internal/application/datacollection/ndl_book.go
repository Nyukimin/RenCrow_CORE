package datacollection

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"mime"
	"net/url"
	"regexp"
	"strings"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

const (
	ndlHost  = "ndlsearch.ndl.go.jp"
	ndlTerms = "http://ndl.go.jp/dcndl/terms/"
	// NDLBookCredit is the credit line for the normalized metadata.
	NDLBookCredit = "国立国会図書館サーチAPI・国立国会図書館全国書誌情報（抜粋・ISBN正規化） CC BY 4.0 https://creativecommons.org/licenses/by/4.0/"
)

var (
	isbnShape = regexp.MustCompile(`^(?:97[89][0-9]{10}|[0-9]{9}[0-9Xx])$`)
	ndlBibID  = regexp.MustCompile(`^[0-9]{9}$`)
	ndlJPNO   = regexp.MustCompile(`^[0-9]{8}$`)
)

func normalizedISBN(v string) string {
	if len(v) > 32 {
		return ""
	}
	v = strings.NewReplacer("-", "", " ", "").Replace(v)
	if !isbnShape.MatchString(v) {
		return ""
	}
	if len(v) == 10 {
		sum := 0
		for i, c := range v {
			d := int(c - '0')
			if c == 'X' || c == 'x' {
				d = 10
			}
			sum += (10 - i) * d
		}
		if sum%11 != 0 {
			return ""
		}
		v = "978" + v[:9]
	}
	sum := 0
	for i, c := range v[:12] {
		sum += int(c-'0') * (1 + 2*(i%2))
	}
	check := byte((10-sum%10)%10) + '0'
	if len(v) == 13 && v[12] != check {
		return ""
	}
	return v[:12] + string(check)
}

// NDLBookSpec partitions editions by checksum-verified ISBN, never by title.
func NDLBookSpec(input string) Spec {
	id := normalizedISBN(input)
	if id == "" {
		return Spec{}
	}
	return Spec{
		Owner: "preview", Dataset: "books.edition.ndl.v1/" + id,
		Targets: []string{id}, Hosts: []string{ndlHost},
		Required: []string{"isbn", "title", "creator", "publisher", "published", "ndl_id", "jpno", "source_url", "attribution"},
	}
}

// RunNDLBookPreview cannot select a production store. Only fixed error codes
// from the adapter may replace the default sanitized fetch failure.
func RunNDLBookPreview(ctx context.Context, input string, f wg.FetchProvider, db *Preview) Report {
	if db == nil || f == nil {
		return wrap("validation", "preview and fetcher required")
	}
	a := &ndlPreview{fetcher: f}
	r := Run(ctx, NDLBookSpec(input), a, db)
	if r.Stage == "fetch" && a.reason != "" {
		r.Reason = a.reason
	}
	return r
}

type ndlPreview struct {
	fetcher wg.FetchProvider
	reason  string
}

func (a *ndlPreview) Fetch(ctx context.Context, s Spec) ([]Record, error) {
	fail := func(code string) ([]Record, error) { a.reason = code; return nil, errors.New(code) }
	if len(s.Targets) != 1 || normalizedISBN(s.Targets[0]) != s.Targets[0] || s.Targets[0] == "" {
		return fail("invalid_isbn")
	}
	id := s.Targets[0]
	q := url.Values{
		"operation": {"searchRetrieve"}, "version": {"1.2"},
		"recordPacking": {"xml"}, "recordSchema": {"dcndl"},
		"onlyBib": {"true"}, "maximumRecords": {"2"},
		"query": {`dpid=iss-ndl-opac-national AND isbn="` + id + `"`},
	}
	endpoint := "https://" + ndlHost + "/api/sru?" + q.Encode()
	const maxBody = 256 * 1024
	result, e := a.fetcher.Fetch(ctx, endpoint, wg.FetchPolicy{RequestTimeout: 8 * time.Second, MaxBodyBytes: maxBody})
	var ge *wg.Error
	switch {
	case result.StatusCode == 429:
		return fail("rate_limited")
	case result.StatusCode == 401 || result.StatusCode == 403:
		return fail("access_denied")
	case errors.Is(e, context.DeadlineExceeded) || errors.As(e, &ge) && ge.Code == wg.ErrFetchTimeout:
		return fail("timeout")
	case e != nil:
		return fail("unavailable")
	}
	mt, _, err := mime.ParseMediaType(result.ContentType)
	if err != nil || (mt != "application/xml" && mt != "text/xml") || result.StatusCode != 200 || result.FinalURL != endpoint || len(result.Redirects) != 0 || result.FetchedAt.IsZero() || len(result.Body) > maxBody {
		return fail("invalid_response")
	}
	fields, code := parseNDLBook(result.Body, id, endpoint)
	if code != "" {
		return fail(code)
	}
	return []Record{{ID: id, At: result.FetchedAt.UTC(), Fields: fields}}, nil
}

type ndlResponse struct {
	XMLName     xml.Name  `xml:"http://www.loc.gov/zing/srw/ searchRetrieveResponse"`
	Counts      []int     `xml:"http://www.loc.gov/zing/srw/ numberOfRecords"`
	Diagnostics *struct{} `xml:"diagnostics"`
	Records     []struct {
		Data []struct {
			RDF []struct {
				Books []ndlBook `xml:"http://ndl.go.jp/dcndl/terms/ BibResource"`
			} `xml:"http://www.w3.org/1999/02/22-rdf-syntax-ns# RDF"`
		} `xml:"http://www.loc.gov/zing/srw/ recordData"`
	} `xml:"http://www.loc.gov/zing/srw/ records>record"`
}
type ndlBook struct {
	Identifiers []struct {
		Type  string `xml:"http://www.w3.org/1999/02/22-rdf-syntax-ns# datatype,attr"`
		Value string `xml:",chardata"`
	} `xml:"http://purl.org/dc/terms/ identifier"`
	Title      []string `xml:"http://purl.org/dc/terms/ title"`
	Creator    []string `xml:"http://purl.org/dc/elements/1.1/ creator"`
	Publishers []struct {
		Names []string `xml:"http://xmlns.com/foaf/0.1/ Agent>name"`
	} `xml:"http://purl.org/dc/terms/ publisher"`
	Date    []string `xml:"http://purl.org/dc/terms/ date"`
	Issued  []string `xml:"http://purl.org/dc/terms/ issued"`
	Edition []string `xml:"http://ndl.go.jp/dcndl/terms/ edition"`
	Volume  []struct {
		Values []string `xml:"http://www.w3.org/1999/02/22-rdf-syntax-ns# Description>value"`
	} `xml:"http://ndl.go.jp/dcndl/terms/ volume"`
}

func parseNDLBook(body []byte, id, endpoint string) (map[string]Fact, string) {
	var v ndlResponse
	d := xml.NewDecoder(bytes.NewReader(body))
	if d.Decode(&v) != nil || v.Diagnostics != nil || len(v.Counts) != 1 {
		return nil, "invalid_response"
	}
	for {
		t, e := d.Token()
		if e == io.EOF {
			break
		}
		c, ok := t.(xml.CharData)
		if e != nil || !ok || len(bytes.TrimSpace(c)) != 0 {
			return nil, "invalid_response"
		}
	}
	n := v.Counts[0]
	if n == 0 && len(v.Records) == 0 {
		return nil, "not_found"
	}
	if n > 1 {
		return nil, "ambiguous"
	}
	if n != 1 || len(v.Records) != 1 || len(v.Records[0].Data) != 1 {
		return nil, "invalid_response"
	}
	rdf := v.Records[0].Data[0].RDF
	if len(rdf) != 1 || len(rdf[0].Books) != 1 {
		return nil, "invalid_response"
	}
	return rdf[0].Books[0].facts(id, endpoint)
}

func (b ndlBook) facts(id, endpoint string) (map[string]Fact, string) {
	ids := map[string]string{}
	for _, i := range b.Identifiers {
		v := strings.TrimSpace(i.Value)
		switch i.Type {
		case ndlTerms + "ISBN":
			v = normalizedISBN(v)
			if v != id {
				return nil, "identity_mismatch"
			}
		case ndlTerms + "NDLBibID", ndlTerms + "JPNO":
		default:
			continue
		}
		if old, found := ids[i.Type]; found && old != v {
			return nil, "identity_mismatch"
		}
		ids[i.Type] = v
	}
	bib, jpno := ids[ndlTerms+"NDLBibID"], ids[ndlTerms+"JPNO"]
	if ids[ndlTerms+"ISBN"] != id || !ndlBibID.MatchString(bib) || !ndlJPNO.MatchString(jpno) {
		return nil, "identity_mismatch"
	}
	dates, loc := b.Date, "dcterms:date"
	if len(dates) == 0 {
		dates, loc = b.Issued, "dcterms:issued"
	}
	var publishers []string
	for _, p := range b.Publishers {
		publishers = append(publishers, p.Names...)
	}
	if len(b.Title) != 1 || len(dates) != 1 || len(b.Edition) > 1 || len(b.Volume) > 1 {
		return nil, "incomplete_metadata"
	}
	f := map[string]Fact{}
	add := func(k, val, loc string) {
		f[k] = Fact{Value: strings.TrimSpace(val), URL: endpoint, Method: "official_api", Locator: "dcndl:BibResource/" + loc}
	}
	add("isbn", id, "dcterms:identifier[@rdf:datatype='http://ndl.go.jp/dcndl/terms/ISBN']")
	add("ndl_id", bib, "dcterms:identifier[@rdf:datatype='http://ndl.go.jp/dcndl/terms/NDLBibID']")
	add("jpno", jpno, "dcterms:identifier[@rdf:datatype='http://ndl.go.jp/dcndl/terms/JPNO']")
	add("source_url", "https://"+ndlHost+"/books/R100000002-I"+bib, "dcterms:identifier[@rdf:datatype='http://ndl.go.jp/dcndl/terms/NDLBibID']")
	add("title", b.Title[0], "dcterms:title")
	add("published", dates[0], loc)
	add("creator", strings.Join(b.Creator, "\n"), "dc:creator")
	add("publisher", strings.Join(publishers, "\n"), "dcterms:publisher/foaf:Agent/foaf:name")
	if len(b.Edition) == 1 {
		add("edition", b.Edition[0], "dcndl:edition")
	}
	if len(b.Volume) == 1 {
		if len(b.Volume[0].Values) != 1 {
			return nil, "incomplete_metadata"
		}
		add("volume", b.Volume[0].Values[0], "dcndl:volume/rdf:Description/rdf:value")
	}
	f["attribution"] = Fact{Value: NDLBookCredit, URL: "https://" + ndlHost + "/help/api/provider", Method: "owner_record", Locator: "iss-ndl-opac-national"}
	for _, v := range f {
		if v.Value == "" {
			return nil, "incomplete_metadata"
		}
	}
	return f, ""
}
