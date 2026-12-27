//go:build darwin && cgo

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestResilienceStackModuleKernelImageWitnessOwnFixture(t *testing.T) {
	path, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	path, e = filepath.EvalSymlinks(path)
	if e != nil {
		t.Fatal(e)
	}
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		t.Fatal(e)
	}
	s, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("missing own fixture inode")
	}
	got, e := readDarwinModuleLoadedImage(context.Background(), os.Getpid(), path, uint64(s.Ino), uint32(s.Dev))
	if e != nil || got.Epoch == "" || got.UID != uint32(os.Geteuid()) {
		t.Fatalf("own fixture actual executable not proven: %v", e)
	}
	if _, e = readDarwinModuleLoadedImage(context.Background(), os.Getpid(), path, uint64(s.Ino)+1, uint32(s.Dev)); e == nil {
		t.Fatal("wrong loaded inode admitted")
	}
}

type fixtureInstalledObservation struct {
	path, digest string
	runtime      bool
}

func (c fixtureInstalledObservation) ObserveInstalledArtifact(_ context.Context, _ moduleupdate.LaunchBinding) (resilienceInstalledArtifactObservation, error) {
	f, e := os.Open(c.path)
	if e != nil {
		return resilienceInstalledArtifactObservation{}, e
	}
	return resilienceInstalledArtifactObservation{File: f, Path: c.path, OwnerUID: os.Geteuid(), RunUID: os.Geteuid(), MaximumBytes: 256 << 20, Allowed: map[string]moduleupdate.Identity{c.digest: {Version: "fixture-revision", Digest: c.digest, ExecutableID: "fixture-exec"}}, RequireRuntimeContinuity: c.runtime, Close: func() { f.Close() }}, nil
}

type fixtureRuntimeIdentity string

func (f fixtureRuntimeIdentity) ReadRuntimeContinuity(context.Context, moduleupdate.LaunchBinding) (string, error) {
	return string(f), nil
}
func TestResilienceStackModuleKernelEvidenceArtifactAndRuntimeIdentity(t *testing.T) {
	path, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	path, e = filepath.EvalSymlinks(path)
	if e != nil {
		t.Fatal(e)
	}
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	h := sha256.New()
	_, e = io.Copy(h, f)
	f.Close()
	if e != nil {
		t.Fatal(e)
	}
	digest := hex.EncodeToString(h.Sum(nil))
	cat := fixtureInstalledObservation{path: path, digest: digest, runtime: true}
	exec := resilienceDarwinModuleExecutionEvidence{catalog: cat, runtime: fixtureRuntimeIdentity("model-a-awake")}
	b := moduleupdate.LaunchBinding{}
	snap := resilienceStackSnapshot{Loaded: true, Running: true, PID: os.Getpid()}
	first, e := exec.ObserveExecution(context.Background(), b, snap)
	if e != nil || first.Identity.Digest != digest || !first.Known {
		t.Fatalf("actual fixture image not proven %v", e)
	}
	exec.runtime = fixtureRuntimeIdentity("model-b-awake")
	next, e := exec.ObserveExecution(context.Background(), b, snap)
	if e != nil || next.Epoch == first.Epoch || next.PID != first.PID {
		t.Fatal("same PID external runtime identity substitution not detected")
	}
	exec.runtime = nil
	if _, e = exec.ObserveExecution(context.Background(), b, snap); e == nil {
		t.Fatal("missing external model continuity witness admitted")
	}
	cat.runtime = false
	cat.digest = strings.Repeat("a", 64)
	exec.catalog = cat
	if _, e = exec.ObserveExecution(context.Background(), b, snap); e == nil {
		t.Fatal("unapproved actual loaded image hash admitted")
	}
}

func TestResilienceStackModuleUnsignedNativeEnrollmentRejected(t *testing.T) {
	p, _, _, _ := fixtureEnrolledOwner(t)
	self, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	// Existing non-root test binary is not the exact pinned signed owner. No
	// signing operation, keychain use, privileged path read or XPC install.
	if e = verifyModuleOwnerStaticSignature(self, p.Owner); e == nil {
		t.Fatal("unrelated test image accepted as hardened owner client")
	}
}
