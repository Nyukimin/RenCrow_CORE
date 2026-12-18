package personrelatedcatalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// ImportVerifiedCollection is an opt-in, single-writer acceptance gate for an
// isolated owner DB. The caller owns eligibility, source selection and the
// trusted host list, never the provider. It does not activate a runtime job.
// Import commits before LookupWithCoverage; a readback error means reconcile,
// not rollback. A receipt alone must not advance a collection attempt.
func ImportVerifiedCollection(ctx context.Context, db *sql.DB, req CollectionRequest, r CollectionResult, approvedHosts []string) (ImportResult, error) {
	if err := validateCollectionRequest(req); err != nil {
		return ImportResult{}, err
	}
	if req.Source == "" || r.Status != CollectionStatusReady || req.Source != r.Source || len(r.Artifact) > maxCollectorArtifact {
		return ImportResult{}, fmt.Errorf("%w: unexpected collection response", ErrCollectorProtocol)
	}
	if err := verifyArtifactIntegrity(r.Artifact, r.ArtifactSHA256, r.ArtifactBytes); err != nil {
		return ImportResult{}, err
	}
	a, err := parseArtifact(r.Artifact)
	if err != nil {
		return ImportResult{}, err
	}
	if err = validatePersonOwnerBatch(req, a, approvedHosts); err != nil {
		return ImportResult{}, err
	}
	if err = requireHobbySchema(ctx, db); err != nil {
		return ImportResult{}, err
	}
	m := a.Manifest
	want := ImportResult{
		RunID: m.RunID, PersonRefID: m.PersonRefID, MovieCatalogPersonID: m.MovieCatalogPersonID,
		Category: m.Category, Source: m.Source, RetrievedAt: m.RetrievedAt, Status: "success",
		ItemCount: m.ItemCount, RelationCount: m.RelationCount,
		ArtifactSHA256: strings.ToLower(strings.TrimSpace(r.ArtifactSHA256)), ArtifactBytes: r.ArtifactBytes,
	}
	prior, err := readPersonOwnerReceipt(ctx, db, m)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if err = checkPersonOwnerVersion(ctx, db, a); err != nil {
			return ImportResult{}, err
		}
		if _, err = Import(ctx, db, r.Artifact, r.ArtifactSHA256, r.ArtifactBytes); err != nil {
			return ImportResult{}, fmt.Errorf("save: %w", err)
		}
	case err != nil:
		return ImportResult{}, err
	case prior != want:
		return ImportResult{}, fmt.Errorf("%w: immutable receipt mismatch", ErrConflict)
	}
	// An exact replay is read-only, but must still match the current projection.
	// Preserve the run key for reconciliation; do not rewrite the owner's receipt.
	unverified := want
	unverified.Status = "committed_unverified"
	unverified.Error = "owner import committed; readback not verified"
	saved, err := readPersonOwnerReceipt(ctx, db, m)
	if err != nil {
		return unverified, fmt.Errorf("readback: %w", err)
	}
	if saved != want {
		return unverified, fmt.Errorf("readback: %w: receipt mismatch", ErrIntegrity)
	}
	if err = verifyPersonOwnerLookup(ctx, db, a); err != nil {
		return unverified, fmt.Errorf("readback: %w", err)
	}
	return saved, nil
}

func validatePersonOwnerBatch(req CollectionRequest, a parsedArtifact, hosts []string) error {
	m := a.Manifest
	if m.MovieCatalogPersonID != req.MovieCatalogPersonID || m.Category != req.Category || m.Source != req.Source || len(a.Relations) == 0 || len(a.Relations) > 50 || len(a.Items) > len(a.Relations) {
		return fmt.Errorf("%w: unexpected person, category, source or unprovable coverage", ErrInvalidArtifact)
	}
	ids := a.Identity.ExternalIDs
	if (req.Source == "wikidata_award" && (req.WikidataQID == "" || ids["wikidata_qid"] != req.WikidataQID)) ||
		(req.Source == "ndl_bibliography" && (req.NDLAuthorityURI == "" || ids["ndl_authority_uri"] != req.NDLAuthorityURI)) {
		return fmt.Errorf("%w: fixed authority mismatch", ErrInvalidArtifact)
	}
	approved := func(raw string) bool {
		u, err := url.Parse(raw)
		return err == nil && u.Scheme == "https" && u.User == nil && u.Host != "" && u.Host == u.Hostname() && slices.Contains(hosts, strings.ToLower(u.Hostname()))
	}
	if !approved(a.Identity.EvidenceURL) {
		return fmt.Errorf("%w: identity origin", ErrInvalidArtifact)
	}
	related := map[string]bool{}
	for _, rel := range a.Relations {
		if rel.Source != m.Source || !approved(rel.EvidenceURL) {
			return fmt.Errorf("%w: relation origin", ErrInvalidArtifact)
		}
		related[rel.TargetItemID] = true
	}
	for _, item := range a.Items {
		if !related[item.ItemID] || item.Source != m.Source || !approved(item.CanonicalURL) || (item.NameJASourceURL != "" && !approved(item.NameJASourceURL)) {
			return fmt.Errorf("%w: item origin or missing relation", ErrInvalidArtifact)
		}
	}
	return nil
}

