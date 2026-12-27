//go:build unix

package moduleupdate

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
)

type generationFixtureStore struct {
	mu                                                                           sync.Mutex
	pointer                                                                      GenerationPointer
	active                                                                       ReleaseGeneration
	staged                                                                       map[GenerationPointer]ReleaseGeneration
	stageCalls, casCalls                                                         int
	failStage, corruptStage, failBeforeCAS, failAfterCAS, unsettled, loseReceipt bool
}

func (s *generationFixtureStore) ReadSettled(context.Context) (GenerationPointer, ReleaseGeneration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unsettled {
		return GenerationPointer{}, ReleaseGeneration{}, ErrGenerationUnsettled
	}
	return s.pointer, copyValue(s.active), nil
}
func (s *generationFixtureStore) StageImmutable(_ context.Context, g ReleaseGeneration) (GenerationPointer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stageCalls++
	pointer, err := generationPointer(g)
	if err != nil {
		return GenerationPointer{}, err
	}
	s.staged[pointer] = copyValue(g)
	if s.failStage {
		return GenerationPointer{}, errors.New("crash after stage, before pointer")
	}
	if s.corruptStage {
		pointer.Digest = strings.Repeat("f", 64)
	}
	return pointer, nil
}
func (s *generationFixtureStore) CompareSwap(_ context.Context, old, next GenerationPointer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.casCalls++
	if s.pointer != old {
		return ErrConflict
	}
	if s.failBeforeCAS {
		return errors.New("pointer write failed before commit")
	}
	candidate, ok := s.staged[next]
	if !ok {
		return ErrConflict
	}
	s.pointer, s.active = next, copyValue(candidate)
	if s.loseReceipt {
		s.unsettled = true
		return errors.New("unknown commit")
	}
	if s.failAfterCAS {
		return errors.New("committed but RPC response lost")
	}
	return nil
}

type publicationLockFixture struct {
	lease  chan struct{}
	held   bool
	idle   bool
	calls  int
	failAt int
}

func (l *publicationLockFixture) TryLock(context.Context) (func(), error) {
	select {
	case l.lease <- struct{}{}:
		l.held = true
		return func() { l.held = false; <-l.lease }, nil
	default:
		return nil, ErrBusy
	}
}
func (l *publicationLockFixture) VerifyIdle(context.Context, GenerationPointer) error {
	l.calls++
	if !l.held || !l.idle || l.failAt == l.calls {
		return ErrBusy
	}
	return nil
}

type publicationArtifactFixture struct {
	data           []byte
	calls          int
	wrongPath      bool
	lock           *publicationLockFixture
	enter, proceed chan struct{}
}

func (a *publicationArtifactFixture) OpenStaged(ctx context.Context, module, sid string, record ArtifactRecord, spec ProtectedFileSpec) (PublishedArtifact, error) {
	if !a.lock.held || module != "core" || sid != "core-job" || ctx.Err() != nil {
		return PublishedArtifact{}, ErrDenied
	}
	a.calls++
	if a.enter != nil {
		close(a.enter)
		<-a.proceed
		a.enter = nil
	}
	if a.wrongPath {
		spec.Directory = "/not-approved"
	}
	return PublishedArtifact{File: bytes.NewReader(a.data), Release: func() {}, Spec: spec}, nil
}

type publicationVerifierFixture struct {
	deny  bool
	calls int
}

func (v *publicationVerifierFixture) Verify(_ io.ReaderAt, _ ArtifactRecord) error {
	v.calls++
	if v.deny {
		return ErrDeploymentUnproven
	}
	return nil
}

type publicationFixture struct {
	publisher ReleasePublisher
	store     *generationFixtureStore
	lock      *publicationLockFixture
	artifacts *publicationArtifactFixture
	verifier  *publicationVerifierFixture
	signer    *ecdsa.PrivateKey
	release   SignedModuleRelease
	request   ReleasePublicationRequest
}

