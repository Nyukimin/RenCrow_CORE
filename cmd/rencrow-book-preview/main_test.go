package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInvalidArgumentsNeverCreateDB(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"-isbn", "9784798176742", "-preview-dir", dir},
		{"-isbn", "9784798176741"},
		{"-isbn", "9784798176741", "-preview-dir", "."},
		{"-isbn", "9784798176741", "-preview-dir", dir, "unexpected"},
		{"-isbn", "9784798176741", "-preview-dir", dir, "-source", "https://invalid.example/"},
	} {
		if run(args) != 2 {
			t.Fatal("did not reject invalid invocation")
		}
	}
	if _, e := os.Stat(filepath.Join(dir, "preview.sqlite")); !os.IsNotExist(e) {
		t.Fatal("created file despite invalid arguments")
	}
}
