//go:build unix

package moduleupdate

// Pure atomic release publication contract. No root filesystem/store adapter,
// service control, installer, signing key access or owner authority is created.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"sort"
	"time"
)

// ReleaseGeneration is the complete immutable owner-controlled snapshot.
// The only publication point is the generation pointer. A reader must never
// combine catalog, manifest, signer policy, staging layout or ledger from
// different snapshots. PreviousDigest chains the generation commits.
type ReleaseGeneration struct {
	Revision       uint64
	PreviousDigest string
	Manifest       Manifest
	Catalog        ProtectedCatalogPolicy
	Ledgers        map[string]ReleaseIntakeState
	IntakePolicies map[string]ReleaseIntakePolicy
	StageLocations map[string]ReleaseStageLocation // fixed root policy, serviceID
}
type GenerationPointer struct {
	Revision uint64
	Digest   string
}
type ReleaseStageLocation struct {
	Directory     string
	OwnerUID, GID int
}
type ReleasePublicationRequest struct {
	ModuleID  string
	Raw       []byte
	Signature string
}
type ReleasePublicationResult struct {
	Pointer           GenerationPointer
	ReleaseID, Digest string
	Replay            bool
}

var ErrGenerationUnsettled = errors.New("release generation publication unsettled")

// ReleasePublicationLock must share the exact cross-process root lock used
// by the module planner/monitor. VerifyIdle checks no active operation,
// maintenance hold, unresolved mutation, or nonterminal publication intent.
// Lock/idle state must not come from caller metadata or an advisory cache.
type ReleasePublicationLock interface {
	TryLock(context.Context) (func(), error)
	VerifyIdle(context.Context, GenerationPointer) error
}

// ReleaseGenerationStore owns a protected, single CAS pointer. StageImmutable
// produces/fsyncs an unreachable immutable candidate (all objects together).
// CAS is the ONLY publication point, with no write to individual active
// components. ReadSettled either returns a verified authoritative COMMITTED
// generation and its exact pointer or ErrGenerationUnsettled, including
// crash/ambiguous CAS when a late commit cannot yet be excluded.
// Implementations must not infer settlement from absence of a file alone,
// silently fall back to an older pointer, or return staged partial objects.
// CAS may return uncertain error; caller never issues a second blind CAS.
type ReleaseGenerationStore interface {
	ReadSettled(context.Context) (GenerationPointer, ReleaseGeneration, error)
	StageImmutable(context.Context, ReleaseGeneration) (GenerationPointer, error)
	CompareSwap(context.Context, GenerationPointer, GenerationPointer) error
}

// Artifact publication is separately content-addressed and root protected.
// OpenStaged must open or stage the exact accepted artifact by signed digest
// into the fixed expected spec, never overwrite immutable existing bytes,
// and return an immutable fsynced descriptor. No caller paths/commands.
// Staged artifacts are unreachable from the active catalog until CAS.
type ReleaseArtifactStore interface {
	OpenStaged(context.Context, string, string, ArtifactRecord, ProtectedFileSpec) (PublishedArtifact, error)
}
type PublishedArtifact struct {
	File    io.ReaderAt
	Release func()
	// Exact root-controlled descriptor identity must be independently bound
	// to this declared spec by the concrete privileged store.
	Spec ProtectedFileSpec
}
type ReleasePublisher struct {
	Lock      ReleasePublicationLock
	Store     ReleaseGenerationStore
	Artifacts ReleaseArtifactStore
	Verifier  ArtifactVerifier // production must be actual GoBuildStampVerifier
}

