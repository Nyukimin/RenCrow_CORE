//go:build unix

package moduleupdate

import (
	"context"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime"
	"strings"
)

var revisionPattern = regexp.MustCompile(`^[a-f0-9]{40}$`)
var ErrDeploymentUnproven = errors.New("deployment effect not independently proven")

// LaunchBinding is obtained only from the protected catalog. The logical
// domain and exact real launchd label/domain/plist mapping are distinct.
type LaunchBinding struct {
	ServiceID, LogicalDomain, Label, Domain, PlistPath string
}

// FileRef is a direct child of an independently opened, verified protected
// directory descriptor, never an arbitrary caller-supplied path. Production
// directories must belong to root and not be group/world writable.
type FileRef struct {
	Dir           *os.File
	Name          string
	OwnerUID, GID int
}

// ArtifactRecord mirrors the adopted EcoSystem Go build identity. Version in
// Plan.Identity is the full source revision, not a descriptive release label.
type ArtifactRecord struct {
	Component, SourceRevision, BuildID, Module, MainPackage, GOOS, GOARCH string
	ExecutableID                                                          string
	SHA256                                                                string
	Size                                                                  int64
	SourceModified                                                        bool
}
type DeploymentFiles struct {
	Installed, Candidate, Backup FileRef
	Adopted                      ArtifactRecord
	// Releases borrowed directory handles. Called on every return path.
	Release func()
}

// Catalog must resolve logical IDs and scopes against the root-owned
// adopted manifest and managed destination only. It must never derive a path
// or launchd label from user input; the guard separately verifies the pending
// journal, original plan hash and exclusive protected lease.
type DeploymentCatalog interface {
	Service(context.Context, Service) (LaunchBinding, error)
	Files(context.Context, Plan, LaunchBinding) (DeploymentFiles, error)
}
type DeploymentLauncher interface {
	Validate(context.Context, LaunchBinding) error
	Stop(context.Context, LaunchBinding) error
	Start(context.Context, LaunchBinding) error
	// Observe must independently prove known process birth epoch, actual
	// running executable SHA256/identity, owner and build metadata/readiness.
	// Merely hashing the installed path or HTTP 200 is not a running witness.
	Observe(context.Context, LaunchBinding) (Witness, error)
}
type DeploymentGuard interface {
	VerifyObservation(context.Context, Manifest) error
	VerifyPending(context.Context, Plan, Step) error
	VerifyRecoveryPending(context.Context, Plan, Step) error
	Drain(context.Context, Plan, LaunchBinding) error
	CommitBaseline(context.Context, Plan, Step) error
	// ProveTerminal must independently prove physical completion/cancellation,
	// not infer it from absent HTTP requests or matching installed bytes alone.
	ProveTerminal(context.Context, Plan, Step) (Outcome, error)
}

type ArtifactVerifier interface {
	Verify(io.ReaderAt, ArtifactRecord) error
}

// GoBuildStampVerifier verifies the candidate's embedded Go build stamp. The
// separately admitted exact SHA256 binds the artifact to its full adoption
// record; BuildID/start/loaded-image identity are witnessed by the launcher.
type GoBuildStampVerifier struct{}

func (GoBuildStampVerifier) Verify(f io.ReaderAt, a ArtifactRecord) error {
	b, err := buildinfo.Read(f)
	if err != nil || b.Main.Path != a.Module || b.Path != a.MainPackage {
		return ErrDeploymentUnproven
	}
	settings := map[string]string{}
	for _, s := range b.Settings {
		settings[s.Key] = s.Value
	}
	if settings["vcs.revision"] != a.SourceRevision || settings["vcs.modified"] != "false" || settings["GOOS"] != a.GOOS || settings["GOARCH"] != a.GOARCH {
		return ErrDeploymentUnproven
	}
	return nil
}

// DeploymentExecutor is a Unix filesystem adapter only. All privileged
// launch/seal/monitor/readiness operations stay behind explicit ports.
// No default OS runner or privilege installation is provided.
type DeploymentExecutor struct {
	Catalog          DeploymentCatalog
	Launcher         DeploymentLauncher
	Guard            DeploymentGuard
	ArtifactVerifier ArtifactVerifier
	// unexported fixture-only owner; zero is production root.
	directoryOwner int
}

