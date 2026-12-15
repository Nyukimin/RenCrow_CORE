package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRejectUnboundItem(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"-category", "anime", "-series", "C7207", "-item", "M20986", "-preview-dir", dir},
		{"-category", "drama", "-series", "C7207", "-item", "M20986", "-number", "1550", "-preview-dir", dir},
		{"-category", "anime", "-series", "C7207", "-item", "M20986", "-number", "1550", "-preview-dir", "."},
	} {
		if run(args) != 2 {
			t.Fatal("accepted invalid invocation")
		}
	}
	if _, e := os.Stat(filepath.Join(dir, "preview.sqlite")); !os.IsNotExist(e) {
		t.Fatal("invalid call modified storage")
	}
}