func generationPointer(g ReleaseGeneration) (GenerationPointer, error) {
	digest, err := manifestSHA(g)
	if err != nil {
		return GenerationPointer{}, err
	}
	return GenerationPointer{Revision: g.Revision, Digest: digest}, nil
}
func rootGenerationValid(g ReleaseGeneration) bool {
	if g.Manifest.validate() != nil || validateProtectedPolicy(g.Catalog, g.Manifest) != nil || !digestPattern.MatchString(g.PreviousDigest) || g.Revision == 0 && g.PreviousDigest != emptyReleaseDigest || g.Revision > 0 && g.PreviousDigest == emptyReleaseDigest {
		return false
	}
	if len(g.Ledgers) != len(g.IntakePolicies) {
		return false
	}
	expectedStages := map[string]bool{}
	usedDirectories := map[string]string{}
	for mid, policy := range g.IntakePolicies {
		state, ok := g.Ledgers[mid]
		if !ok || policy.ModuleID != mid || !releaseIntakePolicyValid(policy, g.Manifest) || !releaseStateValid(state) {
			return false
		}
		for sid := range policy.Services {
			loc, ok := g.StageLocations[sid]
			if !ok || !canonicalAbsolute(loc.Directory) || loc.OwnerUID != 0 || loc.GID < 0 {
				return false
			}
			if other, exists := usedDirectories[loc.Directory]; exists && other != sid {
				return false
			}
			usedDirectories[loc.Directory] = sid
			expectedStages[sid] = true
			service := g.Catalog.Services[sid]
			if len(service.Updates) == 0 || loc.Directory == service.Installed.Directory || loc.Directory == service.BackupDirectory {
				return false
			}
		}
		module := g.Manifest.Modules[mid]
		for rid, digest := range state.Known {
			release, ok := module.Releases[rid]
			if !ok || !digestPattern.MatchString(digest) {
				return false
			}
			for sid, art := range release.Artifacts {
				entry, ok := g.Catalog.Services[sid].Updates[rid]
				if !ok || entry.Adopted.SHA256 != art.Identity.Digest {
					return false
				}
			}
		}
	}
	if len(expectedStages) != len(g.StageLocations) {
		return false
	}
	for sid := range g.StageLocations {
		if !expectedStages[sid] {
			return false
		}
	}
	return true
}
func checkCurrent(pointer GenerationPointer, g ReleaseGeneration) error {
	if !rootGenerationValid(g) {
		return ErrGenerationUnsettled
	}
	want, err := generationPointer(g)
	if err != nil || want != pointer {
		return ErrGenerationUnsettled
	}
	return nil
}
func cloneGeneration(g ReleaseGeneration) (ReleaseGeneration, error) {
	b, err := json.Marshal(g)
	if err != nil {
		return ReleaseGeneration{}, err
	}
	var result ReleaseGeneration
	if err = json.Unmarshal(b, &result); err != nil {
		return ReleaseGeneration{}, err
	}
	return result, nil
}
func candidateSpec(loc ReleaseStageLocation, a ArtifactRecord) ProtectedFileSpec {
	// Digest format is already verified by signed admission. No path or
	// executable selector originates in the signed document.
	return ProtectedFileSpec{Directory: loc.Directory, Name: "artifact-" + a.SHA256, OwnerUID: loc.OwnerUID, GID: loc.GID}
}

