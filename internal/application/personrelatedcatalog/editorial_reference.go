package personrelatedcatalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// EditorialReference is a separately labeled owner-curated note or URL.
// It is not a provider quotation, source summary, or input for re-crawling.
type EditorialReference struct {
	Category        string `json:"category"`
	ItemID          string `json:"item_id"`
	Kind            string `json:"kind"`
	Title           string `json:"title"`
	URL             string `json:"url"`
	EditorialNoteJA string `json:"editorial_note_ja,omitempty"`
	ObservedAt      string `json:"observed_at"`
}

// EnsureEditorialReferenceSchema is explicit opt-in. Existing catalog startup,
// source-summary selection, and summary worker routing are unchanged.
func EnsureEditorialReferenceSchema(ctx context.Context, db *sql.DB) error {
	if err := requireHobbySchema(ctx, db); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS hobby_editorial_references ("+
		"category TEXT NOT NULL, item_id TEXT NOT NULL, kind TEXT NOT NULL, "+
		"title TEXT NOT NULL, url TEXT NOT NULL, editorial_note_ja TEXT NOT NULL, observed_at TEXT NOT NULL, "+
		"PRIMARY KEY(category,item_id,kind,url))")
	if err != nil {
		return fmt.Errorf("create editorial reference schema: %w", err)
	}
	return nil
}

type editorialReferenceKey struct{ category, item, kind, url string }

// SaveEditorialReferences is a bounded transaction for trusted owner inputs.
// It does not download URLs, create entities, or update the source-summary
// table or its queue. The caller is responsible for verifying rights and identity.
func SaveEditorialReferences(ctx context.Context, db *sql.DB, entries []EditorialReference) error {
	if len(entries) < 1 || len(entries) > 20 {
		return ErrInvalidLimit
	}
	if db == nil {
		return ErrUnavailable
	}
	validated := make([]EditorialReference, 0, len(entries))
	seen := make(map[editorialReferenceKey]EditorialReference)
	for _, input := range entries {
		row, err := validateEditorialReference(input)
		if err != nil {
			return err
		}
		key := editorialReferenceKey{row.Category, row.ItemID, row.Kind, row.URL}
		if old, exists := seen[key]; exists {
			if old != row {
				return fmt.Errorf("%w: conflicting duplicate editorial reference", ErrInvalidArtifact)
			}
			continue
		}
		seen[key] = row
		validated = append(validated, row)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, e := range validated {
		var exists int
		err = tx.QueryRowContext(ctx, "SELECT 1 FROM hobby_related_items WHERE category=? AND item_id=?", e.Category, e.ItemID).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: catalog item not found", ErrInvalidArtifact)
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO hobby_editorial_references (category,item_id,kind,title,url,editorial_note_ja,observed_at) VALUES(?,?,?,?,?,?,?) "+
			"ON CONFLICT(category,item_id,kind,url) DO UPDATE SET title=excluded.title,editorial_note_ja=excluded.editorial_note_ja,observed_at=excluded.observed_at "+
			"WHERE excluded.observed_at>hobby_editorial_references.observed_at",
			e.Category, e.ItemID, e.Kind, e.Title, e.URL, e.EditorialNoteJA, e.ObservedAt)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListEditorialReferences is a distinct projection for an exact work ID.
// A route displaying it must use a distinct label, never summary_original.
func ListEditorialReferences(ctx context.Context, db *sql.DB, category, itemID string) ([]EditorialReference, error) {
	if db == nil {
		return nil, ErrUnavailable
	}
	if !validEditorialTarget(category, itemID) {
		return nil, ErrInvalidArtifact
	}
	rows, err := db.QueryContext(ctx, "SELECT e.category,e.item_id,e.kind,e.title,e.url,e.editorial_note_ja,e.observed_at FROM hobby_editorial_references e "+
		"JOIN hobby_related_items i ON i.category=e.category AND i.item_id=e.item_id WHERE e.category=? AND e.item_id=? "+
		"ORDER BY e.observed_at DESC,e.kind,e.url LIMIT 20", category, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []EditorialReference{}
	for rows.Next() {
		var v EditorialReference
		if err := rows.Scan(&v.Category, &v.ItemID, &v.Kind, &v.Title, &v.URL, &v.EditorialNoteJA, &v.ObservedAt); err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}

func validEditorialTarget(category, itemID string) bool {
	return (category == CategoryNovel || category == CategoryMusic) && itemID != "" && len(itemID) <= 256 && strings.TrimSpace(itemID) == itemID
}

func validateEditorialReference(e EditorialReference) (EditorialReference, error) {
	fail := func() (EditorialReference, error) {
		return EditorialReference{}, fmt.Errorf("%w: invalid editorial reference", ErrInvalidArtifact)
	}
	e.Title = strings.TrimSpace(e.Title)
	e.EditorialNoteJA = strings.TrimSpace(e.EditorialNoteJA)
	if !validEditorialTarget(e.Category, e.ItemID) || e.Title == "" || !utf8.ValidString(e.Title) || utf8.RuneCountInString(e.Title) > 150 || !utf8.ValidString(e.EditorialNoteJA) || utf8.RuneCountInString(e.EditorialNoteJA) > 240 || len(e.URL) > 2048 {
		return fail()
	}
	switch e.Kind {
	case "editorial_note":
		if e.EditorialNoteJA == "" {
			return fail()
		}
	case "lyrics", "chords", "interview", "liner_notes", "official":
		if e.EditorialNoteJA != "" {
			return fail()
		}
	default:
		return fail()
	}
	u, err := url.Parse(e.URL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || u.Port() != "" || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || u.Opaque != "" {
		return fail()
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if !strings.Contains(host, ".") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localhost") || host == "vertexaisearch.cloud.google.com" || strings.Contains(u.EscapedPath(), "grounding-api-redirect") {
		return fail()
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return fail()
	}
	observed, err := time.Parse(time.RFC3339, e.ObservedAt)
	if err != nil {
		return fail()
	}
	e.ObservedAt = observed.UTC().Format(time.RFC3339)
	return e, nil
}
