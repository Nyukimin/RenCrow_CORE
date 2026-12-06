package research

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/provider"
)

const (
	analysisEndpointPath          = "/v1/research/analyze"
	analysisProfileRevisionHeader = "X-RenCrow-Research-Profile-Revision"
	analysisMaxRequestBytes       = 128 * 1024
	analysisMaxResponseBytes      = 1 * 1024 * 1024
	analysisHTTPTimeout           = 45 * time.Second
	analysisEngineRevision        = "gateway_research_analysis.v3"
	analysisMaxClaims             = 8
	analysisMaxClaimTextRunes     = 600
	analysisMaxParagraphIDs       = 3
	analysisMaxUnresolved         = 8
	analysisWikiLeadRunes         = 1600
	analysisWikiWindowRunes       = 600
	analysisWikiRelevantWindows   = 3
)

var errAnalysisUnavailable = errors.New("research analysis: unavailable")

var trailingCitationRequest = regexp.MustCompile(`([。！!？?、,])[ \t　]*(?:(?:発言|引用|記述)の)?出典(?:の)?(?i:URL)?(?:も|を)(?:教えて|示して)(?:ください)?[。！!？? \t　]*$`)

type HTTPAnalysisPort struct {
	endpoint string
	aliasRef string
	client   *http.Client
}

type analysisParagraph struct {
	ID         string `json:"id"`
	DocumentID string `json:"document_id"`
	SourceURL  string `json:"source_url,omitempty"`
	BodyLink   string `json:"body_link,omitempty"`
	Text       string `json:"text"`
}

type paragraphSource struct {
	documentID string
	hash       string
	start      int
	end        int
	page       int
}

type documentUnderstandingInput struct {
	Question   string              `json:"question"`
	Language   string              `json:"language"`
	Paragraphs []analysisParagraph `json:"paragraphs"`
}

type modelClaim struct {
	ID           string   `json:"id"`
	Text         string   `json:"text"`
	ParagraphIDs []string `json:"paragraph_ids"`
}

type documentUnderstandingOutput struct {
	Claims     []modelClaim `json:"claims"`
	Unresolved []string     `json:"unresolved"`
}

type claimCheckInput struct {
	Question   string              `json:"question"`
	Language   string              `json:"language"`
	Claims     []modelClaim        `json:"claims"`
	Paragraphs []analysisParagraph `json:"paragraphs"`
}

type modelClaimCheck struct {
	ClaimID      string   `json:"claim_id"`
	Verdict      string   `json:"verdict"`
	ParagraphIDs []string `json:"paragraph_ids"`
}

type claimCheckOutput struct {
	Checks []modelClaimCheck `json:"checks"`
}

type analysisWireRequest struct {
	AliasRef  string               `json:"alias_ref"`
	Operation string               `json:"operation"`
	Input     any                  `json:"input"`
	RenCrow   analysisWireMetadata `json:"rencrow"`
}

type analysisWireMetadata struct {
	RequestID string `json:"request_id,omitempty"`
	TraceID   string `json:"trace_id,omitempty"`
	TaskID    string `json:"task_id,omitempty"`
	RunID     string `json:"run_id,omitempty"`
}

type analysisChatResponse struct {
	ID                string               `json:"id"`
	Object            string               `json:"object"`
	Created           int64                `json:"created,omitempty"`
	Model             string               `json:"model"`
	Choices           []analysisChatChoice `json:"choices"`
	Usage             json.RawMessage      `json:"usage,omitempty"`
	SystemFingerprint string               `json:"system_fingerprint,omitempty"`
	ServiceTier       string               `json:"service_tier,omitempty"`
}

type analysisChatChoice struct {
	Index        int                 `json:"index"`
	Message      analysisChatMessage `json:"message"`
	FinishReason string              `json:"finish_reason"`
}

type analysisChatMessage struct {
	Role             string            `json:"role"`
	Content          string            `json:"content"`
	ReasoningContent string            `json:"reasoning_content,omitempty"`
	ToolCalls        []json.RawMessage `json:"tool_calls,omitempty"`
}

