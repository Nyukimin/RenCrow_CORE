package research

import (
	"context"
	"strings"
	"testing"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
)

func TestResearchPDFProvenanceSurvivesOwnerCacheAndStaging(t *testing.T) {
	const originalURL = "https://example.org/source"
	const finalURL = "https://example.org/source.pdf"
	const text = "第一頁\n\n第二頁"
	hash := digestBytes([]byte(text))
	fetch := &fetchStub{result: modulewebgather.FetchResponse{
		Status: "ok", FinalURL: finalURL, ContentType: "application/pdf", RawHash: hash,
		ExtractedText: text, ExtractedChars: 8,
		PDF: &modulewebgather.PDFExtraction{
			OriginalHash: strings.Repeat("a", 64),
			Pages:        []modulewebgather.PDFTextRange{{Page: 1, Start: 0, End: 3}, {Page: 2, Start: 5, End: 8}},
		},
	}}
	ctx := context.Background()
	staging := &stagingStub{}
	adapter := NewAdapters(nil, fetch, staging).WithSourcePolicy(func(context.Context, c.Candidate) (bool, bool) { return true, true })
	candidate := c.Candidate{URL: originalURL, SourceKind: "web", ProviderID: "direct"}
	result, err := adapter.Acquire(ctx, candidate)
	if err != nil || result.Document.OriginalURL != originalURL || result.Document.FinalURL != finalURL ||
		result.Document.OriginalHash != fetch.result.PDF.OriginalHash || len(result.Document.PDFPages) != 2 {
		t.Fatalf("acquired PDF = %+v, error = %v", result, err)
	}
	envelope := c.Envelope{RunID: "run_test", DataScope: "public"}
	request := engine.CommitRequest{
		Envelope: envelope, Target: c.SaveTarget{Target: KnowledgeStagingTarget},
		Document: &result.Document, Digest: hash, IdempotencyKey: IdempotencyKey(envelope.RunID, KnowledgeStagingTarget, "", hash),
	}
	receipt, err := adapter.Commit(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.Verify(ctx, envelope, receipt); err != nil {
		t.Fatal(err)
	}
	cache := fetch.result
	cache.ExtractedText = ""
	if got, ok := adapter.stagedBodyForCacheHit(ctx, envelope, candidate, originalURL, cache); !ok || got.text != text {
		t.Fatalf("PDF body with matching provenance was not reused: %+v", got)
	}
	cache.PDF = nil
	if _, ok := adapter.stagedBodyForCacheHit(ctx, envelope, candidate, originalURL, cache); ok {
		t.Fatal("PDF cache without page provenance reused staging text")
	}
	fetch.result.PDF = nil
	if got, err := adapter.Acquire(ctx, candidate); err == nil || got.Code != "pdf_unreadable" {
		t.Fatalf("PDF without page provenance became an unpaginated document: %+v, %v", got, err)
	}
	staging.item.Meta["pdf_pages_v1"] = "[]"
	if _, err := adapter.Verify(ctx, envelope, receipt); err == nil {
		t.Fatal("PDF receipt accepted a staging record with no page ranges")
	}
}
