package research

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
)

// SelectPublicEvidence asks the existing local analysis profile to identify
// original body passages. The result is limited to offsets into the fetch;
// model-generated text and uncited passages never enter the collection.
func (p *HTTPAnalysisPort) SelectPublicEvidence(ctx context.Context, input engine.AcquisitionRequest, url, body string, hint int) (string, int, int, error) {
	if p == nil || input.ReserveAnalysisCall == nil || ctx.Err() != nil {
		return "", 0, 0, nil
	}
	runes := []rune(body)
	paragraphs, sources := publicExcerptSelectionInput(url, runes, hint)
	if len(paragraphs) == 0 {
		return "", 0, 0, nil
	}
	question := analysisQuestion(input.Request.Objective, paragraphs) +
		"\nIdentify the original paragraph that most directly answers the question, even when it is in a different language. Cite one paragraph ID containing the answer. Omit background and do not infer an answer outside the supplied paragraphs."
	language := strings.TrimSpace(input.Request.Language)
	if language == "" {
		language = "ja"
	}
	env := input.Envelope
	request, err := p.encodeRequest("document_understanding", documentUnderstandingInput{
		Question: question, Language: language, Paragraphs: paragraphs,
	}, analysisWireMetadata{RequestID: env.RequestID, TraceID: env.TraceID, TaskID: env.TaskID, RunID: env.RunID})
	if err != nil {
		return "", 0, 0, nil
	}
	ok, err := input.ReserveAnalysisCall()
	if err != nil || !ok {
		return "", 0, 0, err
	}
	selectionCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	response, _, err := p.call(selectionCtx, request)
	if err != nil {
		return "", 0, 0, nil
	}
	var selected documentUnderstandingOutput
	if decodeStrictAnalysisJSON(response, &selected) != nil || validateModelClaims(selected.Claims, sources) != nil {
		return "", 0, 0, nil
	}
	for _, claim := range selected.Claims {
		if len(claim.ParagraphIDs) == 0 {
			continue
		}
		span := sources[claim.ParagraphIDs[0]]
		return string(runes[span.start:span.end]), span.start, span.end, nil
	}
	return "", 0, 0, nil
}

func publicExcerptSelectionInput(url string, body []rune, hint int) ([]analysisParagraph, map[string]paragraphSource) {
	const totalPassages = 24
	const passageRunes = 850
	sources := make(map[string]paragraphSource)
	var passages []analysisParagraph
	if len(body) < 2 {
		return passages, sources
	}
	size := min(passageRunes, len(body)/2)
	// Include the lexical hit, the opening passages, and samples across the
	// document for long pages. The input remains below the Gateway byte limit.
	stride := max(size*3/4, (len(body)-size)/(totalPassages-6))
	starts := []int{max(0, hint-size/4), 0, size / 2, size, size * 3 / 2, len(body) - size}
	for start := 0; start < len(body) && len(starts) < totalPassages; start += max(1, stride) {
		starts = append(starts, start)
	}
	used := make(map[int]bool)
	for _, start := range starts {
		end := min(start+size, len(body))
		if start >= end || used[start] || strings.TrimSpace(string(body[start:end])) == "" {
			continue
		}
		used[start] = true
		id := fmt.Sprintf("p%06d", len(passages)+1)
		passages = append(passages, analysisParagraph{ID: id, DocumentID: "transient_public_body", SourceURL: url, Text: string(body[start:end])})
		sources[id] = paragraphSource{start: start, end: end}
	}
	return passages, sources
}
