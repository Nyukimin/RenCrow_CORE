package musiccatalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

const (
	defaultLimit         = 10
	musicDBMaxPage       = 100
	musicDBMaxOffset     = 1000000
	musicDBMaxQueryRunes = 256
)

type CatalogRequest struct {
	Kind   string
	Name   string
	Artist string
	Limit  int
}

type LyricsRequest struct {
	Song        string
	Artist      string
	Language    string
	Information string
	Limit       int
}

type CatalogItem struct {
	ItemID          string         `json:"item_id"`
	Kind            string         `json:"kind"`
	Title           string         `json:"title"`
	Subtitle        string         `json:"subtitle,omitempty"`
	CanonicalSource string         `json:"canonical_source,omitempty"`
	CanonicalURL    string         `json:"canonical_url,omitempty"`
	Metadata        map[string]any `json:"metadata,omitempty"`
	Relations       []Relation     `json:"relations,omitempty"`
}

type Relation struct {
	Type        string `json:"type"`
	ItemID      string `json:"item_id"`
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	Source      string `json:"source,omitempty"`
	EvidenceURL string `json:"evidence_url,omitempty"`
}

type CatalogResult struct {
	Status     string        `json:"status"`
	Kind       string        `json:"kind"`
	Name       string        `json:"name"`
	Artist     string        `json:"artist,omitempty"`
	Items      []CatalogItem `json:"items,omitempty"`
	Candidates []CatalogItem `json:"candidates,omitempty"`
}

type LyricsEntry struct {
	LyricsID         string `json:"lyrics_id"`
	Source           string `json:"source"`
	SourceRecordID   string `json:"source_record_id"`
	CanonicalURL     string `json:"canonical_url"`
	Language         string `json:"language"`
	RightsStatus     string `json:"rights_status"`
	LicenseReference string `json:"license_reference,omitempty"`
	StorageMode      string `json:"storage_mode"`
	ContentSHA256    string `json:"content_sha256"`
	LyricsText       string `json:"lyrics_text,omitempty"`
	FetchedAt        string `json:"fetched_at,omitempty"`
	UpdatedAt        string `json:"updated_at"`
}

type SyntaxFeature struct {
	FeatureID       string         `json:"feature_id"`
	LyricsSource    string         `json:"lyrics_source"`
	Language        string         `json:"language"`
	Analyzer        string         `json:"analyzer"`
	AnalyzerVersion string         `json:"analyzer_version"`
	FeatureSchema   string         `json:"feature_schema"`
	TokenCount      int            `json:"token_count"`
	LineCount       int            `json:"line_count"`
	VocabularySize  int            `json:"vocabulary_size"`
	Features        map[string]any `json:"features"`
	GeneratedAt     string         `json:"generated_at"`
}

type LyricsResult struct {
	Status      string          `json:"status"`
	Song        CatalogItem     `json:"song"`
	Artist      string          `json:"artist,omitempty"`
	Information string          `json:"information"`
	Lyrics      []LyricsEntry   `json:"lyrics,omitempty"`
	Syntax      []SyntaxFeature `json:"syntax,omitempty"`
	Candidates  []CatalogItem   `json:"candidates,omitempty"`
}

type MusicDBRequest struct {
	Query  string
	Limit  int
	Offset int
}

type MusicDBItem struct {
	Song                 string   `json:"song"`
	Artist               string   `json:"artist"`
	CanonicalURL         string   `json:"canonical_url"`
	Source               string   `json:"source"`
	Language             string   `json:"language"`
	StorageMode          string   `json:"storage_mode"`
	RightsStatus         string   `json:"rights_status"`
	TokenCount           *int     `json:"token_count,omitempty"`
	LineCount            *int     `json:"line_count,omitempty"`
	VocabularySize       *int     `json:"vocabulary_size,omitempty"`
	UniqueRatio          *float64 `json:"unique_ratio,omitempty"`
	RepeatedLineCount    *int     `json:"repeated_line_count,omitempty"`
	QuestionLineCount    *int     `json:"question_line_count,omitempty"`
	ExclamationLineCount *int     `json:"exclamation_line_count,omitempty"`
}

type MusicDBResult struct {
	Total int           `json:"total"`
	Items []MusicDBItem `json:"items"`
}

