package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRejectConflictingSelector(t *testing.T) {
	dir := t.TempDir()
	if run([]string{"-archive", "jm2025.zip", "-preview-dir", dir, "-id", "034462529", "-title", "試験"}) != 2 {
		t.Fatal("invalid query accepted")
	}
	if _, e := os.Stat(filepath.Join(dir, "preview.sqlite")); !os.IsNotExist(e) {
		t.Fatal("database created")
	}
}
