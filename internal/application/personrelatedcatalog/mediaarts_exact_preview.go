package personrelatedcatalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime"
	"net/url"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

const (
	mediaArtsRoot                = "https://mediaarts-db.artmuseums.go.jp/"
	mediaArtsTargetPerson        = mediaArtsRoot + "id/C56645"
	mediaArtsTargetWork          = mediaArtsRoot + "id/C334557"
	mediaArtsTargetAuthority     = "http://id.ndl.go.jp/auth/entity/00207913"
	mediaArtsTerms               = "https://mediag.bunka.go.jp/madb_lab/user_terms/"
	MediaArtsPersonPreviewCredit = "出典：文化庁「MADB Lab」（https://mediag.bunka.go.jp/madb_lab/）をRenCrowが抜粋・加工"
)

// CollectMatsumotoMangaPreview demonstrates one manually cross-checked,
// public identity mapping. It does not choose a person or resolve names on
// its own. The caller may only use the artifact for isolated owner validation.
func CollectMatsumotoMangaPreview(ctx context.Context, f wg.FetchProvider) (CollectionRequest, CollectionResult, error) {
	req := CollectionRequest{MovieCatalogPersonID: "69924", PersonName: "松本大洋", PersonURL: "https://eiga.com/person/69924/", Category: CategoryManga, Source: "mediaarts_db"}
	unavailable := CollectionResult{Status: CollectionStatusUnavailable, Source: req.Source}
	fail := func(code string) (CollectionRequest, CollectionResult, error) {
		r := unavailable
		r.ReasonCode = code
		return req, r, fmt.Errorf("MADB preview: %s", code)
	}
	if f == nil {
		return fail("missing_fetcher")
	}
	const q = `PREFIX id: <https://mediaarts-db.artmuseums.go.jp/id/>
PREFIX s: <https://schema.org/>
PREFIX c: <https://mediaarts-db.artmuseums.go.jp/data/class#>
PREFIX d: <http://purl.org/dc/terms/>
PREFIX p: <https://mediaarts-db.artmuseums.go.jp/data/property#>
SELECT ?agent ?name ?authority ?work ?kind ?edge ?title WHERE {
 VALUES ?agent {id:C56645}
 VALUES ?work {id:C334557}
 VALUES ?kind {c:MangaBookSeries}
 VALUES ?edge {d:creator}
 ?agent a c:Agent; s:name ?name; p:ndla ?authority.
 ?work a ?kind; ?edge ?agent; s:name ?title.
 FILTER(LANG(?title) IN ("","ja") && LANG(?name) IN ("","ja"))
} LIMIT 2`
	endpoint := mediaArtsRoot + "sparql?" + url.Values{"format": {"json"}, "query": {q}}.Encode()
	const max = 64 << 10
	result, e := f.Fetch(ctx, endpoint, wg.FetchPolicy{RequestTimeout: 8 * time.Second, MaxBodyBytes: max})
	switch result.StatusCode {
	case 429:
		return fail("rate_limited")
	case 401, 403:
		return fail("access_denied")
	}
	if e != nil {
		return fail("transport_error")
	}
	mt, _, e := mime.ParseMediaType(result.ContentType)
	if e != nil || (mt != "application/sparql-results+json" && mt != "application/json") || result.StatusCode != 200 || result.FinalURL != endpoint || len(result.Redirects) != 0 || result.FetchedAt.IsZero() || len(result.Body) > max {
		return fail("invalid_response")
	}
	var payload struct {
		Results struct {
			Bindings []map[string]struct {
				Type, Value string
				Lang        string `json:"xml:lang"`
			} `json:"bindings"`
		} `json:"results"`
	}
	if json.Unmarshal(result.Body, &payload) != nil || payload.Results.Bindings == nil {
		return fail("invalid_response")
	}
	if len(payload.Results.Bindings) == 0 {
		return fail("no_exact_relation")
	}
	if len(payload.Results.Bindings) != 1 {
		return fail("ambiguous_relation")
	}
	row := payload.Results.Bindings[0]
	title := "ピンポン"
	for _, want := range []struct{ key, typ, val string }{
		{"agent", "uri", mediaArtsTargetPerson}, {"authority", "literal", mediaArtsTargetAuthority},
		{"name", "literal", req.PersonName}, {"work", "uri", mediaArtsTargetWork},
		{"title", "literal", title}, {"kind", "uri", mediaArtsRoot + "data/class#MangaBookSeries"}, {"edge", "uri", "http://purl.org/dc/terms/creator"},
	} {
		got := row[want.key]
		if got.Type != want.typ || got.Value != want.val || got.Lang != "" && got.Lang != "ja" {
			return fail("identity_or_relation_mismatch")
		}
	}
	at := result.FetchedAt.UTC().Format(time.RFC3339Nano)
	person := "eiga:" + req.MovieCatalogPersonID
	// Match the existing provider's relation ID convention (tuple delimited by NULs).
	relID := sha256.Sum256([]byte(person + "\x00" + req.Category + "\x00" + mediaArtsTargetWork + "\x00" + row["edge"].Value + "\x00"))
	records := []any{
		struct {
			artifactManifest
			SourceInfo map[string]string `json:"source_info"`
		}{
			artifactManifest: artifactManifest{SchemaVersion: SchemaVersion, RecordType: "manifest", RunID: "madb-exact-" + at, PersonRefID: person, MovieCatalogPersonID: req.MovieCatalogPersonID, Category: req.Category, Source: req.Source, RetrievedAt: at, ItemCount: 1, RelationCount: 1},
			SourceInfo:       map[string]string{"authority": mediaArtsRoot, "license": MediaArtsPersonPreviewCredit, "terms_url": mediaArtsTerms},
		},
		artifactIdentity{SchemaVersion: SchemaVersion, RecordType: "identity", PersonRefID: person, MovieCatalogPersonID: req.MovieCatalogPersonID, IdentityState: "confirmed", ExternalIDs: map[string]string{"mediaarts_agent_uri": row["agent"].Value, "ndl_authority_uri": "https://id.ndl.go.jp/auth/entity/00207913"}, EvidenceURL: mediaArtsTargetPerson},
		artifactItem{SchemaVersion: SchemaVersion, RecordType: "item", ItemID: mediaArtsTargetWork, Category: req.Category, ItemType: "series", DisplayName: title, NameOriginal: title, NameJA: &title, NameState: "source_ja", NameJASourceURL: mediaArtsTargetWork, SourceRecordID: mediaArtsTargetWork, CanonicalURL: mediaArtsTargetWork, Source: req.Source, DescriptionTranslation: "not_attempted"},
		artifactRelation{SchemaVersion: SchemaVersion, RecordType: "relation", RelationID: hex.EncodeToString(relID[:]), PersonRefID: person, Category: req.Category, TargetItemID: mediaArtsTargetWork, RelationType: "creator", Source: req.Source, EvidenceURL: mediaArtsTargetWork, ValidationState: "validated"},
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, record := range records {
		if enc.Encode(record) != nil {
			return fail("invalid_artifact")
		}
	}
	hash := sha256.Sum256(b.Bytes())
	return req, CollectionResult{Status: CollectionStatusReady, Source: req.Source, RetrievedAt: at, Artifact: b.Bytes(), ArtifactBytes: int64(b.Len()), ArtifactSHA256: hex.EncodeToString(hash[:])}, nil
}
