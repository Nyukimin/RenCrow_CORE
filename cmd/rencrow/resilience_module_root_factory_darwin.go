//go:build darwin && cgo

package main

// This is the fixed production-oriented factory wiring. Its dependencies
// still require a positively verified installed owner transport, actual
// module-owner drain/effect authority, and model continuity witness. It can
// never start a process or grant permissions just by being constructed.
import (
	"context"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate/ownerxpc"
	"os"
)

const resilienceModuleArtifactCatalogPath = "/Library/Application Support/RenCrow/module-deployment-catalog.v1.json"
const resilienceModuleMaxExecutableBytes = 512 << 20

type resilienceProtectedModuleRegistry struct {
	catalog    *moduleupdate.ProtectedCatalog
	manifest   moduleupdate.Manifest
	continuity map[string]bool
}

func (r resilienceProtectedModuleRegistry) AuthorizeRelease(ctx context.Context, req moduleupdate.Request) error {
	if r.catalog == nil {
		return moduleupdate.ErrDenied
	}
	return r.catalog.AuthorizeRelease(ctx, req)
}
func (r resilienceProtectedModuleRegistry) OpenAdoptedFiles(ctx context.Context, p moduleupdate.Plan, b moduleupdate.LaunchBinding) (moduleupdate.DeploymentFiles, error) {
	if r.catalog == nil {
		return moduleupdate.DeploymentFiles{}, moduleupdate.ErrDenied
	}
	return r.catalog.Files(ctx, p, b)
}
func (r resilienceProtectedModuleRegistry) ObserveInstalledArtifact(ctx context.Context, b moduleupdate.LaunchBinding) (resilienceInstalledArtifactObservation, error) {
	zero := resilienceInstalledArtifactObservation{}
	if r.catalog == nil {
		return zero, moduleupdate.ErrDenied
	}
	svc, ok := r.manifest.Services[b.ServiceID]
	if !ok {
		return zero, moduleupdate.ErrDenied
	}
	mod, ok := r.manifest.Modules[svc.ModuleID]
	if !ok {
		return zero, moduleupdate.ErrDenied
	}
	o, e := r.catalog.OpenObserved(ctx, b)
	if e != nil {
		return zero, e
	}
	if o.Release == nil || o.Revalidate == nil {
		if o.Release != nil {
			o.Release()
		}
		return zero, moduleupdate.ErrDenied
	}
	return resilienceInstalledArtifactObservation{File: o.File, Path: o.Path, OwnerUID: o.OwnerUID, RunUID: o.RunUID, MaximumBytes: resilienceModuleMaxExecutableBytes, Allowed: o.Allowed, Adopted: o.Adopted, RequireAdoptedBuild: !mod.ProtectedOnly, RequireRuntimeContinuity: r.continuity[b.ServiceID], Close: o.Release, Revalidate: o.Revalidate}, nil
}

type resilienceRootModuleFactory struct {
	runtime resilienceExternalRuntimeEvidence
	owner   resilienceModuleReceiptAuthority
	cache   *resilienceImageDigestCache
}

func (f resilienceRootModuleFactory) PrepareModuleExecutor(ctx context.Context, p resilienceModuleBrokerPolicy, s *resilienceModuleJournalStore, req moduleupdate.Request) (moduleupdate.Executor, error) {
	if ctx.Err() != nil || os.Geteuid() != 0 || s == nil || f.owner == nil || !resilienceStackStateHashPattern.MatchString(p.ArtifactCatalogSHA256) {
		return nil, moduleupdate.ErrDenied
	}
	c, e := moduleupdate.OpenProtectedCatalog(resilienceModuleArtifactCatalogPath, p.Manifest)
	if e != nil || c == nil || c.PolicyDigest() != p.ArtifactCatalogSHA256 {
		return nil, moduleupdate.ErrDenied
	}
	// Match every logical service to the existing monitor's actual label,
	// domain and canonical plist before any execution. Two root-approved
	// but internally inconsistent catalogs must not reach a stop operation.
	byLabel := map[string]resilienceStackService{}
	for _, svc := range s.Plan.Services {
		byLabel[svc.Label] = svc
	}
	for id, svc := range p.Manifest.Services {
		binding, e := c.Service(ctx, svc)
		expected, ok := p.Bindings[id]
		actual, exists := byLabel[expected.Label]
		if e != nil || !ok || !exists || binding.Label != actual.Label || binding.Domain != actual.Domain || binding.PlistPath != actual.PlistPath {
			return nil, moduleupdate.ErrDenied
		}
	}
	continuity := map[string]bool{}
	for _, id := range p.RuntimeContinuityServices {
		svc, ok := p.Manifest.Services[id]
		if !ok || continuity[id] || !p.Manifest.Modules[svc.ModuleID].ProtectedOnly || f.runtime == nil {
			return nil, moduleupdate.ErrDenied
		}
		continuity[id] = true
	}
	// If the authoritative launch plan contains one of the known resident
	// model owners/transports, policy cannot silently omit its independent
	// runtime continuity witness. Logical LLM gateway updates don't grant
	// permission to unload or restart the physical models.
	if err := validateRequiredModuleRuntimeContinuity(p.Manifest, p.Bindings, continuity); err != nil {
		return nil, err
	}
	registry := resilienceProtectedModuleRegistry{catalog: c, manifest: p.Manifest, continuity: continuity}
	runtime := resilienceModelContinuityPlan{catalog: resilienceModuleCatalog{policy: s, registry: registry}, remote: f.runtime}
	evidence := resilienceDarwinModuleExecutionEvidence{catalog: registry, runtime: runtime, cache: f.cache}
	factory := resilienceModuleDeploymentFactory{registry: registry, evidence: evidence, drain: resilienceModuleReceiptPort{owner: f.owner}, artifactVerifier: moduleupdate.GoBuildStampVerifier{}}
	return factory.PrepareModuleExecutor(ctx, p, s, req)
}
func (f resilienceRootModuleFactory) ReleaseAfterCommit(ctx context.Context, rec moduleupdate.Record) error {
	return (resilienceModuleReceiptPort{owner: f.owner}).ReleaseAfterCommit(ctx, rec)
}

// Assemble the complete fixed trust chain. An installed root daemon must call
// BindInstalledListener on the returned transport with the genuine inactive
// launchd Mach service listener. No listener is registered here and no
// unverified owner or external model receipt is synthesized.
func newInstalledModuleOwnerTransport(ctx context.Context, runtime resilienceExternalRuntimeEvidence, owner resilienceModuleReceiptAuthority) (*ownerxpc.Transport, error) {
	if ctx.Err() != nil || os.Geteuid() != 0 || runtime == nil || owner == nil {
		return nil, moduleupdate.ErrDenied
	}
	policy := resilienceModuleOwnerPolicy{load: readResilienceModuleBrokerPolicy}
	factory := resilienceRootModuleFactory{runtime: runtime, owner: owner, cache: &resilienceImageDigestCache{}}
	platform := newResilienceModuleBroker(nil, factory, nil)
	broker, e := moduleupdate.NewOwnerBrokerWithExecutor(platform, policy, resilienceModuleOwnerIntent{policy: policy})
	if e != nil {
		return nil, e
	}
	return ownerxpc.New(ctx, broker, resilienceInstalledModuleOwnerEnrollment{policy: policy})
}

var _ resilienceModuleExecutorFactory = resilienceRootModuleFactory{}
var _ resilienceModuleArtifactRegistry = resilienceProtectedModuleRegistry{}
var _ resilienceInstalledObservationCatalog = resilienceProtectedModuleRegistry{}
