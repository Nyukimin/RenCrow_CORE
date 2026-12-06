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

// PublicEvidenceExcerpt returns only a contiguous, question-relevant span and
// its coordinates in the normalized body, which is held only during fetch.
func PublicEvidenceExcerpt(text, objective string) (string, int, int) {
	body := []rune(text)
	terms := analysisObjectiveTrigrams(objective)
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
	return string(body[bestStart:bestEnd]), bestStart, bestEnd
}