func newPublicationFixture(t *testing.T) publicationFixture {
	t.Helper()
	signer, pub := releaseIntakeKey(t)
	_, ownerPub := releaseIntakeKey(t)
	m := Manifest{Domain: "fixture", Services: map[string]Service{
		"core-job":   {ID: "core-job", Domain: "system", ModuleID: "core"},
		"portal-job": {ID: "portal-job", Domain: "system", ModuleID: "portal"},
		"model-job":  {ID: "model-job", Domain: "system", ModuleID: "model"},
	}, Modules: map[string]Module{}}
	catalog := ProtectedCatalogPolicy{Schema: ProtectedCatalogSchema, Services: map[string]ProtectedServicePolicy{}}
	root := 0
	for sid, s := range m.Services {
		mid := s.ModuleID
		identity := Identity{Version: strings.Repeat("a", 40), Digest: strings.Repeat("b", 64), ExecutableID: mid}
		entry := ProtectedServicePolicy{Binding: LaunchBinding{ServiceID: sid, LogicalDomain: s.Domain, Label: "fixture." + sid, Domain: "system", PlistPath: "/protected/plists/" + sid + ".plist"}, Installed: ProtectedFileSpec{Directory: "/protected/installed/" + sid, Name: "image", OwnerUID: 0, GID: 0}, RunUID: 0, Allowed: map[string]Identity{identity.Digest: identity}}
		if mid == "model" {
			m.Modules[mid] = Module{ID: mid, ProtectedOnly: true, Services: []string{sid}}
			entry.PlistOwnerUID = &root
		} else {
			old := ArtifactRecord{Component: mid, SourceRevision: identity.Version, BuildID: "old-build", Module: "fixture.invalid/" + mid, MainPackage: "fixture.invalid/" + mid + "/main", GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, ExecutableID: mid, SHA256: identity.Digest, Size: 100}
			rid := mid + "-v1"
			m.Modules[mid] = Module{ID: mid, Services: []string{sid}, Releases: map[string]Release{rid: {ID: rid, Artifacts: map[string]Artifact{sid: {ServiceID: sid, Identity: identity}}}}}
			entry.Updates = map[string]ProtectedRelease{rid: {Candidate: ProtectedFileSpec{Directory: "/protected/candidates/" + sid, Name: "old", OwnerUID: 0, GID: 0}, Adopted: old}}
			entry.BackupDirectory = "/protected/backups/" + sid
		}
		catalog.Services[sid] = entry
	}
	catalog.ManifestSHA256, _ = manifestSHA(m)
	policy := ReleaseIntakePolicy{Domain: "fixture", ModuleID: "core", Repository: "fixture.invalid/core", Services: map[string]ReleaseIntakeService{"core-job": {ExecutableID: "core", GoModule: "fixture.invalid/core", MainPackage: "fixture.invalid/core/main"}}, ReleaseSignerSPKI: pub, OwnerIntentSPKI: ownerPub}
	generation := ReleaseGeneration{PreviousDigest: emptyReleaseDigest, Manifest: m, Catalog: catalog, Ledgers: map[string]ReleaseIntakeState{"core": {}}, IntakePolicies: map[string]ReleaseIntakePolicy{"core": policy}, StageLocations: map[string]ReleaseStageLocation{"core-job": {Directory: "/protected/new/core-job", OwnerUID: 0, GID: 0}}}
	if !rootGenerationValid(generation) {
		t.Fatal("bad fixture generation")
	}
	pointer, _ := generationPointer(generation)
	store := &generationFixtureStore{pointer: pointer, active: generation, staged: map[GenerationPointer]ReleaseGeneration{}}
	lock := &publicationLockFixture{lease: make(chan struct{}, 1), idle: true}
	data := []byte("synthetic adopted go artifact bytes")
	artifact := ArtifactRecord{Component: "core", SourceRevision: strings.Repeat("c", 40), BuildID: "fixture-new-build", Module: policy.Services["core-job"].GoModule, MainPackage: policy.Services["core-job"].MainPackage, GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, ExecutableID: "core", SHA256: digestBytes(data), Size: int64(len(data))}
	release := SignedModuleRelease{Schema: SignedReleaseSchema, Domain: policy.Domain, ModuleID: policy.ModuleID, Repository: policy.Repository, ReleaseID: "core-v2", Sequence: 1, PreviousDigest: emptyReleaseDigest, SourceRevision: artifact.SourceRevision, Artifacts: map[string]ArtifactRecord{"core-job": artifact}}
	raw, _ := json.Marshal(release)
	artifactStore := &publicationArtifactFixture{data: data, lock: lock}
	verifier := &publicationVerifierFixture{}
	return publicationFixture{publisher: ReleasePublisher{Lock: lock, Store: store, Artifacts: artifactStore, Verifier: verifier}, store: store, lock: lock, artifacts: artifactStore, verifier: verifier, signer: signer, release: release, request: ReleasePublicationRequest{ModuleID: "core", Raw: raw, Signature: signIntake(t, signer, raw)}}
}
func TestReleasePublicationAtomicGenerationAndReplay(t *testing.T) {
	f := newPublicationFixture(t)
	ctx := context.Background()
	old := copyValue(f.store.active)
	prior := f.store.pointer
	result, err := f.publisher.Publish(ctx, f.request)
	if err != nil || result.Replay || result.Pointer.Revision != 1 || f.store.casCalls != 1 || f.artifacts.calls != 1 || f.verifier.calls != 1 {
		t.Fatal(result, err)
	}
	pointer, g, err := f.store.ReadSettled(ctx)
	if err != nil || pointer != result.Pointer || VerifyGenerationSnapshot(pointer, g) != nil || g.PreviousDigest != prior.Digest {
		t.Fatal("mixed/uncommitted generation", err)
	}
	if !publicationOnlyChanges(old, g, f.release) || !reflect.DeepEqual(old.Catalog.Services["portal-job"], g.Catalog.Services["portal-job"]) || !reflect.DeepEqual(old.Catalog.Services["model-job"], g.Catalog.Services["model-job"]) {
		t.Fatal("unrelated state mutated")
	}
	artifact := g.Catalog.Services["core-job"].Updates[f.release.ReleaseID]
	if artifact.Candidate.Name != "artifact-"+f.release.Artifacts["core-job"].SHA256 || g.Ledgers["core"].Sequence != 1 || g.Ledgers["core"].LastDigest != result.Digest || artifact.Adopted != f.release.Artifacts["core-job"] {
		t.Fatal("missing accepted release alignment")
	}
	replay, err := f.publisher.Publish(ctx, f.request)
	if err != nil || !replay.Replay || replay.Pointer != pointer || f.store.casCalls != 1 || f.artifacts.calls != 1 {
		t.Fatal("duplicate effects", err)
	}
	// Advance the independently signed version chain; stale/altered previous
	// requests remain rejected by the pre-existing signed intake contract.
	next := copyValue(f.release)
	next.ReleaseID = "core-v3"
	next.Sequence = 2
	next.PreviousDigest = result.Digest
	raw, _ := json.Marshal(next)
	req := ReleasePublicationRequest{ModuleID: "core", Raw: raw, Signature: signIntake(t, f.signer, raw)}
	res, err := f.publisher.Publish(ctx, req)
	if err != nil || res.Pointer.Revision != 2 || f.store.casCalls != 2 {
		t.Fatal(res, err)
	}
	if _, err = f.publisher.Publish(ctx, f.request); err == nil || f.store.casCalls != 2 {
		t.Fatal("stale release replay admitted")
	}
}
func TestReleasePublicationCrashesAndUnknownCommit(t *testing.T) {
	for mode := range map[string]bool{"stage crash": true, "before CAS": true, "after CAS": true, "unknown settlement": true} {
		t.Run(mode, func(t *testing.T) {
			f := newPublicationFixture(t)
			prior := f.store.pointer
			ctx := context.Background()
			switch mode {
			case "stage crash":
				f.store.failStage = true
			case "before CAS":
				f.store.failBeforeCAS = true
			case "after CAS":
				f.store.failAfterCAS = true
			case "unknown settlement":
				f.store.loseReceipt = true
			}
			res, err := f.publisher.Publish(ctx, f.request)
			switch mode {
			case "stage crash":
				if err == nil || f.store.casCalls != 0 || f.store.pointer != prior {
					t.Fatal("stage visible")
				}
			case "before CAS":
				if !errors.Is(err, ErrConflict) || f.store.casCalls != 1 || f.store.pointer != prior {
					t.Fatal("blind retry", err)
				}
			case "after CAS":
				if err != nil || res.Pointer != f.store.pointer || f.store.casCalls != 1 {
					t.Fatal("committed exact readback not recovered", err)
				}
			case "unknown settlement":
				if !errors.Is(err, ErrGenerationUnsettled) || f.store.casCalls != 1 {
					t.Fatal("unknown declared success", err)
				}
				if _, err = f.publisher.Publish(ctx, f.request); !errors.Is(err, ErrGenerationUnsettled) || f.store.casCalls != 1 {
					t.Fatal("unknown replay", err)
				}
				f.store.unsettled = false
				got, err := f.publisher.Publish(ctx, f.request)
				if err != nil || !got.Replay || f.store.casCalls != 1 {
					t.Fatal("settled replay", err)
				}
			}
		})
	}
}
func TestReleasePublicationRejectsArtifactsActivePlannerAndMixedGeneration(t *testing.T) {
	for name, mutate := range map[string]func(*publicationFixture){
		"wrong bytes":                          func(f *publicationFixture) { f.artifacts.data = bytes.Repeat([]byte("x"), len(f.artifacts.data)) },
		"extra bytes":                          func(f *publicationFixture) { f.artifacts.data = append(f.artifacts.data, 'x') },
		"stamp denied":                         func(f *publicationFixture) { f.verifier.deny = true },
		"native go stamp rejects non-go bytes": func(f *publicationFixture) { f.publisher.Verifier = GoBuildStampVerifier{} },
		"wrong candidate path":                 func(f *publicationFixture) { f.artifacts.wrongPath = true },
		"active planner":                       func(f *publicationFixture) { f.lock.idle = false },
		"late planner":                         func(f *publicationFixture) { f.lock.failAt = 3 },
		"wrong stage digest":                   func(f *publicationFixture) { f.store.corruptStage = true },
		"mixed generation":                     func(f *publicationFixture) { f.store.active.Catalog.ManifestSHA256 = strings.Repeat("9", 64) },
		"altered pointer":                      func(f *publicationFixture) { f.store.pointer.Digest = strings.Repeat("9", 64) },
		"untrusted staging location": func(f *publicationFixture) {
			f.store.active.StageLocations["core-job"] = ReleaseStageLocation{Directory: "/outside", OwnerUID: 501, GID: 20}
			f.store.pointer, _ = generationPointer(f.store.active)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPublicationFixture(t)
			mutate(&f)
			before := f.store.pointer
			if _, err := f.publisher.Publish(context.Background(), f.request); err == nil || f.store.casCalls != 0 || f.store.pointer != before {
				t.Fatal("unsafe publication", err)
			}
		})
	}
}
func TestReleasePublicationSameRootLockAndStaticDiff(t *testing.T) {
	f := newPublicationFixture(t)
	ctx := context.Background()
	old := copyValue(f.store.active)
	f.artifacts.enter = make(chan struct{})
	f.artifacts.proceed = make(chan struct{})
	entered, proceed := f.artifacts.enter, f.artifacts.proceed
	done := make(chan error, 1)
	go func() { _, err := f.publisher.Publish(ctx, f.request); done <- err }()
	<-entered
	if _, err := f.publisher.Publish(ctx, f.request); !errors.Is(err, ErrBusy) {
		t.Fatal("concurrent publisher not excluded", err)
	}
	close(proceed)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !publicationOnlyChanges(old, f.store.active, f.release) {
		t.Fatal("valid semantic diff rejected")
	}
	// Explicit semantic guard forbids unrelated config alteration.
	mutated := copyValue(f.store.active)
	entry := mutated.Catalog.Services["portal-job"]
	entry.RunUID++
	mutated.Catalog.Services["portal-job"] = entry
	if publicationOnlyChanges(old, mutated, f.release) {
		t.Fatal("unrelated change not detected")
	}
}

func TestReleasePublicationRejectsSemanticallyTornLedgerWithValidHash(t *testing.T) {
	f := newPublicationFixture(t)
	f.store.active.Ledgers["core"] = ReleaseIntakeState{Sequence: 1, LastDigest: strings.Repeat("d", 64), Known: map[string]string{"unknown": strings.Repeat("d", 64)}}
	f.store.pointer, _ = generationPointer(f.store.active)
	if _, err := f.publisher.Publish(context.Background(), f.request); !errors.Is(err, ErrGenerationUnsettled) || f.store.casCalls != 0 {
		t.Fatal("semantically torn state accepted", err)
	}
}