func ValidateIndexedSchema(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return fmt.Errorf("music catalog database is nil")
	}
	for _, object := range []string{
		"hobby_items", "hobby_relations", "hobby_music_lyrics", "hobby_music_syntax_features",
		"idx_hobby_music_items_type_title", "idx_hobby_music_relations_from", "idx_hobby_music_relations_to",
		"idx_hobby_music_lyrics_song_language", "idx_hobby_music_syntax_song_language",
	} {
		var count int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = ?`, object).Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			return fmt.Errorf("required music catalog schema object %s is missing", object)
		}
	}
	return nil
}

// EnsureIndexedLookupSchema is the startup-only migration boundary. Runtime
// lookup opens the database read-only after these fixed named indexes exist.
func EnsureIndexedLookupSchema(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return fmt.Errorf("music catalog database is nil")
	}
	if _, err := db.ExecContext(ctx, `
CREATE INDEX IF NOT EXISTS idx_hobby_music_items_type_title
  ON hobby_items(category, item_type, normalized_title)
  WHERE category = 'music' AND item_type IN ('artist','song');
CREATE INDEX IF NOT EXISTS idx_hobby_music_relations_from
  ON hobby_relations(from_item_id, relation_type, to_item_id);
CREATE INDEX IF NOT EXISTS idx_hobby_music_relations_to
  ON hobby_relations(to_item_id, relation_type, from_item_id);
CREATE INDEX IF NOT EXISTS idx_hobby_music_lyrics_song_language
  ON hobby_music_lyrics(song_item_id, language, source);
CREATE INDEX IF NOT EXISTS idx_hobby_music_syntax_song_language
  ON hobby_music_syntax_features(song_item_id, language, analyzer);`); err != nil {
		return err
	}
	return ValidateIndexedSchema(ctx, db)
}

func LookupCatalog(ctx context.Context, db *sql.DB, req CatalogRequest) (CatalogResult, error) {
	req.Name = strings.TrimSpace(req.Name)
	req.Artist = strings.TrimSpace(req.Artist)
	if req.Kind != "artist" && req.Kind != "song" {
		return CatalogResult{}, fmt.Errorf("kind must be artist or song")
	}
	if req.Name == "" {
		return CatalogResult{}, fmt.Errorf("name is required")
	}
	limit := boundedLimit(req.Limit)
	query := `SELECT i.item_id,i.item_type,i.title,COALESCE(i.subtitle,''),COALESCE(i.canonical_source,''),COALESCE(i.canonical_url,''),COALESCE(i.metadata_json,'{}')
FROM hobby_items i
WHERE i.category='music' AND i.item_type=? AND i.normalized_title=?`
	args := []any{req.Kind, normalizeTitle(req.Name)}
	if req.Kind == "song" && req.Artist != "" {
		query += ` AND EXISTS (
SELECT 1 FROM hobby_relations r JOIN hobby_items a ON a.item_id=r.from_item_id
WHERE r.to_item_id=i.item_id AND r.relation_type='performed' AND a.category='music' AND a.item_type='artist' AND a.normalized_title=?)`
		args = append(args, normalizeTitle(req.Artist))
	}
	query += ` ORDER BY i.title,i.item_id LIMIT ?`
	args = append(args, limit+1)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return CatalogResult{}, err
	}
	defer rows.Close()
	items := make([]CatalogItem, 0, limit+1)
	for rows.Next() {
		item, scanErr := scanCatalogItem(rows)
		if scanErr != nil {
			return CatalogResult{}, scanErr
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return CatalogResult{}, err
	}
	if err := rows.Close(); err != nil {
		return CatalogResult{}, err
	}
	for index := range items {
		items[index].Relations, err = lookupRelations(ctx, db, items[index].ItemID, limit)
		if err != nil {
			return CatalogResult{}, err
		}
	}
	result := CatalogResult{Status: "ok", Kind: req.Kind, Name: req.Name, Artist: req.Artist, Items: items}
	if len(items) == 0 {
		result.Status = "not_found"
	} else if len(items) > 1 {
		result.Status = "ambiguous"
		result.Candidates = items
		result.Items = nil
	}
	return result, nil
}

func LookupLyrics(ctx context.Context, db *sql.DB, req LyricsRequest) (LyricsResult, error) {
	catalog, err := LookupCatalog(ctx, db, CatalogRequest{Kind: "song", Name: req.Song, Artist: req.Artist, Limit: req.Limit})
	if err != nil {
		return LyricsResult{}, err
	}
	result := LyricsResult{Status: catalog.Status, Artist: strings.TrimSpace(req.Artist), Information: req.Information, Candidates: catalog.Candidates}
	if catalog.Status != "ok" || len(catalog.Items) != 1 {
		return result, nil
	}
	result.Song = catalog.Items[0]
	limit := boundedLimit(req.Limit)
	language := strings.TrimSpace(req.Language)
	switch req.Information {
	case "rights", "full_text":
		query := `SELECT lyrics_id,source,source_record_id,canonical_url,language,rights_status,COALESCE(license_reference,''),storage_mode,content_sha256,COALESCE(fetched_at,''),updated_at`
		if req.Information == "full_text" {
			query += `,COALESCE(lyrics_text,'')`
		}
		query += ` FROM hobby_music_lyrics WHERE song_item_id=?`
		args := []any{result.Song.ItemID}
		if language != "" {
			query += ` AND language=?`
			args = append(args, language)
		}
		if req.Information == "full_text" {
			query += ` AND storage_mode='full_text' AND rights_status IN ('licensed','public_domain','user_owned') AND TRIM(COALESCE(license_reference,''))<>''`
		}
		query += ` ORDER BY language,source LIMIT ?`
		args = append(args, limit)
		rows, queryErr := db.QueryContext(ctx, query, args...)
		if queryErr != nil {
			return LyricsResult{}, queryErr
		}
		defer rows.Close()
		for rows.Next() {
			var entry LyricsEntry
			if req.Information == "full_text" {
				err = rows.Scan(&entry.LyricsID, &entry.Source, &entry.SourceRecordID, &entry.CanonicalURL, &entry.Language, &entry.RightsStatus, &entry.LicenseReference, &entry.StorageMode, &entry.ContentSHA256, &entry.FetchedAt, &entry.UpdatedAt, &entry.LyricsText)
			} else {
				err = rows.Scan(&entry.LyricsID, &entry.Source, &entry.SourceRecordID, &entry.CanonicalURL, &entry.Language, &entry.RightsStatus, &entry.LicenseReference, &entry.StorageMode, &entry.ContentSHA256, &entry.FetchedAt, &entry.UpdatedAt)
			}
			if err != nil {
				return LyricsResult{}, err
			}
			result.Lyrics = append(result.Lyrics, entry)
		}
		if err := rows.Err(); err != nil {
			return LyricsResult{}, err
		}
	case "syntax":
		query := `SELECT feature_id,lyrics_source,language,analyzer,analyzer_version,feature_schema,token_count,line_count,vocabulary_size,features_json,generated_at
FROM hobby_music_syntax_features f WHERE f.song_item_id=? AND f.non_reconstructable=1
AND EXISTS (SELECT 1 FROM hobby_music_lyrics l WHERE l.song_item_id=f.song_item_id
AND l.source=f.lyrics_source AND l.language=f.language AND l.content_sha256=f.source_content_sha256
AND NOT (l.storage_mode='reference_only' AND f.token_count=0 AND f.line_count=0 AND f.vocabulary_size=0))`
		args := []any{result.Song.ItemID}
		if language != "" {
			query += ` AND language=?`
			args = append(args, language)
		}
		query += ` ORDER BY language,lyrics_source,analyzer LIMIT ?`
		args = append(args, limit)
		rows, queryErr := db.QueryContext(ctx, query, args...)
		if queryErr != nil {
			return LyricsResult{}, queryErr
		}
		defer rows.Close()
		for rows.Next() {
			var feature SyntaxFeature
			var raw string
			if err := rows.Scan(&feature.FeatureID, &feature.LyricsSource, &feature.Language, &feature.Analyzer, &feature.AnalyzerVersion, &feature.FeatureSchema, &feature.TokenCount, &feature.LineCount, &feature.VocabularySize, &raw, &feature.GeneratedAt); err != nil {
				return LyricsResult{}, err
			}
			_ = json.Unmarshal([]byte(raw), &feature.Features)
			result.Syntax = append(result.Syntax, feature)
		}
		if err := rows.Err(); err != nil {
			return LyricsResult{}, err
		}
	default:
		return LyricsResult{}, fmt.Errorf("information must be rights, syntax, or full_text")
	}
	return result, nil
}

func ValidateMusicDBRequest(req MusicDBRequest) error {
	if !utf8.ValidString(req.Query) || strings.ContainsRune(req.Query, 0) || utf8.RuneCountInString(req.Query) > musicDBMaxQueryRunes {
		return fmt.Errorf("music database query is invalid")
	}
	if req.Limit < 1 || req.Limit > musicDBMaxPage {
		return fmt.Errorf("music database limit is invalid")
	}
	if req.Offset < 0 || req.Offset > musicDBMaxOffset {
		return fmt.Errorf("music database offset is invalid")
	}
	return nil
}

func ValidateMusicDBResult(result MusicDBResult, request MusicDBRequest) error {
	if err := ValidateMusicDBRequest(request); err != nil {
		return err
	}
	if result.Total < 0 || result.Items == nil || len(result.Items) > request.Limit || (len(result.Items) > 0 && request.Offset+len(result.Items) > result.Total) {
		return fmt.Errorf("music database result is invalid")
	}
	for _, item := range result.Items {
		if !validMusicDBText(item.Song, 2000, true) || !validMusicDBText(item.Artist, 2000, false) || !validMusicDBText(item.CanonicalURL, 4096, false) || !validMusicDBText(item.Source, 256, true) || !validMusicDBText(item.Language, 32, false) {
			return fmt.Errorf("music database item text is invalid")
		}
		if item.StorageMode != "reference_only" && item.StorageMode != "hash_only" && item.StorageMode != "full_text" {
			return fmt.Errorf("music database storage mode is invalid")
		}
		if item.RightsStatus != "licensed" && item.RightsStatus != "public_domain" && item.RightsStatus != "user_owned" && item.RightsStatus != "unknown" && item.RightsStatus != "restricted" {
			return fmt.Errorf("music database rights status is invalid")
		}
		for _, count := range []*int{item.TokenCount, item.LineCount, item.VocabularySize, item.RepeatedLineCount, item.QuestionLineCount, item.ExclamationLineCount} {
			if count != nil && *count < 0 {
				return fmt.Errorf("music database analysis count is invalid")
			}
		}
		if item.UniqueRatio != nil && (math.IsNaN(*item.UniqueRatio) || math.IsInf(*item.UniqueRatio, 0) || *item.UniqueRatio < 0 || *item.UniqueRatio > 1) {
			return fmt.Errorf("music database analysis ratio is invalid")
		}
	}
	return nil
}

func validMusicDBText(value string, maxRunes int, required bool) bool {
	return utf8.ValidString(value) && !strings.ContainsRune(value, 0) && !strings.ContainsRune(value, utf8.RuneError) && utf8.RuneCountInString(value) <= maxRunes && (!required || strings.TrimSpace(value) != "")
}

func BrowseMusicDB(ctx context.Context, db *sql.DB, req MusicDBRequest) (MusicDBResult, error) {
	if db == nil {
		return MusicDBResult{}, fmt.Errorf("music database is nil")
	}
	if err := ValidateMusicDBRequest(req); err != nil {
		return MusicDBResult{}, err
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return MusicDBResult{}, err
	}
	defer tx.Rollback()
	query := strings.TrimSpace(req.Query)
	where := `(? = '' OR instr(lower(s.title), lower(?)) > 0 OR instr(lower(l.source), lower(?)) > 0 OR instr(lower(l.language), lower(?)) > 0 OR instr(lower(l.canonical_url), lower(?)) > 0 OR EXISTS (
  SELECT 1 FROM hobby_relations r
  JOIN hobby_items a ON a.item_id = r.from_item_id
  WHERE r.to_item_id = s.item_id AND r.relation_type = 'performed'
    AND a.category = 'music' AND a.item_type = 'artist'
    AND instr(lower(a.title), lower(?)) > 0
))`
	searchArgs := []any{query, query, query, query, query, query}
	var result MusicDBResult
	if err := tx.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM hobby_music_lyrics l
JOIN hobby_items s ON s.item_id = l.song_item_id AND s.category = 'music' AND s.item_type = 'song'
WHERE `+where, searchArgs...).Scan(&result.Total); err != nil {
		return MusicDBResult{}, err
	}
	rows, err := tx.QueryContext(ctx, `
SELECT s.title,
  COALESCE((SELECT group_concat(artist_title, ', ') FROM (
    SELECT DISTINCT a.title AS artist_title
    FROM hobby_relations r
    JOIN hobby_items a ON a.item_id = r.from_item_id AND a.category = 'music' AND a.item_type = 'artist'
    WHERE r.to_item_id = s.item_id AND r.relation_type = 'performed'
    ORDER BY a.title
  )), ''),
  COALESCE(NULLIF(l.canonical_url, ''), s.canonical_url, ''), l.source, l.language, l.storage_mode, l.rights_status,
  f.token_count, f.line_count, f.vocabulary_size, COALESCE(f.features_json, '')
FROM hobby_music_lyrics l
JOIN hobby_items s ON s.item_id = l.song_item_id AND s.category = 'music' AND s.item_type = 'song'
LEFT JOIN hobby_music_syntax_features f ON f.feature_id = (
  SELECT sf.feature_id
  FROM hobby_music_syntax_features sf
  WHERE sf.song_item_id = l.song_item_id AND sf.lyrics_source = l.source
    AND sf.language = l.language AND sf.source_content_sha256 = l.content_sha256
    AND sf.non_reconstructable = 1
    AND NOT (l.storage_mode='reference_only' AND sf.token_count=0 AND sf.line_count=0 AND sf.vocabulary_size=0)
  ORDER BY sf.generated_at DESC, sf.feature_id
  LIMIT 1
)
WHERE `+where+`
ORDER BY l.updated_at DESC, s.title, l.language, l.source, l.lyrics_id
LIMIT ? OFFSET ?`, append(searchArgs, req.Limit, req.Offset)...)
	if err != nil {
		return MusicDBResult{}, err
	}
	defer rows.Close()
	result.Items = make([]MusicDBItem, 0, req.Limit)
	for rows.Next() {
		var item MusicDBItem
		var tokenCount, lineCount, vocabularySize sql.NullInt64
		var rawFeatures string
		if err := rows.Scan(&item.Song, &item.Artist, &item.CanonicalURL, &item.Source, &item.Language, &item.StorageMode, &item.RightsStatus, &tokenCount, &lineCount, &vocabularySize, &rawFeatures); err != nil {
			return MusicDBResult{}, err
		}
		item.TokenCount = nullableMusicDBInt(tokenCount)
		item.LineCount = nullableMusicDBInt(lineCount)
		item.VocabularySize = nullableMusicDBInt(vocabularySize)
		if rawFeatures != "" && len(rawFeatures) <= 16<<10 {
			var summary struct {
				UniqueRatio          *float64 `json:"unique_ratio"`
				RepeatedLineCount    *int     `json:"repeated_line_count"`
				QuestionLineCount    *int     `json:"question_line_count"`
				ExclamationLineCount *int     `json:"exclamation_line_count"`
				NonReconstructable   bool     `json:"non_reconstructable"`
			}
			if json.Unmarshal([]byte(rawFeatures), &summary) == nil && summary.NonReconstructable {
				if summary.UniqueRatio != nil && *summary.UniqueRatio >= 0 && *summary.UniqueRatio <= 1 {
					item.UniqueRatio = summary.UniqueRatio
				}
				item.RepeatedLineCount = nonnegativeMusicDBInt(summary.RepeatedLineCount)
				item.QuestionLineCount = nonnegativeMusicDBInt(summary.QuestionLineCount)
				item.ExclamationLineCount = nonnegativeMusicDBInt(summary.ExclamationLineCount)
			}
		}
		result.Items = append(result.Items, item)
	}
	if err := rows.Err(); err != nil {
		return MusicDBResult{}, err
	}
	if err := rows.Close(); err != nil {
		return MusicDBResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return MusicDBResult{}, err
	}
	if err := ValidateMusicDBResult(result, req); err != nil {
		return MusicDBResult{}, err
	}
	return result, nil
}