func NewHTTPAnalysisPort(baseURL, aliasRef string, client *http.Client) (*HTTPAnalysisPort, error) {
	baseURL = strings.TrimSpace(baseURL)
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") || !localGatewayHost(parsed.Hostname()) || (parsed.Path != "" && parsed.Path != "/") ||
		strings.TrimSpace(aliasRef) != aliasRef || !validResearchAlias(aliasRef) || client == nil {
		return nil, errors.New("research analysis: invalid Gateway configuration")
	}
	copyClient := *client
	if copyClient.Timeout <= 0 || copyClient.Timeout > analysisHTTPTimeout {
		copyClient.Timeout = analysisHTTPTimeout
	}
	copyClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	endpointURL := *parsed
	endpointURL.Path = analysisEndpointPath
	endpointURL.RawPath = ""
	return &HTTPAnalysisPort{endpoint: endpointURL.String(), aliasRef: aliasRef, client: &copyClient}, nil
}

func localGatewayHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

func validResearchAlias(alias string) bool {
	if alias == "" || alias[0] < 'a' || alias[0] > 'z' {
		return false
	}
	for _, r := range alias[1:] {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func (p *HTTPAnalysisPort) Analyze(ctx context.Context, request engine.AnalysisRequest) (contract.Analysis, error) {
	result := contract.Analysis{SchemaVersion: "rencrow.research.analysis.v1", CollectionHash: request.CollectionHash, EngineRevision: analysisEngineRevision}
	if p == nil || p.client == nil || p.endpoint == "" || p.aliasRef == "" || ctx == nil {
		return result, fmt.Errorf("%w: port and context are required", errAnalysisUnavailable)
	}
	if request.MaxCalls < 2 {
		return result, fmt.Errorf("%w: two analysis calls are required", errAnalysisUnavailable)
	}
	paragraphs, sources, err := buildAnalysisParagraphs(ctx, request.Collection, request.Objective)
	if err != nil {
		return result, fmt.Errorf("%w: %v", errAnalysisUnavailable, err)
	}
	if len(paragraphs) == 0 {
		return result, fmt.Errorf("%w: collection has no complete text paragraphs", errAnalysisUnavailable)
	}
	language := strings.TrimSpace(request.Language)
	if language == "" {
		language = "ja"
	}
	question := strings.TrimSpace(request.Objective)
	if question == "" {
		return result, fmt.Errorf("%w: research objective is empty", errAnalysisUnavailable)
	}
	question = analysisQuestion(question, paragraphs)
	if slices.ContainsFunc(request.Collection.Documents, isMediaWikiWebRevision) {
		question += "\nKeep claims focused on the facts the question requests. Include background only when needed to identify the subject or support the answer."
	}
	hasVerifiedExcerpt := slices.ContainsFunc(request.Collection.Documents, func(document contract.Document) bool {
		return document.ContentScope == modulewebgather.VerifiedExcerptScope
	})
	if hasVerifiedExcerpt || slices.ContainsFunc(request.Collection.Documents, func(document contract.Document) bool {
		return document.ProviderID == modulewebgather.RegisteredPrimaryProvider
	}) {
		question = focusedSourceQuestion(question, language)
	}
	if hasVerifiedExcerpt {
		question += "\nEach claim should answer one explicitly requested fact. Omit qualifiers and background details that were not requested. Preserve exact numbers, ranges, and units as written. Check each requested value against the original passage separately."
	}
	if slices.ContainsFunc(request.Collection.Documents, func(document contract.Document) bool {
		return document.ProviderID == modulewebgather.GoogleCustomSearchProvider
	}) {
		question += "\nThe collection metadata records that Google Custom Search discovered a source used for verification in this run. The report attaches its verified source URL. Assess the requested subject facts against the supplied paragraphs. Search activity and citation formatting are handled by the runtime."
	}
	metadata := analysisWireMetadata{RequestID: request.Envelope.RequestID, TraceID: request.Envelope.TraceID, TaskID: request.Envelope.TaskID, RunID: request.Envelope.RunID}
	understandingQuestion := question
	if request.FollowUpEnabled {
		understandingQuestion = followUpUnderstandingQuestion(question, request)
		for index, paragraph := range paragraphs {
			paragraphs[index].BodyLink = request.BodyLinks[paragraph.DocumentID]
		}
	}
	firstInput := documentUnderstandingInput{Question: understandingQuestion, Language: language, Paragraphs: paragraphs}
	firstRequest, err := p.encodeRequest("document_understanding", firstInput, metadata)
	if err != nil {
		return result, fmt.Errorf("%w: %v", errAnalysisUnavailable, err)
	}
	firstResponse, revision, err := p.call(ctx, firstRequest)
	if err != nil {
		result.Calls = 1
		return result, fmt.Errorf("research analysis document_understanding: %w", err)
	}
	result.Calls = 1
	result.EngineRevision = analysisEngineRevision + "@" + revision
	var understood documentUnderstandingOutput
	if err := decodeStrictAnalysisJSON(firstResponse, &understood); err != nil {
		return result, fmt.Errorf("research analysis document_understanding response: %w", err)
	}
	if understood.Claims == nil || understood.Unresolved == nil {
		return result, errors.New("research analysis document_understanding response requires claims and unresolved arrays")
	}
	if len(understood.Unresolved) > analysisMaxUnresolved {
		return result, fmt.Errorf("research analysis document_understanding response: unresolved exceeds %d items", analysisMaxUnresolved)
	}
	if err := validateModelClaims(understood.Claims, sources); err != nil {
		return result, fmt.Errorf("research analysis document_understanding response: %w", err)
	}
	for index, unresolved := range understood.Unresolved {
		if utf8.RuneCountInString(unresolved) > analysisMaxClaimTextRunes {
			return result, fmt.Errorf("research analysis document_understanding response: unresolved item exceeds %d Unicode characters", analysisMaxClaimTextRunes)
		}
		unresolved = strings.TrimSpace(unresolved)
		if unresolved == "" {
			return result, errors.New("research analysis document_understanding response has an empty unresolved item")
		}
		if request.FollowUpEnabled {
			unresolved = researchIssueLabel(unresolved, sources)
			understood.Unresolved[index] = unresolved
		}
		result.Unresolved = append(result.Unresolved, unresolved)
	}
	var assessment followUpAssessment
	if request.FollowUpEnabled {
		assessment = assessFollowUpSuggestions(request, understood, paragraphs, sources)
		if request.AllowFollowUp && assessment.linkClue == nil && assessment.queryClue == nil && request.MaxCalls >= result.Calls+2 {
			issues := appendUniqueResearchIssues(slices.Clone(result.Unresolved), assessment.missing...)
			if len(issues) > 0 {
				refined, clueRevision, err := p.refineFollowUpQuery(ctx, request, paragraphs, metadata)
				result.Calls++
				if err == nil && clueRevision == revision {
					assessment.addRefinedClue(refined.Query, issues[0], request, paragraphs, sources)
				}
			}
		}
		if len(assessment.checks) == 0 {
			err := assessment.apply(&result, []modelClaimCheck{}, sources)
			return result, err
		}
		question += "\nEvaluate each supplied check separately against the fetched paragraphs. Apply the original question's title, named person, edition, time and statement constraints. For each check cite the paragraph IDs where you found direct support. Do not transfer support from a different work or edition. For the assertion check, the named excerpt itself must support the answer. A clue check only checks the identifiers or body link as stated in its claim, so it does not require the requested answer to be present."
		understood.Claims = assessment.checks
	}
	if len(understood.Claims) == 0 {
		result.Unresolved = append(result.Unresolved, "document_understanding returned no claims")
		result.Coverage = "incomplete"
		return result, nil
	}
	secondInput := claimCheckInput{Question: question, Language: language, Claims: understood.Claims, Paragraphs: paragraphs}
	secondRequest, err := p.encodeRequest("claim_evidence_check", secondInput, metadata)
	if err != nil {
		return result, fmt.Errorf("%w: %v", errAnalysisUnavailable, err)
	}
	secondResponse, secondRevision, err := p.call(ctx, secondRequest)
	result.Calls++
	if err != nil {
		return result, fmt.Errorf("research analysis claim_evidence_check: %w", err)
	}
	if revision != secondRevision {
		return result, errors.New("research analysis profile revision changed between analysis calls")
	}
	var checked claimCheckOutput
	if err := decodeStrictAnalysisJSON(secondResponse, &checked); err != nil {
		return result, fmt.Errorf("research analysis claim_evidence_check response: %w", err)
	}
	if request.FollowUpEnabled {
		if err := assessment.apply(&result, checked.Checks, sources); err != nil {
			return result, fmt.Errorf("research analysis claim_evidence_check response: %w", err)
		}
		return result, nil
	}
	if checked.Checks == nil {
		return result, errors.New("research analysis claim_evidence_check response requires checks array")
	}
	claims, unresolved, err := verifyClaimChecks(understood.Claims, checked.Checks, sources)
	if err != nil {
		return result, fmt.Errorf("research analysis claim_evidence_check response: %w", err)
	}
	result.Claims = claims
	result.Unresolved = append(result.Unresolved, unresolved...)
	if len(result.Unresolved) > 0 || len(result.Claims) == 0 || len(result.Claims) != len(understood.Claims) {
		result.Coverage = "incomplete"
		return result, nil
	}
	result.Coverage = "complete"
	return result, nil
}

func focusedSourceQuestion(question, language string) string {
	if (strings.EqualFold(language, "ja") || strings.HasPrefix(strings.ToLower(language), "ja-")) &&
		strings.ContainsFunc(question, func(r rune) bool { return unicode.In(r, unicode.Hiragana, unicode.Katakana) }) {
		return question + "\n質問で求められた事実に絞り、日本語で記述してください。規格名、識別子、出典URLは原文のまま保持してください。"
	}
	return question + "\nReport only the facts asked for. Keep standard names, identifiers, and source URLs verbatim."
}

// The report renderer attaches the verified source URL for each cited paragraph.
func analysisQuestion(objective string, paragraphs []analysisParagraph) string {
	if slices.ContainsFunc(paragraphs, func(paragraph analysisParagraph) bool { return paragraph.SourceURL == "" }) {
		return objective
	}
	factualObjective := trailingCitationRequest.ReplaceAllString(objective, "$1")
	if factualObjective == objective {
		return objective
	}
	return strings.TrimRight(factualObjective, "、, \t　")
}

func (p *HTTPAnalysisPort) encodeRequest(operation string, input any, metadata analysisWireMetadata) ([]byte, error) {
	body, err := json.Marshal(analysisWireRequest{AliasRef: p.aliasRef, Operation: operation, Input: input, RenCrow: metadata})
	if err != nil {
		return nil, err
	}
	if len(body) > analysisMaxRequestBytes {
		return nil, errors.New("complete research input exceeds Gateway 128 KiB request limit")
	}
	return body, nil
}

func (p *HTTPAnalysisPort) call(ctx context.Context, body []byte) (json.RawMessage, string, error) {
	requestContext, cancel := context.WithTimeout(ctx, analysisHTTPTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestContext, http.MethodPost, p.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, "", err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response, err := p.client.Do(request)
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("Gateway returned HTTP %d", response.StatusCode)
	}
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return nil, "", errors.New("Gateway response is not application/json")
	}
	revision := response.Header.Get(analysisProfileRevisionHeader)
	if !validResearchRevision(revision) {
		return nil, "", errors.New("Gateway response omitted a valid research profile revision")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, analysisMaxResponseBytes+1))
	if err != nil || len(data) > analysisMaxResponseBytes {
		return nil, "", errors.New("Gateway response exceeds the bounded response size")
	}
	var chat analysisChatResponse
	if err := decodeStrictAnalysisJSON(data, &chat); err != nil {
		return nil, "", fmt.Errorf("decode Gateway response: %w", err)
	}
	if chat.ID == "" || chat.Object != "chat.completion" || chat.Model == "" || len(chat.Choices) != 1 || chat.Choices[0].Index != 0 || chat.Choices[0].Message.Role != "assistant" || chat.Choices[0].FinishReason != "stop" {
		return nil, "", errors.New("Gateway response did not contain one completed assistant choice")
	}
	message := chat.Choices[0].Message
	if strings.TrimSpace(message.Content) == "" || len(message.ToolCalls) != 0 {
		return nil, "", errors.New("Gateway response has empty content or tool calls")
	}
	return json.RawMessage(message.Content), revision, nil
}

