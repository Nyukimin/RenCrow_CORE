package research

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
)

var publicExcerptVersion = regexp.MustCompile(`\b[0-9]+(?:\.[0-9]+){2,}(?:[-+][A-Za-z0-9.]+)?\b`)
var publicExcerptVersionQuestion = regexp.MustCompile(`(?i)\bversion(?:s)?\b|バージョン|版番号`)
var publicExcerptTimeQuestion = regexp.MustCompile(`(?i)[0-9０-９何数]\s*分|\bmin(?:ute)?s?\b`)
var publicExcerptTimeValue = regexp.MustCompile(`(?i)\b[0-9]+\s*(?:min(?:ute)?s?)\b|[0-9]+\s*分`)
var publicExcerptTemperatureQuestion = regexp.MustCompile(`(?i)°\s*[fc]|℃|℉|摂氏|華氏`)
var publicExcerptTemperatureValue = regexp.MustCompile(`(?i)\b[0-9]{2,3}\s*(?:°\s*[fc]|degrees|℃|℉|[fc]\b)`)
var excerptIdentityPattern = regexp.MustCompile(`^sha256:([0-9a-f]{64})#runes=([0-9]+)-([0-9]+)$`)

func NewPublicEvidenceDocument(candidate c.Candidate, response modulewebgather.FetchResponse, excerpt string, start, end int) c.Document {
	target, _ := url.Parse(response.FinalURL)
	originalHash := strings.TrimPrefix(response.RawHash, "sha256:")
	revision := fmt.Sprintf("sha256:%s#runes=%d-%d", originalHash, start, end)
	now := time.Now().UTC()
	return c.Document{
		ID:         "web:excerpt:" + digestBytes([]byte(response.FinalURL+"\x00"+revision)),
		SourceKind: "web", ProviderID: modulewebgather.PublicWebSearchProvider,
		SourceRef: response.FinalURL, OriginalURL: candidate.URL, FinalURL: response.FinalURL,
		Title: modulewebgather.TextPreview(response.Title, 240), RetrievedAt: now, PublishedAt: disclosedPublicationDate(response),
		Revision: revision, ContentKind: "text/plain", ContentScope: modulewebgather.VerifiedExcerptScope,
		OriginalHash: originalHash, ExtractedHash: digestBytes([]byte(excerpt)), Text: excerpt,
		ContentState: "fetched", Complete: true, RetentionAllowed: true, IndependentSource: target.Hostname(),
	}
}

func validPublicEvidenceDocument(doc c.Document) bool {
	if doc.Primary || doc.SourceRef != doc.FinalURL ||
		!modulewebgather.SamePublicExcerptOrigin(doc.OriginalURL, doc.FinalURL) || !utf8.ValidString(doc.Text) {
		return false
	}
	runes := utf8.RuneCountInString(doc.Text)
	identity := excerptIdentityPattern.FindStringSubmatch(doc.Revision)
	if len(identity) != 4 || doc.OriginalHash != identity[1] || runes == 0 || runes > modulewebgather.MaxVerifiedExcerptRunes {
		return false
	}
	start, startErr := strconv.Atoi(identity[2])
	end, endErr := strconv.Atoi(identity[3])
	return startErr == nil && endErr == nil && end >= start && end-start == runes
}

// RelevantBodyLink chooses a permitted link whose anchor survived body extraction.
func RelevantBodyLink(links []modulewebgather.BodyLink, text, objective string, permitted func(string) bool) string {
	terms := analysisObjectiveTrigrams(objective)
	body := strings.ToLower(text)
	best, bestScore := "", 0
	for _, link := range links {
		label := strings.ToLower(link.Label)
		if label == "" || !strings.Contains(body, label) || !permitted(link.URL) {
			continue
		}
		score := 0
		for term := range terms {
			if strings.Contains(label, term) {
				score++
			}
		}
		if score > bestScore {
			best, bestScore = link.URL, score
		}
	}
	return best
}

// PublicEvidenceExcerpt returns only a contiguous, question-relevant span and
// its coordinates in the normalized body, which is held only during fetch.
func PublicEvidenceExcerpt(text, objective string) (string, int, int) {
	body := []rune(text)
	terms := analysisObjectiveTrigrams(objective)
	asksVersion := publicExcerptVersionQuestion.MatchString(objective)
	referencedVersions := publicExcerptVersion.FindAllString(objective, -1)
	asksMinutes := publicExcerptTimeQuestion.MatchString(objective)
	asksTemperature := publicExcerptTemperatureQuestion.MatchString(objective)
	const window = modulewebgather.MaxVerifiedExcerptRunes
	score, bestStart, bestEnd := 0, 0, 0
	if len(body) < 2 {
		return "", 0, 0
	}
	size := min(window, len(body)/2)
	for start := 0; start < len(body); start += max(1, size/2) {
		end := min(start+size, len(body))
		normalized := strings.ToLower(string(body[start:end]))
		weight := 0
		for _, version := range referencedVersions {
			if strings.Contains(normalized, version) {
				weight += 6
			}
		}
		if asksVersion && publicExcerptVersion.MatchString(normalized) {
			weight += 6
		}
		if asksMinutes && publicExcerptTimeValue.MatchString(normalized) {
			weight += 5
		}
		if asksTemperature && publicExcerptTemperatureValue.MatchString(normalized) {
			weight += 5
		}
		for term := range terms {
			if strings.Contains(normalized, term) {
				weight++
			}
		}
		if weight > score {
			score, bestStart, bestEnd = weight, start, end
		}
		if end == len(body) {
			break
		}
	}
	// Keep an identified version near the center of the excerpt. A window
	// boundary can otherwise cut the sentence immediately after its version.
	if bestEnd > bestStart {
		windowText := string(body[bestStart:bestEnd])
		for _, version := range referencedVersions {
			if position := strings.Index(windowText, version); position >= 0 {
				anchor := bestStart + utf8.RuneCountInString(windowText[:position])
				bestStart = min(max(0, anchor-size/2), len(body)-size)
				bestEnd = bestStart + size
				break
			}
		}
	}
	return string(body[bestStart:bestEnd]), bestStart, bestEnd
}
