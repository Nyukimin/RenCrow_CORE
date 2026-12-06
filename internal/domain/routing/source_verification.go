package routing

import (
	"regexp"
	"strings"
)

const sourceVerificationSuffix = `[ \t　]*(?:で|から|を使って)[ \t　、,]*(?:確認|検証|照合)して(?:ください|ほしい|もらえますか)?[。！!？?、, \t　]*(?:(?:出典(?i:URL)?|根拠)(?:も|を)(?:教えて|示して)(?:ください)?[。！!？? \t　]*)?$`

var filmReleaseYearRequest = regexp.MustCompile(`^映画[ \t　]+の(?:日本公開年|日本での公開年|劇場公開年)(?:を|について)[ \t　]*(?:調べ|確認し)て(?:ください)?[。！!？?、, \t　]*(?:出典(?i:URL)?(?:も|を)(?:教えて|示して)(?:ください)?[。！!？? \t　]*)?$`)
var eigaWorkPageRequest = regexp.MustCompile(`映画[.。．]comの作品ページ` + sourceVerificationSuffix)
var sourceVerificationRequest = regexp.MustCompile(`(?:一次(?:資料|情報源)|原典|公式(?:ウェブ)?(?:ページ|サイト|資料|発表|記録)|(?:出版社|版元|発行元|発行機関|公的機関|運営元|提供元|メーカー)の(?:公式(?:ウェブ)?)?(?:ページ|サイト|資料|発表|記録))` + sourceVerificationSuffix)

// ExplicitSourceVerification is a narrow routing rule for a positive request
// to check a fact against a discoverable primary source.
func ExplicitSourceVerification(message string) bool {
	text := sourceVerificationInstruction(message)
	return sourceVerificationRequest.MatchString(text) || eigaWorkPageRequest.MatchString(text) || filmReleaseYearRequest.MatchString(text)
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