var _ Executor = (*DeploymentExecutor)(nil)

func (d *DeploymentExecutor) initialized() bool {
	return d != nil && os.Geteuid() == d.directoryOwner && d.Catalog != nil && d.Launcher != nil && d.Guard != nil && d.ArtifactVerifier != nil
}
func checkBinding(b LaunchBinding, s Service) bool {
	return b.ServiceID == s.ID && b.LogicalDomain == s.Domain && b.Label != "" && b.Domain != "" && b.PlistPath != ""
}
func (d *DeploymentExecutor) binding(ctx context.Context, s Service) (LaunchBinding, error) {
	b, err := d.Catalog.Service(ctx, s)
	if err != nil || !checkBinding(b, s) {
		return LaunchBinding{}, ErrDenied
	}
	if err := d.Launcher.Validate(ctx, b); err != nil {
		return LaunchBinding{}, err
	}
	return b, nil
}
func (d *DeploymentExecutor) Observe(ctx context.Context, m Manifest) (map[string]Witness, error) {
	if !d.initialized() || m.validate() != nil {
		return nil, ErrDenied
	}
	if err := d.Guard.VerifyObservation(ctx, m); err != nil {
		return nil, ErrDenied
	}
	result := map[string]Witness{}
	for id, s := range m.Services {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		binding, err := d.binding(ctx, s)
		if err != nil {
			return nil, err
		}
		w, err := d.Launcher.Observe(ctx, binding)
		if err != nil || !w.Known {
			return nil, ErrDeploymentUnproven
		}
		result[id] = w
	}
	return result, nil
}
func deploymentStep(p Plan, s Step) (Service, error) {
	if !requestValid(p.Request) || p.ManifestSHA256 == "" || !digestPattern.MatchString(p.ManifestSHA256) {
		return Service{}, ErrDenied
	}
	valid := false
	for _, step := range steps(p, s.Rollback) {
		if step == s {
			valid = true
			break
		}
	}
	if !valid {
		return Service{}, ErrDenied
	}
	if s.Action == CommitNew || s.Action == CommitOld {
		return Service{}, nil
	}
	for _, target := range p.Services {
		if target.ID == s.ServiceID && target.ModuleID == p.Request.ModuleID {
			if _, ok := p.Artifacts[target.ID]; !ok {
				return Service{}, ErrDenied
			}
			return target, nil
		}
	}
	return Service{}, ErrDenied
}
func (d *DeploymentExecutor) Apply(ctx context.Context, p Plan, s Step) error {
	if !d.initialized() {
		return ErrDenied
	}
	service, err := deploymentStep(p, s)
	if err != nil {
		return err
	}
	if err := d.Guard.VerifyPending(ctx, p, s); err != nil {
		return ErrDenied
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.Action == CommitNew || s.Action == CommitOld {
		return d.Guard.CommitBaseline(ctx, p, s)
	}
	b, err := d.binding(ctx, service)
	if err != nil {
		return err
	}
	w, err := d.Launcher.Observe(ctx, b)
	if err != nil || !w.Known {
		return ErrDeploymentUnproven
	}
	old, ok := p.Baseline[b.ServiceID]
	if !ok {
		return ErrDenied
	}
	newID := p.Artifacts[b.ServiceID].Identity
	switch s.Action {
	case Stop:
		if stopped(w) && s.Rollback {
			return nil
		}
		if !w.Running || w.PID <= 0 || w.Epoch == "" || (!s.Rollback && w != old) || (s.Rollback && w.Identity != old.Identity && w.Identity != newID) {
			return ErrDeploymentUnproven
		}
		if err := d.Guard.Drain(ctx, p, b); err != nil {
			return err
		}
		current, err := d.Launcher.Observe(ctx, b)
		if err != nil || current != w {
			return ErrDeploymentUnproven
		}
		if err := d.Guard.VerifyPending(ctx, p, s); err != nil {
			return ErrDenied
		}
		if err := d.Launcher.Validate(ctx, b); err != nil {
			return err
		}
		return d.Launcher.Stop(ctx, b)
	case Start:
		if !stopped(w) || w.Identity != expected(p, b.ServiceID, s.Rollback) {
			return ErrDeploymentUnproven
		}
		return d.Launcher.Start(ctx, b)
	case Backup, Install, Restore:
		if s.Action == Backup && w != old {
			return ErrDeploymentUnproven
		}
		if s.Action != Backup && !stopped(w) {
			return ErrDeploymentUnproven
		}
		files, err := d.Catalog.Files(ctx, p, b)
		if files.Release != nil {
			defer files.Release()
		}
		if err != nil || files.Release == nil {
			return ErrDenied
		}
		return d.fileStep(ctx, p, b, s, w, files)
	}
	return ErrDenied
}
func (d *DeploymentExecutor) ResolvePending(ctx context.Context, p Plan, s Step) (Outcome, error) {
	if !d.initialized() {
		return Unknown, ErrDenied
	}
	service, err := deploymentStep(p, s)
	if err != nil {
		return Unknown, err
	}
	if err := d.Guard.VerifyRecoveryPending(ctx, p, s); err != nil {
		return Unknown, ErrDenied
	}
	if service.ID != "" {
		if _, err := d.binding(ctx, service); err != nil {
			return Unknown, err
		}
	}
	outcome, err := d.Guard.ProveTerminal(ctx, p, s)
	if err != nil || outcome != Applied && outcome != NotApplied {
		return Unknown, err
	}
	return outcome, nil
}

func adoptedMatches(a ArtifactRecord, p Plan, id string) bool {
	identity, exists := p.Artifacts[id]
	return exists && a.Component == p.Request.ModuleID && digestPattern.MatchString(a.SHA256) && a.SHA256 == identity.Identity.Digest && revisionPattern.MatchString(a.SourceRevision) && a.SourceRevision == identity.Identity.Version && !a.SourceModified && a.BuildID != "" && a.Module != "" && a.MainPackage != "" && a.GOOS == runtime.GOOS && a.GOARCH == runtime.GOARCH && a.ExecutableID == identity.Identity.ExecutableID && a.Size > 0
}
func (d *DeploymentExecutor) fileStep(ctx context.Context, p Plan, b LaunchBinding, s Step, w Witness, f DeploymentFiles) error {
	if err := validateFileRefs(d.directoryOwner, f.Installed, f.Candidate, f.Backup); err != nil {
		return err
	}
	old := p.Baseline[b.ServiceID].Identity.Digest
	if s.Action == Backup {
		// Verify all adopted candidates before the controller can issue the
		// first Stop. Install verifies the staged bytes again.
		if !adoptedMatches(f.Adopted, p, b.ServiceID) {
			return ErrDenied
		}
		candidate, meta, err := checkedInput(ctx, f.Candidate, d.directoryOwner, f.Adopted.SHA256)
		if err != nil {
			return err
		}
		defer candidate.Close()
		if meta.size != f.Adopted.Size {
			return ErrDeploymentUnproven
		}
		if err := d.ArtifactVerifier.Verify(candidate, f.Adopted); err != nil {
			return err
		}
		return d.backup(ctx, f.Installed, f.Backup, old)
	}
	// A rollback is only possible with a verified backup; do not rely on a
	// purported unknown installed artifact or overwrite a running image.
	if s.Action == Restore {
		if w.Identity != p.Baseline[b.ServiceID].Identity && w.Identity != p.Artifacts[b.ServiceID].Identity {
			return ErrDeploymentUnproven
		}
		return d.restore(ctx, f.Installed, f.Backup, old, w.Identity.Digest)
	}
	if s.Action == Install {
		if !adoptedMatches(f.Adopted, p, b.ServiceID) {
			return ErrDenied
		}
		if w.Identity.Digest != old {
			return ErrDeploymentUnproven
		}
		return d.install(ctx, f.Installed, f.Candidate, f.Adopted, old)
	}
	return fmt.Errorf("%w: invalid file effect", ErrDenied)
}

// File names are single canonical entries below a verified directory handle.
func validEntry(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00") && len(name) <= 255
}