func validResearchRevision(revision string) bool {
	return validResearchAlias(revision)
}

func decodeStrictAnalysisJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("JSON value has trailing data")
	}
	return nil
}

func buildAnalysisParagraphs(ctx context.Context, collection contract.Collection, objective string) ([]analysisParagraph, map[string]paragraphSource, error) {
	if len(collection.Documents) == 0 {
		return nil, nil, errors.New("collection has no documents")
	}
	paragraphs := make([]analysisParagraph, 0)
	sources := make(map[string]paragraphSource)
	documentIDs := make(map[string]struct{}, len(collection.Documents))
	inputBytes := 0
	for _, document := range collection.Documents {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if strings.TrimSpace(document.ID) == "" || strings.TrimSpace(document.Text) == "" {
			return nil, nil, errors.New("collection contains a document without ID or complete text")
		}
		if _, duplicate := documentIDs[document.ID]; duplicate {
			return nil, nil, fmt.Errorf("collection repeats document %q", document.ID)
		}
		documentIDs[document.ID] = struct{}{}
		digest := sha256.Sum256([]byte(document.Text))
		if document.ExtractedHash != hex.EncodeToString(digest[:]) {
			return nil, nil, fmt.Errorf("document %q text does not match its extracted hash", document.ID)
		}
		segments, err := analysisDocumentParagraphs(document, objective)
		if err != nil {
			return nil, nil, err
		}
		if len(segments) == 0 {
			return nil, nil, fmt.Errorf("document %q contains no nonempty paragraph", document.ID)
		}
		var sourceURL string
		if document.Complete {
			// Keep fetched provenance separate from page text. A local document
			// without an HTTP(S) source still contributes its hashed paragraphs.
			sourceURL, _ = canonicalHTTPURL(document.FinalURL)
		}
		for _, segment := range segments {
			if len(segment.text) > analysisMaxRequestBytes-inputBytes {
				return nil, nil, errors.New("collection passages exceed Gateway 128 KiB request limit")
			}
			inputBytes += len(segment.text)
			id := fmt.Sprintf("p%06d", len(paragraphs)+1)
			paragraphs = append(paragraphs, analysisParagraph{ID: id, DocumentID: document.ID, SourceURL: sourceURL, Text: segment.text})
			sources[id] = paragraphSource{documentID: document.ID, hash: document.ExtractedHash, start: segment.start, end: segment.end, page: segment.page}
		}
	}
	return paragraphs, sources, nil
}