func nullableMusicDBInt(value sql.NullInt64) *int {
	if !value.Valid || value.Int64 < 0 {
		return nil
	}
	converted := int(value.Int64)
	return &converted
}

func nonnegativeMusicDBInt(value *int) *int {
	if value == nil || *value < 0 {
		return nil
	}
	return value
}

type rowScanner interface{ Scan(...any) error }

func scanCatalogItem(row rowScanner) (CatalogItem, error) {
	var item CatalogItem
	var raw string
	if err := row.Scan(&item.ItemID, &item.Kind, &item.Title, &item.Subtitle, &item.CanonicalSource, &item.CanonicalURL, &raw); err != nil {
		return CatalogItem{}, err
	}
	_ = json.Unmarshal([]byte(raw), &item.Metadata)
	return item, nil
}

func lookupRelations(ctx context.Context, db *sql.DB, itemID string, limit int) ([]Relation, error) {
	rows, err := db.QueryContext(ctx, `SELECT r.relation_type,o.item_id,o.item_type,o.title,r.source,COALESCE(r.evidence_url,'')
FROM hobby_relations r JOIN hobby_items o ON o.item_id=CASE WHEN r.from_item_id=? THEN r.to_item_id ELSE r.from_item_id END
WHERE r.from_item_id=? OR r.to_item_id=? ORDER BY r.relation_type,o.title LIMIT ?`, itemID, itemID, itemID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var relations []Relation
	for rows.Next() {
		var relation Relation
		if err := rows.Scan(&relation.Type, &relation.ItemID, &relation.Kind, &relation.Title, &relation.Source, &relation.EvidenceURL); err != nil {
			return nil, err
		}
		relations = append(relations, relation)
	}
	return relations, rows.Err()
}

func boundedLimit(limit int) int {
	if limit < 1 {
		return defaultLimit
	}
	if limit > 20 {
		return 20
	}
	return limit
}

func normalizeTitle(value string) string { return strings.ToLower(strings.TrimSpace(value)) }