func (p ReleasePublisher) Publish(ctx context.Context, r ReleasePublicationRequest) (ReleasePublicationResult, error) {
	if p.Lock == nil || p.Store == nil || p.Artifacts == nil || p.Verifier == nil || !idPattern.MatchString(r.ModuleID) {
		return ReleasePublicationResult{}, ErrDenied
	}
	unlock, err := p.Lock.TryLock(ctx)
	if err != nil {
		return ReleasePublicationResult{}, err
	}
	if unlock == nil {
		return ReleasePublicationResult{}, ErrDenied
	}
	defer unlock()
	current, g, err := p.Store.ReadSettled(ctx)
	if err != nil {
		return ReleasePublicationResult{}, errors.Join(ErrGenerationUnsettled, err)
	}
	if err = checkCurrent(current, g); err != nil {
		return ReleasePublicationResult{}, err
	}
	// Detach mutable maps returned by a port before performing any work.
	g, err = cloneGeneration(g)
	if err != nil {
		return ReleasePublicationResult{}, err
	}
	policy, ok := g.IntakePolicies[r.ModuleID]
	if !ok {
		return ReleasePublicationResult{}, ErrDenied
	}
	if err = p.Lock.VerifyIdle(ctx, current); err != nil {
		return ReleasePublicationResult{}, err
	}
	admitted, err := VerifySignedReleaseIntake(policy, g.Manifest, g.Ledgers[r.ModuleID], r.Raw, r.Signature)
	if err != nil {
		return ReleasePublicationResult{}, err
	}
	result := ReleasePublicationResult{Pointer: current, ReleaseID: admitted.Record.ReleaseID, Digest: admitted.Digest, Replay: admitted.Replay}
	if admitted.Replay {
		return result, nil
	}
	if current.Revision == ^uint64(0) {
		return ReleasePublicationResult{}, ErrConflict
	}
	next, err := cloneGeneration(g)
	if err != nil {
		return ReleasePublicationResult{}, err
	}
	module := next.Manifest.Modules[r.ModuleID]
	moduleRelease := Release{ID: admitted.Record.ReleaseID, Artifacts: map[string]Artifact{}}
	ids := make([]string, 0, len(admitted.Record.Artifacts))
	for sid := range admitted.Record.Artifacts {
		ids = append(ids, sid)
	}
	sort.Strings(ids)
	for _, sid := range ids {
		if err = ctx.Err(); err != nil {
			return ReleasePublicationResult{}, err
		}
		a := admitted.Record.Artifacts[sid]
		spec := candidateSpec(g.StageLocations[sid], a)
		if !validSpec(spec) || filepath.Join(spec.Directory, spec.Name) == filepath.Join(g.Catalog.Services[sid].Installed.Directory, g.Catalog.Services[sid].Installed.Name) {
			return ReleasePublicationResult{}, ErrDenied
		}
		if err = p.verifyArtifact(ctx, r.ModuleID, sid, a, spec); err != nil {
			return ReleasePublicationResult{}, err
		}
		identity := Identity{Version: a.SourceRevision, Digest: a.SHA256, ExecutableID: a.ExecutableID}
		moduleRelease.Artifacts[sid] = Artifact{ServiceID: sid, Identity: identity}
		entry := next.Catalog.Services[sid]
		if old, ok := entry.Allowed[identity.Digest]; ok && old != identity {
			return ReleasePublicationResult{}, ErrDenied
		}
		entry.Allowed[identity.Digest] = identity
		if _, exists := entry.Updates[moduleRelease.ID]; exists {
			return ReleasePublicationResult{}, ErrDenied
		}
		entry.Updates[moduleRelease.ID] = ProtectedRelease{Candidate: spec, Adopted: a}
		next.Catalog.Services[sid] = entry
	}
	module.Releases[moduleRelease.ID] = moduleRelease
	next.Manifest.Modules[r.ModuleID] = module
	state := next.Ledgers[r.ModuleID]
	if state.Known == nil {
		state.Known = map[string]string{}
	}
	state.Sequence = admitted.Record.Sequence
	state.LastDigest = admitted.Digest
	state.Known[moduleRelease.ID] = admitted.Digest
	next.Ledgers[r.ModuleID] = state
	next.Catalog.ManifestSHA256, err = manifestSHA(next.Manifest)
	if err != nil {
		return ReleasePublicationResult{}, err
	}
	next.Revision = current.Revision + 1
	next.PreviousDigest = current.Digest
	if !rootGenerationValid(next) || !publicationOnlyChanges(g, next, admitted.Record) {
		return ReleasePublicationResult{}, ErrDenied
	}
	candidate, err := generationPointer(next)
	if err != nil {
		return ReleasePublicationResult{}, err
	}
	if err = p.Lock.VerifyIdle(ctx, current); err != nil {
		return ReleasePublicationResult{}, err
	}
	stage, err := p.Store.StageImmutable(ctx, next)
	if err != nil {
		return ReleasePublicationResult{}, err
	}
	if stage != candidate {
		return ReleasePublicationResult{}, ErrGenerationUnsettled
	}
	if err = ctx.Err(); err != nil {
		return ReleasePublicationResult{}, err
	}
	if err = p.Lock.VerifyIdle(ctx, current); err != nil {
		return ReleasePublicationResult{}, err
	}
	// Exactly one CAS. Even a reported success must read back a committed
	// complete snapshot. On ambiguous return we may prove it already committed,
	// but never retry the pointer write in this call.
	casErr := p.Store.CompareSwap(ctx, current, candidate)
	settleCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	actual, readback, readErr := p.Store.ReadSettled(settleCtx)
	if readErr != nil || checkCurrent(actual, readback) != nil {
		return ReleasePublicationResult{}, errors.Join(ErrGenerationUnsettled, casErr, readErr)
	}
	if actual == candidate {
		result.Pointer = actual
		return result, nil
	}
	if actual == current && casErr != nil {
		// Stable old pointer proves no publication. Re-admission in a later
		// authenticated call is possible; this call never retries the mutation.
		return ReleasePublicationResult{}, errors.Join(ErrConflict, casErr)
	}
	return ReleasePublicationResult{}, errors.Join(ErrGenerationUnsettled, casErr)
}

