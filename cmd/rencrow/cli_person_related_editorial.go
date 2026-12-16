package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	catalog "github.com/Nyukimin/RenCrow_CORE/internal/application/personrelatedcatalog"
)

// This is a local operator command only. No HTTP write route is added.
func runPersonRelatedEditorial(sub string, args []string, in io.Reader, out, errOut io.Writer) int {
	cfg, err := config.LoadConfig(getConfigPath())
	if err != nil {
		fmt.Fprintln(errOut, "cannot load RenCrow config:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err = runEditorialAgainstDB(ctx, sub, args, cfg.Storage.Databases.HobbyGraph, in, out); err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	return 0
}
func runEditorialAgainstDB(ctx context.Context, sub string, args []string, path string, in io.Reader, out io.Writer) error {
	switch sub {
	case "editorial-import":
		if len(args) != 1 || args[0] != "--apply" {
			return errors.New("usage: rencrow person-related editorial-import --apply < batch.json")
		}
		batch, err := decodeEditorialBatch(in)
		if err != nil {
			return err
		}
		target, err := resolveRuntimePersonRelatedCatalogDatabasePath(path, "hobby graph")
		if err != nil {
			return err
		}
		db, err := openRuntimePersonRelatedCatalogReadWrite(target)
		if err != nil {
			return err
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		if err = catalog.EnsureEditorialReferenceSchema(ctx, db); err != nil {
			return err
		}
		if err = catalog.SaveEditorialReferences(ctx, db, batch); err != nil {
			return err
		}
		// Reconcile a lost receipt by exact item/URL and observed_at before retrying.
		return json.NewEncoder(out).Encode(map[string]any{"status": "stored", "processed": len(batch)})
	case "editorial-list":
		if len(args) != 2 {
			return errors.New("usage: rencrow person-related editorial-list CATEGORY ITEM_ID")
		}
		db, err := openRuntimePersonRelatedCatalogReadOnly(path)
		if err != nil {
			return err
		}
		defer db.Close()
		refs, err := catalog.ListEditorialReferences(ctx, db, args[0], args[1])
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(refs)
	default:
		return errors.New("unknown editorial operation")
	}
}
func decodeEditorialBatch(in io.Reader) ([]catalog.EditorialReference, error) {
	const max = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(in, max+1))
	if err != nil || len(raw) > max {
		return nil, errors.New("editorial batch is unreadable or exceeds 64 KiB")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var env struct {
		Schema  string
		Records []catalog.EditorialReference
	}
	if err = dec.Decode(&env); err != nil {
		return nil, fmt.Errorf("invalid editorial batch: %w", err)
	}
	var extra any
	if err = dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("extra JSON after editorial batch")
	}
	if env.Schema != "rencrow.editorial-references.v1" || len(env.Records) < 1 || len(env.Records) > 20 {
		return nil, errors.New("editorial schema or batch size is invalid")
	}
	return env.Records, nil
}