type paragraphSegment struct {
	text       string
	start, end int
	page       int
}

func analysisDocumentParagraphs(document contract.Document, objective string) ([]paragraphSegment, error) {
	if isMediaWikiWebRevision(document) {
		return mediaWikiAnalysisPassages(document.Text, objective), nil
	}
	if len(document.PDFPages) == 0 {
		return splitAnalysisParagraphs(document.Text), nil
	}
	if err := contract.ValidatePDFTextRanges(document); err != nil {
		return nil, err
	}
	text := []rune(document.Text)
	var segments []paragraphSegment
	for _, page := range document.PDFPages {
		for _, segment := range splitAnalysisParagraphs(string(text[page.Start:page.End])) {
			segment.start += page.Start
			segment.end += page.Start
			segment.page = page.Page
			segments = append(segments, segment)
		}
	}
	return segments, nil
}

func isMediaWikiWebRevision(document contract.Document) bool {
	return document.ProviderID == provider.MediaWikiID && document.SourceKind == "web" && document.ContentScope == "revision_text"
}

// Keep the infobox and lead, then select exact article passages using shared
// character trigrams so Japanese questions do not require word boundaries.
func mediaWikiAnalysisPassages(text, objective string) []paragraphSegment {
	textRunes := []rune(text)
	leadEnd := min(len(textRunes), analysisWikiLeadRunes)
	passages := splitAnalysisParagraphs(string(textRunes[:leadEnd]))
	terms := analysisObjectiveTrigrams(objective)
	type rankedPassage struct {
		paragraphSegment
		score int
	}
	var matches []rankedPassage
	for start := leadEnd; start < len(textRunes); start += analysisWikiWindowRunes {
		end := min(start+analysisWikiWindowRunes, len(textRunes))
		body := string(textRunes[start:end])
		normalized := strings.ToLower(body)
		score := 0
		for term := range terms {
			if strings.Contains(normalized, term) {
				score++
			}
		}
		if score > 0 {
			matches = append(matches, rankedPassage{paragraphSegment{text: body, start: start, end: end}, score})
		}
	}
	slices.SortStableFunc(matches, func(a, b rankedPassage) int { return b.score - a.score })
	for _, match := range matches[:min(len(matches), analysisWikiRelevantWindows)] {
		passages = append(passages, match.paragraphSegment)
	}
	slices.SortFunc(passages, func(a, b paragraphSegment) int { return a.start - b.start })
	return passages
}

