//go:build !windows

package tools

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestReadImageOCRSourceRejectsFIFOWithoutOpeningIt(t *testing.T) {
	workspace := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(workspace, "pipe.png"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readImageOCRSource(workspace, "pipe.png"); !errors.Is(err, errImageOCRNonRegular) {
		t.Fatalf("FIFO source error = %v, want non-regular validation rejection", err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "pipe.png")); err != nil {
		t.Fatalf("FIFO fixture disappeared: %v", err)
	}
}