func readPersonOwnerReceipt(ctx context.Context, db *sql.DB, m artifactManifest) (ImportResult, error) {
	var r ImportResult
	err := db.QueryRowContext(ctx, `SELECT run_id,person_ref_id,movie_catalog_person_id,category,source,retrieved_at,status,item_count,relation_count,artifact_sha256,artifact_bytes,error
 FROM hobby_collection_receipts WHERE run_id=? AND category=? AND source=?`, m.RunID, m.Category, m.Source).Scan(
		&r.RunID, &r.PersonRefID, &r.MovieCatalogPersonID, &r.Category, &r.Source, &r.RetrievedAt, &r.Status, &r.ItemCount, &r.RelationCount, &r.ArtifactSHA256, &r.ArtifactBytes, &r.Error)
	return r, err
}

// The summary is shared by every person linked to this item; compare on its
// actual owner key, not just the requesting person's last run.
func checkPersonOwnerVersion(ctx context.Context, db *sql.DB, a parsedArtifact) error {
	at, err := parseRetrievedAt(a.Manifest.RetrievedAt)
	if err != nil {
		return err
	}
	for _, item := range a.Items {
		var previous, original string
		err = db.QueryRowContext(ctx, `SELECT retrieved_at,description_original FROM hobby_item_summaries WHERE category=? AND item_id=? AND source=?`, item.Category, item.ItemID, item.Source).Scan(&previous, &original)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		prior, err := parseRetrievedAt(previous)
		if err != nil || !at.After(prior) || (original != "" && item.DescriptionOriginal == "") {
			return fmt.Errorf("%w: stale or incomplete item update", ErrConflict)
		}
	}
	return nil
}

func verifyPersonOwnerLookup(ctx context.Context, db *sql.DB, a parsedArtifact) error {
	m := a.Manifest
	got, err := LookupWithCoverage(ctx, db, m.MovieCatalogPersonID, m.Category, 50)
	if err != nil {
		return err
	}
	rows := make(map[string]RelatedCatalogItem, len(got.Items))
	for _, row := range got.Items {
		rows[row.RelationID] = row
	}
	items := make(map[string]artifactItem, len(a.Items))
	for _, item := range a.Items {
		var current int
		err = db.QueryRowContext(ctx, `SELECT 1 FROM hobby_item_summaries WHERE category=? AND item_id=? AND source=? AND retrieved_at=? AND source_record_id=? AND canonical_url=? AND description_original=? AND description_language=? AND description_ja=?`,
			item.Category, item.ItemID, item.Source, m.RetrievedAt, item.SourceRecordID, item.CanonicalURL, item.DescriptionOriginal, item.DescriptionLanguage, item.DescriptionJA).Scan(&current)
		if err != nil {
			return fmt.Errorf("item version: %w", err)
		}
		items[item.ItemID] = item
	}
	for _, rel := range a.Relations {
		item := items[rel.TargetItemID]
		row, ok := rows[rel.RelationID]
		want := RelatedCatalogItem{
			RelationID: rel.RelationID, PersonRefID: m.PersonRefID, MovieCatalogPersonID: m.MovieCatalogPersonID,
			Category: m.Category, RelationType: rel.RelationType, Source: rel.Source,
			EvidenceURL: rel.EvidenceURL, ValidationState: rel.ValidationState,
			ItemID: item.ItemID, ItemType: item.ItemType, DisplayName: item.DisplayName, NameOriginal: item.NameOriginal, NameState: item.NameState,
			NameJASourceURL: item.NameJASourceURL, SourceRecordID: item.SourceRecordID, CanonicalURL: item.CanonicalURL,
		}
		if item.NameJA != nil {
			want.NameJA = *item.NameJA
		}
		want.SummaryJA, want.SummaryState, want.SummarySourceURL = projectWorkSummary(item.DescriptionOriginal, item.DescriptionLanguage, item.DescriptionJA, item.DescriptionTranslation, item.CanonicalURL)
		if want.SummaryState == "unavailable" {
			// The owner can enrich optional summaries independently of this batch.
			row.SummaryJA, row.SummaryState, row.SummarySourceURL = "", "unavailable", ""
		}
		// Editorial references are maintained separately from source artifacts.
		row.EditorialReferences = nil
		if !ok || row != want {
			return fmt.Errorf("%w: missing or different relation projection", ErrIntegrity)
		}
	}
	return nil
}