func analysisObjectiveTrigrams(objective string) map[string]bool {
	objectiveRunes := []rune(strings.ToLower(objective))
	terms := make(map[string]bool)
	for start := 0; start+3 <= len(objectiveRunes); start++ {
		term := string(objectiveRunes[start : start+3])
		if !strings.ContainsFunc(term, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }) {
			terms[term] = true
		}
	}
	return terms
}

func splitAnalysisParagraphs(text string) []paragraphSegment {
	runes := []rune(text)
	segments := make([]paragraphSegment, 0)
	start, end := -1, -1
	flush := func() {
		if start < 0 || end <= start {
			start, end = -1, -1
			return
		}
		for start < end && unicode.IsSpace(runes[start]) {
			start++
		}
		for end > start && unicode.IsSpace(runes[end-1]) {
			end--
		}
		if end > start {
			segments = append(segments, paragraphSegment{text: string(runes[start:end]), start: start, end: end})
		}
		start, end = -1, -1
	}
	lineStart := 0
	for lineStart <= len(runes) {
		lineEnd := lineStart
		for lineEnd < len(runes) && runes[lineEnd] != '\n' {
			lineEnd++
		}
		contentEnd := lineEnd
		if contentEnd > lineStart && runes[contentEnd-1] == '\r' {
			contentEnd--
		}
		blank := strings.TrimSpace(string(runes[lineStart:contentEnd])) == ""
		if blank {
			flush()
		} else {
			if start < 0 {
				start = lineStart
			}
			end = contentEnd
		}
		if lineEnd == len(runes) {
			break
		}
		lineStart = lineEnd + 1
	}
	flush()
	return segments
}

