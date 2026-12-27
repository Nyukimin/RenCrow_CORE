//go:build unix

package moduleupdate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type generationLeaseFixture struct{ held bool }

func (l *generationLeaseFixture) VerifyExclusiveGenerationLease(context.Context) error {
	if !l.held {
		return ErrDenied
	}
	return nil
}

type diskGenerationFixture struct {
	s                             *UnixReleaseGenerationStore
	lease                         *generationLeaseFixture
	root                          string
	old, next                     GenerationPointer
	oldGeneration, nextGeneration ReleaseGeneration
}

func newDiskGenerationFixture(t *testing.T) diskGenerationFixture {
	t.Helper()
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	if e = os.Chmod(root, 0o700); e != nil {
		t.Fatal(e)
	}
	anchor, e := os.Open(root)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { anchor.Close() })
	lease := &generationLeaseFixture{held: true}
	s := &UnixReleaseGenerationStore{path: root, owner: os.Geteuid(), anchor: anchor, anchorPath: root, lease: lease}
	f := newPublicationFixture(t)
	oldG := copyValue(f.store.active)
	old := f.store.pointer
	result, e := f.publisher.Publish(context.Background(), f.request)
	if e != nil {
		t.Fatal(e)
	}
	next := result.Pointer
	nextG := copyValue(f.store.active)
	// Initial genesis provisioning exists only in this owned temp fixture.
	dir, gid, e := s.openDir()
	if e != nil {
		t.Fatal(e)
	}
	defer dir.Close()
	name, _ := generationName(old)
	if e = s.publishNew(context.Background(), dir, gid, name, oldG, 0o400); e != nil {
		t.Fatal(e)
	}
	if e = s.publishNew(context.Background(), dir, gid, releaseCurrentName, old, 0o600); e != nil {
		t.Fatal(e)
	}
	return diskGenerationFixture{s: s, lease: lease, root: root, old: old, next: next, oldGeneration: oldG, nextGeneration: nextG}
}
func (f diskGenerationFixture) reopen() *UnixReleaseGenerationStore {
	return &UnixReleaseGenerationStore{path: f.root, owner: f.s.owner, anchor: f.s.anchor, anchorPath: f.root, lease: f.lease}
}
func (f diskGenerationFixture) stage(t *testing.T) {
	t.Helper()
	p, e := f.s.StageImmutable(context.Background(), f.nextGeneration)
	if e != nil || p != f.next {
		t.Fatal(p, e)
	}
}
func assertDiskPointer(t *testing.T, s *UnixReleaseGenerationStore, want GenerationPointer) {
	t.Helper()
	p, g, e := s.ReadSettled(context.Background())
	if e != nil || p != want || VerifyGenerationSnapshot(p, g) != nil {
		t.Fatal(p, e)
	}
}
func TestGenerationDiskAtomicPublicationDuplicateAndLease(t *testing.T) {
	f := newDiskGenerationFixture(t)
	ctx := context.Background()
	assertDiskPointer(t, f.s, f.old)
	f.stage(t)
	name, _ := generationName(f.next)
	path := filepath.Join(f.root, name)
	first, e := os.Stat(path)
	if e != nil || first.Mode().Perm() != 0o400 {
		t.Fatal("immutable mode", e)
	}
	f.stage(t)
	second, e := os.Stat(path)
	if e != nil || !os.SameFile(first, second) {
		t.Fatal("duplicate stage overwritten")
	}
	assertDiskPointer(t, f.s, f.old)
	f.lease.held = false
	if _, _, e := f.s.ReadSettled(ctx); !errors.Is(e, ErrDenied) {
		t.Fatal("lease bypass")
	}
	if e := f.s.CompareSwap(ctx, f.old, f.next); !errors.Is(e, ErrDenied) {
		t.Fatal("mutation without lease")
	}
	f.lease.held = true
	oldHandle, e := os.Open(filepath.Join(f.root, releaseCurrentName))
	if e != nil {
		t.Fatal(e)
	}
	defer oldHandle.Close()
	oldInfo, _ := oldHandle.Stat()
	if e = f.s.CompareSwap(ctx, f.old, f.next); e != nil {
		t.Fatal(e)
	}
	assertDiskPointer(t, f.reopen(), f.next)
	currentInfo, _ := os.Stat(filepath.Join(f.root, releaseCurrentName))
	if os.SameFile(oldInfo, currentInfo) || currentInfo.Mode().Perm() != 0o600 {
		t.Fatal("pointer not atomically replaced")
	}
	if _, e = os.Stat(filepath.Join(f.root, releasePendingName)); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("terminal pending not cleaned", e)
	}
	if e = f.s.CompareSwap(ctx, f.old, f.next); !errors.Is(e, ErrConflict) {
		t.Fatal("stale CAS succeeded", e)
	}
}
func TestGenerationDiskInterruptedPointerOldOrNewRecovered(t *testing.T) {
	for _, point := range []string{"before-rename", "after-rename"} {
		t.Run(point, func(t *testing.T) {
			f := newDiskGenerationFixture(t)
			f.stage(t)
			ctx := context.Background()
			f.s.interrupt = func(at string) error {
				if at == point {
					return errors.New("fixture termination")
				}
				return nil
			}
			if e := f.s.CompareSwap(ctx, f.old, f.next); !errors.Is(e, ErrGenerationUnsettled) {
				t.Fatal(e)
			}
			path := filepath.Join(f.root, releasePendingName)
			info, e := os.Stat(path)
			if e != nil || info.Mode().Perm() != 0o600 {
				t.Fatal("pending not durable", e)
			}
			// Fresh store object, same exact trusted lock lease. Inspect actual disk.
			want := f.old
			if point == "after-rename" {
				want = f.next
			}
			assertDiskPointer(t, f.reopen(), want)
			if _, e = os.Stat(path); !errors.Is(e, os.ErrNotExist) {
				t.Fatal("settled pending not removed")
			}
		})
	}
}
func TestGenerationDiskPreservesUnknownOrDivergentPending(t *testing.T) {
	for mode := range map[string]bool{"divergent pointer": true, "missing pointer": true, "corrupt generation": true, "corrupt pending": true} {
		t.Run(mode, func(t *testing.T) {
			f := newDiskGenerationFixture(t)
			f.stage(t)
			ctx := context.Background()
			f.s.interrupt = func(at string) error {
				if at == "before-rename" {
					return errors.New("fixture interruption")
				}
				return nil
			}
			if e := f.s.CompareSwap(ctx, f.old, f.next); !errors.Is(e, ErrGenerationUnsettled) {
				t.Fatal(e)
			}
			switch mode {
			case "divergent pointer":
				// Valid canonical pointer+generation, but not one of pending exact old/new.
				g := copyValue(f.nextGeneration)
				g.Revision = 2
				g.PreviousDigest = f.next.Digest
				p, _ := generationPointer(g)
				dir, gid, e := f.s.openDir()
				if e != nil {
					t.Fatal(e)
				}
				name, _ := generationName(p)
				if e = f.s.publishNew(ctx, dir, gid, name, g, 0o400); e != nil {
					dir.Close()
					t.Fatal(e)
				}
				dir.Close()
				raw, _ := json.Marshal(p)
				if e = os.WriteFile(filepath.Join(f.root, releaseCurrentName), raw, 0o600); e != nil {
					t.Fatal(e)
				}
			case "missing pointer":
				if e := os.Remove(filepath.Join(f.root, releaseCurrentName)); e != nil {
					t.Fatal(e)
				}
			case "corrupt generation":
				name, _ := generationName(f.next)
				path := filepath.Join(f.root, name)
				if e := os.Chmod(path, 0o600); e != nil {
					t.Fatal(e)
				}
				if e := os.WriteFile(path, []byte("{}"), 0o600); e != nil {
					t.Fatal(e)
				}
				if e := os.Chmod(path, 0o400); e != nil {
					t.Fatal(e)
				}
			case "corrupt pending":
				if e := os.WriteFile(filepath.Join(f.root, releasePendingName), []byte("{}"), 0o600); e != nil {
					t.Fatal(e)
				}
			}
			pendingPath := filepath.Join(f.root, releasePendingName)
			before, _ := os.ReadFile(pendingPath)
			if _, _, e := f.reopen().ReadSettled(ctx); !errors.Is(e, ErrGenerationUnsettled) {
				t.Fatal("ambiguous pointer accepted", e)
			}
			after, e := os.ReadFile(pendingPath)
			if e != nil || string(after) != string(before) {
				t.Fatal("unknown journal removed or changed", e)
			}
			if e = f.reopen().CompareSwap(ctx, f.old, f.next); !errors.Is(e, ErrGenerationUnsettled) {
				t.Fatal("unknown replay")
			}
		})
	}
}
func TestGenerationDiskRejectsSymlinkHardlinkACLAndMissingGenesis(t *testing.T) {
	cases := map[string]func(*testing.T, diskGenerationFixture){
		"symlink pointer": func(t *testing.T, f diskGenerationFixture) {
			p := filepath.Join(f.root, releaseCurrentName)
			if e := os.Rename(p, p+"-old"); e != nil {
				t.Fatal(e)
			}
			if e := os.Symlink(p+"-old", p); e != nil {
				t.Fatal(e)
			}
		},
		"hardlink pointer": func(t *testing.T, f diskGenerationFixture) {
			p := filepath.Join(f.root, releaseCurrentName)
			if e := os.Link(p, p+"-link"); e != nil {
				t.Fatal(e)
			}
		},
		"pointer ACL": func(t *testing.T, f diskGenerationFixture) {
			if runtime.GOOS != "darwin" {
				t.Skip("Darwin ACL fixture")
			}
			p := filepath.Join(f.root, releaseCurrentName)
			if e := exec.Command("/bin/chmod", "+a", "everyone allow read", p).Run(); e != nil {
				t.Fatal(e)
			}
			t.Cleanup(func() { _ = exec.Command("/bin/chmod", "-N", p).Run() })
		},
		"stage symlink": func(t *testing.T, f diskGenerationFixture) {
			name, _ := generationName(f.next)
			if e := os.Symlink(filepath.Join(f.root, releaseCurrentName), filepath.Join(f.root, name)); e != nil {
				t.Fatal(e)
			}
		},
		"missing genesis": func(t *testing.T, f diskGenerationFixture) {
			if e := os.Remove(filepath.Join(f.root, releaseCurrentName)); e != nil {
				t.Fatal(e)
			}
		},
		"noncanonical pointer": func(t *testing.T, f diskGenerationFixture) {
			b, _ := json.Marshal(f.old)
			if e := os.WriteFile(filepath.Join(f.root, releaseCurrentName), append(b, '\n'), 0o600); e != nil {
				t.Fatal(e)
			}
		},
		"wrong pointer mode": func(t *testing.T, f diskGenerationFixture) {
			if e := os.Chmod(filepath.Join(f.root, releaseCurrentName), 0o644); e != nil {
				t.Fatal(e)
			}
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newDiskGenerationFixture(t)
			mutate(t, f)
			ctx := context.Background()
			if name == "stage symlink" {
				if _, e := f.s.StageImmutable(ctx, f.nextGeneration); e == nil {
					t.Fatal("symlink stage accepted")
				}
				return
			}
			if _, _, e := f.s.ReadSettled(ctx); e == nil {
				t.Fatal("unsafe store accepted")
			}
			if _, e := f.s.StageImmutable(ctx, f.nextGeneration); e == nil {
				t.Fatal("unsafe store mutated")
			}
		})
	}
}
func TestGenerationDiskRejectsForgedPredecessor(t *testing.T) {
	f := newDiskGenerationFixture(t)
	g := copyValue(f.nextGeneration)
	g.PreviousDigest = strings.Repeat("e", 64)
	if _, e := f.s.StageImmutable(context.Background(), g); !errors.Is(e, ErrConflict) {
		t.Fatal("forged predecessor staged", e)
	}
	assertDiskPointer(t, f.s, f.old)
}
