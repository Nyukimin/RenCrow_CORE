package personrelatedcatalog

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func personOwnerFixture(t *testing.T, run, at, summary string) CollectionResult {
	t.Helper()
	body := strings.NewReplacer("ref-1", "eiga:p-known", "run-1", run, "2026-08-12T00:00:00Z", at,
		"\"source\":\"wikidata\"", "\"source\":\"jpsearch\"",
		"\"description_translation_state\":\"not_attempted\"",
		fmt.Sprintf("\"description_original\":%q,\"description_language\":\"ja\",\"description_ja\":%q,\"description_translation_state\":\"not_required\"", summary, summary),
	).Replace(string(validArtifact(t)))
	return CollectionResult{Status: CollectionStatusReady, Source: "jpsearch", RetrievedAt: at, Artifact: []byte(body), ArtifactSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(body))), ArtifactBytes: int64(len(body))}
}

func personOwnerRequest() CollectionRequest {
	return CollectionRequest{MovieCatalogPersonID: "p-known", PersonName: "Known Person", PersonURL: "https://example.test/person/p-known", Category: CategoryDrama, Source: "jpsearch"}
}

func TestCollectionPersonOwnerRoundTrip(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "hobby.sqlite")
	open := func() *sql.DB {
		db, err := sql.Open("sqlite", file)
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	db := open()
	movie := openTestDB(t)
	setupAssessmentFixture(t, movie)
	if err := EnsureSchema(ctx, movie, db); err != nil {
		t.Fatal(err)
	}
	person, ok, err := NextEligiblePersonByID(ctx, movie, "")
	if err != nil || !ok || person.MovieCatalogPersonID != "p-known" {
		t.Fatalf("eligibility: %+v %v", person, err)
	}
	req := personOwnerRequest()
	now := time.Now().UTC().Truncate(time.Second)
	old := personOwnerFixture(t, "first", now.Add(-time.Hour).Format(time.RFC3339), "初版の概要")
	next := personOwnerFixture(t, "second", now.Format(time.RFC3339), "更新後の概要")
	// Existing collector protocol, loopback only. All names, links and records are fixtures.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == collectorEndpointPath:
			var payload collectionRequestPayload
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.MovieCatalogPersonID != person.MovieCatalogPersonID || payload.Source != req.Source || payload.Category != req.Category {
				http.Error(w, "bad request", 400)
				return
			}
			_ = json.NewEncoder(w).Encode(collectionResponsePayload{Status: old.Status, Source: old.Source, RetrievedAt: old.RetrievedAt, ArtifactURL: "/artifact.jsonl", ArtifactSHA256: old.ArtifactSHA256, ArtifactBytes: old.ArtifactBytes})
		case r.Method == http.MethodGet && r.URL.Path == "/artifact.jsonl":
			_, _ = w.Write(old.Artifact)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	got, err := NewHTTPCollector(server.URL, 3*time.Second).Collect(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		input    CollectionResult
		summary  string
		receipts int
	}{{got, "初版の概要", 1}, {got, "初版の概要", 1}, {next, "更新後の概要", 2}} {
		receipt, err := ImportVerifiedCollection(ctx, db, req, step.input, []string{"example.test"})
		if err != nil || receipt.Status != "success" || receipt.ArtifactSHA256 != step.input.ArtifactSHA256 {
			t.Fatalf("import: %+v %v", receipt, err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		db = open()
		assertCount(t, db, "hobby_collection_receipts", step.receipts)
		assertCount(t, db, "hobby_person_relations", 1)
		assertCount(t, db, "hobby_related_items", 1)
		rows, err := LookupWithCoverage(ctx, db, req.MovieCatalogPersonID, req.Category, 50)
		if err != nil || len(rows.Items) != 1 || rows.SummaryCoverage.Ready != 1 || rows.Items[0].SummaryJA != step.summary || rows.Items[0].EvidenceURL != "https://example.test/credit/1" {
			t.Fatalf("reopened readback: %+v %v", rows, err)
		}
	}
	if _, err := ImportVerifiedCollection(ctx, db, req, old, []string{"example.test"}); err == nil {
		t.Fatal("stale replay accepted")
	}
	rows, err := Lookup(ctx, db, req.MovieCatalogPersonID, req.Category, 50)
	if err != nil || len(rows) != 1 || rows[0].SummaryJA != "更新後の概要" {
		t.Fatalf("stale replay changed current row: %+v %v", rows, err)
	}
}

func TestCollectionPersonOwnerRejectsUnprovenResults(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ name, before, after, fault string }{
		{"wrong person", "p-known", "p-other", ""},
		{"wrong source", "jpsearch", "wikidata", ""},
		{"wrong host", "example.test/credit", "elsewhere.test/credit", ""},
		{"empty relations", "\"relation_count\":1", "\"relation_count\":0", ""},
		{"lost relation", "", "", "CREATE TRIGGER lose AFTER INSERT ON hobby_person_relations BEGIN DELETE FROM hobby_person_relations; END"},
		{"changed source record", "", "", "CREATE TRIGGER change AFTER INSERT ON hobby_related_items BEGIN UPDATE hobby_related_items SET source_record_id='other'; END"},
		{"wrong digest", "", "", "CREATE TRIGGER corrupt AFTER INSERT ON hobby_collection_receipts BEGIN UPDATE hobby_collection_receipts SET artifact_sha256='other'; END"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openTestDB(t)
			if err := EnsureHobbySchema(ctx, db); err != nil {
				t.Fatal(err)
			}
			if tc.fault != "" {
				if _, err := db.Exec(tc.fault); err != nil {
					t.Fatal(err)
				}
			}
			input := personOwnerFixture(t, "first", time.Now().UTC().Format(time.RFC3339), "初版")
			if tc.before != "" {
				body := strings.ReplaceAll(string(input.Artifact), tc.before, tc.after)
				if tc.name == "empty relations" {
					body = strings.Join(strings.Split(body, "\n")[:3], "\n") + "\n"
				}
				input.Artifact = []byte(body)
				input.ArtifactBytes = int64(len(body))
				input.ArtifactSHA256 = fmt.Sprintf("%x", sha256.Sum256(input.Artifact))
			}
			receipt, err := ImportVerifiedCollection(ctx, db, personOwnerRequest(), input, []string{"example.test"})
			if err == nil || receipt.Status == "success" {
				t.Fatalf("unproven result reported as success: %s", receipt.Status)
			}
			if tc.fault == "" {
				assertCount(t, db, "hobby_person_relations", 0)
				assertCount(t, db, "hobby_collection_receipts", 0)
			} else {
				assertCount(t, db, "hobby_collection_receipts", 1)
				if receipt.Status != "committed_unverified" || receipt.RunID != "first" {
					t.Fatalf("committed import is not a rollback: %+v", receipt)
				}
			}
		})
	}
}