func validateModelClaims(claims []modelClaim, sources map[string]paragraphSource) error {
	if len(claims) > analysisMaxClaims {
		return fmt.Errorf("claims exceeds %d items", analysisMaxClaims)
	}
	seen := make(map[string]struct{}, len(claims))
	for _, claim := range claims {
		if strings.TrimSpace(claim.ID) == "" || strings.TrimSpace(claim.Text) == "" {
			return errors.New("claim requires ID and text")
		}
		if utf8.RuneCountInString(claim.Text) > analysisMaxClaimTextRunes {
			return fmt.Errorf("claim text exceeds %d Unicode characters", analysisMaxClaimTextRunes)
		}
		if _, duplicate := seen[claim.ID]; duplicate {
			return fmt.Errorf("duplicate claim ID %q", claim.ID)
		}
		seen[claim.ID] = struct{}{}
		if claim.ParagraphIDs == nil {
			return fmt.Errorf("claim %q has no paragraph ID array", claim.ID)
		}
		if err := validateParagraphIDList(claim.ParagraphIDs, sources); err != nil {
			return fmt.Errorf("claim %q: %w", claim.ID, err)
		}
	}
	return nil
}

func validateParagraphIDList(ids []string, sources map[string]paragraphSource) error {
	if len(ids) > analysisMaxParagraphIDs {
		return fmt.Errorf("paragraph IDs exceeds %d items", analysisMaxParagraphIDs)
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := sources[id]; !ok {
			return fmt.Errorf("paragraph ID %q is not in the supplied collection", id)
		}
		if _, duplicate := seen[id]; duplicate {
			return fmt.Errorf("paragraph ID %q is duplicated", id)
		}
		seen[id] = struct{}{}
	}
	return nil
}

