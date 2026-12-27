//go:build unix

package moduleupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func digestBytes(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }

type catalogFixture struct {
	files           DeploymentFiles
	bindingMismatch bool
}

func (c *catalogFixture) Service(_ context.Context, s Service) (LaunchBinding, error) {
	id := s.ID
	if c.bindingMismatch {
		id = "not-approved"
	}
	return LaunchBinding{ServiceID: id, LogicalDomain: s.Domain, Label: "fixture." + s.ID, Domain: "fixture-domain", PlistPath: "fixture-protected-plist"}, nil
}
func (c *catalogFixture) Files(_ context.Context, p Plan, b LaunchBinding) (DeploymentFiles, error) {
	if b.ServiceID != "target" || p.Request.ModuleID != "target" {
		return DeploymentFiles{}, ErrDenied
	}
	return c.files, nil
}

type launcherFixture struct {
	installed string
	old, new  Identity
	states    map[string]Witness
	trace     []string
	failStart bool
}

func (l *launcherFixture) Validate(context.Context, LaunchBinding) error { return nil }
func (l *launcherFixture) Observe(_ context.Context, b LaunchBinding) (Witness, error) {
	w, ok := l.states[b.ServiceID]
	if !ok {
		return Witness{}, ErrDenied
	}
	if b.ServiceID == "target" && !w.Running {
		raw, err := os.ReadFile(l.installed)
		if err != nil {
			return Witness{}, err
		}
		switch digestBytes(raw) {
		case l.old.Digest:
			w.Identity = l.old
		case l.new.Digest:
			w.Identity = l.new
		default:
			return Witness{}, ErrDeploymentUnproven
		}
	}
	return w, nil
}
func (l *launcherFixture) Stop(_ context.Context, b LaunchBinding) error {
	if b.ServiceID != "target" {
		return ErrDenied
	}
	l.trace = append(l.trace, "stop")
	w := l.states[b.ServiceID]
	w.PID = 0
	w.Epoch = ""
	w.Running = false
	w.Healthy = false
	l.states[b.ServiceID] = w
	return nil
}
func (l *launcherFixture) Start(ctx context.Context, b LaunchBinding) error {
	if b.ServiceID != "target" {
		return ErrDenied
	}
	l.trace = append(l.trace, "start")
	if l.failStart {
		return errors.New("fixture start failed")
	}
	w, err := l.Observe(ctx, b)
	if err != nil {
		return err
	}
	w.PID = 20 + len(l.trace)
	w.Epoch = "new"
	w.Running = true
	w.Healthy = true
	l.states[b.ServiceID] = w
	return nil
}

type guardFixture struct {
	store           *memoryStore
	denied          bool
	outcome         Outcome
	drains, commits int
}

func (g *guardFixture) VerifyObservation(context.Context, Manifest) error {
	if g.denied {
		return ErrDenied
	}
	return nil
}
func (g *guardFixture) VerifyPending(ctx context.Context, p Plan, s Step) error {
	j, _ := g.store.Load(ctx)
	sum, _ := manifestSHA(p)
	if g.denied || j.Active == nil || j.Active.PlanSHA256 != sum || j.Active.Pending == nil || *j.Active.Pending != s {
		return ErrDenied
	}
	return nil
}
func (g *guardFixture) Drain(context.Context, Plan, LaunchBinding) error { g.drains++; return nil }
func (g *guardFixture) CommitBaseline(context.Context, Plan, Step) error { g.commits++; return nil }
func (g *guardFixture) VerifyRecoveryPending(ctx context.Context, p Plan, s Step) error {
	return g.VerifyPending(ctx, p, s)
}
func (g *guardFixture) ProveTerminal(context.Context, Plan, Step) (Outcome, error) {
	return g.outcome, nil
}

type verifierFixture struct{}

func (verifierFixture) Verify(f io.ReaderAt, a ArtifactRecord) error {
	b := make([]byte, a.Size)
	if _, err := f.ReadAt(b, 0); err != nil || digestBytes(b) != a.SHA256 {
		return ErrDeploymentUnproven
	}
	return nil
}

type deploymentFixture struct {
	c                            Controller
	adapter                      *DeploymentExecutor
	cat                          *catalogFixture
	launcher                     *launcherFixture
	guard                        *guardFixture
	request                      Request
	installed, candidate, backup string
}

