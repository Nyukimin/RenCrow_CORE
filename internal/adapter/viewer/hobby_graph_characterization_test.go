package viewer

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// TestCurrentBehavior_HobbyGraphSchemaAndDistinctUpserts records the current
// hobby schema and the two item upserts. S-5 keeps their update meanings distinct.
// The recorded rows are the current behavior, not a newly decided contract.
func TestCurrentBehavior_HobbyGraphSchemaAndDistinctUpserts(t *testing.T) {
	db := openHobbyCharacterizationDB(t)
	ctx := context.Background()
	if err := ensureHobbyGraphTables(ctx, db); err != nil {
		t.Fatalf("ensureHobbyGraphTables: %v", err)
	}
	got := hobbyMasterSnapshot(t, db)
	if got != currentHobbyGraphMasterSnapshot {
		t.Fatalf("current hobby sqlite_master snapshot differs:\n%s", got)
	}

	itemID := hobbyGraphStableID("hobby_item", "music", "song", normalizeHobbyGraphTitle("Blue Bird"))
	if _, err := db.Exec(`
INSERT INTO hobby_items(item_id, category, item_type, title, normalized_title, external_ids_json, metadata_json, created_at, updated_at)
VALUES(?, 'music', 'song', 'OLD', 'old', '{"keep":"yes"}', '{"keep":true}', '2020-01-01', '2020-01-01')`, itemID); err != nil {
		t.Fatal(err)
	}
	if _, err := saveHobbyGraphInteraction(ctx, db, hobbyGraphInteractionRequest{
		Category:        "music",
		ItemType:        "song",
		Title:           "Blue Bird",
		InteractionType: "listen",
		OccurredAt:      "2026-12-10T00:00:00Z",
		Source:          "manual",
	}); err != nil {
		t.Fatalf("interaction save: %v", err)
	}
	title, externalIDs, metadata := readHobbyItemJSON(t, db, itemID)
	if title != "Blue Bird" || externalIDs != `{"keep":"yes"}` || metadata != `{"keep":true}` {
		t.Fatalf("interaction upsert current row title=%q external=%s metadata=%s", title, externalIDs, metadata)
	}

	domainItem := hobbyDomainGraphItemUpsert{
		ItemID:          itemID,
		Category:        "music",
		ItemType:        "song",
		Title:           "Blue Bird",
		NormalizedTitle: "blue bird",
		ExternalIDs:     map[string]interface{}{"domain_graph_entity_id": "entity-1"},
		Metadata:        map[string]interface{}{"assertion_id": "assertion-1"},
	}
	if err := upsertHobbyDomainGraphItem(ctx, db, domainItem); err != nil {
		t.Fatalf("domain upsert: %v", err)
	}
	_, externalIDs, metadata = readHobbyItemJSON(t, db, itemID)
	if externalIDs != `{"domain_graph_entity_id":"entity-1"}` || metadata != `{"assertion_id":"assertion-1"}` {
		t.Fatalf("domain upsert replaced json external=%s metadata=%s", externalIDs, metadata)
	}
}

func openHobbyCharacterizationDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "hobby.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	return db
}

