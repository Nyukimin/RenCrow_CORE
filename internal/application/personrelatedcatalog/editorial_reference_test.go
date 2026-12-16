package personrelatedcatalog

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

const draftTimestamp = "2026-12-16T03:00:00Z"

func TestEditorialReferenceReadbackAndSourceSummaryIsolation(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "catalog.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	seedReferenceFixture(t, db)
	if err := EnsureEditorialReferenceSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := EnsureEditorialReferenceSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	entries := []EditorialReference{
		{Category: CategoryNovel, ItemID: "ndl:1", Kind: "editorial_note", Title: "Book note", URL: "https://publisher.example/book/1", EditorialNoteJA: "one original editorial note", ObservedAt: draftTimestamp},
		{Category: CategoryMusic, ItemID: "music:1", Kind: "interview", Title: "Artist interview", URL: "https://artist.example/interviews/1", ObservedAt: draftTimestamp},
		{Category: CategoryMusic, ItemID: "music:1", Kind: "lyrics", Title: "Rights holder lyrics reference", URL: "https://artist.example/lyrics/1", ObservedAt: draftTimestamp},
	}
	if err := SaveEditorialReferences(ctx, db, entries); err != nil {
		t.Fatal(err)
	}
	if err := SaveEditorialReferences(ctx, db, entries); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reader, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	novel, err := ListEditorialReferences(ctx, reader, CategoryNovel, "ndl:1")
	if err != nil || len(novel) != 1 || novel[0].EditorialNoteJA != entries[0].EditorialNoteJA {
		t.Fatalf("novel %#v: %v", novel, err)
	}
	music, err := ListEditorialReferences(ctx, reader, CategoryMusic, "music:1")
	if err != nil || len(music) != 2 || music[0].EditorialNoteJA != "" || music[1].EditorialNoteJA != "" {
		t.Fatalf("music %#v: %v", music, err)
	}
	projected, err := LookupWithCoverage(ctx, reader, "movie-person-1", CategoryNovel, 10)
	if err != nil || len(projected.Items) != 1 || projected.Items[0].SummaryJA != "" || projected.Items[0].SummaryState != "unavailable" || projected.Items[0].EditorialReferences == nil || len(*projected.Items[0].EditorialReferences) != 1 || (*projected.Items[0].EditorialReferences)[0].EditorialNoteJA != entries[0].EditorialNoteJA {
		t.Fatalf("source summary modified: %#v: %v", projected, err)
	}
	var count int
	if err := reader.QueryRow("SELECT count(*) FROM hobby_summary_jobs").Scan(&count); err != nil || count != 0 {
		t.Fatalf("worker queue modified: %d: %v", count, err)
	}
}

func TestEditorialReferenceRejectsMixedBatch(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "reject.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	seedReferenceFixture(t, db)
	if err := EnsureEditorialReferenceSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	valid := EditorialReference{Category: CategoryNovel, ItemID: "ndl:1", Kind: "official", Title: "Publisher", URL: "https://publisher.example/book/1", ObservedAt: draftTimestamp}
	cases := []EditorialReference{
		{Category: CategoryNovel, ItemID: "other-edition", Kind: "official", Title: "Unknown edition", URL: "https://publisher.example/book/2", ObservedAt: draftTimestamp},
		{Category: CategoryMusic, ItemID: "music:1", Kind: "lyrics", Title: "No text", URL: "https://artist.example/lyrics/1", EditorialNoteJA: "not a reference-only row", ObservedAt: draftTimestamp},
		{Category: CategoryNovel, ItemID: "ndl:1", Kind: "official", Title: "Invalid link", URL: "http://127.0.0.1/x", ObservedAt: draftTimestamp},
		{Category: CategoryNovel, ItemID: "ndl:1", Kind: "official", Title: "Grounding redirects", URL: "https://vertexaisearch.cloud.google.com/grounding-api-redirect/x", ObservedAt: draftTimestamp},
	}
	for _, bad := range cases {
		if err := SaveEditorialReferences(ctx, db, []EditorialReference{valid, bad}); !errors.Is(err, ErrInvalidArtifact) {
			t.Fatalf("expected rejection: %#v: %v", bad, err)
		}
		if rows, err := ListEditorialReferences(ctx, db, CategoryNovel, "ndl:1"); err != nil || len(rows) != 0 {
			t.Fatalf("partial batch: %#v %v", rows, err)
		}
	}
}

func seedReferenceFixture(t *testing.T, db *sql.DB) {
	t.Helper()
	if err := EnsureHobbySchema(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"INSERT INTO hobby_related_items(category,item_id,item_type,display_name,name_original,name_state,source_record_id,canonical_url,source) VALUES ('novel','ndl:1','book','Book','Book','original','1','https://ndl.example/book/1','ndl_bibliography'), ('music','music:1','album','Music','Music','original','m1','https://artist.example/album/1','musicbrainz')",
		"INSERT INTO hobby_person_references(person_ref_id,movie_catalog_person_id,identity_state,external_ids_json,evidence_url,run_id) VALUES ('p1','movie-person-1','validated','{}','https://publisher.example/person/1','run1')",
		"INSERT INTO hobby_person_relations(relation_id,person_ref_id,category,target_item_id,relation_type,source,evidence_url,validation_state) VALUES ('r1','p1','novel','ndl:1','author','ndl_bibliography','https://ndl.example/book/1','validated')",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}
