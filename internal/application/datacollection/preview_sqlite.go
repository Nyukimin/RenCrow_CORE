package datacollection

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	_ "modernc.org/sqlite"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const marker = 1380143953

type Preview struct{ db *sql.DB }

func OpenPreview(p string) (*Preview, error) {
	if !filepath.IsAbs(p) || filepath.Base(p) != "preview.sqlite" {
		return nil, fmt.Errorf("absolute preview.sqlite path required")
	}
	info, e := os.Lstat(p)
	fresh := errors.Is(e, os.ErrNotExist)
	if !fresh && (e != nil || !info.Mode().IsRegular()) {
		return nil, fmt.Errorf("invalid preview file")
	}
	if fresh {
		f, e := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return nil, e
		}
		if e = f.Close(); e != nil {
			return nil, e
		}
	}
	db, e := sql.Open("sqlite", p)
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	var id, n int
	if e = db.QueryRow("PRAGMA application_id").Scan(&id); e == nil {
		if fresh && id == 0 {
			e = db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'").Scan(&n)
			if e == nil && n == 0 {
				tx, te := db.Begin()
				e = te
				if e == nil {
					defer tx.Rollback()
					_, e = tx.Exec("CREATE TABLE manifest(owner TEXT, dataset TEXT, body BLOB NOT NULL, PRIMARY KEY(owner,dataset)); CREATE TABLE observation(owner TEXT, dataset TEXT, id TEXT, body BLOB NOT NULL, PRIMARY KEY(owner,dataset,id)); CREATE TABLE revision(owner TEXT, dataset TEXT, id TEXT, captured TEXT, body BLOB NOT NULL, PRIMARY KEY(owner,dataset,id,captured)); PRAGMA application_id=1380143953;")
					if e == nil {
						e = tx.Commit()
					}
				}
			} else if e == nil {
				e = fmt.Errorf("preview file not empty")
			}
		} else if id != marker {
			e = fmt.Errorf("not a RenCrow preview database")
		}
	}
	if e != nil {
		db.Close()
		return nil, e
	}
	return &Preview{db}, nil
}
func (p *Preview) Close() error { return p.db.Close() }
func (p *Preview) Save(ctx context.Context, s Spec, r []Record) (int, error) {
	if e := ValidateSpec(s); e != nil {
		return 0, e
	}
	if e := validateBatch(s, r); e != nil {
		return 0, e
	}
	s.Targets = slices.Clone(s.Targets)
	s.Required = slices.Clone(s.Required)
	s.Hosts = slices.Clone(s.Hosts)
	slices.Sort(s.Targets)
	slices.Sort(s.Required)
	slices.Sort(s.Hosts)
	plan, _ := json.Marshal(s)
	tx, e := p.db.BeginTx(ctx, nil)
	if e != nil {
		return 0, e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, "INSERT INTO manifest VALUES(?,?,?) ON CONFLICT DO NOTHING", s.Owner, s.Dataset, plan); e != nil {
		return 0, e
	}
	var saved []byte
	if e = tx.QueryRowContext(ctx, "SELECT body FROM manifest WHERE owner=? AND dataset=?", s.Owner, s.Dataset).Scan(&saved); e != nil {
		return 0, e
	}
	if !bytes.Equal(plan, saved) {
		return 0, fmt.Errorf("dataset contract changed; create a new revision")
	}
	changed := 0
	for _, v := range r {
		incoming := encode(v)
		var old []byte
		e = tx.QueryRowContext(ctx, "SELECT body FROM observation WHERE owner=? AND dataset=? AND id=?", s.Owner, s.Dataset, v.ID).Scan(&old)
		if e == nil {
			var prev Record
			if e = json.Unmarshal(old, &prev); e != nil {
				return 0, e
			}
			if bytes.Equal(incoming, old) {
				continue
			}
			if !v.At.After(prev.At) {
				return 0, fmt.Errorf("stale or conflicting revision")
			}
			// An observed timestamp advances even if source facts are unchanged.
			prev.At = v.At
			if !bytes.Equal(encode(prev), incoming) {
				changed++
			}
		} else if errors.Is(e, sql.ErrNoRows) {
			changed++
		} else {
			return 0, e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO revision VALUES(?,?,?,?,?)", s.Owner, s.Dataset, v.ID, v.At.UTC().Format(time.RFC3339Nano), incoming); e != nil {
			return 0, e
		}
		if _, e = tx.ExecContext(ctx, "INSERT INTO observation VALUES(?,?,?,?) ON CONFLICT(owner,dataset,id) DO UPDATE SET body=excluded.body", s.Owner, s.Dataset, v.ID, incoming); e != nil {
			return 0, e
		}
	}
	if e = tx.Commit(); e != nil {
		return 0, e
	}
	return changed, nil
}
func (p *Preview) Read(ctx context.Context, owner, dataset string) ([]Record, error) {
	rows, e := p.db.QueryContext(ctx, "SELECT body FROM observation WHERE owner=? AND dataset=? ORDER BY id", owner, dataset)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		var b []byte
		var v Record
		if e = rows.Scan(&b); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(b, &v); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
