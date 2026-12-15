package datacollection

import (
	"context"
	"encoding/json"
	"fmt"
	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	"math"
	"mime"
	"strconv"
	"time"
)

const cpiSeries = "CUUR0000SA0"
const cpiHost = "api.bls.gov"
const cpiURL = "https://" + cpiHost + "/publicAPI/v2/timeseries/data/" + cpiSeries

type BLS struct{ Fetcher wg.FetchProvider }

func CPISpec(month string) Spec {
	return Spec{Owner: "preview", Dataset: "economics.cpi_us.v1/" + month, Targets: []string{month}, Hosts: []string{cpiHost}, Required: []string{"series", "month", "value"}}
}
func (b BLS) Fetch(ctx context.Context, s Spec) ([]Record, error) {
	if b.Fetcher == nil || len(s.Targets) != 1 {
		return nil, fmt.Errorf("one exact monthly period required")
	}
	t, e := time.Parse("2006-01", s.Targets[0])
	if e != nil || t.Format("2006-01") != s.Targets[0] {
		return nil, fmt.Errorf("invalid monthly period")
	}
	a, e := b.Fetcher.Fetch(ctx, cpiURL, wg.FetchPolicy{RequestTimeout: 8 * time.Second, MaxBodyBytes: 256 * 1024})
	mt, _, mtErr := mime.ParseMediaType(a.ContentType)
	if e != nil || mtErr != nil || mt != "application/json" || a.StatusCode != 200 || a.FinalURL != cpiURL || len(a.Redirects) != 0 || a.FetchedAt.IsZero() {
		return nil, fmt.Errorf("BLS public API unavailable")
	}
	var payload struct {
		Status  string
		Message []string
		Results struct {
			Series []struct {
				SeriesID string
				Data     []struct{ Year, Period, Value string }
			}
		}
	}
	if json.Unmarshal(a.Body, &payload) != nil || payload.Status != "REQUEST_SUCCEEDED" || len(payload.Message) != 0 || len(payload.Results.Series) != 1 || payload.Results.Series[0].SeriesID != cpiSeries {
		return nil, fmt.Errorf("BLS series identity not verified")
	}
	match := -1
	val := ""
	for i, p := range payload.Results.Series[0].Data {
		if p.Year != t.Format("2006") || p.Period != "M"+t.Format("01") {
			continue
		}
		x, e := strconv.ParseFloat(p.Value, 64)
		if match >= 0 || e != nil || math.IsNaN(x) || math.IsInf(x, 0) || x <= 0 {
			return nil, fmt.Errorf("duplicate or invalid period observation")
		}
		match = i
		val = p.Value
	}
	if match < 0 {
		return nil, fmt.Errorf("requested month unavailable")
	}
	loc := "/Results/series/0/data[year=" + t.Format("2006") + ",period=M" + t.Format("01") + "]/"
	f := func(v, p string) Fact { return Fact{Value: v, URL: cpiURL, Locator: p, Method: "official_api"} }
	return []Record{{ID: s.Targets[0], At: a.FetchedAt.UTC(), Fields: map[string]Fact{"series": f(cpiSeries, "/Results/series/0/seriesID"), "month": f(s.Targets[0], loc+"year+period"), "value": f(val, loc+"value")}}}, nil
}
