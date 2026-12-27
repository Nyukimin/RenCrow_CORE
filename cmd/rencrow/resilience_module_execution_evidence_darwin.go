//go:build darwin && cgo

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
)

// InstalledArtifactObservation is returned by the fixed, protected catalog.
// It carries an already opened, verified descriptor, the exact canonical
// installed path, approved current/next identities, and expected execution
// UID (which may differ from root-owned artifact UID). It is not decoded
// from a module-update request.
type resilienceInstalledArtifactObservation struct {
	File                     *os.File
	Path                     string
	OwnerUID, RunUID         int
	MaximumBytes             int64
	Allowed                  map[string]moduleupdate.Identity
	Adopted                  map[string]moduleupdate.ArtifactRecord
	RequireAdoptedBuild      bool
	RequireRuntimeContinuity bool
	Close                    func()
	Revalidate               func(context.Context) error
}
type resilienceInstalledObservationCatalog interface {
	ObserveInstalledArtifact(context.Context, moduleupdate.LaunchBinding) (resilienceInstalledArtifactObservation, error)
}
type resilienceExternalRuntimeEvidence interface {
	// The canonical runtime owner must independently prove current model or
	// external runtime instance, not just TCP/HTTP liveness. Stable immutable
	// identity plus loaded/awake state is required for protected dependencies.
	ReadRuntimeContinuity(context.Context, moduleupdate.LaunchBinding) (string, error)
}
type resilienceDarwinModuleExecutionEvidence struct {
	catalog resilienceInstalledObservationCatalog
	runtime resilienceExternalRuntimeEvidence
	cache   *resilienceImageDigestCache
}

type resilienceDigestKey struct {
	dev          int32
	ino          uint64
	size         int64
	mode         uint16
	uid, gid     uint32
	mtime, ctime syscall.Timespec
}
type resilienceImageDigestCache struct {
	mu      sync.Mutex
	entries map[resilienceDigestKey]string
}