func TestCollectionPersonOwnerPreservesPreviousResult(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	if err := EnsureHobbySchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	run := func(id string, at time.Time, summary string) (ImportResult, error) {
		r := personOwnerFixture(t, id, at.Format(time.RFC3339), summary)
		return ImportVerifiedCollection(ctx, db, personOwnerRequest(), r, []string{"example.test"})
	}
	first, err := run("original", now.Add(-time.Minute), "初版")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run("original", now, "別のデータ"); err == nil {
		t.Fatal("reused run with different payload")
	}
	if _, err := run("stale", now.Add(-time.Hour), "過去の概要"); err == nil {
		t.Fatal("older value accepted with a fresh run ID")
	}
	assertCount(t, db, "hobby_collection_receipts", 1)
	if _, err := db.Exec("CREATE TRIGGER stop_write BEFORE UPDATE ON hobby_item_summaries BEGIN SELECT RAISE(ABORT,'fixture write failure'); END"); err != nil {
		t.Fatal(err)
	}
	if result, err := run("fail", now, "更新"); err == nil || result.Status == "committed_unverified" {
		t.Fatalf("expected write failure before commit: %+v %v", result, err)
	}
	replay, err := run("original", now.Add(-time.Minute), "初版")
	if err != nil || replay != first {
		t.Fatalf("original no longer verifiable: %+v %v", replay, err)
	}
}
