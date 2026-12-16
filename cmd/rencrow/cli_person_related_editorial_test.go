package main

import (
	"bytes"
	"context"
	"database/sql"
	catalog "github.com/Nyukimin/RenCrow_CORE/internal/application/personrelatedcatalog"
	"path/filepath"
	"strings"
	"testing"
)

func TestPersonRelatedEditorialLocalRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hobby.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err = catalog.EnsureHobbySchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO hobby_related_items(category,item_id,item_type,display_name,name_original,name_state,source_record_id,canonical_url,source) VALUES ('novel','book:1','book','Book','Book','original','1','https://books.example/1','ndl_bibliography')"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	raw := "{\"schema\":\"rencrow.editorial-references.v1\",\"records\":[{\"category\":\"novel\",\"item_id\":\"book:1\",\"kind\":\"official\",\"title\":\"Publisher\",\"url\":\"https://books.example/1\",\"observed_at\":\"2026-12-16T03:00:00Z\"}]}"
	var out bytes.Buffer
	if err = runEditorialAgainstDB(ctx, "editorial-import", nil, path, strings.NewReader(raw), &out); err == nil {
		t.Fatal("apply not required")
	}
	if err = runEditorialAgainstDB(ctx, "editorial-import", []string{"--apply"}, path, strings.NewReader(raw+"{}"), &out); err == nil {
		t.Fatal("trailing value accepted")
	}
	if err = runEditorialAgainstDB(ctx, "editorial-import", []string{"--apply"}, path, strings.NewReader(raw), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "stored") {
		t.Fatal(out.String())
	}
	out.Reset()
	if err = runEditorialAgainstDB(ctx, "editorial-list", []string{"novel", "book:1"}, path, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "https://books.example/1") {
		t.Fatal(out.String())
	}
}