func (c *resilienceImageDigestCache) key(s *syscall.Stat_t) resilienceDigestKey {
	return resilienceDigestKey{dev: s.Dev, ino: s.Ino, size: s.Size, mode: s.Mode, uid: s.Uid, gid: s.Gid, mtime: s.Mtimespec, ctime: s.Ctimespec}
}
func (c *resilienceImageDigestCache) get(s *syscall.Stat_t) (string, bool) {
	if c == nil || s.Uid != 0 {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[c.key(s)]
	return v, ok
}
func (c *resilienceImageDigestCache) put(s *syscall.Stat_t, d string) {
	if c == nil || s.Uid != 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil || len(c.entries) >= 256 {
		c.entries = map[resilienceDigestKey]string{}
	}
	c.entries[c.key(s)] = d
}

type moduleDigestReader struct {
	ctx context.Context
	r   io.Reader
}

func (m moduleDigestReader) Read(p []byte) (int, error) {
	if e := m.ctx.Err(); e != nil {
		return 0, e
	}
	return m.r.Read(p)
}
func (e resilienceDarwinModuleExecutionEvidence) ObserveExecution(ctx context.Context, b moduleupdate.LaunchBinding, snap resilienceStackSnapshot) (moduleupdate.Witness, error) {
	zero := moduleupdate.Witness{}
	if ctx.Err() != nil || e.catalog == nil {
		return zero, moduleupdate.ErrDenied
	}
	obs, err := e.catalog.ObserveInstalledArtifact(ctx, b)
	if obs.Close != nil {
		defer obs.Close()
	}
	if err != nil || obs.File == nil || obs.Close == nil || obs.OwnerUID < 0 || obs.RunUID < 0 || obs.MaximumBytes <= 0 || !filepath.IsAbs(obs.Path) || filepath.Clean(obs.Path) != obs.Path {
		return zero, moduleupdate.ErrDeploymentUnproven
	}
	if obs.Revalidate != nil && obs.Revalidate(ctx) != nil {
		return zero, moduleupdate.ErrDeploymentUnproven
	}
	stat, err := obs.File.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0o022 != 0 || stat.Size() <= 0 || stat.Size() > obs.MaximumBytes {
		return zero, moduleupdate.ErrDeploymentUnproven
	}
	before, ok := stat.Sys().(*syscall.Stat_t)
	if !ok || int(before.Uid) != obs.OwnerUID || before.Nlink != 1 {
		return zero, moduleupdate.ErrDeploymentUnproven
	}
	// Path and descriptor must identify the same immutable adopted file.
	current, err := os.Lstat(obs.Path)
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(stat, current) {
		return zero, moduleupdate.ErrDeploymentUnproven
	}
	digest, cached := e.cache.get(before)
	if !cached {
		h := sha256.New()
		n, err := io.Copy(h, moduleDigestReader{ctx, io.NewSectionReader(obs.File, 0, stat.Size())})
		if err != nil || n != stat.Size() {
			return zero, moduleupdate.ErrDeploymentUnproven
		}
		digest = hex.EncodeToString(h.Sum(nil))
	}
	identity, ok := obs.Allowed[digest]
	if !ok || identity.Digest != digest || identity.Version == "" || identity.ExecutableID == "" {
		return zero, moduleupdate.ErrDeploymentUnproven
	}
	record, present := obs.Adopted[digest]
	if obs.RequireAdoptedBuild && !present {
		return zero, moduleupdate.ErrDeploymentUnproven
	}
	if present {
		if record.SHA256 != digest || record.Size != stat.Size() || record.SourceRevision != identity.Version || record.ExecutableID != identity.ExecutableID || record.SourceModified || (moduleupdate.GoBuildStampVerifier{}).Verify(obs.File, record) != nil {
			return zero, moduleupdate.ErrDeploymentUnproven
		}
	}
	result := moduleupdate.Witness{Identity: identity, Known: true, Running: snap.Running, PID: snap.PID}
	if snap.Running {
		if !snap.Loaded || snap.Disabled || snap.PID <= 0 {
			return zero, moduleupdate.ErrDeploymentUnproven
		}
		loaded, err := readDarwinModuleLoadedImage(ctx, snap.PID, obs.Path, uint64(before.Ino), uint32(before.Dev))
		if err != nil || int(loaded.UID) != obs.RunUID {
			return zero, moduleupdate.ErrDeploymentUnproven
		}
		result.Epoch = loaded.Epoch
	} else if snap.PID != 0 {
		return zero, moduleupdate.ErrDeploymentUnproven
	}
	if obs.RequireRuntimeContinuity {
		if e.runtime == nil {
			return zero, moduleupdate.ErrDeploymentUnproven
		}
		id, err := e.runtime.ReadRuntimeContinuity(ctx, b)
		if err != nil || id == "" || len(id) > 512 {
			return zero, moduleupdate.ErrDeploymentUnproven
		}
		// This augments *process* epoch continuity, not adopted artifact
		// digest; physical model change under the same PID is detectable.
		if result.Running {
			hash := sha256.Sum256([]byte(result.Epoch + "\x00" + id))
			result.Epoch = fmt.Sprintf("runtime-%x", hash)
		}
	}
	post, err := obs.File.Stat()
	if err != nil {
		return zero, err
	}
	after, ok := post.Sys().(*syscall.Stat_t)
	current, err = os.Lstat(obs.Path)
	if err != nil || !ok || !os.SameFile(post, current) || before.Dev != after.Dev || before.Ino != after.Ino || before.Size != after.Size || before.Mode != after.Mode || before.Uid != after.Uid || before.Gid != after.Gid || before.Mtimespec != after.Mtimespec || before.Ctimespec != after.Ctimespec {
		return zero, moduleupdate.ErrDeploymentUnproven
	}
	if ctx.Err() != nil {
		return zero, ctx.Err()
	}
	if obs.Revalidate != nil && obs.Revalidate(ctx) != nil {
		return zero, moduleupdate.ErrDeploymentUnproven
	}
	if !cached {
		e.cache.put(after, digest)
	}
	return result, nil
}

var _ resilienceModuleExecutionEvidence = resilienceDarwinModuleExecutionEvidence{}
