package webgather

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	researchcontract "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
)

const (
	maxResearchPDFPages = researchcontract.MaxWebPDFPages
	maxResearchPDFText  = 96 << 10
	maxResearchPDFWire  = 6*maxResearchPDFText + 4096
)

//go:embed research_pdf_text.py
var researchPDFTextScript string

type researchPDFPages struct {
	Count int        `json:"page_count"`
	Pages []pageText `json:"pages"`
}

type pageText struct {
	Number int    `json:"page"`
	Text   string `json:"text"`
}

type readPDFPages func(ctx context.Context, data []byte) (researchPDFPages, error)

type researchPDFExtractor struct {
	web  *BasicExtractor
	read readPDFPages
}

func NewResearchExtractor(python string) modulewebgather.Extractor {
	return &researchPDFExtractor{
		web:  NewBasicExtractor(),
		read: readResearchPDF(python),
	}
}

func (e *researchPDFExtractor) Extract(ctx context.Context, artifact modulewebgather.FetchArtifact, name string) (modulewebgather.ExtractedDocument, error) {
	if !strings.EqualFold(artifact.ContentType, "application/pdf") {
		return e.web.Extract(ctx, artifact, name)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if artifact.StatusCode == 206 {
		return modulewebgather.ExtractedDocument{}, modulewebgather.NewError(modulewebgather.ErrPDFUnreadable, "partial HTTP PDF body cannot establish complete text")
	}
	if !bytes.HasPrefix(artifact.Body, []byte("%PDF-")) {
		return modulewebgather.ExtractedDocument{}, modulewebgather.NewError(modulewebgather.ErrPDFUnreadable, "HTTP body has no PDF header")
	}
	if int64(len(artifact.Body)) > modulewebgather.DefaultFetchPolicy().MaxBodyBytes {
		return modulewebgather.ExtractedDocument{}, modulewebgather.NewError(modulewebgather.ErrPDFLimit, "PDF body exceeds the reading limit")
	}
	primary, err := e.read(ctx, artifact.Body)
	if err != nil {
		return modulewebgather.ExtractedDocument{}, err
	}
	if !validPDFPages(primary) {
		return modulewebgather.ExtractedDocument{}, modulewebgather.NewError(modulewebgather.ErrPDFUnreadable, "invalid PDF extraction response")
	}
	return extractedResearchPDF(artifact, primary)
}

func validPDFPages(result researchPDFPages) bool {
	if result.Count < 1 || result.Count > maxResearchPDFPages || len(result.Pages) != result.Count {
		return false
	}
	for i, page := range result.Pages {
		if page.Number != i+1 {
			return false
		}
	}
	return true
}

func extractedResearchPDF(artifact modulewebgather.FetchArtifact, result researchPDFPages) (modulewebgather.ExtractedDocument, error) {
	var text strings.Builder
	original := sha256.Sum256(artifact.Body)
	provenance := &modulewebgather.PDFExtraction{OriginalHash: hex.EncodeToString(original[:])}
	offset := 0
	for _, page := range result.Pages {
		body := strings.TrimSpace(page.Text)
		if body == "" {
			continue
		}
		if text.Len() > 0 {
			text.WriteString("\n\n")
			offset += 2
		}
		if len(body) > maxResearchPDFText-text.Len() {
			return modulewebgather.ExtractedDocument{}, modulewebgather.NewError(modulewebgather.ErrPDFLimit, "PDF text exceeds the reading limit")
		}
		end := offset + utf8.RuneCountInString(body)
		provenance.Pages = append(provenance.Pages, modulewebgather.PDFTextRange{Page: page.Number, Start: offset, End: end})
		text.WriteString(body)
		offset = end
	}
	if text.Len() == 0 {
		return modulewebgather.ExtractedDocument{}, modulewebgather.NewError(modulewebgather.ErrPDFNoText, "PDF has no extractable text")
	}
	return modulewebgather.ExtractedDocument{Text: text.String(), CanonicalURL: artifact.FinalURL, Extractor: "pdfium", PDF: provenance}, nil
}

func readResearchPDF(python string) readPDFPages {
	return func(ctx context.Context, body []byte) (researchPDFPages, error) {
		if python == "" || !filepath.IsAbs(python) {
			return researchPDFPages{}, modulewebgather.NewError(modulewebgather.ErrPDFUnreadable, "absolute Research PDF Python executable is not configured")
		}
		cmd := exec.CommandContext(ctx, python, "-I", "-c", researchPDFTextScript, strconv.Itoa(maxResearchPDFPages), strconv.Itoa(maxResearchPDFText))
		cmd.Stdin = bytes.NewReader(body)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
		cmd.WaitDelay = time.Second
		stdout, err := cmd.StdoutPipe()
		if err != nil || cmd.Start() != nil {
			return researchPDFPages{}, modulewebgather.NewError(modulewebgather.ErrPDFUnreadable, "Research PDF parser is unavailable")
		}
		raw, readErr := io.ReadAll(io.LimitReader(stdout, maxResearchPDFWire+1))
		if readErr != nil || len(raw) > maxResearchPDFWire {
			_ = cmd.Process.Kill()
		}
		waitErr := cmd.Wait()
		if ctx.Err() != nil {
			return researchPDFPages{}, ctx.Err()
		}
		var exit *exec.ExitError
		if len(raw) > maxResearchPDFWire || (errors.As(waitErr, &exit) && exit.ExitCode() == 4) {
			return researchPDFPages{}, modulewebgather.NewError(modulewebgather.ErrPDFLimit, "PDF parse exceeded its reading bounds")
		}
		var result researchPDFPages
		if waitErr != nil || readErr != nil || json.Unmarshal(raw, &result) != nil {
			return researchPDFPages{}, modulewebgather.NewError(modulewebgather.ErrPDFUnreadable, "PDF parse or parser dependency failed")
		}
		return result, nil
	}
}