func newDeploymentFixture(t *testing.T) deploymentFixture {
	t.Helper()
	dir := t.TempDir()
	paths := map[string]string{}
	refs := map[string]FileRef{}
	for _, name := range []string{"installed", "candidate", "backup"} {
		folder := filepath.Join(dir, name)
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		fd, err := os.Open(folder)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { fd.Close() })
		paths[name] = filepath.Join(folder, "binary")
		refs[name] = FileRef{Dir: fd, Name: "binary", OwnerUID: os.Getuid(), GID: os.Getgid()}
	}
	oldData, newData := []byte("synthetic old executable"), []byte("synthetic new executable")
	if err := os.WriteFile(paths["installed"], oldData, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths["candidate"], newData, 0o700); err != nil {
		t.Fatal(err)
	}
	old := Identity{Version: strings.Repeat("a", 40), Digest: digestBytes(oldData), ExecutableID: "binary"}
	newID := Identity{Version: strings.Repeat("b", 40), Digest: digestBytes(newData), ExecutableID: "binary"}
	m := Manifest{Domain: "fixture", Services: map[string]Service{
		"target": {ID: "target", Domain: "system", ModuleID: "target"},
		"other":  {ID: "other", Domain: "user", ModuleID: "other"},
	}, Modules: map[string]Module{}}
	for _, id := range []string{"target", "other"} {
		m.Modules[id] = Module{ID: id, Services: []string{id}, Releases: map[string]Release{"approved": {ID: "approved", Artifacts: map[string]Artifact{id: {ServiceID: id, Identity: newID}}}}}
	}
	a := &auth{m: m, lock: make(chan struct{}, 1)}
	store := &memoryStore{}
	cat := &catalogFixture{files: DeploymentFiles{Installed: refs["installed"], Candidate: refs["candidate"], Backup: refs["backup"], Adopted: ArtifactRecord{Component: "target", SourceRevision: newID.Version, BuildID: "fixture-build", Module: "fixture", MainPackage: "fixture/main", GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, ExecutableID: "binary", SHA256: newID.Digest, Size: int64(len(newData))}, Release: func() {}}}
	l := &launcherFixture{installed: paths["installed"], old: old, new: newID, states: map[string]Witness{"target": {Known: true, Running: true, Healthy: true, PID: 1, Epoch: "old", Identity: old}, "other": {Known: true, Running: true, Healthy: true, PID: 2, Epoch: "old", Identity: old}}}
	g := &guardFixture{store: store, outcome: Unknown}
	executor := &DeploymentExecutor{Catalog: cat, Launcher: l, Guard: g, ArtifactVerifier: verifierFixture{}, directoryOwner: os.Getuid()}
	return deploymentFixture{c: Controller{Authority: a, Store: store, Executor: executor, Budget: time.Second}, adapter: executor, cat: cat, launcher: l, guard: g, request: Request{OperationID: "test-op", ModuleID: "target", ReleaseID: "approved"}, installed: paths["installed"], candidate: paths["candidate"], backup: paths["backup"]}
}
func TestDeploymentAdapterAtomicVerifiedUpgradeAndOldInode(t *testing.T) {
	f := newDeploymentFixture(t)
	oldHandle, err := os.Open(f.installed)
	if err != nil {
		t.Fatal(err)
	}
	defer oldHandle.Close()
	oldInfo, _ := oldHandle.Stat()
	before := f.launcher.states["other"]
	rec, err := f.c.Begin(context.Background(), f.request)
	if err != nil || rec.Phase != Committed {
		t.Fatal(rec.Phase, err)
	}
	current, _ := os.Stat(f.installed)
	if os.SameFile(oldInfo, current) || current.Mode().Perm() != oldInfo.Mode().Perm() {
		t.Fatal("in-place overwrite or metadata loss")
	}
	oldBytes, _ := io.ReadAll(oldHandle)
	backup, _ := os.ReadFile(f.backup)
	installed, _ := os.ReadFile(f.installed)
	if digestBytes(oldBytes) != f.launcher.old.Digest || digestBytes(backup) != f.launcher.old.Digest || digestBytes(installed) != f.launcher.new.Digest {
		t.Fatal("file contents changed")
	}
	if f.launcher.states["other"] != before || len(f.launcher.trace) != 2 || f.guard.drains != 1 || f.guard.commits != 1 {
		t.Fatal("unexpected lifecycle")
	}
}
func TestDeploymentAdapterRollbackAndUnknownPending(t *testing.T) {
	f := newDeploymentFixture(t)
	f.launcher.failStart = true
	rec, err := f.c.Begin(context.Background(), f.request)
	if !errors.Is(err, ErrRecovery) || rec.Pending == nil || rec.Pending.Action != Start {
		t.Fatal(rec.Phase, err)
	}
	n := len(f.launcher.trace)
	if _, err = f.c.Recover(context.Background(), f.request); !errors.Is(err, ErrRecovery) || len(f.launcher.trace) != n {
		t.Fatal("unknown replay")
	}
	f.guard.outcome = NotApplied
	f.launcher.failStart = false
	rec, err = f.c.Recover(context.Background(), f.request)
	if err != nil || rec.Phase != RolledBack {
		t.Fatal(rec.Phase, err)
	}
	installed, _ := os.ReadFile(f.installed)
	if digestBytes(installed) != f.launcher.old.Digest || f.launcher.states["target"].Identity != f.launcher.old || f.guard.commits != 1 {
		t.Fatal("rollback identity")
	}
}
func TestDeploymentAdapterRejectsUntrustedInputsBeforeStop(t *testing.T) {
	cases := map[string]func(*deploymentFixture){
		"symlink":                  func(f *deploymentFixture) { _ = os.Remove(f.candidate); _ = os.Symlink(f.installed, f.candidate) },
		"digest":                   func(f *deploymentFixture) { _ = os.WriteFile(f.candidate, []byte("tampered"), 0o700) },
		"unadopted":                func(f *deploymentFixture) { f.cat.files.Adopted.Component = "different" },
		"dirty":                    func(f *deploymentFixture) { f.cat.files.Adopted.SourceModified = true },
		"binding":                  func(f *deploymentFixture) { f.cat.bindingMismatch = true },
		"unprotected directory":    func(f *deploymentFixture) { _ = os.Chmod(filepath.Dir(f.candidate), 0o777) },
		"preexisting backup":       func(f *deploymentFixture) { _ = os.WriteFile(f.backup, []byte("existing"), 0o700) },
		"double link":              func(f *deploymentFixture) { _ = os.Link(f.candidate, f.candidate+"-link") },
		"arbitrary relative input": func(f *deploymentFixture) { f.cat.files.Candidate.Name = "../binary" },
		"authority":                func(f *deploymentFixture) { f.guard.denied = true },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newDeploymentFixture(t)
			mutate(&f)
			rec, err := f.c.Begin(context.Background(), f.request)
			if err == nil || rec.Phase == Committed || len(f.launcher.trace) != 0 {
				t.Fatal("mutation admitted", err)
			}
			b, _ := os.ReadFile(f.installed)
			if digestBytes(b) != f.launcher.old.Digest {
				t.Fatal("installed bytes changed")
			}
		})
	}
}
