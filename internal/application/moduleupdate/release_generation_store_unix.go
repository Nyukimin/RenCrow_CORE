//go:build unix

package moduleupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"

	"golang.org/x/sys/unix"
)

const rootReleaseGenerationPath = "/Library/Application Support/RenCrow/release-generations"
const releaseCurrentName = "current.json"
const releasePendingName = "pending.json"
const generationMaxBytes = 32 << 20

// GenerationStoreLease is supplied by the trusted root broker, never a
// request. It must prove the same exclusive root monitor/planner lock,
// bound to one active operation. A held process-level lock alone is not a
// per-operation lease if multiple store instances can use it concurrently.
// Production wiring must enforce one instance/operation; this adapter does
// not create a lock or grant any authority.
type GenerationStoreLease interface {
	VerifyExclusiveGenerationLease(context.Context) error
}
type generationPending struct{ Old, New GenerationPointer }

// UnixReleaseGenerationStore implements only file publication. No directory,
// genesis pointer, privileged service or root registration is created here.
type UnixReleaseGenerationStore struct {
	lease      GenerationStoreLease
	path       string
	owner      int
	anchor     *os.File
	anchorPath string
	mu         sync.Mutex
	// Package-private test hook simulates interruption without root operations.
	interrupt func(string) error
}

var _ ReleaseGenerationStore = (*UnixReleaseGenerationStore)(nil)

// OpenRootReleaseGenerationStore uses one fixed root-controlled path and a
// verified lease. It intentionally cannot accept a path or bootstrap missing
// state. Provisioning its root-owned private directory and genesis is an
// independent owner-approved installation task.
func OpenRootReleaseGenerationStore(lease GenerationStoreLease) (*UnixReleaseGenerationStore, error) {
	if os.Geteuid() != 0 || lease == nil {
		return nil, ErrDenied
	}
	s := &UnixReleaseGenerationStore{lease: lease, path: rootReleaseGenerationPath}
	// Validate protected ancestry without creating any path. All actual store
	// operations separately verify the live exclusive lease.
	if err := s.verifyLease(context.Background()); err != nil {
		return nil, err
	}
	dir, _, err := s.openDir()
	if err != nil {
		return nil, err
	}
	dir.Close()
	return s, nil
}
func (s *UnixReleaseGenerationStore) verifyLease(ctx context.Context) error {
	if s == nil || s.lease == nil || os.Geteuid() != s.owner || ctx.Err() != nil {
		return ErrDenied
	}
	if err := s.lease.VerifyExclusiveGenerationLease(ctx); err != nil {
		return ErrDenied
	}
	return nil
}
func (s *UnixReleaseGenerationStore) openDir() (*os.File, int, error) {
	if s.anchor == nil && (s.owner != 0 || s.path != rootReleaseGenerationPath) {
		return nil, 0, ErrDenied
	}
	c := &ProtectedCatalog{owner: s.owner, anchor: s.anchor, anchorPath: s.anchorPath}
	dir, err := c.openDir(s.path, true)
	if err != nil {
		return nil, 0, err
	}
	var st unix.Stat_t
	if err = unix.Fstat(int(dir.Fd()), &st); err != nil {
		dir.Close()
		return nil, 0, err
	}
	return dir, int(st.Gid), nil
}
func generationName(pointer GenerationPointer) (string, error) {
	if !digestPattern.MatchString(pointer.Digest) {
		return "", ErrGenerationUnsettled
	}
	return "generation-" + pointer.Digest + ".json", nil
}
func (s *UnixReleaseGenerationStore) readCanonical(dir *os.File, gid int, name string, mode os.FileMode, out any) error {
	if !validEntry(name) {
		return ErrDenied
	}
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	ref := ProtectedFileSpec{OwnerUID: s.owner, GID: gid, Name: name}
	c := &ProtectedCatalog{owner: s.owner}
	first, err := c.inspectObservation(f, ref, false)
	if err != nil || first.meta.mode != mode || first.meta.size > generationMaxBytes {
		return ErrGenerationUnsettled
	}
	b, err := io.ReadAll(io.LimitReader(f, generationMaxBytes+1))
	end, statErr := c.inspectObservation(f, ref, false)
	if err != nil || statErr != nil || first != end || int64(len(b)) != first.meta.size {
		return ErrGenerationUnsettled
	}
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.DisallowUnknownFields()
	if decoder.Decode(out) != nil || decoder.Decode(new(any)) != io.EOF {
		return ErrGenerationUnsettled
	}
	canonical, err := json.Marshal(out)
	if err != nil || !bytes.Equal(b, canonical) {
		return ErrGenerationUnsettled
	}
	return nil
}
func (s *UnixReleaseGenerationStore) readGeneration(dir *os.File, gid int, p GenerationPointer) (ReleaseGeneration, error) {
	name, err := generationName(p)
	if err != nil {
		return ReleaseGeneration{}, err
	}
	var g ReleaseGeneration
	if err = s.readCanonical(dir, gid, name, 0o400, &g); err != nil {
		return ReleaseGeneration{}, errors.Join(ErrGenerationUnsettled, err)
	}
	if err = VerifyGenerationSnapshot(p, g); err != nil {
		return ReleaseGeneration{}, err
	}
	return g, nil
}
func (s *UnixReleaseGenerationStore) readPointer(dir *os.File, gid int) (GenerationPointer, error) {
	var p GenerationPointer
	if err := s.readCanonical(dir, gid, releaseCurrentName, 0o600, &p); err != nil {
		return p, errors.Join(ErrGenerationUnsettled, err)
	}
	if _, err := generationName(p); err != nil {
		return p, err
	}
	return p, nil
}
func (s *UnixReleaseGenerationStore) readPending(dir *os.File, gid int) (generationPending, bool, error) {
	var pending generationPending
	err := s.readCanonical(dir, gid, releasePendingName, 0o600, &pending)
	if errors.Is(err, unix.ENOENT) {
		return pending, false, nil
	}
	if err != nil {
		return pending, false, errors.Join(ErrGenerationUnsettled, err)
	}
	if pending.Old.Revision == ^uint64(0) || pending.New.Revision != pending.Old.Revision+1 || pending.Old.Digest == pending.New.Digest {
		return pending, false, ErrGenerationUnsettled
	}
	if _, err = generationName(pending.Old); err != nil {
		return pending, false, err
	}
	if _, err = generationName(pending.New); err != nil {
		return pending, false, err
	}
	return pending, true, nil
}