func (p ReleasePublisher) verifyArtifact(ctx context.Context, module, sid string, a ArtifactRecord, expected ProtectedFileSpec) error {
	file, err := p.Artifacts.OpenStaged(ctx, module, sid, a, expected)
	if file.Release != nil {
		defer file.Release()
	}
	if err != nil || file.File == nil || file.Release == nil || !reflect.DeepEqual(file.Spec, expected) {
		return ErrDenied
	}
	verifyBytes := func() error {
		h := sha256.New()
		n, err := io.Copy(h, checkedReader{ctx: ctx, r: io.NewSectionReader(file.File, 0, a.Size+1)})
		if err != nil || n != a.Size || hex.EncodeToString(h.Sum(nil)) != a.SHA256 {
			return ErrDeploymentUnproven
		}
		return nil
	}
	if err = verifyBytes(); err != nil {
		return err
	}
	if err = p.Verifier.Verify(file.File, a); err != nil {
		return err
	}
	return verifyBytes()
}

// Explicit semantic diff guard: remove just the newly admitted release,
// its new allowed identity if it did not previously exist, and intake
// receipt. The remaining complete generation must exactly equal the prior
// snapshot, including unrelated module and static config/policy fields.
func publicationOnlyChanges(old, next ReleaseGeneration, r SignedModuleRelease) bool {
	x, err := cloneGeneration(next)
	if err != nil {
		return false
	}
	mid := r.ModuleID
	module := x.Manifest.Modules[mid]
	delete(module.Releases, r.ReleaseID)
	x.Manifest.Modules[mid] = module
	for sid, a := range r.Artifacts {
		entry := x.Catalog.Services[sid]
		delete(entry.Updates, r.ReleaseID)
		if _, exists := old.Catalog.Services[sid].Allowed[a.SHA256]; !exists {
			delete(entry.Allowed, a.SHA256)
		}
		x.Catalog.Services[sid] = entry
	}
	x.Ledgers[mid] = old.Ledgers[mid]
	x.Revision = old.Revision
	x.PreviousDigest = old.PreviousDigest
	x.Catalog.ManifestSHA256 = old.Catalog.ManifestSHA256
	return reflect.DeepEqual(x, old)
}

// VerifyGenerationSnapshot is used by future protected readers to reject
// torn, corrupt or mixed-generation component combinations.
func VerifyGenerationSnapshot(pointer GenerationPointer, g ReleaseGeneration) error {
	if err := checkCurrent(pointer, g); err != nil {
		return fmt.Errorf("%w: generation digest or contract", ErrGenerationUnsettled)
	}
	return nil
}
