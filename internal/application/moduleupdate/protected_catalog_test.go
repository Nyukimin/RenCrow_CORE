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
	"time"
)

type protectedFixture struct {
	path, root string
	owner      int
	anchor     *os.File
	policy     ProtectedCatalogPolicy
	manifest   Manifest
	request    Request
	baseline   map[string]Witness
}

func newProtectedFixture(t *testing.T) protectedFixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	anchor, err := os.Open(base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { anchor.Close() })
	owner, gid := os.Geteuid(), os.Getgid()
	oldData, newData := []byte("old image"), []byte("new image")
	old := Identity{Version: strings.Repeat("a", 40), Digest: digestBytes(oldData), ExecutableID: "binary"}
	next := Identity{Version: strings.Repeat("b", 40), Digest: digestBytes(newData), ExecutableID: "binary"}
	m := Manifest{Domain: "fixture", Services: map[string]Service{"target": {ID: "target", Domain: "system", ModuleID: "target"}, "observe": {ID: "observe", Domain: "user", ModuleID: "observe"}}, Modules: map[string]Module{}}
	for id := range m.Services {
		m.Modules[id] = Module{ID: id, Services: []string{id}, Releases: map[string]Release{"approved": {ID: "approved", Artifacts: map[string]Artifact{id: {ServiceID: id, Identity: next}}}}}
	}
	sha, _ := manifestSHA(m)
	policy := ProtectedCatalogPolicy{Schema: ProtectedCatalogSchema, ManifestSHA256: sha, Services: map[string]ProtectedServicePolicy{}}
	for id, service := range m.Services {
		installDir := filepath.Join(base, id+"-installed")
		if err := os.Mkdir(installDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(installDir, "binary"), oldData, 0o750); err != nil {
			t.Fatal(err)
		}
		plist := filepath.Join(base, id+".plist")
		if err := os.WriteFile(plist, []byte("fixture plist"), 0o600); err != nil {
			t.Fatal(err)
		}
		entry := ProtectedServicePolicy{Binding: LaunchBinding{ServiceID: id, LogicalDomain: service.Domain, Label: "fixture." + id, Domain: "protected-domain", PlistPath: plist}, Installed: ProtectedFileSpec{Directory: installDir, Name: "binary", OwnerUID: owner, GID: gid}, RunUID: owner, Allowed: map[string]Identity{old.Digest: old, next.Digest: next}}
		if id == "target" {
			candidateDir := filepath.Join(base, "candidate")
			backupDir := filepath.Join(base, "backup")
			if err := os.Mkdir(candidateDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(backupDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(candidateDir, "candidate"), newData, 0o700); err != nil {
				t.Fatal(err)
			}
			entry.Updates = map[string]ProtectedRelease{"approved": {Candidate: ProtectedFileSpec{Directory: candidateDir, Name: "candidate", OwnerUID: owner, GID: gid}, Adopted: ArtifactRecord{Component: "target", SourceRevision: next.Version, BuildID: "fixture-build", Module: "fixture", MainPackage: "fixture/main", GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, ExecutableID: "binary", SHA256: next.Digest, Size: int64(len(newData))}}}
			entry.BackupDirectory = backupDir
			entry.ObservedBuilds = map[string]ArtifactRecord{old.Digest: {Component: "target", SourceRevision: old.Version, BuildID: "fixture-old-build", Module: "fixture", MainPackage: "fixture/main", GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, ExecutableID: "binary", SHA256: old.Digest, Size: int64(len(oldData))}}
		}
		policy.Services[id] = entry
	}
	return protectedFixture{path: filepath.Join(base, "policy.json"), root: base, owner: owner, anchor: anchor, policy: policy, manifest: m, request: Request{OperationID: "operation", ModuleID: "target", ReleaseID: "approved"}, baseline: map[string]Witness{"target": {Known: true, Running: true, Healthy: true, PID: 1, Epoch: "old", Identity: old}, "observe": {Known: true, Running: true, Healthy: true, PID: 2, Epoch: "old", Identity: old}}}
}
func (f protectedFixture) write(t *testing.T) {
	t.Helper()
	b, err := json.Marshal(f.policy)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(f.path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}
func (f protectedFixture) load(t *testing.T) (*ProtectedCatalog, error) {
	t.Helper()
	return loadProtectedCatalog(f.path, f.manifest, f.owner, f.anchor, f.root)
}
func TestProtectedCatalogBindsObservedAndApprovedRelease(t *testing.T) {
	f := newProtectedFixture(t)
	f.write(t)
	c, err := f.load(t)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := c.AuthorizeRelease(ctx, f.request); err != nil {
		t.Fatal(err)
	}
	binding, err := c.Service(ctx, f.manifest.Services["target"])
	if err != nil {
		t.Fatal(err)
	}
	observed, err := c.OpenObserved(ctx, binding)
	if err != nil {
		t.Fatal(err)
	}
	defer observed.Release()
	sum, _, err := hashFile(ctx, observed.File)
	if err != nil || observed.Allowed[sum] != f.baseline["target"].Identity || observed.RunUID != f.owner {
		t.Fatal("observed identity")
	}
	delete(observed.Allowed, sum)
	observed2, err := c.OpenObserved(ctx, binding)
	if err != nil {
		t.Fatal(err)
	}
	defer observed2.Release()
	if observed2.Allowed[sum].Digest != sum {
		t.Fatal("caller modified protected allowlist")
	}
	p, err := makePlan(f.manifest, f.request, f.baseline, time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	files, err := c.Files(ctx, p, binding)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Release()
	if !strings.HasPrefix(files.Backup.Name, "backup-") || len(files.Backup.Name) != 71 || files.Adopted.SHA256 != p.Artifacts["target"].Identity.Digest {
		t.Fatal("bad files")
	}
	files2, err := c.Files(ctx, p, binding)
	if err != nil {
		t.Fatal(err)
	}
	defer files2.Release()
	if files.Backup.Name != files2.Backup.Name {
		t.Fatal("backup changes on retry")
	}
	p.Request.OperationID = "different"
	files3, err := c.Files(ctx, p, binding)
	if err != nil {
		t.Fatal(err)
	}
	defer files3.Release()
	if files.Backup.Name == files3.Backup.Name {
		t.Fatal("backup not operation-scoped")
	}
	other, err := c.Service(ctx, f.manifest.Services["observe"])
	if err != nil {
		t.Fatal(err)
	}
	ro, err := c.OpenObserved(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	ro.Release()
	req := f.request
	req.ModuleID = "observe"
	if err = c.AuthorizeRelease(ctx, req); !errors.Is(err, ErrDenied) {
		t.Fatal("readonly module authorized")
	}
	if _, err = c.Files(ctx, p, other); err == nil {
		t.Fatal("outside module file action")
	}
	binding.PlistPath = "/arbitrary"
	if _, err = c.OpenObserved(ctx, binding); err == nil {
		t.Fatal("arbitrary mapping allowed")
	}
}
func TestProtectedCatalogRejectsFilesystemAndPolicyUnknown(t *testing.T) {
	cases := map[string]func(*protectedFixture){
		"manifest mismatch": func(f *protectedFixture) { f.policy.ManifestSHA256 = strings.Repeat("0", 64) },
		"dirty adoption": func(f *protectedFixture) {
			e := f.policy.Services["target"]
			r := e.Updates["approved"]
			r.Adopted.SourceModified = true
			e.Updates["approved"] = r
			f.policy.Services["target"] = e
		},
		"source revision mismatch": func(f *protectedFixture) {
			e := f.policy.Services["target"]
			r := e.Updates["approved"]
			r.Adopted.SourceRevision = strings.Repeat("c", 40)
			e.Updates["approved"] = r
			f.policy.Services["target"] = e
		},
		"alias label": func(f *protectedFixture) {
			e := f.policy.Services["observe"]
			e.Binding.Label = f.policy.Services["target"].Binding.Label
			f.policy.Services["observe"] = e
		},
		"symlink dir": func(f *protectedFixture) {
			target := filepath.Join(f.root, "candidate")
			_ = os.Rename(target, target+"-real")
			_ = os.Symlink(target+"-real", target)
		},
		"symlink file": func(f *protectedFixture) {
			target := filepath.Join(f.root, "candidate", "candidate")
			_ = os.Rename(target, target+"-real")
			_ = os.Symlink(target+"-real", target)
		},
		"writable ancestor": func(f *protectedFixture) { _ = os.Chmod(f.root, 0o777) },
		"public backup":     func(f *protectedFixture) { _ = os.Chmod(filepath.Join(f.root, "backup"), 0o755) },
		"noncanonical directory": func(f *protectedFixture) {
			e := f.policy.Services["target"]
			e.Installed.Directory += "/../target-installed"
			f.policy.Services["target"] = e
		},
		"wrong owner": func(f *protectedFixture) {
			e := f.policy.Services["target"]
			e.Installed.OwnerUID++
			f.policy.Services["target"] = e
		},
		"arbitrary basename": func(f *protectedFixture) {
			e := f.policy.Services["target"]
			e.Installed.Name = "../binary"
			f.policy.Services["target"] = e
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newProtectedFixture(t)
			mutate(&f)
			f.write(t)
			if c, err := f.load(t); err == nil || c != nil {
				t.Fatal("unsafe policy loaded")
			}
		})
	}
}
func TestProtectedCatalogRejectsDuplicateKeysAndACL(t *testing.T) {
	f := newProtectedFixture(t)
	f.write(t)
	raw, _ := os.ReadFile(f.path)
	raw = append([]byte(`{"Schema":"wrong",`), raw[1:]...)
	if err := os.WriteFile(f.path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.load(t); err == nil {
		t.Fatal("duplicate key accepted")
	}
	f.write(t)
	if runtime.GOOS != "darwin" {
		t.Skip("Darwin ACL fixture")
	}
	target := filepath.Join(f.root, "candidate")
	// Only mutate the owned isolated fixture directory. Real system policy,
	// ownership and services are untouched.
	if err := exec.Command("/bin/chmod", "+a", "everyone allow read", target).Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.load(t); err == nil {
		t.Fatal("extended ACL accepted")
	}
}

func enableProtectedOnly(f *protectedFixture) {
	mod := f.manifest.Modules["observe"]
	mod.ProtectedOnly = true
	mod.Releases = nil
	f.manifest.Modules["observe"] = mod
	entry := f.policy.Services["observe"]
	owner := f.owner
	entry.PlistOwnerUID = &owner
	entry.Installed.PathOwnerUID = &owner
	f.policy.Services["observe"] = entry
	sha, _ := manifestSHA(f.manifest)
	f.policy.ManifestSHA256 = sha
}
func addSharedObserver(t *testing.T, f *protectedFixture) {
	t.Helper()
	mod := f.manifest.Modules["observe"]
	mod.Services = append(mod.Services, "observe-second")
	f.manifest.Modules["observe"] = mod
	service := f.manifest.Services["observe"]
	service.ID = "observe-second"
	f.manifest.Services[service.ID] = service
	entry := f.policy.Services["observe"]
	entry.Binding.ServiceID = service.ID
	entry.Binding.Label = "fixture.observe-second"
	entry.Binding.PlistPath = filepath.Join(f.root, "observe-second.plist")
	if err := os.WriteFile(entry.Binding.PlistPath, []byte("fixture plist"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.policy.Services[service.ID] = entry
	sha, _ := manifestSHA(f.manifest)
	f.policy.ManifestSHA256 = sha
}
func TestProtectedOnlyAllowsSharedReadonlyImageAndRevalidate(t *testing.T) {
	f := newProtectedFixture(t)
	enableProtectedOnly(&f)
	addSharedObserver(t, &f)
	f.write(t)
	c, err := f.load(t)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var observed []ObservedArtifact
	for _, id := range []string{"observe", "observe-second"} {
		b, err := c.Service(ctx, f.manifest.Services[id])
		if err != nil {
			t.Fatal(err)
		}
		o, err := c.OpenObserved(ctx, b)
		if err != nil {
			t.Fatal(err)
		}
		defer o.Release()
		if o.Revalidate == nil || o.Revalidate(ctx) != nil || o.ChangeTime.IsZero() {
			t.Fatal("missing stable witness")
		}
		observed = append(observed, o)
	}
	if observed[0].Path != observed[1].Path {
		t.Fatal("shared readonly path changed")
	}
	req := f.request
	req.ModuleID = "observe"
	if err := c.AuthorizeRelease(ctx, req); !errors.Is(err, ErrDenied) {
		t.Fatal("readonly module authorized")
	}
	// Swap the image name with identical bytes: inode is different, so even
	// exact SHA equality must not validate the previous loaded-file witness.
	path := observed[0].Path
	contents, _ := os.ReadFile(path)
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, contents, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, o := range observed {
		if o.Revalidate(ctx) == nil {
			t.Fatal("pathname replacement accepted")
		}
	}
}
func TestProtectedOnlyRejectsChangedBytesOrMetadata(t *testing.T) {
	for name, mutate := range map[string]func(string) error{
		"bytes": func(path string) error { return os.WriteFile(path, []byte("tampered"), 0o750) },
		"mode":  func(path string) error { return os.Chmod(path, 0o500) },
		"ctime identical bytes": func(path string) error {
			b, e := os.ReadFile(path)
			if e != nil {
				return e
			}
			return os.WriteFile(path, b, 0o750)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newProtectedFixture(t)
			enableProtectedOnly(&f)
			f.write(t)
			c, err := f.load(t)
			if err != nil {
				t.Fatal(err)
			}
			b := f.policy.Services["observe"].Binding
			o, err := c.OpenObserved(context.Background(), b)
			if err != nil {
				t.Fatal(err)
			}
			defer o.Release()
			time.Sleep(time.Millisecond)
			if err = mutate(o.Path); err != nil {
				t.Fatal(err)
			}
			if o.Revalidate(context.Background()) == nil {
				t.Fatal("change accepted")
			}
		})
	}
}
func TestProtectedOnlyDoesNotRelaxWritableTargetContract(t *testing.T) {
	cases := map[string]func(*protectedFixture){
		"readonly with update": func(f *protectedFixture) {
			e := f.policy.Services["observe"]
			e.Updates = f.policy.Services["target"].Updates
			f.policy.Services["observe"] = e
		},
		"readonly with backup": func(f *protectedFixture) {
			e := f.policy.Services["observe"]
			e.BackupDirectory = f.policy.Services["target"].BackupDirectory
			f.policy.Services["observe"] = e
		},
		"readonly unspecified plist owner": func(f *protectedFixture) {
			e := f.policy.Services["observe"]
			e.PlistOwnerUID = nil
			f.policy.Services["observe"] = e
		},
		"shared update path": func(f *protectedFixture) {
			e := f.policy.Services["observe"]
			e.Installed = f.policy.Services["target"].Installed
			f.policy.Services["observe"] = e
		},
		"shared readonly mismatched digest identity": func(f *protectedFixture) {
			e := f.policy.Services["observe-second"]
			for digest := range e.Allowed {
				e.Allowed = map[string]Identity{digest: e.Allowed[digest]}
				break
			}
			f.policy.Services["observe-second"] = e
		},
		"readonly ancestor writable": func(f *protectedFixture) {
			e := f.policy.Services["observe"]
			_ = os.Chmod(e.Installed.Directory, 0o777)
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newProtectedFixture(t)
			enableProtectedOnly(&f)
			addSharedObserver(t, &f)
			mutate(&f)
			f.write(t)
			if _, err := f.load(t); err == nil {
				t.Fatal("unsafe relaxation accepted")
			}
		})
	}
}

func TestProtectedOnlyDarwinDenyOnlyACLIsObservationOnly(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Darwin deny-only ACL")
	}
	f := newProtectedFixture(t)
	enableProtectedOnly(&f)
	f.write(t)
	dir := f.policy.Services["observe"].Installed.Directory
	defer exec.Command("/bin/chmod", "-N", dir).Run()
	if err := exec.Command("/bin/chmod", "+a", "everyone deny delete", dir).Run(); err != nil {
		t.Fatal(err)
	}
	c, err := f.load(t)
	if err != nil {
		t.Fatal("validated deny-only observation rejected", err)
	}
	o, err := c.OpenObserved(context.Background(), f.policy.Services["observe"].Binding)
	if err != nil {
		t.Fatal(err)
	}
	defer o.Release()
	if o.Revalidate(context.Background()) != nil {
		t.Fatal("deny-only observation invalid")
	}
	if err := exec.Command("/bin/chmod", "+a", "everyone allow read", dir).Run(); err != nil {
		t.Fatal(err)
	}
	if _, err = f.load(t); err == nil || o.Revalidate(context.Background()) == nil {
		t.Fatal("granting ACE accepted")
	}
	f = newProtectedFixture(t)
	enableProtectedOnly(&f)
	f.write(t)
	target := f.policy.Services["target"].Installed.Directory
	defer exec.Command("/bin/chmod", "-N", target).Run()
	if err := exec.Command("/bin/chmod", "+a", "everyone deny delete", target).Run(); err != nil {
		t.Fatal(err)
	}
	if _, err = f.load(t); err == nil {
		t.Fatal("mutable target deny ACL accepted")
	}
}

func enableDeclaredGroupAncestor(t *testing.T, f *protectedFixture) string {
	t.Helper()
	enableProtectedOnly(f)
	e := f.policy.Services["observe"]
	dir := e.Installed.Directory
	if err := os.Chmod(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	e.Installed.GroupWritableAncestors = map[string]int{dir: os.Getgid()}
	f.policy.Services["observe"] = e
	return dir
}
func TestProtectedOnlyExactGroupWritableAncestor(t *testing.T) {
	f := newProtectedFixture(t)
	dir := enableDeclaredGroupAncestor(t, &f)
	f.write(t)
	c, err := f.load(t)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	o, err := c.OpenObserved(ctx, f.policy.Services["observe"].Binding)
	if err != nil {
		t.Fatal(err)
	}
	defer o.Release()
	if o.Revalidate(ctx) != nil {
		t.Fatal("explicit safe group ancestor failed witness")
	}
	req := f.request
	req.ModuleID = "observe"
	if err = c.AuthorizeRelease(ctx, req); !errors.Is(err, ErrDenied) {
		t.Fatal("observation-only update authorized")
	}
	if err = os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if o.Revalidate(ctx) == nil {
		t.Fatal("world-write drift did not invalidate witness")
	}
}
func TestProtectedGroupWritableAncestorRejectsUnapprovedAndWrongIdentity(t *testing.T) {
	cases := map[string]func(*protectedFixture, string){
		"wrong group": func(f *protectedFixture, dir string) {
			e := f.policy.Services["observe"]
			e.Installed.GroupWritableAncestors[dir] = os.Getgid() + 1
			f.policy.Services["observe"] = e
		},
		"undeclared group-write": func(f *protectedFixture, _ string) {
			e := f.policy.Services["observe"]
			e.Installed.GroupWritableAncestors = nil
			f.policy.Services["observe"] = e
		},
		"world write": func(f *protectedFixture, dir string) { _ = os.Chmod(dir, 0o777) },
		"extra nonancestor": func(f *protectedFixture, _ string) {
			e := f.policy.Services["observe"]
			e.Installed.GroupWritableAncestors[filepath.Join(f.root, "candidate")] = os.Getgid()
			f.policy.Services["observe"] = e
		},
		"unexpected group-write sibling ancestor": func(f *protectedFixture, dir string) {
			e := f.policy.Services["observe"]
			nested := filepath.Join(dir, "nested")
			_ = os.Mkdir(nested, 0o775)
			_ = os.Chmod(nested, 0o775)
			_ = os.Rename(filepath.Join(dir, "binary"), filepath.Join(nested, "binary"))
			e.Installed.Directory = nested
			f.policy.Services["observe"] = e
		},
		"mutable target allowance": func(f *protectedFixture, _ string) {
			e := f.policy.Services["target"]
			e.Installed.GroupWritableAncestors = map[string]int{e.Installed.Directory: os.Getgid()}
			_ = os.Chmod(e.Installed.Directory, 0o775)
			f.policy.Services["target"] = e
		},
		"candidate allowance": func(f *protectedFixture, _ string) {
			e := f.policy.Services["target"]
			r := e.Updates["approved"]
			r.Candidate.GroupWritableAncestors = map[string]int{r.Candidate.Directory: os.Getgid()}
			e.Updates["approved"] = r
			f.policy.Services["target"] = e
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newProtectedFixture(t)
			dir := enableDeclaredGroupAncestor(t, &f)
			mutate(&f, dir)
			f.write(t)
			if _, err := f.load(t); err == nil {
				t.Fatal("invalid group path accepted")
			}
		})
	}
	f := newProtectedFixture(t)
	// The same owned synthetic fd is treated as a foreign owner relative to
	// the two different expected UID values; no actual ownership is changed.
	bogus := &ProtectedCatalog{owner: f.owner + 1}
	if err := bogus.checkObservationDirectory(f.anchor, f.owner+2, true, f.root, nil, map[string]bool{}); err == nil {
		t.Fatal("foreign owner accepted")
	}
}
func TestProtectedOnlyPlistGroupAncestorOnly(t *testing.T) {
	f := newProtectedFixture(t)
	enableProtectedOnly(&f)
	e := f.policy.Services["observe"]
	dir := filepath.Join(f.root, "observe-plist")
	if err := os.Mkdir(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o775); err != nil {
		t.Fatal(err)
	}
	next := filepath.Join(dir, "fixture.plist")
	if err := os.Rename(e.Binding.PlistPath, next); err != nil {
		t.Fatal(err)
	}
	e.Binding.PlistPath = next
	e.PlistGroupWritableAncestors = map[string]int{dir: os.Getgid()}
	f.policy.Services["observe"] = e
	f.write(t)
	c, err := f.load(t)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Service(context.Background(), f.manifest.Services["observe"]); err != nil {
		t.Fatal(err)
	}
	e.PlistGroupWritableAncestors = nil
	f.policy.Services["observe"] = e
	f.write(t)
	if _, err := f.load(t); err == nil {
		t.Fatal("undeclared plist group-write accepted")
	}
}
