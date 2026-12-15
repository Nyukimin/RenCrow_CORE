package moviecatalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// importBackfillTarget verifies the artifact's actual root, uses the existing
// owner's transactional importer, then reads it through the indexed lookup.
func importBackfillTarget(ctx context.Context, db *sql.DB, r CrawlResult, target BackfillTarget) (CatalogImportResult, error) {
	body, err := readBackfillArtifact(r)
	if err != nil {
		return CatalogImportResult{}, err
	}
	label, err := validateBackfillRoot(body, target)
	if err != nil {
		return CatalogImportResult{}, err
	}
	imported, err := ImportJSONL(ctx, db, bytes.NewReader(body), target.URL)
	if err != nil {
		return CatalogImportResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return imported, fmt.Errorf("movie catalog committed but lookup not verified: %w", err)
	}
	result, err := Lookup(db, LookupRequest{Kind: target.Kind, Name: label, Limit: MaxLookupLimit})
	if err != nil {
		return imported, fmt.Errorf("movie catalog committed but lookup failed: %w", err)
	}
	keep := false
	if target.Kind == "movie" {
		for _, v := range result.Movies {
			if v.MovieID == target.ID && v.URL == target.URL && v.Title == label {
				keep = true
				break
			}
		}
	} else {
		for _, v := range result.People {
			if v.PersonID == target.ID && v.URL == target.URL && v.Name == label {
				keep = true
				break
			}
		}
	}
	if !keep {
		return imported, fmt.Errorf("movie catalog committed but the requested ID, URL and label are not visible in lookup")
	}
	return imported, nil
}

func readBackfillArtifact(r CrawlResult) ([]byte, error) {
	f, err := os.Open(strings.TrimSpace(r.ArtifactPath))
	if err != nil {
		return nil, fmt.Errorf("open staged movie artifact: %w", err)
	}
	defer f.Close()
	inf, err := f.Stat()
	if err != nil || !inf.Mode().IsRegular() || inf.Size() > maxCrawlerArtifact || r.ArtifactBytes < 0 || r.ArtifactBytes > maxCrawlerArtifact {
		return nil, fmt.Errorf("invalid staged movie artifact")
	}
	payload, err := io.ReadAll(io.LimitReader(f, maxCrawlerArtifact+1))
	if err != nil || len(payload) > maxCrawlerArtifact || r.ArtifactBytes > 0 && int64(len(payload)) != r.ArtifactBytes {
		return nil, fmt.Errorf("staged movie artifact read or byte-count verification failed")
	}
	sum := sha256.Sum256(payload)
	if hash := strings.ToLower(strings.TrimSpace(r.ArtifactSHA256)); hash != "" && hash != fmt.Sprintf("%x", sum) {
		return nil, fmt.Errorf("staged movie artifact checksum mismatch")
	}
	return payload, nil
}

func validateBackfillRoot(body []byte, t BackfillTarget) (string, error) {
	lines, err := readMovieArtifactLines(bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	if movieArtifactIsV2(lines) {
		g, e := parseMovieCatalogGraphV2(lines)
		if e != nil {
			return "", e
		}
		for _, node := range g.nodes {
			if node.nodeID != g.manifest.rootNodeID {
				continue
			}
			if node.kind == t.Kind && node.targetID == t.ID && node.url == t.URL && strings.TrimSpace(node.label) != "" {
				return node.label, nil
			}
			return "", fmt.Errorf("movie catalog graph root does not match backfill target")
		}
	}
	label := ""
	count := 0
	for _, line := range lines {
		var v movieArtifactRecord
		if e := json.Unmarshal(line.raw, &v); e != nil {
			return "", e
		}
		kind := strings.ToLower(strings.TrimSpace(v.Kind))
		if kind != t.Kind {
			continue
		}
		id, name := v.MovieID, v.Title
		if kind == "person" {
			id, name = v.PersonID, v.Name
		}
		if strings.TrimSpace(id) != t.ID {
			continue
		}
		count++
		if strings.TrimSpace(v.URL) != t.URL {
			return "", fmt.Errorf("record URL does not match requested movie or person")
		}
		label = strings.TrimSpace(name)
	}
	if count != 1 || label == "" {
		return "", fmt.Errorf("movie or person target missing, duplicated, or unlabeled in staged artifact")
	}
	return label, nil
}
