package datacollection

import (
	"context"
	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	"testing"
	"time"
)

func TestCPITypedPeriodAndMissing(t *testing.T) {
	for _, tc := range []struct {
		period, value, series string
		ok                    bool
	}{{"M01", "317.671", "CUUR0000SA0", true}, {"M02", "317.671", "CUUR0000SA0", false}, {"M01", "-", "CUUR0000SA0", false}, {"M01", "317.671", "WRONG", false}} {
		s := CPISpec("2025-01")
		f := fakeHTTP(func(_ context.Context, u string, _ wg.FetchPolicy) (wg.FetchArtifact, error) {
			return wg.FetchArtifact{FinalURL: u, StatusCode: 200, ContentType: "application/json", FetchedAt: time.Now(), Body: []byte(`{"status":"REQUEST_SUCCEEDED","message":[],"Results":{"series":[{"seriesID":"` + tc.series + `","data":[{"year":"2025","period":"` + tc.period + `","value":"` + tc.value + `"}]}]}}`)}, nil
		})
		r, e := (BLS{Fetcher: f}).Fetch(context.Background(), s)
		if tc.ok {
			if e != nil || len(r) != 1 || r[0].Fields["value"].Value != "317.671" {
				t.Fatalf("%+v %v", r, e)
			}
		} else if e == nil {
			t.Fatal("unavailable / wrong month or series incorrectly accepted")
		}
	}
}
