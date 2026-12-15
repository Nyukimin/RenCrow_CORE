package main

import (
	sf "github.com/Nyukimin/RenCrow_CORE/internal/application/sourcefetcher"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPreviewReopenReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "隔離 DB.sqlite")
	m := sf.ModelEvidence{Repo: "Qwen/A", Revision: strings.Repeat("a", 40), Filename: "model-Q4_0.gguf", FileBytes: 4200000000, QuantizationLabel: "Q4_0", LicenseLabel: "apache-2.0", FetchedAt: time.Now().UTC(), BodySHA256: strings.Repeat("a", 64)}
	first := m
	for i := 0; i < 2; i++ {
		got, inserted, err := verifyPreview(t.Context(), path, m)
		if err != nil || inserted != (i == 0) || got != first {
			t.Fatalf("pass=%d inserted=%t err=%v", i, inserted, err)
		}
		m.FetchedAt = m.FetchedAt.Add(time.Hour)
	}
	m.FileBytes++
	if _, _, err := verifyPreview(t.Context(), path, m); err == nil {
		t.Fatal("same revision was overwritten")
	}
	m.Revision = strings.Repeat("b", 40)
	if _, inserted, err := verifyPreview(t.Context(), path, m); err != nil || !inserted {
		t.Fatal("distinct revision lost")
	}
	got, inserted, err := verifyPreview(t.Context(), path, first)
	if err != nil || inserted || got != first {
		t.Fatal("previous version lost")
	}
}
