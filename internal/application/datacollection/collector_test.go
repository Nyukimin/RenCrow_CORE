package datacollection

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 15, 3, 0, 0, 0, time.UTC)

func spec() Spec {
	return Spec{Dataset: "films", Owner: "movie", Targets: []string{"a", "b"}, Required: []string{"title"}, Hosts: []string{"catalog.example"}}
}
func records() []Record {
	f := func(id string) Record {
		return Record{ID: id, At: now, Fields: map[string]Fact{"title": {Value: id, URL: "https://catalog.example/" + id, Locator: "h1", Method: "direct"}}}
	}
	return []Record{f("a"), f("b")}
}

type adapter struct {
	r   []Record
	err error
}

func (a adapter) Fetch(context.Context, Spec) ([]Record, error) { return a.r, a.err }

type failureStore struct {
	writes int
	read   []Record
	err    error
}

func (s *failureStore) Save(_ context.Context, _ Spec, _ []Record) (int, error) {
	s.writes++
	return 0, s.err
}
func (s *failureStore) Read(_ context.Context, _ string, _ string) ([]Record, error) {
	return s.read, nil
}
func TestCoverageBeforeWrite(t *testing.T) {
	for _, scenario := range []string{"empty", "partial", "duplicate", "unexpected", "required", "rss", "host", "snippet", "mixed-case-host"} {
		t.Run(scenario, func(t *testing.T) {
			r := records()
			switch scenario {
			case "empty":
				r = nil
			case "partial":
				r = r[:1]
			case "duplicate":
				r[1].ID = "a"
			case "unexpected":
				r[1].ID = "c"
			case "required":
				r[1].Fields = nil
			case "rss", "host", "snippet", "mixed-case-host":
				f := r[0].Fields["title"]
				switch scenario {
				case "rss":
					f.Method = "rss"
				case "snippet":
					f.Method = "snippet"
				case "host":
					f.URL = "https://catalog.example.evil/"
				case "mixed-case-host":
					f.URL = "https://CATALOG.EXAMPLE.evil/"
				}
				r[0].Fields["title"] = f
			}
			s := &failureStore{}
			out := Run(context.Background(), spec(), adapter{r: r}, s)
			if out.Stage != "validation" || out.Verified != 0 || s.writes != 0 {
				t.Fatalf("validation must fail before storing: %+v writes %d", out, s.writes)
			}
		})
	}
}
func TestProofNotInferredFromWrite(t *testing.T) {
	for _, tc := range []struct {
		want string
		s    *failureStore
		a    adapter
	}{
		{"fetch", &failureStore{}, adapter{err: errors.New("provider failed")}},
		{"save", &failureStore{err: errors.New("owner failed")}, adapter{r: records()}},
		{"readback", &failureStore{read: records()[:1]}, adapter{r: records()}},
	} {
		out := Run(context.Background(), spec(), tc.a, tc.s)
		if out.Stage != tc.want || out.Verified != 0 {
			t.Fatalf("stage %+v want %s", out, tc.want)
		}
	}
}
func TestSQLiteUpdatesAndSurvivesReopen(t *testing.T) {
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "preview.sqlite")
	s, e := OpenPreview(p)
	if e != nil {
		t.Fatal(e)
	}
	out := Run(ctx, spec(), adapter{r: records()}, s)
	if out.Stage != "complete" || out.Verified != 2 || out.Changed != 2 {
		t.Fatal(out)
	}
	s.Close()
	s, e = OpenPreview(p)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	out = Run(ctx, spec(), adapter{r: records()}, s)
	if out.Stage != "complete" || out.Changed != 0 {
		t.Fatal(out)
	}
	next := records()
	next[0].At = now.Add(time.Hour)
	f := next[0].Fields["title"]
	f.Value = "corrected"
	next[0].Fields["title"] = f
	out = Run(ctx, spec(), adapter{r: next}, s)
	if out.Stage != "complete" || out.Changed != 1 {
		t.Fatal(out)
	}
	stale := records()
	stale[1].At = now.Add(time.Hour)
	f = stale[1].Fields["title"]
	f.Value = "must not leak"
	stale[1].Fields["title"] = f
	stale[0], stale[1] = stale[1], stale[0]
	out = Run(ctx, spec(), adapter{r: stale}, s)
	if out.Stage != "save" {
		t.Fatal(out)
	}
	got, e := s.Read(ctx, "movie", "films")
	if e != nil || len(got) != 2 || got[0].Fields["title"].Value != "corrected" || got[1].Fields["title"].Value != "b" {
		t.Fatalf("rollback/reopen: %+v %v", got, e)
	}
}
func TestPreviewPreservesHistoricalRevisions(t *testing.T) {
	ctx := context.Background()
	s, e := OpenPreview(filepath.Join(t.TempDir(), "preview.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	first := records()
	if got := Run(ctx, spec(), adapter{r: first}, s); got.Stage != "complete" {
		t.Fatal(got)
	}
	next := records()
	next[0].At = now.Add(time.Hour)
	f := next[0].Fields["title"]
	f.Value = "new title"
	next[0].Fields["title"] = f
	if got := Run(ctx, spec(), adapter{r: next}, s); got.Stage != "complete" {
		t.Fatal(got)
	}
	var n int
	if e = s.db.QueryRow("SELECT count(*) FROM revision WHERE owner=? AND dataset=? AND id=?", "movie", "films", "a").Scan(&n); e != nil || n != 2 {
		t.Fatalf("expected two durable versions, got %d: %v", n, e)
	}
}
