package routing

import (
	"regexp"
	"strings"
)

var sourceVerificationRequest = regexp.MustCompile(`(?:一次(?:資料|情報源)|原典|公式(?:ウェブ)?(?:ページ|サイト|資料|発表|記録)|(?:出版社|版元|発行元|発行機関|公的機関|運営元|提供元|メーカー)の(?:公式(?:ウェブ)?)?(?:ページ|サイト|資料|発表|記録))[ \t　]*(?:で|から|を使って)[ \t　、,]*(?:確認|検証|照合)して(?:ください|ほしい|もらえますか)?[。！!？? \t　]*(?:(?:出典|根拠)(?:も|を)(?:教えて|示して)(?:ください)?[。！!？? \t　]*)?$`)

// ExplicitSourceVerification is a narrow routing rule for a positive request
// to check a fact against a discoverable primary source.
func ExplicitSourceVerification(message string) bool {
	text := strings.TrimSpace(StripQuotedAndCode(strings.TrimSpace(message)))
	return !strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "例：") &&
		!strings.HasPrefix(text, "例:") && !strings.ContainsAny(text, "\n\r") &&
		sourceVerificationRequest.MatchString(text)
}
