package webgather

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	webgatherapp "github.com/Nyukimin/RenCrow_CORE/internal/application/webgather"
	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

func TestResearchPDFExtractorReadsOnceAndKeepsPhysicalPages(t *testing.T) {
	artifact := modulewebgather.FetchArtifact{ContentType: "application/pdf", StatusCode: 200, Body: []byte("%PDF-Example")}
	for _, test := range []struct {
		name  string
		pages []pageText
		code  modulewebgather.ErrorCode
	}{
		{"with blank page", []pageText{{1, "架空の文庫版"}, {2, "\n"}, {3, "PAGE-3"}}, ""},
		{"no text", []pageText{{1, " \n"}}, modulewebgather.ErrPDFNoText},
		{"incorrect physical page", []pageText{{2, "text"}}, modulewebgather.ErrPDFUnreadable},
		{"over text limit", []pageText{{1, strings.Repeat("a", maxResearchPDFText+1)}}, modulewebgather.ErrPDFLimit},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			extractor := &researchPDFExtractor{read: func(ctx context.Context, body []byte) (researchPDFPages, error) {
				calls++
				if !bytes.Equal(body, artifact.Body) {
					t.Fatal("extractor changed PDF bytes")
				}
				if _, ok := ctx.Deadline(); !ok {
					t.Fatal("PDF extraction has no deadline")
				}
				return researchPDFPages{Count: len(test.pages), Pages: test.pages}, nil
			}}
			doc, err := extractor.Extract(context.Background(), artifact, "")
			if calls != 1 {
				t.Fatalf("PDF parser called %d times", calls)
			}
			if test.code != "" {
				var typed *modulewebgather.Error
				if !errors.As(err, &typed) || typed.Code != test.code || doc.PDF != nil {
					t.Fatalf("PDF outcome = %+v, %v, want %s", doc, err, test.code)
				}
				return
			}
			if err != nil || doc.PDF == nil || len(doc.PDF.Pages) != 2 || doc.PDF.Pages[1].Page != 3 ||
				string([]rune(doc.Text)[doc.PDF.Pages[1].Start:doc.PDF.Pages[1].End]) != "PAGE-3" {
				t.Fatalf("PDF page map = %+v, error = %v", doc, err)
			}
		})
	}
}

func TestResearchPDFExtractorRealJapaneseCID(t *testing.T) {
	python := os.Getenv("RENCROW_RESEARCH_PDF_PYTHON")
	if python == "" {
		t.Skip("set RENCROW_RESEARCH_PDF_PYTHON to the dedicated PyPDFium interpreter")
	}
	fixture, err := os.ReadFile("testdata/synthetic-japanese-cid-2pages.pdf")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/fixture.pdf", http.StatusFound)
		case "/fixture.pdf":
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write(fixture)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	fetch := webgatherapp.NewUseCase(NewHTTPFetcher(), NewResearchExtractor(python), nil)
	request := modulewebgather.FetchRequest{
		URL: server.URL + "/redirect", StoreStagingSet: true, Policy: modulewebgather.FetchPolicy{AllowLocalhost: true, MaxRedirects: 2},
	}
	response, err := fetch.FetchURL(context.Background(), request)
	if err != nil || response.PDF == nil || response.PDF.OriginalHash != "f2ace764d7fb073eb38690d74fe58b0ea5ab49b817add81cb7dcf8b4eb718678" ||
		len(response.PDF.Pages) != 2 || response.URL != request.URL || response.FinalURL != server.URL+"/fixture.pdf" {
		t.Fatalf("real PDF fetch/extraction = %+v, error = %v", response, err)
	}
	for i, want := range []string{"架空の文庫版について、出版社の記録を確認する。", "架空の映画について、制作元の公開年を確認する。"} {
		page := response.PDF.Pages[i]
		if page.Page != i+1 || !strings.Contains(string([]rune(response.ExtractedText)[page.Start:page.End]), want) {
			t.Fatalf("physical page %d missing fixture text %q", page.Page, want)
		}
	}
	request.URL = server.URL + "/not-found"
	_, err = fetch.FetchURL(context.Background(), request)
	var failure *modulewebgather.Error
	if !errors.As(err, &failure) || failure.Code != modulewebgather.ErrHTTPStatus {
		t.Fatalf("HTTP failure passed to the PDF parser: %v", err)
	}
}