func hobbyMasterSnapshot(t *testing.T, db *sql.DB) string {
	t.Helper()
	rows, err := db.Query(`
SELECT type, name, COALESCE(sql, '')
FROM sqlite_master
WHERE name LIKE 'hobby_%' OR name LIKE 'idx_hobby_%'
ORDER BY type, name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var kind, name, statement string
		if err := rows.Scan(&kind, &name, &statement); err != nil {
			t.Fatal(err)
		}
		b.WriteString(kind)
		b.WriteByte('\t')
		b.WriteString(name)
		b.WriteByte('\t')
		b.WriteString(strings.Join(strings.Fields(statement), " "))
		b.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func readHobbyItemJSON(t *testing.T, db *sql.DB, itemID string) (title, externalIDs, metadata string) {
	t.Helper()
	if err := db.QueryRow(`SELECT title, external_ids_json, metadata_json FROM hobby_items WHERE item_id = ?`, itemID).Scan(&title, &externalIDs, &metadata); err != nil {
		t.Fatal(err)
	}
	var externalAny, metadataAny any
	if err := json.Unmarshal([]byte(externalIDs), &externalAny); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(metadata), &metadataAny); err != nil {
		t.Fatal(err)
	}
	externalCanonical, _ := json.Marshal(externalAny)
	metadataCanonical, _ := json.Marshal(metadataAny)
	return title, string(externalCanonical), string(metadataCanonical)
}

// currentHobbyGraphMasterSnapshot is the schema produced by ensureHobbyGraphTables
// on 2026-12-10. Whitespace inside SQL is collapsed so the comparison is stable.
const currentHobbyGraphMasterSnapshot = `index	idx_hobby_music_items_type_title	CREATE INDEX idx_hobby_music_items_type_title ON hobby_items(category, item_type, normalized_title) WHERE category = 'music' AND item_type IN ('artist','song')
index	idx_hobby_music_lyrics_song_language	CREATE INDEX idx_hobby_music_lyrics_song_language ON hobby_music_lyrics(song_item_id, language, source)
index	idx_hobby_music_receipts_run_provider	CREATE INDEX idx_hobby_music_receipts_run_provider ON hobby_music_collection_receipts(run_id, provider, entity_kind, status)
index	idx_hobby_music_relations_from	CREATE INDEX idx_hobby_music_relations_from ON hobby_relations(from_item_id, relation_type, to_item_id)
index	idx_hobby_music_relations_to	CREATE INDEX idx_hobby_music_relations_to ON hobby_relations(to_item_id, relation_type, from_item_id)
index	idx_hobby_music_syntax_song_language	CREATE INDEX idx_hobby_music_syntax_song_language ON hobby_music_syntax_features(song_item_id, language, analyzer)
table	hobby_collection_runs	CREATE TABLE hobby_collection_runs ( run_id TEXT PRIMARY KEY, category TEXT, reason TEXT NOT NULL, trigger_source TEXT NOT NULL, trigger_id TEXT, started_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, finished_at TEXT, status TEXT NOT NULL DEFAULT 'running', summary TEXT )
table	hobby_collection_targets	CREATE TABLE hobby_collection_targets ( run_id TEXT NOT NULL, target_url TEXT NOT NULL, target_kind TEXT NOT NULL, target_id TEXT, reason TEXT NOT NULL, parent_kind TEXT, parent_id TEXT, status TEXT NOT NULL DEFAULT 'pending', fetched_at TEXT, error TEXT, PRIMARY KEY(run_id, target_url) )
table	hobby_interactions	CREATE TABLE hobby_interactions ( interaction_id TEXT PRIMARY KEY, item_id TEXT, category TEXT NOT NULL, interaction_type TEXT NOT NULL, original_title TEXT NOT NULL, occurred_at TEXT, source TEXT NOT NULL, source_batch_id TEXT, rating REAL, note TEXT, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP )
table	hobby_items	CREATE TABLE hobby_items ( item_id TEXT PRIMARY KEY, category TEXT NOT NULL, item_type TEXT NOT NULL, title TEXT NOT NULL, normalized_title TEXT NOT NULL, subtitle TEXT, canonical_source TEXT, canonical_url TEXT, external_ids_json TEXT NOT NULL DEFAULT '{}', metadata_json TEXT NOT NULL DEFAULT '{}', created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP )
table	hobby_music_collection_receipts	CREATE TABLE hobby_music_collection_receipts ( receipt_id TEXT PRIMARY KEY, run_id TEXT NOT NULL, provider TEXT NOT NULL, entity_kind TEXT NOT NULL CHECK(entity_kind IN ('artist','song','lyrics')), source_record_id TEXT, canonical_url TEXT, status TEXT NOT NULL CHECK(status IN ('imported','reference_only','not_found','restricted','failed')), rights_status TEXT NOT NULL DEFAULT 'unknown', artifact_sha256 TEXT, fetched_at TEXT NOT NULL, error_code TEXT, metadata_json TEXT NOT NULL DEFAULT '{}' )
table	hobby_music_lyrics	CREATE TABLE hobby_music_lyrics ( lyrics_id TEXT PRIMARY KEY, song_item_id TEXT NOT NULL, source TEXT NOT NULL, source_record_id TEXT NOT NULL, canonical_url TEXT NOT NULL, language TEXT NOT NULL, rights_status TEXT NOT NULL CHECK(rights_status IN ('licensed','public_domain','user_owned','unknown','restricted')), license_reference TEXT, storage_mode TEXT NOT NULL CHECK(storage_mode IN ('reference_only','hash_only','full_text')), lyrics_text TEXT, content_sha256 TEXT NOT NULL, fetched_at TEXT, updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, UNIQUE(source, source_record_id, language), CHECK(storage_mode <> 'full_text' OR (rights_status IN ('licensed','public_domain','user_owned') AND TRIM(COALESCE(license_reference, '')) <> '' AND lyrics_text IS NOT NULL)), CHECK(storage_mode = 'full_text' OR lyrics_text IS NULL) )
table	hobby_music_syntax_features	CREATE TABLE hobby_music_syntax_features ( feature_id TEXT PRIMARY KEY, song_item_id TEXT NOT NULL, lyrics_source TEXT NOT NULL, language TEXT NOT NULL, analyzer TEXT NOT NULL, analyzer_version TEXT NOT NULL, feature_schema TEXT NOT NULL, token_count INTEGER NOT NULL CHECK(token_count >= 0), line_count INTEGER NOT NULL CHECK(line_count >= 0), vocabulary_size INTEGER NOT NULL CHECK(vocabulary_size >= 0), features_json TEXT NOT NULL, source_content_sha256 TEXT NOT NULL, non_reconstructable INTEGER NOT NULL DEFAULT 1 CHECK(non_reconstructable = 1), generated_at TEXT NOT NULL, UNIQUE(song_item_id, lyrics_source, language, analyzer, analyzer_version, source_content_sha256) )
table	hobby_preference_signals	CREATE TABLE hobby_preference_signals ( signal_id TEXT PRIMARY KEY, category TEXT, signal_type TEXT NOT NULL, target_item_id TEXT, target_label TEXT NOT NULL, weight REAL NOT NULL DEFAULT 1.0, evidence_json TEXT NOT NULL, generated_by TEXT NOT NULL, generated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP )
table	hobby_relations	CREATE TABLE hobby_relations ( relation_id TEXT PRIMARY KEY, from_item_id TEXT NOT NULL, to_item_id TEXT NOT NULL, relation_type TEXT NOT NULL, source TEXT NOT NULL, evidence_url TEXT, evidence_json TEXT NOT NULL DEFAULT '{}', created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP )
table	hobby_title_observations	CREATE TABLE hobby_title_observations ( observation_id TEXT PRIMARY KEY, category TEXT NOT NULL, original_title TEXT NOT NULL, normalized_title TEXT NOT NULL, source TEXT NOT NULL, source_batch_id TEXT, status TEXT NOT NULL DEFAULT 'unresolved', resolved_item_id TEXT, resolution_note TEXT, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, resolved_at TEXT )
table	hobby_topic_candidates	CREATE TABLE hobby_topic_candidates ( candidate_id TEXT PRIMARY KEY, category TEXT, topic_type TEXT NOT NULL, target_item_id TEXT, title TEXT NOT NULL, reason TEXT NOT NULL, evidence_json TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'candidate', generated_by TEXT NOT NULL, generated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, used_at TEXT )
`
