package datacollection

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"mime"
	"regexp"
	"strconv"
	"strings"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

// Identifier confirmed in e-Stat's "2025年基準 / 長期時系列データ / 全国 / 月次"
// official file catalog, table 1 中分類指数. Do not use the separately listed
// Tokyo, seasonal-adjusted, percentage-change or reference-precision files.
const japanCPIURL = "https://www.e-stat.go.jp/stat-search/file-download?fileKind=1&statInfId=000040482943"
const japanCPIDataLimit = 1 << 20
const japanCPICreditURL = "https://www.stat.go.jp/info/riyou.html"
const japanCPICredit = "Statistics Bureau of Japan, Consumer Price Index (2025 base), e-Stat table 1; processed by RenCrow; PDL 1.0"

var japanCPIValue = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]$`)

type JapanCPI struct{ Fetcher wg.FetchProvider }

func JapanCPISpec(month string) Spec {
	return Spec{Owner: "preview", Dataset: "economics.cpi.jp-national-all-items.base-2025.v1/" + month,
		Targets: []string{month}, Required: []string{"series", "month", "index_value", "base", "source_credit"}, Hosts: []string{"www.e-stat.go.jp", "www.stat.go.jp"}}
}

func (j JapanCPI) Fetch(ctx context.Context, s Spec) ([]Record, error) {
	if j.Fetcher == nil || len(s.Targets) != 1 {
		return nil, fmt.Errorf("one month and official CPI fetcher are required")
	}
	target := s.Targets[0]
	month, err := time.Parse("2006-01", target)
	if err != nil || month.Year() < 1970 || month.Format("2006-01") != target {
		return nil, fmt.Errorf("invalid month")
	}
	a, err := j.Fetcher.Fetch(ctx, japanCPIURL, wg.FetchPolicy{RequestTimeout: 10 * time.Second, MaxBodyBytes: japanCPIDataLimit})
	ct, _, mimeErr := mime.ParseMediaType(a.ContentType)
	if err != nil || mimeErr != nil || ct != "text/csv" || a.StatusCode != 200 || a.FinalURL != japanCPIURL || len(a.Redirects) != 0 || a.FetchedAt.IsZero() || len(a.Body) > japanCPIDataLimit {
		return nil, fmt.Errorf("official national CPI CSV unavailable")
	}
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(a.Body, []byte{0xef, 0xbb, 0xbf})))
	r.FieldsPerRecord = -1
	if _, err = r.Read(); err != nil {
		return nil, fmt.Errorf("missing Japanese CPI table header")
	}
	english, err := r.Read()
	if err != nil || len(english) < 2 || english[0] != "Group/Item" {
		return nil, fmt.Errorf("unrecognized CPI table header")
	}
	idx := -1
	for n, k := range english {
		if k == "All items" {
			if idx >= 0 {
				return nil, fmt.Errorf("ambiguous CPI total column")
			}
			idx = n
		}
	}
	codes, err := r.Read()
	if err != nil || idx <= 0 || len(codes) <= idx || codes[idx] != "0001" {
		return nil, fmt.Errorf("CPI total series code not verified")
	}
	rawMonth := month.Format("200601")
	var value string
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("invalid national CPI CSV")
		}
		if len(row) == 0 || row[0] != rawMonth {
			continue
		}
		if value != "" || len(row) <= idx || !japanCPIValue.MatchString(row[idx]) {
			return nil, fmt.Errorf("invalid or duplicate monthly CPI value")
		}
		n, _ := strconv.ParseFloat(row[idx], 64)
		if !(n > 0) {
			return nil, fmt.Errorf("invalid CPI index")
		}
		value = row[idx]
	}
	if value == "" {
		return nil, fmt.Errorf("target month not published in this official series")
	}
	evidence := func(v, location string) Fact {
		return Fact{Value: v, URL: japanCPIURL, Locator: location, Method: "direct"}
	}
	period := "Table 1, nationwide monthly, YYYYMM=" + rawMonth
	return []Record{{ID: target, At: a.FetchedAt.UTC(), Fields: map[string]Fact{
		"series":        evidence("JP national all-items CPI (not seasonally adjusted)", "2025-base file listing, Table 1, All items / group code 0001"),
		"month":         evidence(target, period),
		"index_value":   evidence(value, period+"; item code 0001"),
		"base":          evidence("2025=100", "e-Stat metadata: 2025 base / national / monthly"),
		"source_credit": {Value: strings.TrimSpace(japanCPICredit), URL: japanCPICreditURL, Locator: "Website use and attribution", Method: "direct"},
	}}}, nil
}