func verifyClaimChecks(claims []modelClaim, checks []modelClaimCheck, sources map[string]paragraphSource) ([]contract.Claim, []string, error) {
	if len(checks) > analysisMaxClaims {
		return nil, nil, fmt.Errorf("checks exceeds %d items", analysisMaxClaims)
	}
	claimsByID := make(map[string]modelClaim, len(claims))
	for _, claim := range claims {
		claimsByID[claim.ID] = claim
	}
	checksByID := make(map[string]modelClaimCheck, len(checks))
	for _, check := range checks {
		if _, ok := claimsByID[check.ClaimID]; !ok {
			return nil, nil, fmt.Errorf("check references unknown claim %q", check.ClaimID)
		}
		if _, duplicate := checksByID[check.ClaimID]; duplicate {
			return nil, nil, fmt.Errorf("duplicate check for claim %q", check.ClaimID)
		}
		if check.ParagraphIDs == nil {
			return nil, nil, fmt.Errorf("check for claim %q has no paragraph ID array", check.ClaimID)
		}
		if err := validateParagraphIDList(check.ParagraphIDs, sources); err != nil {
			return nil, nil, fmt.Errorf("check for claim %q: %w", check.ClaimID, err)
		}
		switch check.Verdict {
		case "supported", "contradicted", "insufficient":
		default:
			return nil, nil, fmt.Errorf("check for claim %q has invalid verdict %q", check.ClaimID, check.Verdict)
		}
		checksByID[check.ClaimID] = check
	}
	verified := make([]contract.Claim, 0, len(claims))
	unresolved := make([]string, 0)
	for _, claim := range claims {
		check, ok := checksByID[claim.ID]
		if !ok {
			unresolved = append(unresolved, "No evidence check returned for claim: "+claim.Text)
			continue
		}
		if check.Verdict != "supported" || len(check.ParagraphIDs) == 0 {
			unresolved = append(unresolved, "Claim "+claim.ID+" was not supported ("+check.Verdict+"): "+claim.Text)
			continue
		}
		evidence := make([]contract.EvidenceRef, 0, len(check.ParagraphIDs))
		for _, id := range check.ParagraphIDs {
			source := sources[id]
			locator := fmt.Sprintf("characters:%d-%d", source.start, source.end)
			if source.page > 0 {
				locator = contract.PDFPageLocator(source.page, source.start, source.end)
			}
			evidence = append(evidence, contract.EvidenceRef{
				DocumentID: source.documentID, ArtifactHash: source.hash,
				Start: source.start, End: source.end, Locator: locator,
			})
		}
		verified = append(verified, contract.Claim{Text: strings.TrimSpace(claim.Text), Evidence: evidence, Verified: true})
	}
	return verified, unresolved, nil
}
