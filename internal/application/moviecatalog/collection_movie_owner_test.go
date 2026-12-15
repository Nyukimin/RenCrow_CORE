package moviecatalog

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestCollectionOwnerBackfillRejectsWrongTargetBeforeCommit(t *testing.T) {
	path, db := seedBackfillDBPath(t)
	defer db.Close()
	svc := NewBackfillService(BackfillOptions{DBPath: path, Crawler: crawlerFunc(func(_ context.Context, q CrawlerRequest) (CrawlResult, error) {
		p := filepath.Join(q.ArtifactDir, "wrong-target.jsonl")
		e := os.WriteFile(p, []byte(`{"kind":"movie","movie_id":"999","title":"Different Film","url":"https://eiga.com/movie/999/"}`+"\n"), 0600)
		return CrawlResult{ArtifactPath: p}, e
	})})
	r, e := svc.RunOnce(context.Background())
	if e == nil || r.Status == "fetched" {
		t.Fatalf("wrong collection marked as successful: %+v, %v", r, e)
	}
	var n int
	if e = db.QueryRow("SELECT count(*) FROM movies WHERE movie_id='999'").Scan(&n); e != nil || n != 0 {
		t.Fatalf("wrong row changed owner DB: %d, %v", n, e)
	}
	if e = db.QueryRow("SELECT count(*) FROM fetch_log WHERE url='https://eiga.com/movie/200/' AND status='ok'").Scan(&n); e != nil || n != 0 {
		t.Fatalf("incorrect OK receipt: %d, %v", n, e)
	}
}

func TestCollectionOwnerMovieAndPersonReadThroughLookup(t *testing.T) {
	path, db := seedBackfillDBPath(t)
	db.Close()
	svc := NewBackfillService(BackfillOptions{DBPath: path, Crawler: crawlerFunc(func(_ context.Context, q CrawlerRequest) (CrawlResult, error) {
		var line string
		switch q.Kind {
		case "movie":
			if q.URL != "https://eiga.com/movie/200/" {
				t.Fatalf("wrong movie target: %q", q.URL)
			}
			line = `{"kind":"movie","movie_id":"200","title":"Fixture Film","url":"https://eiga.com/movie/200/","synopsis":"fixture text"}`
		case "person":
			if q.URL != "https://eiga.com/person/300/" {
				t.Fatalf("wrong person target: %q", q.URL)
			}
			line = `{"kind":"person","person_id":"300","name":"Fixture Person","url":"https://eiga.com/person/300/"}`
		default:
			t.Fatalf("unexpected target: %+v", q)
		}
		p := filepath.Join(q.ArtifactDir, "positive-target.jsonl")
		return CrawlResult{ArtifactPath: p}, os.WriteFile(p, []byte(line+"\n"), 0600)
	})})
	ctx := context.Background()
	for _, kind := range []string{"movie", "person"} {
		r, e := svc.RunOnce(ctx)
		if e != nil || r.Status != "fetched" || r.Target.Kind != kind {
			t.Fatalf("unexpected %s receipt: %+v %v", kind, r, e)
		}
	}
	db, e := sql.Open("sqlite", path+"?_time_format=sqlite")
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	m, e := Lookup(db, LookupRequest{Kind: "movie", Name: "Fixture Film"})
	if e != nil || m.NotFound || len(m.Movies) != 1 || m.Movies[0].MovieID != "200" {
		t.Fatalf("movie not searchable: %+v %v", m, e)
	}
	p, e := Lookup(db, LookupRequest{Kind: "person", Name: "Fixture Person"})
	if e != nil || p.NotFound || len(p.People) != 1 || p.People[0].PersonID != "300" {
		t.Fatalf("person not searchable: %+v %v", p, e)
	}
	idle, e := svc.RunOnce(ctx)
	if e != nil || idle.Status != "idle" {
		t.Fatalf("already materialized rows fetched again: %+v %v", idle, e)
	}
}
func TestCollectionOwnerGraphRootMustBeTheRequestedEntity(t *testing.T) {
	body := []byte(`{"schema_version":"rencrow.movie_catalog.v2","kind":"manifest","manifest_id":"manifest-200","root_node_id":"movie:200","root_kind":"movie","root_id":"200","root_label":"Root Movie","root_url":"https://eiga.com/movie/200/","source_url":"https://eiga.com/movie/200/","validation_state":"confirmed","provenance_urls":["https://eiga.com/movie/200/"]}
{"schema_version":"rencrow.movie_catalog.v2","kind":"node","node_id":"movie:200","node_kind":"movie","target_id":"200","label":"Root Movie","url":"https://eiga.com/movie/200/","depth":0,"validation_state":"validated","provenance_urls":["https://eiga.com/movie/200/"]}`)
	label, e := validateBackfillRoot(body, BackfillTarget{Kind: "movie", ID: "200", URL: "https://eiga.com/movie/200/"})
	if e != nil || label != "Root Movie" {
		t.Fatalf("valid graph: %q %v", label, e)
	}
	if _, e = validateBackfillRoot(body, BackfillTarget{Kind: "movie", ID: "999", URL: "https://eiga.com/movie/999/"}); e == nil {
		t.Fatal("wrong-entity graph accepted")
	}
}
func TestCollectionOwnerCommitWithoutLookupIsNotSuccess(t *testing.T) {
	path, db := seedBackfillDBPath(t)
	defer db.Close()
	if e := EnsureIndexedLookupSchema(context.Background(), db); e != nil {
		t.Fatal(e)
	}
	_, e := db.Exec(`CREATE TRIGGER fixture_hide_title AFTER INSERT ON movies WHEN NEW.movie_id='200'
 BEGIN UPDATE movies SET title_lookup_key='literal not findable' WHERE movie_id=NEW.movie_id; END;`)
	if e != nil {
		t.Fatal(e)
	}
	svc := NewBackfillService(BackfillOptions{DBPath: path, Crawler: crawlerFunc(func(_ context.Context, q CrawlerRequest) (CrawlResult, error) {
		p := filepath.Join(q.ArtifactDir, "hidden.jsonl")
		return CrawlResult{ArtifactPath: p}, os.WriteFile(p, []byte(`{"kind":"movie","movie_id":"200","title":"Fixture Film","url":"https://eiga.com/movie/200/"}`+"\n"), 0600)
	})})
	r, e := svc.RunOnce(context.Background())
	if e == nil || r.Status == "fetched" || r.ImportedMovies != 1 {
		t.Fatalf("readback must fail separately from committed import: %+v %v", r, e)
	}
}
