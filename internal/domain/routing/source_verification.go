package routing

import (
	"regexp"
	"strings"
)

const sourceVerificationSuffix = `[ \t　]*(?:で|から|を使って)[ \t　、,]*(?:確認|検証|照合)して(?:ください|ほしい|もらえますか)?[。！!？?、, \t　]*(?:(?:出典(?i:URL)?|根拠)(?:も|を)(?:教えて|示して)(?:ください)?[。！!？? \t　]*)?$`

var filmReleaseYearRequest = regexp.MustCompile(`^映画[ \t　]+の(?:日本公開年|日本での公開年|劇場公開年)(?:を|について)[ \t　]*(?:調べ|確認し)て(?:ください)?[。！!？?、, \t　]*(?:出典(?i:URL)?(?:も|を)(?:教えて|示して)(?:ください)?[。！!？? \t　]*)?$`)
var eigaWorkPageRequest = regexp.MustCompile(`映画[.。．]comの作品ページ` + sourceVerificationSuffix)
var sourceVerificationRequest = regexp.MustCompile(`(?:一次(?:資料|情報源)|原典|公式(?:ウェブ)?(?:ページ|サイト|資料|発表|記録|ブログ)|(?:出版社|版元|発行元|発行機関|公的機関|運営元|提供元|メーカー)の(?:公式(?:ウェブ)?)?(?:ページ|サイト|資料|発表|記録))` + sourceVerificationSuffix)
var sourcedFactRequest = regexp.MustCompile(`(?i)^[^。！？!?]+(?:[？?]|(?:ですか|ますか)。|(?:調べて|検索して)(?:ください)?[。！!、,])[ \t　]*(?:(?:発言|引用|記述)の)?(?:出典(?:の)?(?:URL)?|根拠)(?:も|を)(?:教えて|示して)(?:ください)?[。！!？? \t　]*$`)
var explicitFactLookup = regexp.MustCompile(`^[^。！？!?]+を[ \t　]*(?:調べて|検索して)(?:ください)?[。！!？? \t　]*$`)
var sourcedFactAction = regexp.MustCompile(`(?:https?://|(?:送信|投稿|公開|保存|登録|更新|修正|削除|実行)して|送って)`)
var broadLookup = regexp.MustCompile(`^(?:最新の情報|この(?:件|技術|話題))を`)
var namedSourceConstraint = regexp.MustCompile(`(?:公式|一次資料|一次情報|原典|(?:サイト|ページ|資料|発表|記録)(?:のみ|だけ|で確認|から))`)
var genericPrimaryEvidenceRequest = regexp.MustCompile(`(?:^|[を、,。 \t　])(?:一次資料|一次情報源|原典|公式資料|公式発表)` + sourceVerificationSuffix)
var namedPublisherFeedRequest = regexp.MustCompile(`の公式(?:ブログ|ニュース|お知らせ)`)

// ExplicitSourceVerification is a narrow routing rule for a positive request
// to check a fact against a discoverable primary source.
func ExplicitSourceVerification(message string) bool {
	text := sourceVerificationInstruction(message)
	return sourceVerificationRequest.MatchString(text) || eigaWorkPageRequest.MatchString(text) || filmReleaseYearRequest.MatchString(text) || isSourcedFactInstruction(text)
}

// ExplicitSourcedFactRequest identifies a factual question or lookup followed
// by a request for citations.
func ExplicitSourcedFactRequest(message string) bool {
	return isSourcedFactInstruction(sourceVerificationInstruction(message))
}

func isSourcedFactInstruction(text string) bool {
	return (sourcedFactRequest.MatchString(text) || explicitFactLookup.MatchString(text) && !broadLookup.MatchString(text)) && !sourcedFactAction.MatchString(text)
}

// AllowsSecondaryResearchSource excludes objectives that constrain the answer
// to a specific source or primary evidence.
func AllowsSecondaryResearchSource(message string) bool {
	text := sourceVerificationInstruction(message)
	return isSourcedFactInstruction(text) && !namedSourceConstraint.MatchString(text)
}

// ExplicitGenericPrimaryEvidence requests primary evidence without naming the
// site to inspect. Registered publishers can be searched by subject.
func ExplicitGenericPrimaryEvidence(message string) bool {
	return genericPrimaryEvidenceRequest.MatchString(sourceVerificationInstruction(message))
}

// ExplicitNamedPublisherFeed identifies a request whose named publisher feed
// must be resolved against administrator-approved source registrations.
func ExplicitNamedPublisherFeed(message string) bool {
	return ExplicitSourceVerification(message) && namedPublisherFeedRequest.MatchString(sourceVerificationInstruction(message))
}

// ExplicitEigaWorkPageVerification identifies requests limited to the named work page.
func ExplicitEigaWorkPageVerification(message string) bool {
	return eigaWorkPageRequest.MatchString(sourceVerificationInstruction(message))
}

// ExplicitFilmReleaseYearRequest recognizes unsourced film release-year research.
func ExplicitFilmReleaseYearRequest(message string) bool {
	return filmReleaseYearRequest.MatchString(sourceVerificationInstruction(message))
}

func sourceVerificationInstruction(message string) string {
	text := strings.TrimSpace(StripQuotedAndCode(strings.TrimSpace(message)))
	if strings.HasPrefix(text, "/") || strings.HasPrefix(text, "例：") ||
		strings.HasPrefix(text, "例:") || strings.ContainsAny(text, "\n\r") {
		return ""
	}
	return text
}
