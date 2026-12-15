// Command rencrow-model-preview only queries two known public metadata records.
// It never reads production settings and never opens a database supplied by a caller.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	sf "github.com/Nyukimin/RenCrow_CORE/internal/application/sourcefetcher"
	_ "modernc.org/sqlite"
)

func main() {
	if len(os.Args) != 2 || os.Args[1] != "-live" {
		fmt.Fprintln(os.Stderr, "metadata preview OFF; opt in with -live")
		return
	}
	if err := run(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	dir, err := os.MkdirTemp("", "rencrow-model-preview-")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "preview.sqlite")
	fmt.Fprintln(os.Stderr, "isolated:", path)
	encoder := json.NewEncoder(os.Stdout)
	for _, query := range []struct{ repo, file string }{
		{"Qwen/Qwen3-0.6B-GGUF", "Qwen3-0.6B-Q8_0.gguf"},
		{"Qwen/Qwen2.5-Coder-7B-Instruct-GGUF", "qwen2.5-coder-7b-instruct-q4_k_m.gguf"},
	} {
		start := time.Now()
		m, err := sf.LookupPublicGGUF(ctx, query.repo, query.file)
		if err != nil {
			return err
		}
		elapsed := time.Since(start)
		for attempt := 0; attempt < 2; attempt++ {
			got, inserted, err := verifyPreview(ctx, path, m)
			if err != nil {
				return err
			}
			if inserted != (attempt == 0) || got != m {
				return errors.New("unexpected preview readback")
			}
		}
		if err := encoder.Encode(struct {
			Evidence    sf.ModelEvidence `json:"evidence"`
			ElapsedMS   int64            `json:"elapsed_ms"`
			Replay      string           `json:"replay"`
			Measurement string           `json:"runtime"`
		}{m, elapsed.Milliseconds(), "reopened twice, identical receipt, one insert", "VRAM and KV cache not measured"}); err != nil {
			return err
		}
	}
	return nil
}

// verifyPreview writes one snapshot, closes SQLite and loads it read-only.
// The first receipt wins on re-observation. Immutable field drift is an error.
func verifyPreview(ctx context.Context, path string, m sf.ModelEvidence) (sf.ModelEvidence, bool, error) {
	var stored sf.ModelEvidence
	absolute, err := filepath.Abs(path)
	if err != nil {
		return stored, false, err
	}
	p := filepath.ToSlash(absolute)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return stored, false, err
	}
	inserted, err := save(ctx, db, m)
	closeErr := db.Close()
	if err != nil {
		return stored, false, err
	}
	if closeErr != nil {
		return stored, false, closeErr
	}
	u.RawQuery = "mode=ro"
	reader, err := sql.Open("sqlite", u.String())
	if err != nil {
		return stored, false, err
	}
	defer reader.Close()
	var b string
	if err = reader.QueryRowContext(ctx, `SELECT evidence FROM preview_model_files WHERE repo=? AND revision=? AND filename=?`, m.Repo, m.Revision, m.Filename).Scan(&b); err != nil {
		return stored, false, err
	}
	if err = json.Unmarshal([]byte(b), &stored); err != nil {
		return stored, false, err
	}
	if stored.Repo != m.Repo || stored.Revision != m.Revision || stored.Filename != m.Filename || stored.FileBytes != m.FileBytes || stored.PublishedSHA256 != m.PublishedSHA256 || stored.LicenseLabel != m.LicenseLabel || stored.QuantizationLabel != m.QuantizationLabel {
		return stored, false, errors.New("conflicting evidence for immutable file")
	}
	return stored, inserted, nil
}

func save(ctx context.Context, db *sql.DB, m sf.ModelEvidence) (bool, error) {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS preview_model_files(
 repo TEXT NOT NULL,revision TEXT NOT NULL,filename TEXT NOT NULL,
 evidence TEXT NOT NULL CHECK(json_valid(evidence)), PRIMARY KEY(repo,revision,filename))`); err != nil {
		return false, err
	}
	b, err := json.Marshal(m)
	if err != nil {
		return false, err
	}
	result, err := db.ExecContext(ctx, `INSERT INTO preview_model_files(repo,revision,filename,evidence) VALUES(?,?,?,?) ON CONFLICT(repo,revision,filename) DO NOTHING`, m.Repo, m.Revision, m.Filename, string(b))
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}