// stageJSON writes a new inode, exact metadata, fsync and readback. It does
// not alter any existing final name. Caller owns stage cleanup.
func (s *UnixReleaseGenerationStore) stageJSON(ctx context.Context, dir *os.File, gid int, v any, mode os.FileMode) (string, error) {
	if err := s.verifyLease(ctx); err != nil {
		return "", err
	}
	raw, err := json.Marshal(v)
	if err != nil || len(raw) == 0 || len(raw) > generationMaxBytes {
		return "", ErrDenied
	}
	f, name, err := newStage(dir)
	if err != nil {
		return "", err
	}
	success := false
	defer func() {
		f.Close()
		if !success {
			_ = unix.Unlinkat(int(dir.Fd()), name, 0)
		}
	}()
	var st unix.Stat_t
	if err = unix.Fstat(int(f.Fd()), &st); err != nil {
		return "", err
	}
	if int(st.Uid) != s.owner || int(st.Gid) != gid {
		if err = f.Chown(s.owner, gid); err != nil {
			return "", err
		}
	}
	n, err := f.Write(raw)
	if err != nil || n != len(raw) {
		return "", ErrGenerationUnsettled
	}
	if err = f.Chmod(mode); err != nil {
		return "", err
	}
	if err = f.Sync(); err != nil {
		return "", err
	}
	// Decode back by protected nofollow descriptor; content equality exact.
	var check json.RawMessage
	if err = s.readCanonical(dir, gid, name, mode, &check); err != nil || !bytes.Equal(check, raw) {
		return "", ErrGenerationUnsettled
	}
	if err = s.verifyLease(ctx); err != nil {
		return "", err
	}
	success = true
	return name, nil
}

