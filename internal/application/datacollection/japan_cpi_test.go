package datacollection

import (
	"context"
	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type japanCPIFetchFixture func(context.Context, string, wg.FetchPolicy) (wg.FetchArtifact, error)

func (f japanCPIFetchFixture) Fetch(c context.Context, u string, p wg.FetchPolicy) (wg.FetchArtifact, error) {
	return f(c, u, p)
}

const jpFixture = "\xef\xbb\xbfHeader,all headline,food\nGroup/Item,All items,Food\nGroup codes,0001,0002\n202609,102.6,103.2\n202610,103.1,104.3\n"

func TestJapanCPIExactSeriesAndReread(t *testing.T) {
	p := filepath.Join(t.TempDir(), "preview.sqlite")
	d, err := OpenPreview(p)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s := JapanCPISpec("2026-10")
	f := japanCPIFetchFixture(func(_ context.Context, u string, p wg.FetchPolicy) (wg.FetchArtifact, error) {
		if u != japanCPIURL || p.MaxBodyBytes <= 0 {
			t.Fatalf("wrong upstream %s", u)
		}
		return wg.FetchArtifact{FinalURL: u, StatusCode: 200, ContentType: "text/csv; charset=UTF-8", FetchedAt: time.Date(2026, 12, 15, 6, 46, 0, 0, time.UTC), Body: []byte(jpFixture)}, nil
	})
	if r := Run(t.Context(), s, JapanCPI{f}, d); r.Stage != "complete" || r.Changed != 1 || r.Verified != 1 {
		t.Fatalf("initial %+v", r)
	}
	d.Close()
	q, err := OpenPreview(p)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	rows, err := q.Read(t.Context(), s.Owner, s.Dataset)
	if err != nil || len(rows) != 1 {
		t.Fatalf("separate read: %+v %v", rows, err)
	}
	for k, value := range map[string]string{"index_value": "103.1", "base": "2025=100", "month": "2026-10", "series": "JP national all-items CPI (not seasonally adjusted)"} {
		x := rows[0].Fields[k]
		if x.Value != value || x.URL == "" || x.Locator == "" {
			t.Errorf("wrong %s %+v", k, x)
		}
	}
	if r := Run(t.Context(), s, JapanCPI{f}, q); r.Stage != "complete" || r.Changed != 0 || r.Verified != 1 {
		t.Fatalf("repeat %+v", r)
	}
}
func TestJapanCPIRejectsWrongColumnMissingPeriodAndDenied(t *testing.T) {
	for _, tc := range []struct {
		label, body string
		status      int
	}{
		{"core only", strings.Replace(jpFixture, "All items,Food", "All items less fresh food,Food", 1), 200},
		{"wrong series code", strings.Replace(jpFixture, "0001,0002", "0161,0002", 1), 200},
		{"month missing", strings.Replace(jpFixture, "202610", "202611", 1), 200},
		{"month duplicate", jpFixture + "202610,103.2,104.3\n", 200},
		{"invalid value", strings.Replace(jpFixture, "103.1", "not available", 1), 200},
		{"denied", jpFixture, 429},
	} {
		t.Run(tc.label, func(t *testing.T) {
			f := japanCPIFetchFixture(func(_ context.Context, u string, _ wg.FetchPolicy) (wg.FetchArtifact, error) {
				return wg.FetchArtifact{FinalURL: u, StatusCode: tc.status, ContentType: "text/csv", FetchedAt: time.Now(), Body: []byte(tc.body)}, nil
			})
			if _, err := (JapanCPI{f}).Fetch(t.Context(), JapanCPISpec("2026-10")); err == nil {
				t.Fatal("invalid source succeeded")
			}
		})
	}
}