// publishNew links a staged inode without replacement. A crash between
// link/unlink can leave a multiply linked protected object; strict readers
// reject it rather than treating an unclear stage as published.
func (s *UnixReleaseGenerationStore) publishNew(ctx context.Context, dir *os.File, gid int, name string, v any, mode os.FileMode) error {
	stage, err := s.stageJSON(ctx, dir, gid, v, mode)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(int(dir.Fd()), stage, 0)
	if err = s.verifyLease(ctx); err != nil {
		return err
	}
	if err = unix.Linkat(int(dir.Fd()), stage, int(dir.Fd()), name, 0); err != nil {
		return err
	}
	if err = unix.Unlinkat(int(dir.Fd()), stage, 0); err != nil {
		return err
	}
	return dir.Sync()
}
func (s *UnixReleaseGenerationStore) cleanupPending(ctx context.Context, dir *os.File) error {
	if err := s.verifyLease(ctx); err != nil {
		return ErrGenerationUnsettled
	}
	// Ensure the already observed exact pointer and generation names are
	// durable BEFORE removing the ambiguity witness.
	if err := dir.Sync(); err != nil {
		return errors.Join(ErrGenerationUnsettled, err)
	}
	if err := s.verifyLease(ctx); err != nil {
		return ErrGenerationUnsettled
	}
	if err := unix.Unlinkat(int(dir.Fd()), releasePendingName, 0); err != nil {
		return errors.Join(ErrGenerationUnsettled, err)
	}
	if err := dir.Sync(); err != nil {
		return errors.Join(ErrGenerationUnsettled, err)
	}
	return nil
}
func (s *UnixReleaseGenerationStore) readSettledLocked(ctx context.Context, dir *os.File, gid int) (GenerationPointer, ReleaseGeneration, error) {
	pending, has, err := s.readPending(dir, gid)
	if err != nil {
		return GenerationPointer{}, ReleaseGeneration{}, err
	}
	pointer, err := s.readPointer(dir, gid)
	if err != nil {
		return GenerationPointer{}, ReleaseGeneration{}, err
	}
	current, err := s.readGeneration(dir, gid, pointer)
	if err != nil {
		return GenerationPointer{}, ReleaseGeneration{}, err
	}
	if !has {
		return pointer, current, nil
	}
	// Only the exact old/new pair is recoverable. No scanning, guessing,
	// pointer recreation, or fallback to any older generation.
	if pointer != pending.Old && pointer != pending.New {
		return GenerationPointer{}, ReleaseGeneration{}, ErrGenerationUnsettled
	}
	_, err = s.readGeneration(dir, gid, pending.Old)
	if err != nil {
		return GenerationPointer{}, ReleaseGeneration{}, err
	}
	next, err := s.readGeneration(dir, gid, pending.New)
	if err != nil || next.PreviousDigest != pending.Old.Digest {
		return GenerationPointer{}, ReleaseGeneration{}, ErrGenerationUnsettled
	}
	if err = s.cleanupPending(ctx, dir); err != nil {
		return GenerationPointer{}, ReleaseGeneration{}, err
	}
	return pointer, current, nil
}
func (s *UnixReleaseGenerationStore) ReadSettled(ctx context.Context) (GenerationPointer, ReleaseGeneration, error) {
	if err := s.verifyLease(ctx); err != nil {
		return GenerationPointer{}, ReleaseGeneration{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.verifyLease(ctx); err != nil {
		return GenerationPointer{}, ReleaseGeneration{}, err
	}
	dir, gid, err := s.openDir()
	if err != nil {
		return GenerationPointer{}, ReleaseGeneration{}, err
	}
	defer dir.Close()
	return s.readSettledLocked(ctx, dir, gid)
}
func (s *UnixReleaseGenerationStore) StageImmutable(ctx context.Context, g ReleaseGeneration) (GenerationPointer, error) {
	if err := s.verifyLease(ctx); err != nil {
		return GenerationPointer{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.verifyLease(ctx); err != nil {
		return GenerationPointer{}, err
	}
	pointer, err := generationPointer(g)
	if err != nil || VerifyGenerationSnapshot(pointer, g) != nil {
		return GenerationPointer{}, ErrDenied
	}
	name, err := generationName(pointer)
	if err != nil {
		return GenerationPointer{}, err
	}
	dir, gid, err := s.openDir()
	if err != nil {
		return GenerationPointer{}, err
	}
	defer dir.Close()
	// No fresh stages while an unresolved pending operation exists.
	_, pending, err := s.readPending(dir, gid)
	if err != nil || pending {
		return GenerationPointer{}, ErrGenerationUnsettled
	}
	current, err := s.readPointer(dir, gid)
	if err != nil {
		return GenerationPointer{}, err
	}
	if _, err = s.readGeneration(dir, gid, current); err != nil {
		return GenerationPointer{}, err
	}
	if pointer == current {
		return pointer, nil
	}
	if current.Revision == ^uint64(0) || pointer.Revision != current.Revision+1 || g.PreviousDigest != current.Digest {
		return GenerationPointer{}, ErrConflict
	}

	// Exact duplicate stages avoid rewriting even temporary artifact bytes.
	if _, e := s.readGeneration(dir, gid, pointer); e == nil {
		if e = dir.Sync(); e != nil {
			return GenerationPointer{}, e
		}
		return pointer, nil
	} else if !errors.Is(e, unix.ENOENT) {
		return GenerationPointer{}, e
	}
	err = s.publishNew(ctx, dir, gid, name, g, 0o400)
	if err != nil && !errors.Is(err, unix.EEXIST) {
		return GenerationPointer{}, err
	}
	if _, err = s.readGeneration(dir, gid, pointer); err != nil {
		return GenerationPointer{}, err
	}
	// On duplicate the already-existing immutable exact bytes are a no-op.
	if err = dir.Sync(); err != nil {
		return GenerationPointer{}, err
	}
	return pointer, nil
}
func (s *UnixReleaseGenerationStore) CompareSwap(ctx context.Context, old, next GenerationPointer) error {
	if err := s.verifyLease(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.verifyLease(ctx); err != nil {
		return err
	}
	if old.Revision == ^uint64(0) || next.Revision != old.Revision+1 || old.Digest == next.Digest {
		return ErrConflict
	}
	dir, gid, err := s.openDir()
	if err != nil {
		return err
	}
	defer dir.Close()
	_, has, err := s.readPending(dir, gid)
	if err != nil || has {
		return ErrGenerationUnsettled
	}
	observed, err := s.readPointer(dir, gid)
	if err != nil {
		return err
	}
	if observed != old {
		return ErrConflict
	}
	if _, err = s.readGeneration(dir, gid, old); err != nil {
		return err
	}
	candidate, err := s.readGeneration(dir, gid, next)
	if err != nil || candidate.PreviousDigest != old.Digest {
		return ErrGenerationUnsettled
	}
	pending := generationPending{Old: old, New: next}
	if err = s.publishNew(ctx, dir, gid, releasePendingName, pending, 0o600); err != nil {
		return errors.Join(ErrGenerationUnsettled, err)
	}
	// The pending witness has a durable name before any pointer mutation.
	stage, err := s.stageJSON(ctx, dir, gid, next, 0o600)
	if err != nil {
		return errors.Join(ErrGenerationUnsettled, err)
	}
	defer unix.Unlinkat(int(dir.Fd()), stage, 0)
	if s.interrupt != nil {
		if err = s.interrupt("before-rename"); err != nil {
			return errors.Join(ErrGenerationUnsettled, err)
		}
	}
	if err = s.verifyLease(ctx); err != nil {
		return ErrGenerationUnsettled
	}
	observed, err = s.readPointer(dir, gid)
	if err != nil || observed != old {
		return ErrGenerationUnsettled
	}
	check, has, err := s.readPending(dir, gid)
	if err != nil || !has || check != pending {
		return ErrGenerationUnsettled
	}
	if err = unix.Renameat(int(dir.Fd()), stage, int(dir.Fd()), releaseCurrentName); err != nil {
		return errors.Join(ErrGenerationUnsettled, err)
	}
	if s.interrupt != nil {
		if err = s.interrupt("after-rename"); err != nil {
			return errors.Join(ErrGenerationUnsettled, err)
		}
	}
	if err = dir.Sync(); err != nil {
		return errors.Join(ErrGenerationUnsettled, err)
	}
	observed, err = s.readPointer(dir, gid)
	if err != nil || observed != next {
		return ErrGenerationUnsettled
	}
	if _, err = s.readGeneration(dir, gid, next); err != nil {
		return err
	}
	return s.cleanupPending(ctx, dir)
}
